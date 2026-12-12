import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { promisify } from "node:util";
import { createServer } from "vite";

const fixture = String.raw`
import React from "react";
import { createRoot } from "react-dom/client";
import AfterSalesPage from "/src/AfterSalesPage.tsx";

const scope = { store_id: "store-a", site_id: "MLM", seller_id: "345", pack_id: "67890" };
const messages = Array.from({ length: 16 }, (_, i) => ({
  store_id: scope.store_id, site_id: scope.site_id, seller_id: scope.seller_id,
  related_id: scope.pack_id, kind: "message", resource_id: String(100 + i),
  direction: i % 2 ? "incoming" : "outgoing", body: "模拟消息 " + i,
}));
const saved = messages.slice(2);
const calls = [];
const unexpected = [];
const refresh = Promise.withResolvers();
const api = "/api/v1/stores";
const sales = api + "/after-sales";
window.fetch = async (input, init) => {
  const { pathname, search, searchParams } = new URL(input);
  const method = init.method;
  if (method === "GET" && pathname === api && !search) return Response.json({ items: [] });
  if (method === "GET" && pathname === sales) {
    if (!calls.length && search === "?kind=claim&limit=50") return Response.json({ items: [] });
    if (!calls.length && search === "?kind=message&limit=50") return Response.json({ items: [saved[0]] });
    const query = { ...scope, kind: "message", limit: "50" };
    if (searchParams.size === Object.keys(query).length && Object.entries(query).every(([k,v]) => searchParams.get(k) === v)) {
      calls.push("read");
      if (calls.length === 3) return Response.json({}, { status: 503 });
      return Response.json({ can_refresh: true, items: calls.length === 1 ? saved : messages });
    }
  }
  if (method === "POST" && pathname === sales + "/refresh" && !search &&
      init.body === JSON.stringify(scope)) {
    calls.push("refresh");
    await refresh.promise;
    return Response.json({ status: "refreshed" });
  }
  unexpected.push(method + " " + pathname + search);
  throw Error("Unexpected request");
};

const button = label => [...document.querySelectorAll("button:enabled")]
  .find(el => el.innerText === label && el.checkVisibility());
const showing = items => {
  const rows = [...document.querySelectorAll(".after-sales-record-body")];
  return rows.length === items.length && rows.every((row,i) => row.checkVisibility() && row.innerText === items[i].body);
};
async function expectState(check, sequence, step) {
  for (let i = 0; i < 150 && !check(); i++) await new Promise(resolve => setTimeout(resolve, 10));
  if (!check() || calls.join() !== sequence || unexpected.length)
    throw Error([step, calls, unexpected, document.body.innerText].join(" | "));
}
async function run() {
  createRoot(document.querySelector("main")).render(React.createElement(AfterSalesPage));
  await expectState(() => button("售后消息"), "", "tabs");
  button("售后消息").click();
  await expectState(() => button("查看本单消息"), "", "list");
  button("查看本单消息").click();
  await expectState(() => showing(saved) && document.body.innerText.includes("正在从美客多补齐"),
    "read,refresh", "local results during refresh");
  refresh.resolve();
  await expectState(() => showing(saved) && document.body.innerText.includes("仍显示上次记录") &&
    button("重试读取本地消息"), "read,refresh,read", "failed readback");
  button("重试读取本地消息").click();
  await expectState(() => showing(messages) && document.body.innerText.includes("已从美客多更新") &&
    !button("重试读取本地消息"), "read,refresh,read,read", "read-only retry");
  document.body.dataset.result = "passed";
}
run().catch(error => { document.body.innerText = error.stack; });
`;

test("CS-02 preserves saved messages after failed readback and retries only the GET", async () => {
  const server = await createServer({
    server: { host: "127.0.0.1", port: 0, hmr: false },
    define: { "import.meta.env.VITE_API_BASE_URL": JSON.stringify("http://127.0.0.1") },
    plugins: [{
      name: "after-sales-fixture", enforce: "pre",
      resolveId(id) {
        if (id === "./auth") return "\0mock-auth";
        if (id === "/conversation.js") return "\0conversation.js";
      },
      load(id) {
        if (id === "\0conversation.js") return fixture;
        if (id === "\0mock-auth") return `
          const signal = new AbortController().signal;
          export const authLifetime = () => signal;
          export const getAccessToken = async () => "fixture";
          export const rejectSession = () => { throw Error("unexpected rejection"); };
        `;
      },
      configureServer(server) {
        server.middlewares.use(async (req, res, next) => {
          if (req.url !== "/conversation") return next();
          res.setHeader("Content-Type", "text/html; charset=utf-8");
          res.setHeader("Content-Security-Policy", "default-src 'self' 'unsafe-inline' data:; connect-src 'self'");
          res.end(await server.transformIndexHtml(req.url,
            '<!doctype html><html><head></head><body><main></main><script type="module" src="/conversation.js"></script></body></html>'));
        });
      },
    }],
  });
  const profile = await mkdtemp(join(tmpdir(), "una-after-sales-"));
  try {
    await server.listen();
    const chrome = process.env.CHROME_BIN ?? (process.platform === "win32"
      ? "C:/Program Files/Google/Chrome/Application/chrome.exe" : "google-chrome");
    const { stdout, stderr } = await promisify(execFile)(chrome, [
      "--headless", ...(process.platform === "linux" ? ["--no-sandbox"] : []), "--disable-background-networking", "--user-data-dir=" + profile,
      "--enable-logging=stderr", "--dump-dom", "--virtual-time-budget=10000",
      "http://127.0.0.1:" + server.httpServer.address().port + "/conversation",
    ], { timeout: 30000 });
    assert.ok(stdout.includes('data-result="passed"'), stdout.slice(stdout.indexOf("<body"), stdout.indexOf("<body")+600) + stderr.slice(-1200));
  } finally {
    await server.close();
    await rm(profile, { recursive: true, force: true, maxRetries: 5 });
  }
});
