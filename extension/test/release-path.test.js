"use strict";
// The release path: which tag may publish, from where, and what the gate starts.
// Scripts run with fakes (ps-fakes.js), workflows are read as text: they cannot run until pushed.

const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const { spawnSync } = require("node:child_process");
const { ps, ROOT, runScript, makeZip, tmpDir } = require("./ps-fakes.js");

const skip = ps ? false : "no PowerShell";
const wf = (n) => fs.readFileSync(path.join(ROOT, ".github", "workflows", n), "utf8");
const script = (n) => path.join(ROOT, ".github", "scripts", n);
const psRun = (file, args) => spawnSync(ps, ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", file, ...args], { cwd: ROOT });

// ---- S-BUILD ----

test("build.ps1 takes only owner/repo for -Repo, before it builds anything", { skip }, () => {
  const src = fs.readFileSync(path.join(ROOT, "build.ps1"), "utf8");
  assert.match(src, /\$Repo -notmatch '\^\[\\w\.-\]\+\/\[\\w\.-\]\+\$'/);
  for (const bad of ["a b/c", "a/b;calc", "a/b/c", "a", "a/b\"x", "-X evil=1/x"]) {
    const r = psRun(path.join(ROOT, "build.ps1"), ["-NoTests", "-Version", "1.2.3", "-Repo", bad]);
    assert.notEqual(r.status, 0, bad);
    assert.match(r.stderr.toString() + r.stdout.toString(), /is not owner\/repo/, bad);
  }
});

test("check-dist.ps1 accepts the expected packages and names every stray file", { skip }, () => {
  const dir = tmpDir();
  const ok = { "manifest.json": JSON.stringify({ version: "1.2.3", browser_specific_settings: { gecko: { id: "downloadmanagersquared@dms" } } }), "lib/a.js": "x", "ui/popup.html": "x", "resolver-content.js": "x" };
  const chrome = { ...ok, "manifest.json": JSON.stringify({ version: "1.2.3" }) };
  const build = (over = {}) => {
    makeZip(path.join(dir, "downloadmanagersquared-windows.zip"), { "dms-engine.exe": "MZ", "dms-host.exe": "MZ", LICENSE: "l", "README.txt": "r", "THIRD-PARTY-NOTICES": "n", ...over.win });
    makeZip(path.join(dir, "browser-extension-chrome-edge.zip"), over.chrome || chrome);
    makeZip(path.join(dir, "browser-extension-firefox.xpi"), over.xpi || ok);
    fs.writeFileSync(path.join(dir, "dms-engine.exe"), over.exe || "MZ plain");
  };
  const check = () => { const r = psRun(script("check-dist.ps1"), ["-Dist", dir, "-Version", "1.2.3"]); return [r.status, r.stdout.toString()]; };
  build();
  assert.equal(check()[0], 0, check()[1]);
  const cases = {
    "a dev page": { xpi: { ...ok, "ui/dev/x.js": "x" } },
    "a Go test": { chrome: { ...chrome, "lib/a_test.js": "x" } },
    "a stray file at the root": { chrome: { ...chrome, "secrets.txt": "x" } },
    "a key in the chromium manifest": { chrome: { ...chrome, "manifest.json": JSON.stringify({ version: "1.2.3", key: "abc" }) } },
    "a wrong version": { xpi: { ...ok, "manifest.json": JSON.stringify({ version: "1.2.4", browser_specific_settings: { gecko: { id: "downloadmanagersquared@dms" } } }) } },
    "a wrong add-on id": { xpi: { ...ok, "manifest.json": JSON.stringify({ version: "1.2.3", browser_specific_settings: { gecko: { id: "x@y" } } }) } },
    "an extra file in the release zip": { win: { "evil.dll": "x" } },
    "the dev window in the engine": { exe: "MZ dms-window-dev" },
    "the pages flag in the engine": { exe: "MZ the folder holding ui/ and lib/" },
  };
  for (const [name, over] of Object.entries(cases)) {
    build(over);
    const [status, out] = check();
    assert.equal(status, 1, `${name}: ${out}`);
  }
  build({ exe: "MZ git-pages.rit.edu" }); // the Public Suffix List the engine carries: no pages flag
  assert.equal(check()[0], 0, check()[1]);
  fs.rmSync(dir, { recursive: true, force: true });
});

test("the two builds of one commit are not byte-identical today: recorded, to be fixed", { todo: "builds are not reproducible (zip timestamps, Go build id): compare two dist\\ hashes once they are" }, () => {});

// ---- S-RELEASE, S-RELSIGNED ----

function repo() {
  const dir = tmpDir();
  const g = (...a) => { const r = spawnSync("git", ["-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false", ...a], { cwd: dir }); assert.equal(r.status, 0, r.stderr.toString()); };
  g("init", "-q", "-b", "main");
  g("commit", "-q", "--allow-empty", "-m", "a");
  g("tag", "v1.0.0");
  g("checkout", "-q", "-b", "side");
  g("commit", "-q", "--allow-empty", "-m", "b");
  g("tag", "v1.0.1");
  g("checkout", "-q", "main");
  return dir;
}

test("check-tag.ps1 passes a tag on main and refuses a side-branch tag, a bad name and a missing tag", { skip }, () => {
  const dir = repo();
  const run = (tag) => spawnSync(ps, ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script("check-tag.ps1"), "-Tag", tag, "-Main", "main"], { cwd: dir });
  const good = run("v1.0.0");
  assert.equal(good.status, 0, good.stderr.toString() + good.stdout.toString());
  for (const bad of ["v1.0.1", "v1.0", "v1.0.0-rc1", "--all", "v1.0.0; calc", "v9.9.9"]) assert.notEqual(run(bad).status, 0, bad);
  assert.match(run("v1.0.1").stderr.toString(), /not on main/);
  fs.rmSync(dir, { recursive: true, force: true });
});

test("release.yml: tag must be on main before anything, checkouts keep no token, AMO secret is not in argv", () => {
  const r = wf("release.yml");
  assert.match(r, /check-tag\.ps1 -Tag \$env:GITHUB_REF_NAME/);
  assert.ok(r.indexOf("check-tag.ps1") < r.indexOf("release-notes.ps1"), "check-tag runs first in the notes job");
  assert.ok(r.indexOf("  notes:") < r.indexOf("  ci:") && /ci:\n    needs: notes/.test(r), "ci waits for notes");
  const checkouts = r.split("actions/checkout@").slice(1).map((c) => c.split("\n\n")[0].split("      - ")[0]);
  assert.ok(checkouts.length >= 2);
  for (const c of checkouts) assert.match(c, /persist-credentials: false/);
  assert.ok(!/--api-secret|--api-key/.test(r), "no AMO secret on the command line");
  assert.match(r, /WEB_EXT_API_SECRET: \$\{\{ secrets\.AMO_JWT_SECRET \}\}/);
  assert.match(r, /^permissions:\n  contents: read/m, "top level is read; the release job asks for its own");
  assert.match(r, /release:\n(?:.*\n)*?    environment: release/);
  assert.match(r, /cws-upload\.ps1 .* -Staged -Version/);
});

test("release-signed.yml: tag form checked before checkout, tag on main, no cws-live after a failed attach", () => {
  const r = wf("release-signed.yml");
  const form = r.indexOf("notmatch '^v\\d+\\.\\d+\\.\\d+$'");
  assert.ok(form > 0 && form < r.indexOf("actions/checkout"), "form check before checkout");
  assert.ok(r.indexOf("check-tag.ps1") > r.indexOf("actions/checkout") && r.indexOf("check-tag.ps1") < r.indexOf("gh release view"));
  assert.match(r, /actions\/checkout@[^\n]*\n\s+with:\n(?:\s+.+\n)*?\s+persist-credentials: false/);
  assert.match(r, /environment: release/);
  assert.ok(r.indexOf("attach.ps1") < r.indexOf("cws-live.ps1"), "attach before go-live");
  assert.ok(!/if:\s*(always|failure|cancelled)\(\)/.test(r), "no step runs after a failure");
  const live = r.slice(r.indexOf("Make the staged"));
  assert.ok(!/^\s+if:/m.test(live), "cws-live has no if: of its own");
});

test("the gate and ci workflows keep no token in the checkout", () => {
  assert.match(wf("release-gate.yml"), /checkout@[^\n]*\n\s+with:\n\s+persist-credentials: false/);
  assert.match(wf("ci.yml"), /persist-credentials: false/);
});

// ---- S-GATE, S-GATEPS ----

function gate({ drafts, amo, cws, runs = {} }) {
  const fakes = `
function FakeGh($a) {
  $s = $a -join ' '
  if ($s -like 'release list*') { return '${JSON.stringify(drafts)}' }
  if ($s -like 'run list*') { $t = $a[$a.IndexOf('--branch') + 1]; $m = ($env:FAKE_RUNS | ConvertFrom-Json).$t; if ($m) { return ($m | ConvertTo-Json -Compress -AsArray) }; return '[]' }
  if ($s -like 'workflow run*') { return }
  throw "unexpected gh $s"
}
function FakeRest($method, $uri, $body) {
  if ($uri -like 'https://addons.mozilla.org/*') { return ($env:FAKE_AMO | ConvertFrom-Json) }
  if ($uri -like '*oauth2.googleapis.com/token') { return @{ access_token = 't' } }
  if ($uri -like '*:fetchStatus') { return ($env:FAKE_CWS | ConvertFrom-Json) }
  throw "unexpected $method $uri"
}`;
  return runScript(script("release-gate.ps1"), [], {
    fakes,
    env: { GITHUB_REPOSITORY: "o/r", CWS_CLIENT_ID: "i", CWS_CLIENT_SECRET: "s", CWS_PUBLISHER_ID: "p", CWS_READ_REFRESH_TOKEN: "r", FAKE_AMO: JSON.stringify(amo), FAKE_CWS: JSON.stringify(cws), FAKE_RUNS: JSON.stringify(runs) },
  });
}
const draft = (tagName) => ({ tagName, isDraft: true, createdAt: new Date().toISOString() });
const amoWith = (...v) => ({ results: v.map((version) => ({ version, file: { status: "public" } })) });
const cwsState = (state, version) => ({ publishedItemRevisionStatus: {}, submittedItemRevisionStatus: { state, distributionChannels: [{ crxVersion: version }] } });
const dispatches = (r) => r.calls.filter((c) => c.startsWith("gh workflow run"));

test("release-gate.ps1 starts release-signed.yml once per tag, only when AMO and Chrome both approved", { skip }, () => {
  const both = gate({ drafts: [draft("v1.2.3")], amo: amoWith("1.2.3"), cws: cwsState("STAGED", "1.2.3") });
  assert.equal(both.status, 0, both.err + both.out);
  assert.deepEqual(dispatches(both), ["gh workflow run release-signed.yml --repo o/r --ref v1.2.3 -f tag=v1.2.3"]);

  for (const [name, r] of Object.entries({
    "AMO not approved": gate({ drafts: [draft("v1.2.3")], amo: amoWith("1.2.2"), cws: cwsState("STAGED", "1.2.3") }),
    "AMO approved a different version only": gate({ drafts: [draft("v1.2.3")], amo: amoWith("9.9.9"), cws: cwsState("STAGED", "1.2.3") }),
    "Chrome in review": gate({ drafts: [draft("v1.2.3")], amo: amoWith("1.2.3"), cws: cwsState("PENDING_REVIEW", "1.2.3") }),
    "Chrome rejected": gate({ drafts: [draft("v1.2.3")], amo: amoWith("1.2.3"), cws: cwsState("REJECTED", "1.2.3") }),
    "Chrome staged another version": gate({ drafts: [draft("v1.2.3")], amo: amoWith("1.2.3"), cws: cwsState("STAGED", "1.2.2") }),
    "a run exists already": gate({ drafts: [draft("v1.2.3")], amo: amoWith("1.2.3"), cws: cwsState("STAGED", "1.2.3"), runs: { "v1.2.3": [{ status: "completed", conclusion: "failure" }] } }),
    "tag that is not vX.Y.Z": gate({ drafts: [draft("v1.2.3-evil"), draft("latest"), draft("v1.2")], amo: amoWith("1.2.3", "latest"), cws: cwsState("STAGED", "1.2.3") }),
    "no draft": gate({ drafts: [], amo: amoWith("1.2.3"), cws: cwsState("STAGED", "1.2.3") }),
  })) assert.deepEqual(dispatches(r), [], name);

  const two = gate({ drafts: [draft("v1.2.3"), draft("v1.2.4")], amo: amoWith("1.2.3", "1.2.4"), cws: { publishedItemRevisionStatus: {}, submittedItemRevisionStatus: { state: "STAGED", distributionChannels: [{ crxVersion: "1.2.3" }, { crxVersion: "1.2.4" }] } } });
  assert.equal(dispatches(two).length, 2);
  assert.equal(new Set(dispatches(two)).size, 2, "one per tag");
});

test("release-gate.ps1 without the read-only Chrome token starts nothing", { skip }, () => {
  const r = runScript(script("release-gate.ps1"), [], {
    fakes: `function FakeGh($a) { if ("$a" -like 'release list*') { return '${JSON.stringify([draft("v1.2.3")])}' }; if ("$a" -like 'run list*') { return '[]' } }
function FakeRest($m, $u, $b) { return ($env:FAKE_AMO | ConvertFrom-Json) }`,
    env: { GITHUB_REPOSITORY: "o/r", FAKE_AMO: JSON.stringify(amoWith("1.2.3")), CWS_CLIENT_ID: "", CWS_READ_REFRESH_TOKEN: "" },
  });
  assert.deepEqual(dispatches(r), []);
});
