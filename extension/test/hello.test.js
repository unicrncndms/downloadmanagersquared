"use strict";

// background/engine.js: the hello says whether this browser can run a resolve right now (Resolver.canResolve, which
// follows the grant: test/permissions-background.test.js), and is sent once the grant is read.

const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { rpcClient } = require("../lib/rpc.js");
const { chunkJoiner } = require("../lib/chunks.js");

async function helloOf(canResolve) {
  const sent = [];
  const ev = () => ({ addListener() {} });
  const port = { postMessage: (m) => sent.push(m), onMessage: ev(), onDisconnect: ev(), disconnect() {} };
  const browser = { runtime: { connectNative: () => port, getManifest: () => ({ version: "1" }) } };
  const ctx = vm.createContext({
    browser, rpcClient, chunkJoiner, navigator: { userAgent: "UA" }, setTimeout() {}, clearTimeout() {}, Promise,
    Perms: { ready: Promise.resolve() }, Resolver: { canResolve: () => canResolve },
  });
  vm.runInContext(fs.readFileSync(path.join(__dirname, "../background/engine.js"), "utf8") + "\nEngine.connect();", ctx);
  await new Promise((r) => setImmediate(r));
  return sent.find((m) => m.method === "hello").params;
}

test("hello says resolves as the resolver can", async () => {
  assert.equal((await helloOf(true)).resolves, true);
  assert.equal((await helloOf(false)).resolves, false);
});
