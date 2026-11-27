"use strict";

// Regression: the fallback Downloads window (popup.html?window) gets its windowed class in early.js,
// before the first draw, not in popup.js after the header has been laid out.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const ui = path.join(__dirname, "..", "ui");
const early = fs.readFileSync(path.join(ui, "early.js"), "utf8");

function run(search) {
  const classes = new Set();
  const body = { classList: { add: (...c) => c.forEach((x) => classes.add(x)) } };
  const ctx = { window: {}, document: { body }, location: { search }, URLSearchParams };
  vm.runInNewContext(early, ctx);
  return classes;
}

test("early.js marks the fallback Downloads window (?window) as windowed", () => {
  assert.ok(run("?window").has("windowed"));
});

test("the toolbar popup (no query) is not windowed", () => {
  assert.equal(run("").has("windowed"), false);
});

test("popup.js no longer sets the windowed class itself", () => {
  assert.doesNotMatch(fs.readFileSync(path.join(ui, "popup.js"), "utf8"), /has\("window"\)/);
});
