"use strict";

// The background with only the install's permissions, and as the Settings switches grant and revoke the rest
// (lib/permissions.js): features start and stop with the grant, and nothing calls an API that isn't there.

const test = require("node:test");
const assert = require("node:assert/strict");
const { load } = require("./fake-background.js");

const NONE = { permissions: ["nativeMessaging", "downloads", "storage", "contextMenus", "notifications", "contextualIdentities", "theme", "menus"], origins: [] };
const LOGINS = { permissions: ["cookies", "webRequest", "webRequestBlocking"], origins: ["<all_urls>"] };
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

test("Logged-in downloads on: the blocking header hook and the sent-headers hook appear; revoked, they go", async () => {
  const b = load({ granted: NONE });
  await b.settle();
  b.connect();
  await b.grant(LOGINS);
  assert.equal(b.get("canBlock()"), true);
  assert.equal(count(b, "webRequest.onHeadersReceived"), 1);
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

test("Per-IP links on: the resolver starts and the engine is told again; off, it stops and the engine is told", async () => {
  const b = load({ granted: NONE });
  await b.settle();
  b.connect();
  const hellos = () => b.engine.filter((c) => c.method === "hello").map((c) => c.params.resolves);
  await b.grant(LOGINS);
  assert.equal(b.Resolver.active, false, "logins alone is no resolver");
  await b.grant(PERIP);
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
  await b.grant(PERIP);
  await b.revoke({ permissions: [...LOGINS.permissions, ...PERIP.permissions], origins: LOGINS.origins });
  assert.equal(b.Resolver.active, false);
  assert.equal(b.get("canBlock()"), false);
  assert.equal(count(b, "proxy.onRequest"), 0);
});

test("a grant that survives the update starts everything at once, as before", async () => {
  const b = load(); // all granted
  assert.equal(count(b, "webRequest.onHeadersReceived"), 1, "no wait for the grant to be read");
  assert.equal(count(b, "proxy.onRequest"), 1);
  await b.settle();
  assert.equal(b.Resolver.active, true);
});

test("Chromium: the magnet content script is registered while its switch is on, once, in every frame, and removed with it", async () => {
  const basic = { permissions: ["downloads"], origins: [] };
  const b = load({ chromium: true, granted: basic });
  await b.settle();
  assert.equal(b.shared.registeredScripts.size, 0);
  await b.grant({ permissions: ["scripting"], origins: ["<all_urls>"] });
  await b.settle();
  const s = b.shared.registeredScripts.get("dms-magnet");
  assert.deepEqual([...s.js], ["lib/browser-shim.js", "content/magnet.js"]);
  assert.equal(s.allFrames, true);
  assert.equal(s.runAt, "document_idle");
  // A restart of the worker finds it there and doesn't register it twice.
  const b2 = load({ chromium: true, shared: b.shared, granted: { permissions: ["downloads", "scripting"], origins: ["<all_urls>"] } });
  await b2.settle();
  assert.equal(b2.calls.filter((c) => c[0] === "scripting.registerContentScripts").length, 0);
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
