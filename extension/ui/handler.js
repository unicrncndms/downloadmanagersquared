"use strict";

// The page Firefox opens for a magnet: or ftp: link (protocol_handlers in manifest.json, which needs no permission):
// hands the link to DMS² and closes its tab. Chromium has no such key: there content/magnet.js catches the click.
// A magnet link waits in DMS² for its files to be chosen. An ftp: link would start downloading, and a page can
// navigate here by script, so it waits for the user's confirm first.
// A bad % escape makes it no link: the tab closes, as for any link it doesn't take, instead of hanging on "Sending…".
const link = (() => {
  const hash = location.hash;
  if (!hash) return "";
  // Session history can restore this page even after it closes itself. Consume
  // the URL before the engine call, while this page still owns the history entry.
  history.replaceState(null, "", location.pathname + location.search);
  const nav = performance.getEntriesByType("navigation")[0]?.type;
  if (nav === "reload" || nav === "back_forward") return "";
  try { return decodeURIComponent(hash.slice(1)); } catch { return ""; }
})();
const kind = /^magnet:/i.test(link) ? "magnet" : /^ftps?:/i.test(link) ? "ftp" : "";
let sent = false;

async function close() {
  const tab = await browser.tabs.getCurrent();
  if (tab) browser.tabs.remove(tab.id);
}

async function send() {
  if (sent) return;
  sent = true;
  try {
    await browser.runtime.sendMessage({ type: kind, url: link, handler: true });
  } catch (e) { /* the background tells the user */ }
  await close();
}

if (kind === "ftp") {
  document.getElementById("msg").textContent = "A page asked to download this with DMS²:";
  document.getElementById("link").textContent = link;
  document.getElementById("ask").hidden = false;
  document.getElementById("go").onclick = send;
  document.getElementById("cancel").onclick = close;
} else if (kind) {
  send();
} else {
  close();
}
