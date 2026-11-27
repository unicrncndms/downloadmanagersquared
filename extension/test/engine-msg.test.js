"use strict";

// What the background does with a hostile or broken message from the engine (through
// dms-host): odd shapes, chunks that lie, events that name an object property, a page
// to open, a job key that two jobs could share, and notifications that carry text.

const test = require("node:test");
const assert = require("node:assert");
const { load } = require("./fake-background.js");
const { chunkJoiner } = require("../lib/chunks.js");

async function ready() {
  const b = load();
  await b.settle();
  b.connect();
  await b.settle();
  b.engine.length = 0;
  b.calls.length = 0;
  return b;
}

test("a null, array, string or number from the engine is dropped without a throw", async () => {
  const b = await ready();
  for (const m of [null, undefined, [], [1, 2], "x", 5, true, { chunk: null }, { event: {} }, { event: 5 }, { id: {} }]) {
    assert.doesNotThrow(() => b.Engine.onMessage(m), JSON.stringify(m));
  }
});

test("an event named after an object property reaches only its own listeners", async () => {
  const b = await ready();
  const heard = [];
  b.Engine.on("state", (d) => heard.push(d));
  for (const event of ["__proto__", "constructor", "toString", "hasOwnProperty"]) assert.doesNotThrow(() => b.Engine.onMessage({ event, data: { x: 1 } }));
  assert.deepEqual(heard, []);
  assert.equal({}.x, undefined);
  b.Engine.onMessage(JSON.parse('{"event":"settings","data":{"__proto__":{"polluted":1}}}'));
  assert.equal({}.polluted, undefined);
});

test("a chunk whose count is huge, fractional, negative or not a number is refused", () => {
  const add = chunkJoiner();
  for (const of of [1e9, 1025, 1.5, 0.5, -1, 0, NaN, Infinity, "2", null, {}]) {
    assert.equal(add({ id: "a" + String(of), of, chunk: 0, data: "x" }), null, String(of));
  }
  assert.equal(add({ id: "b", of: 2, chunk: 0.5, data: "{" }), null);
  assert.equal(add({ id: "b", of: 2, chunk: "1", data: "}" }), null);
  // a good line still joins
  assert.equal(add({ id: "c", of: 2, chunk: 0, data: '{"a"' }), null);
  assert.deepEqual(add({ id: "c", of: 2, chunk: 1, data: ":1}" }), { a: 1 });
});

test("the engine's own entry takes a bad chunk without a throw", async () => {
  const b = await ready();
  for (const of of [1.5, 1e9, -3]) assert.doesNotThrow(() => b.Engine.onMessage({ id: "z", of, chunk: 0, data: "x" }));
});

test("openManager opens the settings page only, for a hash that is not a plain fragment", async () => {
  const b = await ready();
  const page = "moz-extension://x/ui/settings.html";
  const opened = async (hash) => {
    b.calls.length = 0;
    b.Engine.emit("openManager", { hash });
    await b.settle();
    return b.calls.filter((c) => c[0] === "windows.create" || c[0] === "tabs.create").map((c) => c[1].url);
  };
  for (const hash of ["/../x", "?x", "x", "http://evil.test/", "#" + "a".repeat(100000), 5, {}]) assert.deepEqual(await opened(hash), [page], String(hash).slice(0, 20));
  assert.deepEqual(await opened("#pia"), [page + "#pia"]);
  assert.deepEqual(await opened("#settings"), [page]);
});

test("two resolves whose id and interface join to the same text are separate jobs", async () => {
  const b = await ready();
  const r = { ifaceName: "x", pageUrl: "https://site.test/get/1" };
  b.Engine.emit("resolve", { ...r, id: "a|b", iface: "c" });
  b.Engine.emit("resolve", { ...r, id: "a", iface: "b|c" });
  await b.settle();
  assert.equal(b.Resolver.jobs.size, 2);
});

// pageInfo hands this browser's cookies for pageUrl to the engine. The engine is the user's own
// process (ADR 0009), but the site is the engine's word only.
test.skip("bug: pageInfo gives the cookies of any site the engine names, see st-19-pageinfo-any-site.md", async () => {
  const b = await ready();
  b.Engine.emit("pageInfo", { id: "nobody", pageUrl: "https://bank.test/", cookieStore: "" });
  await b.settle();
  assert.equal(b.calls.filter((c) => c[0] === "cookies.getAll").length, 0);
});

test("a notification is one line, free of bidi controls and clipped, whatever text it is given", async () => {
  const b = await ready();
  const notify = b.get("notify");
  notify("Title\nwith\r\nbreaks", "a‮b⁦c\n\n d" + "x".repeat(100000));
  notify(undefined, null);
  notify({ toString() { return "obj"; } }, 5);
  const shown = b.calls.filter((c) => c[0] === "notifications.create").map((c) => c[1]);
  assert.equal(shown[0].title, "Title with breaks");
  assert.match(shown[0].message, /^abc dxxx/);
  assert.equal(shown[0].message.length, 300);
  assert.ok(shown.every((n) => !/[\r\n‪-‮⁦-⁩]/.test(n.title + n.message) && n.title.length <= 100 && n.message.length <= 300));
  assert.deepEqual([shown[1].title, shown[1].message], ["", ""]);
});

// P-NOTIFY: the notices name the file ("Firefox saved it as <name>") and the host in a captcha notice.
// Decision, pinned here: acceptable. The name is the user's own download and the notice goes to
// their own desktop; it is clipped like any other text, nothing else of the page goes in.
test("a notification shows the file name it is about, as given", async () => {
  const b = await ready();
  b.get("notify")("DMS² couldn't take this file", "no. Firefox saved it as report-2026.pdf.");
  const n = b.calls.find((c) => c[0] === "notifications.create")[1];
  assert.equal(n.message, "no. Firefox saved it as report-2026.pdf.");
});
