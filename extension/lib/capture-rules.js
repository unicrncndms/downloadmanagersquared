"use strict";

// What DMS² takes over from the browser, and where a download's landing page
// is. Pure functions over plain data, no browser.*: the extension loads this
// as a background script and the Node tests require it.

// hostOf is list.js's. The background loads list.js after this file, before any call.
const listLib = typeof module !== "undefined" ? require("./list.js") : globalThis;

// Lower-cased response headers as a plain object.
function headerMap(headers) {
  const h = {};
  for (const { name, value } of headers || []) h[name.toLowerCase()] = value || "";
  return h;
}

function mediaType(h) {
  return (h["content-type"] || "").split(";")[0].trim().toLowerCase();
}

function isPage(h) {
  const t = mediaType(h);
  return t === "text/html" || t === "application/xhtml+xml";
}

function isAttachment(h) {
  return /^\s*attachment/i.test(h["content-disposition"] || "");
}

// Something the browser would save rather than render.
function looksLikeDownload(h) {
  if (isAttachment(h)) return true;
  const t = mediaType(h);
  return !/^(text\/|image\/|application\/(xhtml\+xml|xml|json|javascript|pdf))/.test(t);
}

// A .torrent file: always DMS²'s, whatever its size.
function isTorrentFile(h, url) {
  if (mediaType(h) === "application/x-bittorrent") return true;
  if (/\.torrent$/i.test(dispositionName(h))) return true;
  try { return /\.torrent$/i.test(new URL(url).pathname); } catch (e) { return false; }
}

// A Metalink (.meta4): always DMS²'s too. It lists a file's mirrors, which
// the engine spreads its connections over.
function isMetalinkFile(h, url) {
  if (mediaType(h) === "application/metalink4+xml") return true;
  if (/\.meta4$/i.test(dispositionName(h))) return true;
  try { return /\.meta4$/i.test(new URL(url).pathname); } catch (e) { return false; }
}

// Full file size from Content-Length, or from Content-Range on a 206.
function responseSize(h, status) {
  if (status === 206) {
    const m = /\/(\d+)\s*$/.exec(h["content-range"] || "");
    if (m) return Number(m[1]);
  }
  const n = Number(h["content-length"]);
  return Number.isFinite(n) && h["content-length"] !== undefined ? n : -1;
}

function dispositionName(h) {
  const cd = h["content-disposition"] || "";
  let m = /filename\*\s*=\s*[^']*'[^']*'([^;]+)/i.exec(cd);
  if (m) {
    try { return decodeURIComponent(m[1].trim()); } catch (e) { /* fall through */ }
  }
  m = /filename\s*=\s*"([^"]*)"/i.exec(cd) || /filename\s*=\s*([^;]+)/i.exec(cd);
  return m ? m[1].trim() : "";
}

// Two-label public suffixes under which each name is its own site: a trimmed
// Public Suffix List (country second levels and the big hosting suffixes).
// shortcut: hand-trimmed, not the whole list; refresh from publicsuffix.org at release.
const PUBLIC_SUFFIXES = new Set(`
co.uk org.uk ac.uk gov.uk me.uk ltd.uk plc.uk net.uk sch.uk nhs.uk
com.au net.au org.au edu.au gov.au asn.au id.au co.nz org.nz net.nz govt.nz ac.nz
co.jp ne.jp or.jp ac.jp go.jp gr.jp co.kr or.kr ne.kr go.kr ac.kr
com.cn net.cn org.cn gov.cn edu.cn com.hk org.hk net.hk com.tw org.tw net.tw idv.tw com.sg org.sg edu.sg gov.sg
co.in net.in org.in gov.in ac.in firm.in com.my net.my org.my com.ph com.vn com.pk com.bd co.id or.id ac.id co.th in.th ac.th
com.br net.br org.br gov.br com.ar com.mx org.mx gob.mx com.co com.pe com.ve com.uy com.ec com.bo com.py cl.cl
co.za org.za gov.za ac.za com.ng com.eg co.ke or.ke co.tz com.gh co.ug co.zw
com.tr org.tr net.tr gen.tr co.il org.il ac.il com.sa com.ua org.ua net.ua com.ru org.ru net.ru com.pl net.pl org.pl
co.at or.at com.es org.es com.pt com.gr com.cy co.hu com.mt
github.io gitlab.io pages.dev workers.dev netlify.app vercel.app herokuapp.com azurewebsites.net cloudfront.net
appspot.com web.app firebaseapp.com blogspot.com wordpress.com tumblr.com glitch.me repl.co fly.dev onrender.com
s3.amazonaws.com amazonaws.com cloudapp.net azurestaticapps.net blob.core.windows.net ngrok.io ngrok-free.app
`.trim().split(/\s+/));

// "Same site" key: the registrable domain, the name just under a public suffix.
function siteOf(url) {
  const host = listLib.hostOf(url);
  if (/^[\d.]+$|:/.test(host)) return host; // an IP address has no parent domain: 10.0.0.1 and 192.168.0.1 are two sites
  const labels = host.split(".");
  for (let n = Math.min(4, labels.length - 1); n >= 2; n--) {
    if (PUBLIC_SUFFIXES.has(labels.slice(-n).join("."))) return labels.slice(-n - 1).join(".");
  }
  return labels.slice(-2).join(".");
}

function isHttp(url) {
  return /^https?:/.test(url || "");
}

// Whether a GET response is DMS²'s: "torrent" for a torrent file, "metalink"
// for a Metalink, "download"
// for a file at or above the threshold, "" to leave it to the browser.
function captureResponse(h, url, status, threshold) {
  if (isPage(h) || (status !== 200 && status !== 206)) return "";
  if (isTorrentFile(h, url)) return "torrent";
  if (isMetalinkFile(h, url)) return "metalink";
  return responseSize(h, status) >= threshold && looksLikeDownload(h) ? "download" : "";
}

// The same for a download the browser started without a response passing by
// (e.g. <a download>), from its downloads.DownloadItem.
function captureDownload(item, threshold) {
  const h = { "content-type": item.mime || "" };
  if (isTorrentFile(h, item.finalUrl || item.url) || /\.torrent$/i.test(item.filename || "")) return "torrent";
  if (isMetalinkFile(h, item.finalUrl || item.url) || /\.meta4$/i.test(item.filename || "")) return "metalink";
  if (isPage(h)) return "";
  const size = item.totalBytes > 0 ? item.totalBytes : item.fileSize;
  return size >= threshold ? "download" : "";
}

// Pages leading up to a download, oldest first, ending with the page that
// started it: the tab's history, then hints (e.g. the request's origin), then
// back through referers for pages from before the extension was watching.
// Never includes the download link itself.
function pagesFor(history, referers, hints, downloadUrl) {
  const pages = (history || []).slice();
  for (const u of hints) {
    if (u && !pages.includes(u)) pages.push(u);
  }
  for (let i = 0; i < 5 && pages.length; i++) {
    const ref = referers.get(pages[0]);
    if (!ref || pages.includes(ref)) break;
    pages.unshift(ref);
  }
  return pages.filter((u) => u && u !== downloadUrl && isHttp(u));
}

// The landing page: the page that started the download is usually generated
// for this IP only, so step back that many pages, staying on the same site.
// Starting too early is harmless (you click through more); too late gets stuck.
function landingPage(pages, back) {
  if (!pages.length) return "";
  let i = pages.length - 1;
  const site = siteOf(pages[i]);
  for (let n = back; n > 0 && i > 0 && siteOf(pages[i - 1]) === site; n--) i--;
  return pages[i];
}

// The Cookie header from a cookies.getAll() result, for a download on host:
// with first-party isolation on, only cookies of that site (or of no first
// party) count. SameSite is not filtered.
function cookieHeaderFor(cookies, host) {
  return cookies
    .filter((c) => !c.firstPartyDomain || host === c.firstPartyDomain || host.endsWith("." + c.firstPartyDomain))
    .map((c) => `${c.name}=${c.value}`)
    .join("; ");
}

// How many pages back from the one that started a download its landing page
// is: what recording learned for that host (stepBacks: host -> pages back),
// else one page.
function stepBackFor(stepBacks, pages) {
  const n = pages.length ? stepBacks[listLib.hostOf(pages[pages.length - 1])] : undefined;
  return Number.isInteger(n) ? n : 1;
}

// What a recording teaches: how many pages before the one that started the
// download the page of the first click was; null if it isn't among them.
function learnedStepBack(pages, firstClickUrl) {
  const i = pages.lastIndexOf(firstClickUrl);
  return i < 0 ? null : pages.length - 1 - i;
}

if (typeof module !== "undefined") {
  module.exports = {
    headerMap, mediaType, isPage, isAttachment, looksLikeDownload, isTorrentFile, isMetalinkFile, responseSize,
    dispositionName, siteOf, isHttp, captureResponse, captureDownload, pagesFor, landingPage,
    stepBackFor, learnedStepBack, cookieHeaderFor,
  };
}

// fileLikeUrl: whether a page's URL names a file by its extension (archive,
// disk image, installer, video, document...), for the page menu item.
const FILE_EXT = /\.(zip|7z|rar|tar|gz|tgz|bz2|xz|iso|img|exe|msi|dmg|pkg|deb|rpm|apk|torrent|metalink|meta4|mp4|mkv|avi|mov|webm|mp3|flac|wav|pdf|epub|bin)$/i;
function fileLikeUrl(url) {
  try { return FILE_EXT.test(new URL(url).pathname); } catch { return false; }
}

if (typeof module !== "undefined") Object.assign(module.exports, { fileLikeUrl });

// neverCaptured: whether one of the urls is on a site the user keeps with the
// browser (settings.neverCapture, host names): the host itself or a sub-domain.
function neverCaptured(sites, ...urls) {
  return urls.some((u) => {
    const h = listLib.hostOf(u).toLowerCase();
    return !!h && (sites || []).some((s) => h === s || h.endsWith("." + s));
  });
}

// thresholdFor: the size from which a download is DMS²'s: 0 on a site the user
// always has taken over (settings.alwaysCapture, matched like neverCapture),
// else settings.thresholdBytes. The caller checks neverCapture first.
function thresholdFor(settings, ...urls) {
  return neverCaptured(settings.alwaysCapture, ...urls) ? 0 : settings.thresholdBytes;
}

if (typeof module !== "undefined") Object.assign(module.exports, { neverCaptured, thresholdFor });

// Whether "Download this page's file" can mean something on this page: its
// address looks like a file's, or its host is one with a learned recipe.
function pageMenuFits(url, recipes) {
  return !!url && (fileLikeUrl(url) || (isHttp(url) && Object.hasOwn(recipes, listLib.hostOf(url))));
}

// The Referer the engine sends with a download. `sent` is what the browser sent for that request ("" for none),
// undefined if unknown: then only the page's origin, as a browser does across sites, never its path or query.
// (A link a recipe resolved is sent with the landing page's full URL by the resolver, not through here.)
function refererFor(sent, page) {
  if (typeof sent === "string") return sent;
  return isHttp(page) ? new URL(page).origin + "/" : "";
}
if (typeof module !== "undefined") Object.assign(module.exports, { pageMenuFits, refererFor });
