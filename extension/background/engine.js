"use strict";

// Connection to the native engine through the dms-host native-messaging shim.
const TOO_LONG = "The downloads list is too long for Firefox to show, so this one is out of date. Clear finished downloads in the DMS² window (its tray icon).";
const Engine = {
  port: null,
  connected: false,
  lastError: "",
  notInstalled: false, // the browser found no native host: the engine was never installed
  version: "",         // the engine's, from hello
  settings: null,
  state: null,
  autostart: false,
  rpc: rpcClient((m) => Engine.port.postMessage(m), (f, ms) => setTimeout(f, ms)),
  join: chunkJoiner(),
  listeners: new Map(),
  retryDelay: 2000,
  retryCap: 30000,     // 3 s while the welcome page waits for the engine (fast)
  quit: false,         // the user quit the engine from its tray: only wait for it to be started
  canWait: false,      // the native host supports waiting without starting an engine
  waiting: false,

  // start connects again after the user quit the engine, which starts it.
  start() {
    if (this.port && !this.quit) return;
    if (this.port) {
      const port = this.port;
      this.port = null;
      port.disconnect(); // replace the wait-only port with one that can start the engine
      this.rpc.drop("starting engine");
    }
    clearTimeout(this.retryTimer); // a retry already pending would open a second port
    this.quit = false;
    this.retryDelay = 2000;
    this.connect();
  },

  // fast(true) retries within seconds, for as long as the welcome page is open.
  fast(on) {
    this.retryCap = on ? 3000 : 30000;
    if (!on || this.port || this.quit) return;
    clearTimeout(this.retryTimer);
    this.retryDelay = Math.min(this.retryDelay, this.retryCap);
    this.retryTimer = setTimeout(() => this.connect(), 1000);
  },

  retry() {
    if (this.quit && !this.canWait) return; // older native hosts always start the engine
    this.retryTimer = setTimeout(() => this.connect(), this.retryDelay);
    this.retryDelay = Math.min(this.retryDelay * 2, this.retryCap);
  },

  connect() {
    if (this.port || (this.quit && !this.canWait)) return;
    let port;
    try {
      port = browser.runtime.connectNative("downloadmanagersquared");
    } catch (e) {
      this.setConnected(false, this.quit ? "" : e.message);
      this.retry();
      return;
    }
    this.port = port;
    this.waiting = this.quit;
    this.join = chunkJoiner(); // the new host numbers its lines from 1 again
    const lost = (msg) => {
      if (this.port !== port) return;
      this.port = null;
      this.waiting = false;
      this.rpc.drop("engine disconnected");
      this.notInstalled = /no such native application/i.test(msg);
      this.setConnected(false, this.quit ? "" : msg || this.lastError || "engine disconnected");
      this.retry();
    };
    const hello = async () => {
      try {
        // The grant is read first: hello says whether this browser can resolve, which depends on it.
        await Perms.ready;
        if (this.port !== port) return;
        const h = await this.sayHello();
        if (this.port !== port) return;
        this.settings = h.settings;
        this.state = h.state;
        this.autostart = h.autostart;
        this.version = h.version || "";
        this.notInstalled = false;
        this.quit = false;
        this.retryDelay = 2000;
        this.setConnected(true, "");
      } catch (e) {
        // No answer to hello leaves the port open but useless. Our disconnect fires no onDisconnect.
        if (this.port === port) { port.disconnect(); lost(e.message); }
      }
    };
    port.onMessage.addListener((msg) => {
      if (this.port !== port) return;
      if (msg?.event === "engineReady" && this.waiting) {
        this.waiting = false;
        hello();
      } else {
        this.onMessage(msg);
      }
    });
    port.onDisconnect.addListener((p) => lost((p.error && p.error.message) || ""));
    if (this.waiting) port.postMessage({ waitForEngine: true });
    else hello();
  },

  // A resolve needs a proxied hidden window with its own container: only some browsers can, and only while Per-IP links is on.
  sayHello() {
    return this.call("hello", { userAgent: navigator.userAgent, version: browser.runtime.getManifest().version, resolves: Resolver.canResolve() });
  },

  onMessage(msg) {
    if (!msg || typeof msg !== "object" || Array.isArray(msg)) return; // a line the host cut wrongly
    if (msg.chunk !== undefined) { // a line over 1 MB, cut by dms-host
      msg = this.join(msg);
      if (!msg) return;
    }
    if (msg.event) {
      if (msg.event === "nativeHost") {
        this.canWait = msg.data?.waitForEngine === true;
        return;
      }
      if (msg.event === "engineUnavailable") {
        this.lastError = "engine could not start: " + msg.data;
        return;
      }
      if (msg.event === "tooLong") {
        // dms-host dropped a message Firefox wouldn't take (over 1 MB): in
        // practice the state, with thousands of downloads listed.
        if (this.connected && this.lastError !== TOO_LONG) this.setConnected(true, TOO_LONG);
        return;
      }
      if (msg.event === "quit") this.quit = true;
      if (msg.event === "state") {
        this.state = msg.data;
        if (this.lastError === TOO_LONG) this.lastError = "";
      }
      if (msg.event === "settings") this.settings = msg.data;
      this.emit(msg.event, msg.data);
      return;
    }
    this.rpc.answer(msg);
  },

  call(method, params) {
    if (!this.port || this.waiting) return Promise.reject(new Error("engine not connected"));
    return this.rpc.call(method, params);
  },

  // Returns a function that removes the listener.
  on(event, fn) {
    if (!this.listeners.has(event)) this.listeners.set(event, new Set());
    this.listeners.get(event).add(fn);
    return () => this.listeners.get(event).delete(fn);
  },

  emit(event, data) {
    for (const fn of this.listeners.get(event) || []) {
      try { fn(data); } catch (e) { console.error(e); }
    }
  },

  setConnected(connected, error) {
    this.connected = connected;
    this.lastError = error;
    this.emit("connection", { connected, error });
  },
};
