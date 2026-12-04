"use strict";

// The browser.* seams the background scripts share. The pure rules they use
// are in lib/.

// What the browser has granted, kept in step for the rest: the permission-heavy features (the Settings
// switches, lib/permissions.js) start and stop as it changes. The user can also revoke in the browser's add-on page.
const Perms = {
  granted: { permissions: [], origins: [] },
  watchers: [],
  ready: null,
  confirmed: false,

  // The initial guess lets Chromium register listeners when its worker wakes and keeps the container fence early.
  // Capture waits for the read: the webRequest API also exists without webRequestBlocking.
  init() {
    this.granted = {
      permissions: [...(browser.cookies ? ["cookies"] : []), ...(browser.webRequest ? ["webRequest", "webRequestBlocking"] : []), ...(browser.proxy ? ["proxy", "tabs", "webNavigation"] : []), ...(browser.scripting ? ["scripting"] : [])],
      origins: browser.webRequest || browser.scripting ? ["<all_urls>"] : [],
    };
    this.ready = this.refresh();
    browser.permissions.onAdded.addListener(() => this.refresh());
    browser.permissions.onRemoved.addListener(({ permissions = [], origins = [] }) => {
      this.granted = {
        permissions: this.granted.permissions.filter((p) => !permissions.includes(p)),
        origins: this.granted.origins.filter((o) => !origins.includes(o)),
      };
      return this.refresh();
    });
  },

  async refresh() {
    const read = this.read = browser.permissions.getAll();
    try {
      const granted = await read;
      if (this.read !== read) return;
      this.granted = granted;
      this.confirmed = true;
    } catch (e) { /* keep what was known */ }
    for (const f of this.watchers) {
      try { f(); } catch (e) { console.error(e); }
    }
  },

  // Cookies and the pages' headers need the permission and host access: Logged-in downloads.
  cookies() { return this.has("cookies") && this.allUrls(); },
  has(...names) { return names.every((n) => this.granted.permissions.includes(n)); },
  allUrls() { return this.granted.origins.includes("<all_urls>"); },
  // f runs now, and at every change.
  watch(f) {
    this.watchers.push(f);
    try { f(); } catch (e) { console.error(e); }
  },
};

// Adds a listener while it is wanted, removes it when not.
function toggle(ev, f, want, ...args) {
  if (want && !ev.hasListener(f)) ev.addListener(f, ...args);
  else if (!want && ev.hasListener(f)) ev.removeListener(f);
}

// Early takeover needs the confirmed blocking grant. Chromium MV3 uses downloads.onCreated.
const canBlock = () => Perms.confirmed && browser.runtime.getManifest().manifest_version === 2 && Perms.has("webRequest", "webRequestBlocking") && Perms.allUrls();

// Whether url is a string that is an http: or https: address (any case, as a browser reads it).
function webPage(url) {
  try { return typeof url === "string" && /^https?:$/.test(new URL(url).protocol); } catch (e) { return false; }
}

// For a promise nobody waits on: its failure is logged, not an unhandled rejection.
const quiet = (p) => Promise.resolve(p).catch((e) => console.error(e));

// Cancels a browser download and removes it from the list.
async function discardDownload(id) {
  try {
    await browser.downloads.cancel(id);
    await browser.downloads.erase({ id });
  } catch (e) { /* already gone */ }
}

// The Cookie header the browser sent with each request still being looked
// at, by requestId: the last one across redirects. Filled from onSendHeaders;
// take() hands it over once the response has been handled. The same listener
// hands Capture the Referer, so a document load's request headers are read once.
const SentCookies = {
  byRequest: new Map(),

  // Only while Sites you're logged in to is on.
  init() {
    Perms.watch(() => this.sync());
  },

  sync() {
    const want = Perms.cookies() && Perms.has("webRequest");
    const filter = { urls: ["<all_urls>"], types: ["main_frame", "sub_frame"] };
    if (want && !this.onSend) this.make();
    if (!want) this.byRequest.clear();
    if (!browser.webRequest) return; // revoked: the browser took the listeners with the API
    toggle(browser.webRequest.onSendHeaders, this.onSend, want, filter, ["requestHeaders", ...(browser.webRequest.OnSendHeadersOptions?.EXTRA_HEADERS ? ["extraHeaders"] : [])]); // Chromium hides Referer and Cookie without extraHeaders
    toggle(browser.webRequest.onErrorOccurred, this.onError, want, filter);
  },

  make() {
    this.onSend = (d) => {
      if (!Perms.cookies()) return;
      let cookie, referer;
      for (const x of d.requestHeaders || []) {
        const n = x.name.toLowerCase();
        if (n === "cookie") cookie = x.value;
        else if (n === "referer") referer = x.value;
      }
      if (cookie !== undefined && canBlock()) {
        this.byRequest.set(d.requestId, cookie);
        if (this.byRequest.size > 300) this.byRequest.delete(this.byRequest.keys().next().value); // a request that never ends (nobody takes its cookie) is dropped in turn
      } else this.byRequest.delete(d.requestId);
      if (d.type === "main_frame") Capture.noteReferer(d, referer);
    };
    this.onError = (d) => this.byRequest.delete(d.requestId);
  },

  // The header sent for a request whose response is handled now, or undefined.
  take(requestId) {
    const v = this.byRequest.get(requestId);
    this.byRequest.delete(requestId);
    return v;
  },
};

// copyCookies puts the cookies store `from` would send to url (the landing
// page: its host and parent domains, no other site) into store `to`, so a
// resolve's container starts logged in where the user is. First-party
// isolation keys and partitions are kept. Nothing is copied back. Returns
// how many were copied.
async function copyCookies(url, from, to) {
  if (!Perms.cookies()) return 0;
  if (from === "firefox-private") return 0; // a private window's login stays in it
  let cookies = [];
  try {
    cookies = await browser.cookies.getAll({ url, storeId: from, firstPartyDomain: null, partitionKey: {} });
  } catch (e) {
    try { cookies = await browser.cookies.getAll({ url, storeId: from }); } catch (e2) { return 0; }
  }
  // In parallel: one round trip, not one per cookie.
  const done = await Promise.all(cookies.map(async (c) => {
    const host = c.domain.replace(/^\./, "");
    const set = {
      url: `${c.secure ? "https" : "http"}://${host}${c.path || "/"}`,
      name: c.name, value: c.value, path: c.path, secure: c.secure, httpOnly: c.httpOnly, storeId: to,
    };
    if (!c.hostOnly) set.domain = c.domain;
    if (!c.session && c.expirationDate) set.expirationDate = c.expirationDate;
    if (c.sameSite) set.sameSite = c.sameSite;
    if (c.firstPartyDomain) set.firstPartyDomain = c.firstPartyDomain;
    if (c.partitionKey) set.partitionKey = c.partitionKey;
    try {
      await browser.cookies.set(set);
      return 1;
    } catch (e) { return 0; /* one the container refuses: the page may ask to log in */ }
  }));
  return done.reduce((a, b) => a + b, 0);
}

// Fallback where no request passed by (context menu, browser downloads): the
// cookies this container holds for the URL, first-party filtered.
// A cookie as the DevTools protocol sets it in the engine's own browser: a
// host-only one by its address, so it isn't widened to the domain's subdomains.
function cdpCookie(c) {
  const host = c.domain.replace(/^\./, "");
  const out = { name: c.name, value: c.value, path: c.path || "/", secure: !!c.secure, httpOnly: !!c.httpOnly };
  if (c.expirationDate) out.expires = c.expirationDate;
  if (c.hostOnly) out.url = `${c.secure ? "https" : "http"}://${host}${c.path || "/"}`;
  else out.domain = c.domain;
  return out;
}

async function cookieHeader(url, storeId) {
  if (!Perms.cookies()) return "";
  let cookies = [];
  // Chromium rejects an undefined storeId key and firstPartyDomain; only a browser with containers has the latter.
  const q = { url, ...(storeId !== undefined && { storeId }) };
  try {
    cookies = await browser.cookies.getAll(browser.contextualIdentities ? { url, storeId, firstPartyDomain: null } : q);
  } catch (e) {
    try { cookies = await browser.cookies.getAll(q); } catch (e2) { /* none */ }
  }
  return cookieHeaderFor(cookies, hostOf(url));
}

// One line, no bidi controls, clipped: the message may carry an engine error or a file name.
const oneLine = (s, max) => String(s === undefined || s === null ? "" : s).replace(/[\u200E\u200F\u202A-\u202E\u2066-\u2069]/g, "").replace(/\s+/g, " ").trim().slice(0, max);

function notify(title, message) {
  browser.notifications.create({
    type: "basic",
    iconUrl: browser.runtime.getURL("icons/icon.svg"),
    title: oneLine(title, 100),
    message: oneLine(message, 300),
  });
}
