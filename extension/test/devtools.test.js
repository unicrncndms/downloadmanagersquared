"use strict";
// What the dev servers, the benchmark script and the store screenshots may and may not do (security ticket 33).
// Runs serve.py and landing.py for real on loopback; the PowerShell scripts are read, not run.

const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const http = require("node:http");
const net = require("node:net");
const path = require("node:path");
const crypto = require("node:crypto");
const { spawn, spawnSync } = require("node:child_process");

const ROOT = path.join(__dirname, "..", "..");
const DEV = path.join(ROOT, "extension", "dev");
const python = spawnSync("python", ["--version"]).status === 0 ? "python" : null;
const skip = python ? false : "python is not installed";

function freePort() {
  return new Promise((resolve) => {
    const s = net.createServer().listen(0, "127.0.0.1", () => { const p = s.address().port; s.close(() => resolve(p)); });
  });
}

// Starts a script on a free port and waits until it answers; returns { port, stop }.
async function start(script, extra = []) {
  const port = await freePort();
  const child = spawn(python, ["-I", path.join(DEV, script), String(port), ...extra], { stdio: "ignore" });
  for (let i = 0; i < 100; i++) {
    const up = await new Promise((r) => net.connect(port, "127.0.0.1").on("connect", function () { this.end(); r(true); }).on("error", () => r(false)));
    if (up) return { port, stop: () => child.kill() };
    await new Promise((r) => setTimeout(r, 100));
  }
  child.kill();
  throw new Error(`${script} did not start`);
}

// A raw request: the path goes out exactly as written, no normalising.
function get(port, rawPath, headers = {}) {
  return new Promise((resolve, reject) => {
    http.get({ host: "127.0.0.1", port, path: rawPath, headers, agent: false }, (res) => {
      let body = "";
      res.on("data", (c) => (body += c));
      res.on("end", () => resolve({ status: res.statusCode, headers: res.headers, body }));
    }).on("error", reject);
  });
}

test("serve.py does not read a page outside extension/ through /ui/..", { skip }, async () => {
  const probe = path.join(ROOT, "zz-traversal-probe.html");
  fs.writeFileSync(probe, "<p>SECRET-OUTSIDE</p>");
  const s = await start("serve.py");
  try {
    for (const p of ["/ui/../../zz-traversal-probe.html", "/ui/%2e%2e/%2e%2e/zz-traversal-probe.html", "/ui/..%2f..%2fzz-traversal-probe.html"]) {
      const r = await get(s.port, p);
      assert.ok(!r.body.includes("SECRET-OUTSIDE"), `${p} gave the file`);
      assert.equal(r.status, 404, p);
    }
    const ok = await get(s.port, "/ui/popup.html");
    assert.equal(ok.status, 200);
    assert.match(ok.body, /fake-browser\.js/);
  } finally { s.stop(); fs.rmSync(probe, { force: true }); }
});

test("serve.py refuses a Host that is not loopback (DNS rebinding)", { skip }, async () => {
  const s = await start("serve.py");
  try {
    for (const host of ["evil.example", "evil.example:8765", "127.0.0.1.evil.example"]) {
      assert.equal((await get(s.port, "/ui/popup.html", { Host: host })).status, 403, `Host ${host}`);
      assert.equal((await get(s.port, "/manifest.json", { Host: host })).status, 403, `Host ${host}`);
    }
    for (const host of [`127.0.0.1:${s.port}`, `localhost:${s.port}`]) assert.equal((await get(s.port, "/ui/popup.html", { Host: host })).status, 200);
  } finally { s.stop(); }
});

test("serve.py and landing.py bind loopback unless landing.py is given --lan", { skip }, () => {
  assert.match(fs.readFileSync(path.join(DEV, "serve.py"), "utf8"), /\("127\.0\.0\.1", port\)/);
  const out = (args) => spawnSync(python, ["-I", "-c", `import sys; sys.path.insert(0, ${JSON.stringify(DEV)}); import landing; print(landing.bind_host(${JSON.stringify(args)}))`]).stdout.toString().trim();
  assert.equal(out(["8780"]), "127.0.0.1");
  assert.equal(out(["8780", "--lan"]), "0.0.0.0");
});

test("landing.py escapes size, the query string and the link before they go into a page", { skip }, async () => {
  const l = await start("landing.py");
  try {
    const evil = '"><script>alert(1)</script>';
    const enc = encodeURIComponent(evil);
    const cookie = { Cookie: "dms_fixture=abc" };
    const pages = [
      `/instant/start?size=${enc}`,
      `/instant/start?x=${enc}&popup=1`,
      `/timed/wait?wait=3&ready=${enc}&x=${enc}`,
      `/timed/wait?wait=3&x=${enc}`,
      `/instant/wait?x=${enc}`,
      `/instant/start?login=1&x=${enc}`,
    ];
    for (const p of pages) {
      const r = await get(l.port, p, cookie);
      assert.equal(r.status, 200, p);
      assert.ok(!r.body.includes("<script>alert(1)"), `${p}: a script element from the query`);
      assert.ok(!r.body.includes(evil), `${p}: the raw value`);
    }
    // A ready value that tries to close the page's own script does not.
    const r = await get(l.port, `/timed/wait?wait=3&ready=${encodeURIComponent("</script><b>")}`, cookie);
    assert.ok(!r.body.includes("</script><b>"));
  } finally { l.stop(); }
});

test("landing.py takes CF-Connecting-IP only from a loopback connection", { skip }, () => {
  const src = fs.readFileSync(path.join(DEV, "landing.py"), "utf8");
  // The tunnel connects from loopback; a LAN client's header must not pick its identity.
  const run = `
import sys; sys.path.insert(0, ${JSON.stringify(DEV)})
import landing
class H(landing.Handler):
    def __init__(self, addr, hdr): self.client_address = (addr, 1); self.headers = hdr
print(H("192.168.1.5", {"CF-Connecting-IP": "6.6.6.6"}).client_ip(), H("127.0.0.1", {"CF-Connecting-IP": "6.6.6.6"}).client_ip())`;
  const out = spawnSync(python, ["-I", "-c", run]).stdout.toString().trim();
  assert.equal(out, "192.168.1.5 6.6.6.6");
  assert.ok(src.includes("CF-Connecting-IP"));
});

test("landing.py stops handing out tokens past its cap", { skip }, () => {
  const run = `
import sys, io; sys.path.insert(0, ${JSON.stringify(DEV)})
import landing
landing.MAX_TOKENS = 3
sent = []
class H(landing.Handler):
    def __init__(self): self.headers = {"Cookie": "dms_fixture=abc"}; self.client_address = ("127.0.0.1", 1)
    def send_error(self, code, msg=None): sent.append(code)
    def send_response(self, c): sent.append(c)
    def send_header(self, *a): pass
    def end_headers(self): pass
for _ in range(5): H().get("instant", {}, "")
print(sent, len(landing.TOKENS))`;
  assert.equal(spawnSync(python, ["-I", "-c", run]).stdout.toString().trim(), "[302, 302, 302, 503, 503] 3");
});

// ---- bench.ps1 ----

const bench = fs.readFileSync(path.join(ROOT, "docs", "benchmarks", "bench.ps1"), "utf8");
const ps = ["powershell", "pwsh"].find((e) => spawnSync(e, ["-NoProfile", "-Command", "1"]).status === 0);

// Runs a function of bench.ps1 on its own: its text is cut out by the parser, so nothing else of the script runs.
function benchFn(name, url) {
  const code = `
$ast = [System.Management.Automation.Language.Parser]::ParseFile('${path.join(ROOT, "docs", "benchmarks", "bench.ps1")}', [ref]$null, [ref]$null)
$f = $ast.Find({ param($n) $n -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $n.Name -eq '${name}' }, $true)
Invoke-Expression $f.Extent.Text
$Url = '${url}'
${name}`;
  return spawnSync(ps, ["-NoProfile", "-Command", code]).stdout.toString().trim();
}

test("bench.ps1 takes only http and https links, and the IDM task refuses cmd.exe characters", () => {
  assert.match(bench, /ValidateScript\(\{ \$_ -match '\^https\?:\/\/\[\^\\s\]\+\$' \}\)\][^\n]*\n\s*\[string\]\$Url/);
  assert.match(bench, /if \(\$Url -match '\[&\|%"\^<>\]'\) \{ throw/);
  assert.ok(bench.indexOf("[&|%") < bench.indexOf("schtasks /create"), "check comes before the task");
});

test("bench.ps1 removes the scheduled task and its .cmd in a finally", () => {
  const m = bench.match(/try \{\s*Set-Content \$cmd[\s\S]*?schtasks \/create[\s\S]*?\} finally \{([\s\S]*?)\n    \}/);
  assert.ok(m, "create sits inside a try");
  assert.match(m[1], /schtasks \/delete \/tn dms-bench-idm/);
  assert.match(m[1], /Remove-Item \$cmd/);
});

test("Get-BenchName never gives '.', '..' or a name with a separator", { skip: !ps && "no PowerShell" }, () => {
  for (const [url, want] of [
    ["https://h.example/a/file.iso", "file.iso"],
    ["https://h.example/", "dms-bench.bin"],
    ["https://h.example/a/..", "dms-bench.bin"],
    ["https://h.example/a/.", "dms-bench.bin"],
  ]) assert.equal(benchFn("Get-BenchName", url), want, url);
  // Percent-escapes stay literal text in the name; whatever comes out is a plain name.
  for (const url of ["https://h.example/a/%2e%2e", "https://h.example/a/..%2f..%2fx", "https://h.example/a/x%5cy", "https://h.example/a/c%3Aevil"]) {
    const n = benchFn("Get-BenchName", url);
    assert.ok(n && !/^\.+$|[\\/:]/.test(n), `${url} -> ${n}`);
  }
});

test("bench.ps1 starts Plexo's debugging port without a remote address, so it stays on loopback", () => {
  const launch = bench.match(/Start-Process \$exe "([^"]*)"/);
  assert.ok(launch, "launch line");
  assert.match(launch[1], /^--remote-debugging-port=\$plexoPort$/);
  assert.ok(!/remote-debugging-address/.test(bench));
  assert.match(bench, /http:\/\/127\.0\.0\.1:\$plexoPort/);
});

// ---- store screenshots ----

function pngSize(file) {
  const b = fs.readFileSync(file);
  assert.equal(b.subarray(0, 8).toString("hex"), "89504e470d0a1a0a", `${file} is a PNG`);
  return [b.readUInt32BE(16), b.readUInt32BE(20)];
}

test("the store PNGs match the committed hash list and their store sizes", () => {
  const dir = path.join(ROOT, "docs", "img", "store");
  const listed = new Map(fs.readFileSync(path.join(dir, "sha256.txt"), "utf8").split("\n").filter(Boolean).map((l) => { const [h, f] = l.split(/\s+/); return [f, h]; }));
  const found = [];
  const walk = (d) => { for (const e of fs.readdirSync(path.join(dir, d), { withFileTypes: true })) { const r = d ? `${d}/${e.name}` : e.name; if (e.isDirectory()) { if (e.name !== "src") walk(r); } else if (r.endsWith(".png")) found.push(r); } };
  walk("");
  assert.deepEqual(found.sort(), [...listed.keys()].sort(), "every PNG is listed and every listed file exists");
  for (const f of found) {
    assert.equal(crypto.createHash("sha256").update(fs.readFileSync(path.join(dir, f))).digest("hex"), listed.get(f), `${f}: hash (run docs/img/store/src/render.ps1 after a change)`);
    const want = f.startsWith("hd/") ? [2560, 1600] : f.startsWith("promo") ? [440, 280] : [1280, 800];
    assert.deepEqual(pngSize(path.join(dir, f)), want, `${f}: size`);
    assert.ok(fs.statSync(path.join(dir, f)).size < 1024 * 1024, `${f}: under 1 MB`);
  }
});
