"use strict";

// Exercise the page's state and optimistic requests without a DOM.
const test = require("node:test");
const assert = require("node:assert/strict");
const { createUIState } = require("../lib/ui-state.js");

const running = (id) => ({ id, status: "running", section: "active", actions: { pause: true } });
const engineUpdate = (...downloads) => ({ connected: true, settings: {}, state: { downloads } });
const statuses = (view) => view.downloads.map((d) => d.status);

test("engine updates expose a page view and replay unanswered requests in order", async () => {
  const ui = createUIState({ timers: { setTimeout() {} } });
  const message = engineUpdate(running("a"), running("b"));
  const initial = ui.receive(message);
  assert.equal(initial.hasState, true);
  assert.equal(initial.settings, message.settings);
  assert.equal(initial.state, undefined);
  const draws = [];
  const redraw = (view) => draws.push(statuses(view));
  const pause = Promise.withResolvers();
  const resume = Promise.withResolvers();
  ui.trackCall("pause", { id: "a" }, pause.promise, redraw);
  ui.trackCall("resume", { id: "a" }, resume.promise, redraw);
  assert.deepEqual(draws, [["paused", "running"], ["queued", "running"]]);
  assert.deepEqual(statuses(message.state), ["running", "running"]);

  pause.resolve();
  await pause.promise;
  assert.deepEqual(statuses(ui.receive({ ...message, settings: { maxParallel: 2 } })), ["queued", "running"]);
  const newer = engineUpdate({ ...running("a"), status: "paused", actions: { resume: true } }, running("b"));
  assert.deepEqual(statuses(ui.receive(newer)), ["queued", "running"]);
  resume.reject(new Error("Resume refused"));
  await assert.rejects(resume.promise, /Resume refused/);
  assert.deepEqual(draws.at(-1), ["paused", "running"]);
  assert.equal(ui.receive({ connected: false, state: null }).hasState, false);
});

test("an expired request retires on a new state without a late failure removing another prediction", async () => {
  const timeouts = [];
  const ui = createUIState({ timers: { setTimeout(fn, ms) { timeouts.push({ fn, ms }); } } });
  const first = Promise.withResolvers();
  const second = Promise.withResolvers();
  const message = engineUpdate(running("a"), running("b"));
  ui.receive(message);
  const redraw = () => {};
  ui.trackCall("pause", { id: "a" }, first.promise, redraw);
  ui.trackCall("pause", { id: "b" }, second.promise, redraw);
  assert.equal(timeouts[0].ms, 10000);
  timeouts[0].fn();
  assert.deepEqual(statuses(ui.receive(message)), ["paused", "paused"]);
  assert.deepEqual(statuses(ui.receive(engineUpdate(running("a"), running("b")))), ["running", "paused"]);
  first.reject(new Error("Late failure"));
  await assert.rejects(first.promise, /Late failure/);
  assert.deepEqual(statuses(ui.view), ["running", "paused"]);
});

const queued = (id) => ({ id, filename: id + ".zip", status: "queued", section: "queued" });

test("selection follows drawn rows and survives a search until a download is gone", () => {
  const ui = createUIState({ remove() {} });
  ui.receive(engineUpdate(queued("a"), queued("b"), queued("c")));
  ui.rows("", "");
  ui.select(["a"], {});
  assert.equal(ui.soleSelectedId, "a");
  ui.confirmRemoval(true);
  ui.select(["c"], { shiftKey: true });
  assert.equal(ui.confirmingRemoval, false);
  assert.deepEqual(ui.selectedDownloads().map((d) => d.id), ["a", "b", "c"]);

  ui.clearSelection();
  ui.rows("b.zip", "");
  ui.selectShown();
  assert.equal(ui.soleSelectedId, "b");
  assert.equal(ui.queue.len, 3);
  ui.rows("a.zip", "");
  assert.equal(ui.isSelected("b"), true);
  ui.receive(engineUpdate(queued("a"), queued("c")));
  assert.equal(ui.rows("", "b").openedGone, true);
  assert.equal(ui.selectionSize, 0);
});

test("folds stay local through overlapping saves and refresh on the next eligible update", async () => {
  const ui = createUIState({ remove() {} });
  const message = engineUpdate(running("a"), queued("b"));
  const first = Promise.withResolvers(), second = Promise.withResolvers();
  const writes = [];
  ui.receive(message);
  const fold = (name, answer) => ui.toggleFold(name, (params) => {
    writes.push(params.foldedSections);
    return answer;
  });
  const firstSave = fold("Queue", first.promise);
  const secondSave = fold("Downloading", second.promise);
  first.resolve();
  await firstSave;
  ui.receive(message);
  assert.deepEqual(writes, [["Queue"], ["Queue", "Downloading"]]);
  assert.equal(ui.rows("", "").sections.every((section) => section.folded), true);
  ui.selectShown();
  assert.equal(ui.selectionSize, 0);
  second.reject(new Error("Settings could not be saved"));
  await secondSave;
  assert.equal(ui.rows("", "").sections.every((section) => section.folded), true);
  ui.receive({ ...message, settings: { foldedSections: ["Queue"] } });
  assert.deepEqual(ui.rows("", "").sections.map(({ folded }) => folded), [false, true]);
});

test("Undo keeps removal out of the list and the queue until it is undone or sent", async () => {
  const sent = [];
  const remove = Promise.withResolvers();
  const ui = createUIState({
    remove(ids) { sent.push(ids); return remove.promise; },
    timers: { setTimeout() {}, clearTimeout() {} },
  });
  ui.receive(engineUpdate(queued("a"), queued("b")));
  ui.startRemoval(["a"], 8000);
  assert.equal(ui.isRemoving("a"), true);
  assert.deepEqual(ui.rows("", "").downloads.map((d) => d.id), ["b"]);
  assert.equal(ui.queue.len, 1);
  ui.undoRemoval();
  assert.equal(ui.rows("", "").downloads.length, 2);
  assert.deepEqual(sent, []);
  ui.startRemoval(["b"], 8000);
  const flushed = ui.flushRemoval();
  assert.deepEqual(sent, [["b"]]);
  assert.equal(ui.isRemoving("b"), true);
  remove.resolve();
  await flushed;
  assert.equal(ui.isRemoving("b"), false);
});

test("the folder picker draft takes only Add fields and restores once after settings", async () => {
  const ui = createUIState();
  const draft = ui.captureAddDraft({ url: "ftp://example.test/a.zip", folder: true, pass: "secret", keyPass: "secret" });
  assert.deepEqual(draft, { url: "ftp://example.test/a.zip", page: "", vpn: "", name: "", sum: "", folder: true, dir: undefined });
  const restored = [];
  const restore = (d) => restored.push(d);
  const take = () => Promise.resolve({ url: draft.url, folder: draft.folder, dir: "D:\\Downloads" });
  assert.equal(ui.takeAddDraft(take, restore), undefined);
  ui.receive({ connected: true, state: {} });
  assert.equal(ui.takeAddDraft(take, restore), undefined);
  ui.receive(engineUpdate());
  await ui.takeAddDraft(take, restore);
  assert.equal(ui.takeAddDraft(take, restore), undefined);
  assert.deepEqual(restored, [{ ...draft, dir: "D:\\Downloads" }]);
});

test("Settings keeps the last complete view and hides a recipe through a pending forget", async () => {
  const ui = createUIState();
  const recipe = { steps: [] };
  const message = { ...engineUpdate(), recipes: { "a.test": recipe, "b.test": recipe } };
  assert.equal(ui.receive(message).settingsChanged, true);
  assert.equal(ui.receive({ ...message, settings: {} }).settingsChanged, false);
  const complete = ui.settingsView;
  assert.equal(ui.receive({ connected: false, state: null, settings: null }).hasState, false);
  assert.equal(ui.settingsView, complete);

  const request = Promise.withResolvers(), redrawn = Promise.withResolvers();
  const seen = [];
  const forget = (host) => {
    assert.equal(host, "a.test");
    assert.deepEqual(seen, [["b.test"]]);
    return request.promise;
  };
  const redraw = () => {
    seen.push(Object.keys(ui.visibleRecipes()));
    if (seen.length === 2) redrawn.resolve();
  };
  assert.equal(ui.forgetRecipe("a.test", forget, redraw, assert.fail), recipe);
  assert.equal(ui.receive({ ...message, settings: { maxParallel: 2 }, recipes: { "c.test": recipe } }).settingsChanged, true);
  request.resolve();
  await redrawn.promise;
  assert.deepEqual(seen, [["b.test"], ["c.test"]]);
});
