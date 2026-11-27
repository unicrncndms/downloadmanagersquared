"use strict";
// Not a test: runs a release script (.github/scripts/*.ps1) with fake `gh`, Invoke-RestMethod, Invoke-WebRequest and
// Start-Sleep, so nothing leaves the PC. Functions defined before the script runs shadow the commands for it.
// A call is appended to the log as one line: `gh release list ...`, `REST POST https://...`.

const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { spawnSync } = require("node:child_process");

const ROOT = path.join(__dirname, "..", "..");
const ps = ["powershell", "pwsh"].find((e) => spawnSync(e, ["-NoProfile", "-Command", "1"]).status === 0);

// fakes: PowerShell source defining `function FakeGh($a)` (returns the output of that gh call, may set $global:LASTEXITCODE)
// and `function FakeRest($method, $uri, $body)`; either may be omitted.
function runScript(script, args, { fakes = "", env = {}, cwd = ROOT } = {}) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "dms-ps-"));
  const log = path.join(dir, "calls.log");
  fs.writeFileSync(log, "");
  const harness = `
$ErrorActionPreference = 'Stop'
$global:FakeLog = '${log.replace(/'/g, "''")}'
function Log($t) { Add-Content -LiteralPath $global:FakeLog -Value $t }
function FakeGh($a) { throw "unexpected gh $($a -join ' ')" }
function FakeRest($method, $uri, $body) { throw "unexpected $method $uri" }
function FakeWeb($uri, $headers, $out) { throw "unexpected download $uri" }
${fakes}
function gh { Log ('gh ' + ($args -join ' ')); $global:LASTEXITCODE = 0; FakeGh $args }
function Start-Sleep { }
function Invoke-RestMethod {
  param($Uri, $Method = 'Get', $Body, $Headers, $InFile, $ContentType, $OutFile, $TimeoutSec, $MaximumRedirection)
  Log ("REST $Method $Uri" + $(if ($Headers -and $Headers.Authorization) { ' [auth]' } else { '' }))
  FakeRest $Method $Uri $Body
}
function Invoke-WebRequest {
  param($Uri, $Headers, $OutFile, $UseBasicParsing, $MaximumRedirection)
  Log ("WEB $Uri" + $(if ($Headers -and $Headers.Authorization) { ' [auth]' } else { '' }))
  FakeWeb $Uri $Headers $OutFile
}
& '${script.replace(/'/g, "''")}' @args
exit $LASTEXITCODE
`;
  const file = path.join(dir, "harness.ps1");
  fs.writeFileSync(file, harness);
  const r = spawnSync(ps, ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", file, ...args], { cwd, env: { ...process.env, ...env } });
  const calls = fs.readFileSync(log, "utf8").split(/\r?\n/).filter(Boolean);
  fs.rmSync(dir, { recursive: true, force: true });
  return { status: r.status, out: r.stdout.toString(), err: r.stderr.toString(), calls };
}

// A zip with the files given (name -> text), stored not compressed; enough for what the scripts read.
function makeZip(file, files) {
  const zlib = require("node:zlib");
  const parts = [], central = [];
  let off = 0;
  for (const [name, text] of Object.entries(files)) {
    const n = Buffer.from(name), d = Buffer.from(text), crc = zlib.crc32(d);
    const h = Buffer.alloc(30);
    h.writeUInt32LE(0x04034b50, 0); h.writeUInt16LE(20, 4); h.writeUInt32LE(crc, 14); h.writeUInt32LE(d.length, 18); h.writeUInt32LE(d.length, 22); h.writeUInt16LE(n.length, 26);
    const c = Buffer.alloc(46);
    c.writeUInt32LE(0x02014b50, 0); c.writeUInt16LE(20, 4); c.writeUInt16LE(20, 6); c.writeUInt32LE(crc, 16); c.writeUInt32LE(d.length, 20); c.writeUInt32LE(d.length, 24); c.writeUInt16LE(n.length, 28); c.writeUInt32LE(off, 42);
    parts.push(h, n, d); central.push(c, n);
    off += 30 + n.length + d.length;
  }
  const cd = Buffer.concat(central), end = Buffer.alloc(22);
  end.writeUInt32LE(0x06054b50, 0); end.writeUInt16LE(Object.keys(files).length, 8); end.writeUInt16LE(Object.keys(files).length, 10); end.writeUInt32LE(cd.length, 12); end.writeUInt32LE(off, 16);
  fs.writeFileSync(file, Buffer.concat([...parts, cd, end]));
}

const tmpDir = () => fs.mkdtempSync(path.join(os.tmpdir(), "dms-t-"));

module.exports = { ps, ROOT, runScript, makeZip, tmpDir };
