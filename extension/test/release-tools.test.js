"use strict";
// test-changed.ps1 cannot take an option for a revision (security ticket 34).

const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { spawnSync } = require("node:child_process");

const ROOT = path.join(__dirname, "..", "..");
const ps = ["powershell", "pwsh"].find((e) => spawnSync(e, ["-NoProfile", "-Command", "1"]).status === 0);
const skip = ps ? false : "no PowerShell";
const run = (base) => spawnSync(ps, ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", path.join(ROOT, "test-changed.ps1"), "-Base", base, "-List"], { cwd: ROOT });

test("test-changed.ps1 refuses a -Base that starts with a dash and writes no file", { skip }, () => {
  const out = path.join(os.tmpdir(), `dms-base-${process.pid}.txt`);
  fs.rmSync(out, { force: true });
  for (const base of [`--output=${out}`, "-p", "--help"]) {
    const r = run(base);
    assert.notEqual(r.status, 0, base);
    assert.match(r.stderr.toString() + r.stdout.toString(), /not a revision/, base);
  }
  assert.ok(!fs.existsSync(out), "git diff did not take --output");
  assert.equal(run("HEAD").status, 0, "a plain revision still works");
});

test("test-changed.ps1 ends the git diff arguments with --", () => {
  assert.match(fs.readFileSync(path.join(ROOT, "test-changed.ps1"), "utf8"), /git diff --name-only \$Base --\)/);
});
