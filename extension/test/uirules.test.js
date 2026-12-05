"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { shortName, shortNames, stripSpeed, stripColoursOnly, unitField, sameFolder, canMoveFolder } = require("../lib/uirules.js");
const { setSpeedUnit } = require("../lib/list.js");

test("shortNames: two that would read the same are told apart by their last word", () => {
  assert.deepEqual(shortNames(["Ethernet", "Wi-Fi"]), ["Eth", "Wi-Fi"]);
  assert.deepEqual(shortNames(["VPN via Ethernet", "VPN via soak2", "Ethernet"]), ["VPN Eth", "VPN soak2", "Eth"]);
  assert.deepEqual(shortNames(["Ethernet", "Ethernet 2"]), ["Ethernet", "Eth 2"]);
  // Still the same with the last word cut: the whole names.
  assert.deepEqual(shortNames(["VPN via Ethernet", "VPN via EthernetBackup", "Wi-Fi"]), ["VPN via Ethernet", "VPN via EthernetBackup", "Wi-Fi"]);
});

test("shortName: first word, three letters when long", () => {
  assert.equal(shortName("Wi-Fi"), "Wi-Fi");
  assert.equal(shortName("Ethernet 2"), "Eth");
  assert.equal(shortName("Hotspot 1"), "Hot");
});

test("stripSpeed and unitField follow the unit", () => {
  setSpeedUnit("MBps");
  assert.equal(stripSpeed(4.4e6), "4.4");
  assert.equal(stripSpeed(87e6), "87.0");
  assert.equal(stripSpeed(120e6), "120");
  assert.equal(stripSpeed(1.2e9), "1.2G");
  assert.equal(unitField(0), "");
  assert.equal(unitField(1.5e6), 1.5);
  setSpeedUnit("Mbps");
  assert.equal(unitField(1e6), 8);
  setSpeedUnit("MBps");
});

test("sameFolder ignores case and empty", () => {
  assert.ok(sameFolder("C:\Down", "c:\down"));
  assert.ok(sameFolder("", undefined));
  assert.ok(!sameFolder("C:\a", "C:\b"));
});

test("canMoveFolder: only paused or queued, not torrent, not folder", () => {
  assert.ok(canMoveFolder({ kind: "http", status: "paused", actions: {} }));
  assert.ok(canMoveFolder({ kind: "http", status: "queued" }));
  assert.ok(!canMoveFolder({ kind: "http", status: "running" }));
  assert.ok(!canMoveFolder({ kind: "torrent", status: "paused" }));
  assert.ok(!canMoveFolder({ kind: "http", status: "paused", folder: { on: true } }));
  assert.ok(!canMoveFolder({ kind: "http", status: "completed", section: "done" }));
});

test("a square with written bytes is never drawn empty (partTiles)", () => {
  const { partTiles } = require("../lib/uirules.js");
  // Four squares: untouched, a tenth by connection b, nine tenths by a, whole.
  const t = partTiles("0-1b9a0-", 4);
  assert.equal(t[0], null);
  assert.deepEqual(t[1], { n: 1, who: 1 });
  assert.deepEqual(t[2], { n: 9, who: 0 });
  assert.equal(t[3], null);
  assert.deepEqual(partTiles("5-", 1), [{ n: 5, who: -1 }]);
  assert.deepEqual(partTiles(undefined, 2), [null, null]); // an engine that sends none
});

test("a pulsing front shows what is written of its square, so it matches the tile it leaves (frontFill)", () => {
  const { frontFill } = require("../lib/uirules.js");
  // The front is 90% through the square, but a chunk began inside it: only 5 tenths are on disk.
  assert.equal(frontFill("8", { n: 5, who: 0 }, true), 5 / 9);
  assert.equal(frontFill("8", null, true), 0);
  assert.equal(frontFill("3", null, false), 3 / 9); // an engine without mapPart
  assert.equal(frontFill(undefined, null, false), 0);
});

test("rowFill: full squares, one partly filled, then empty; out-of-range shares are clamped", () => {
  const { rowFill } = require("../lib/uirules.js");
  assert.deepEqual(rowFill(50, 4), [1, 1, 0, 0]);
  assert.deepEqual(rowFill(62.5, 4), [1, 1, 0.5, 0]);
  assert.deepEqual(rowFill(140, 2), [1, 1]);
  assert.deepEqual(rowFill(undefined, 2), [0, 0]);
});

test("stripSpeed: rounds before it picks the G form, so no 1000 or 100.0 in the strip", () => {
  setSpeedUnit("MBps");
  assert.equal(stripSpeed(999.6e6), "1.0G");
  assert.equal(stripSpeed(99.96e6), "100");
  assert.equal(stripSpeed(87.4e6), "87.4");
});

test("strip shows only colours beyond four connections", () => {
  for (const n of [0, 2, 3, 4]) assert.equal(stripColoursOnly(n), false);
  for (const n of [5, 6]) assert.equal(stripColoursOnly(n), true);
});
