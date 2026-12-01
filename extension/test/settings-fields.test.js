"use strict";

// The cap on seeding and metadata torrents is on the settings page and wired to the engine's slotlessTorrents.
const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");

const ui = path.join(__dirname, "..", "ui");
const html = fs.readFileSync(path.join(ui, "settings.html"), "utf8");
const js = fs.readFileSync(path.join(ui, "settings.js"), "utf8");

test("the slotless torrents cap has an input and a field entry", () => {
  assert.match(html, /<input[^>]*id="sSlotless"[^>]*data-setting/);
  assert.match(js, /sSlotless: \["slotlessTorrents", \(s\) => s\.slotlessTorrents, Number\]/);
});
