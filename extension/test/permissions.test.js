"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { declaredOf, available, needs, asRequest, isOn, turnOff } = require("../lib/permissions.js");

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

test("Firefox: logins asks for cookies and the blocking hook; per-IP also for everything logins asks for", () => {
  assert.deepEqual(needs(["logins"], dFf), { permissions: ["cookies", "webRequest", "webRequestBlocking"], origins: ["<all_urls>"], data_collection: ["websiteActivity"] });
  const p = needs(["perip"], dFf);
  assert.deepEqual(p.permissions.sort(), ["cookies", "proxy", "tabs", "webNavigation", "webRequest", "webRequestBlocking"]);
  assert.deepEqual(p.origins, ["<all_urls>"]);
  assert.deepEqual(p.data_collection.sort(), ["websiteActivity", "websiteContent"]);
});

test("Chromium: no proxy, blocking or data categories; the content script switch is offered there only", () => {
  assert.deepEqual(available(cr), ["logins", "perip", "magnet"]);
  assert.deepEqual(available(ff), ["logins", "perip"]);
  const p = needs(["perip"], dCr);
  assert.deepEqual(p.permissions.sort(), ["cookies", "tabs", "webNavigation", "webRequest"]);
  assert.deepEqual(asRequest(p), { permissions: p.permissions, origins: ["<all_urls>"] });
  assert.deepEqual(needs(["magnet"], dCr), { permissions: ["scripting"], origins: ["<all_urls>"], data_collection: [] });
});

test("state reads the granted set; revoking one permission turns the switch off", () => {
  const all = { permissions: ["cookies", "webRequest", "webRequestBlocking"], origins: ["<all_urls>"] };
  assert.equal(isOn("logins", all, dFf), true);
  assert.equal(isOn("perip", all, dFf), false);
  assert.equal(isOn("logins", { ...all, origins: [] }, dFf), false);
  assert.equal(isOn("logins", { permissions: ["cookies"], origins: ["<all_urls>"] }, dFf), false);
});

test("turning logins off turns per-IP off; per-IP off keeps what logins needs", () => {
  const a = turnOff("logins", ["logins", "perip"], dFf);
  assert.deepEqual(a.off.sort(), ["logins", "perip"]);
  assert.deepEqual(a.remove.permissions.sort(), ["cookies", "proxy", "tabs", "webNavigation", "webRequest", "webRequestBlocking"]);
  assert.deepEqual(a.remove.origins, ["<all_urls>"]);
  const b = turnOff("perip", ["logins", "perip"], dFf);
  assert.deepEqual(b.off, ["perip"]);
  assert.deepEqual(b.remove.permissions.sort(), ["proxy", "tabs", "webNavigation"]);
  assert.deepEqual(b.remove.origins, []);
  assert.deepEqual(b.remove.data_collection, ["websiteContent"]);
});

test("Chromium: <all_urls> stays while the other switch that needs it is on", () => {
  const a = turnOff("logins", ["logins", "magnet"], dCr);
  assert.deepEqual(a.off, ["logins"]);
  assert.deepEqual(a.remove.origins, []);
  assert.deepEqual(a.remove.permissions.sort(), ["cookies", "webRequest"]);
  const b = turnOff("magnet", ["logins", "magnet"], dCr);
  assert.deepEqual(b.remove, { permissions: ["scripting"], origins: [], data_collection: [] });
});
