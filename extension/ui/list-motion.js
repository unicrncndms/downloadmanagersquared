"use strict";

// Keep list layout and exit copies in step when a render or local action changes a card.
const calm = matchMedia("(prefers-reduced-motion: reduce)");
const listMoves = new WeakMap(), cardSizes = new WeakMap(), exits = new Map();
const motionParts = ".ask, .pick, .fold, .fold-opts, .conns, .group-files, .choices";
const rootStyle = getComputedStyle(document.documentElement);
const motionDuration = parseFloat(rootStyle.getPropertyValue("--t")) * 1000;
const motionEasing = rootStyle.getPropertyValue("--ease").trim();
let listMotion = null;

function playMotion(node, frames, duration = motionDuration) {
  return node.animate(frames, { duration, easing: motionEasing });
}

function exitCopy(node, parent, box, origin, frames, card, key = node) {
  cancelExit(key);
  const copy = node.cloneNode(true);
  // A copy must have no focus, actions, or IDs while the real node is already gone or hidden.
  copy.inert = true;
  copy.setAttribute("aria-hidden", "true");
  copy.removeAttribute("id");
  for (const n of copy.querySelectorAll("[id], [name]")) {
    n.removeAttribute("id");
    n.removeAttribute("name");
  }
  for (const n of copy.querySelectorAll(".motion-surface")) n.remove();
  for (const n of copy.querySelectorAll(".menu")) n.hidden = true;
  for (const input of copy.querySelectorAll('input[type="password"]')) input.value = "";
  copy.classList.remove("motion-sizing");
  copy.hidden = false;
  const shell = el("div", { class: "motion-exit", inert: true, "aria-hidden": "true" }, copy);
  if (card) shell.classList.add("card", "motion-part", ...(card.matches(".group") ? ["group"] : []));
  Object.assign(shell.style, { left: `${box.left - origin.left}px`, top: `${box.top - origin.top}px`, width: `${box.width}px`, height: `${box.height}px` });
  parent.append(shell);
  if (node.matches(".detail")) copy.scrollTop = node.scrollTop;
  const animation = playMotion(shell, frames, 140);
  animation.effect.updateTiming({ fill: "forwards" });
  const exit = { shell, animation };
  exits.set(key, exit);
  animation.onfinish = animation.oncancel = () => {
    shell.remove();
    if (exits.get(key) === exit) exits.delete(key);
  };
}

const foldExit = [{ opacity: 1, transform: "none" }, { opacity: 0, transform: "scaleY(.75)" }];
const viewOrigin = { top: 0, left: 0 };

function hideWithExit(node, frames = foldExit) {
  if (!calm.matches && !node.hidden) {
    const box = node.getBoundingClientRect();
    if (box.height) exitCopy(node, $("floatingExits"), box, viewOrigin, [
      { ...frames[0], opacity: getComputedStyle(node).opacity }, frames[1],
    ]);
  }
  node.hidden = true;
}

const rowKey = (row) => row.dataset.id || row;
function rowBoxes(list) {
  const rows = list.children;
  if (rows.length >= 400) return new Map();
  const boxes = new Map();
  const record = (row, group) => {
    const box = row.getBoundingClientRect();
    const surface = cardSizes.get(row)?.surface;
    const translate = listMoves.has(row) ? parseFloat(getComputedStyle(row).translate.split(" ")[1]) || 0 : 0;
    boxes.set(rowKey(row), { row, box, top: row.offsetTop, drawnHeight: surface?.getBoundingClientRect().height ?? box.height, group, translate });
  };
  for (const row of rows) {
    record(row);
    const children = row.querySelectorAll(".group-files:not([hidden]) > .card");
    if (boxes.size + children.length >= 400) return new Map();
    for (const child of children) record(child, row);
  }
  return boxes;
}

function sizeCard(row, from, to) {
  cardSizes.get(row)?.animation.cancel();
  const surface = el("div", { class: "motion-surface", "aria-hidden": "true" });
  row.classList.add("motion-sizing");
  row.prepend(surface);
  // Scale just the panel so labels, controls, and progress squares stay legible.
  const animation = playMotion(surface, [{ transform: `scaleY(${from / to})` }, { transform: "none" }]);
  const state = { surface, animation };
  cardSizes.set(row, state);
  animation.onfinish = animation.oncancel = () => {
    surface.remove();
    if (cardSizes.get(row) !== state) return;
    cardSizes.delete(row);
    row.classList.remove("motion-sizing");
  };
}

function withListMotion(change) {
  if (listMotion || calm.matches) return change();
  const list = $("list");
  const before = rowBoxes(list);
  if (!before.size) {
    listMotion = { parts: new Map() };
    try { return change(); } finally { listMotion = null; }
  }
  const viewport = $("listScroll").getBoundingClientRect();
  const visible = (box) => box.height && box.bottom > viewport.top && box.top < viewport.bottom;
  const overlay = $("listExits");
  const origin = overlay.getBoundingClientRect();
  const parts = new Map();
  for (const { row, box } of before.values()) {
    if (!row.matches(".card") || !visible(box)) continue;
    for (const part of row.querySelectorAll(motionParts)) {
      if (part.closest(".card") !== row || part.closest("[hidden]")) continue;
      const disclosure = part.closest("details:not([open])");
      if (disclosure && disclosure !== part) continue;
      const bounds = part.getBoundingClientRect();
      if (visible(bounds)) parts.set(part, { row, box: bounds });
    }
  }
  listMotion = { parts, origin, overlay };
  try { change(); } finally { listMotion = null; }
  const after = rowBoxes(list);
  if (!after.size && list.children.length) return;
  for (const [key, old] of before) {
    const next = after.get(key);
    if (!next) {
      if (!old.group && old.row.matches(".card, .sec") && visible(old.box)) exitCopy(old.row, overlay, old.box, origin, foldExit, null, key);
      continue;
    }
    if (!visible(old.box) && !visible(next.box) && !listMoves.has(next.row)) continue;
    const row = next.row;
    const layoutChanged = old.top !== next.top || old.group !== next.group;
    if (layoutChanged || old.row !== row) {
      const dy = old.group === next.group
        ? old.top - next.top + old.translate
        : old.box.top - next.box.top + next.translate;
      listMoves.get(old.row)?.cancel();
      if (Math.abs(dy) > .5 && !row.querySelector(".menu:not([hidden])")) {
        const move = playMotion(row, [{ translate: `0 ${dy}px` }, { translate: "0 0" }]);
        listMoves.set(row, move);
        move.onfinish = move.oncancel = () => { if (listMoves.get(row) === move) listMoves.delete(row); };
      }
    }
    if (row.matches(".card") && next.box.height && Math.abs(old.box.height - next.box.height) > .5) {
      sizeCard(row, old.drawnHeight, next.box.height);
    }
  }
}

function setPartHidden(part, hidden) {
  if (part.hidden === hidden) return;
  if (!listMotion && part.isConnected && part.closest("#list")) return withListMotion(() => changePart(part, hidden));
  changePart(part, hidden);
}

function changePart(part, hidden) {
  if (hidden) exitPart(part);
  else cancelExit(part);
  part.hidden = hidden;
}

function cancelExit(key) {
  const exit = exits.get(key);
  if (!exit) return;
  exits.delete(key);
  exit.shell.remove();
  exit.animation.cancel();
}

function exitPart(part) {
  const old = listMotion?.parts.get(part);
  if (old && !part.parentElement.closest("[hidden]")) exitCopy(part, listMotion.overlay, old.box, listMotion.origin, foldExit, old.row);
}

calm.addEventListener("change", () => {
  if (!calm.matches) return;
  for (const row of $("list").querySelectorAll(".card, .sec")) {
    listMoves.get(row)?.cancel();
    cardSizes.get(row)?.animation.cancel();
  }
  for (const key of exits.keys()) cancelExit(key);
});
