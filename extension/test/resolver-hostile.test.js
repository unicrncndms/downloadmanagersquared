"use strict";

// Ticket 16: the resolver's jobs open only http(s) pages, take only the job's own download and never proxy the user's
// tabs; hostile or malformed recipes, ports and hosts change nothing else. Background tests against the fake browser.

const test = require("node:test");
const assert = require("node:assert/strict");
const { load } = require("./fake-background.js");

const PAGE = "https://site.test/get/1";
const engineCalls = (b, method) => b.engine.filter((c) => c.method === method).map((c) => c.params);
const named = (b, name) => b.calls.filter((c) => c[0] === name);
const same = (a, b, m) => assert.deepEqual(JSON.parse(JSON.stringify(a)), b, m); // across the vm realm

async function connected(opts) {
  const b = load(opts);
  await b.settle();
  b.connect();
  return b;
}

async function resolve(b, extra = {}) {
  b.Engine.emit("resolve", { id: "d1", iface: "eth", ifaceName: "Ethernet", pageUrl: PAGE, ...extra });
  await b.settle();
  return b.Resolver.jobs.get(`${extra.id || "d1"}|${extra.iface || "eth"}`);
}

test("X-RESOLVER-OPEN: a landing page that is not http(s) opens no window and fails the resolve", async () => {
  for (const pageUrl of ["file:///C:/Windows/win.ini", "about:config", "data:text/html,<script>1</script>", "javascript:alert(1)", "", undefined, null, 5, {}, ["https://a.test/"], "chrome://settings", "view-source:https://a.test/", "ftp://a.test/f", "//a.test/x", "https:", "not a url"]) {
    const b = await connected();
    await resolve(b, { pageUrl });
    assert.equal(named(b, "windows.create").length, 0, String(pageUrl));
    assert.equal(b.Resolver.jobs.size, 0, String(pageUrl));
    assert.equal(engineCalls(b, "resolveFailed").length, 1, String(pageUrl));
  }
});

test("X-RESOLVER-OPEN: an http(s) landing page in any case opens its window", async () => {
  for (const pageUrl of ["https://site.test/a", "http://site.test/a", "HTTPS://SITE.TEST/a"]) {
    const b = await connected();
    await resolve(b, { pageUrl });
    assert.equal(named(b, "windows.create").length, 1, pageUrl);
  }
});

test("X-RESOLVER-OPEN: an interface name with |, quotes or & stays text in the container name and the job key", async () => {
  const b = await connected();
  const iface = 'e"|&th';
  b.Engine.state = { interfaces: [{ id: iface, present: true, socksPort: 5001 }] };
  const job = await resolve(b, { iface, ifaceName: 'My "LAN" | A&B' });
  assert.equal(job.key, `d1|${iface}`);
  assert.equal(named(b, "contextualIdentities.create")[0][1].name, 'DMS² · My "LAN" | A&B');
  same(b.Resolver.proxyFor({ tabId: job.tabId }), { type: "socks", host: "127.0.0.1", port: 5001, proxyDNS: true });
});

test("X-RESOLVER-OPEN: a cookieStore the browser refuses leaves the job opening its window, with no cookies copied", async () => {
  const b = await connected();
  b.browser.cookies.getAll = () => Promise.reject(new Error("Invalid cookie store id"));
  const job = await resolve(b, { cookieStore: { x: 1 } });
  assert.ok(job.windowId !== null);
  assert.equal(named(b, "cookies.set").length, 0);
});

// A job in the record mode: its window and tab exist.
const owned = async (b, extra) => ({ job: await resolve(b, extra), store: b.Resolver.containers.eth });
const headers = (b, job, d) => b.fire("webRequest.onHeadersReceived", { method: "GET", statusCode: 200, type: "main_frame", tabId: job.tabId, requestId: "r" + Math.random(), url: "https://cdn.test/f.bin", responseHeaders: [{ name: "Content-Type", value: "application/octet-stream" }, { name: "Content-Length", value: "5000000" }], ...d });

test("X-RESOLVER-LINK: a POST answer in a job tab is not the link, and its download is left to the browser", async () => {
  const b = await connected();
  const { job } = await owned(b);
  const r = await Promise.all(headers(b, job, { method: "POST", url: "https://site.test/post-file" }));
  same(r[0], {});
  await Promise.all(b.fire("downloads.onCreated", { id: 9, url: "https://site.test/post-file", totalBytes: 5e6, cookieStoreId: b.Resolver.containers.eth }));
  await b.settle();
  assert.equal(engineCalls(b, "resolved").length, 0);
  assert.equal(named(b, "downloads.cancel").length, 0, "the browser keeps its own copy");
  assert.ok(!job.done);
});

test("X-RESOLVER-LINK: pinned, a GET download on another site is the link", async () => {
  const b = await connected();
  const { job } = await owned(b);
  const r = await Promise.all(headers(b, job, { url: "https://other-cdn.test/f.bin" }));
  same(r[0], { cancel: true });
  await b.settle();
  assert.equal(engineCalls(b, "resolved")[0].url, "https://other-cdn.test/f.bin");
});

test("X-RESOLVER-LINK: pinned, an attachment with status 206 and no Content-Range is the link even when small", async () => {
  const b = await connected();
  const { job } = await owned(b);
  const r = await Promise.all(headers(b, job, { statusCode: 206, responseHeaders: [{ name: "Content-Disposition", value: "attachment; filename=a.zip" }, { name: "Content-Type", value: "application/zip" }] }));
  same(r[0], { cancel: true });
});

test("X-RESOLVER-LINK: a response that is not a download, or a status of 3xx or an error, is not the link", async () => {
  const b = await connected();
  const { job } = await owned(b);
  const text = [{ name: "Content-Type", value: "text/html" }];
  for (const d of [{ responseHeaders: text }, { statusCode: 302 }, { statusCode: 404 }, { responseHeaders: [{ name: "Content-Type", value: "application/octet-stream" }, { name: "Content-Length", value: "100" }] }]) {
    same(await Promise.all(headers(b, job, d)), [{}], JSON.stringify(d));
  }
  assert.equal(engineCalls(b, "resolved").length, 0);
});

test("X-RESOLVER-LINK: a second download after the job is done is not a second link", async () => {
  const b = await connected();
  const { job } = await owned(b);
  const tab = job.tabId;
  await Promise.all(headers(b, job, {}));
  await b.settle();
  assert.ok(job.done);
  assert.equal(engineCalls(b, "resolved").length, 1);
  await Promise.all(headers(b, { tabId: tab }, { url: "https://cdn.test/second.bin" }));
  await Promise.all(b.fire("downloads.onCreated", { id: 9, url: "https://cdn.test/second.bin", totalBytes: 5e6, tabId: tab }));
  await b.settle();
  assert.equal(engineCalls(b, "resolved").length, 1);
});

test("X-RESOLVER-LINK: a blob:, data:, ftp: or file: download in a job's container is not given to the engine as the link", async () => {
  for (const url of ["blob:https://site.test/1234", "data:application/zip;base64,AAAA", "ftp://site.test/f.zip", "file:///C:/x.zip", "javascript:1"]) {
    const b = await connected();
    const { job, store } = await owned(b);
    await Promise.all(b.fire("downloads.onCreated", { id: 9, url, totalBytes: 5, cookieStoreId: store }));
    await b.settle();
    assert.equal(engineCalls(b, "resolved").length, 0, url);
    assert.ok(job.done, url);
    assert.match(engineCalls(b, "resolveFailed")[0].error, /web address/, url);
  }
});
