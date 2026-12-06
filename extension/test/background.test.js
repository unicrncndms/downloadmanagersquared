"use strict";

// The background scripts against a fake browser (fake-background.js): who
// owns a request, capture through downloads.onCreated alone, resolver jobs
// that carry on across a restart of the background, and learn jobs.

const test = require("node:test");
const assert = require("node:assert");
const { load } = require("./fake-background.js");

const PAGE = "https://site.test/get/1";

// A job for download d1 on eth, recording (no recipe yet): its window and tab.
async function recording(b, extra = {}) {
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE, ...extra });
  await b.settle();
  const job = b.Resolver.jobs.get("d1|eth");
  return job;
}

const engineCalls = (b, method) => b.engine.filter((c) => c.method === method).map((c) => c.params);
const UI = { id: "dms@test", url: "moz-extension://x/ui/popup.html" }; // sender of an extension page
const message = (b, job, msg) => b.fire("runtime.onMessage", { resolver: true, ...msg }, { tab: { id: job.tabId, url: PAGE } });

test("startup browser listeners register before anything is awaited; early takeover waits for its grant", () => {
  const b = load();
  for (const name of [
    "proxy.onRequest", "webRequest.onBeforeRequest", "webRequest.onSendHeaders",
    "downloads.onCreated", "webNavigation.onCommitted", "tabs.onUpdated",
    "tabs.onCreated", "tabs.onRemoved", "windows.onRemoved", "contextualIdentities.onRemoved",
    "runtime.onMessage", "runtime.onConnect", "contextMenus.onClicked",
  ]) assert.ok(b.listeners[name], name);
  assert.ok(!b.listeners["webRequest.onHeadersReceived"]);
});

test("a resolver tab and the tab it opens go through its interface; an unrelated tab doesn't", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const job = await recording(b);
  assert.equal(job.mode, "record");
  b.fire("tabs.onCreated", { id: 900, openerTabId: job.tabId, windowId: 1 });
  const socks = { type: "socks", host: "127.0.0.1", port: 5001, proxyDNS: true };
  // Keyed by tab alone, as on Chromium: no cookie store.
  assert.deepEqual(b.Resolver.proxyFor({ tabId: job.tabId }), socks);
  assert.deepEqual(b.Resolver.proxyFor({ tabId: 900 }), socks);
  assert.deepEqual(b.Resolver.proxyFor({ tabId: 5, cookieStoreId: "firefox-default" }), { type: "direct" });
  // A tab opened in the job's window without an opener is the job's too.
  b.fire("tabs.onCreated", { id: 901, windowId: job.windowId });
  assert.equal(b.Resolver.ownerOf({ tabId: 901 }).job, job);
  // In Firefox the container is an extra key: a request with no tab still counts.
  const store = b.Resolver.containers.eth;
  assert.equal(b.Resolver.ownerOf({ tabId: -1, cookieStoreId: store }).job, job);
  assert.equal(b.Resolver.ownerOf({ tabId: 5, cookieStoreId: "firefox-default" }), null);
  // No port for the interface: the job's requests are cancelled, the user's aren't.
  b.Engine.state = { interfaces: [] };
  assert.deepEqual(b.Resolver.cancelUnrouted({ tabId: 900 }), { cancel: true });
  assert.deepEqual(b.Resolver.cancelUnrouted({ tabId: 5 }), {});
});

test("with no headers hook, every capture case hands off through downloads.onCreated", async () => {
  const b = load();
  await b.settle();
  b.connect();
  for (const url of ["https://site.test/", "https://site.test/file-page"]) {
    b.fire("webNavigation.onCommitted", { frameId: 0, tabId: 7, url });
  }
  const created = async (item) => {
    await Promise.all(b.fire("downloads.onCreated", { id: 1, url: item.url || "https://cdn.test/x", ...item }));
    await b.settle();
  };

  await created({ url: "https://site.test/dl?k=1", finalUrl: "https://cdn.test/big.iso", totalBytes: 200e6, filename: "C:\\D\\big.iso", referrer: "https://site.test/file-page" });
  let add = engineCalls(b, "add").pop();
  assert.equal(add.url, "https://cdn.test/big.iso"); // finalUrl, from the item
  assert.equal(add.filename, "big.iso");
  assert.equal(add.referer, "https://site.test/file-page");
  assert.equal(add.pageUrl, "https://site.test/"); // the tab's history, one page back
  assert.equal(add.torrent, false);
  assert.ok(b.calls.some((c) => c[0] === "downloads.cancel"));

  await created({ url: "https://site.test/a.torrent", totalBytes: 900 });
  assert.equal(engineCalls(b, "add").pop().torrent, true);

  const before = b.engine.length;
  await created({ totalBytes: 5e6 });                                  // small
  await created({ totalBytes: 200e6, mime: "text/html" });             // a page
  await created({ totalBytes: 200e6, byExtensionId: "dms@test" });     // our own
  b.Capture.bypass.add("https://cdn.test/given-back");
  await created({ url: "https://cdn.test/given-back", totalBytes: 200e6 }); // handed back to the browser
  assert.equal(b.engine.length, before);
});

test("a download Firefox creates before it knows the size is taken over once the size is known", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const item = { id: 11, url: "https://cdn.test/late.iso", totalBytes: -1, fileSize: -1, state: "in_progress" };
  b.shared.downloadItems = { 11: { ...item, totalBytes: -1 } };
  const tick = async (n) => { for (let i = 0; i < n; i++) { await b.settle(); await b.advance(250); } };
  const done = Promise.all(b.fire("downloads.onCreated", item));
  await tick(2);
  b.shared.downloadItems[11].totalBytes = 200e6; // the response's length is read
  await tick(2);
  await done;
  await b.settle();
  assert.equal(engineCalls(b, "add").pop().url, "https://cdn.test/late.iso");
  assert.ok(b.calls.some((c) => c[0] === "downloads.cancel" && c[1] === 11));

  // One whose size never comes is left to the browser after the wait.
  const before = engineCalls(b, "add").length;
  b.shared.downloadItems[12] = { id: 12, url: "https://cdn.test/unknown", totalBytes: -1, state: "in_progress" };
  const left = Promise.all(b.fire("downloads.onCreated", b.shared.downloadItems[12]));
  await tick(25);
  await left;
  assert.equal(engineCalls(b, "add").length, before);

  // One cancelled (or finished) during the wait stays with the browser, whatever size it now shows.
  b.shared.downloadItems[13] = { id: 13, url: "https://cdn.test/cancelled.iso", totalBytes: -1, state: "in_progress" };
  const gone = Promise.all(b.fire("downloads.onCreated", { ...b.shared.downloadItems[13] }));
  await tick(1);
  Object.assign(b.shared.downloadItems[13], { totalBytes: 200e6, state: "interrupted" });
  await tick(2);
  await gone;
  assert.equal(engineCalls(b, "add").length, before);
  assert.ok(!b.calls.some((c) => c[0] === "downloads.cancel" && c[1] === 13));
});

test("a download the engine holds for a question or skips is not given back to the browser", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const call = b.Engine.call;
  let opened = 0;
  b.browser.browserAction.openPopup = async () => { opened++; };
  for (const reply of [{ ask: "q1" }, { skipped: "Not added: x is already in D:\\" }]) {
    b.Engine.call = (method, params) => (method === "add" ? Promise.resolve(reply) : call(method, params));
    const before = b.calls.length;
    await b.Capture.handOff({ url: "https://cdn.test/x.iso", pages: [], cookie: "" });
    await b.settle();
    assert.equal(b.calls.slice(before).some((c) => c[0] === "notifications.create"), !!reply.skipped);
    assert.ok(!b.calls.slice(before).some((c) => c[0] === "downloads.download"), "handed back to the browser");
  }
  assert.equal(opened, 1); // only the question opens the popup
  assert.equal(engineCalls(b, "openManager").length, 0);
});

test("browser takes share one popup for a batch, and the switch silences every take", async () => {
  const b = load();
  await b.settle();
  b.connect();
  let opened = 0;
  b.browser.browserAction.openPopup = async () => { opened++; };
  const magnet = { type: "magnet", handler: true, url: "magnet:?xt=urn:btih:0123456789012345678901234567890123456789" };
  const take = async () => {
    b.fire("contextMenus.onClicked", { menuItemId: "dms-link", linkUrl: "https://cdn.test/context.zip" }, {});
    await Promise.all([
      b.Capture.handOff({ url: "https://cdn.test/capture.zip", cookie: "" }),
      ...b.fire("runtime.onMessage", magnet, { tab: {} }),
      ...b.fire("runtime.onMessage", { type: "ftp", url: "ftp://files.test/a" }, { tab: {} }),
    ]);
    await b.settle();
  };
  await take();
  assert.equal(opened, 1);
  assert.equal(engineCalls(b, "add").length, 4);
  await b.advance(1000);
  b.Engine.settings.showCapturePopup = false;
  await take();
  assert.equal(opened, 1);
  assert.equal(engineCalls(b, "add").length, 8);
  assert.equal(engineCalls(b, "openManager").length, 0);
  assert.equal(b.calls.filter((c) => c[0] === "notifications.create").length, 0);
});

test("a download in a resolver job's container is its link, not a new download", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const job = await recording(b);
  await Promise.all(b.fire("downloads.onCreated", { id: 2, url: "https://cdn.test/fresh", totalBytes: 5, cookieStoreId: b.Resolver.containers.eth }));
  await b.settle();
  assert.deepEqual(engineCalls(b, "add"), []);
  const r = engineCalls(b, "resolved")[0];
  assert.equal(r.id, "d1");
  assert.equal(r.url, "https://cdn.test/fresh");
  assert.ok(job.done);
});

test("a job reloaded from storage after a restart carries on", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const job = await recording(b);
  message(b, job, { type: "recorded", step: { tag: "a", text: "Download" } });
  await b.settle();

  // The background restarts: same storage and windows, nothing in memory.
  const b2 = load({ shared: b.shared, now: b.clock.now + 1000 });
  await b2.settle();
  b2.connect();
  const back = b2.Resolver.jobs.get("d1|eth");
  assert.ok(back, "the job is back");
  assert.equal(back.mode, "record");
  assert.equal(back.recorded.length, 1);
  assert.equal(b2.Resolver.ownerOf({ tabId: job.tabId }).job, back);
  assert.equal(b2.Resolver.containers.eth, b.Resolver.containers.eth, "its container is kept");
  // It finishes as if nothing happened.
  await Promise.all(b2.fire("downloads.onCreated", { id: 3, url: "https://cdn.test/fresh", totalBytes: 5, cookieStoreId: back && b2.Resolver.containers.eth }));
  await b2.settle();
  assert.equal(engineCalls(b2, "resolved")[0].id, "d1");
  assert.equal(b2.shared.local.recipes["site.test"].steps.length, 1);
});

test("a deadline that passed while the background was away still fires", async () => {
  const b = load();
  await b.settle();
  b.connect();
  await recording(b, { attempt: "original" });
  // Idle for longer than a recording may be, with no timer alive.
  const b2 = load({ shared: b.shared, now: b.clock.now + 6 * 60000 });
  await b2.settle();
  b2.connect();
  await b2.settle();
  assert.equal(engineCalls(b2, "resolveFailed")[0].id, "d1");
  assert.equal(engineCalls(b2, "resolveFailed")[0].attempt, "original");
  assert.equal(b2.Resolver.jobs.size, 0);
});

test("a fresh resolve replaces a saved window from an earlier attempt", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const old = await recording(b, { attempt: "old" });
  const b2 = load({ shared: b.shared });
  await b2.settle();
  b2.connect();
  const current = await recording(b2, { attempt: "new" });
  assert.equal(current.attempt, "new");
  assert.notEqual(current.windowId, old.windowId);
  assert.equal(b2.shared.windows.has(old.windowId), false);
  await Promise.all(b2.fire("downloads.onCreated", {
    id: 3, url: "https://cdn.test/fresh", totalBytes: 5, cookieStoreId: b2.Resolver.containers.eth,
  }));
  await b2.settle();
  assert.equal(engineCalls(b2, "resolved")[0].attempt, "new");
  assert.deepEqual(engineCalls(b2, "resolveFailed"), []);
});

test("a job whose window closed while the background was away is not restored", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const job = await recording(b);
  b.shared.windows.delete(job.windowId);
  const b2 = load({ shared: b.shared });
  await b2.settle();
  assert.equal(b2.Resolver.jobs.size, 0);
});

test("the timeouts are deadlines: the fake clock fails an idle recording", async () => {
  const b = load();
  await b.settle();
  b.connect();
  await recording(b);
  await b.advance(5 * 60000 + 1);
  assert.equal(engineCalls(b, "resolveFailed")[0].error, "nobody clicked through the page in time");
});

test("a learn job saves the recipe and reports no link", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const job = await recording(b, { learn: true });
  assert.equal(job.mode, "record");
  message(b, job, { type: "recorded", step: { tag: "a", text: "Download" } });
  await Promise.all(b.fire("downloads.onCreated", { id: 4, url: "https://cdn.test/fresh", totalBytes: 5, cookieStoreId: b.Resolver.containers.eth }));
  await b.settle();
  assert.deepEqual(engineCalls(b, "resolved"), []);
  assert.deepEqual(engineCalls(b, "learnEnded"), [{ id: "d1", iface: "eth" }]);
  assert.ok(b.shared.local.recipes["site.test"]);
  assert.equal(engineCalls(b, "setRecipe").pop().host, "site.test", "the engine wasn't sent the recipe");
});

test("a learn job that fails changes nothing for the download", async () => {
  const b = load();
  await b.settle();
  b.connect();
  await recording(b, { learn: true });
  await b.advance(5 * 60000 + 1);
  assert.deepEqual(engineCalls(b, "resolveFailed"), []);
  assert.equal(engineCalls(b, "learnEnded").length, 1);
});

test("a real resolve during a learn job makes it report its link", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const job = await recording(b, { learn: true });
  b.Engine.emit("resolve", { id: "d1", iface: "eth", pageUrl: PAGE });
  await b.settle();
  assert.equal(b.Resolver.jobs.size, 1, "still one job");
  message(b, job, { type: "recorded", step: { tag: "a", text: "Download" } });
  await Promise.all(b.fire("downloads.onCreated", { id: 5, url: "https://cdn.test/fresh", totalBytes: 5, cookieStoreId: b.Resolver.containers.eth }));
  await b.settle();
  assert.equal(engineCalls(b, "resolved")[0].url, "https://cdn.test/fresh");
  assert.deepEqual(engineCalls(b, "learnEnded"), []);
});

test("a learn job for a site that has a recipe by now does nothing", async () => {
  const shared = { local: { recipes: { "site.test": { steps: [], downloadWait: 0 } } }, session: {}, windows: new Map(), nextId: { v: 100 } };
  const b = load({ shared });
  await b.settle();
  b.connect();
  await recording(b, { learn: true });
  assert.equal(b.Resolver.jobs.size, 0);
  assert.ok(!b.calls.some((c) => c[0] === "windows.create"));
  assert.equal(engineCalls(b, "learnEnded").length, 1);
});

test("on connect the engine's recipes are the ones used, not this browser's older copy", async () => {
  const shared = { local: { recipes: { "a.test": { steps: [], learned: 5 } } }, session: {}, windows: new Map(), nextId: { v: 100 },
    engineRecipes: { "b.test": { steps: [{ tag: "a" }], learned: 9 }, "c.test": { steps: [], learned: 1 } } };
  const b = load({ shared });
  await b.settle();
  b.connect();
  await b.settle();
  assert.deepEqual(Object.keys(b.Resolver.recipes).sort(), ["b.test", "c.test"]);
  assert.equal(b.Resolver.recipes["b.test"].learned, 9, "an older recipe replaced the engine's newer one");
  // A change anywhere comes as an event; forgetting goes to the engine.
  b.Engine.emit("recipes", { "c.test": { steps: [], learned: 1 } });
  assert.deepEqual(Object.keys(b.Resolver.recipes), ["c.test"]);
  await b.Resolver.forgetRecipe("c.test");
  assert.deepEqual(engineCalls(b, "forgetRecipe").pop(), { host: "c.test" });
});

test("without storage.session the resolver still works, in memory", async () => {
  const b = load({ session: false });
  await b.settle();
  b.connect();
  const job = await recording(b);
  assert.equal(job.mode, "record");
});

test("a resolve's container starts with the user's cookies for the landing page, from the store the download came from", async () => {
  const login = { name: "sid", value: "abc", domain: ".site.test", hostOnly: false, path: "/", secure: true, httpOnly: true, session: false, expirationDate: 2e9, sameSite: "lax", firstPartyDomain: "", storeId: "firefox-container-7" };
  const b = load({ cookieJar: { "firefox-container-7": [login], "firefox-default": [{ ...login, value: "other" }] } });
  await b.settle();
  b.connect();
  const job = await recording(b, { cookieStore: "firefox-container-7" });
  const store = b.Resolver.containers.eth;
  const asked = b.calls.find((c) => c[0] === "cookies.getAll" && c[1].url === PAGE);
  assert.equal(asked[1].storeId, "firefox-container-7");
  const sets = b.calls.filter((c) => c[0] === "cookies.set").map((c) => c[1]);
  assert.deepEqual(sets, [{ url: "https://site.test/", name: "sid", value: "abc", path: "/", secure: true, httpOnly: true, storeId: store,
    domain: ".site.test", expirationDate: 2e9, sameSite: "lax" }]);
  // Copied before the page opens.
  const order = b.calls.map((c) => c[0]);
  assert.ok(order.lastIndexOf("cookies.set") < order.indexOf("windows.create"));
  assert.ok(job.windowId);
});

test("a download with no known store uses the normal window's cookies, and a private window's never leave it", async () => {
  const login = { name: "sid", value: "x", domain: "site.test", hostOnly: true, path: "/", secure: false, httpOnly: false, session: true };
  let b = load({ cookieJar: { "firefox-default": [login] } });
  await b.settle();
  b.connect();
  await recording(b);
  const set = b.calls.find((c) => c[0] === "cookies.set")[1];
  assert.equal(set.url, "http://site.test/");
  assert.equal(set.domain, undefined); // host-only stays host-only
  assert.equal(set.expirationDate, undefined); // a session cookie stays one

  b = load({ cookieJar: { "firefox-private": [login] } });
  await b.settle();
  b.connect();
  await recording(b, { cookieStore: "firefox-private" });
  assert.equal(b.calls.filter((c) => c[0] === "cookies.set").length, 0);
});

test("after the user quits the engine from its tray, the extension doesn't start it again until asked", async () => {
  const b = load();
  await b.settle();
  const ports = () => b.listeners["port.onMessage"].length; // one per connectNative
  const before = ports();
  b.fire("port.onMessage", { event: "quit" });
  b.fire("port.onDisconnect", {});
  await b.advance(60000);
  assert.equal(ports(), before);
  assert.equal(b.Engine.quit, true);
  assert.equal(b.Engine.lastError, "");
  await b.fire("runtime.onMessage", { type: "startEngine" }, UI)[0];
  assert.equal(ports(), before + 1);
  assert.equal(b.Engine.quit, false);
});

test("a lost engine it didn't quit is reconnected", async () => {
  const b = load();
  await b.settle();
  const before = b.listeners["port.onMessage"].length;
  b.fire("port.onDisconnect", {});
  await b.advance(2000);
  assert.equal(b.listeners["port.onMessage"].length, before + 1);
});

test("after tray Quit a capable host waits for a manual restart without launching the engine", async () => {
  const b = load();
  await b.settle();
  const posted = [];
  b.browser.runtime.connectNative = () => ({
    postMessage: (msg) => posted.push(msg),
    onMessage: { addListener: (fn) => { b.listeners["wait.onMessage"] = [fn]; } },
    onDisconnect: { addListener() {} },
    disconnect() {},
  });
  let hellos = 0;
  b.Engine.sayHello = async () => { hellos++; return { version: "1.2.0", settings: {}, state: {} }; };
  b.fire("port.onMessage", { event: "nativeHost", data: { waitForEngine: true } });
  b.fire("port.onMessage", { event: "quit" });
  b.fire("port.onDisconnect", {});
  await b.advance(2000);
  assert.deepEqual(JSON.parse(JSON.stringify(posted)), [{ waitForEngine: true }]);
  assert.equal(hellos, 0);
  assert.equal(b.Engine.quit, true);
  assert.equal(b.Engine.connected, false);

  b.fire("wait.onMessage", { event: "engineReady" });
  await b.settle();
  assert.equal(hellos, 1);
  assert.equal(b.Engine.quit, false);
  assert.equal(b.Engine.connected, true);
});

test("starting the engine during a pending retry opens one port, not two", async () => {
  const b = load();
  await b.settle();
  const before = b.listeners["port.onMessage"].length;
  b.fire("port.onDisconnect", {});
  await b.fire("runtime.onMessage", { type: "startEngine" }, UI)[0];
  await b.advance(60000);
  assert.equal(b.listeners["port.onMessage"].length, before + 1);
});

test("privileged messages are taken from the extension's own pages only", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const call = (sender) => b.fire("runtime.onMessage", { type: "call", method: "pause", params: {} }, sender)[0];
  assert.equal(call({ id: "dms@test", tab: { id: 3 }, url: "https://evil.test/" }), undefined);
  assert.equal(call({ id: "other@x", url: "moz-extension://x/ui/popup.html" }), undefined);
  await call(UI);
  assert.equal(engineCalls(b, "pause").length, 1);
});

test("the accent of Firefox's theme goes to the engine on connecting and when the theme changes, only when it differs", async () => {
  const shared = { local: {}, session: {}, windows: new Map(), nextId: { v: 100 }, theme: { colors: { tab_line: "#ff0080" } } };
  const b = load({ shared });
  b.connect(undefined, { thresholdBytes: 100e6 });
  await b.settle();
  const sent = () => b.engine.filter((c) => c.method === "setSettings" && "themeAccent" in c.params).map((c) => c.params.themeAccent);
  assert.deepEqual(sent(), ["#ff0080"]);
  b.Engine.settings = { thresholdBytes: 100e6, themeAccent: "#ff0080" };
  b.fire("theme.onUpdated", {});
  await b.settle();
  assert.deepEqual(sent(), ["#ff0080"], "the same color isn't sent again");
  shared.theme = { colors: null };
  b.fire("theme.onUpdated", {});
  await b.settle();
  assert.deepEqual(sent(), ["#ff0080", ""], "the default theme clears it");
});

test("a message too long for Firefox, dropped by dms-host, is said until a state comes through again", async () => {
  const b = load();
  await b.settle();
  b.connect();
  let said = 0;
  b.Engine.on("connection", () => said++);
  b.fire("port.onMessage", { event: "tooLong" });
  b.fire("port.onMessage", { event: "tooLong" }); // every second, while it lasts
  assert.match(b.Engine.lastError, /too long for Firefox/);
  assert.equal(b.Engine.connected, true);
  assert.equal(said, 1);
  b.fire("port.onMessage", { event: "state", data: { downloads: [] } });
  assert.equal(b.Engine.lastError, "");
});

test("the toolbar badge counts running downloads, shows ! when one needs you, and clears when idle", () => {
  const b = load();
  const text = () => b.calls.filter((c) => c[0] === "browserAction.setBadgeText").map((c) => c[1].text);
  b.Engine.emit("state", { downloads: [{ status: "running", section: "active" }, { status: "running", section: "active" }] });
  b.Engine.emit("state", { downloads: [{ status: "running", section: "active" }, { status: "paused", section: "needs" }] });
  b.Engine.emit("state", { downloads: [{ status: "completed", section: "done" }] });
  assert.deepEqual(text(), ["2", "!", ""]);
});

test("the fallback Downloads window (popup.html?window) clears the ! for the downloads it shows", () => {
  const b = load();
  b.connect();
  b.Engine.emit("state", { downloads: [{ id: 1, status: "paused", section: "needs" }] });
  const text = () => b.calls.filter((c) => c[0] === "browserAction.setBadgeText").map((c) => c[1].text);
  assert.deepEqual(text().pop(), "!");
  b.fire("runtime.onConnect", {
    name: "ui", sender: { id: "dms@test", url: "moz-extension://x/ui/popup.html?window" },
    postMessage() {}, onDisconnect: { addListener() {} },
  });
  assert.equal(text().pop(), "");
});

test("the page menu item shows only on a file's address or a learned site", async () => {
  const b = load();
  await b.settle();
  const item = b.calls.find((c) => c[0] === "contextMenus.create" && c[1].id === "dms-page");
  assert.equal(item[1].visible, false);
  b.Resolver.recipes["site.test"] = { steps: [] };
  const shown = async (url) => {
    await b.fire("menus.onShown", { menuIds: ["dms-page"] }, { url });
    return b.calls.filter((c) => c[0] === "menus.update").pop()[2].visible;
  };
  assert.equal(await shown("https://cdn.test/big.zip"), true);
  assert.equal(await shown("https://news.test/story"), false);
  assert.equal(await shown("https://site.test/get/1"), true);
});

test("a capture raises no start notification", async () => {
  const b = load();
  await b.settle();
  b.connect();
  await b.Capture.handOff({ url: "https://cdn.test/big.zip", pages: [], cookie: "" });
  assert.equal(b.calls.filter((c) => c[0] === "notifications.create").length, 0);
});

test("install opens the welcome page once; an update opens nothing", () => {
  const b = load();
  const welcome = () => b.calls.filter((c) => c[0] === "tabs.create" && String(c[1].url).endsWith("ui/welcome.html"));
  b.fire("runtime.onInstalled", { reason: "update", previousVersion: "0.8.0" });
  assert.equal(welcome().length, 0);
  b.fire("runtime.onInstalled", { reason: "install" });
  assert.equal(welcome().length, 1);
});

test("a welcome page's ui port makes the engine retry within seconds, and its close restores the backoff", () => {
  const b = load();
  const e = b.Engine;
  e.port = null; e.quit = false; e.retryDelay = 30000;
  e.fast(true);
  assert.equal(e.retryCap, 3000);
  assert.equal(e.retryDelay, 3000);
  e.fast(false);
  assert.equal(e.retryCap, 30000);
});

const fenced = (b) => ["proxy.onRequest", "webRequest.onBeforeRequest"].map((n) => (b.listeners[n] || []).length);

test("the proxy and cancel listeners exist only while a job or a DMS² container does", async () => {
  const b = load();
  await b.settle();
  assert.deepEqual(fenced(b), [0, 0], "no job, no container: none");
  b.connect();
  const job = await recording(b);
  assert.deepEqual(fenced(b), [1, 1], "a job: both");
  b.Resolver.fail(job, "x");
  await b.settle();
  assert.deepEqual(fenced(b), [0, 0], "last job and container gone: removed");
});

test("a container restored after a background restart keeps the listeners", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const job = await recording(b);
  const b2 = load({ shared: b.shared, now: b.clock.now + 1000 });
  assert.deepEqual(fenced(b2), [1, 1], "registered before the state is read");
  await b2.settle();
  assert.ok(b2.Resolver.jobs.get(job.key), "job carried on");
  assert.deepEqual(fenced(b2), [1, 1]);
  // A container with no job (failed cleanup) also holds them.
  b2.Resolver.jobs.clear();
  b2.Resolver.fence();
  assert.deepEqual(fenced(b2), [1, 1], "container alone: kept");
  b2.Resolver.containers = {};
  b2.Resolver.fence();
  assert.deepEqual(fenced(b2), [0, 0]);
});

test("a resolve is routed by the port its event names, with no state to read it from", async () => {
  const b = load();
  await b.settle();
  b.connect([]);
  const job = await recording(b, { socksPort: 6123 });
  assert.equal(b.Resolver.proxyFor({ tabId: job.tabId }).port, 6123);
  assert.deepEqual(b.Resolver.cancelUnrouted({ tabId: job.tabId, type: "main_frame" }), {});
});

test("the background watches while a resolve runs, popup or not, one call at a time", async () => {
  const b = load();
  await b.settle();
  b.connect();
  await b.settle();
  const watches = () => b.engine.filter((c) => /watch/i.test(c.method)).map((c) => c.method);
  assert.deepEqual(watches(), ["unwatch"]); // a new connection starts watching: the idle background says it does not need to
  const job = await recording(b);
  await b.settle();
  assert.deepEqual(watches(), ["unwatch", "watch"]);
  b.Resolver.cleanup(job);
  await b.settle();
  assert.deepEqual(watches(), ["unwatch", "watch", "unwatch"]);
  // A quick unwatch then watch: the second waits for the first, the last wish wins.
  const order = [];
  let release;
  b.Engine.call = (method) => { order.push(method); return method === "unwatch" ? new Promise((r) => { release = r; }) : Promise.resolve({}); };
  b.get("uiPorts = 1");
  b.get("syncWatch()");
  await b.settle();
  b.get("uiPorts = 0");
  b.get("syncWatch()"); // the unwatch is in flight
  b.get("uiPorts = 1");
  b.get("syncWatch()"); // must not start a second call
  await b.settle();
  assert.deepEqual(order, ["watch", "unwatch"]);
  release();
  await b.settle();
  assert.deepEqual(order, ["watch", "unwatch", "watch"]);
});

test("a container stays fenced until its remove resolved, and a failed remove is retried", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const job = await recording(b);
  const store = b.Resolver.containers.eth;
  let fail = true;
  b.browser.contextualIdentities.remove = () => (fail ? Promise.reject(new Error("busy")) : Promise.resolve());
  b.Resolver.cleanup(job);
  await b.settle();
  assert.equal(b.Resolver.containers.eth, store, "kept after the failed remove");
  assert.equal(b.listeners["proxy.onRequest"].length, 1, "still fenced");
  fail = false;
  b.Resolver.sweep();
  await b.settle();
  assert.equal(b.Resolver.containers.eth, undefined);
  assert.equal((b.listeners["proxy.onRequest"] || []).length, 0);
});

// A challenge page that reloads itself while a person solves it: the window is
// raised once and never moved or minimized under them. Only a page that reports no
// captcha in time counts as solved (as engine/internal/resolver's loop does).
test("a captcha that reloads is left alone, recording or replaying", async () => {
  const b = load();
  await b.settle();
  b.connect();
  const updates = () => b.calls.filter((c) => c[0] === "windows.update").map((c) => c[2]);
  const reload = async (job) => { b.fire("tabs.onUpdated", job.tabId, { status: "complete" }, { id: job.tabId, url: PAGE }); await b.settle(); };

  const rec = await recording(b);
  for (let i = 0; i < 3; i++) {
    message(b, rec, { type: "captcha" });
    await reload(rec);
    b.advance(6000);
    await b.settle();
  }
  assert.deepEqual(updates().map((o) => ({ ...o })), [{ focused: true, drawAttention: true }],
    "the record window must be raised once without changing its bounds");
  assert.equal(b.calls.filter((c) => c[0] === "notifications.create" && /captcha/.test(c[1].title)).length, 1);

  const c = load();
  await c.settle();
  c.connect();
  c.Resolver.recipes["site.test"] = { steps: [{ tag: "a", text: "Next", wait: 1000 }], downloadWait: 1000 };
  c.Engine.emit("resolve", { id: "d2", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE });
  await c.settle();
  const job = c.Resolver.jobs.get("d2|eth");
  assert.equal(job.mode, "replay");
  const cupdates = () => c.calls.filter((x) => x[0] === "windows.update").map((x) => x[2].state).filter(Boolean);
  message(c, job, { type: "captcha" });
  await c.settle();
  assert.deepEqual(cupdates(), ["normal", "normal"], "shown once for the captcha");
  for (let i = 0; i < 3; i++) {
    c.fire("tabs.onUpdated", job.tabId, { status: "complete" }, { id: job.tabId, url: PAGE });
    await c.settle();
    c.advance(6000);
    await c.settle();
    message(c, job, { type: "captcha" });
    await c.settle();
  }
  assert.deepEqual(cupdates(), ["normal", "normal"], "moved or minimized while the challenge reloaded");
  c.fire("tabs.onUpdated", job.tabId, { status: "complete" }, { id: job.tabId, url: PAGE });
  await c.settle();
  c.advance(16000);
  await c.settle();
  assert.deepEqual(cupdates(), ["normal", "normal", "minimized"], "not minimized once a page came without a captcha");
});

test("two connections of one site: one records, the other waits and then replays it (ticket 33)", async () => {
  const b = load();
  await b.settle();
  b.connect([{ id: "eth", present: true, socksPort: 5001 }, { id: "vpn", present: true, socksPort: 5002 }]);
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE });
  b.Engine.emit("resolve", { id: "d1", iface: "vpn", ifaceName: "VPN", pageUrl: PAGE });
  await b.settle();
  const eth = b.Resolver.jobs.get("d1|eth");
  const vpn = b.Resolver.jobs.get("d1|vpn");
  assert.equal(eth.mode, "record");
  assert.equal(vpn.mode, "waiting");
  message(b, eth, { type: "recorded", step: { tag: "a", text: "Download" } });
  await b.settle();
  await Promise.all(b.fire("downloads.onCreated", { id: 2, url: "https://cdn.test/f", totalBytes: 5, cookieStoreId: b.Resolver.containers.eth }));
  await b.settle();
  assert.equal(vpn.mode, "replay");
});

test("the engine going away opens no window for a connection that was still waiting", async () => {
  const b = load();
  await b.settle();
  b.connect([1, 2, 3, 4, 5, 6, 7, 8, 9].map((n) => ({ id: "i" + n, present: true, socksPort: 5000 + n })));
  b.Resolver.recipes["site.test"] = { steps: [{ tag: "a", text: "Next", wait: 1000 }], downloadWait: 1000 };
  for (const n of [1, 2, 3, 4, 5, 6, 7, 8, 9]) b.Engine.emit("resolve", { id: "d1", iface: "i" + n, ifaceName: "Line " + n, pageUrl: PAGE });
  await b.settle();
  const creates = () => b.calls.filter((c) => c[0] === "windows.create").length;
  assert.equal(b.Resolver.jobs.get("d1|i9").mode, "waiting", "the cap of eight windows holds the ninth");
  const before = creates();
  b.Engine.setConnected(false, "engine disconnected");
  await b.settle();
  assert.equal(creates(), before, "no window opened while every job failed");
  assert.equal(b.Resolver.jobs.size, 0);
});
