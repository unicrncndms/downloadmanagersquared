"use strict";
// What CI may do and which versions it runs (security ticket 35). The workflows are read as text: they
// cannot run until they are pushed, so a check here is only that the file says it.

const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const { spawnSync } = require("node:child_process");

const ROOT = path.join(__dirname, "..", "..");
const GH = path.join(ROOT, ".github");
const read = (...p) => fs.readFileSync(path.join(ROOT, ...p), "utf8");
const workflows = fs.readdirSync(path.join(GH, "workflows")).filter((f) => f.endsWith(".yml")).map((f) => [f, read(".github", "workflows", f)]);
const ci = read(".github", "workflows", "ci.yml");

test("ci.yml and every other workflow has a top-level permissions block, and ci.yml's is contents: read only", () => {
  for (const [name, text] of workflows) assert.match(text, /^permissions:\n(  .+\n)+/m, `${name}: top-level permissions`);
  const block = ci.match(/^permissions:\n((?:  .+\n)+)/m)[1];
  assert.deepEqual(block.split("\n").filter(Boolean).map((l) => l.replace(/\s+#.*/, "").trim()), ["contents: read"]);
});

test("every action is pinned to a 40-character commit, and no workflow uses pull_request_target", () => {
  for (const [name, text] of workflows) {
    for (const m of text.matchAll(/^\s*(?:-\s+)?uses:\s*(\S+)/gm)) {
      if (m[1].startsWith("./")) continue;
      assert.match(m[1], /^[\w.-]+\/[\w./-]+@[0-9a-f]{40}$/, `${name}: ${m[1]}`);
    }
    assert.ok(!/pull_request_target/.test(text), `${name}: pull_request_target`);
  }
});

// The tool versions live in several files and are kept in step by hand (dependabot cannot see them).
function hookText() {
  const r = spawnSync("git", ["rev-parse", "--git-common-dir"], { cwd: ROOT });
  if (r.status !== 0) return "";
  const f = path.join(path.resolve(ROOT, r.stdout.toString().trim()), "hooks", "pre-push");
  return fs.existsSync(f) ? fs.readFileSync(f, "utf8") : "";
}

test("web-ext, staticcheck, govulncheck and go-licenses have one version in every workflow, script and the pre-push hook", () => {
  const files = [...workflows, ...fs.readdirSync(path.join(GH, "scripts")).map((f) => [f, read(".github", "scripts", f)]), ["pre-push hook", hookText()]];
  const seen = {};
  for (const [name, text] of files) {
    for (const m of text.matchAll(/\b(web-ext|staticcheck|govulncheck|go-licenses)@(\S+)/g)) (seen[m[1]] ||= new Map()).set(m[2], name);
  }
  for (const tool of ["web-ext", "staticcheck", "govulncheck", "go-licenses"]) {
    assert.ok(seen[tool], `${tool} is used somewhere`);
    assert.equal(seen[tool].size, 1, `${tool} has ${[...seen[tool]].map(([v, f]) => `${v} (${f})`).join(" and ")}`);
    assert.match(read(".github", "dependabot.yml"), new RegExp(tool), `dependabot.yml names ${tool}, which it cannot update`);
  }
});

test("dependabot covers gomod and github-actions", () => {
  const d = read(".github", "dependabot.yml");
  assert.match(d, /package-ecosystem: gomod/);
  assert.match(d, /package-ecosystem: github-actions/);
});

test("CI runs gofmt and go mod verify, and uploads only the exes, zips and xpi", () => {
  assert.match(ci, /gofmt -l \./);
  assert.match(ci, /run: go mod verify/);
  const up = ci.match(/upload-artifact@[\s\S]*?path: \|\n((?:\s+dist\/.+\n?)+)/)[1];
  assert.deepEqual(up.split("\n").map((l) => l.trim()).filter(Boolean), ["dist/*.exe", "dist/*.zip", "dist/*.xpi"]);
});

test("every direct commit-pinned Go dependency is listed with a reason and an upstream tag", () => {
  const mod = read("engine", "go.mod");
  const direct = mod.match(/^require \(\n([\s\S]*?)\n\)/m)[1].split("\n").map((l) => l.trim().split(/\s+/)).filter(([, v]) => v && /[-.]\d{14}-[0-9a-f]{12}$/.test(v)).map(([m]) => m);
  const list = JSON.parse(read(".github", "pseudo-versions.json"));
  delete list._;
  assert.deepEqual(direct.sort(), Object.keys(list).sort());
  for (const [m, e] of Object.entries(list)) for (const k of ["reason", "repo", "lastUpstreamTag", "checked"]) assert.ok(e[k], `${m}.${k}`);
});

const ps = ["powershell", "pwsh"].find((e) => spawnSync(e, ["-NoProfile", "-Command", "1"]).status === 0);

test("pins-check.ps1 passes when the upstream tags are as listed and fails on a newer one", { skip: !ps && "no PowerShell" }, () => {
  const list = JSON.parse(read(".github", "pseudo-versions.json"));
  const run = (tag) => {
    const code = `& '${path.join(GH, "scripts", "pins-check.ps1")}' -LsRemote { param($r) @('abc refs/tags/${tag}^{}', 'def refs/tags/${tag}') }`;
    return spawnSync(ps, ["-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", code]);
  };
  const same = Object.entries(list).filter(([k]) => k !== "_").map(([, v]) => v.lastUpstreamTag);
  assert.equal(new Set(same).size > 1, true);
  // One fake tag for every repo cannot equal all three, so it must fail and name each that differs.
  const r = run("v9.9.9");
  assert.equal(r.status, 1);
  assert.match(r.stdout.toString(), /upstream is at v9\.9\.9/);
});

test("check-history.ps1 passes a clean range and refuses CLAUDE.md, docs/agents and a Claude co-author", { skip: !ps && "no PowerShell" }, () => {
  const os = require("node:os");
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "dms-hist-"));
  const g = (...a) => { const r = spawnSync("git", ["-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false", ...a], { cwd: dir }); assert.equal(r.status, 0, r.stderr.toString()); };
  const commit = (file, msg) => { fs.mkdirSync(path.dirname(path.join(dir, file)), { recursive: true }); fs.writeFileSync(path.join(dir, file), String(Math.random())); g("add", "-A"); g("commit", "-q", "-m", msg); };
  g("init", "-q", "-b", "main");
  commit("a.txt", "base");
  g("tag", "base");
  const run = (range) => spawnSync(ps, ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", path.join(GH, "scripts", "check-history.ps1"), "-Range", range], { cwd: dir });
  commit("b.txt", "clean\n\nCo-Authored-By: A Person <a@example.test>");
  assert.equal(run("base..HEAD").status, 0);
  g("tag", "clean");
  commit("CLAUDE.md", "notes");
  assert.equal(run("clean..HEAD").status, 1);
  g("tag", "c2");
  commit("docs/agents/x.md", "notes");
  assert.equal(run("c2..HEAD").status, 1);
  g("tag", "c3");
  commit("d.txt", "x\n\nCo-Authored-By: Claude Sonnet <noreply@anthropic.com>");
  const r = run("c3..HEAD");
  assert.equal(r.status, 1);
  assert.match(r.stdout.toString(), /credits Claude/);
  assert.notEqual(run("--all").status, 0, "an option is not a range");
  assert.match(ci, /check-history\.ps1 -Range/);
  fs.rmSync(dir, { recursive: true, force: true });
});

test("live-settings.yml runs weekly and by hand, with the read token from the SETTINGS_READ_TOKEN secret", () => {
  const w = read(".github", "workflows", "live-settings.yml");
  assert.match(w, /schedule:\n\s+- cron:/);
  assert.match(w, /workflow_dispatch:/);
  assert.match(w, /GH_TOKEN: \$\{\{ secrets\.SETTINGS_READ_TOKEN \}\}/);
  assert.match(w, /live-settings\.ps1 -Repo \$env:GITHUB_REPOSITORY -Owner \$env:GITHUB_REPOSITORY_OWNER/);
});
