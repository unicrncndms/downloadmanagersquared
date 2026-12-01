"use strict";
// What the release binaries link, that fuzzing runs in CI, and the live-settings check.

const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const { spawnSync } = require("node:child_process");
const { ps, ROOT, runScript } = require("./ps-fakes.js");

const skip = ps ? false : "no PowerShell";
const script = (n) => path.join(ROOT, ".github", "scripts", n);
const wf = (n) => fs.readFileSync(path.join(ROOT, ".github", "workflows", n), "utf8");
const goDeps = (pkg) => {
  const r = spawnSync("go", ["list", "-deps", pkg], { cwd: path.join(ROOT, "engine") });
  assert.equal(r.status, 0, r.stderr.toString());
  return r.stdout.toString().split(/\r?\n/).filter(Boolean);
};
const hasGo = spawnSync("go", ["version"]).status === 0 ? false : "go is not installed";

// ---- E-DEVBINS ----

test("the engine and host link no dev window or dev program, and genicon.go stays out of every build", { skip: hasGo }, () => {
  for (const pkg of ["./cmd/dms-engine", "./cmd/dms-host"]) assert.deepEqual(goDeps(pkg).filter((d) => d.includes("dms-window-dev")), [], pkg);
  const first = fs.readFileSync(path.join(ROOT, "engine", "cmd", "dms-engine", "genicon.go"), "utf8").split(/\r?\n/)[0];
  assert.equal(first, "//go:build ignore");
});

test("CI checks the release packages and the engine exe's strings after the build", () => {
  const ci = wf("ci.yml");
  assert.ok(ci.indexOf("./build.ps1") < ci.indexOf("check-dist.ps1") && ci.indexOf("check-dist.ps1") < ci.indexOf("upload-artifact"));
  const s = fs.readFileSync(script("check-dist.ps1"), "utf8");
  for (const needle of ["dms-window-dev", "'the folder holding ui/ and lib/'", "downloadmanagersquared-windows.zip"]) assert.ok(s.includes(needle), needle);
});

// ---- P-ENV-PPROF ----

test("dms-engine links neither net/http/pprof nor envpprof, which opens a listener for GOPPROF", { skip: hasGo }, () => {
  // go.mod replaces envpprof with an empty package (engine/third_party/envpprof): the real one is the listener.
  const r = spawnSync("go", ["list", "-deps", "-f", "{{.ImportPath}} {{.Dir}}", "./cmd/dms-engine"], { cwd: path.join(ROOT, "engine") });
  assert.equal(r.status, 0, r.stderr.toString());
  const deps = r.stdout.toString().split(/\r?\n/).filter(Boolean).map((l) => l.split(" "));
  assert.deepEqual(deps.filter(([p, d]) => p === "net/http/pprof" || (p === "github.com/anacrolix/envpprof" && !d.replace(/\\/g, "/").includes("third_party/envpprof"))), []);
});

// ---- S-FUZZ-CI ----

test("fuzz-all.ps1 finds every Fuzz target in the engine", { skip }, () => {
  const found = [];
  const walk = (d) => { for (const e of fs.readdirSync(d, { withFileTypes: true })) { const p = path.join(d, e.name); if (e.isDirectory()) walk(p); else if (e.name.endsWith("_test.go")) for (const m of fs.readFileSync(p, "utf8").matchAll(/^func (Fuzz\w+)\(\w+ \*testing\.F\)/gm)) found.push(`./${path.relative(path.join(ROOT, "engine"), d).replace(/\\/g, "/")} ${m[1]}`); } };
  walk(path.join(ROOT, "engine"));
  const r = spawnSync(ps, ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script("fuzz-all.ps1"), "-List"], { cwd: ROOT });
  assert.deepEqual(r.stdout.toString().split(/\r?\n/).filter(Boolean).sort(), found.sort());
  assert.ok(found.length >= 1);
  assert.notEqual(spawnSync(ps, ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script("fuzz-all.ps1"), "-Time", "3m; calc", "-List"], { cwd: ROOT }).status, 0, "-Time is a duration only");
});

test("fuzz.yml runs on a schedule with read rights, plain and with -race under cgo, and uploads a failing input", () => {
  const f = wf("fuzz.yml");
  assert.match(f, /schedule:\n\s+- cron:/);
  assert.match(f, /^permissions:\n  contents: read/m);
  assert.match(f, /fuzz:\n(?:.*\n)*?\s+CGO_ENABLED: "0"/);
  assert.match(f, /fuzz-race:\n(?:.*\n)*?\s+CGO_ENABLED: "1".*\n(?:.*\n)*?.*fuzz-all\.ps1 -Race/);
  assert.equal((f.match(/if: failure\(\)\n\s+uses: actions\/upload-artifact@[0-9a-f]{40}/g) || []).length, 2);
  assert.match(f, /testdata\/fuzz/);
  assert.ok(!/\$\{\{ inputs\./.test(f.replace(/FUZZ_TIME: \$\{\{ inputs\.time[^\n]*/, "")), "the input goes through env only");
  assert.match(f, /pins-check\.ps1/);
  assert.match(fs.readFileSync(script("fuzz-all.ps1"), "utf8"), /-fuzztime/);
});

// ---- S-LIVESETTINGS-CHECK ----

const good = () => ({
  env: { protection_rules: [{ type: "required_reviewers", reviewers: [{ type: "User" }] }], deployment_branch_policy: { protected_branches: false, custom_branch_policies: true } },
  policies: { branch_policies: [{ name: "v*", type: "tag" }] },
  perm: { default_workflow_permissions: "read" },
  rulesets: [{ id: 1 }],
  ruleset: { 1: { name: "Protect release tags", target: "tag", enforcement: "active", conditions: { ref_name: { include: ["refs/tags/v*"] } }, rules: [{ type: "deletion" }, { type: "update" }, { type: "non_fast_forward" }], bypass_actors: [] } },
  collaborators: [{ login: "owner", permissions: { admin: true, push: true } }, { login: "reader", permissions: { admin: false, push: false } }],
});

function live(state) {
  return runScript(script("live-settings.ps1"), ["-Repo", "o/r", "-Owner", "owner"], {
    fakes: `
function FakeGh($a) {
  $s = $a[1]; $st = $env:FAKE_STATE | ConvertFrom-Json
  if ($s -like '*deployment-branch-policies') { return ($st.policies | ConvertTo-Json -Depth 9 -Compress) }
  if ($s -like '*/environments/release') { return ($st.env | ConvertTo-Json -Depth 9 -Compress) }
  if ($s -like '*/actions/permissions/workflow') { return ($st.perm | ConvertTo-Json -Compress) }
  if ($s -like '*/rulesets/*') { $id = $s.Split('/')[-1]; return ($st.ruleset.$id | ConvertTo-Json -Depth 9 -Compress) }
  if ($s -like '*/rulesets') { return (ConvertTo-Json -InputObject @($st.rulesets) -Compress) }
  if ($s -like '*/collaborators*') { return (ConvertTo-Json -InputObject @($st.collaborators) -Depth 9 -Compress) }
  throw "unexpected gh api $s"
}`,
    env: { FAKE_STATE: JSON.stringify(state) },
  });
}

test("live-settings.ps1 passes the expected GitHub state and fails on each broken protection", { skip }, () => {
  const ok = live(good());
  assert.equal(ok.status, 0, ok.out + ok.err);
  const cases = {
    "no required reviewer": (s) => { s.env.protection_rules = []; },
    "environment not limited to custom policies": (s) => { s.env.deployment_branch_policy = { protected_branches: true, custom_branch_policies: false }; },
    "deployment rule is a branch": (s) => { s.policies.branch_policies = [{ name: "main", type: "branch" }]; },
    "deployment rule is not v*": (s) => { s.policies.branch_policies = [{ name: "*", type: "tag" }]; },
    "token can write": (s) => { s.perm.default_workflow_permissions = "write"; },
    "no tag ruleset": (s) => { s.rulesets = []; },
    "ruleset on branches": (s) => { s.ruleset[1].target = "branch"; },
    "ruleset not active": (s) => { s.ruleset[1].enforcement = "evaluate"; },
    "ruleset does not cover v*": (s) => { s.ruleset[1].conditions.ref_name.include = ["refs/tags/other*"]; },
    "ruleset lets a tag be deleted": (s) => { s.ruleset[1].rules = [{ type: "update" }]; },
    "ruleset has a bypass": (s) => { s.ruleset[1].bypass_actors = [{ actor_type: "Team", actor_id: 7 }]; },
    "a second writer": (s) => { s.collaborators.push({ login: "other", permissions: { admin: false, push: true } }); },
  };
  for (const [name, mutate] of Object.entries(cases)) {
    const s = good();
    mutate(s);
    const r = live(s);
    assert.equal(r.status, 1, `${name}: ${r.out}`);
    assert.match(r.out, /live settings:/, name);
  }
  assert.equal(live({ ...good(), ruleset: { 1: { ...good().ruleset[1], bypass_actors: [{ actor_type: "RepositoryRole", actor_id: 5 }] } } }).status, 0, "an admin bypass is the owner's");
});

// ---- S-SIGNKEY (decision 11, not built) ----

for (const name of [
  "the public key enters the engine only from a committed file",
  "the signing step runs in a job that needs the release environment with contents: read",
  "the built dms-engine.exe contains the committed public key",
  "key rotation: an engine with key A accepts only a release signed by A",
  "the build fails if the previous release does not verify with the key built in",
]) test(name, { todo: "not yet: the signature check is written with decision 11" }, () => {});
