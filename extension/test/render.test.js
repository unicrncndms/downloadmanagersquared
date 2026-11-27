"use strict";

// Engine data (names, URLs, errors, group and interface names) is drawn as text. The pages
// build their DOM with el(), whose strings become text nodes, so what must hold is that no
// page script has a way to turn a string into markup, script or a free-form URL. A DOM run
// of the pages with hostile data is the harness (extension/dev), not here.

const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

globalThis.rpcClient = require("../lib/rpc.js").rpcClient;
const { pickHost } = require("../ui/host.js");

const root = path.join(__dirname, "..");
const jsFiles = (dir) => fs.readdirSync(path.join(root, dir)).filter((f) => f.endsWith(".js")).map((f) => path.join(dir, f));
const pageScripts = [...jsFiles("ui"), ...jsFiles("lib"), ...jsFiles("background"), "content/magnet.js", "resolver-content.js"];
const read = (f) => fs.readFileSync(path.join(root, f), "utf8");

test("no page script turns a string into markup, a script or a navigation", () => {
  const sinks = /\.innerHTML|\.outerHTML|insertAdjacentHTML|document\.write|\beval\(|new Function|\.srcdoc|createContextualFragment|DOMParser|setTimeout\(\s*["'`]|setInterval\(\s*["'`]|\.insertAdjacentText\b.*<|location\s*=[^=]|window\.open\(/;
  for (const f of pageScripts) {
    read(f).split("\n").forEach((line, i) => {
      if (/^\s*\/\//.test(line)) return;
      assert.ok(!sinks.test(line), `${f}:${i + 1} uses a markup or script sink: ${line.trim()}`);
    });
  }
});

test("el() makes text nodes from strings and sets an attribute only through setAttribute", () => {
  const src = read("ui/common.js");
  const fn = src.match(/function el\(tag, attrs, \.\.\.children\) \{[\s\S]*?\n\}/)[0];
  const made = [];
  const document = { createElement: (tag) => { const e = { tag, attrs: {}, kids: [], className: "", setAttribute(k, v) { this.attrs[k] = v; }, addEventListener(k) { made.push("listener:" + k); }, append(c) { this.kids.push(c); } }; return e; } };
  const el = vm.runInNewContext(fn + "; el", { document });
  const hostile = ['<img src=x onerror=alert(1)>', '"><svg onload=alert(1)>', "javascript:alert(1)", "\u202Eevil", "x".repeat(100000)];
  for (const h of hostile) {
    const e = el("span", { title: h }, h);
    assert.deepEqual(e.kids, [h]); // a string child, which append() makes a Text node
    assert.deepEqual(e.attrs, { title: h }); // an attribute value is never parsed
    assert.deepEqual(made, []);
  }
});

// link() is the one place engine data becomes an href.
const linkSrc = read("ui/common.js").match(/function link\(url, text\) \{[\s\S]*?\n\}/)[0];
function linkOf(url, opened = []) {
  const el = (tag, attrs, ...kids) => ({ tag, attrs, kids });
  const link = vm.runInNewContext(linkSrc + "; link", { el, Host: { openUrl: (u) => opened.push(u) } });
  return link(url, "text");
}

test("a link leaves DMS² only as an https URL on one line; anything else is plain text", () => {
  for (const bad of ["javascript:alert(1)", "HTTPS://x", "https://x\n", "https://x y", "http://x/", "file:///C:/x", "data:text/html,<b>", " https://x/", "", "//x/", "https:/x", "ftp://x/"]) {
    assert.equal(linkOf(bad).tag, "span", JSON.stringify(bad));
  }
  const opened = [];
  const a = linkOf("https://example.com/a?b=1#c", opened);
  assert.equal(a.tag, "a");
  let prevented = false;
  a.attrs.onclick({ preventDefault: () => { prevented = true; } });
  assert.ok(prevented);
  assert.deepEqual(opened, ["https://example.com/a?b=1#c"]);
});

test("the extension's Host opens web links in a tab and nothing else", async () => {
  const tabs = [];
  const browser = { runtime: { sendMessage() {}, connect() {}, getManifest: () => ({ version: "1" }) }, tabs: { create: (o) => { tabs.push(o.url); return Promise.resolve(); } } };
  const host = pickHost({ browser, navigator: {} });
  for (const bad of ["file:///C:/x", "javascript:alert(1)", "data:text/html,x", "moz-extension://x/ui/settings.html", "about:config", "chrome://settings", "", undefined, null, 5]) await host.openUrl(bad);
  assert.deepEqual(tabs, []);
  await host.openUrl("https://example.com/");
  await host.openUrl("http://example.com/");
  assert.deepEqual(tabs, ["https://example.com/", "http://example.com/"]);
});

test("the pages' links to an engine value are made with link() or a fixed address", () => {
  // href is set from engine data in no page but through link(); the others are fixed strings.
  for (const f of jsFiles("ui")) {
    read(f).split("\n").forEach((line, i) => {
      for (const m of line.matchAll(/\bhref:\s*([^,}]+)/g)) {
        const v = m[1].trim();
        assert.ok(/^(url|"[^"]*")$/.test(v), `${f}:${i + 1} sets href from ${v}`); // url is link()'s checked parameter
      }
    });
  }
});
