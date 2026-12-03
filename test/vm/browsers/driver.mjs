// Drives one running browser for run.ps1, one command per call (node 22+, no dependencies).
//   node driver.mjs <chromium|firefox> <port> open <url>
//   node driver.mjs <chromium|firefox> <port> click <css selector>      a click in the page the last `open` made
//   node driver.mjs <chromium|firefox> <port> bg <javascript expression> evaluated in the extension's background (prints JSON)
//   node driver.mjs firefox <port> install <extension folder>           BiDi webExtension.install, prints the extension id
// Chromium: CDP over the debugging port's websockets. Firefox: WebDriver BiDi at ws://127.0.0.1:<port>/session.
// The driver disconnects after each command so a Chromium service worker can go to sleep between calls.
const [kind, port, cmd, ...rest] = process.argv.slice(2);
const arg = rest.join(" ");
const base = `http://127.0.0.1:${port}`;

function connect(url) {
  const ws = new WebSocket(url);
  let id = 0;
  const pending = new Map();
  ws.onclose = () => { for (const p of pending.values()) p.reject(new Error("the browser closed the socket")); pending.clear(); };
  ws.onmessage = (e) => {
    const m = JSON.parse(e.data);
    const p = pending.get(m.id);
    if (!p) return;
    pending.delete(m.id);
    m.error ? p.reject(new Error(typeof m.error === "string" ? `${m.error}: ${m.message}` : m.error.message)) : p.resolve(m.result);
  };
  return new Promise((resolve, reject) => {
    ws.onerror = () => reject(new Error(`cannot connect to ${url}`));
    ws.onopen = () => resolve({
      send: (method, params = {}) => new Promise((res, rej) => { const i = ++id; pending.set(i, { resolve: res, reject: rej }); ws.send(JSON.stringify({ id: i, method, params })); }),
      close: () => ws.close(),
    });
  });
}

async function chromium() {
  const targets = await (await fetch(`${base}/json/list`)).json();
  // Not chrome://intro (a fresh profile's sign-in page) or an extension page.
  const page = () => targets.filter((t) => t.type === "page" && (process.env.DMS_PAGE_URL ? t.url === process.env.DMS_PAGE_URL : /^(https?|data|file):/.test(t.url))).at(-1);
  if (cmd === "load") {
    // Chrome and Edge 137+ ignore --load-extension: load over the browser's own CDP socket (browser started with --enable-unsafe-extension-debugging).
    const c = await connect((await (await fetch(`${base}/json/version`)).json()).webSocketDebuggerUrl);
    const r = await c.send("Extensions.loadUnpacked", { path: arg });
    c.close();
    return r.id;
  }
  if (cmd === "open") {
    await fetch(`${base}/json/new?${encodeURI(arg)}`, { method: "PUT" });
    return null;
  }
  if (cmd === "click") {
    const c = await connect(page().webSocketDebuggerUrl);
    const r = await c.send("Runtime.evaluate", { expression: `document.querySelector(${JSON.stringify(arg)}).click(), true`, userGesture: true });
    c.close();
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.text + " " + (r.exceptionDetails.exception?.description || ""));
    return true;
  }
  if (cmd === "bg") {
    // The MV3 service worker, or an MV2 background page. A sleeping worker is not in the list until something wakes it: poke the extension's page.
    // Not the browser's own component extensions (Web Store, Edge, Google): ours is background/sw.js.
    const ext = () => targets.find((t) => (t.type === "service_worker" || t.type === "background_page") && /^chrome-extension:\/\/[a-p]{32}\/background\/sw\.js$/.test(t.url));
    const t = ext();
    if (!t) throw new Error("no extension background target: the extension is not loaded, or its worker is asleep (open its popup, or retry)");
    const c = await connect(t.webSocketDebuggerUrl);
    const r = await c.send("Runtime.evaluate", { expression: arg, awaitPromise: true, returnByValue: true });
    c.close();
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.text + " " + (r.exceptionDetails.exception?.description || ""));
    return r.result.value;
  }
  throw new Error(`unknown command ${cmd}`);
}

async function firefox() {
  const c = await connect(`ws://127.0.0.1:${port}/session`);
  try {
    // Firefox allows one session at a time and frees it a moment after the last client left: retry.
    for (let i = 0; ; i++) {
      try { await c.send("session.new", { capabilities: {} }); break; } catch (e) { if (i >= 10) throw e; await new Promise((r) => setTimeout(r, 1000)); }
    }
    const ctx = async () => (await c.send("browsingContext.getTree", {})).contexts.at(-1).context;
    const run = async (context, expression) => {
      const r = await c.send("script.evaluate", { expression, target: { context }, awaitPromise: true, userActivation: true, resultOwnership: "none" });
      if (r.type === "exception") throw new Error(r.exceptionDetails.text);
      return r.result.value;
    };
    if (cmd === "install") {
      const r = await c.send("webExtension.install", { extensionData: { type: "path", path: arg } });
      return r.extension;
    }
    if (cmd === "open") {
      await c.send("browsingContext.navigate", { context: await ctx(), url: arg, wait: "complete" });
      return null;
    }
    if (cmd === "click") return run(await ctx(), `document.querySelector(${JSON.stringify(arg)}).click(), true`);
    if (cmd === "bg") {
      // BiDi has no handle on an extension's background page: go through an extension page (needs its moz-extension uuid in DMS_FF_UUID)
      // and the background window's own eval, which sees the script-scope `Engine` and `Capture`.
      const uuid = process.env.DMS_FF_UUID;
      if (!uuid) throw new Error("set DMS_FF_UUID to the extension's internal UUID (about:debugging)");
      // In a tab of its own, closed after: the test page's tab stays where it was for the next click.
      const { context } = await c.send("browsingContext.create", { type: "tab", background: true });
      try {
        await c.send("browsingContext.navigate", { context, url: `moz-extension://${uuid}/ui/settings.html`, wait: "complete" });
        return await run(context, `browser.runtime.getBackgroundPage().then((w) => w.eval(${JSON.stringify(arg)}))`);
      } finally {
        await c.send("browsingContext.close", { context }).catch(() => {});
      }
    }
    throw new Error(`unknown command ${cmd}`);
  } finally {
    await c.send("session.end", {}).catch(() => {}); // closing the socket alone leaves the session: the next call would get "Maximum number of active sessions"
    c.close();
  }
}

try {
  const v = await (kind === "firefox" ? firefox() : chromium());
  console.log(JSON.stringify(v ?? null));
  process.exit(0);
} catch (e) {
  console.error(e.message);
  process.exit(1);
}
