"use strict";

// What the browser's events may start. A response, a download, a context-menu click or a page's click is
// DMS²'s only as the rules say; hostile headers, URLs and names change nothing else. Background tests against the
// fake browser, plus content/magnet.js and the content scripts' surface.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { load } = require("./fake-background.js");

const engineCalls = (b, method) => b.engine.filter((c) => c.method === method).map((c) => c.params);
const named = (b, name) => b.calls.filter((c) => c[0] === name);
const same = (a, b, m) => assert.deepEqual(JSON.parse(JSON.stringify(a)), b, m); // across the vm realm

async function connected(settings, opts) {
  const b = load(opts);
  await b.settle();
  b.connect(undefined, { thresholdBytes: 100e6, ...settings });
  return b;
}

const H = (o) => Object.entries(o).map(([name, value]) => ({ name, value }));
const response = (b, d) => Promise.all(b.fire("webRequest.onHeadersReceived", {
  method: "GET", statusCode: 200, type: "main_frame", tabId: 5, requestId: "q" + Math.random(), url: "https://cdn.test/f.bin",
  originUrl: "https://site.test/p", responseHeaders: H({ "Content-Type": "application/octet-stream", "Content-Length": "200000000" }), ...d,
}));

// ---- X-HEADERS ----
test("X-HEADERS: pinned, a big file from a cross-origin sub_frame is taken without a click, once", async () => {
  const b = await connected();
  const [r] = await response(b, { type: "sub_frame", originUrl: "https://evil.test/embed", url: "https://cdn.test/big.iso" });
  same(r, { cancel: true });
  await b.settle();
  const add = engineCalls(b, "add");
  assert.equal(add.length, 1);
  assert.equal(add[0].url, "https://cdn.test/big.iso");
  assert.equal(add[0].ask, true, "the engine may ask the user before it starts");
  assert.equal(named(b, "tabs.remove").length, 0, "a sub_frame never closes a tab");
});

test("X-HEADERS: a .torrent from a cross-origin sub_frame is taken and opens the browser popup once", async () => {
  const b = await connected();
  let opened = 0;
  b.browser.browserAction.openPopup = async () => { opened++; };
  await response(b, { type: "sub_frame", originUrl: "https://evil.test/embed", url: "https://cdn.test/x.torrent", responseHeaders: H({ "Content-Type": "application/x-bittorrent" }) });
  await b.settle();
  assert.equal(engineCalls(b, "add")[0].torrent, true);
  assert.equal(engineCalls(b, "openManager").length, 0);
  assert.equal(opened, 1);
  // The swarm is not joined by this: the engine holds a torrent until its files are chosen (engine side, ticket 08).
});

test("X-HEADERS: a name with CR/LF, NUL, bidi, a very long name or ..\\ reaches the engine as sent: the engine cleans it", async () => {
  const names = ["a\r\nb.zip", "a\0b.zip", "\u202Egpj.exe", "x".repeat(100000) + ".zip", "..\\..\\evil.dll", "../../etc/passwd", "CON", "a.zip."];
  for (const name of names) {
    const b = await connected();
    await response(b, { responseHeaders: H({ "Content-Type": "application/zip", "Content-Length": "200000000", "Content-Disposition": `attachment; filename="${name}"` }) });
    await b.settle();
    assert.equal(engineCalls(b, "add")[0].filename, name.trim(), JSON.stringify(name.slice(0, 20)));
  }
});

test("X-HEADERS: Content-Length negative, NaN, infinite, huge or doubled, and a typed URL with no origin, give a plain answer and throw nowhere", async () => {
  const cases = [["-5", false], ["NaN", false], ["Infinity", false], ["", false], ["abc", false], ["1e99", true], ["999999999999999999999", true], ["200000000", true]];
  for (const [len, taken] of cases) {
    const b = await connected({ neverCapture: ["site.test"] });
    const [r] = await response(b, { originUrl: undefined, documentUrl: undefined, responseHeaders: H({ "Content-Type": "application/octet-stream", "Content-Length": len }) });
    same(r, taken ? { cancel: true } : {}, `length ${len}`);
  }
  // A typed URL has no originUrl: neverCapture then matches by the download's own host.
  const b = await connected({ neverCapture: ["cdn.test"] });
  same((await response(b, { originUrl: undefined }))[0], {});
  const c = await connected({ neverCapture: ["site.test"] });
  same((await response(c, { originUrl: undefined }))[0], { cancel: true }, "the page's site is not known: only the file's host counts");
});

test("X-HEADERS: two Content-Type headers: a page first, or last, is never taken; the answer is the same each time", async () => {
  for (const order of [["text/html", "application/octet-stream"], ["application/octet-stream", "text/html"]]) {
    const b = await connected();
    const [r] = await response(b, { responseHeaders: [...order.map((v) => ({ name: "Content-Type", value: v })), { name: "Content-Length", value: "200000000" }] });
    same(r, {}, order.join());
  }
});

// ---- X-DLCREATED ----
const created = async (b, item) => {
  await Promise.all(b.fire("downloads.onCreated", { id: 7, referrer: "https://site.test/p", totalBytes: 200e6, ...item }));
  await b.settle();
};

test("X-DLCREATED: a big download at a blob:, data:, file:, ftp: or javascript: address is not taken", async () => {
  for (const url of ["blob:https://site.test/1", "data:application/zip;base64,AAAA", "file:///C:/x.zip", "ftp://h.test/x.zip", "javascript:1", "about:blank", ""]) {
    const b = await connected();
    await created(b, { url, filename: "x.zip" });
    assert.equal(engineCalls(b, "add").length, 0, url);
    assert.equal(named(b, "downloads.cancel").length, 0, `${url}: the browser keeps it`);
  }
});

test("X-DLCREATED: an empty referrer, another extension's download and an odd file name are handed over as they are", async () => {
  const b = await connected();
  await created(b, { url: "https://cdn.test/a.iso", referrer: "", filename: "C:\\Users\\x\\a.iso.\u202E" });
  let add = engineCalls(b, "add")[0];
  assert.equal(add.referer, "");
  assert.equal(add.filename, "a.iso.\u202E", "the folder is cut off, the rest is the engine's to clean");
  await created(b, { id: 8, url: "https://cdn.test/b.iso", byExtensionId: "other@ext" });
  assert.equal(engineCalls(b, "add").length, 2, "another extension's download is the user's");
  await created(b, { id: 9, url: "https://cdn.test/c.iso", byExtensionId: "dms@test" });
  assert.equal(engineCalls(b, "add").length, 2, "its own is not taken again");
});

// ---- X-SENDHEADERS ----
test("X-SENDHEADERS: requests that never end do not grow the cookie map without bound", async () => {
  const b = await connected();
  for (let i = 0; i < 2000; i++) b.fire("webRequest.onSendHeaders", { requestId: "n" + i, type: "main_frame", url: "https://s.test/" + i, requestHeaders: H({ Cookie: "a=" + i }) });
  assert.ok(b.get("SentCookies").byRequest.size <= 300, b.get("SentCookies").byRequest.size);
  // The newest is the one still there.
  assert.equal(b.get("SentCookies").take("n1999"), "a=1999");
});

test("X-SENDHEADERS: a cookie with a newline and a page-chosen Referer reach the engine as the pinned rule says", async () => {
  const b = await connected();
  b.fire("webRequest.onSendHeaders", { requestId: "r1", type: "main_frame", url: "https://cdn.test/f.bin", requestHeaders: H({ Cookie: "a=1\r\nX: y", Referer: "https://victim.test/secret?t=1" }) });
  await response(b, { requestId: "r1" });
  await b.settle();
  const add = engineCalls(b, "add")[0];
  assert.equal(add.cookie, "a=1\r\nX: y", "raw: the engine's HTTP client refuses a header with a newline (ticket 05)");
  assert.equal(add.referer, "https://victim.test/secret?t=1", "what the browser sent for this request, as for a download the browser made itself");
  // The landing page stays on the site of the page that started it, whatever Referer the page chose.
  assert.equal(add.pageUrl, "https://site.test/p");
});

// ---- X-TAKESAVED ----
// A browser that saves the files: downloads.search answers from `files`, onChanged is a list.
function saver(b, files) {
  const changed = [];
  b.browser.downloads.search = async ({ id }) => (files[id] ? [files[id]] : []);
  b.browser.downloads.onChanged = { addListener: (f) => changed.push(f), removeListener: (f) => { changed.splice(changed.indexOf(f), 1); } };
  return changed;
}
const torrentItem = (id, extra) => ({ id, url: "blob:https://site.test/" + id, filename: "C:\\dl\\x.torrent", mime: "application/x-bittorrent", totalBytes: 1000, ...extra });

test("X-TAKESAVED: a saved .torrent that completes is added by its path, and its listener is gone", async () => {
  const b = await connected();
  const files = { 7: { id: 7, state: "in_progress", filename: "C:\\dl\\we ird\u202E[1] ü.torrent" } };
  const changed = saver(b, files);
  const p = Promise.all(b.fire("downloads.onCreated", torrentItem(7)));
  await b.settle();
  assert.equal(changed.length, 1);
  files[7].state = "complete";
  await Promise.all(changed.slice().map((f) => f()));
  await p;
  await b.settle();
  assert.equal(changed.length, 0);
  assert.equal(engineCalls(b, "add")[0].filePath, "C:\\dl\\we ird\u202E[1] ü.torrent");
});

test("X-TAKESAVED: pinned, the saved path is the browser's wherever it saved: nothing checks that it is in Downloads", async () => {
  const b = await connected();
  const files = { 7: { id: 7, state: "complete", filename: "D:\\elsewhere\\x.torrent" } };
  saver(b, files);
  await Promise.all(b.fire("downloads.onCreated", torrentItem(7)));
  await b.settle();
  assert.equal(engineCalls(b, "add")[0].filePath, "D:\\elsewhere\\x.torrent");
});

test("X-TAKESAVED: an interrupted download removes its listener and adds nothing", async () => {
  const b = await connected();
  const files = { 7: { id: 7, state: "interrupted", filename: "x" } };
  const changed = saver(b, files);
  await Promise.all(b.fire("downloads.onCreated", torrentItem(7)));
  await b.settle();
  assert.equal(changed.length, 0);
  assert.equal(engineCalls(b, "add").length, 0);
});

test("X-TAKESAVED: a download that never completes is given up on after ten minutes; two in parallel are independent", async () => {
  const b = await connected();
  const files = { 7: { id: 7, state: "in_progress", filename: "a" }, 8: { id: 8, state: "in_progress", filename: "b" } };
  const changed = saver(b, files);
  const ps = [Promise.all(b.fire("downloads.onCreated", torrentItem(7))), Promise.all(b.fire("downloads.onCreated", torrentItem(8)))];
  await b.settle();
  assert.equal(changed.length, 2);
  files[8].state = "complete";
  await Promise.all(changed.slice().map((f) => f()));
  await b.settle();
  assert.equal(changed.length, 1, "the finished one is gone, the other waits");
  assert.equal(engineCalls(b, "add").length, 1);
  await b.advance(10 * 60000 + 1);
  await Promise.all(ps);
  assert.equal(changed.length, 0, "no listener is left behind");
  assert.equal(engineCalls(b, "add").length, 1);
});

// ---- X-CTXMENU ----
const click = async (b, info, tab) => { await Promise.all(b.fire("contextMenus.onClicked", info, tab)); await b.settle(); };

test("X-CTXMENU: a link that is not web, ftp or magnet is refused with a notice; a magnet, ftp or MAGNET: link is taken", async () => {
  for (const linkUrl of ["javascript:alert(1)", "data:text/html,x", "file:///C:/x", "blob:https://s.test/1", "about:config", "", undefined, "chrome://settings"]) {
    const b = await connected();
    await click(b, { menuItemId: "dms-link", linkUrl, pageUrl: "https://s.test/" }, { id: 1, url: "https://s.test/" });
    assert.equal(engineCalls(b, "add").length, 0, String(linkUrl));
    assert.equal(named(b, "notifications.create").length, 1, String(linkUrl));
  }
  for (const linkUrl of ["https://s.test/f", "http://s.test/f", "ftp://s.test/f", "ftps://s.test/f", "sftp://s.test/f", "MAGNET:?xt=urn:btih:1", "HTTPS://s.test/f"]) {
    const b = await connected();
    await click(b, { menuItemId: "dms-link", linkUrl, pageUrl: "https://s.test/" }, { id: 1, url: "https://s.test/" });
    assert.equal(engineCalls(b, "add").length, 1, linkUrl);
  }
});

test("X-CTXMENU: a click with no tab does not throw, for the link and the page item", async () => {
  const b = await connected();
  await click(b, { menuItemId: "dms-link", linkUrl: "https://s.test/f", pageUrl: "https://s.test/p" }, undefined);
  assert.equal(engineCalls(b, "add")[0].pageUrl, "https://s.test/p");
  await click(b, { menuItemId: "dms-page", pageUrl: "https://s.test/p.zip" }, undefined);
  assert.equal(engineCalls(b, "add").length, 2);
  await click(b, { menuItemId: "dms-page", pageUrl: "about:config" }, undefined);
  assert.equal(engineCalls(b, "add").length, 2, "a page that is not a web page is not a download");
});

test("X-CTXMENU: the page item's recipe check is an own-property check: a host named constructor or toString has no recipe", async () => {
  const b = await connected();
  for (const host of ["constructor", "tostring", "valueof", "__proto__", "hasownproperty"]) assert.equal(b.Capture.pageMenuFits(`http://${host}/page`), false, host);
  b.Resolver.recipes["real.test"] = { steps: [] };
  assert.equal(b.Capture.pageMenuFits("http://real.test/page"), true);
});

// ---- X-MAGNET: content/magnet.js against a fake page ----
function magnetPage() {
  const sent = [];
  let onClick;
  class Element {}
  const ctx = vm.createContext({
    Element,
    document: { addEventListener: (t, f, capture) => { if (t === "click") { onClick = f; assert.equal(capture, true); } } },
    browser: { runtime: { sendMessage: (m) => { sent.push(m); return Promise.resolve(); } } },
  });
  vm.runInContext(fs.readFileSync(path.join(__dirname, "..", "content", "magnet.js"), "utf8"), ctx, { filename: "content/magnet.js" });
  const prevented = [];
  // target: what closest("a[href]") finds.
  const clickOn = (a, ev = {}) => {
    const target = Object.assign(new Element(), { closest: () => a });
    onClick({ isTrusted: true, button: 0, defaultPrevented: false, target, preventDefault: () => prevented.push("d"), stopPropagation: () => prevented.push("s"), ...ev });
  };
  return { sent, prevented, clickOn, Element };
}

test("X-MAGNET: MAGNET: and ftps: links are caught by a user's click; ftpx:, magnetic:, http: and an SVG link are not", () => {
  const p = magnetPage();
  p.clickOn({ href: "MAGNET:?xt=urn:btih:abc" });
  p.clickOn({ href: "ftps://h.test/f" });
  p.clickOn({ href: "ftp://h.test/f" });
  same(p.sent, [{ type: "magnet", url: "MAGNET:?xt=urn:btih:abc" }, { type: "ftp", url: "ftps://h.test/f" }, { type: "ftp", url: "ftp://h.test/f" }]);
  p.sent.length = 0;
  for (const href of ["ftpx://h.test/f", "magnetic:x", "https://h.test/f", "javascript:1", "xmagnet:?x", ""]) p.clickOn({ href });
  p.clickOn({ href: { baseVal: "magnet:?xt=urn:btih:abc", animVal: "magnet:?xt=urn:btih:abc" } }); // an SVG <a>: href is an SVGAnimatedString
  p.clickOn(null);
  assert.equal(p.sent.length, 0);
});

test("X-MAGNET: a script's own click, a middle click, a click already handled and a click on a non-element are not caught", () => {
  const p = magnetPage();
  const a = { href: "magnet:?xt=urn:btih:abc" };
  p.clickOn(a, { isTrusted: false });
  p.clickOn(a, { button: 1 });
  p.clickOn(a, { defaultPrevented: true });
  p.clickOn(a, { target: { closest: () => a } }); // a text node or other non-Element target
  assert.equal(p.sent.length, 0);
  p.clickOn(a);
  assert.equal(p.sent.length, 1);
  assert.deepEqual(p.prevented, ["d", "s"]);
});

// ---- X-CS-SURFACE ----
test("X-CS-SURFACE: no content script listens for page messages, posts them, dispatches events or reads window.name", () => {
  const files = ["content/magnet.js", "resolver-content.js", "lib/ready.js", "lib/browser-shim.js"];
  const banned = [/addEventListener\(\s*["'`]message["'`]/, /\bpostMessage\b/, /\bdispatchEvent\b/, /\bCustomEvent\b/, /\bwindow\.name\b/, /\bonmessage\b/, /\bwindow\.opener\b/, /\bwindow\.top\b/, /\bwindow\.parent\b/];
  for (const f of files) {
    const src = fs.readFileSync(path.join(__dirname, "..", f), "utf8").replace(/\/\*[\s\S]*?\*\//g, "").replace(/^\s*\/\/.*$/gm, "");
    for (const re of banned) assert.ok(!re.test(src), `${f} matches ${re}`);
  }
  // Every file a content script can be is in the list: the manifest has none, and the runtime registers the one.
  const m = JSON.parse(fs.readFileSync(path.join(__dirname, "..", "manifest.json"), "utf8"));
  assert.equal(m.content_scripts, undefined);
  const sources = fs.readFileSync(path.join(__dirname, "..", "background", "capture.js"), "utf8") + fs.readFileSync(path.join(__dirname, "..", "background", "resolver.js"), "utf8");
  const injected = new Set([...sources.matchAll(/(?:js: \[|file: )([^\]}]+)/g)].flatMap((x) => [...x[1].matchAll(/"\/?([^"]+\.js)"/g)].map((y) => y[1])));
  for (const f of injected) assert.ok(files.includes(f), `${f} is injected into pages but not checked here`);
});
