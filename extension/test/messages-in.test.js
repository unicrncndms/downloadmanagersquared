"use strict";

// What the background accepts from content scripts and other senders: privileged
// messages only from the extension's own ui/ pages, magnet and ftp links only as such,
// the ui port only for ui pages, and the resolver's tab messages bounded.

const test = require("node:test");
const assert = require("node:assert");
const { load } = require("./fake-background.js");

const ID = "dms@test";
const UI = { id: ID, url: "moz-extension://x/ui/popup.html" };
const PAGE = "https://site.test/get/1";
const tabSender = (id = 7) => ({ id: ID, tab: { id, url: "https://evil.test/" }, url: "https://evil.test/" });

async function ready() {
  const b = load();
  await b.settle();
  b.connect();
  await b.settle();
  b.engine.length = 0;
  b.calls.length = 0;
  return b;
}
const msg = async (b, m, sender) => (await Promise.all(b.fire("runtime.onMessage", m, sender)))[0];
const PRIVILEGED = [
  { type: "call", method: "add", params: { url: "https://x/" } },
  { type: "startEngine" },
  { type: "forgetRecipe", host: "site.test" },
  { type: "openSettings", hash: "#x" },
  { type: "pickFolderKeeping", start: "C:\\", draft: {} },
  { type: "takeDraft" },
];

test("privileged messages from a non-ui sender are refused and the engine sees no call", async () => {
  const b = await ready();
  const senders = [
    tabSender(), // a content script
    { id: ID }, // no url
    { url: "moz-extension://x/ui/popup.html" }, // no id
    { id: "other@ext", url: "moz-extension://x/ui/popup.html" }, // a foreign extension
    { id: ID, url: "moz-extension://x/ui/../background/main.js" }, // dot segments
    { id: ID, url: "moz-extension://x/uix" },
    { id: ID, url: "https://evil.test/ui/" },
    { id: ID, url: "not a url" },
    {},
  ];
  for (const sender of senders) {
    for (const m of PRIVILEGED) assert.equal(await msg(b, m, sender), undefined, `${m.type} from ${JSON.stringify(sender)}`);
  }
  assert.deepEqual(b.engine, []);
  assert.equal(b.calls.filter((c) => /^(tabs|windows)\./.test(c[0])).length, 0);
});

test("a ui page's privileged messages go through", async () => {
  const b = await ready();
  await msg(b, PRIVILEGED[0], UI);
  assert.deepEqual(b.engine.map((c) => c.method), ["add"]);
  assert.equal(await msg(b, { type: "takeDraft" }, UI), null);
});

test("openSettings opens the settings page only when the hash starts with #", async () => {
  const b = await ready();
  const urls = [];
  for (const hash of ["evil", "../background/main.js", "", undefined, 5, {}, "#access"]) {
    b.calls.length = 0;
    await msg(b, { type: "openSettings", hash }, UI);
    urls.push(b.calls.filter((c) => c[0] === "windows.create" || c[0] === "tabs.create").map((c) => c[1].url));
  }
  const page = "moz-extension://x/ui/settings.html";
  assert.deepEqual(urls, [[page], [page], [page], [page], [page], [page], [page + "#access"]]);
});

test("magnet and ftp messages take only their own kind of link, from any sender", async () => {
  const b = await ready();
  const bad = ["https://x/", "file:///C:/x", "javascript:alert(1)", " magnet:?xt=urn:btih:a", "", null, 5, {}, ["magnet:?x"]];
  for (const sender of [tabSender(), { id: ID }, { id: "other@ext", tab: { id: 3 } }]) {
    for (const url of bad) {
      for (const type of ["magnet", "ftp"]) await msg(b, { type, url }, sender);
    }
  }
  assert.deepEqual(b.engine, []);
  assert.equal(b.calls.filter((c) => c[0] === "tabs.update").length, 0);
  // the ones they are for still work
  await msg(b, { type: "magnet", url: "magnet:?xt=urn:btih:abc" }, tabSender());
  await msg(b, { type: "ftp", url: "ftps://h/f" }, tabSender());
  assert.deepEqual(b.engine.filter((c) => c.method === "add").map((c) => c.params.url), ["magnet:?xt=urn:btih:abc", "ftps://h/f"]);
});

test("a failed magnet hands the same magnet back to the tab, never another URL", async () => {
  const b = await ready();
  b.Engine.call = () => Promise.reject(new Error("no"));
  await msg(b, { type: "magnet", url: "magnet:?xt=urn:btih:abc" }, tabSender(9));
  assert.deepEqual(b.calls.filter((c) => c[0] === "tabs.update").map((c) => c.slice(1)), [[9, { url: "magnet:?xt=urn:btih:abc" }]]);
});

test("the ui port sends no state to a tab, a web url or another extension", async () => {
  const b = await ready();
  for (const sender of [tabSender(), { id: ID, url: "https://evil.test/" }, { id: "other@ext", url: "moz-extension://x/ui/popup.html" }, {}]) {
    const sent = [];
    b.fire("runtime.onConnect", { name: "ui", sender, postMessage: (m) => sent.push(m), onDisconnect: { addListener() {} } });
    assert.deepEqual(sent, [], JSON.stringify(sender));
  }
  const sent = [];
  b.fire("runtime.onConnect", { name: "ui", sender: UI, postMessage: (m) => sent.push(m), onDisconnect: { addListener() {} } });
  assert.equal(sent.length, 1);
});

test("a message of any odd shape is ignored without a throw", async () => {
  const b = await ready();
  const odd = [null, undefined, 5, "x", [], { type: {} }, { type: "__proto__" }, { type: ["call"] }, { type: "constructor" }, JSON.parse('{"__proto__":{"resolver":true},"type":"x"}')];
  for (const m of odd) {
    for (const sender of [UI, tabSender(), {}]) assert.doesNotThrow(() => b.fire("runtime.onMessage", m, sender));
  }
  await b.settle();
  assert.deepEqual(b.engine, []);
});

// A job with a recipe of two steps, replaying in its tab.
async function replaying() {
  const b = await ready();
  const steps = [{ tag: "a", text: "Next", wait: 0 }, { tag: "a", text: "Go", wait: 0 }];
  const set = () => { b.Resolver.recipes["site.test"] = { steps, downloadWait: 0 }; };
  set();
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE });
  await b.settle();
  set(); // the fake engine's list replaced it
  const job = b.Resolver.jobs.get("d1|eth");
  assert.equal(job.mode, "replay");
  const tab = { id: job.tabId, url: PAGE };
  b.fire("tabs.onUpdated", job.tabId, { status: "complete" }, tab);
  await b.settle();
  b.engine.length = 0;
  b.calls.length = 0;
  return { b, job, from: { id: ID, tab } };
}
const content = (b, m, from) => b.Resolver.onContentMessage({ resolver: true, ...m }, from);

test("resolver messages from a tab that is not a job's tab change nothing", async () => {
  const { b, job } = await replaying();
  const before = JSON.stringify(job);
  const notes = b.calls.length;
  for (const m of [{ type: "clicked", index: 0 }, { type: "captcha" }, { type: "skip" }, { type: "recorded", step: {} }, { type: "notFound", index: 0 }]) {
    content(b, m, { id: ID, tab: { id: 424242 } });
    content(b, m, { id: ID }); // no tab
  }
  assert.equal(JSON.stringify(job), before);
  assert.equal(b.calls.length, notes);
});

test("a step index that is a string, negative, fractional or out of range is ignored", async () => {
  const { b, job, from } = await replaying();
  for (const index of ["0", "abc", -1, 0.5, 3, 99, 1e9, NaN, null, {}, [0]]) {
    for (const type of ["clicked", "notReady", "effect", "notFound"]) {
      assert.doesNotThrow(() => content(b, { type, index, kind: "x" }, from), `${type} ${String(index)}`);
    }
  }
  assert.equal(job.clicked, null);
  assert.ok(!job.done);
  assert.ok(!job.skipped);
});

test("a recorded step keeps only its four text fields, clipped, and a null or missing step is dropped", async () => {
  const b = await ready();
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE });
  await b.settle();
  const job = b.Resolver.jobs.get("d1|eth");
  assert.equal(job.mode, "record");
  const from = { id: ID, tab: { id: job.tabId, url: PAGE } };
  content(b, { type: "recorded", step: null }, from);
  content(b, { type: "recorded" }, from);
  content(b, { type: "recorded", step: "x" }, from);
  assert.equal(job.recorded.length, 0);
  const huge = { tag: "a", id: "i", text: "t".repeat(1e5), selector: "s", extra: "x", wait: 1, onclick: "alert(1)", ["__proto__"]: { polluted: 1 } };
  content(b, { type: "recorded", step: JSON.parse(JSON.stringify(huge).replace('"__proto__"', '"__proto__"')) }, from);
  assert.equal(job.recorded.length, 1);
  assert.deepEqual(Object.keys(job.recorded[0]).sort(), ["id", "selector", "tag", "text", "wait"]);
  assert.equal(job.recorded[0].text.length, 500);
  assert.equal({}.polluted, undefined);
  for (let i = 0; i < 200; i++) content(b, { type: "recorded", step: { tag: "a" } }, from);
  assert.equal(job.recorded.length, 50);
});

test("a recorded step lands on the job of the sender's tab only", async () => {
  const b = await ready();
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE });
  b.Engine.emit("resolve", { id: "d2", iface: "eth", ifaceName: "Ethernet", pageUrl: "https://other.test/x" });
  await b.settle();
  const [one, two] = [b.Resolver.jobs.get("d1|eth"), b.Resolver.jobs.get("d2|eth")];
  content(b, { type: "recorded", step: { tag: "a", id: "", text: "Go", selector: "a" }, job: "d2|eth", key: "d2|eth" }, { id: ID, tab: { id: one.tabId, url: PAGE } });
  assert.equal(one.recorded.length, 1);
  assert.equal(two.recorded.length, 0);
});

test("a page toggling its captcha raises the window and notifies once, not at every toggle", async () => {
  const { b, job, from } = await replaying();
  const notes = () => b.calls.filter((c) => c[0] === "notifications.create" && /captcha/.test(c[1].title)).length;
  const raised = () => b.calls.filter((c) => c[0] === "windows.update" && c[2].drawAttention).length;
  for (let i = 0; i < 20; i++) {
    content(b, { type: "captcha" }, from);
    content(b, { type: "captchaDone" }, from);
    await b.advance(1000);
  }
  assert.equal(notes(), 1);
  assert.equal(raised(), 1);
  assert.ok(!job.done);
  await b.advance(61000); // a captcha a minute later is a new one
  content(b, { type: "captcha" }, from);
  assert.equal(notes(), 2);
});
