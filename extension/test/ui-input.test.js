"use strict";

// What the Add box and the file drop accept: the file name and size check, the lines of links,
// and the landing page, which the resolver opens in a browser window.

const test = require("node:test");
const assert = require("node:assert");
const { addFileCheck, addLines, addPageProblem } = require("../lib/list.js");

test("a dropped file is added only as .torrent, .meta4 or .metalink, not empty and not over 700 kB", () => {
  for (const ok of ["a.torrent", "X.TORRENT", "b.Meta4", "c.metalink", "dots.in.name.torrent"]) assert.equal(addFileCheck(ok, 1000), "", ok);
  for (const bad of ["x.torrent.exe", "x.torrent ", "x.torrent\u0000.exe", "torrent", ".exe", "x.torrentx", "", undefined]) assert.notEqual(addFileCheck(bad, 1000), "", String(bad));
  assert.equal(addFileCheck("a.torrent", 700000), "");
  assert.match(addFileCheck("a.torrent", 700001), /too big/);
  assert.match(addFileCheck("a.torrent", 0), /empty/);
  assert.match(addFileCheck("a.torrent", -1), /empty/);
  assert.match(addFileCheck("a.torrent", NaN), /empty/);
});

test("100 000 lines are split at once, and U+2028 does not start a new line", () => {
  const text = Array.from({ length: 100000 }, (_, i) => "https://example.com/" + i).join("\n");
  const t0 = Date.now();
  const { urls, bad } = addLines(text);
  assert.equal(urls.length, 100000);
  assert.equal(bad.length, 0);
  assert.ok(Date.now() - t0 < 2000, "splitting is not linear");
  const odd = addLines("https://a.test/x\u2028https://b.test/y\r\nnot a link\n\n  https://c.test/  ");
  assert.deepEqual(odd.urls.map((u) => u.line), [1, 4]);
  assert.deepEqual(odd.bad.map((u) => u.line), [2]);
  assert.equal(odd.urls[1].url, "https://c.test/");
});

test("a link with credentials is returned as the user typed it, once, and nothing else carries the password", () => {
  const { urls } = addLines("https://user:pw@host.test/f");
  assert.equal(urls.length, 1);
  assert.deepEqual(Object.keys(urls[0]).sort(), ["line", "url"]);
});

test("the Add box's landing page is a web link or empty", () => {
  for (const ok of ["", "  ", undefined, null, "https://site.test/get/1", "http://site.test/", "HTTPS://SITE.TEST/", "  https://site.test/x  "]) assert.equal(addPageProblem(ok), "", String(ok));
  for (const bad of ["file:///C:/x", "javascript:alert(1)", "data:text/html,x", "magnet:?xt=urn:btih:a", "ftp://h/f", "site.test/x", "about:config", "https://a b", "moz-extension://x/ui/settings.html"]) assert.match(addPageProblem(bad), /web link/, bad);
});
