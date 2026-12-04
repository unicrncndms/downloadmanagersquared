"use strict";

// The background with only the install's permissions, and as the Settings switches grant and revoke the rest
// (lib/permissions.js): features start and stop with the grant, and nothing calls an API that isn't there.

const test = require("node:test");
const assert = require("node:assert/strict");
const { load } = require("./fake-background.js");

const NONE = { permissions: ["nativeMessaging", "downloads", "storage", "contextMenus", "notifications", "contextualIdentities", "theme", "menus"], origins: [] };
const LOGINS = { permissions: ["cookies", "webRequest"], origins: ["<all_urls>"] };
const TAKEOVER = { permissions: ["webRequest", "webRequestBlocking"], origins: ["<all_urls>"] };
const PERIP = { permissions: ["proxy", "tabs", "webNavigation"], origins: [] };
const named = (b, name) => b.calls.filter((c) => c[0] === name);
const count = (b, name) => (b.listeners[name] || []).length;

test("installed with the basic set: downloads are taken over, no webRequest, proxy or navigation listener exists", async () => {
  const b = load({ granted: NONE });
  await b.settle();
  b.connect();
  assert.equal(b.get("canBlock()"), false);
  assert.equal(b.Resolver.canResolve(), false);
  for (const n of ["webRequest.onHeadersReceived", "webRequest.onSendHeaders", "webRequest.onBeforeRequest", "proxy.onRequest", "webNavigation.onCommitted"]) assert.equal(count(b, n), 0, n);
  assert.equal(count(b, "downloads.onCreated"), 1);
  assert.equal(b.Resolver.loaded, true);
  // A browser download is handed off from downloads.onCreated, with no cookies: there is no cookies API.
  await Promise.all(b.fire("downloads.onCreated", { id: 1, url: "https://cdn.test/big.iso", referrer: "https://site.test/p", totalBytes: 200e6, filename: "big.iso" }));
  await b.settle();
  const add = b.engine.find((c) => c.method === "add").params;
  assert.equal(add.url, "https://cdn.test/big.iso");
  assert.equal(add.cookie, "");
  assert.equal(add.referer, "https://site.test/p");
  assert.equal(named(b, "cookies.getAll").length, 0);
});

test("the context menu works without tab.url: the click's page is used", async () => {
  const b = load({ granted: NONE });
  await b.settle();
  b.connect();
  await Promise.all(b.fire("contextMenus.onClicked", { menuItemId: "dms-link", linkUrl: "https://cdn.test/f.zip", pageUrl: "https://site.test/p" }, { id: 3 }));
  await b.settle();
  assert.equal(b.engine.find((c) => c.method === "add").params.pageUrl, "https://site.test/p");
});

test("Logged-in downloads alone reads request headers and cookies with no early takeover", async () => {
  const b = load({ granted: { permissions: [...NONE.permissions, ...LOGINS.permissions], origins: LOGINS.origins } });
  assert.equal(count(b, "webRequest.onHeadersReceived"), 0, "webRequest alone doesn't imply the blocking grant");
  await b.settle();
  b.connect();
  assert.equal(b.get("canBlock()"), false);
  assert.equal(count(b, "webRequest.onHeadersReceived"), 0);
  assert.equal(count(b, "webRequest.onSendHeaders"), 1);
  assert.equal(count(b, "webNavigation.onCommitted"), 0, "history is per-IP links'");
  assert.equal(b.Resolver.canResolve(), false);
  // Cookies are read again for a download that passed no request.
  await Promise.all(b.fire("downloads.onCreated", { id: 2, url: "https://cdn.test/b.iso", totalBytes: 200e6, filename: "b.iso" }));
  await b.settle();
  assert.ok(named(b, "cookies.getAll").length > 0);
  await b.revoke(LOGINS);
  assert.equal(b.get("canBlock()"), false);
  assert.equal(count(b, "webRequest.onHeadersReceived"), 0);
  assert.equal(count(b, "webRequest.onSendHeaders"), 0);
});

test("early takeover alone cancels at response headers without forwarding cookies; revoking blocking restores basic capture", async () => {
  const b = load({ granted: NONE });
  await b.settle();
  b.connect();
  const hook = "webRequest.onHeadersReceived";
  const url = "https://cdn.test/early.iso";
  const response = {
    method: "GET", statusCode: 200, type: "main_frame", url, requestId: "early", tabId: 5,
    responseHeaders: [{ name: "Content-Type", value: "application/octet-stream" }, { name: "Content-Length", value: "200000000" }],
  };
  await b.grant({ permissions: TAKEOVER.permissions });
  assert.equal(count(b, hook), 0, "also needs host access");
  await b.grant({ origins: TAKEOVER.origins });
  assert.equal(count(b, hook), 1);
  assert.equal(count(b, "webRequest.onSendHeaders"), 0);
  const [result] = await Promise.all(b.fire(hook, response));
  assert.equal(result.cancel, true);
  await b.settle();
  const adds = () => b.engine.filter((c) => c.method === "add").map((c) => c.params);
  assert.equal(adds()[0].url, url);
  assert.equal(adds()[0].cookie, "");
  const removed = b.revoke({ permissions: ["webRequestBlocking"] });
  assert.equal(b.Capture.onHeaders(response).cancel, undefined, "revocation takes effect before the next grant read");
  await removed;
  assert.equal(count(b, hook), 0);
  const fallback = "https://cdn.test/fallback.iso";
  await Promise.all(b.fire("downloads.onCreated", { id: 2, url: fallback, totalBytes: 200e6, filename: "fallback.iso" }));
  await b.settle();
  assert.deepEqual(adds().map((p) => p.url), [url, fallback]);
});

test("Per-IP links on: the resolver starts and the engine is told again; off, it stops and the engine is told", async () => {
  const b = load({ granted: NONE });
  await b.settle();
  b.connect();
  const hellos = () => b.engine.filter((c) => c.method === "hello").map((c) => c.params.resolves);
  await b.grant(LOGINS);
  assert.equal(b.Resolver.active, false, "logins alone is no resolver");
  await b.grant(PERIP);
  assert.equal(b.Resolver.active, false, "the resolver needs blocking access for its fence");
  await b.grant(TAKEOVER);
  assert.equal(b.Resolver.canResolve(), true);
  assert.equal(b.Resolver.active, true);
  assert.equal(count(b, "webNavigation.onCommitted"), 1);
  assert.equal(hellos().at(-1), true);
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: "https://site.test/get/1" });
  await b.settle();
  const job = b.Resolver.jobs.get("d1|eth");
  assert.ok(job, "a resolve runs");
  await b.revoke(PERIP);
  assert.equal(b.Resolver.active, false);
  assert.equal(b.Resolver.jobs.size, 0, "its job ended");
  assert.equal(count(b, "webNavigation.onCommitted"), 0);
  assert.equal(hellos().at(-1), false);
});

test("turning logins off while per-IP is on takes both away", async () => {
  const b = load({ granted: NONE });
  await b.settle();
  b.connect();
  await b.grant(LOGINS);
  await b.grant(TAKEOVER);
  await b.grant(PERIP);
  await b.revoke({ permissions: ["cookies", ...PERIP.permissions] });
  assert.equal(b.Resolver.active, false);
  assert.equal(b.get("canBlock()"), true, "takeover stays on independently");
  assert.equal(count(b, "proxy.onRequest"), 0);
});

test("a grant that survives the update starts the fence at once and capture after the grant read", async () => {
  const b = load(); // all granted
  assert.equal(count(b, "webRequest.onHeadersReceived"), 0);
  assert.equal(count(b, "proxy.onRequest"), 1);
  await b.settle();
  assert.equal(count(b, "webRequest.onHeadersReceived"), 1);
  assert.equal(b.Resolver.active, true);
});

test("Chromium: the magnet content script is registered while its switch is on, once, in every frame, and removed with it", async () => {
  const basic = { permissions: ["downloads"], origins: [] };
  const b = load({ chromium: true, granted: basic });
  await b.settle();
  assert.equal(b.shared.registeredScripts.size, 0);
  b.browser.tabs.query = async () => [{ id: 7 }];
  await b.grant({ permissions: ["scripting"], origins: ["<all_urls>"] });
  await b.settle();
  const s = b.shared.registeredScripts.get("dms-magnet");
  assert.deepEqual([...s.js], ["lib/browser-shim.js", "content/magnet.js"]);
  assert.equal(s.allFrames, true);
  assert.equal(s.runAt, "document_idle");
  const [[, injected]] = named(b, "scripting.executeScript");
  assert.equal(injected.target.tabId, 7);
  assert.equal(injected.target.allFrames, true);
  // A restart of the worker finds it there and doesn't register it twice.
  const b2 = load({ chromium: true, shared: b.shared, granted: { permissions: ["downloads", "scripting"], origins: ["<all_urls>"] } });
  await b2.settle();
  assert.equal(b2.calls.filter((c) => c[0] === "scripting.registerContentScripts").length, 0);
  assert.equal(named(b2, "scripting.executeScript").length, 0, "waking keeps the installed scripts");
  b2.browser.tabs.query = async () => [{ id: 7 }];
  await Promise.all(b2.fire("runtime.onInstalled", { reason: "update" }));
  assert.equal(named(b2, "scripting.executeScript").length, 1, "an update reinjects into already-open tabs");
  // Host access taken away: unregistered.
  await b2.revoke({ origins: ["<all_urls>"] });
  await b2.settle();
  assert.equal(b2.shared.registeredScripts.size, 0);
});

test("Firefox never registers a content script: magnet and ftp links go through protocol_handlers", async () => {
  const b = load();
  await b.settle();
  assert.equal(named(b, "scripting.registerContentScripts").length, 0);
});

test("a magnet link from Firefox's handler page is taken without giving it back to the tab; a content script's is given back", async () => {
  const b = load();
  await b.settle();
  b.connect();
  b.Engine.call = () => Promise.reject(new Error("no engine"));
  const UI = { id: "dms@test", url: "moz-extension://x/ui/handler.html", tab: { id: 8 } };
  await Promise.all(b.fire("runtime.onMessage", { type: "magnet", url: "magnet:?xt=urn:btih:abc", handler: true }, UI));
  await Promise.all(b.fire("runtime.onMessage", { type: "magnet", url: "magnet:?xt=urn:btih:def" }, { tab: { id: 9 } }));
  await b.settle();
  const updated = named(b, "tabs.update");
  assert.equal(updated.length, 1);
  assert.equal(updated[0][1], 9);
});

test("after an update that lost the grants the popup is told once; a kept grant, a new install and a later update say nothing", async () => {
  const notice = (b) => b.shared.local.accessNotice;
  const lost = load({ granted: NONE });
  await lost.settle();
  await Promise.all(lost.fire("runtime.onInstalled", { reason: "update", previousVersion: "1.1.0" }));
  await lost.settle();
  assert.equal(notice(lost), "lost");
  const kept = load();
  await kept.settle();
  await Promise.all(kept.fire("runtime.onInstalled", { reason: "update", previousVersion: "1.1.0" }));
  await kept.settle();
  assert.equal(notice(kept), "none");
  const fresh = load({ granted: NONE });
  await fresh.settle();
  await Promise.all(fresh.fire("runtime.onInstalled", { reason: "install" }));
  await fresh.settle();
  assert.equal(notice(fresh), "none");
  await Promise.all(lost.fire("runtime.onInstalled", { reason: "update" }));
  await lost.settle();
  assert.equal(notice(lost), "lost", "an update after the first doesn't decide again");
});

test("the page access switches over browser.permissions: turning on asks for the whole set, off gives back only what nothing else needs", async () => {
  const P = require("../lib/permissions.js");
  globalThis.PermissionSwitches = P;
  const { pickHost } = require("../ui/host.js");
  const m = { manifest_version: 2, version: "1", optional_permissions: ["cookies", "webRequest", "webRequestBlocking", "proxy", "tabs", "webNavigation", "<all_urls>"], browser_specific_settings: { gecko: { data_collection_permissions: { optional: ["websiteActivity", "websiteContent"] } } } };
  const granted = { permissions: ["downloads"], origins: [] };
  const asked = [], removed = [];
  const add = (r) => { for (const k of ["permissions", "origins"]) for (const x of r[k] || []) if (!granted[k].includes(x)) granted[k].push(x); };
  const browser = {
    runtime: { getManifest: () => m, sendMessage() {}, connect() {} },
    permissions: {
      getAll: async () => JSON.parse(JSON.stringify(granted)),
      request: async (r) => { asked.push(r); add(r); return true; },
      remove: async (r) => { removed.push(r); for (const k of ["permissions", "origins"]) granted[k] = granted[k].filter((x) => !(r[k] || []).includes(x)); return true; },
      onAdded: { addListener() {}, removeListener() {} }, onRemoved: { addListener() {}, removeListener() {} },
    },
    storage: { local: { get: async () => ({}), set: async () => {} } },
  };
  const host = pickHost({ browser, navigator: {} });
  let s = await host.pageAccess.set("perip", true);
  assert.deepEqual(asked[0].origins, ["<all_urls>"]);
  assert.ok(asked[0].permissions.includes("proxy") && asked[0].permissions.includes("cookies"));
  assert.deepEqual([...asked[0].data_collection].sort(), ["websiteActivity", "websiteContent"]);
  assert.deepEqual(s, { names: ["logins", "perip", "takeover"], on: ["logins", "perip", "takeover"] });
  s = await host.pageAccess.set("takeover", false);
  assert.deepEqual(s.on, ["logins"]);
  assert.deepEqual([...removed[0].permissions].sort(), ["proxy", "tabs", "webNavigation", "webRequestBlocking"]);
  assert.equal(removed[0].origins, undefined, "logins still needs <all_urls>");
  s = await host.pageAccess.set("logins", false);
  assert.deepEqual(s.on, []);
  assert.deepEqual(removed[1].origins, ["<all_urls>"]);
  delete globalThis.PermissionSwitches;
});

test("the Firefox handler page sends a magnet link at once, but an ftp link only after the user confirms", async () => {
  const vm = require("node:vm");
  const src = require("node:fs").readFileSync(require.resolve("../ui/handler.js"), "utf8");
  const run = (hash, type = "navigate") => {
    const sent = [], removed = [], els = {};
    const get = (id) => els[id] || (els[id] = { hidden: true, textContent: "" });
    const location = { hash, pathname: "/ui/handler.html", search: "" };
    const ctx = {
      location, decodeURIComponent, document: { getElementById: get },
      history: { replaceState: (state, title, url) => { assert.equal(url, location.pathname); location.hash = ""; } },
      performance: { getEntriesByType: () => [{ type }] },
      browser: { runtime: { sendMessage: async (m) => { assert.equal(location.hash, ""); sent.push(m); } }, tabs: { getCurrent: async () => ({ id: 5 }), remove: (id) => removed.push(id) } },
    };
    vm.runInNewContext(src, ctx);
    return { sent, removed, els, location };
  };
  const tick = () => new Promise((r) => setImmediate(r));
  const hash = "#" + encodeURIComponent("magnet:?xt=urn:btih:abc");
  const m = run(hash);
  await tick();
  assert.equal(m.sent.length, 1);
  assert.deepEqual(m.removed, [5]);
  for (const replay of [run(m.location.hash), run(hash, "reload"), run(hash, "back_forward")]) {
    await tick();
    assert.equal(replay.sent.length, 0);
    assert.deepEqual(replay.removed, [5]);
  }
  const f = run("#" + encodeURIComponent("ftp://host.test/big.iso"));
  await tick();
  assert.equal(f.sent.length, 0, "nothing reaches the engine before the confirm");
  assert.equal(f.els.ask.hidden, false);
  assert.equal(f.els.link.textContent, "ftp://host.test/big.iso");
  f.els.go.onclick();
  f.els.go.onclick();
  await tick();
  assert.equal(f.sent.length, 1);
  assert.equal(f.sent[0].type, "ftp");
  const c = run("#" + encodeURIComponent("ftp://host.test/x"));
  await tick();
  c.els.cancel.onclick();
  await tick();
  assert.equal(c.sent.length, 0);
  assert.deepEqual(c.removed, [5]);
});

test("Chromium with Logged-in downloads: headers are read, nothing blocks", async () => {
  const b = load({ chromium: true, granted: { permissions: ["downloads", "cookies", "webRequest"], origins: ["<all_urls>"] } });
  await b.settle();
  assert.equal(b.get("canBlock()"), false);
  assert.equal(count(b, "webRequest.onSendHeaders"), 1);
  assert.equal(count(b, "webRequest.onHeadersReceived"), 0);
  const bare = load({ chromium: true, granted: { permissions: ["downloads"], origins: [] } });
  await bare.settle();
  assert.equal(count(bare, "webRequest.onSendHeaders"), 0);
  assert.equal(count(bare, "downloads.onCreated"), 1);
});
