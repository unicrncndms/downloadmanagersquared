"use strict";

// Bridges the downloads popup and the settings page to the engine.
browser.runtime.onConnect.addListener((port) => {
  if (port.name !== "ui" || !fromUi(port.sender)) return; // the state holds every download and the settings: not for a content script
  const send = () => port.postMessage({
    connected: Engine.connected,
    error: Engine.lastError,
    notInstalled: Engine.notInstalled,
    quit: Engine.quit,
    engineVersion: Engine.version,
    state: Engine.state,
    settings: Engine.settings,
    autostart: Engine.autostart,
    recipes: Resolver.recipes,
  });
  uiPorts++;
  const watching = syncWatch();
  // The downloads list shows what needs the user: that clears the "!" for it.
  // The state the engine sends on watch is newer than the cached one, so it is marked again then.
  if (/\/popup\.html(\?|#|$)/.test(String(port.sender && port.sender.url || ""))) {
    const opened = () => {
      seen = seenAfter(Engine.state && Engine.state.downloads, seen, true);
      paintBadge(Engine.state && Engine.state.downloads);
    };
    opened();
    watching.then(opened);
  }
  const welcome = String(port.sender && port.sender.url || "").endsWith("/welcome.html");
  if (welcome) Engine.fast(true);
  send();
  const offs = ["state", "settings", "connection", "recipes"].map((ev) => Engine.on(ev, send));
  port.onDisconnect.addListener(() => {
    offs.forEach((off) => off());
    if (welcome) Engine.fast(false);
    uiPorts--;
    syncWatch();
  });
});

// The engine sends the whole state only to a client that watches: while a page is open. With none
// open it sends the small badge event. An engine without watch/unwatch (older) answers with an
// error and sends the state anyway, so the failure is ignored.
let uiPorts = 0;
// One watch or unwatch call in flight at a time (the engine runs requests
// concurrently, so two could apply in reverse); when it settles the latest
// wish is sent if it differs. Watching is wanted while a page is open or the
// resolver needs the state. told: what the engine was last told (null: unknown).
let told = null;
let telling = null;
function syncWatch() {
  if (telling) return telling;
  const on = uiPorts > 0 || Resolver.needsState();
  if (on === told) return Promise.resolve();
  telling = (on ? Engine.call("watch") : Engine.call("unwatch")).catch(() => {}).then(() => {
    told = on;
    telling = null;
    return syncWatch();
  });
  return telling;
}
Engine.on("connection", ({ connected }) => {
  if (connected) (telling || Promise.resolve()).then(() => { told = null; return syncWatch(); });
});

// Only this extension's own pages (ui/) may ask for these; content scripts run in web pages.
// The URL is parsed first so "ui/../background/x.js" does not pass as a ui page.
const fromUi = (sender) => {
  if (!sender || sender.id !== browser.runtime.id) return false;
  try { return new URL(String(sender.url)).href.startsWith(browser.runtime.getURL("ui/")); } catch (e) { return false; }
};
const PRIVILEGED = new Set(["call", "startEngine", "forgetRecipe", "openSettings", "pickFolderKeeping", "takeDraft"]);

// The popup's Add box while Windows' folder picker is open (the popup closes
// behind it), with the folder picked: the popup's next opening takes it back.
// In memory (the background page is persistent), and no older than ten minutes.
let addDraft = null;
function pickFolderKeeping(start, draft) {
  const mine = { ...draft, at: Date.now() };
  addDraft = mine;
  return Engine.call("browseFolder", { start }).then((r) => {
    if (r && r.dir && addDraft === mine) mine.dir = r.dir;
    return r;
  });
}
function takeDraft() {
  const d = addDraft;
  addDraft = null;
  return Promise.resolve(d && Date.now() - d.at < 10 * 60000 ? d : null);
}

browser.runtime.onMessage.addListener((msg, sender) => {
  if (!msg || msg.resolver) return undefined;
  if (PRIVILEGED.has(msg.type) && !fromUi(sender)) return undefined;
  // A private window's tab (the page, or the protocol handler's page opened in it): the engine keeps the download in memory only.
  const priv = !!sender.tab?.incognito;
  if (msg.type === "magnet") return Capture.takeMagnet(msg.url, msg.handler ? null : sender.tab, priv);
  if (msg.type === "ftp") return Capture.takeFtp(msg.url, priv);
  if (msg.type === "call") {
    const p = Engine.call(msg.method, msg.params);
    if (msg.method === "setAutostart") p.then(() => { Engine.autostart = msg.params.on; }, () => {}); // the caller gets the rejection
    return p;
  }
  if (msg.type === "startEngine") return Engine.start();
  if (msg.type === "pickFolderKeeping") return pickFolderKeeping(msg.start, msg.draft);
  if (msg.type === "takeDraft") return takeDraft();
  if (msg.type === "forgetRecipe") return Resolver.forgetRecipe(msg.host);
  if (msg.type === "openSettings") return openSettings(msg.hash);
  return undefined;
});

// The toolbar button shows what is running, or "!" when a download needs you and the list has not shown it; it follows the engine, so it outlives the popup.
const action = browser.action || browser.browserAction; // MV3 renamed it
let badge = "";
let seen = new Set(); // ids that need the user and that the downloads list has shown (in memory: the background page is persistent)
function paintBadge(downloads) {
  const b = badgeOf(downloads, seen);
  if (b.text + b.color === badge) return;
  badge = b.text + b.color;
  action.setBadgeBackgroundColor({ color: b.color });
  action.setBadgeText({ text: b.text });
}
Engine.on("state", (st) => {
  const ds = st && st.downloads;
  seen = seenAfter(ds, seen, false);
  paintBadge(ds);
});
// With no page open the engine sends only this: what badgeOf and seenAfter read of the downloads.
Engine.on("badge", ({ running, needs }) => {
  const ds = [...needs.map((id) => ({ id, section: "needs" })), ...Array.from({ length: running }, () => ({ status: "running" }))];
  seen = seenAfter(ds, seen, false);
  paintBadge(ds);
});
Engine.on("connection", ({ connected }) => { if (!connected) { badge = ""; action.setBadgeText({ text: "" }); } });

const SETTINGS_URL = browser.runtime.getURL("ui/settings.html");
const DOWNLOADS_URL = browser.runtime.getURL("ui/popup.html");

function openDownloadsWindow(incognito) {
  return browser.windows.create({ type: "popup", url: DOWNLOADS_URL + "?window", width: 520, height: 680, focused: true, ...(incognito && { incognito: true }) });
}

async function openDownloadsPopup(incognito) {
  // The popup first gets a state without the new download; this stamp tells it to wait for one before it shows the empty welcome.
  try { await (browser.storage.session && browser.storage.session.set({ popupFor: Date.now() })); } catch { /* the welcome may flash */ }
  const popupIsOpen = async () => (await browser.runtime.getContexts({
    contextTypes: ["POPUP"], documentUrls: [DOWNLOADS_URL], incognito: !!incognito,
  })).length > 0;
  const check = browser.action && browser.runtime.getContexts;
  if (action.openPopup) {
    try {
      if (check && await popupIsOpen()) return;
      await action.openPopup();
      if (!check || await popupIsOpen()) return;
      // Chromium can resolve openPopup even when the popup has lost focus.
      // Use a browser window that can stay open.
    } catch (e) { /* The browser may refuse to open the toolbar popup. */ }
  }
  if (browser.action) await openDownloadsWindow(incognito);
}

// The settings page lives in a tab; reuse it if it's already open.
async function openSettings(hash) {
  const url = SETTINGS_URL + (typeof hash === "string" && hash.startsWith("#") && hash.length <= 200 ? hash : "");
  const tab = (await browser.tabs.query({})).find((t) => (t.url || "").startsWith(SETTINGS_URL));
  if (tab) {
    await browser.tabs.update(tab.id, { active: true, url });
    await browser.windows.update(tab.windowId, { focused: true });
    return;
  }
  const win = await browser.windows.getLastFocused().catch(() => null);
  if (win && win.type === "normal") await browser.tabs.create({ url, windowId: win.id });
  else await browser.windows.create({ url });
}

// The accent follows Firefox's theme: the engine keeps its color, so the
// Downloads window (which can't read the theme) gets it too.
async function sendThemeAccent() {
  if (!browser.theme || !Engine.connected || !Engine.settings) return; // Chromium has no theme API
  const c = themeAccent(await browser.theme.getCurrent().catch(() => null));
  if (c !== (Engine.settings.themeAccent || "")) await Engine.call("setSettings", { themeAccent: c }).catch(() => {});
}
Engine.on("connection", ({ connected }) => { if (connected) sendThemeAccent(); });
if (browser.theme) browser.theme.onUpdated.addListener(() => { sendThemeAccent(); });

// The engine shows the downloads and settings in its own Downloads window. It
// asks this extension only when that window can't be created (WebView2
// missing): this listener is all that's left for that fallback.
Engine.on("openManager", ({ hash } = {}) => {
  if (hash) return openSettings(hash === "#settings" ? "" : hash);
  return openDownloadsWindow();
});

// Once, on install: a page that says what DMS² takes over and what its prompts are for.
browser.runtime.onInstalled.addListener(async ({ reason }) => {
  if (reason === "install") {
    browser.tabs.create({ url: browser.runtime.getURL("ui/welcome.html") });
    await browser.storage.local.set({ accessNotice: "none" }); // a new install starts with the switches off, and says nothing
  } else if (reason === "update" && !(await browser.storage.local.get("accessNotice")).accessNotice) {
    // The first update to a version with the Settings switches: the old one had every permission at install. Whether
    // that grant survived isn't documented, so read it: if it is gone, the popup says so once.
    await Perms.ready;
    await browser.storage.local.set({ accessNotice: Perms.cookies() ? "none" : "lost" });
  }
});

// Every listener is registered now, before anything is awaited.
Perms.init(); // first: the features below follow it
SentCookies.init();
Resolver.init();
Capture.init();
Engine.connect();
