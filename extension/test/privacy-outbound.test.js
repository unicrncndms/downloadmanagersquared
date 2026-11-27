"use strict";

// What leaves the PC is what PRIVACY.md and the store listings say: the extension's background and
// lib make no network call of their own (the AMO notes say so), and the one STUN query is sent only
// from a click on "Test if they are separate lines".

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const root = path.join(__dirname, "..", "..");
const ext = path.join(root, "extension");
const read = (f) => fs.readFileSync(path.join(ext, f), "utf8");
const js = (dir) => fs.readdirSync(path.join(ext, dir)).filter((f) => f.endsWith(".js")).map((f) => dir + "/" + f);

// Comments are not calls.
const code = (s) => s.replace(/\/\*[\s\S]*?\*\//g, "").replace(/^\s*\/\/.*$/gm, "").replace(/(^|[^:"'`])\/\/.*$/gm, "$1");

test("background and lib call no network API", () => {
  const net = /\b(fetch|XMLHttpRequest|WebSocket|EventSource|sendBeacon)\s*\(|new\s+(XMLHttpRequest|WebSocket|EventSource)\b|\bbrowser\.(downloads\.download|webRequest\.filterResponseData)\b/;
  for (const f of [...js("background"), ...js("lib")]) {
    // downloads.download hands a link to the browser's own downloader (the capture fallback); it is
    // not the extension fetching, but it is named here so a new use in another file is a decision.
    const hits = [...code(read(f)).matchAll(new RegExp(net.source, "g"))].map((m) => m[0])
      .filter((h) => !(f === "background/capture.js" && h === "browser.downloads.download"));
    assert.deepEqual(hits, [], `${f}: a network call needs PRIVACY.md and the store notes to say so`);
  }
});

test("the STUN check is started only by a click, from the popup and the settings page", () => {
  const callers = [];
  for (const dir of ["ui", "background", "lib", "content"]) {
    if (!fs.existsSync(path.join(ext, dir))) continue;
    for (const f of js(dir)) if (/["']checkLines["']/.test(code(read(f)))) callers.push(f);
  }
  assert.deepEqual(callers.sort(), ["ui/popup.js", "ui/settings.js"]);
  const popup = code(read("ui/popup.js")), settings = code(read("ui/settings.js"));
  assert.match(popup, /onclick:[^]{0,200}call\("checkLines"/);
  assert.match(settings, /\$\("checkLines"\)\.onclick\s*=[^]{0,400}call\("checkLines"/);
});

// SECURITY.md and PRIVACY.md are rewritten when threat-model decisions 7, 8 and 11 land (same-user
// programs, a compromised renderer, release signing). Until then the text lacks them, so this stays skipped.
test.skip("SECURITY.md and PRIVACY.md name the decisions that landed (signing, libraries scope, govulncheck)", () => {
  const text = fs.readFileSync(path.join(root, "SECURITY.md"), "utf8") + fs.readFileSync(path.join(root, "PRIVACY.md"), "utf8");
  for (const word of [/govulncheck/i, /signed|signature/i, /librar/i]) assert.match(text, word);
});
