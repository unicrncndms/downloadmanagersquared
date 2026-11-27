"use strict";

// What the background spends per navigation and per resolve: one request-header
// listener, capture leaving ordinary responses early, cookies copied in
// parallel, tabs judged on events, and the resolver's fence for heavy requests.

const test = require("node:test");
const assert = require("node:assert");
const { load } = require("./fake-background.js");

const PAGE = "https://site.test/get/1";

async function recording(b, extra = {}) {
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE, ...extra });
  await b.settle();
  return b.Resolver.jobs.get("d1|eth");
}

const engineCalls = (b, method) => b.engine.filter((c) => c.method === method).map((c) => c.params);

test("one request-header listener per document load keeps both the Cookie and the Referer", async () => {
  const b = load();
  await b.settle();
  assert.equal((b.listeners["webRequest.onBeforeSendHeaders"] || []).length, 0);
  const headers = [{ name: "Cookie", value: "a=1" }, { name: "Referer", value: "https://from.test/p" }];
  b.fire("webRequest.onSendHeaders", { requestId: "r1", url: "https://site.test/p", type: "main_frame", requestHeaders: headers });
  assert.equal(b.Capture.referers.get("https://site.test/p"), "https://from.test/p");
  assert.equal(b.get("SentCookies").take("r1"), "a=1");
  // An iframe's Referer is not a page's: only its Cookie is kept.
  b.fire("webRequest.onSendHeaders", { requestId: "r2", url: "https://ads.test/f", type: "sub_frame", requestHeaders: headers });
  assert.equal(b.Capture.referers.has("https://ads.test/f"), false);
  assert.equal(b.get("SentCookies").take("r2"), "a=1");
});

test("only a 200 or 206 response is capture's: a redirect or an error with a big file's headers is left alone", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const resp = (statusCode) => ({
    requestId: "x", url: "https://cdn.test/big.zip", method: "GET", statusCode, tabId: 5, type: "main_frame",
    responseHeaders: [{ name: "Content-Type", value: "application/zip" }, { name: "Content-Length", value: "900000000" }],
  });
  const fire = async (d) => (await Promise.all(b.fire("webRequest.onHeadersReceived", d)))[0];
  assert.deepEqual(await fire(resp(302)), {});
  assert.deepEqual(await fire(resp(404)), {});
  assert.deepEqual(await fire({ ...resp(200), responseHeaders: [{ name: "Content-Type", value: "text/html; charset=utf-8" }] }), {});
  assert.equal(engineCalls(b, "add").length, 0);
  assert.deepEqual(await fire(resp(200)), { cancel: true });
  await b.settle();
  assert.equal(engineCalls(b, "add").length, 1);
});

test("the magnet content script takes only the user's own clicks, never a page's a.click()", () => {
  const vm = require("node:vm");
  const src = require("node:fs").readFileSync(require.resolve("../content/magnet.js"), "utf8");
  let onClick, sent = [];
  class Element {}
  const ctx = {
    Element,
    document: { addEventListener: (type, f) => { if (type === "click") onClick = f; } },
    browser: { runtime: { sendMessage: (m) => { sent.push(m); return Promise.resolve(); } } },
  };
  vm.runInNewContext(src, ctx);
  const link = Object.assign(new Element(), { href: "magnet:?xt=urn:btih:abc", closest: () => link });
  const click = (isTrusted) => {
    const e = { isTrusted, button: 0, defaultPrevented: false, target: link, preventDefault() { this.prevented = true; }, stopPropagation() {} };
    onClick(e);
    return e;
  };
  const fake = click(false);
  assert.equal(sent.length, 0, "a page's own click reached DMS²");
  assert.ok(!fake.prevented, "the page's click is left to Firefox");
  click(true);
  assert.deepEqual(sent, [{ type: "magnet", url: "magnet:?xt=urn:btih:abc" }]);
});

test("a resolve copies its cookies in parallel", async () => {
  const login = (n) => ({ name: "c" + n, value: "v", domain: "site.test", hostOnly: true, path: "/", secure: true, httpOnly: false, session: true });
  const b = load({ cookieJar: { "firefox-default": Array.from({ length: 40 }, (_, i) => login(i)) } });
  let running = 0, peak = 0;
  b.browser.cookies.set = async () => { peak = Math.max(peak, ++running); await Promise.resolve(); running--; };
  await b.settle();
  assert.equal(await b.get("copyCookies")(PAGE, "firefox-default", "store-1"), 40);
  assert.equal(peak, 40);
  // A refused one is not counted and does not stop the rest.
  b.browser.cookies.set = async (c) => { if (c.name === "c3") throw new Error("no"); };
  assert.equal(await b.get("copyCookies")(PAGE, "firefox-default", "store-1"), 39);
});

test("a tab a replayed click opened is judged on its updates and once when its moment is up, not polled", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const job = await recording(b);
  job.mode = "replay";
  let gets = 0;
  let url = "";
  b.browser.tabs.get = async (id) => { gets++; return { id, url }; };
  b.fire("tabs.onCreated", { id: 900, openerTabId: job.tabId, windowId: job.windowId });
  await b.settle();
  await b.advance(20000);
  assert.ok(gets <= 3, `tabs.get ${gets} times`);
  assert.equal(b.calls.filter((c) => c[0] === "tabs.remove" && c[1] === 900).length, 1); // another site, no download: a pop-up ad
  assert.equal(b.Resolver.newTabs.size, 0);

  // A tab that turns out to be the same site is followed at once.
  url = "https://site.test/next";
  b.fire("tabs.onCreated", { id: 901, openerTabId: job.tabId, windowId: job.windowId });
  await b.settle();
  assert.equal(job.tabId, 901);
  assert.equal(b.Resolver.newTabs.size, 0);
});

test("a resolve's tab does not fetch media or fonts, nor does anyone else's, and a captcha page gets all it asks for", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const job = await recording(b);
  const ask = async (d) => (await Promise.all(b.fire("webRequest.onBeforeRequest", { tabId: job.tabId, url: "https://x.test/a", ...d })))[0];
  assert.deepEqual(await ask({ type: "media" }), { cancel: true });
  assert.deepEqual(await ask({ type: "font" }), { cancel: true });
  for (const type of ["image", "imageset", "stylesheet", "script", "sub_frame", "xmlhttprequest"]) assert.deepEqual(await ask({ type }), {}, type);
  // The user's own tabs are never touched.
  assert.deepEqual(await ask({ tabId: 5, type: "media" }), {});
  job.captcha = true;
  assert.deepEqual(await ask({ type: "media" }), {});
  assert.deepEqual(await ask({ type: "font" }), {});
});

test("a click with no effect yet is judged by one timer for the wait that is left, not re-armed", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const job = await recording(b);
  job.mode = "replay";
  b.Resolver.steps = () => [{ wait: 0 }];
  await Promise.all(b.fire("runtime.onMessage", { resolver: true, type: "clicked", index: 0 }, { tab: { id: job.tabId, url: PAGE } }));
  const at = job.clicked.at;
  await b.advance(500);
  b.Resolver.judgeClick(job);
  assert.equal(job.deadlines.effect.at, at + 2000);
});

test("the engine gets the Referer the browser sent, or the page origin, not the page query", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const page = "https://p.test/a?token=1";
  const ref = async (extra) => {
    await b.Capture.handOff({ url: "https://cdn.test/x.iso", pages: [page], cookie: "", ...extra });
    return engineCalls(b, "add").pop().referer;
  };
  assert.equal(await ref({}), "https://p.test/");
  assert.equal(await ref({ referer: "" }), "");
  assert.equal(await ref({ referer: "https://from.test/" }), "https://from.test/");
  b.fire("webRequest.onSendHeaders", { requestId: "r9", url: "https://cdn.test/x.iso", type: "main_frame", requestHeaders: [] });
  assert.equal(b.Capture.sentReferers.get("https://cdn.test/x.iso"), "");
});

test("page history is written to storage at most once a second, and not when nothing changed", async () => {
  const b = load();
  await b.settle();
  let n = 0;
  const set = b.browser.storage.session.set;
  b.browser.storage.session.set = (o) => { n++; return set(o); };
  const writes = () => n;
  const before = writes();
  for (let i = 0; i < 100; i++) b.Capture.recordPage(1, `https://site.test/p${i}`);
  await b.advance(1000);
  await b.settle();
  assert.equal(writes() - before, 1);
  b.Capture.recordPage(1, "https://site.test/p99");
  await b.advance(1000);
  await b.settle();
  assert.equal(writes() - before, 1);
});
