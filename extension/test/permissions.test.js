"use strict";

// lib/permissions.js: which optional permissions each Page access switch needs, and when a download shows the logged-in hint.
const test = require("node:test");
const assert = require("node:assert/strict");
const { declaredOf, available, needs, asRequest, isOn, turnOff, warnBeforeTakeover } = require("../lib/permissions.js");

// The optional sets the two manifests declare (manifest.test checks the manifests against these).
const ff = {
  manifest_version: 2,
  optional_permissions: ["cookies", "webRequest", "webRequestBlocking", "proxy", "tabs", "webNavigation", "<all_urls>"],
  browser_specific_settings: { gecko: { data_collection_permissions: { optional: ["websiteActivity", "websiteContent"] } } },
};
const cr = { manifest_version: 3, optional_permissions: ["cookies", "webRequest", "tabs", "webNavigation", "scripting"], optional_host_permissions: ["<all_urls>"] };
const dFf = declaredOf(ff);
const dCr = declaredOf(cr);

test("declaredOf splits permissions, hosts and data categories, for MV2 and MV3 spellings", () => {
  assert.deepEqual(dFf.origins, ["<all_urls>"]);
  assert.ok(!dFf.permissions.includes("<all_urls>"));
  assert.deepEqual(dFf.data, ["websiteActivity", "websiteContent"]);
  assert.deepEqual(dCr.origins, ["<all_urls>"]);
  assert.deepEqual(dCr.data, []);
});

test("Firefox: takeover and logins ask separately; per-IP needs both for its container", () => {
  assert.deepEqual(needs(["takeover"], dFf), { permissions: ["webRequest", "webRequestBlocking"], origins: ["<all_urls>"], data_collection: [] });
  assert.deepEqual(needs(["logins"], dFf), { permissions: ["cookies", "webRequest"], origins: ["<all_urls>"], data_collection: ["websiteActivity"] });
  const p = needs(["perip"], dFf);
  assert.deepEqual(p.permissions.sort(), ["cookies", "proxy", "tabs", "webNavigation", "webRequest", "webRequestBlocking"]);
  assert.deepEqual(p.origins, ["<all_urls>"]);
  assert.deepEqual(p.data_collection.sort(), ["websiteActivity", "websiteContent"]);
});

test("Chromium: no proxy, blocking or data categories; the content script switch is offered there only", () => {
  assert.deepEqual(available(cr), ["logins", "perip", "magnet"]);
  assert.deepEqual(available(ff), ["logins", "perip", "takeover"]);
  assert.deepEqual(asRequest(needs(["takeover"], dCr)), {});
  const p = needs(["perip"], dCr);
  assert.deepEqual(p.permissions.sort(), ["cookies", "tabs", "webNavigation", "webRequest"]);
  assert.deepEqual(asRequest(p), { permissions: p.permissions, origins: ["<all_urls>"] });
  assert.deepEqual(needs(["magnet"], dCr), { permissions: ["scripting"], origins: ["<all_urls>"], data_collection: [] });
});

test("state reads the granted set; revoking one permission turns the switch off", () => {
  const all = { permissions: ["cookies", "webRequest", "webRequestBlocking"], origins: ["<all_urls>"] };
  assert.equal(isOn("logins", all, dFf), true);
  assert.equal(isOn("takeover", all, dFf), true);
  assert.equal(isOn("takeover", { ...all, permissions: ["cookies", "webRequest"] }, dFf), false);
  assert.equal(isOn("takeover", all, dCr), false);
  assert.equal(isOn("perip", all, dFf), false);
  assert.equal(isOn("logins", { ...all, origins: [] }, dFf), false);
  assert.equal(isOn("logins", { permissions: ["cookies"], origins: ["<all_urls>"] }, dFf), false);
});

test("turning logins off turns per-IP off; per-IP off keeps what logins needs", () => {
  const a = turnOff("logins", ["logins", "perip", "takeover"], dFf);
  assert.deepEqual(a.off.sort(), ["logins", "perip"]);
  assert.deepEqual(a.remove.permissions.sort(), ["cookies", "proxy", "tabs", "webNavigation"]);
  assert.deepEqual(a.remove.origins, []);
  const b = turnOff("perip", ["logins", "perip", "takeover"], dFf);
  assert.deepEqual(b.off, ["perip"]);
  assert.deepEqual(b.remove.permissions.sort(), ["proxy", "tabs", "webNavigation"]);
  assert.deepEqual(b.remove.origins, []);
  assert.deepEqual(b.remove.data_collection, ["websiteContent"]);
});

test("turning Firefox takeover off disables per-IP and returns blocking access while preserving logins", () => {
  const a = turnOff("takeover", ["logins", "perip", "takeover"], dFf);
  assert.deepEqual(a.off, ["perip", "takeover"]);
  assert.deepEqual(a.remove.permissions.sort(), ["proxy", "tabs", "webNavigation", "webRequestBlocking"]);
  assert.deepEqual(a.remove.origins, []);
  assert.deepEqual(a.remove.data_collection, ["websiteContent"]);
  assert.deepEqual(turnOff("takeover", ["takeover"], dFf).remove, needs(["takeover"], dFf));
  assert.deepEqual(turnOff("logins", ["logins", "takeover"], dFf).remove, {
    permissions: ["cookies"], origins: [], data_collection: ["websiteActivity"],
  });
});

test("VPN-only warning covers both modes and Chromium, and hides with Firefox takeover granted", () => {
  const firefoxOff = { names: available(ff), on: ["logins"] };
  const firefoxOn = { names: available(ff), on: ["takeover"] };
  const chromium = { names: available(cr), on: ["logins", "perip"] };
  assert.equal(warnBeforeTakeover(undefined, firefoxOff), false);
  assert.equal(warnBeforeTakeover({ vpnHttp: "alongside", vpnTorrent: "off" }, firefoxOff), false);
  for (const settings of [{ vpnHttp: "vpn" }, { vpnTorrent: "vpn" }]) {
    assert.equal(warnBeforeTakeover(settings, firefoxOff), true);
    assert.equal(warnBeforeTakeover(settings, chromium), true);
    assert.equal(warnBeforeTakeover(settings, firefoxOn), false);
  }
});

test("Chromium: <all_urls> stays while the other switch that needs it is on", () => {
  const a = turnOff("logins", ["logins", "magnet"], dCr);
  assert.deepEqual(a.off, ["logins"]);
  assert.deepEqual(a.remove.origins, []);
  assert.deepEqual(a.remove.permissions.sort(), ["cookies", "webRequest"]);
  const b = turnOff("magnet", ["logins", "magnet"], dCr);
  assert.deepEqual(b.remove, { permissions: ["scripting"], origins: [], data_collection: [] });
});

test("the hint: lost grants once, per-IP links that wait, a failure that looks like a login; nothing when the switch is on", () => {
  const { accessHint } = require("../lib/permissions.js");
  const off = { names: ["logins", "perip"], on: [] };
  const all = { names: ["logins", "perip"], on: ["logins", "perip"] };
  const waiting = [{ id: "1", status: "running", links: { eth: { label: "Needs Firefox or a Firefox-based browser open" } } }];
  const failed = [{ id: "2", status: "failed", needsLogin: true, error: "all links failed", links: {} }];
  // What the engine sends when every link got a web page or a 403: paused with an error, needsLogin set.
  const refused = [{ id: "3", status: "paused", needsLogin: true, error: "Paused: no connection can reach the file; resume to try them again", links: {} }];
  const pausedByUser = [{ id: "5", status: "paused", needsLogin: true, links: {} }];
  const other = [{ id: "4", status: "failed", error: "Log in to the drive: disk full", links: {} }];
  assert.match(accessHint(off, [], "lost"), /logged in to" and "One link per connection/);
  assert.equal(accessHint(off, [], "none"), "");
  assert.equal(accessHint(all, [], "lost"), "");
  assert.match(accessHint(off, waiting, ""), /One link per connection/);
  assert.equal(accessHint(all, waiting, ""), "");
  assert.match(accessHint(off, failed, ""), /logged in to/);
  assert.equal(accessHint(all, failed, ""), "");
  assert.match(accessHint(off, refused, ""), /logged in to/);
  assert.equal(accessHint(off, other, ""), "", "only the engine's needsLogin, not words in the text");
  assert.equal(accessHint(off, pausedByUser, ""), "", "a pause the user made is not a failure");
  assert.equal(accessHint(null, failed, "lost"), "", "the Downloads window has no switches to point at");
  assert.equal(accessHint({ names: ["logins", "perip"], on: ["logins"] }, waiting, ""), "Some links give each connection its own address. Turn on \"One link per connection\" in Settings, under Sites and logins, to open them in this browser.");
});

// The shipped manifests against the table.
const fs = require("fs");
const path = require("path");
const { chromiumManifest } = require("../dev/chromium.js");
const { SWITCHES } = require("../lib/permissions.js");
const mFf = JSON.parse(fs.readFileSync(path.join(__dirname, "..", "manifest.json"), "utf8"));
const mCr = chromiumManifest(mFf);

test("the shared welcome and Settings switches all have permission table entries", () => {
  const access = fs.readFileSync(path.join(__dirname, "../ui/access.js"), "utf8");
  const settings = fs.readFileSync(path.join(__dirname, "../ui/settings.html"), "utf8");
  const entries = require("node:vm").runInNewContext(access + "\nACCESS_SWITCHES;");
  assert.deepEqual(Object.keys(entries).sort(), Object.keys(SWITCHES).sort());
  const ids = [...settings.matchAll(/<label for="(p[A-Z]\w+)"><\/label>/g)].map((m) => m[1]);
  assert.deepEqual(ids.sort(), Object.values(entries).sort());
});

test("the Firefox welcome page explains the magnet chooser and the Add fallback", async () => {
  const code = fs.readFileSync(path.join(__dirname, "../ui/access.js"), "utf8");
  for (const [names, on] of [[[], []], [["magnet"], []], [["magnet"], ["magnet"]]]) {
    const magnetDescription = { textContent: "They open in DMS²." };
    const magnetNow = {};
    const box = { querySelector: () => ({ replaceChildren() {} }) };
    require("node:vm").runInNewContext(code + "\ninitWelcomeAccess(box, () => {});", {
      box,
      el() {},
      $: (id) => ({ magnetDescription, magnetNow })[id],
      Host: { pageAccess: { state: async () => ({ names, on }), watch() {} } },
    });
    await Promise.resolve();
    if (names.includes("magnet")) {
      assert.equal(magnetNow.hidden, !on.includes("magnet"));
      assert.equal(magnetDescription.textContent, "They open in DMS².");
    } else {
      assert.equal(magnetNow.hidden, false);
      const { name } = mFf.protocol_handlers.find((p) => p.protocol === "magnet");
      assert.equal(name, "DMS² (Firefox extension)");
      assert.ok(magnetDescription.textContent.startsWith(`Choose ${name} if Firefox asks.`));
      assert.match(magnetDescription.textContent, /Applications in Firefox Settings \(under Downloads/);
      assert.match(magnetDescription.textContent, /paste a magnet link into Add/);
    }
  }
});

test("every permission a switch names is declared optional where the browser has it, and never also required", () => {
  for (const m of [mFf, mCr]) {
    const d = declaredOf(m);
    for (const n of available(m)) {
      const s = SWITCHES[n];
      for (const p of s.permissions) {
        const droppedHere = m === mCr && p === "proxy";
        assert.equal(d.permissions.includes(p), !droppedHere, `${n} ${p}`);
      }
      for (const o of s.origins) assert.ok(d.origins.includes(o), `${n} ${o}`);
    }
    const mapped = needs(d.names, d);
    assert.deepEqual(mapped.permissions.sort(), d.permissions.sort());
    assert.deepEqual(mapped.origins.sort(), d.origins.sort());
    assert.deepEqual(mapped.data_collection.sort(), d.data.sort());
    for (const p of [...d.permissions, ...d.origins]) assert.ok(!m.permissions.includes(p), p);
  }
});

test("the install asks only for the basic set; data categories split into required and optional", () => {
  for (const p of ["nativeMessaging", "downloads", "storage", "contextMenus", "notifications"]) {
    assert.ok(mFf.permissions.includes(p) && mCr.permissions.includes(p), p);
  }
  assert.ok(!mFf.permissions.includes("<all_urls>") && !mFf.permissions.includes("cookies") && !mFf.permissions.includes("tabs"));
  const dc = mFf.browser_specific_settings.gecko.data_collection_permissions;
  assert.deepEqual(dc.required, ["browsingActivity"]);
  assert.deepEqual([...dc.optional].sort(), ["websiteActivity", "websiteContent"]);
});
