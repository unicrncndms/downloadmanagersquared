"use strict";

// Ticket 16: the resolver's jobs open only http(s) pages, take only the job's own download and never proxy the user's
// tabs; hostile or malformed recipes, ports and hosts change nothing else. Background tests against the fake browser.

const test = require("node:test");
const assert = require("node:assert/strict");
const { load } = require("./fake-background.js");

const PAGE = "https://site.test/get/1";
const engineCalls = (b, method) => b.engine.filter((c) => c.method === method).map((c) => c.params);
const named = (b, name) => b.calls.filter((c) => c[0] === name);

async function connected(opts) {
  const b = load(opts);
  await b.settle();
  b.connect();
  return b;
}

async function resolve(b, extra = {}) {
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE, ...extra });
  await b.settle();
  return b.Resolver.jobs.get(`${extra.id || "d1"}|${extra.iface || "eth"}`);
}

test("X-RESOLVER-OPEN: a landing page that is not http(s) opens no window and fails the resolve", async () => {
  for (const pageUrl of ["file:///C:/Windows/win.ini", "about:config", "data:text/html,<script>1</script>", "javascript:alert(1)", "", undefined, null, 5, {}, ["https://a.test/"], "chrome://settings", "view-source:https://a.test/", "ftp://a.test/f", "//a.test/x", "https:", "not a url"]) {
    const b = await connected();
    await resolve(b, { pageUrl });
    assert.equal(named(b, "windows.create").length, 0, String(pageUrl));
    assert.equal(b.Resolver.jobs.size, 0, String(pageUrl));
    assert.equal(engineCalls(b, "resolveFailed").length, 1, String(pageUrl));
  }
});

test("X-RESOLVER-OPEN: an http(s) landing page in any case opens its window", async () => {
  for (const pageUrl of ["https://site.test/a", "http://site.test/a", "HTTPS://SITE.TEST/a"]) {
    const b = await connected();
    await resolve(b, { pageUrl });
    assert.equal(named(b, "windows.create").length, 1, pageUrl);
  }
});
