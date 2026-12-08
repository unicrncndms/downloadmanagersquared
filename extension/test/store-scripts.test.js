"use strict";
// The store scripts run against fake AMO and Chrome Web Store replies (ps-fakes.js).

const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const { ps, ROOT, runScript, makeZip, tmpDir } = require("./ps-fakes.js");

const skip = ps ? false : "no PowerShell";
const script = (n) => path.join(ROOT, ".github", "scripts", n);
const manifest = (o = {}) => JSON.stringify({ version: "1.2.3", browser_specific_settings: { gecko: { id: "downloadmanagersquared@dms" } }, ...o });

// ---- amo-fetch.ps1 ----

function amo({ url = "https://addons.mozilla.org/firefox/downloads/file/1/x.xpi", status = "public", hash, files = { "manifest.json": manifest() }, zip = true } = {}) {
  const dir = tmpDir();
  const xpi = path.join(dir, "fixture.xpi");
  if (zip) makeZip(xpi, files); else fs.writeFileSync(xpi, "not a zip");
  const out = path.join(dir, "signed.xpi");
  // AMO's own hash is required now: the default is the right one, hash: null leaves it out.
  const sha = require("node:crypto").createHash("sha256").update(fs.readFileSync(xpi)).digest("hex");
  if (hash === undefined) hash = `sha256:${sha}`;
  const version = { version: "1.2.3", file: { status, url, ...(hash ? { hash } : {}) } };
  const r = runScript(script("amo-fetch.ps1"), ["-Version", "1.2.3", "-Out", out], {
    fakes: `function FakeRest($m, $u, $b) { [pscustomobject]@{ results = @(($env:FAKE_V | ConvertFrom-Json)) } }
function FakeWeb($u, $h, $o) { Copy-Item $env:FAKE_XPI $o }`,
    env: { AMO_JWT_ISSUER: "iss", AMO_JWT_SECRET: "sec", FAKE_V: JSON.stringify(version), FAKE_XPI: xpi },
  });
  r.written = fs.existsSync(out);
  r.sha = sha;
  fs.rmSync(dir, { recursive: true, force: true });
  return r;
}

test("amo-fetch.ps1 sends the AMO token only to AMO's own https hosts", { skip }, () => {
  assert.equal(amo().status, 0);
  assert.equal(amo({ url: "https://addons.cdn.mozilla.net/x.xpi" }).status, 0);
  for (const url of ["https://evil.example/x.xpi", "http://addons.mozilla.org/x.xpi", "https://addons.mozilla.org.evil.example/x.xpi", "ftp://addons.mozilla.org/x.xpi"]) {
    const r = amo({ url });
    assert.notEqual(r.status, 0, url);
    assert.ok(!r.calls.some((c) => c.startsWith("WEB ")), `${url}: nothing was fetched, so no token left`);
  }
});

test("amo-fetch.ps1 keeps only a zip with the add-on id, the version and the hash AMO gave", { skip }, () => {
  const r = amo();
  assert.ok(r.written);
  assert.equal(amo({ hash: `sha256:${r.sha}` }).status, 0);
  for (const [name, over] of Object.entries({
    "not public": { status: "disabled" },
    "not a zip": { zip: false },
    "wrong id": { files: { "manifest.json": manifest({ browser_specific_settings: { gecko: { id: "x@y" } } }) } },
    "wrong version": { files: { "manifest.json": manifest({ version: "1.2.4" }) } },
    "no manifest": { files: { "a.txt": "x" } },
    "wrong hash": { hash: "sha256:" + "0".repeat(64) },
    "no hash": { hash: null },
  })) {
    const x = amo(over);
    assert.notEqual(x.status, 0, name);
    if (name !== "not public" && name !== "wrong hash") assert.ok(!x.written, `${name}: the file is removed`);
  }
});

// ---- cws-live.ps1 ----

function live(state, version = "1.2.3") {
  const fakes = `
$global:published = $false
function FakeRest($method, $uri, $body) {
  if ($uri -like '*oauth2.googleapis.com/token') { return @{ access_token = 't' } }
  if ($uri -like '*:publish') { $global:published = $true; return @{ ok = $true } }
  if ($uri -like '*:fetchStatus') {
    if ($global:published) { return @{ publishedItemRevisionStatus = @{ distributionChannels = @(@{ crxVersion = '${version}' }) } } }
    return ($env:FAKE_CWS | ConvertFrom-Json)
  }
  throw "unexpected $method $uri"
}`;
  const cws = { publishedItemRevisionStatus: {}, submittedItemRevisionStatus: state ? { state, distributionChannels: [{ crxVersion: version }] } : {} };
  return runScript(script("cws-live.ps1"), ["-Version", "1.2.3"], { fakes, env: { FAKE_CWS: JSON.stringify(cws), CWS_CLIENT_ID: "i", CWS_CLIENT_SECRET: "s", CWS_REFRESH_TOKEN: "r", CWS_PUBLISHER_ID: "p" } });
}
const published = (r) => r.calls.filter((c) => c.includes(":publish"));

test("cws-live.ps1 publishes only a staged version of this release, once", { skip }, () => {
  const ok = live("STAGED");
  assert.equal(ok.status, 0, ok.err + ok.out);
  assert.equal(published(ok).length, 1);
  for (const [name, r] of Object.entries({ pending: live("PENDING_REVIEW"), rejected: live("REJECTED"), "another version staged": live("STAGED", "1.2.2"), nothing: live(null) })) {
    assert.notEqual(r.status, 0, name);
    assert.equal(published(r).length, 0, name);
  }
});

test("cws-live.ps1 does nothing when the version is live already", { skip }, () => {
  const r = runScript(script("cws-live.ps1"), ["-Version", "1.2.3"], {
    fakes: `function FakeRest($m, $u, $b) { if ($u -like '*token') { return @{ access_token = 't' } }; @{ publishedItemRevisionStatus = @{ distributionChannels = @(@{ crxVersion = '1.2.3' }) } } }`,
    env: { CWS_CLIENT_ID: "i", CWS_CLIENT_SECRET: "s", CWS_REFRESH_TOKEN: "r", CWS_PUBLISHER_ID: "p" },
  });
  assert.equal(r.status, 0);
  assert.equal(published(r).length, 0);
});

// ---- cws-upload.ps1 ----

function upload(files, args = ["-Version", "1.2.3", "-Staged"], env = {}) {
  const dir = tmpDir();
  const zip = path.join(dir, "c.zip");
  makeZip(zip, files);
  const r = runScript(script("cws-upload.ps1"), ["-Zip", zip, ...args], {
    fakes: `function FakeRest($m, $u, $b) {
  if ($u -like '*oauth2.googleapis.com/token') { return @{ access_token = 't' } }
  if ($u -like '*:upload') { return @{ uploadState = 'SUCCEEDED' } }
  if ($u -like '*:publish') { Log "BODY $b"; return @{ ok = $true } }
  throw "unexpected $m $u"
}`,
    env: { CWS_CLIENT_ID: "i", CWS_CLIENT_SECRET: "s", CWS_REFRESH_TOKEN: "r", CWS_PUBLISHER_ID: "p", GITHUB_REF_TYPE: "", ...env },
  });
  fs.rmSync(dir, { recursive: true, force: true });
  return r;
}
const uploaded = (r) => r.calls.some((c) => c.includes(":upload"));

test("cws-upload.ps1 uploads only a zip with no manifest key and the tag's version, staged on a release run", { skip }, () => {
  const good = { "manifest.json": JSON.stringify({ version: "1.2.3" }) };
  const ok = upload(good);
  assert.equal(ok.status, 0, ok.err + ok.out);
  assert.ok(ok.calls.some((c) => c.startsWith("BODY") && c.includes("STAGED_PUBLISH")));
  for (const [name, r] of Object.entries({
    "a manifest key": upload({ "manifest.json": JSON.stringify({ version: "1.2.3", key: "abc" }) }),
    "another version": upload({ "manifest.json": JSON.stringify({ version: "1.2.4" }) }),
    "no manifest": upload({ "a.txt": "x" }),
    "a release run without -Staged": upload(good, ["-Version", "1.2.3"], { GITHUB_REF_TYPE: "tag" }),
  })) {
    assert.notEqual(r.status, 0, name);
    assert.ok(!uploaded(r), `${name}: nothing uploaded`);
  }
  assert.equal(upload(good, ["-Version", "1.2.3"]).status, 0, "a manual run may publish at once");
});

// ---- cws-check.ps1 ----

test("cws-check.ps1 times out waiting for the browser, escapes what it shows and takes no code for another state", () => {
  const s = fs.readFileSync(script("cws-check.ps1"), "utf8");
  assert.match(s, /\$l\.Pending\(\)/);
  assert.match(s, /AddMinutes\(5\)/);
  assert.match(s, /ReceiveTimeout/);
  assert.ok(s.indexOf("Pending()") < s.indexOf("AcceptTcpClient()"), "wait with a deadline before accepting");
  assert.match(s, /HtmlEncode\(\$params\.error\)/);
  assert.ok(!/\$html = .*\$\(\$params\.error\)\."/.test(s.replace(/HtmlEncode\(\$params\.error\)/, "")), "no raw error in the page");
  const st = s.indexOf("if ($params.state -ne $state) { throw");
  assert.ok(st > 0 && st < s.indexOf("grant_type = 'authorization_code'"), "the state is checked before the code is redeemed");
});

// ---- cws-lib.ps1 ----

test("cws-lib.ps1 reads the extension ID from install.go, and the ID is the one reviewed", { skip }, () => {
  const wrapper = path.join(tmpDir(), "w.ps1");
  fs.writeFileSync(wrapper, `. '${script("cws-lib.ps1")}'; $CwsItem`);
  const r = runScript(wrapper, [], { fakes: "" });
  assert.equal(r.out.trim(), "lolpolhdlianfdogddkkdoldkpehihdc");
  assert.match(fs.readFileSync(path.join(ROOT, "engine", "internal", "install", "install.go"), "utf8"), /ChromiumExtensionID = "lolpolhdlianfdogddkkdoldkpehihdc"/);
});

test("cws-lib.ps1 maps recorded store replies to states", { skip }, () => {
  const wrapper = path.join(tmpDir(), "w.ps1");
  fs.writeFileSync(wrapper, `. '${script("cws-lib.ps1")}'; CwsState '1.2.3' @{}`);
  const run = (st) => runScript(wrapper, [], { fakes: `function FakeRest($m, $u, $b) { $env:FAKE_ST | ConvertFrom-Json }`, env: { FAKE_ST: JSON.stringify(st), CWS_PUBLISHER_ID: "p" } }).out.trim();
  const sub = (state, v = "1.2.3") => ({ publishedItemRevisionStatus: {}, submittedItemRevisionStatus: { state, distributionChannels: [{ crxVersion: v }] } });
  assert.equal(run(sub("STAGED")), "staged");
  assert.equal(run(sub("PENDING_REVIEW")), "pending");
  assert.equal(run(sub("REJECTED")), "rejected");
  assert.equal(run(sub("CANCELLED")), "cancelled");
  assert.equal(run(sub("STAGED", "1.2.2")), "none", "an older staged one is not this version");
  assert.equal(run({ publishedItemRevisionStatus: { distributionChannels: [{ crxVersion: "1.2.3" }] }, submittedItemRevisionStatus: {} }), "published");
  assert.equal(run({}), "none");
});
