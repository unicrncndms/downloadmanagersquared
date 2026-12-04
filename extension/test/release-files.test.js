"use strict";
// What goes into a public release: updates.json, the attach step, the notes and the licence notices.

const test = require("node:test");
const assert = require("node:assert");
const crypto = require("node:crypto");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { ps, ROOT, runScript, makeZip, tmpDir } = require("./ps-fakes.js");

const skip = ps ? false : "no PowerShell";
const script = (n) => path.join(ROOT, ".github", "scripts", n);
const sha = (f) => crypto.createHash("sha256").update(fs.readFileSync(f)).digest("hex");
const ENV = { GITHUB_REPOSITORY: "o/r" };

// ---- release-notes.ps1 ----

test("release-notes.ps1 lists exactly the attached files' names and hashes, and takes only a vX.Y.Z tag", { skip }, () => {
  const dir = tmpDir();
  const a = path.join(dir, "one.zip"), b = path.join(dir, "two.xpi");
  fs.writeFileSync(a, "AAA"); fs.writeFileSync(b, "BBB");
  const wrapper = path.join(dir, "w.ps1");
  fs.writeFileSync(wrapper, `& '${script("release-notes.ps1")}' -Tag v1.1.0 -Files '${a}', '${b}'`);
  const r = runScript(wrapper, [], {});
  assert.equal(r.status, 0, r.err);
  assert.match(r.out.split(/\r?\n/)[0], /downloadmanagersquared-windows\.zip.*browser-extension-chrome-edge\.zip.*browser-extension-firefox\.xpi.*manual.*stores/i);
  const items = [...r.out.matchAll(/^- `([^`]+)`: `([0-9a-f]{64})`$/gm)].map((m) => [m[1], m[2]]);
  assert.deepEqual(items, [["one.zip", sha(a)], ["two.xpi", sha(b)]]);
  assert.match(r.out, /<details><summary>SHA-256<\/summary>/);
  assert.ok(!/<details>/.test(runScript(script("release-notes.ps1"), ["-Tag", "v1.1.0"], {}).out), "no files, no hash block");
  // A git refname cannot hold '..', a space or a leading dash, but the script is not told so: it refuses by pattern.
  for (const bad of ["..\\..\\README", "v1.1.0\\..\\..\\x", "../x", "v1.1", "v1.1.0-rc1", "-Tag", "v9.9.9"]) {
    const x = runScript(script("release-notes.ps1"), ["-Tag", bad], {});
    assert.notEqual(x.status, 0, bad);
  }
  fs.rmSync(dir, { recursive: true, force: true });
});

// ---- updates-json.ps1 ----

function carry(json, tag = "v1.1.0") {
  const dir = tmpDir();
  const r = runScript(script("updates-json.ps1"), ["-Tag", tag, "-Dir", dir], {
    fakes: `function FakeGh($a) { if ("$a" -like 'release download*') { Set-Content -LiteralPath (Join-Path $a[$a.IndexOf('--dir') + 1] 'updates.json') -Value $env:FAKE_JSON } }`,
    env: { ...ENV, FAKE_JSON: typeof json === "string" ? json : JSON.stringify(json) },
  });
  r.kept = fs.existsSync(path.join(dir, "updates.json"));
  fs.rmSync(dir, { recursive: true, force: true });
  return r;
}
const upd = (link, id = "downloadmanagersquared@dms") => ({ addons: { [id]: { updates: [{ version: "0.12.0", update_link: link, update_hash: "sha256:" + "a".repeat(64) }] } } });

test("updates-json.ps1 carries a previous updates.json only when it is ours", { skip }, () => {
  const good = carry(upd("https://github.com/o/r/releases/download/v0.12.0/downloadmanagersquared.xpi"));
  assert.equal(good.status, 0, good.err);
  assert.ok(good.kept);
  for (const [name, j] of Object.entries({
    "another host": upd("https://evil.example/o/r/releases/download/v0.12.0/x.xpi"),
    "another repo": upd("https://github.com/other/repo/releases/download/v0.12.0/x.xpi"),
    "http": upd("http://github.com/o/r/releases/download/v0.12.0/x.xpi"),
    "lookalike host": upd("https://github.com.evil.example/o/r/releases/download/v0.12.0/x.xpi"),
    "another add-on id": upd("https://github.com/o/r/releases/download/v0.12.0/x.xpi", "x@y"),
    "not JSON": "not json {",
    "no updates": { addons: {} },
  })) {
    const r = carry(j);
    assert.notEqual(r.status, 0, name);
    assert.ok(!r.kept, `${name}: the file is not left to be copied`);
  }
});

test("updates-json.ps1 refuses a tag that is not vX.Y.Z before it goes into a URL", { skip }, () => {
  for (const tag of ["v1.1", "v1.1.0/../../x", "v1.1.0?x=1", "../v1.1.0", "v1.1.0\nx"]) assert.notEqual(carry(upd("https://github.com/o/r/releases/download/v/x"), tag).status, 0, tag);
});

test("updates-json.ps1 writes the 0.12.0 file with a github.com link of this repo and the xpi's hash", { skip }, () => {
  const dir = tmpDir();
  const xpi = path.join(dir, "x.xpi");
  fs.writeFileSync(xpi, "XPI");
  const r = runScript(script("updates-json.ps1"), ["-Tag", "v0.12.0", "-Dir", dir, "-Xpi", xpi], { env: ENV });
  assert.equal(r.status, 0, r.err);
  const u = JSON.parse(fs.readFileSync(path.join(dir, "updates.json"), "utf8")).addons["downloadmanagersquared@dms"].updates[0];
  assert.equal(u.update_link, "https://github.com/o/r/releases/download/v0.12.0/downloadmanagersquared.xpi");
  assert.equal(u.update_hash, "sha256:" + sha(xpi));
  fs.rmSync(dir, { recursive: true, force: true });
});

// ---- attach.ps1 ----

function attach(xpiFiles, { stale = false } = {}) {
  const dir = tmpDir();
  const xpi = path.join(dir, "signed.xpi");
  makeZip(xpi, xpiFiles);
  const zipA = path.join(dir, "downloadmanagersquared-windows.zip"), zipB = path.join(dir, "browser-extension-chrome-edge.zip");
  fs.writeFileSync(zipA, "WIN"); fs.writeFileSync(zipB, "CHR");
  const notesOut = path.join(dir, "notes-out.md");
  const staleDir = path.join(os.tmpdir(), "dms-attach-1.1.0");
  if (stale) { fs.mkdirSync(staleDir, { recursive: true }); fs.writeFileSync(path.join(staleDir, "downloadmanagersquared-old.zip"), "OLD"); }
  const r = runScript(script("attach.ps1"), ["-Tag", "v1.1.0", "-Xpi", xpi], {
    fakes: `function FakeGh($a) {
  $s = "$a"
  if ($s -like 'release download*') { $d = $a[$a.IndexOf('--dir') + 1]; Copy-Item '${zipA.replace(/'/g, "''")}', '${zipB.replace(/'/g, "''")}' $d; Set-Content (Join-Path $d 'other.zip') 'x' }
  if ($s -like 'release edit*--notes-file*') { Copy-Item $a[$a.IndexOf('--notes-file') + 1] $env:FAKE_NOTES }
}`,
    env: { ...ENV, FAKE_NOTES: notesOut },
  });
  r.notes = fs.existsSync(notesOut) ? fs.readFileSync(notesOut, "utf8") : "";
  r.hashes = { windows: sha(zipA), chromium: sha(zipB), xpi: sha(xpi) };
  fs.rmSync(dir, { recursive: true, force: true });
  fs.rmSync(staleDir, { recursive: true, force: true });
  return r;
}
const good = { "manifest.json": JSON.stringify({ version: "1.1.0", browser_specific_settings: { gecko: { id: "downloadmanagersquared@dms" } } }) };

test("attach.ps1 reports in the notes the hash of what it uploads, and ignores a stale or foreign zip", { skip }, () => {
  const r = attach(good, { stale: true });
  assert.equal(r.status, 0, r.err + r.out);
  const items = [...r.notes.matchAll(/^- `([^`]+)`: `([0-9a-f]{64})`$/gm)].map((m) => m[1] + ":" + m[2]).sort();
  assert.deepEqual(items, [`browser-extension-chrome-edge.zip:${r.hashes.chromium}`, `downloadmanagersquared-windows.zip:${r.hashes.windows}`, `browser-extension-firefox.xpi:${r.hashes.xpi}`].sort());
  assert.ok(!/old\.zip|other\.zip/.test(r.notes));
  assert.ok(r.calls.some((c) => c.startsWith("gh release upload v1.1.0") && c.includes("browser-extension-firefox.xpi")), "uploaded with the release name");
  assert.ok(r.calls.findIndex((c) => c.startsWith("gh release upload")) < r.calls.findIndex((c) => c.includes("--draft=false")), "published after the upload");
});

test("attach.ps1 uploads nothing for an xpi that is not this version's add-on", { skip }, () => {
  for (const [name, files] of Object.entries({
    "wrong version": { "manifest.json": JSON.stringify({ version: "1.0.9", browser_specific_settings: { gecko: { id: "downloadmanagersquared@dms" } } }) },
    "wrong id": { "manifest.json": JSON.stringify({ version: "1.1.0", browser_specific_settings: { gecko: { id: "x@y" } } }) },
    "no manifest": { "a.txt": "x" },
  })) {
    const r = attach(files);
    assert.notEqual(r.status, 0, name);
    assert.deepEqual(r.calls.filter((c) => c.startsWith("gh release")), [], name);
  }
});

// ---- notices.ps1 ----

test("notices.ps1 stops when the report lists no MPL-2.0 module", () => {
  const s = fs.readFileSync(script("notices.ps1"), "utf8");
  assert.match(s, /if \(-not \$mpl\) \{ throw/);
});
