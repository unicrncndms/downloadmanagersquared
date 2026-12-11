"use strict";

// Takes over big downloads, magnet links and .torrent files from Firefox and
// hands them to the engine.
// Storage may hold anything (an older version, another tool, a corrupt profile): a stored object that is not one is none.
const plainObject = (v) => (v && typeof v === "object" && !Array.isArray(v) ? v : {});
const SAVED_FILE_WAIT = 10 * 60000; // ms a browser-saved .torrent or Metalink may take to finish
const SIZE_WAIT = 5000; // ms Firefox may take to learn a download's size after it creates the download
const MAGNET_SCRIPTS = ["lib/browser-shim.js", "content/magnet.js"];
const Capture = {
  history: new Map(),  // tabId -> recent pages shown in that tab, oldest first
  sentReferers: new Map(), // download URL -> the Referer the browser sent for it ("" none), known only while Logged-in downloads is on
  referers: new Map(), // page URL -> the page it was opened from (its Referer)
  stepBacks: {},       // host -> how many pages before the download its landing page is, as recorded
  pagesById: {},       // download id -> page history, for the resolver's "previous page" button
  privateIds: new Set(), // downloads from a private window: their pages are not stored
  bypass: new Set(),   // URLs we handed back to Firefox after the engine refused them
  lastPopupAt: -Infinity,
  openingPopup: null,

  init() {
    browser.downloads.onCreated.addListener((item) => this.onDownload(item));
    browser.tabs.onRemoved.addListener((id) => { this.history.delete(id); this.saveHistory(); });
    // Chromium's background sleeps after 30 s idle and wakes with no history: it
    // outlives that in storage.session. What was seen since waking goes after it.
    this.historyRead = Promise.resolve(browser.storage.session && browser.storage.session.get("tabHistory")).then((s) => {
      for (const [id, old] of Object.entries((s && s.tabHistory && typeof s.tabHistory === "object" && s.tabHistory) || {})) {
        if (!Array.isArray(old)) continue; // storage may hold anything
        const h = old.filter((u) => typeof u === "string");
        for (const u of this.history.get(+id) || []) if (h[h.length - 1] !== u) h.push(u);
        this.history.set(+id, h.slice(-15));
      }
    }).catch(() => {});
    // A tab opened from another one (downloads often open in a new tab) inherits its history.
    browser.tabs.onCreated.addListener((tab) => {
      const h = tab.openerTabId !== undefined && this.history.get(tab.openerTabId);
      if (h) { this.history.set(tab.id, h.slice()); this.saveHistory(); }
    });
    // The engine resolves this browser's downloads in a browser of its own
    // (Chromium): it asks for the landing page's login and the record bar's
    // way back, and says where a recorded first click was.
    // A failure is said, so the engine logs why and goes on at once with the download's cookies.
    Engine.on("pageInfo", (r) => this.pageInfo(r).catch((e) => Engine.call("pageInfo", { id: r.id, error: String((e && e.message) || e) }).catch(() => {})));
    Engine.on("stepBack", ({ id, url }) => this.stored.then(() => this.learnStepBack(id, url)));
    // handOff waits for it: a read finishing late would replace the pages it just recorded.
    this.stored = browser.storage.local.get(["stepBacks", "pagesById"]).then((s) => {
      this.stepBacks = plainObject(s.stepBacks);
      this.pagesById = {};
      for (const [id, pages] of Object.entries(plainObject(s.pagesById))) {
        if (Array.isArray(pages)) this.pagesById[id] = pages.filter((u) => typeof u === "string");
      }
    }).catch(() => {});
    // Step-backs are shared through the engine (ticket 36): this browser's own go to it
    // on connect (it keeps those it knows), and every change comes back as an event.
    Engine.on("stepBacks", (m) => this.stored.then(() => this.setStepBacks(m)));
    Engine.on("connection", ({ connected }) => {
      if (connected) this.stored.then(() => Engine.call("stepBacks", { stepBacks: this.stepBacks })).then((m) => this.setStepBacks(m), () => {});
    });

    // Firefox menus do not persist: made at every start. Chromium's do, and creating an id twice fails: made once, on install.
    if (browser.runtime.getManifest().manifest_version === 3) {
      browser.runtime.onInstalled.addListener(() => {
        this.createMenus();
        return Perms.ready.then(() => this.syncMagnet(true));
      });
    } else this.createMenus();
    browser.contextMenus.onClicked.addListener((info, tab) => {
      tab = tab || {}; // a click can come with no tab
      if (info.menuItemId === "dms-link") {
        // The engine takes web, ftp and magnet addresses: not a javascript:, data:, blob: or file: link.
        if (!/^(https?|ftps?|sftp|magnet):/i.test(info.linkUrl || "")) return notify("DMS² can't take this link", "It is not a web, FTP or magnet address.");
        this.handOff({ url: info.linkUrl, pageUrl: tab.url || info.pageUrl, cookieStoreId: tab.cookieStoreId, incognito: tab.incognito });
      } else if (info.menuItemId === "dms-page") {
        const url = tab.url || info.pageUrl; // a tab's url is hidden without tabs or host access
        if (!isHttp(url)) return;
        this.handOff({ url, pageUrl: url, cookieStoreId: tab.cookieStoreId, incognito: tab.incognito });
      }
    });
    // The header hook and the page history need what the Settings switches grant: they follow it.
    Perms.watch(() => this.syncPerms());
  },

  // Header-time capture while early takeover is on. Page history while Per-IP links is on:
  // every page a tab shows, including ones served from cache, Back/Forward and in-page navigation; network responses alone miss those.
  syncPerms() {
    this.onHeadersListener = this.onHeadersListener || ((d) => this.onHeaders(d));
    this.onNav = this.onNav || ((d) => {
      if (d.frameId === 0 && isHttp(d.url)) this.recordPage(d.tabId, d.url);
    });
    const block = canBlock();
    if (block || browser.webRequest) {
      toggle(browser.webRequest.onHeadersReceived, this.onHeadersListener, block, { urls: ["<all_urls>"], types: ["main_frame", "sub_frame"] }, ["blocking", "responseHeaders"]);
    }
    const nav = Perms.has("webNavigation") && !!browser.webNavigation;
    if (nav || browser.webNavigation) {
      toggle(browser.webNavigation.onCommitted, this.onNav, nav);
      toggle(browser.webNavigation.onHistoryStateUpdated, this.onNav, nav);
    }
    this.syncMagnet();
    if (!nav) this.seeded = false;
    if (nav && !this.seeded && Perms.has("tabs")) {
      this.seeded = true; // pages already open when it was turned on
      browser.tabs.query({}).then((tabs) => {
        for (const t of tabs) if (isHttp(t.url) && !this.history.has(t.id)) this.recordPage(t.id, t.url);
      });
    }
  },

  // Chromium only (Firefox has protocol_handlers): while "Catch magnet and ftp links in pages" is on, a content script
  // catches the click. Registered, and kept by the browser across restarts, so what is there is read first; one run at a time.
  syncMagnet(reinject = false) {
    if (!browser.scripting) return;
    const want = Perms.has("scripting") && Perms.allUrls();
    return this.magnetBusy = (this.magnetBusy || Promise.resolve()).then(async () => {
      const have = (await browser.scripting.getRegisteredContentScripts({ ids: ["dms-magnet"] })).length > 0;
      if (want && !have) {
        await browser.scripting.registerContentScripts([{
          id: "dms-magnet", matches: ["<all_urls>"], js: MAGNET_SCRIPTS,
          allFrames: true, runAt: "document_idle", persistAcrossSessions: true,
        }]);
      } else if (!want && have) {
        await browser.scripting.unregisterContentScripts({ ids: ["dms-magnet"] });
      }
      if (want && (!have || reinject)) {
        // Registration covers the next page load. Open tabs need the script
        // too, including after an update invalidates their old script context.
        const tabs = await browser.tabs.query({ url: ["http://*/*", "https://*/*", "file:///*"] });
        await Promise.allSettled(tabs.map(({ id }) =>
          browser.scripting.executeScript({ target: { tabId: id, allFrames: true }, files: MAGNET_SCRIPTS })));
      }
    }).catch((e) => console.error(e));
  },

  createMenus() {
    browser.contextMenus.create({ id: "dms-link", title: "Download with DMS²", contexts: ["link"] });
    // The page item means something only on a file's own address or a learned site: Firefox asks
    // again each time the menu opens (menus.onShown); without that hook it always shows.
    const onShown = browser.menus && browser.menus.onShown;
    browser.contextMenus.create({ id: "dms-page", title: "Download this page's file with DMS²", contexts: ["page"], visible: !onShown });
    if (onShown) {
      onShown.addListener(async (info, tab) => {
        const show = !!info.menuIds.includes("dms-page") && this.pageMenuFits(tab && tab.url);
        if (this.pageMenuShown === show) return;
        this.pageMenuShown = show;
        await browser.menus.update("dms-page", { visible: show });
        browser.menus.refresh();
      });
    }
  },

  pageMenuShown: false,

  // Each page's referrer is the page it came from: that recovers the landing page
  // even if it was loaded before the extension started. Called by SentCookies.
  noteReferer(d, referer) {
    this.sentReferers.set(d.url, referer || "");
    if (this.sentReferers.size > 300) this.sentReferers.delete(this.sentReferers.keys().next().value);
    if (!referer || !isHttp(referer)) return;
    this.referers.set(d.url, referer);
    if (this.referers.size > 300) this.referers.delete(this.referers.keys().next().value);
  },

  // Whether "Download this page's file" can mean something on this page.
  pageMenuFits(url) {
    return pageMenuFits(url, Resolver.recipes);
  },

  onHeaders(d, cookie = SentCookies.take(d.requestId)) { // dropped whatever happens to the response
    if (!canBlock()) return {};
    if (!Resolver.loaded) return Resolver.ready.then(() => this.onHeaders(d, cookie));
    if (!Perms.cookies()) cookie = "";
    const owner = Resolver.ownerOf(d);
    if (owner) return Resolver.onHeaders(d, cookie, owner);
    if (d.method !== "GET" || (d.statusCode !== 200 && d.statusCode !== 206)) return {}; // captureResponse takes nothing else
    if (!Engine.connected || !Engine.settings) return {};
    // An ordinary page is nearly every response: leave it before the whole map is built.
    const type = (d.responseHeaders || []).find((x) => x.name.toLowerCase() === "content-type");
    if (type && isPage({ "content-type": type.value })) return {};
    const h = headerMap(d.responseHeaders);
    const kind = captureResponse(h, d.url, d.statusCode, thresholdFor(Engine.settings, d.url, d.originUrl, d.documentUrl));
    if (!kind || neverCaptured(Engine.settings.neverCapture, d.url, d.originUrl, d.documentUrl)) return {};
    if (this.bypass.delete(d.url)) return {};
    this.handOff({
      torrent: kind === "torrent",
      metalink: kind === "metalink",
      url: d.url,
      pages: this.pagesFor(d.tabId, d.url, [d.originUrl, d.documentUrl]),
      filename: dispositionName(h),
      cookieStoreId: d.cookieStoreId,
      cookie: cookie || "",
      referer: Perms.cookies() ? this.sentReferers.get(d.url) : undefined,
      tabId: d.tabId,
      closeBlankTab: d.type === "main_frame",
      incognito: d.incognito,
    });
    return { cancel: true };
  },

  // Downloads that didn't pass through onHeaders (e.g. <a download>), and,
  // where there is no blocking headers hook (Chromium), every download: the
  // same thresholds and the same hand-off, after the browser started it.
  async onDownload(item) {
    await Promise.all([Resolver.ready, this.historyRead]);
    const owner = Resolver.ownerOf(item);
    if (owner) return Resolver.onDownload(item, owner);
    if (item.byExtensionId === browser.runtime.id) { // our own fallback download: the exemption is used up
      this.bypass.delete(item.url);
      this.bypass.delete(item.finalUrl);
      return;
    }
    if (!Engine.connected || !Engine.settings) return;
    let url = item.finalUrl || item.url;
    if (this.bypass.delete(item.url) || this.bypass.delete(url)) return;
    let kind = captureDownload(item, thresholdFor(Engine.settings, url, item.referrer));
    if (!kind && !(item.totalBytes > 0) && !(item.fileSize > 0) && item.state === "in_progress") {
      item = await this.sized(item);
      if (item.state !== "in_progress") return; // cancelled or finished while it waited: not ours to start again
      url = item.finalUrl || item.url;
      kind = captureDownload(item, thresholdFor(Engine.settings, url, item.referrer));
    }
    if (!kind || neverCaptured(Engine.settings.neverCapture, url, item.referrer)) return;
    if (!isHttp(url)) return kind === "download" ? undefined : this.takeSaved(item);
    await discardDownload(item.id);
    this.handOff({
      torrent: kind === "torrent",
      metalink: kind === "metalink",
      url,
      pages: this.downloadPages(item.referrer, url),
      filename: (item.filename || "").split(/[\\/]/).pop(),
      cookieStoreId: item.cookieStoreId,
      referer: item.referrer, // what the browser sent
      incognito: item.incognito,
    });
  },

  // The item once its size is known, it ends, or SIZE_WAIT passes. Firefox creates a download before its
  // response's length is read, so without the headers hook (Logged-in downloads off) the size comes later.
  async sized(item) {
    for (let waited = 0; waited < SIZE_WAIT; waited += 250) {
      await new Promise((r) => setTimeout(r, 250));
      const now = (await browser.downloads.search({ id: item.id }))[0];
      if (!now) return item;
      if (now.totalBytes > 0 || now.state !== "in_progress") return { ...item, ...now };
    }
    return item;
  },

  // A .torrent or Metalink a page made itself (a blob: or data: link): only the
  // browser can fetch it, so it saves the file and the engine reads that.
  async takeSaved(item) {
    const state = async () => ((await browser.downloads.search({ id: item.id }))[0] || { state: "interrupted" });
    await new Promise((resolve) => {
      // A download that never ends is given up on, or its listener would stay for good.
      const done = () => { clearTimeout(timer); browser.downloads.onChanged.removeListener(check); resolve(); };
      const check = async () => {
        if ((await state()).state === "in_progress") return;
        done();
      };
      const timer = setTimeout(done, SAVED_FILE_WAIT);
      browser.downloads.onChanged.addListener(check);
      check();
    });
    const saved = await state();
    if (saved.state !== "complete") return;
    try {
      const priv = !!(item.incognito || item.cookieStoreId === "firefox-private" || item.cookieStoreId === "1");
      await Engine.call("add", { filePath: saved.filename, userAgent: navigator.userAgent, cookieStore: item.cookieStoreId || "", ...(priv && { private: true }) });
      this.showPopup(priv);
    } catch (e) {
      notify("DMS² couldn't take this file", `${e.message}. Firefox saved it as ${saved.filename}.`);
    }
  },

  // The tab whose current page is url (a download's referrer), -1 if none:
  // a download item names no tab, so this finds the history to use.
  tabShowing(url) {
    if (!url) return -1;
    for (const [tabId, h] of this.history) if (h[h.length - 1] === url) return tabId;
    return -1;
  },

  // The pages before a download the browser started. Chrome names only the site
  // (https://host/) as the referrer of a download from another site: then the
  // tab that was last on that site is the one, and the bare address isn't a page
  // of it (taken as one, the resolve started on a stale page of an earlier download).
  downloadPages(referrer, url) {
    let tab = this.tabShowing(referrer);
    if (tab < 0 && /^https?:\/\/[^/]+\/$/.test(referrer || "")) {
      for (const [id, h] of this.history) if (h.length && h[h.length - 1].startsWith(referrer)) tab = id; // the Map is in order of use: the last is the latest
      if (tab >= 0) return this.pagesFor(tab, url, []);
    }
    return this.pagesFor(tab, url, [referrer]);
  },

  recordPage(tabId, url) {
    const h = this.history.get(tabId) || [];
    if (h[h.length - 1] === url && [...this.history.keys()].pop() === tabId) return; // nothing changed: no write
    if (h[h.length - 1] !== url) h.push(url);
    if (h.length > 15) h.shift();
    this.history.delete(tabId); // to the end: tabs in order of use
    this.history.set(tabId, h);
    this.saveHistory();
  },

  // After the stored histories are read back: written earlier, it would replace them.
  // One write a second at most: in-page navigation (maps, feeds) fires many times a second. shortcut: a worker that sleeps within that second loses it.
  saveHistory() {
    if (!browser.storage.session || this.saveTimer) return;
    this.saveTimer = setTimeout(() => { this.saveTimer = 0; this.writeHistory(); }, 1000);
  },

  writeHistory() {
    this.historyRead.then(() => browser.storage.session.set({ tabHistory: Object.fromEntries(this.history) })).catch(() => {});
  },

  // Pages leading up to the download in a tab (-1: none known), oldest first.
  pagesFor(tabId, downloadUrl, hints) {
    return pagesFor(tabId >= 0 ? this.history.get(tabId) : [], this.referers, hints, downloadUrl);
  },

  // Unknown hosts start one page back on the same site; recorded ones where
  // their first click was.
  landingPage(pages) {
    return landingPage(pages, stepBackFor(this.stepBacks, pages));
  },

  // A recording for download id started clicking on firstClickUrl: remember how
  // far back that was for the host the download started on.
  learnStepBack(id, firstClickUrl) {
    const pages = this.pagesById[id] || [];
    const n = learnedStepBack(pages, firstClickUrl);
    if (n === null) return;
    const host = hostOf(pages[pages.length - 1]);
    this.stepBacks[host] = n;
    browser.storage.local.set({ stepBacks: this.stepBacks });
    Engine.call("stepBacks", { stepBacks: { [host]: n }, set: true }).catch(() => {});
  },

  // The engine's step-backs; an engine older than them answers nothing to keep.
  setStepBacks(m) {
    if (!m || typeof m !== "object" || Array.isArray(m)) return;
    this.stepBacks = m;
    browser.storage.local.set({ stepBacks: m });
  },

  // pageInfo answers the engine: this browser's cookies for the landing page
  // (none from a private window: its login stays in it), the download's page
  // history and the accent.
  async pageInfo({ id, pageUrl, cookieStore }) {
    await this.stored;
    let cookies = [];
    if (Perms.cookies() && cookieStore !== "1" && cookieStore !== "firefox-private") {
      const q = { url: pageUrl, ...(cookieStore && { storeId: cookieStore }) };
      try {
        cookies = await browser.cookies.getAll({ ...q, partitionKey: {} });
      } catch (e) {
        try { cookies = await browser.cookies.getAll(q); } catch (e2) { /* none */ }
      }
    }
    const tokens = accentTokens(pageAccent(Engine.settings)) || accentTokens("#1d4ed8");
    await Engine.call("pageInfo", { id, cookies: cookies.map(cdpCookie), pages: this.pagesById[id] || [], tokens });
  },

  // cookie: the header the browser sent with the download's request; without
  // a request (context menu, browser downloads) the container's cookies.
  async handOff({ url, pageUrl, pages, filename, cookieStoreId, cookie, referer, tabId, closeBlankTab, torrent, metalink, incognito }) {
    await Promise.all([this.stored, Perms.ready]); // the cookie lookup below needs the grant read
    pages = pages || (pageUrl ? [pageUrl] : []);
    if (pageUrl === undefined) pageUrl = this.landingPage(pages);
    referer = refererFor(referer, pages[pages.length - 1] || pageUrl);
    if (cookie === undefined) cookie = await cookieHeader(url, cookieStoreId);
    const priv = !!(incognito || cookieStoreId === "firefox-private" || cookieStoreId === "1");
    try {
      const r = await Engine.call("add", { url, pageUrl, filename, cookie, referer, userAgent: navigator.userAgent, torrent: !!torrent, metalink: !!metalink, cookieStore: cookieStoreId || "", checkDup: true, ask: true, ...(priv && { private: true }) });
      if (r.skipped) {
        notify("DMS² didn't add this download", r.skipped);
      } else if (r.ask) {
        this.showPopup(priv);
      } else {
        if (!torrent) this.rememberPages(r.id, pages, priv);
        this.showPopup(priv);
      }
    } catch (e) {
      // Don't lose the download: give it back to Firefox.
      this.bypass.add(url);
      // A server-chosen filename Firefox rejects must not lose the download: retry without it.
      const store = cookieStoreId ? { cookieStoreId } : {}; // Chromium rejects the key where there are no containers
      browser.downloads.download({ url, filename: filename || undefined, ...store })
        .catch((err) => { if (!filename) throw err; return browser.downloads.download({ url, ...store }); })
        .then(() => notify("DMS² couldn't take this download", `${e.message}. Firefox will download it instead.`),
          () => { this.bypass.delete(url); notify("DMS² couldn't take this download", `${e.message}. Firefox couldn't download it either.`); });
    }
    if (closeBlankTab && tabId >= 0) {
      const tab = await browser.tabs.get(tabId).catch(() => null);
      if (tab && (tab.url === "about:blank" || tab.url === url)) browser.tabs.remove(tabId).catch(() => {});
    }
  },

  // A magnet link clicked in a page (content/magnet.js caught the click).
  // tab: the page it was clicked in, to give the link back to the browser; none for Firefox's protocol handler (ui/handler.js), where giving it back would open that handler again.
  async takeMagnet(url, tab, priv) {
    if (typeof url !== "string" || !/^magnet:/i.test(url)) return; // a content script's word: never a javascript: or file: URL for tabs.update
    let reply;
    try {
      reply = await Engine.call("add", { url, checkDup: true, ask: true, ...(priv && { private: true }) });
    } catch (e) {
      notify("DMS² couldn't take this magnet link", tab ? `${e.message}. The browser will handle it instead.` : e.message);
      if (tab) browser.tabs.update(tab.id, { url }).catch(() => {});
      return;
    }
    if (reply?.skipped) return notify("DMS² didn't add this download", reply.skipped);
    await this.showPopup(priv, !!(browser.action && reply?.ask));
  },

  // An ftp:// or ftps:// link clicked in a page: Firefox can't open it, the engine can.
  async takeFtp(url, priv) {
    if (typeof url !== "string" || !/^ftps?:/i.test(url)) return;
    let reply;
    try {
      reply = await Engine.call("add", { url, checkDup: true, ask: true, ...(priv && { private: true }) });
    } catch (e) {
      return notify("DMS² couldn't take this FTP link", e.message);
    }
    if (reply?.skipped) return notify("DMS² didn't add this download", reply.skipped);
    await this.showPopup(priv, !!(browser.action && reply?.ask));
  },

  // Several browser downloads may be taken together. Open once for the batch.
  showPopup(incognito, question = false) {
    if (Engine.settings?.showCapturePopup === false) return;
    if (this.openingPopup) return this.openingPopup;
    if (!question && Date.now() - this.lastPopupAt < 500) return;
    this.lastPopupAt = Date.now();
    this.openingPopup = openDownloadsPopup(incognito)
      .catch(() => {
        if (question) notify("DMS² has a question", "Open DMS² from the browser toolbar to answer it.");
      })
      .finally(() => { this.openingPopup = null; });
    return this.openingPopup;
  },

  // The pages of a download from a private window stay in memory (the resolver's Back button needs them): nothing of them is written to the profile.
  rememberPages(id, pages, isPrivate) {
    this.pagesById[id] = pages;
    if (isPrivate) this.privateIds.add(id);
    const ids = Object.keys(this.pagesById);
    for (const old of ids.slice(0, Math.max(0, ids.length - 50))) {
      delete this.pagesById[old];
      this.privateIds.delete(old);
    }
    browser.storage.local.set({ pagesById: Object.fromEntries(Object.entries(this.pagesById).filter(([k]) => !this.privateIds.has(k))) });
  },
};
