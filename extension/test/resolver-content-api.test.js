"use strict";

// resolver-content.js and lib/ready.js use no browser API but runtime.sendMessage and runtime.onMessage: the engine's Chromium resolver runs them with only those two (engine/internal/resolver/script.go).

const test = require("node:test");
const assert = require("node:assert");
const fs = require("fs");
const path = require("path");

// A recorded step holds the text of what was clicked, never what the user typed in a form field.
test("a recorded step's text is never a form field's value", () => {
  const src = fs.readFileSync(path.join(__dirname, "..", "resolver-content.js"), "utf8");
  const m = src.match(/const norm = .*\n(?:\s*\/\/.*\n)?\s*const textOf = .*\n/);
  assert.ok(m, "norm and textOf are not where the test looks");
  const textOf = new Function(`${m[0]}; return textOf;`)();
  const el = (type, value, innerText = "") => ({ type, value, innerText, getAttribute: () => "", title: "" });
  assert.strictEqual(textOf(el("text", "my secret search")), "");
  assert.strictEqual(textOf(el("password", "hunter2")), "");
  assert.strictEqual(textOf(el("textarea", "typed")), "");
  assert.strictEqual(textOf(el("submit", "Download now")), "Download now");
  assert.strictEqual(textOf(el("button", "Free download")), "Free download");
  assert.strictEqual(textOf(el("button", "", "Slow download")), "Slow download");
});

test("the resolver page script needs only runtime.sendMessage and runtime.onMessage", () => {
  for (const f of ["resolver-content.js", "lib/ready.js"]) {
    const src = fs.readFileSync(path.join(__dirname, "..", f), "utf8");
    const used = new Set(src.match(/\b(browser|chrome)\.[\w.]+/g) || []);
    for (const u of used) {
      assert.ok(["browser.runtime.sendMessage", "browser.runtime.onMessage.addListener"].includes(u), `${f} uses ${u}`);
    }
  }
});
