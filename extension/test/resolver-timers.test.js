"use strict";

// The resolver's measured waits and its one timeout.

const test = require("node:test");
const assert = require("node:assert");
const { load } = require("./fake-background.js");

const PAGE = "https://site.test/get/1";

test("a replay that made no click keeps the recipe's download wait, and a far deadline never makes the timer spin", async () => {
  const b = load();
  await b.settle();
  b.connect();
  b.Resolver.recipes["site.test"] = { steps: [], downloadWait: 500 };
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE });
  await b.settle();
  const job = b.Resolver.jobs.get("d1|eth");
  assert.equal(job.mode, "replay");
  assert.equal(job.lastClick, 0);
  b.Resolver.recipes["site.test"] = { steps: [], downloadWait: 500 }; // the fake engine's list replaced it
  await b.Resolver.finish(job, "https://cdn.test/f", "");
  const saved = b.engine.filter((c) => c.method === "setRecipe").map((c) => c.params.recipe);
  assert.deepEqual(saved.map((r) => r.downloadWait), [500]);
  b.Resolver.jobs.set("far", { done: false, deadlines: { x: { at: b.clock.now + 1e12, action: "fail", args: [] } } });
  b.Resolver.schedule();
  const t = b.clock.timers[b.clock.timers.length - 1];
  assert.ok(t.at - b.clock.now <= 2 ** 31 - 1, "the delay was not clamped to the browser's limit");
});

test("a slow page after a click that worked does not run out that step's budget", async () => {
  const b = load();
  await b.settle();
  b.connect();
  b.Resolver.recipes["site.test"] = { steps: [{ tag: "a", text: "Next", wait: 0 }, { tag: "a", text: "Go", wait: 0 }], downloadWait: 0 };
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE });
  await b.settle();
  b.Resolver.recipes["site.test"] = { steps: [{ tag: "a", text: "Next", wait: 0 }, { tag: "a", text: "Go", wait: 0 }], downloadWait: 0 }; // the fake engine's list replaced it
  const job = b.Resolver.jobs.get("d1|eth");
  assert.equal(job.mode, "replay");
  const tab = { id: job.tabId, url: PAGE };
  b.fire("tabs.onUpdated", job.tabId, { status: "complete" }, tab);
  await b.settle();
  const from = { tab };
  b.Resolver.onContentMessage({ resolver: true, type: "clicked", index: 0 }, from);
  b.Resolver.onContentMessage({ resolver: true, type: "effect", kind: "navigation", index: 0 }, from);
  await b.advance(60000);
  assert.equal(job.mode, "replay", "the finished step's budget sent the user to the record bar");
});

test("a file a POST returns in a resolver's tab is left to the browser, not made a link", async () => {
  const b = load();
  await b.settle();
  b.connect();
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE });
  await b.settle();
  const job = b.Resolver.jobs.get("d1|eth");
  const owner = { job };
  const url = "https://site.test/get";
  const attachment = [{ name: "Content-Disposition", value: "attachment; filename=f.zip" }, { name: "Content-Type", value: "application/zip" }];
  const d = { url, method: "POST", statusCode: 200, responseHeaders: attachment };
  assert.deepEqual(b.Resolver.onHeaders(d, "", owner), {});
  await b.Resolver.onDownload({ id: 7, url, finalUrl: url }, owner);
  await b.settle();
  assert.ok(!job.done);
  assert.equal(b.engine.filter((c) => c.method === "resolved").length, 0);
  assert.deepEqual(b.Resolver.onHeaders({ ...d, method: "GET" }, "", owner), { cancel: true });
});
