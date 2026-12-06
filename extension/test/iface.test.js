"use strict";

const test = require("node:test");
const assert = require("node:assert/strict");
const { ifaceHue, tunnelsByInterface } = require("../lib/iface.js");

const state = { interfaces: [{ id: "wifi", color: 3 }, { id: "eth", color: 0 }, { id: "eth~vpn", tunnel: true, of: "eth", color: 0 }] };

test("a connection is shown in the colour the engine kept for it", () => {
  assert.equal(ifaceHue("wifi", state), "var(--c3)");
  assert.equal(ifaceHue("eth", state), "var(--c0)");
});

test("a tunnel is shown in its own kept colour, whatever the connections around it", () => {
  const two = { interfaces: [{ id: "wifi", color: 3 }, { id: "eth", color: 0 }, { id: "eth~vpn", tunnel: true, of: "eth", color: 4 }] };
  assert.equal(ifaceHue("eth~vpn", two), "var(--c4)");
  // a connection added before it in the list changes nothing
  two.interfaces.unshift({ id: "a", color: 1 });
  assert.equal(ifaceHue("eth~vpn", two), "var(--c4)");
});

test("a tunnel no longer listed takes its interface's colour", () => {
  assert.equal(ifaceHue("wifi~vpn", state), "var(--c3)");
});

test("without a colour it is the place in the list, as before", () => {
  const old = { interfaces: [{ id: "a" }, { id: "b" }] };
  assert.equal(ifaceHue("b", old), "var(--c1)");
  assert.equal(ifaceHue("gone", old), "var(--c0)");
  assert.equal(ifaceHue("a", undefined), "var(--c0)");
});

test("an absent numbered tunnel falls back to its physical connection colour", () => {
  assert.equal(ifaceHue("wifi~vpn12", state), "var(--c3)");
  assert.equal(ifaceHue("wifi~vpn01", state), "var(--c0)");
});

test("tunnel rows are grouped by their interface and ordered by slot", () => {
  const first = state.interfaces[2];
  const later = { id: "eth~vpn12", tunnel: true, of: "eth", tunnelSlot: 12, color: 2 };
  const second = { id: "eth~vpn2", tunnel: true, of: "eth", tunnelSlot: 2, color: 1 };
  const list = [later, ...state.interfaces, second];
  assert.deepEqual(tunnelsByInterface(list).get("eth"), [first, second, later]);
  assert.equal(ifaceHue(second.id, { interfaces: list }), "var(--c1)");
});
