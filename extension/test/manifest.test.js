"use strict";

// The Firefox manifest and the pages cannot gain a listener, a permission or a network path
// without a test failing here: a change that does so edits these lists on purpose.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const ext = path.join(__dirname, "..");
const ff = JSON.parse(fs.readFileSync(path.join(ext, "manifest.json"), "utf8"));
const read = (f) => fs.readFileSync(path.join(ext, f), "utf8");
const files = (dir) => fs.readdirSync(path.join(ext, dir)).filter((f) => f.endsWith(".js")).map((f) => dir + "/" + f);
const allScripts = [...files("ui"), ...files("lib"), ...files("background"), "content/magnet.js", "resolver-content.js"];

test("the manifest has the keys it has now and no others", () => {
  assert.deepEqual(Object.keys(ff).sort(), [
    "background", "browser_action", "browser_specific_settings", "commands", "content_security_policy", "description", "homepage_url", "icons",
    "manifest_version", "name", "optional_permissions", "permissions", "protocol_handlers", "short_name", "version",
  ]);
  for (const k of ["web_accessible_resources", "externally_connectable", "content_scripts", "devtools_page", "chrome_url_overrides", "sidebar_action", "options_ui", "host_permissions", "optional_host_permissions"]) {
    assert.equal(ff[k], undefined, k + " is a new way in or out: decide it, then edit this test");
  }
});

test("the permissions are the pinned ones: few at install, the rest optional (ADR 0015)", () => {
  assert.deepEqual([...ff.permissions].sort(), ["contextualIdentities", "contextMenus", "downloads", "menus", "nativeMessaging", "notifications", "storage", "theme"].sort());
  assert.deepEqual([...ff.optional_permissions].sort(), ["<all_urls>", "cookies", "proxy", "tabs", "webNavigation", "webRequest", "webRequestBlocking"].sort());
  const gecko = ff.browser_specific_settings.gecko;
  assert.deepEqual(gecko.data_collection_permissions, { required: ["browsingActivity"], optional: ["websiteActivity", "websiteContent"] });
});

test("the sensitive permissions are optional, and which page needs which is recorded", () => {
  // The popup, settings and the Downloads window ask the background for everything but the grant itself
  // (ui/host.js: permissions.*, storage.local, scripting for the Chromium magnet switch, tabs.create for links).
  // Only the background uses cookies, webRequest, proxy and webNavigation; no ui page calls them.
  for (const p of ["cookies", "webRequest", "webRequestBlocking", "proxy", "webNavigation", "tabs", "<all_urls>"]) {
    assert.ok(ff.optional_permissions.includes(p), p + " must stay optional");
    assert.ok(!ff.permissions.includes(p), p);
  }
  for (const f of files("ui")) assert.ok(!/browser\.(cookies|webRequest|proxy|webNavigation)\b/.test(read(f)), f + " uses a background-only API");
});

test("the one handler page is the only protocol handler target, for magnet and ftp", () => {
  assert.deepEqual(ff.protocol_handlers.map((p) => [p.protocol, p.uriTemplate]), [["magnet", "/ui/handler.html#%s"], ["ftp", "/ui/handler.html#%s"]]);
});

test("no script registers a listener for another extension's messages", () => {
  for (const f of allScripts) assert.ok(!/onMessageExternal|onConnectExternal|externally_connectable/.test(read(f)), f);
});

test("the background scripts exist, and nothing else is a script of the extension", () => {
  for (const f of ff.background.scripts) assert.ok(fs.existsSync(path.join(ext, f)), f);
  assert.equal(ff.background.page, undefined);
  assert.equal(ff.background.persistent, undefined);
});

test("the Firefox add-on ID is the one the engine's native host manifest allows", () => {
  const go = read("../engine/internal/install/install.go");
  assert.equal(go.match(/\bExtensionID = "([^"]+)"/)[1], ff.browser_specific_settings.gecko.id);
});

test("extension pages may not connect anywhere: the CSP is the default plus connect-src 'none'", () => {
  assert.equal(ff.content_security_policy, "script-src 'self'; object-src 'self'; connect-src 'none'");
});

test("no page or content script has a way to make a network request of its own", () => {
  // The CSP above makes the browser enforce it; this also keeps the code from asking.
  const sinks = /\bfetch\(|XMLHttpRequest|WebSocket|EventSource|sendBeacon|importScripts\(\s*["']https?:|\bimport\(|<script[^>]+src=["']https?:|<link[^>]+href=["']https?:/;
  for (const f of [...files("ui"), "content/magnet.js", "resolver-content.js"]) assert.ok(!sinks.test(read(f)), f);
  for (const f of fs.readdirSync(path.join(ext, "ui")).filter((f) => f.endsWith(".html"))) assert.ok(!sinks.test(read("ui/" + f)), f);
});

// The browser.* calls each page file makes. A new one fails until it is listed, with the
// permission it needs: none, or one in the manifest.
const ALLOWED = {
  "ui/handler.js": ["tabs.getCurrent", "tabs.remove", "runtime.sendMessage"],
  "ui/welcome.js": ["contextualIdentities"], // the presence of the API only (Firefox)
  "ui/host.js": [
    "permissions", "permissions.getAll", "permissions.onAdded.addListener", "permissions.onAdded.removeListener", "permissions.onRemoved.addListener",
    "permissions.onRemoved.removeListener", "permissions.remove", "permissions.request", "runtime", "runtime.connect", "runtime.getManifest",
    "runtime.requestUpdateCheck", "runtime.sendMessage", "scripting", "scripting.unregisterContentScripts", "storage.local.get", "storage.local.set", "storage.session",
    "storage.session.get", "tabs.create",
  ],
  "content/magnet.js": ["runtime.sendMessage"],
  "resolver-content.js": ["runtime.onMessage.addListener", "runtime.sendMessage"],
};
const NEEDS = { // API -> the permission it needs; null: none
  tabs: null, runtime: null, permissions: null, storage: "storage", scripting: "scripting", contextualIdentities: "contextualIdentities",
};

test("each page file calls only the browser APIs listed for it", () => {
  for (const f of [...files("ui"), "content/magnet.js", "resolver-content.js"]) {
    const used = [...new Set([...read(f).matchAll(/\bbrowser\.([A-Za-z]+(?:\.[A-Za-z]+)*)/g)].map((m) => m[1]))].sort();
    assert.deepEqual(used, [...(ALLOWED[f] || [])].sort(), f + ": a browser.* call was added or removed; list it and say what permission it needs");
  }
});

test("every API the pages call needs no permission or one the manifest declares", () => {
  const declared = new Set([...ff.permissions, ...ff.optional_permissions, "scripting"]); // scripting: the Chromium build's optional
  for (const apis of Object.values(ALLOWED)) {
    for (const a of apis) {
      const ns = a.split(".")[0];
      assert.ok(ns in NEEDS, `${a}: say which permission ${ns} needs`);
      if (NEEDS[ns]) assert.ok(declared.has(NEEDS[ns]), `${a} needs ${NEEDS[ns]}`);
    }
  }
});
