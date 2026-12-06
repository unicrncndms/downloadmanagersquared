"use strict";

// The resolver's jobs open only http(s) pages, take only the job's own download and never proxy the user's
// tabs; hostile or malformed recipes, ports and hosts change nothing else. Background tests against the fake browser.

const test = require("node:test");
const assert = require("node:assert/strict");
const { load } = require("./fake-background.js");

const PAGE = "https://site.test/get/1";
const engineCalls = (b, method) => b.engine.filter((c) => c.method === method).map((c) => c.params);
const named = (b, name) => b.calls.filter((c) => c[0] === name);
const same = (a, b, m) => assert.deepEqual(JSON.parse(JSON.stringify(a)), b, m); // across the vm realm

async function connected(opts) {
  const b = load(opts);
  await b.settle();
  b.connect();
  return b;
}

async function resolve(b, extra = {}) {
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE, ...extra });
  await b.settle();
  return b.Resolver.jobs.get(`${encodeURIComponent(extra.id || "d1")}|${encodeURIComponent(extra.iface || "eth")}`);
}

test("X-RESOLVER-OPEN: a landing page that is not http(s) opens no window and fails the resolve", async () => {
  for (const pageUrl of ["file:///C:/Windows/win.ini", "about:config", "data:text/html,<script>1</script>", "javascript:alert(1)", "", undefined, null, 5, {}, ["https://a.test/"], "chrome://settings", "view-source:https://a.test/", "ftp://a.test/f", "//a.test/x", "https:", "not a url"]) {
    const b = await connected();
    await resolve(b, { pageUrl });
    assert.equal(named(b, "windows.create").length, 0, String(pageUrl));
    assert.equal(b.Resolver.jobs.size, 0, String(pageUrl));
    assert.equal(engineCalls(b, "resolveFailed").length, 1, String(pageUrl));
  }
});

test("X-RESOLVER-OPEN: an http(s) landing page in any case opens its window", async () => {
  for (const pageUrl of ["https://site.test/a", "http://site.test/a", "HTTPS://SITE.TEST/a"]) {
    const b = await connected();
    await resolve(b, { pageUrl });
    assert.equal(named(b, "windows.create").length, 1, pageUrl);
  }
});

test("X-RESOLVER-OPEN: an interface name with |, quotes or & stays text in the container name and the job key", async () => {
  const b = await connected();
  const iface = 'e"|&th';
  b.Engine.state = { interfaces: [{ id: iface, present: true, socksPort: 5001 }] };
  const job = await resolve(b, { iface, ifaceName: 'My "LAN" | A&B' });
  assert.equal(job.key, `d1|${encodeURIComponent(iface)}`);
  assert.equal(named(b, "contextualIdentities.create")[0][1].name, 'DMS² · My "LAN" | A&B');
  same(b.Resolver.proxyFor({ tabId: job.tabId }), { type: "socks", host: "127.0.0.1", port: 5001, proxyDNS: true });
});

test("X-RESOLVER-OPEN: a cookieStore the browser refuses leaves the job opening its window, with no cookies copied", async () => {
  const b = await connected();
  b.browser.cookies.getAll = () => Promise.reject(new Error("Invalid cookie store id"));
  const job = await resolve(b, { cookieStore: { x: 1 } });
  assert.ok(job.windowId !== null);
  assert.equal(named(b, "cookies.set").length, 0);
});

// A job in the record mode: its window and tab exist.
const owned = async (b, extra) => ({ job: await resolve(b, extra), store: b.Resolver.containers.eth });
const headers = (b, job, d) => b.fire("webRequest.onHeadersReceived", { method: "GET", statusCode: 200, type: "main_frame", tabId: job.tabId, requestId: "r" + Math.random(), url: "https://cdn.test/f.bin", responseHeaders: [{ name: "Content-Type", value: "application/octet-stream" }, { name: "Content-Length", value: "5000000" }], ...d });

test("X-RESOLVER-LINK: a POST answer in a job tab is not the link, and its download is left to the browser", async () => {
  const b = await connected();
  const { job } = await owned(b);
  const r = await Promise.all(headers(b, job, { method: "POST", url: "https://site.test/post-file" }));
  same(r[0], {});
  await Promise.all(b.fire("downloads.onCreated", { id: 9, url: "https://site.test/post-file", totalBytes: 5e6, cookieStoreId: b.Resolver.containers.eth }));
  await b.settle();
  assert.equal(engineCalls(b, "resolved").length, 0);
  assert.equal(named(b, "downloads.cancel").length, 0, "the browser keeps its own copy");
  assert.ok(!job.done);
});

test("X-RESOLVER-LINK: pinned, a GET download on another site is the link", async () => {
  const b = await connected();
  const { job } = await owned(b);
  const r = await Promise.all(headers(b, job, { url: "https://other-cdn.test/f.bin" }));
  same(r[0], { cancel: true });
  await b.settle();
  assert.equal(engineCalls(b, "resolved")[0].url, "https://other-cdn.test/f.bin");
});

test("X-RESOLVER-LINK: pinned, an attachment with status 206 and no Content-Range is the link even when small", async () => {
  const b = await connected();
  const { job } = await owned(b);
  const r = await Promise.all(headers(b, job, { statusCode: 206, responseHeaders: [{ name: "Content-Disposition", value: "attachment; filename=a.zip" }, { name: "Content-Type", value: "application/zip" }] }));
  same(r[0], { cancel: true });
});

test("X-RESOLVER-LINK: a response that is not a download, or a status of 3xx or an error, is not the link", async () => {
  const b = await connected();
  const { job } = await owned(b);
  const text = [{ name: "Content-Type", value: "text/html" }];
  for (const d of [{ responseHeaders: text }, { statusCode: 302 }, { statusCode: 404 }, { responseHeaders: [{ name: "Content-Type", value: "application/octet-stream" }, { name: "Content-Length", value: "100" }] }]) {
    same(await Promise.all(headers(b, job, d)), [{}], JSON.stringify(d));
  }
  assert.equal(engineCalls(b, "resolved").length, 0);
});

test("X-RESOLVER-LINK: a second download after the job is done is not a second link", async () => {
  const b = await connected();
  const { job } = await owned(b);
  const tab = job.tabId;
  await Promise.all(headers(b, job, {}));
  await b.settle();
  assert.ok(job.done);
  assert.equal(engineCalls(b, "resolved").length, 1);
  await Promise.all(headers(b, { tabId: tab }, { url: "https://cdn.test/second.bin" }));
  await Promise.all(b.fire("downloads.onCreated", { id: 9, url: "https://cdn.test/second.bin", totalBytes: 5e6, tabId: tab }));
  await b.settle();
  assert.equal(engineCalls(b, "resolved").length, 1);
});

test("X-RESOLVER-LINK: a blob:, data:, ftp: or file: download in a job's container is not given to the engine as the link", async () => {
  for (const url of ["blob:https://site.test/1234", "data:application/zip;base64,AAAA", "ftp://site.test/f.zip", "file:///C:/x.zip", "javascript:1"]) {
    const b = await connected();
    const { job, store } = await owned(b);
    await Promise.all(b.fire("downloads.onCreated", { id: 9, url, totalBytes: 5, cookieStoreId: store }));
    await b.settle();
    assert.equal(engineCalls(b, "resolved").length, 0, url);
    assert.ok(job.done, url);
    assert.match(engineCalls(b, "resolveFailed")[0].error, /web address/, url);
  }
});

// ---- X-RECIPE ----
const R = require("../lib/recipe.js");
const C = require("../lib/capture-rules.js");
const ROUTE = require("../lib/route.js");

test("X-RECIPE: a recipe with steps missing, a string or not an array has no steps and throws nowhere", () => {
  for (const steps of [undefined, null, "abc", 5, {}, { length: 3 }]) {
    const recipe = { steps, downloadWait: 1000 };
    assert.equal(R.replayTimeout(recipe), R.budget(1000) + 60000, JSON.stringify(steps));
    assert.deepEqual(R.withMeasuredWaits(recipe, { steps: [10], download: 5 }), { ...recipe, steps: [], downloadWait: 5 });
    assert.deepEqual(R.mergeSteps(steps, 1, [{ text: "x" }]), [{ text: "x" }]);
  }
  assert.equal(R.replayTimeout(null), 60000 + R.budget(0));
  assert.equal(R.replayTimeout("x"), 60000 + R.budget(0));
});

test("X-RECIPE: a wait that is NaN, negative, huge or not a number counts as 0 or is capped", () => {
  assert.equal(R.budget(NaN), 15000);
  assert.equal(R.budget(-5000), 15000);
  assert.equal(R.budget("9"), 15000);
  assert.equal(R.budget(Infinity), 15000);
  assert.ok(R.budget(1e15) <= 2 * 10 * 60000 + 15000, "a huge wait is capped");
  assert.ok(R.replayTimeout({ steps: [{ wait: 1e15 }, { wait: -1 }], downloadWait: NaN }) < 2 ** 31);
});

test("X-RECIPE: a 1 MB selector in a recipe is replayed without a throw in the background", async () => {
  const b = await connected();
  b.shared.engineRecipes["site.test"] = { steps: [{ tag: "a", text: "Go", selector: "a".repeat(1 << 20), wait: 0 }], downloadWait: 0, learned: 1 };
  b.Engine.emit("recipes", b.shared.engineRecipes);
  const job = await resolve(b);
  assert.equal(job.mode, "replay");
  assert.equal(b.Resolver.steps(job).length, 1);
});

test("X-RECIPE: a malformed recipe from the engine or storage replays as one with no steps", async () => {
  for (const recipe of [{ steps: "abc" }, { steps: { length: 2 } }, "x", 5, [], { steps: [null, 5, { wait: "x" }] }]) {
    const b = await connected();
    b.shared.engineRecipes["site.test"] = recipe;
    b.Engine.emit("recipes", b.shared.engineRecipes);
    await b.settle();
    const job = await resolve(b);
    assert.ok(job, JSON.stringify(recipe));
    assert.ok(Array.isArray(b.Resolver.steps(job)), JSON.stringify(recipe));
    await b.advance(60 * 60000); // every deadline of the job runs: no throw
  }
});

test("X-RECIPE: host keys constructor, __proto__ and hasOwnProperty hit no prototype", async () => {
  for (const host of ["constructor", "__proto__", "hasOwnProperty", "toString", "valueOf"]) {
    const url = `http://${host}/get`;
    assert.equal(C.pageMenuFits(url, {}), false, host);
    assert.equal(C.pageMenuFits(url, { [host]: undefined }.constructor === Object ? JSON.parse("{}") : {}), false, host);
    assert.equal(C.stepBackFor({}, [url]), 1, host);
    assert.equal(C.stepBackFor(JSON.parse(`{"${host.toLowerCase()}": 3}`), [url]), 3, host);
    const b = await connected();
    // No recipe for this host: its first visit records, and nothing is inherited.
    const job = await resolve(b, { pageUrl: url });
    assert.equal(job.mode, "record", host);
    assert.equal(ROUTE.startChoice({ host, learn: false }, !!Object.create(null)[host], []), "record");
    // A recording on it is kept under its own name and changes no other host.
    job.recorded.push({ tag: "a", text: "Go", selector: "a", wait: 0 });
    b.Resolver.saveRecipe(job);
    assert.equal(Object.getPrototypeOf(b.Resolver.recipes) === Object.prototype || Object.getPrototypeOf(b.Resolver.recipes) === null, true, host);
    assert.equal(b.Resolver.recipes["other.test"], undefined, host);
    assert.equal(({}).steps, undefined, "Object.prototype is untouched");
  }
});

test("X-RECIPE: learning a step-back for a host named __proto__ or constructor changes no prototype", async () => {
  const b = await connected();
  for (const host of ["__proto__", "constructor"]) {
    b.Capture.pagesById.p1 = [`http://${host}/a`, `http://${host}/b`];
    b.Capture.learnStepBack("p1", `http://${host}/a`);
  }
  assert.equal(({}).constructor, Object);
  assert.equal(b.Capture.stepBacks["other.test"], undefined);
  assert.equal(C.stepBackFor(b.Capture.stepBacks, ["http://other.test/x"]), 1);
});

// ---- X-PROXY ----
test("X-PROXY: a socksPort that is a string, 0, negative, fractional, 22 or over 65535 is not used: the job's traffic is cancelled", async () => {
  for (const socksPort of ["5001", 65536, 22, 1023, -1, 1.5, NaN, null, {}, true]) {
    const b = await connected();
    b.Engine.state = { interfaces: [] }; // no other source of a port
    const job = await resolve(b, { socksPort });
    assert.equal(b.Resolver.portFor("eth"), 0, String(socksPort));
    same(b.Resolver.cancelUnrouted({ tabId: job.tabId }), { cancel: true }, String(socksPort));
    assert.equal(b.Resolver.proxyFor({ tabId: job.tabId }).port, 1, String(socksPort)); // the fence behind the cancel
  }
});

test("X-PROXY: the engine state's own port is checked the same way", () => {
  for (const socksPort of ["5001", 65536, 22, 0, -3, 2.5]) assert.equal(ROUTE.containerPort("eth", true, [{ id: "eth", present: true, socksPort }]), 0, String(socksPort));
  assert.equal(ROUTE.containerPort("eth", true, [{ id: "eth", present: true, socksPort: 5001 }]), 5001);
  assert.equal(ROUTE.containerPort("eth", true, [{ id: "eth", present: true, socksPort: 65535 }]), 65535);
});

test("X-PROXY: until the jobs are read back, proxyFor waits and then answers: the user's own tab is direct", async () => {
  const b = load();
  assert.equal(b.Resolver.loaded, false);
  const early = b.Resolver.proxyFor({ tabId: 5, cookieStoreId: "firefox-default" });
  assert.equal(typeof early.then, "function", "not answered before it is known who owns the request");
  b.connect();
  same(await early, { type: "direct" });
  assert.equal(b.Resolver.loaded, true);
});

test("X-PROXY: the user's own tab is never proxied, in any container but a DMS² one", async () => {
  const b = await connected();
  const job = await resolve(b);
  for (const d of [{ tabId: 5 }, { tabId: 5, cookieStoreId: "firefox-default" }, { tabId: 5, cookieStoreId: "firefox-container-1" }, { tabId: -1, windowId: 5 }, {}, undefined]) {
    same(b.Resolver.proxyFor(d || {}), { type: "direct" }, JSON.stringify(d));
    assert.equal(b.Resolver.ownerOf(d), null, JSON.stringify(d));
  }
  assert.ok(job);
});

test("X-PROXY: pinned, a tab the user opens in the job's own window is the job's: it goes through the job's line", async () => {
  // The ticket proposed the reverse; the window is DMS²'s own (minimized, in its container), so the rule fails closed.
  const b = await connected();
  const job = await resolve(b);
  b.fire("tabs.onCreated", { id: 950, windowId: job.windowId });
  assert.equal(b.Resolver.ownerOf({ tabId: 950, windowId: job.windowId }).job, job);
  assert.equal(b.Resolver.proxyFor({ tabId: 950, windowId: job.windowId }).port, 5001);
});

// ---- X-RESOLVER-POPUP ----
test("X-RESOLVER-POPUP: siteOf keeps different hosts of one family apart and an IP host whole", () => {
  assert.equal(C.siteOf("https://a.example.com/x"), C.siteOf("https://b.example.com/y"));
  assert.notEqual(C.siteOf("https://example.com/"), C.siteOf("https://example.org/"));
  assert.notEqual(C.siteOf("http://10.0.0.1/"), C.siteOf("http://192.168.0.1/"));
  assert.notEqual(C.siteOf("http://10.0.0.1/"), C.siteOf("http://10.9.0.1/"));
  assert.notEqual(C.siteOf("http://[::1]:8080/"), C.siteOf("http://[2001:db8::1]/"));
  assert.equal(C.siteOf("about:blank"), "");
  assert.equal(C.siteOf(""), "");
});

test("X-RESOLVER-POPUP: siteOf splits sites under a public suffix (co.uk, github.io), keeps a site's own subdomains together", () => {
  assert.notEqual(C.siteOf("https://evil.co.uk/"), C.siteOf("https://good.co.uk/"));
  assert.notEqual(C.siteOf("https://x.github.io/"), C.siteOf("https://y.github.io/"));
  assert.equal(C.siteOf("https://www.good.co.uk/"), C.siteOf("https://cdn.good.co.uk/"));
  assert.notEqual(C.siteOf("https://a.s3.amazonaws.com/"), C.siteOf("https://b.s3.amazonaws.com/"));
  assert.equal(C.siteOf("https://co.uk/"), "co.uk");
});

test("X-RESOLVER-POPUP: a tab another site opens in the job's window is closed after the grace; the same site's is kept", async () => {
  const { popupVerdict, POPUP_GRACE } = require("../lib/ready.js");
  assert.equal(popupVerdict({ openerSite: "site.test", site: "ads.example", age: 0, download: false }), "wait");
  assert.equal(popupVerdict({ openerSite: "site.test", site: "ads.example", age: POPUP_GRACE, download: false }), "close");
  assert.equal(popupVerdict({ openerSite: "site.test", site: "site.test", age: 0, download: false }), "keep");
  assert.equal(popupVerdict({ openerSite: "site.test", site: "ads.example", age: 0, download: true }), "keep");
});

// ---- X-SHIM ----
test("X-SHIM: fromUi takes this extension's own ui pages only, with Firefox and Chromium shaped senders", async () => {
  const b = await connected();
  const fromUi = b.get("fromUi");
  const id = b.browser.runtime.id;
  for (const base of ["moz-extension://x/", "chrome-extension://abcdefghijklmnopabcdefghijklmnop/"]) {
    b.browser.runtime.getURL = (p) => base + p;
    assert.equal(fromUi({ id, url: base + "ui/popup.html" }), true, base);
    assert.equal(fromUi({ id, url: base + "ui/settings.html#a", origin: base.slice(0, -1) }), true, base);
    assert.equal(fromUi({ id, url: base + "ui/handler.html#magnet:?xt=1" }), true, base);
    assert.equal(fromUi({ id, url: base + "uix/popup.html" }), false, base);
    assert.equal(fromUi({ id, url: base + "background/sw.js" }), false, base);
    assert.equal(fromUi({ id, url: "https://evil.test/ui/popup.html", origin: "https://evil.test" }), false, base);
    assert.equal(fromUi({ id, url: "https://evil.test/?" + base + "ui/", tab: { id: 3 } }), false, base);
    assert.equal(fromUi({ id: "other@x", url: base + "ui/popup.html" }), false, base);
    assert.equal(fromUi({ url: base + "ui/popup.html" }), false, base);
    assert.equal(fromUi({ id, origin: base.slice(0, -1) }), false, "a sender with no url (a worker): not a page");
    assert.equal(fromUi(undefined), false);
    assert.equal(fromUi(null), false);
  }
});

// ---- the bar's tokens ----
const A = require("../lib/accent.js");

test("X-RESOLVER-INJECT: the record bar's tokens are hex colors whatever the accent text is", async () => {
  const hex = /^#[0-9a-f]{6}$/;
  const bad = ["red; } body { display: none", "#fff; background: url(//evil.test/x)", "rgb(1,2,3); } * { x: y", "url(javascript:1)", "</style><script>1</script>", "#12345g", "var(--x)", { toString: () => "#fff" }, ["1);}", "2", "3"], 12, null, ""];
  for (const color of bad) {
    const t = A.accentTokens(color);
    if (t === null) continue;
    for (const scheme of [t.light, t.dark]) for (const k of ["accent", "accentSoft", "onAccent"]) assert.match(scheme[k], hex, `${JSON.stringify(color)} ${k}`);
  }
  // sendRecord falls back to the default when the accent can't be read, and sends only hex.
  for (const accent of bad) {
    const b = await connected();
    b.Engine.settings = { thresholdBytes: 1, accent };
    const job = await resolve(b);
    await b.Resolver.sendRecord(job);
    const sent = named(b, "tabs.sendMessage").map((c) => c[2]).find((m) => m && m.cmd === "record");
    assert.ok(sent, JSON.stringify(accent));
    for (const scheme of [sent.tokens.light, sent.tokens.dark]) for (const k of ["accent", "accentSoft", "onAccent"]) assert.match(scheme[k], hex, JSON.stringify(accent));
  }
});

// ---- X-RESOLVER-INJECT: resolver-content.js replays against a small fake DOM (no jsdom here; the rules, not CSS matching) ----
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

// elements: [{ tag, id, text, selector }] in document order; `selectors` says what querySelector returns, by selector text.
function pageWith(elements, { selectors = {}, tails = {}, throwOn = () => false } = {}) {
  const clicked = [];
  const els = elements.map((e) => ({
    tagName: e.tag.toUpperCase(), id: e.id || "", innerText: e.text, isConnected: true, disabled: false, value: "", title: "", e,
    getBoundingClientRect: () => ({ width: 10, height: 10, left: 0, top: 0 }),
    getAttribute: () => null, closest: () => null, contains: (x) => x === els.find((y) => y.e === e), scrollIntoView() {},
    click() { clicked.push(e); },
  }));
  const sent = [];
  let onMessage;
  const document = {
    title: "", documentElement: {},
    getElementById: (id) => els.find((x) => x.id === id) || null,
    querySelector: (sel) => {
      if (throwOn(sel)) throw new SyntaxError("not a valid selector");
      return selectors[sel] !== undefined ? els.find((x) => x.e === selectors[sel]) || null : null;
    },
    querySelectorAll: (sel) => tails[sel] ? els.filter((x) => tails[sel].includes(x.e)) : els.filter((x) => x.tagName.toLowerCase() === sel),
    elementFromPoint: () => null,
  };
  const ctx = vm.createContext({
    document, window: {}, Element: class {}, getComputedStyle: () => ({ visibility: "visible", display: "block", pointerEvents: "auto" }),
    setTimeout, clearTimeout, setInterval: () => 0, Date, console,
    browser: { runtime: { sendMessage: (m) => { sent.push(m); return Promise.resolve(); }, onMessage: { addListener: (f) => { onMessage = f; } } } },
  });
  for (const f of ["lib/ready.js", "resolver-content.js"]) vm.runInContext(fs.readFileSync(path.join(__dirname, "..", f), "utf8"), ctx, { filename: f });
  return { clicked, sent, replay: (step, budget = 0) => onMessage({ cmd: "replay", step, index: 0, budget }) };
}
const wait = (ms) => new Promise((r) => setTimeout(r, ms));

test("X-RESOLVER-INJECT: two elements with the same text: the recorded one (selector, then id) is clicked, not an ad before or after it", async () => {
  const ad = { tag: "a", text: "Download" }, real = { tag: "a", text: "Download" };
  const p = pageWith([ad, real], { selectors: { "a:nth-of-type(2)": real } });
  p.replay({ tag: "a", id: "", text: "Download", selector: "a:nth-of-type(2)" });
  await wait(60);
  assert.deepEqual(p.clicked, [real]);
});

test("X-RESOLVER-INJECT: pinned, with no selector hit the first same-tag element of that text in document order is clicked", async () => {
  const ad = { tag: "a", text: "Download" }, real = { tag: "a", text: "Download" };
  const p = pageWith([ad, real]);
  p.replay({ tag: "a", id: "", text: "Download", selector: "a:nth-of-type(2)" });
  await wait(60);
  assert.deepEqual(p.clicked, [ad]);
});

test("X-RESOLVER-INJECT: a path recorded in another browser (its first levels differ) finds the one element at the same tail, not the first of that text", async () => {
  const ad = { tag: "a", text: "Download", k: "ad" }, real = { tag: "a", text: "Download", k: "real" };
  const tail = "div:nth-of-type(2) > ul:nth-of-type(1) > li:nth-of-type(1) > a:nth-of-type(1)";
  const p = pageWith([ad, real], { tails: { [tail]: [real] } });
  p.replay({ tag: "a", id: "", text: "Download", selector: "body:nth-of-type(1) > div:nth-of-type(7) > " + tail });
  await wait(60);
  assert.deepEqual(p.clicked, [real]);
});

test("X-RESOLVER-INJECT: an element with another text, or another tag, is never clicked", async () => {
  const p = pageWith([{ tag: "a", text: "Free Download Now" }, { tag: "button", text: "Download" }], { selectors: { "a": undefined } });
  p.replay({ tag: "a", id: "", text: "Download", selector: "a" });
  await wait(60);
  assert.deepEqual(p.clicked, []);
  assert.deepEqual(p.sent.filter((m) => m.type === "notFound").length, 1);
});

test("X-RESOLVER-INJECT: a selector the page refuses, or one of 1 MB or with :has(), is a miss and no throw: the step reports notFound", async () => {
  for (const selector of ["a:has(> img[src*=x])", "a".repeat(1 << 20), "[[[", ":has(", "a, ".repeat(1000) + "b"]) {
    const p = pageWith([{ tag: "a", text: "Other" }], { throwOn: () => true });
    p.replay({ tag: "a", id: "", text: "Download", selector });
    await wait(60);
    assert.deepEqual(p.clicked, [], selector.slice(0, 20));
    assert.equal(p.sent.filter((m) => m.type === "notFound").length, 1, selector.slice(0, 20));
  }
});

test("X-RESOLVER-INJECT: a step with an id finds that element only when its text still matches", async () => {
  const other = { tag: "a", id: "dl", text: "Buy now" };
  const p = pageWith([other]);
  p.replay({ tag: "a", id: "dl", text: "Download", selector: "x" });
  await wait(60);
  assert.deepEqual(p.clicked, []);
});
