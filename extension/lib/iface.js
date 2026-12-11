// @ts-check
"use strict";

// The palette a connection is shown in (ui.css --c0 …), by the engine's index.
const IFACE_COLORS = ["Purple", "Teal", "Pink", "Brown", "Green", "Grey"];

// A saved tunnel path can still be shown while its slot is absent.
const TUNNEL_SUFFIX = /~vpn(?:[2-9]|[1-9][0-9]+)?$/;

function tunnelsByInterface(interfaces) {
  const groups = new Map();
  for (const t of interfaces) {
    if (!t.tunnel) continue;
    if (!groups.has(t.of)) groups.set(t.of, []);
    groups.get(t.of).push(t);
  }
  for (const group of groups.values()) group.sort((a, b) => (a.tunnelSlot || 1) - (b.tunnelSlot || 1));
  return groups;
}

// ifaceHue is a connection's colour on the pages: the one the engine keeps for
// it. A tunnel is a line of its own with its own kept colour (the engine gives
// it one no connection uses while one is free), so it stays put when
// connections come and go; a tunnel no longer listed takes its interface's. An
// engine that sends no colour gets the old rule, the connection's place in the list.
function ifaceHue(id, state) {
  const list = (state && state.interfaces) || [];
  const n = IFACE_COLORS.length;
  const base = id.replace(TUNNEL_SUFFIX, "");
  const own = list.find((x) => x.id === id) || (base !== id && list.find((x) => x.id === base));
  if (own && Number.isInteger(own.color)) return `var(--c${own.color % n})`;
  return `var(--c${Math.max(list.findIndex((x) => x.id === id), 0) % n})`;
}

if (typeof module !== "undefined") module.exports = { ifaceHue, IFACE_COLORS, tunnelsByInterface };
