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
