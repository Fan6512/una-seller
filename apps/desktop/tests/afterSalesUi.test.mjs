import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { existsSync } from "node:fs";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { basename, delimiter, join } from "node:path";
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
  direction: i % 2 || i === 0 ? "incoming" : "outgoing", can_reply: i === 0, body: "模拟消息 " + i,
}));
const saved = messages.slice(2);
const scenario = location.hash.slice(1);
let refreshSignal;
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
    if (scenario === "leave" && search === "?kind=message&limit=50") {
      calls.push("list");
      return Response.json({ items: [saved[0]] });
    }
    const query = { ...scope, kind: "message", limit: "50" };
    if (searchParams.size === Object.keys(query).length && Object.entries(query).every(([k,v]) => searchParams.get(k) === v)) {
      calls.push("read");
      if (scenario === "retry" && calls.length === 3) return Response.json({}, { status: 503 });
      return Response.json({ can_refresh: scenario !== "local", items: calls.length === 1 ? saved : messages });
    }
  }
  if (method === "POST" && pathname === sales + "/refresh" && !search &&
      init.body === JSON.stringify(scope)) {
    calls.push("refresh");
    refreshSignal = init.signal;
    await refresh.promise;
    return Response.json(scenario === "blocked"
      ? { status: "refreshed", reply_unavailable_reason: "conversation_blocked" }
      : scenario === "partial" ? { status: "refreshed", history_partial: true, history_cursor: "fixture" }
      : { status: "refreshed" });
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
  if (scenario === "local") {
    await expectState(() => showing(saved) && document.body.innerText.includes("仅已保存记录"),
      "read", "local only");
    button("售后消息").click();
    await new Promise(resolve => setTimeout(resolve, 50));
    await expectState(() => showing(saved) && button("返回消息列表") && !button("补更多历史") &&
      !button("重试更新"), "read", "active tab keeps local conversation");
    return;
  }
  await expectState(() => showing(saved) && document.body.innerText.includes("正在从美客多补齐"),
    "read,refresh", "local results during refresh");
  if (scenario === "leave") {
    button("返回消息列表").click();
    const back = () => showing([saved[0]]) && button("查看本单消息") && !button("返回消息列表");
    await expectState(() => back() && refreshSignal.aborted, "read,refresh,list", "return cancels refresh");
    refresh.resolve();
    await new Promise(resolve => setTimeout(resolve, 50));
    await expectState(() => back() && !document.body.innerText.includes("已从美客多更新"),
      "read,refresh,list", "late refresh cannot replace list");
    return;
  }
  refresh.resolve();
  if (scenario === "blocked" || scenario === "partial") {
    const note = scenario === "blocked" ? "美客多已限制此会话回复" : "暂不提供回复";
    await expectState(() => showing(messages) && document.body.innerText.includes(note) &&
      !button("回复") && !document.querySelector('[aria-label="回复编辑"]'),
      "read,refresh,read", "readable messages without unsafe reply entry");
    return;
  }
  if (scenario === "success") {
    await expectState(() => showing(messages) && document.body.innerText.includes("已从美客多更新") &&
      !button("重试读取本地消息"), "read,refresh,read", "successful readback");
    return;
  }
  await expectState(() => showing(saved) && document.body.innerText.includes("仍显示上次记录") &&
    button("重试读取本地消息"), "read,refresh,read", "failed readback");
  button("重试读取本地消息").click();
  await expectState(() => showing(messages) && document.body.innerText.includes("已从美客多更新") &&
    !button("重试读取本地消息"), "read,refresh,read,read", "read-only retry");
}
run().then(() => { document.body.dataset.result = scenario; }).catch(error => { document.body.innerText = error.stack; });
`;

test("CS-02 conversation page", async (t) => {
  const chrome = process.env.CHROME_BIN ?? (process.platform === "win32"
    ? "C:/Program Files/Google/Chrome/Application/chrome.exe" : "google-chrome");
  const candidates = basename(chrome) === chrome
    ? (process.env.PATH ?? "").split(delimiter).map(dir => join(dir, chrome))
    : [chrome];
  if (!candidates.some(existsSync)) {
    const reason = "Chrome 未找到，请安装 Chrome 或设置 CHROME_BIN 指向可执行文件";
    if (process.env.CI) assert.fail(reason);
    return t.skip("NOT_RUN: " + reason);
  }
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
    for (const [scenario, label] of Object.entries({
      blocked: "blocked conversation is readable without a reply entry",
      partial: "partial conversation hides reply and keeps history available",
      retry: "failed readback keeps saved messages and retries only the GET",
      success: "successful refresh reads back new messages once",
      local: "disabled refresh and active tab preserve local conversation",
      leave: "returning to list cancels refresh and ignores late success",
    })) {
      await t.test(label, async () => {
        const { stdout, stderr } = await promisify(execFile)(chrome, [
          "--headless", ...(process.platform === "linux" ? ["--no-sandbox"] : []), "--disable-background-networking", "--user-data-dir=" + profile,
          "--enable-logging=stderr", "--dump-dom", "--virtual-time-budget=10000",
          "http://127.0.0.1:" + server.httpServer.address().port + "/conversation#" + scenario,
        ], { timeout: 30000 });
        assert.ok(stdout.includes('data-result="' + scenario + '"'), stdout.slice(stdout.indexOf("<body"), stdout.indexOf("<body")+600) + stderr.slice(-1200));
      });
    }
  } finally {
    await server.close();
    await rm(profile, { recursive: true, force: true, maxRetries: 5 });
  }
});
