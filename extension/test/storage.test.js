"use strict";

// What the extension keeps in the browser. Malformed stored values fall back to safe defaults, a private
// window's pages are never written to the profile, the landing-page chains are capped, and the landing page stays on the
// site of the page that started the download.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { load } = require("./fake-background.js");

const engineCalls = (b, method) => b.engine.filter((c) => c.method === method).map((c) => c.params);
const fresh = (local = {}, session = {}) => ({ local, session, windows: new Map(), nextId: { v: 100 } });
const settled = (p) => Promise.race([p.then(() => true), new Promise((r) => setTimeout(() => r(false), 500))]);

// ---- X-STORAGE ----
test("X-STORAGE: stored resolver jobs that miss tabs, have tabs that are not an array or lack the rest are dropped, and ready settles", async () => {
  const ok = { key: "d1|eth", id: "d1", iface: "eth", pageUrl: "https://s.test/p", windowId: null, tabs: [], deadlines: {}, mode: "waiting" };
  const bad = [
    { ...ok, key: "a|b", tabs: undefined }, { ...ok, key: "a|c", tabs: "abc" }, { ...ok, key: "a|d", tabs: { length: 1 } },
    { ...ok, key: "a|e", deadlines: undefined }, { ...ok, key: "a|f", pageUrl: "file:///x" }, { ...ok, key: 5 }, null, 7, "x", [],
  ];
  for (const saved of [[...bad, ok], "not an array", { a: 1 }, null, 5]) {
    const b = load({ shared: fresh({}, { resolverJobs: saved }) });
    assert.equal(await settled(b.Resolver.ready), true, JSON.stringify(saved).slice(0, 40));
    for (const k of ["a|b", "a|c", "a|d", "a|e", "a|f"]) assert.equal(b.Resolver.jobs.has(k), false, k);
    assert.equal(b.Resolver.jobs.size, Array.isArray(saved) ? 1 : 0);
  }
});

test("X-STORAGE: stored containers and recipes of the wrong type give none", async () => {
  for (const containers of ["abc", ["x"], 5, null]) {
    const b = load({ shared: fresh({ containers, recipes: "abc" }) });
    assert.equal(await settled(b.Resolver.ready), true);
    assert.deepEqual(Object.keys(b.Resolver.containers), []);
    assert.deepEqual(Object.keys(b.Resolver.recipes), []);
    assert.equal(b.browser.contextualIdentities.remove && b.calls.filter((c) => c[0] === "contextualIdentities.remove").length, 0, "no remove of a garbage id");
  }
  const b = load({ shared: fresh({ recipes: [{ steps: [] }] }) });
  await b.settle();
  assert.deepEqual(Object.keys(b.Resolver.recipes), [], "an array is no recipe list");
});

test("X-STORAGE: stored pagesById, stepBacks and tabHistory that are malformed are cleaned, not thrown on", async () => {
  const b = load({ shared: fresh({ pagesById: { a: "str", b: ["https://s.test/1", 5, null], c: { 0: "x" }, d: ["https://s.test/2"] }, stepBacks: [1, 2] }, { tabHistory: { 1: "abc", 2: ["https://s.test/h", 9], 3: null } }) });
  await b.settle();
  await b.Capture.stored;
  await b.Capture.historyRead;
  assert.deepEqual(JSON.parse(JSON.stringify(b.Capture.pagesById)), { b: ["https://s.test/1"], d: ["https://s.test/2"] });
  assert.deepEqual(JSON.parse(JSON.stringify(b.Capture.stepBacks)), {});
  assert.deepEqual([...b.Capture.history.keys()], [2]);
  assert.deepEqual(b.Capture.history.get(2), ["https://s.test/h"]);
  for (const stored of [{ pagesById: "x", stepBacks: "y" }, { pagesById: null }, { pagesById: 5, stepBacks: 5 }]) {
    const c = load({ shared: fresh(stored) });
    await c.settle();
    assert.deepEqual(JSON.parse(JSON.stringify(c.Capture.pagesById)), {});
  }
});

test("X-STORAGE: localStorage dms.list and dms.settings with odd JSON give no saved place", () => {
  const src = fs.readFileSync(path.join(__dirname, "..", "ui", "common.js"), "utf8");
  const store = {};
  const ctx = vm.createContext({ localStorage: { getItem: (k) => (k in store ? store[k] : null), setItem: (k, v) => { store[k] = v; } }, document: { getElementById: () => null }, window: {}, addEventListener() {}, MutationObserver: class { observe() {} }, matchMedia: () => ({ matches: false, addEventListener() {} }), console });
  vm.runInContext(src + "\n;globalThis.recall = recall; globalThis.remember = remember;", ctx);
  for (const raw of ["{", "", "null", "5", "\"x\"", "[1,2]", "true", "{\"top\":", "\u0000"]) {
    store["dms.list"] = raw;
    assert.equal(ctx.recall("list"), null, JSON.stringify(raw));
  }
  store["dms.list"] = "{\"top\":3,\"detail\":\"d1\"}";
  assert.equal(ctx.recall("list").top, 3);
  ctx.remember("list", { top: 1 });
  assert.equal(JSON.parse(store["dms.list"]).top, 1);
  ctx.localStorage.getItem = () => { throw new Error("denied"); };
  assert.equal(ctx.recall("list"), null);
});

// ---- P-REST-EXT, P-XFER-HISTORY, P-XFER-PRIVATE ----
const take = async (b, n, item) => {
  await Promise.all(b.fire("downloads.onCreated", { id: n, url: `https://cdn.test/f${n}.iso`, referrer: `https://site.test/p${n}`, totalBytes: 200e6, filename: `f${n}.iso`, ...item }));
  await b.settle();
};

test("P-REST-EXT, P-XFER-PRIVATE: the pages of a download from a private window are kept in memory only, never written to storage.local", async () => {
  const b = load();
  await b.settle();
  b.connect();
  await take(b, 1, {});
  await take(b, 2, { incognito: true });
  await take(b, 3, { cookieStoreId: "firefox-private" });
  await take(b, 4, {});
  const stored = Object.keys(b.shared.local.pagesById);
  assert.equal(stored.length, 2, "only the two normal downloads are stored");
  const ids = engineCalls(b, "add").length;
  assert.equal(ids, 4);
  // The private ones are still known in memory, for the resolver's Back button.
  assert.equal(Object.keys(b.Capture.pagesById).length, 4);
  assert.equal(JSON.stringify(b.shared.local).includes("site.test/p2"), false);
  assert.equal(JSON.stringify(b.shared.local).includes("site.test/p3"), false);
  assert.equal(JSON.stringify(b.shared.local).includes("site.test/p4"), true);
});

test("P-REST-EXT, P-XFER-PRIVATE: a private window's context-menu download and header capture are kept out of storage too", async () => {
  const b = load();
  await b.settle();
  b.connect();
  await Promise.all(b.fire("contextMenus.onClicked", { menuItemId: "dms-link", linkUrl: "https://cdn.test/a.zip", pageUrl: "https://site.test/secret" }, { id: 1, url: "https://site.test/secret", incognito: true }));
  await Promise.all(b.fire("webRequest.onHeadersReceived", { method: "GET", statusCode: 200, type: "main_frame", tabId: 5, requestId: "r1", url: "https://cdn.test/b.bin", originUrl: "https://site.test/secret2", incognito: true, responseHeaders: [{ name: "Content-Type", value: "application/octet-stream" }, { name: "Content-Length", value: "200000000" }] }));
  await b.settle();
  assert.equal(engineCalls(b, "add").length, 2);
  assert.equal(JSON.stringify(b.shared.local).includes("secret"), false);
});

test("P-XFER-HISTORY: the landing-page chains are capped at 50, the oldest first out", async () => {
  const b = load();
  await b.settle();
  b.connect();
  for (let i = 1; i <= 60; i++) await take(b, i, {});
  const keys = Object.keys(b.shared.local.pagesById);
  assert.equal(keys.length, 50);
  assert.ok(!keys.includes("d2") && keys.includes("d61"));
});

test("P-XFER-PRIVATE: a download from a private window tells the engine so, which keeps it in memory only", async () => {
  const b = load();
  await b.settle();
  b.connect();
  b.Capture.handOff({ url: "https://cdn.test/p.bin", pageUrl: "https://site.test/p", incognito: true });
  b.Capture.handOff({ url: "https://cdn.test/n.bin", pageUrl: "https://site.test/n" });
  await b.settle();
  const adds = engineCalls(b, "add");
  assert.equal(adds.find((a) => a.url.endsWith("p.bin")).private, true);
  assert.equal(adds.find((a) => a.url.endsWith("n.bin")).private, undefined);
});

test("P-XFER-PRIVATE: a magnet or ftp link clicked in a private window, or sent by its protocol handler tab, is private too", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const priv = { tab: { id: 7, incognito: true, url: "https://site.test/p" } };
  const open = { tab: { id: 8, incognito: false, url: "https://site.test/n" } };
  const m = (n) => `magnet:?xt=urn:btih:${String(n).repeat(40)}`;
  await Promise.all([
    ...b.fire("runtime.onMessage", { type: "magnet", url: m(1) }, priv),
    ...b.fire("runtime.onMessage", { type: "magnet", url: m(2), handler: true }, priv),
    ...b.fire("runtime.onMessage", { type: "ftp", url: "ftp://h.test/p.iso", handler: true }, priv),
    ...b.fire("runtime.onMessage", { type: "magnet", url: m(3) }, open),
    ...b.fire("runtime.onMessage", { type: "ftp", url: "ftp://h.test/n.iso" }, open),
  ]);
  await b.settle();
  const adds = engineCalls(b, "add");
  for (const u of [m(1), m(2), "ftp://h.test/p.iso"]) assert.equal(adds.find((a) => a.url === u).private, true, u);
  for (const u of [m(3), "ftp://h.test/n.iso"]) assert.equal(adds.find((a) => a.url === u).private, undefined, u);
});

// ---- X-NAV ----
const nav = (b, tabId, url) => b.fire("webNavigation.onCommitted", { frameId: 0, tabId, url });
const headers = (b, d) => Promise.all(b.fire("webRequest.onHeadersReceived", { method: "GET", statusCode: 200, type: "main_frame", tabId: 5, requestId: "n" + Math.random(), url: "https://cdn.test/f.bin", responseHeaders: [{ name: "Content-Type", value: "application/octet-stream" }, { name: "Content-Length", value: "200000000" }], ...d }));

test("X-NAV: a Referer from another site never becomes the landing page: it stays on the site of the page that started the download", async () => {
  const b = load();
  await b.settle();
  b.connect();
  b.fire("webRequest.onSendHeaders", { requestId: "p1", type: "main_frame", url: "https://evil.test/page", requestHeaders: [{ name: "Referer", value: "https://victim.test/account?token=SECRET" }] });
  nav(b, 5, "https://evil.test/page");
  await headers(b, { originUrl: "https://evil.test/page" });
  await b.settle();
  const add = engineCalls(b, "add")[0];
  assert.equal(add.pageUrl, "https://evil.test/page");
  assert.ok(!JSON.stringify(add).includes("SECRET") || add.referer === undefined);
  // Even with a recorded step-back of 5, the chain is not walked into another site.
  b.Capture.stepBacks["evil.test"] = 5;
  assert.equal(b.Capture.landingPage(["https://victim.test/account", "https://evil.test/a", "https://evil.test/page"]), "https://evil.test/a");
});

test("X-NAV: pinned, a pushState that ends the pages on another URL of the page is the last page and the landing page", async () => {
  const b = load();
  await b.settle();
  b.connect();
  nav(b, 5, "https://site.test/list");
  b.fire("webNavigation.onHistoryStateUpdated", { frameId: 0, tabId: 5, url: "https://site.test/list?step=2" });
  b.fire("webNavigation.onHistoryStateUpdated", { frameId: 1, tabId: 5, url: "https://ads.test/frame" }); // a frame's change is not the tab's
  nav(b, 5, "javascript:1");
  await headers(b, { originUrl: "https://site.test/list" });
  await b.settle();
  assert.deepEqual([...b.Capture.history.get(5)], ["https://site.test/list", "https://site.test/list?step=2"]);
  assert.equal(engineCalls(b, "add")[0].pageUrl, "https://site.test/list", "one step back, on the same site");
});

test("X-NAV: restored tabHistory with values that are not arrays of strings is ignored", async () => {
  const b = load({ shared: fresh({}, { tabHistory: { 5: "https://evil.test/", 6: { 0: "x" }, 7: [1, null, "https://site.test/ok"] } }) });
  await b.settle();
  await b.Capture.historyRead;
  assert.equal(b.Capture.history.has(5), false);
  assert.equal(b.Capture.history.has(6), false);
  assert.deepEqual(b.Capture.history.get(7), ["https://site.test/ok"]);
});

// ---- P-XFER-RECIPE ----
test("P-XFER-RECIPE: the engine syncs both families, and Firefox uses its own key for replay", async () => {
  const shared = fresh();
  const a = load({ shared });
  await a.settle();
  a.connect();
  await a.Resolver.putRecipe("site.test", { steps: [{ tag: "a", text: "Go" }], downloadWait: 0, learned: 5 });
  await a.settle();
  shared.engineRecipes["site.test~chromium"] = { steps: [{ tag: "button", text: "Chrome" }], learned: 7 };
  // Another browser's background on the same engine sees it on connect.
  const other = load({ shared: { ...fresh(), engineRecipes: shared.engineRecipes } });
  await other.settle();
  other.connect();
  await other.Resolver.syncRecipes();
  await other.settle();
  assert.deepEqual(Object.keys(other.Resolver.recipes), ["site.test", "site.test~chromium"]);
  assert.equal(other.Resolver.steps({ host: "site.test" })[0].text, "Go");
  assert.equal(other.Resolver.steps({ host: "site.test~chromium" }).length, 0);
  other.Resolver.putRecipe("site.test~chromium", { steps: [], learned: 10 });
  assert.equal(shared.engineRecipes["site.test~chromium"].learned, 7);
  // And a recipe the engine does not hold is not invented from this browser's old copy: the engine's list is the one used.
  assert.equal(JSON.stringify(a.shared.engineRecipes["site.test"].steps), JSON.stringify([{ tag: "a", text: "Go" }]));
});
