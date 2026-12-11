"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

test("a torrent without its piece map yet keeps a three-row grid", () => {
  const styles = new Map();
  const attributes = new Map();
  const root = {
    hidden: true, style: { setProperty: (key, value) => styles.set(key, value) },
    replaceChildren() {}, setAttribute: (key, value) => attributes.set(key, value),
  };
  const ctx = vm.createContext({ el: () => root });
  const source = fs.readFileSync(path.join(__dirname, "../ui/card.js"), "utf8");
  vm.runInContext(source, ctx);
  const grid = vm.runInContext("chunkGrid(3)", ctx);
  grid.update({ kind: "torrent", status: "paused", size: 100 }, true);
  assert.equal(root.hidden, false);
  assert.equal(styles.get("--rows"), 3);
  assert.equal(attributes.get("aria-label"), "Piece progress unavailable");
  grid.update(null);
  assert.equal(root.hidden, true);
});

test("a download fetched over plain HTTP says so with a tip in Details", () => {
  const made = [];
  const ctx = vm.createContext({ el: (tag, attrs, ...children) => { const n = { tag, attrs, children }; made.push(n); return n; } });
  vm.runInContext(fs.readFileSync(path.join(__dirname, "../ui/card.js"), "utf8"), ctx);
  const dd = vm.runInContext("plainHTTPCell()", ctx);
  assert.equal(dd.tag, "dd");
  assert.equal(dd.children[0], "Fetched over plain HTTP");
  assert.match(dd.children[2].attrs["data-tip"], /checksum/);
});
