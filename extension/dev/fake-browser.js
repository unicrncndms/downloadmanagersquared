"use strict";

// The harness's Host (see ui/host.js), set before host.js loads so it is kept:
// the pages are fed the fixture from dev/fixtures.js, and what they ask for is
// kept in window.calls. A fixture's `host` overrides version, userAgent
// and openDownloads (e.g. the Downloads window's).

window.calls = [];
window.errs = [];
window.onerror = (msg, src, line) => { window.errs.push(`${msg} @ ${src}:${line}`); };

(() => {
  const listeners = [];
  const record = (m) => { window.calls.push(m); return Promise.resolve(); };
  const hostFixture = () => Object.assign({ version: "0.3.0", userAgent: navigator.userAgent }, window.fixture().host);

  // setSettings changes the fixture's settings, as the engine would, and feeds them.
  const applySettings = (patch) => {
    const f = window.fixture();
    f.settings = { ...f.settings, ...patch };
    window.feed(f);
    return f.settings;
  };

  // setInterface changes one connection's colour or PIA region, as the engine would, and feeds it.
  const applyInterface = ({ id, color, piaRegion, tunnelColor, hidden }) => {
    const f = window.fixture();
    if (Number.isInteger(tunnelColor)) f.state = { ...f.state, interfaces: f.state.interfaces.map((i) => (i.id === id + "~vpn" ? { ...i, color: tunnelColor } : i)) };
    if (typeof hidden === "boolean") f.state = { ...f.state, interfaces: f.state.interfaces.map((i) => (i.id === id ? { ...i, hidden, enabled: hidden ? false : i.enabled } : i)) };
    if (Number.isInteger(color) && color >= 0 && color < 6) {
      f.state = { ...f.state, interfaces: f.state.interfaces.map((i) => (i.id === id ? { ...i, color } : i)) };
    }
    if (typeof piaRegion === "string") {
      f.state = { ...f.state, interfaces: f.state.interfaces.map((i) => (i.id === id ? { ...i, piaRegion } : i)) };
    }
    window.feed(f);
  };

  // Hands every subscriber a message, as the background does on each change.
  window.feed = (m) => { for (const f of listeners) f(m); };

  window.Host = {
    // A fixture's `files` answers torrentFiles, by download id; its `lines` checkLines.
    call: (method, params) => record({ call: method, params })
      .then(() => method === "setSettings" ? applySettings(params) : method === "setInterface" ? applyInterface(params) : method === "setPiaRules" ? applySettings({ piaPrefer: params.prefer, piaAvoid: params.avoid }) : method === "torrentFiles" ? (window.fixture().files || {})[params.id] || []
        : method === "sftpHostKeys" || method === "sftpLogins" ? (window.fixture()[method] || [])
        : method === "installedBrowsers" ? window.fixture().browsers || []
        : method === "browseFolder" ? { dir: "D:\\Picked" }
        : method === "checkLines" ? window.fixture().lines || []
        : method === "piaTunnelLimit" ? 32
        : method === "piaRegions" ? window.fixture().piaRegions || []
        : method === "diagnostics" ? `DMS² 0.3.0 diagnostics (harness)
Download ${params.id}` : method === "downloadLog" ? (window.fixture().logs || {})[params.id] || [] : undefined),
    subscribe(fn) {
      listeners.push(fn);
      setTimeout(() => fn(window.fixture()), 0);
      return () => listeners.splice(listeners.indexOf(fn), 1);
    },
    openSettings: (hash) => record({ openSettings: hash }),
    openUrl: (url) => record({ openUrl: url }),
    // Only in the Downloads window.
    get openDownloads() { return hostFixture().openDownloads ? () => record({ openDownloads: true }) : undefined; },
    forgetRecipe: (host) => record({ forgetRecipe: host }),
    startEngine: () => record({ startEngine: true }),
    // The toolbar popup's folder picker: answers at once, as if the popup had stayed open.
    pickFolderKeeping: (start, draft) => record({ pickFolderKeeping: start, draft }).then(() => ({ dir: "D:\\Picked" })),
    takeDraft: () => Promise.resolve(null),
    // The page-access switches, granted at once as if the browser's prompt were accepted; none in the Downloads window.
    get pageAccess() {
      if (hostFixture().openDownloads) return undefined;
      const a = (window.fakeAccess = window.fakeAccess || { names: PermissionSwitches.available({ manifest_version: 2 }), on: [], fns: [] });
      const state = () => Promise.resolve({ names: a.names, on: a.on.slice() });
      return {
        state,
        set(name, on) {
          record({ pageAccess: name, on });
          if (on) a.on = [...new Set([...a.on, ...PermissionSwitches.closure(name, a.names)])];
          else a.on = a.on.filter((n) => !PermissionSwitches.closure(n, a.names).includes(name));
          a.fns.forEach((f) => f());
          return state();
        },
        watch: (fn) => a.fns.push(fn),
        notice: () => Promise.resolve("none"),
        dismissNotice: () => Promise.resolve(),
      };
    },
    get version() { return hostFixture().version; },
    get userAgent() { return hostFixture().userAgent; },
  };
})();
