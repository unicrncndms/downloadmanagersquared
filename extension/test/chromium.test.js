"use strict";
// Checks the generated Chromium MV3 manifest, the service-worker import list and the fixed extension ID.
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("fs");
const path = require("path");
const crypto = require("crypto");
const { chromiumManifest, withShim, chromiumPage, KEY } = require("../dev/chromium.js");

const ext = path.join(__dirname, "..");
const ff = JSON.parse(fs.readFileSync(path.join(ext, "manifest.json"), "utf8"));
const m = chromiumManifest(ff);

test("MV3 keys, no Firefox-only permissions", () => {
  assert.equal(m.manifest_version, 3);
  assert.equal(m.background.service_worker, "background/sw.js");
  assert.ok(m.action && !m.browser_action);
  assert.equal(m.host_permissions, undefined, "no host access at install");
  assert.deepEqual(m.optional_host_permissions, ["<all_urls>"]);
  assert.deepEqual(m.permissions, ["nativeMessaging", "downloads", "storage", "contextMenus", "notifications"]);
  assert.deepEqual([...m.optional_permissions].sort(), ["cookies", "scripting", "tabs", "webNavigation", "webRequest"]);
  for (const p of ["proxy", "webRequestBlocking", "contextualIdentities", "menus", "theme"]) {
    assert.ok(!m.permissions.includes(p) && !m.optional_permissions.includes(p), p);
  }
  assert.equal(m.browser_specific_settings, undefined);
  assert.equal(ff.manifest_version, 2);
});

test("description is within 132 chars and claims no per-IP resolving; Firefox keeps its own", () => {
  assert.ok(m.description.length <= 132, m.description.length);
  assert.ok(!/own link|per.?IP|each IP/i.test(m.description));
  assert.match(ff.description, /own link/);
});

test("icons are PNGs that exist", () => {
  const paths = [...Object.values(m.icons), ...Object.values(m.action.default_icon)];
  assert.equal(paths.length, 6);
  for (const p of paths) assert.ok(p.endsWith(".png") && fs.existsSync(path.join(ext, p)), p);
});

test("sw.js imports the shim, then background.scripts in order", () => {
  const sw = fs.readFileSync(path.join(ext, "background/sw.js"), "utf8");
  const got = [...sw.matchAll(/^\s*"([^"]+)",?$/gm)].map((x) => path.posix.normalize("background/" + x[1]));
  assert.deepEqual(got, ["lib/browser-shim.js", ...ff.background.scripts]);
});

test("no static content script and no protocol_handlers: the magnet script is registered at runtime, after the shim", () => {
  assert.equal(m.content_scripts, undefined);
  assert.equal(m.protocol_handlers, undefined);
  assert.equal(ff.content_scripts, undefined);
  assert.deepEqual(ff.protocol_handlers.map((p) => p.protocol), ["magnet", "ftp"]);
  for (const p of ff.protocol_handlers) assert.ok(fs.existsSync(path.join(ext, p.uriTemplate.split("#")[0])), p.uriTemplate);
});

test("shim comes first in pages", () => {
  assert.match(withShim("<head>\n<script src=\"a.js\">"), /<head>\s*<script src="..\/lib\/browser-shim.js">/);
  for (const f of fs.readdirSync(path.join(ext, "ui")).filter((f) => f.endsWith(".html"))) {
    assert.ok(fs.readFileSync(path.join(ext, "ui", f), "utf8").includes("<head>"), f);
    assert.ok(!fs.readFileSync(path.join(ext, "ui", f), "utf8").includes("browser-shim"), f);
  }
});

test("ID from key equals ChromiumExtensionID in install.go", () => {
  const hex = crypto.createHash("sha256").update(Buffer.from(KEY, "base64")).digest("hex").slice(0, 32);
  const id = [...hex].map((c) => String.fromCharCode(97 + parseInt(c, 16))).join("");
  const go = fs.readFileSync(path.join(ext, "../engine/internal/install/install.go"), "utf8");
  assert.equal(go.match(/ChromiumExtensionID = "([a-p]{32})"/)[1], id);
});

test("the popup gets the Chromium popup fix after its last stylesheet; other pages don't", () => {
  const read = (f) => fs.readFileSync(path.join(ext, "ui", f), "utf8");
  const popup = chromiumPage("popup.html", read("popup.html"));
  const link = '<link rel="stylesheet" href="chromium.css">';
  assert.equal(popup.split(link).length - 1, 1);
  assert.ok(popup.indexOf(link) > popup.indexOf('href="popup.css"'));
  assert.ok(!popup.slice(popup.indexOf(link) + link.length).includes('rel="stylesheet"'));
  for (const f of ["settings.html", "welcome.html"]) {
    assert.equal(chromiumPage(f, read(f)), read(f), f);
  }
  assert.ok(fs.existsSync(path.join(ext, "ui", "chromium.css")));
});

test("the Chrome Web Store copy has no key, and is otherwise the same", () => {
  const s = chromiumManifest(ff, true);
  assert.equal(s.key, undefined);
  assert.equal(m.key, KEY);
  const { key, ...rest } = m;
  assert.deepEqual(s, rest);
});
