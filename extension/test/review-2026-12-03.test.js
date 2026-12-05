"use strict";

// Red tests for review findings 08, 09 and 10 (.scratch/review-2026-12-03). Each asserts the CORRECT behaviour.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { load } = require("./fake-background.js");

const root = path.join(__dirname, "..");
const read = (f) => fs.readFileSync(path.join(root, f), "utf8");
const wait = (ms) => new Promise((r) => setTimeout(r, ms));

// ---- 08: a replay started under a captcha and one sent when it clears both click ----

test("Review08 a replay that waited out a captcha does not click again after the newer replay clicked", async () => {
  const state = { captcha: true, clicks: 0 };
  const rect = () => ({ left: 0, top: 0, width: 50, height: 20 });
  const btn = {
    tagName: "A", id: "go", isConnected: true, innerText: "Go", title: "", type: "", disabled: false,
    getBoundingClientRect: rect, getAttribute: () => null, scrollIntoView() {}, click() { state.clicks++; },
    closest: () => null, contains: () => true,
  };
  const widget = { ...btn, tagName: "DIV", id: "", innerText: "", closest: () => null, offsetWidth: 10 };
  const document = {
    title: "page", documentElement: {},
    getElementById: (id) => (id === "go" ? btn : null),
    querySelector: (s) => (s === "#go" ? btn : null),
    querySelectorAll: (s) => (s.includes("recaptcha") ? (state.captcha ? [widget] : []) : s.includes("g-recaptcha-response") ? [] : s === "a" ? [btn] : []),
    elementFromPoint: () => btn,
  };
  let listener = null;
  const timers = [];
  const ctx = vm.createContext({
    document, window: {}, location: { href: "https://site.test/" }, console,
    getComputedStyle: () => ({ visibility: "visible", display: "block", pointerEvents: "auto" }),
    browser: { runtime: { sendMessage: () => Promise.resolve(), onMessage: { addListener: (f) => { listener = f; } } } },
    setTimeout, clearTimeout, setInterval: (...a) => { const t = setInterval(...a); timers.push(t); return t; },
    Date, Promise,
  });
  ctx.window = ctx;
  for (const f of ["lib/ready.js", "resolver-content.js"]) vm.runInContext(read(f), ctx, { filename: f });
  try {
    const cmd = { cmd: "replay", step: { tag: "a", id: "go", text: "Go", selector: "#go" }, index: 0, next: null, budget: 5000 };
    listener(cmd); // the first replay waits under the captcha
    await wait(100);
    state.captcha = false;
    listener(cmd); // the background's answer to captchaDone: a newer replay of the same step
    await wait(900);
    assert.equal(state.clicks, 1, "the same step was clicked once per replay command that was sent");
  } finally {
    timers.forEach(clearInterval);
  }
});

// ---- 09: a fallback download the browser makes itself leaves a stale bypass entry ----

test("Review09 after Chromium handles a fallback, the next download of that URL goes to the engine again", async () => {
  const b = load({ chromium: true });
  await b.settle();
  b.connect();
  const url = "https://cdn.test/big.iso";
  const call = b.Engine.call;
  b.Engine.call = (method, params) => (method === "add" ? Promise.reject(new Error("engine busy")) : call(method, params));
  await Promise.all(b.fire("downloads.onCreated", { id: 1, url, totalBytes: 200e6, filename: "big.iso" }));
  await b.settle();
  assert.ok(b.calls.some((c) => c[0] === "downloads.download" && c[1].url === url), "the fallback download was started");
  // The browser reports the download the extension just made: it is not captured again.
  await Promise.all(b.fire("downloads.onCreated", { id: 2, url, totalBytes: 200e6, filename: "big.iso", byExtensionId: "dms@test" }));
  await b.settle();
  b.Engine.call = call; // the engine is back
  const before = b.engine.filter((c) => c.method === "add").length;
  await Promise.all(b.fire("downloads.onCreated", { id: 3, url, totalBytes: 200e6, filename: "big.iso" }));
  await b.settle();
  assert.equal(b.engine.filter((c) => c.method === "add").length, before + 1, "the user's next download of the URL stayed in the browser");
});

// ---- 10: a hidden landing-page field still blocks Add ----

function popupPage() {
  const els = new Map();
  const anything = () => new Proxy(function () {}, { get: (_, p) => (p === "then" ? undefined : p === Symbol.toPrimitive ? () => "" : p === Symbol.iterator ? function* () {} : anything()), apply: () => anything(), construct: () => anything() });
  const stub = (id) => {
    const store = { value: "", hidden: false, checked: false, textContent: "", id };
    const handlers = {};
    const fire = (type, e) => (handlers[type] || []).forEach((h) => h(e));
    const self = new Proxy(function () {}, {
      get(_, p) {
        if (p === "then") return undefined;
        if (p in store) return store[p];
        if (p === "parentElement") return (store.parentElement = stub(id + "^"));
        if (p === "addEventListener") return (t, f) => { (handlers[t] = handlers[t] || []).push(f); };
        if (p === "dispatchEvent") return (e) => fire(e.type, e);
        if (p === "requestSubmit") return () => fire("submit", { preventDefault() {}, target: self });
        if (p === "_fire") return fire;
        if (p === "options") return [{ textContent: "" }];
        return anything();
      },
      set(_, p, v) { store[p] = v; return true; },
    });
    return self;
  };
  const get = (id) => { if (!els.has(id)) els.set(id, stub(id)); return els.get(id); };
  const calls = [];
  const toasts = [];
  const doc = new Proxy({ getElementById: get, addEventListener() {}, body: anything(), documentElement: anything(), hidden: false, fonts: { ready: Promise.resolve() } }, { get: (t, p) => (p in t ? t[p] : anything()) });
  const ctx = vm.createContext({
    document: doc, console, MutationObserver: class { observe() {} }, IntersectionObserver: class { observe() {} }, ResizeObserver: class { observe() {} }, Event: class { constructor(type) { this.type = type; } },
    browser: anything(), navigator: { userAgent: "test" }, matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: (name) => name === "--t" ? ".18s" : "ease" }),
    setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {}, requestAnimationFrame: () => 0,
    URL, URLSearchParams, Promise, Intl, localStorage: anything(), sessionStorage: anything(), addEventListener() {}, removeEventListener() {},
    Host: {
      call: (method, params) => { calls.push({ method, params }); return Promise.resolve(method === "add" ? { id: "d1" } : {}); },
      subscribe: (update) => { ctx.feed = update; return () => {}; }, version: "0", userAgent: null, pageAccess: anything(), openSettings() {}, openUrl() {},
    },
  });
  ctx.window = ctx;
  return { ctx, get, calls, toasts };
}

test("Review10 a landing page hidden by a magnet link does not block adding it", async () => {
  process.on("unhandledRejection", () => {});
  const p = popupPage();
  const scripts = ["lib/version.js", "lib/folder.js", "lib/list.js", "lib/uirules.js", "lib/rows.js", "lib/selection.js", "lib/accent.js", "lib/iface.js", "lib/rpc.js", "lib/permissions.js",
    "ui/common.js", "ui/menu.js", "ui/list-motion.js", "ui/card-details.js", "ui/card-pick.js", "ui/card-links.js", "ui/card.js", "ui/asks.js", "ui/access.js", "lib/ui-state.js", "ui/popup.js"];
  for (const f of scripts) vm.runInContext(read(f), p.ctx, { filename: f });
  p.ctx.feed({ settings: {} }); // what the first engine news would bring
  const type = (id, v) => { p.get(id).value = v; };
  type("addUrl", "https://a.test/f.bin");
  p.get("addUrl")._fire("input", { type: "input" });
  type("addPage", "site.test/get"); // no scheme: not a web link
  type("addUrl", "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567");
  p.get("addUrl")._fire("input", { type: "input" });
  assert.equal(p.get("addPage").parentElement.hidden, true, "the landing page field is hidden for a magnet link");
  await p.get("addBox")._fire("submit", { preventDefault() {}, target: p.get("addBox") });
  await wait(50);
  const add = p.calls.filter((c) => c.method === "add");
  assert.equal(add.length, 1, "Add was refused for a landing page the user cannot see");
  assert.equal(add[0].params.pageUrl, "", "a hidden landing page is not sent either");
});
