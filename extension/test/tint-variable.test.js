"use strict";

// Regression: the background tint must not write --t, which is the motion duration (ui.css).
// An inline --t of 0 or 1 is not a <time>, so every transition and animation using it is dropped.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");

const ui = path.join(__dirname, "..", "ui");
const read = (f) => fs.readFileSync(path.join(ui, f), "utf8");

test("applyTheme sets the tint as --tint, not the motion duration --t", () => {
  const js = read("common.js");
  assert.match(js, /setProperty\("--tint",/);
  assert.doesNotMatch(js, /setProperty\("--t",/);
});

test("every var(--t) in the pages' CSS is a duration in a transition or animation", () => {
  for (const f of fs.readdirSync(ui).filter((n) => n.endsWith(".css"))) {
    const css = read(f);
    for (const m of css.matchAll(/var\(--t\)/g)) {
      const decl = css.slice(css.lastIndexOf("{", m.index) + 1, css.indexOf(";", m.index));
      assert.match(decl, /transition|animation/, `${f}: var(--t) outside a transition/animation: ${decl.trim()}`);
    }
  }
});

test("the tint rules read --tint, not --t", () => {
  const css = read("ui.css");
  const block = css.slice(css.indexOf(":root[data-tint]"), css.indexOf("}", css.indexOf(":root[data-tint]")) + 1);
  assert.ok(block.includes("var(--tint)"));
  assert.doesNotMatch(block, /var\(--t\)/);
});

test("the Downloads list uses the shared page background", () => {
  const block = read("popup.css").match(/^main \{[^}]+\}/m)[0];
  assert.match(block, /background: var\(--bg\)/);
});
