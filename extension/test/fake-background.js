"use strict";

// Loads the background scripts, in manifest order, against a fake browser the
// test drives: events are fired by name ("downloads.onCreated"), and what the
// scripts ask of the engine lands in `engine` instead of a native port. Time
// is a fake clock; `advance(ms)` runs the timeouts that come due.

const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const root = path.join(__dirname, "..");
const manifest = JSON.parse(fs.readFileSync(path.join(root, "manifest.json"), "utf8"));

const clone = (v) => (v === undefined ? v : JSON.parse(JSON.stringify(v)));

function storageArea(data) {
  return {
    data,
    async get(keys) {
      const list = keys === undefined || keys === null ? Object.keys(data) : [].concat(keys);
      const out = {};
      for (const k of list) if (k in data) out[k] = clone(data[k]);
      return out;
    },
    async set(o) { Object.assign(data, clone(o)); },
    async remove(keys) { for (const k of [].concat(keys)) delete data[k]; },
  };
}

// shared: what outlives a restart of the background (storage, open windows).
// cookieJar: the cookies each store holds, by store id; cookies.getAll hands
// out the asked store's (the real browser also filters them by URL).
function load({ shared = { local: {}, session: {}, windows: new Map(), nextId: { v: 100 } }, scripts, session = true, now = 1000000, cookieJar = {}, chromium = false, granted: grantedOption } = {}) {
  const listeners = {};
  const calls = [];
  const specs = {}; // webRequest extraInfoSpec each event was given
  const engine = [];
  const clock = { now, timers: [] };
  const ev = (name) => ({
    addListener: (f, filter, extra) => {
      if (chromium && (extra || []).includes("blocking")) throw new Error("You do not have permission to use blocking webRequest listeners");
      specs[name] = extra;
      (listeners[name] = listeners[name] || []).push(f);
    },
    removeListener: (f) => { listeners[name] = (listeners[name] || []).filter((g) => g !== f); },
    hasListener: (f) => (listeners[name] || []).includes(f),
  });
  const rec = (name, result) => (...args) => {
    calls.push([name, ...args]);
    return Promise.resolve(typeof result === "function" ? result(...args) : result);
  };
  const id = () => shared.nextId.v++;
  const stores = [];

  const browser = {
    runtime: {
      id: "dms@test",
      getURL: (p) => "moz-extension://x/" + p,
      getManifest: () => manifest,
      connectNative: () => ({ onMessage: ev("port.onMessage"), onDisconnect: ev("port.onDisconnect"), postMessage() {}, disconnect() {} }),
      onMessage: ev("runtime.onMessage"),
      onConnect: ev("runtime.onConnect"),
      onInstalled: ev("runtime.onInstalled"),
    },
    storage: { local: storageArea(shared.local), session: session ? storageArea(shared.session) : undefined },
    proxy: { onRequest: ev("proxy.onRequest"), onError: ev("proxy.onError") },
    webRequest: {
      onBeforeRequest: ev("webRequest.onBeforeRequest"), onHeadersReceived: ev("webRequest.onHeadersReceived"),
      onSendHeaders: ev("webRequest.onSendHeaders"), onErrorOccurred: ev("webRequest.onErrorOccurred"),
      onBeforeSendHeaders: ev("webRequest.onBeforeSendHeaders"),
    },
    webNavigation: { onCommitted: ev("webNavigation.onCommitted"), onHistoryStateUpdated: ev("webNavigation.onHistoryStateUpdated") },
    downloads: { onCreated: ev("downloads.onCreated"), search: rec("downloads.search", (q) => [(shared.downloadItems || {})[q.id]].filter(Boolean)), cancel: rec("downloads.cancel"), erase: rec("downloads.erase"), download: rec("downloads.download") },
    cookies: { getAll: rec("cookies.getAll", (q) => (cookieJar[q.storeId || "firefox-default"] || []).slice()), set: rec("cookies.set") },
    browserAction: { setBadgeText: rec("browserAction.setBadgeText"), setBadgeBackgroundColor: rec("browserAction.setBadgeBackgroundColor") },
    notifications: { create: rec("notifications.create") },
    theme: { getCurrent: rec("theme.getCurrent", () => shared.theme || { colors: null }), onUpdated: ev("theme.onUpdated") },
    contextMenus: { create: rec("contextMenus.create"), onClicked: ev("contextMenus.onClicked") },
    menus: { onShown: ev("menus.onShown"), update: rec("menus.update"), refresh: rec("menus.refresh") },
    contextualIdentities: {
      create: rec("contextualIdentities.create", (o) => {
        const c = { ...o, cookieStoreId: "firefox-container-" + id() };
        stores.push(c);
        return c;
      }),
      query: rec("contextualIdentities.query", () => stores.slice()),
      remove: rec("contextualIdentities.remove"),
      onRemoved: ev("contextualIdentities.onRemoved"),
    },
    windows: {
      create: rec("windows.create", (o) => {
        const w = { id: id(), state: o.state || "normal", tabs: [{ id: id(), url: o.url }] };
        shared.windows.set(w.id, w);
        return w;
      }),
      get: (wid) => (shared.windows.has(wid) ? Promise.resolve(shared.windows.get(wid)) : Promise.reject(new Error("no window"))),
      update: rec("windows.update", (wid, o) => { const w = shared.windows.get(wid); if (w && o.state) w.state = o.state; }),
      remove: rec("windows.remove", (wid) => { shared.windows.delete(wid); }),
      getLastFocused: rec("windows.getLastFocused", null),
      onRemoved: ev("windows.onRemoved"),
    },
    tabs: {
      query: rec("tabs.query", []),
      get: (tid) => Promise.resolve({ id: tid, url: "" }),
      remove: rec("tabs.remove"), update: rec("tabs.update"), create: rec("tabs.create"),
      sendMessage: rec("tabs.sendMessage"), executeScript: rec("tabs.executeScript"),
      onUpdated: ev("tabs.onUpdated"), onCreated: ev("tabs.onCreated"), onRemoved: ev("tabs.onRemoved"),
    },
  };

  if (chromium) { // what MV3 Chromium has: no proxy, containers, theme, menus; the action API; strict calls
    for (const k of ["proxy", "theme", "menus", "contextualIdentities"]) delete browser[k];
    browser.action = browser.browserAction;
    delete browser.browserAction;
    browser.runtime.getManifest = () => ({ version: "0.0.0", manifest_version: 3, permissions: ["webRequest"] });
    const made = new Set();
    const create = browser.contextMenus.create;
    browser.contextMenus.create = (o) => { if (made.has(o.id)) throw new Error("Cannot create item with duplicate id " + o.id); made.add(o.id); return create(o); };
    const strict = (name, bad) => { const f = browser[name.split(".")[0]][name.split(".")[1]]; browser[name.split(".")[0]][name.split(".")[1]] = (...a) => { if (bad(a[0] || {})) throw new Error("Unexpected property in " + name); return f(...a); }; };
    strict("cookies.getAll", (q) => "firstPartyDomain" in q || "partitionKey" in q || q.storeId === undefined && "storeId" in q);
    strict("downloads.download", (q) => "cookieStoreId" in q);
    browser.webRequest.OnSendHeadersOptions = { EXTRA_HEADERS: "extraHeaders" };
  }
  // What the user has granted: by default everything the manifest names, required or optional. A test passes
  // `granted` to start with less, and grants or revokes later (the APIs a permission gates appear and vanish with it).
  const names = [...(manifest.permissions || []), ...(manifest.optional_permissions || []), ...(manifest.optional_host_permissions || [])];
  const isHost = (p) => p === "<all_urls>" || p.includes("://");
  const granted = grantedOption
    ? clone(grantedOption)
    : { permissions: names.filter((p) => !isHost(p) && (!chromium || !["proxy", "webRequestBlocking", "contextualIdentities", "theme", "menus"].includes(p))).concat(chromium ? ["scripting"] : []), origins: names.filter(isHost).concat(chromium || manifest.permissions.includes("<all_urls>") ? ["<all_urls>"] : []) };
  const registered = shared.registeredScripts || (shared.registeredScripts = new Map()); // kept by the browser across restarts
  browser.scripting = {
      executeScript: rec("scripting.executeScript"),
    registerContentScripts: rec("scripting.registerContentScripts", (list) => { for (const s of list) { if (registered.has(s.id)) throw new Error("Duplicate script ID " + s.id); registered.set(s.id, s); } }),
    unregisterContentScripts: rec("scripting.unregisterContentScripts", ({ ids }) => { for (const i of ids) registered.delete(i); }),
    getRegisteredContentScripts: ({ ids }) => Promise.resolve(ids.filter((i) => registered.has(i)).map((i) => registered.get(i))),
  };
  const gates = { webRequest: "webRequest", webNavigation: "webNavigation", cookies: "cookies", proxy: "proxy", scripting: "scripting" };
  const apis = Object.fromEntries(Object.keys(gates).map((k) => [k, browser[k]]));
  const applyGrant = () => {
    for (const k of Object.keys(gates)) {
      if (granted.permissions.includes(gates[k]) && apis[k]) browser[k] = apis[k];
      else {
        delete browser[k];
        for (const name of Object.keys(listeners)) if (name.startsWith(k + ".")) delete listeners[name]; // the browser drops them with the API
      }
    }
  };
  applyGrant();
  browser.permissions = {
    getAll: () => Promise.resolve(clone(granted)),
    onAdded: ev("permissions.onAdded"), onRemoved: ev("permissions.onRemoved"),
  };
  const change = (name, p, add) => {
    for (const k of ["permissions", "origins"]) {
      const list = granted[k];
      for (const x of p[k] || []) {
        const i = list.indexOf(x);
        if (add && i < 0) list.push(x);
        if (!add && i >= 0) list.splice(i, 1);
      }
    }
    applyGrant();
    return Promise.all((listeners[name] || []).map((f) => f(clone(p)))).then(() => settle());
  };
  const grant = (p) => change("permissions.onAdded", p, true);
  const revoke = (p) => change("permissions.onRemoved", p, false);
  const ctx = vm.createContext({
    browser, console: { log() {}, warn() {}, error() {}, info() {} }, URL, URLSearchParams, Promise,
    navigator: { userAgent: "test" }, screen: { availWidth: 1920, availHeight: 1080, availLeft: 0, availTop: 0 },
    Date: { now: () => clock.now },
    setTimeout: (f, ms) => { clock.timers.push({ at: clock.now + (ms || 0), f }); return clock.timers.length; },
    clearTimeout: (n) => { if (clock.timers[n - 1]) clock.timers[n - 1].f = null; },
  });
  for (const file of scripts || manifest.background.scripts) {
    vm.runInContext(fs.readFileSync(path.join(root, file), "utf8"), ctx, { filename: file });
  }
  const get = (name) => vm.runInContext(name, ctx);

  // The engine: connected, with one interface per entry of ifaces.
  const E = get("Engine");
  E.rpc.pending.clear(); // the real hello, never answered here
  // The engine keeps every browser's recipes (shared.engineRecipes), as the real one does.
  const recipes = (shared.engineRecipes = shared.engineRecipes || {});
  const stepBacks = (shared.engineStepBacks = shared.engineStepBacks || {});
  E.call = (method, params) => {
    engine.push({ method, params: clone(params) });
    if (method === "hello") return new Promise(() => {}); // never answered here: tests connect() by hand
    if (method === "recipes") return Promise.resolve(clone(recipes));
    // Each change goes to every client as a "recipes" event, after the answer.
    const changed = () => { Promise.resolve().then(() => E.emit("recipes", clone(recipes))); return Promise.resolve(null); };
    if (method === "setRecipe" || method === "forgetRecipe") {
      if (params.recipe) recipes[params.host] = clone(params.recipe);
      else delete recipes[params.host];
      return changed();
    }
    if (method === "stepBacks") {
      let changedAny = false;
      for (const [h, n] of Object.entries(params.stepBacks)) if (params.set || !(h in stepBacks)) { changedAny = changedAny || stepBacks[h] !== n; stepBacks[h] = n; }
      if (changedAny) Promise.resolve().then(() => E.emit("stepBacks", clone(stepBacks)));
      return Promise.resolve(clone(stepBacks));
    }
    return Promise.resolve(method === "add" ? { id: "d" + engine.length } : {});
  };
  const connect = (ifaces = [{ id: "eth", present: true, socksPort: 5001 }], settings = { thresholdBytes: 100e6 }) => {
    E.settings = settings;
    E.state = { interfaces: ifaces };
    E.setConnected(true, "");
  };

  const fire = (name, ...args) => (listeners[name] || []).map((f) => f(...args));
  const settle = () => new Promise((r) => setImmediate(r)).then(() => new Promise((r) => setImmediate(r)));
  const advance = async (ms) => {
    const until = clock.now + ms;
    for (;;) {
      const due = clock.timers.filter((t) => t.f && t.at <= until).sort((a, b) => a.at - b.at)[0];
      if (!due) break;
      clock.now = Math.max(clock.now, due.at);
      const f = due.f;
      due.f = null;
      f();
      await settle();
    }
    clock.now = until;
  };

  return { grant, revoke, browser, listeners, specs, calls, engine, clock, shared, fire, settle, advance, get, connect, Engine: E, Resolver: get("Resolver"), Capture: get("Capture") };
}

module.exports = { load };
