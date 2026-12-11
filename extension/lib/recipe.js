// @ts-check
"use strict";

// Recipes: the clicks recorded on a landing-page host, each with the wait
// before it (from the page loading or the previous click), plus the wait from
// the last click until the download. Plain, serializable data:
//   { steps: [{ tag, id, text, selector, wait }], downloadWait, learned }
// Pure functions, no browser.*: the extension loads this as a background
// script and the Node tests require it.

const BUDGET_SLACK = 15000; // ms added to twice a recorded wait
const REPLAY_SLACK = 60000; // ms added to the sum of a replay's budgets
const MAX_WAIT = 10 * 60000; // a recorded wait counts at most this: a stored value can't make a deadline years away

// The steps after a recording: the first recordFrom steps of the old recipe
// (those replayed before the user had to take over), then the recorded ones.
function mergeSteps(oldSteps, recordFrom, recorded) {
  return stepsOf({ steps: oldSteps }).slice(0, recordFrom).concat(recorded);
}

// A recipe's steps, [] for a recipe that has none or a malformed one (it comes from storage and from the engine).
function stepsOf(recipe) {
  return recipe && Array.isArray(recipe.steps) ? recipe.steps : [];
}

// The recipes as a null-prototype object (a host named __proto__ or constructor is only a key), each cut to what a
// replay reads: object steps and finite numbers. Entries that are not recipes are dropped.
function cleanRecipes(all) {
  const out = Object.create(null);
  if (!all || typeof all !== "object" || Array.isArray(all)) return out;
  for (const [host, r] of Object.entries(all)) {
    if (!r || typeof r !== "object" || Array.isArray(r)) continue;
    out[host] = { ...r, steps: stepsOf(r).filter((s) => s && typeof s === "object") };
  }
  return out;
}

// The recipe a recording leaves: recorded steps (with their waits) after the
// old ones kept, and the wait it saw from the last click to the download.
function recorded(old, recordFrom, steps, downloadWait, now) {
  return { steps: mergeSteps(old && old.steps, recordFrom, steps), downloadWait, learned: now };
}

// How long a step may take at most: twice its recorded wait plus 15 s. A
// ceiling, never a minimum: replay clicks as soon as the page is ready. A
// recipe from before waits were recorded counts 0.
function budget(wait) {
  return (Number.isFinite(wait) && wait > 0 ? Math.min(wait, MAX_WAIT) : 0) * 2 + BUDGET_SLACK;
}

// How long a whole replay may take: every step's budget, the download's, and a minute.
function replayTimeout(recipe) {
  return stepsOf(recipe).reduce((sum, s) => sum + budget(s && s.wait), 0) + budget(recipe && recipe.downloadWait) + REPLAY_SLACK;
}

// The recipe after a successful replay: the waits measured this time replace
// the recorded ones (measured.steps[i] undefined: that step was skipped).
function withMeasuredWaits(recipe, measured) {
  return {
    ...recipe,
    steps: stepsOf(recipe).map((s, i) => (typeof measured.steps[i] === "number" ? { ...s, wait: measured.steps[i] } : s)),
    downloadWait: typeof measured.download === "number" ? measured.download : recipe.downloadWait,
  };
}

const RECORD_IDLE = 5 * 60000; // ms without a click, page load or captcha change

// Whether a recording has been left alone long enough to give up on it.
function recordingIdle(lastActivity, now) {
  return now - lastActivity >= RECORD_IDLE;
}

// learningPlace: which of the site's connections still to learn this job is, {n, of}.
function learningPlace(jobs, job) {
  const mine = jobs.filter((j) => !j.done && j.host === job.host && (j.mode === "record" || j.mode === "waiting"));
  return { n: Math.max(1, mine.indexOf(job) + 1), of: Math.max(1, mine.length) };
}

if (typeof module !== "undefined") {
  module.exports = { mergeSteps, stepsOf, cleanRecipes, recorded, budget, replayTimeout, withMeasuredWaits, recordingIdle, RECORD_IDLE, learningPlace };
}
