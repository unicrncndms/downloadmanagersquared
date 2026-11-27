"use strict";

// The page Firefox opens for a magnet: or ftp: link (protocol_handlers in manifest.json, which needs no permission):
// hands the link to DMS² and closes its tab. Chromium has no such key: there content/magnet.js catches the click.
const link = decodeURIComponent(location.hash.slice(1));
const kind = /^magnet:/i.test(link) ? "magnet" : /^ftps?:/i.test(link) ? "ftp" : "";

(async () => {
  try {
    if (kind) await browser.runtime.sendMessage({ type: kind, url: link, handler: true });
  } catch (e) { /* the background tells the user */ }
  const tab = await browser.tabs.getCurrent();
  if (tab) browser.tabs.remove(tab.id);
})();
