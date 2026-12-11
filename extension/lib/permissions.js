// @ts-check
"use strict";

// The Settings switches and the permissions each one asks for and gives back.
// One table, used to request, to remove and to read the state, so they can't drift apart.
// Pure: the manifest and the granted set (permissions.getAll()) are passed in.
const PermissionSwitches = (() => {
const SWITCHES = {
  logins: {
    permissions: ["cookies", "webRequest"], origins: ["<all_urls>"], data: ["websiteActivity"],
  },
  // The resolver and the landing-page history. contextualIdentities stays required: Firefox doesn't allow it as optional (and it has no warning).
  perip: {
    requires: ["logins", "takeover"], permissions: ["proxy", "tabs", "webNavigation"], origins: [], data: ["websiteContent"],
  },
  // The Firefox resolver uses the same blocking permission to fence its containers.
  takeover: { manifestVersion: 2, permissions: ["webRequest", "webRequestBlocking"], origins: ["<all_urls>"], data: [] },
  // Chromium only: Firefox catches these links with protocol_handlers, which needs no permission.
  magnet: { manifestVersion: 3, permissions: ["scripting"], origins: ["<all_urls>"], data: [] },
};

// The switch and what it requires, transitively.
function closure(name, names) {
  if (!names.includes(name)) return [];
  const s = SWITCHES[name];
  return [name, ...(s.requires || []).flatMap((n) => closure(n, names))];
}

// What the manifest lets be requested at runtime: only these can be asked for or removed.
function declaredOf(m) {
  const opt = [...(m.optional_permissions || [])];
  const isHost = (p) => p.includes("://") || p === "<all_urls>";
  const hosts = [...(m.optional_host_permissions || []), ...opt.filter(isHost)];
  const g = (m.browser_specific_settings && m.browser_specific_settings.gecko) || {};
  return {
    names: available(m),
    permissions: opt.filter((p) => !isHost(p)),
    origins: hosts,
    data: (g.data_collection_permissions && g.data_collection_permissions.optional) || [],
  };
}

// The switches this browser can offer.
function available(m) {
  return Object.keys(SWITCHES).filter((n) => !SWITCHES[n].manifestVersion || SWITCHES[n].manifestVersion === m.manifest_version);
}

// Everything the given switches ask for, cut to what the manifest declares optional.
function needs(names, declared) {
  const out = { permissions: new Set(), origins: new Set(), data: new Set() };
  for (const n of names.flatMap((name) => closure(name, declared.names))) {
    const s = SWITCHES[n];
    s.permissions.forEach((p) => declared.permissions.includes(p) && out.permissions.add(p));
    s.origins.forEach((o) => declared.origins.includes(o) && out.origins.add(o));
    s.data.forEach((d) => declared.data.includes(d) && out.data.add(d));
  }
  return { permissions: [...out.permissions], origins: [...out.origins], data_collection: [...out.data] };
}

// A permissions.request() argument without empty keys (Chromium rejects data_collection).
function asRequest(n) {
  const r = {};
  for (const k of ["permissions", "origins", "data_collection"]) if (n[k].length) r[k] = n[k];
  return r;
}

// Whether a switch shows as on: everything it needs is granted, which the user can change in the browser too.
// Data categories aren't read back: the browser grants them together with the rest.
function isOn(name, granted, declared) {
  if (!declared.names.includes(name)) return false;
  const n = needs([name], declared);
  const has = new Set(granted.permissions || []);
  const hosts = new Set(granted.origins || []);
  return n.permissions.every((p) => has.has(p)) && n.origins.every((o) => hosts.has(o) || hosts.has("<all_urls>"));
}

// Turning `name` off: the switches that go off with it (those that require it, if on) and what to remove,
// which is only what no switch that stays on still needs.
function turnOff(name, on, declared) {
  const off = on.filter((n) => closure(n, declared.names).includes(name));
  if (!off.includes(name)) off.push(name);
  const gone = needs(off, declared);
  const kept = needs(on.filter((n) => !off.includes(n)), declared);
  const minus = (a, b) => a.filter((x) => !b.includes(x));
  return {
    off,
    remove: {
      permissions: minus(gone.permissions, kept.permissions),
      origins: minus(gone.origins, kept.origins),
      data_collection: minus(gone.data_collection, kept.data_collection),
    },
  };
}

// Chromium always captures after the browser starts a download. The Downloads window has no browser grant to read.
function warnBeforeTakeover(settings, access) {
  return (settings?.vpnHttp === "vpn" || settings?.vpnTorrent === "vpn") && !access?.on.includes("takeover");
}

// The one line the downloads list shows where a feature that is off would have mattered, or "".
// access: { names, on } (what is offered, what is on); notice: "lost" once after an update that took the grants away.
// A download that stopped (failed, or paused with an error) hints at logins when the engine says a link got a web page
// or an HTTP 401/403 (needsLogin): a download whose every link was refused ends paused, not failed.
function accessHint(access, downloads, notice) {
  if (!access) return "";
  const on = (n) => access.on.includes(n);
  const has = (n) => access.names.includes(n);
  if (notice === "lost" && has("logins") && !on("logins")) {
    return "DMS² now asks before using page access: turn on \"Sites you're logged in to\" and \"One link per connection\" in Settings, under Sites and logins, to keep them.";
  }
  const links = (downloads || []).flatMap((d) => Object.values(d.links || {}));
  if (has("perip") && !on("perip") && links.some((l) => l.label === "Needs Firefox or a Firefox-based browser open")) {
    return "Some links give each connection its own address. Turn on \"One link per connection\" in Settings, under Sites and logins, to open them in this browser.";
  }
  const stopped = (d) => d.status === "failed" || (d.status === "paused" && !!d.error);
  if (has("logins") && !on("logins") && (downloads || []).some((d) => stopped(d) && d.needsLogin)) {
    return "A download failed as if its site needs your login. Turn on \"Sites you're logged in to\" in Settings, under Sites and logins.";
  }
  return "";
}

return { SWITCHES, closure, declaredOf, available, needs, asRequest, isOn, turnOff, warnBeforeTakeover, accessHint };
})();

if (typeof module !== "undefined") module.exports = PermissionSwitches;
