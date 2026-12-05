"use strict";

// Host: the one way the downloads and settings pages reach their surroundings.
// The pages never use browser.* themselves; the same pages run in the
// extension, in the engine's Downloads window and in the UI harness.
//
//   call(method, params) → Promise   an engine request
//   subscribe(fn) → stop()           fn gets { connected, error, notInstalled,
//                                    engineVersion, state, settings, autostart, recipes }
//   openSettings(hash)               show the settings page (hash like "#pia")
//   openUrl(url)                     a link that leaves DMS²
//   updateExtension(pageUrl) → status ask the browser to update the extension (extension only)
//   forgetRecipe(host)               drop a learned site
//   pageAccess                       the Settings switches for the optional permissions: state(), set(name, on),
//                                    watch(fn), notice(), dismissNotice() (extension only: the window can't ask the browser)
//   startEngine()                    start the engine again after the user quit it (extension only)
//   version                          this UI's version, compared with the engine's
//   userAgent                        sent with "Add download"; null leaves it to the engine
//   openDownloads()                  back to the downloads (only in the Downloads window)
//   pickFolderKeeping(start, draft) → { dir }  Windows' folder picker for the toolbar popup,
//                                    which closes behind it: the background keeps draft
//                                    and the folder picked (extension only)
//   takeDraft() → draft | null       that draft, once, with dir set if one was picked (extension only)

// Page access: the Settings switches (lib/permissions.js) over browser.permissions. What is on is what the browser
// has granted, not a stored flag: the user can revoke in the browser's own add-on page.
function pageAccess(browser) {
  const P = () => PermissionSwitches;
  const manifest = () => browser.runtime.getManifest();
  const state = async () => {
    const names = P().available(manifest());
    const granted = await browser.permissions.getAll();
    const d = P().declaredOf(manifest());
    return { names, on: names.filter((n) => P().isOn(n, granted, d)) };
  };
  return {
    state,
    // Turning on asks the browser, which needs a user gesture: call this first thing in the click handler.
    set(name, on) {
      const d = P().declaredOf(manifest());
      if (on) return browser.permissions.request(P().asRequest(P().needs([name], d))).then(state);
      return state().then(async (s) => {
        const { off, remove } = P().turnOff(name, s.on, d);
        // The registered script goes before the permission it needs does.
        if (off.includes("magnet") && browser.scripting) await browser.scripting.unregisterContentScripts({ ids: ["dms-magnet"] }).catch(() => {});
        const r = P().asRequest(remove);
        if (Object.keys(r).length) {
          await browser.permissions.remove(r).catch(() => {
            delete r.data_collection; // a browser that doesn't know the data categories still gives the rest back
            return Object.keys(r).length && browser.permissions.remove(r);
          });
        }
        return state();
      });
    },
    // fn runs when the grant changes, here or in the browser's add-on page.
    watch(fn) {
      browser.permissions.onAdded.addListener(fn);
      browser.permissions.onRemoved.addListener(fn);
      return () => { browser.permissions.onAdded.removeListener(fn); browser.permissions.onRemoved.removeListener(fn); };
    },
    // "lost" once, after an update that took the grants away (set in background/main.js); "done" after it was dismissed.
    notice: () => browser.storage.local.get("accessNotice").then((s) => s.accessNotice || ""),
    dismissNotice: () => browser.storage.local.set({ accessNotice: "done" }),
  };
}

// In the extension: the background page talks to the engine.
function extensionHost(browser, navigator) {
  return {
    call: (method, params) => browser.runtime.sendMessage({ type: "call", method, params }),
    subscribe(fn) {
      const port = browser.runtime.connect({ name: "ui" });
      port.onMessage.addListener(fn);
      return () => port.disconnect();
    },
    openSettings: (hash) => browser.runtime.sendMessage({ type: "openSettings", hash: hash || "" }),
    openUrl: (url) => (/^https?:\/\//i.test(url) ? browser.tabs.create({ url }) : Promise.resolve()), // not file: or javascript:
    // Firefox updates extensions itself; this asks it now, or opens the extension's AMO page.
    async updateExtension(pageUrl) {
      if (!browser.runtime.requestUpdateCheck) { await browser.tabs.create({ url: pageUrl }); return "opened"; }
      const r = await browser.runtime.requestUpdateCheck();
      return (r && r.status) || "no_update";
    },
    forgetRecipe: (host) => browser.runtime.sendMessage({ type: "forgetRecipe", host }),
    pageAccess: pageAccess(browser),
    startEngine: () => browser.runtime.sendMessage({ type: "startEngine" }),
    pickFolderKeeping: (start, draft) => browser.runtime.sendMessage({ type: "pickFolderKeeping", start, draft }),
    takeDraft: () => browser.runtime.sendMessage({ type: "takeDraft" }),
    // When the background last opened the popup for a new download (0: not known), see openDownloadsPopup in background/main.js.
    popupStamp: () => Promise.resolve(browser.storage.session && browser.storage.session.get("popupFor")).then((v) => (v && v.popupFor) || 0),
    version: browser.runtime.getManifest().version,
    userAgent: navigator.userAgent,
  };
}

// In the Downloads window (WebView2 in dms-engine.exe): the page speaks the
// engine's JSON lines itself, through bridge (window.dmsWindow, set up by the
// window before the page loads), over the window's in-memory pipe. Requests
// go through lib/rpc.js, as in background/engine.js. The window
// never says hello, so it gets no resolves and leaves the browser's user agent
// alone.
function windowHost(win, bridge) {
  const rpc = rpcClient((m) => bridge.send(JSON.stringify(m)), (f, ms) => win.setTimeout(f, ms));
  const subscribers = new Set();
  const latest = {
    connected: false, error: "", notInstalled: false, engineVersion: "",
    state: null, settings: null, autostart: false, recipes: null,
  };
  let connecting = null;
  const emit = () => {
    for (const fn of subscribers) {
      try { fn({ ...latest }); } catch (e) { report(e); }
    }
  };
  // DevTools is off in the window: a page error goes to engine.log instead.
  const report = (e) => {
    console.error(e);
    if (bridge.log) bridge.log(String((e && e.stack) || e));
  };
  if (win.addEventListener) {
    win.addEventListener("error", (ev) => report(ev.error || ev.message));
    win.addEventListener("unhandledrejection", (ev) => report(ev.reason));
  }

  // What the page got and drew, at most once a minute and only when it changed:
  // with DevTools off this is how engine.log tells "the state never arrived"
  // from "it arrived and drew nothing" (the downloads the state holds against
  // the rows in the list).
  let lastNote = 0, lastSeen = "";
  const note = (line, state) => {
    const now = Date.now();
    if (!bridge.log || now - lastNote < 60000) return;
    const doc = win.document;
    const list = doc && doc.getElementById && doc.getElementById("list");
    const seen = `${((state && state.downloads) || []).length} downloads, ` +
      `${list ? list.children.length : "?"} nodes in the list, hidden=${doc ? doc.hidden : "?"}`;
    if (seen === lastSeen) return;
    lastNote = now;
    lastSeen = seen;
    bridge.log(`state: ${line.length} bytes, ${seen}`);
  };

  bridge.onLine = (line) => {
    let msg;
    try { msg = JSON.parse(line); } catch { return; }
    if (!msg || typeof msg !== "object") return;
    if (msg.event) {
      if (msg.event !== "state" && msg.event !== "settings" && msg.event !== "recipes") return;
      latest[msg.event] = msg.data;
      if (latest.connected) emit();
      if (msg.event === "state") note(line, msg.data);
      return;
    }
    rpc.answer(msg);
  };

  function call(method, params) {
    const p = rpc.call(method, params);
    if (method === "setAutostart") p.then(() => { latest.autostart = !!(params && params.on); }, () => {});
    return p;
  }

  function connect() {
    connecting = Promise.all(["getState", "getSettings", "getAutostart", "version", "recipes"].map((m) => call(m)))
      .then(([state, settings, autostart, version, recipes]) => {
        Object.assign(latest, { state, settings, recipes, autostart: !!autostart, engineVersion: version || "", connected: true, error: "" });
      })
      .catch((e) => {
        Object.assign(latest, { connected: false, error: e.message });
        connecting = null; // the next subscribe tries again
      })
      .then(emit);
  }

  return {
    call,
    subscribe(fn) {
      subscribers.add(fn);
      // Nothing before the engine's first answer: the page would draw
      // "Engine offline" for a moment each time it opens.
      if (latest.connected || latest.error) fn({ ...latest });
      if (!connecting) connect();
      return () => subscribers.delete(fn);
    },
    openSettings: (hash) => { win.location.href = "settings.html" + (hash || ""); },
    openDownloads: () => { win.location.href = "popup.html?window"; },
    openUrl: (url) => bridge.openUrl(url),
    forgetRecipe: (host) => call("forgetRecipe", { host }),
    get version() { return latest.engineVersion; }, // the window is part of the engine
    userAgent: null,
  };
}

// Where the pages run: a Host already set (the harness sets its own) is kept.
function pickHost(win) {
  if (win.Host) return win.Host;
  if (win.chrome && win.chrome.webview && win.dmsWindow) return windowHost(win, win.dmsWindow);
  if (win.browser && win.browser.runtime) return extensionHost(win.browser, win.navigator || {});
  return null;
}

if (typeof window !== "undefined") window.Host = pickHost(window);
if (typeof module !== "undefined") module.exports = { pickHost };
