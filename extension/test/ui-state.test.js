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
