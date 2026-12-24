import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { promisify } from "node:util";
import { createServer } from "vite";
import { requireChrome } from "./chromeExecutable.mjs";

const fixture = String.raw`
import React from "react";
import { createRoot } from "react-dom/client";
import AfterSalesPage from "/src/AfterSalesPage.tsx";
import { rotateFixtureSession } from "./auth";

const scope = { store_id: "store-a", site_id: "MLM", seller_id: "345", pack_id: "67890" };
const messages = Array.from({ length: 16 }, (_, i) => ({
  store_id: scope.store_id, site_id: scope.site_id, seller_id: scope.seller_id,
  related_id: scope.pack_id, kind: "message", resource_id: String(100 + i),
  direction: i % 2 || i === 0 ? "incoming" : "outgoing", can_reply: i === 0, body: "模拟消息 " + i,
}));
const saved = messages.slice(2);
const scenario = location.hash.slice(1);
const explicit = scenario.startsWith("open-");
let refreshSignal;
const calls = [];
const unexpected = [];
const refresh = Promise.withResolvers();
const sendReply = Promise.withResolvers();
let proofReads = 0;
let claim902Sends = 0;
const claimItem = id => ({...scope, kind:"claim", resource_id:id, status:"opened", stage:"claim", claim_type:"mediations", reason_code:"PNR9502", checked_at:"2026-12-24T00:00:00Z", claim_evidence:"verified", can_read_claim:id!=="903", can_claim_actions:id!=="903"});
const api = "/api/v1/stores";
const sales = api + "/after-sales";
window.fetch = async (input, init) => {
  const { pathname, search, searchParams } = new URL(input);
  const method = init.method;
  if (method === "GET" && pathname === api && !search) return Response.json({ items: [] });
  if (method === "GET" && pathname === sales) {
    if (scenario === "claim-dialog" && search === "?kind=claim&limit=50") return Response.json({items:["901","902","903"].map(claimItem)});
    if (!calls.length && search === "?kind=claim&limit=50") return Response.json({ items: scenario === "claim-labels" ? [
      { ...scope, kind:"claim", resource_id:"901", status:"closed", stage:"claim", claim_type:"mediations", reason_code:"PDD9949", claim_evidence:"unknown" },
      { ...scope, kind:"claim", resource_id:"902", status:"opened", stage:"dispute", claim_type:"cancel_sale", reason_code:"PNR9502", claim_evidence:"unknown" },
      { ...scope, kind:"claim", resource_id:"903", status:"opened", stage:"claim", claim_type:"returns", reason_code:"PNR1234", claim_evidence:"unknown" },
      { ...scope, kind:"claim", resource_id:"904", status:"closed", stage:"claim", claim_type:"cancel_purchase", reason_code:"CS1234", claim_evidence:"unknown" },
      { ...scope, kind:"claim", resource_id:"905", status:"closed", stage:"claim", claim_type:"unknown", reason_code:"PDD-invalid", claim_evidence:"unknown" },
      { ...scope, kind:"claim", resource_id:"906", status:"closed", stage:"claim", claim_type:"unknown", reason_code:"XYZ1234", claim_evidence:"unknown" },
    ] : [] });
    if (!calls.length && search === "?kind=message&limit=50") return Response.json({ items: [saved[0]] });
    if (scenario === "claim-labels" && !calls.length && search === "?kind=question&limit=50") return Response.json({ items: [
      { ...scope, kind: "question", resource_id: "907", body: "模拟问答", can_reply: true },
    ] });
    if (scenario === "leave" && search === "?kind=message&limit=50") {
      calls.push("list");
      return Response.json({ items: [saved[0]] });
    }
    const query = { ...scope, kind: "message", limit: "50" };
    if (searchParams.size === Object.keys(query).length && Object.entries(query).every(([k,v]) => searchParams.get(k) === v)) {
      calls.push("read");
      if (scenario === "retry" && calls.length === 3) return Response.json({}, { status: 503 });
      return Response.json({ can_refresh: !explicit && scenario !== "local", can_open: explicit, items: calls.length === 1 ? saved : messages });
    }
  }
  if (scenario === "claim-dialog" && method === "POST" && pathname === sales + "/claim-messages") {
    const target = JSON.parse(init.body);
    if (!["901","902"].includes(target.resource_id) || target.store_id !== scope.store_id || target.seller_id !== scope.seller_id || target.site_id !== scope.site_id) throw Error("claim scope changed");
    calls.push("claim:" + target.resource_id);
    let revision = target.resource_id === "901" ? "1".repeat(64) : "2".repeat(64);
    let receipt = {};
    if (target.draft) {
      const digest = Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode("草稿乙"))), b=>b.toString(16).padStart(2,"0")).join("");
      if (target.resource_id !== "902" || target.draft.content_hash !== digest || target.draft.revision !== (claim902Sends === 1 ? "2".repeat(64) : "3".repeat(64))) throw Error("wrong receipt evidence");
      proofReads++;
      revision = "3".repeat(64);
      receipt = proofReads === 1 ? {reply_state:"rejected"} : proofReads === 2 ? {reply_state:"rejected",draft_receipt_state:"rejected"} : {reply_state:"accepted",draft_receipt_state:"accepted",can_reply:false};
    }
    return Response.json({revision,seller_role:"respondent", receiver_role:"complainant", can_reply:true, messages:[{sender_role:"complainant",receiver_role:"respondent",date_created:"2026-12-24T00:00:00Z",message:"模拟索赔消息",translated_message:""}],...receipt});
  }
  if (scenario === "claim-dialog" && method === "POST" && pathname === sales + "/reply") {
    const target = JSON.parse(init.body);
    if (target.receiver_role !== "complainant" || target.confirmed !== true) throw Error("wrong claim reply");
    if (target.resource_id === "902" && target.text === "草稿乙") {
      claim902Sends++;
      calls.push("unknown-send");
      return Response.json({error:"after_sales_unknown"},{status:503});
    }
    if (target.resource_id !== "901" || target.text !== "草稿甲") throw Error("wrong claim reply");
    calls.push("send");
    await sendReply.promise;
    return Response.json({status:"accepted"});
  }
  if (explicit && method === "POST" && pathname === sales + "/open" && !search &&
      init.body === JSON.stringify({ ...scope, confirmed_platform_read: true })) {
    calls.push("open");
    if (calls.length === 2) {
      return Response.json({ error: scenario === "open-preflight" ? "after_sales_open_not_dispatched" : "after_sales_open_unknown" },
        { status: 429, headers: { "Retry-After": "1" } });
    }
    if (scenario !== "open-preflight") throw Error("unknown outcome automatically resent");
    return Response.json({ status: "refreshed" });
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
  const expected = sequence ? sequence.split(",") : [];
  for (let i = 0; i < 150; i++) {
    // The previous DOM can already satisfy check while the clicked action
    // awaits WebCrypto. Require the complete expected request sequence too.
    if (unexpected.length || calls.some((value, index) => value !== expected[index])) break;
    if (check() && calls.length === expected.length) return;
    await new Promise(resolve => setTimeout(resolve, 10));
  }
  throw Error([step, calls, unexpected, document.body.innerText].join(" | "));
}
async function run() {
  let root = createRoot(document.querySelector("main"));
  root.render(React.createElement(AfterSalesPage));
  await expectState(() => button("售后消息"), "", "tabs");
  if (scenario === "claim-dialog") {
    const details = () => [...document.querySelectorAll(".after-sales-record button")].filter(el=>el.innerText==="查看详情");
    const dialog = () => document.querySelector("dialog[open]");
    const field = () => dialog()?.querySelector("textarea");
    const write = value => {
      const input = field();
      Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,"value").set.call(input,value);
      input.dispatchEvent(new Event("input",{bubbles:true}));
    };
    const escape = () => dialog().dispatchEvent(new Event("cancel",{cancelable:true}));
    await expectState(() => details().length===3, "", "claim rows");
    details()[2].click();
    await expectState(() => dialog() && document.body.innerText.includes("当前未开放索赔对话读取") && !button("读取平台对话（可能标为已读）"), "", "closed gates display explanation with zero provider reads");
    button("关闭详情").click();
    await expectState(() => !dialog(), "", "close gated modal");
    details()[0].click();
    await expectState(() => dialog() && button("读取平台对话（可能标为已读）"), "", "open claim is local only");
    button("读取平台对话（可能标为已读）").click();
    await expectState(() => dialog() && button("回复"), "claim:901", "explicit read");
    button("回复").click();
    await expectState(() => !!field(), "claim:901", "edit");
    write("草稿甲");
    field().dispatchEvent(new CompositionEvent("compositionstart",{bubbles:true}));
    await new Promise(resolve=>setTimeout(resolve,20));
    escape();
    await expectState(() => dialog() && field()?.value==="草稿甲", "claim:901", "IME cancel must not close");
    field().dispatchEvent(new CompositionEvent("compositionend",{bubbles:true}));
    await new Promise(resolve=>setTimeout(resolve,20));
    escape();
    await expectState(() => !dialog(), "claim:901", "ESC closes and preserves draft");
    details()[1].click();
    await expectState(() => dialog() && button("读取平台对话（可能标为已读）"), "claim:901", "other claim stays local");
    button("读取平台对话（可能标为已读）").click();
    await expectState(() => button("回复"), "claim:901,claim:902", "read other claim");
    button("回复").click();
    await expectState(() => field()?.value==="", "claim:901,claim:902", "draft isolated by claim/participants");
    write("草稿乙");
    button("关闭详情").click();
    await expectState(() => !dialog(), "claim:901,claim:902", "button closes preserving second draft");
    details()[0].click();
    await expectState(() => button("继续编辑回复"), "claim:901,claim:902", "cached explicit conversation reopens without platform read");
    button("继续编辑回复").click();
    await expectState(() => field()?.value==="草稿甲", "claim:901,claim:902", "first draft restored");
    button("核对回复").click();
    await expectState(() => button("确认发送至美客多"), "claim:901,claim:902", "confirm");
    button("确认发送至美客多").click();
    await expectState(() => calls.at(-1)==="send" && dialog().querySelector("button:disabled"), "claim:901,claim:902,send", "send started");
    escape();
    await expectState(() => !!dialog(), "claim:901,claim:902,send", "busy cannot close");
    sendReply.resolve();
    await expectState(() => button("关闭详情") && document.body.innerText.includes("已收到美客多索赔发送回执"), "claim:901,claim:902,send", "receipt observed");
    button("关闭详情").click();
    await expectState(() => !dialog(), "claim:901,claim:902,send", "close accepted");
    details()[1].click(); await expectState(() => button("继续编辑回复"), "claim:901,claim:902,send", "other draft retained");
    button("继续编辑回复").click(); await expectState(() => field()?.value==="草稿乙", "claim:901,claim:902,send", "success cleared only corresponding draft");
    button("核对回复").click(); await expectState(() => button("确认发送至美客多"), "claim:901,claim:902,send", "confirm second");
    button("确认发送至美客多").click();
    await expectState(() => button("关闭详情") && dialog().innerText.includes("草稿乙") && dialog().innerText.includes("勿重复发送"), "claim:901,claim:902,send,unknown-send", "unknown preserves and blocks");
    button("关闭详情").click(); await expectState(() => !dialog(), "claim:901,claim:902,send,unknown-send", "close unknown second");
    details()[1].click(); await expectState(() => dialog() && dialog().innerText.includes("草稿乙") && !button("回复") && !button("继续编辑回复"), "claim:901,claim:902,send,unknown-send", "reopen cannot resend unknown");
    button("更新平台对话（可能标为已读）").click();
    await expectState(() => button("更新平台对话（可能标为已读）") && dialog().innerText.includes("草稿乙") && !button("继续编辑回复"), "claim:901,claim:902,send,unknown-send,claim:902", "different rejected receipt cannot rearm draft");
    button("更新平台对话（可能标为已读）").click();
    await expectState(() => button("继续编辑回复"), "claim:901,claim:902,send,unknown-send,claim:902,claim:902", "matching rejected receipt permits manual edit");
    button("继续编辑回复").click(); await expectState(() => field()?.value==="草稿乙", "claim:901,claim:902,send,unknown-send,claim:902,claim:902", "matching rejection preserves draft");
    button("核对回复").click(); await expectState(() => button("确认发送至美客多"), "claim:901,claim:902,send,unknown-send,claim:902,claim:902", "retry requires manual confirmation");
    button("确认发送至美客多").click(); await expectState(() => button("关闭详情") && dialog().innerText.includes("草稿乙"), "claim:901,claim:902,send,unknown-send,claim:902,claim:902,unknown-send", "second unknown");
    button("更新平台对话（可能标为已读）").click();
    await expectState(() => button("更新平台对话（可能标为已读）") && !dialog().innerText.includes("草稿乙") && !button("继续编辑回复"), "claim:901,claim:902,send,unknown-send,claim:902,claim:902,unknown-send,claim:902", "matching accepted receipt clears draft");
    button("关闭详情").click(); await expectState(() => !dialog(), "claim:901,claim:902,send,unknown-send,claim:902,claim:902,unknown-send,claim:902", "close confirmed");
    root.unmount(); rotateFixtureSession();
    root=createRoot(document.querySelector("main")); root.render(React.createElement(AfterSalesPage));
    await expectState(() => details().length===3, "claim:901,claim:902,send,unknown-send,claim:902,claim:902,unknown-send,claim:902", "new login");
    details()[1].click(); await expectState(() => button("读取平台对话（可能标为已读）"), "claim:901,claim:902,send,unknown-send,claim:902,claim:902,unknown-send,claim:902", "new login clears cached conversation");
    button("读取平台对话（可能标为已读）").click(); await expectState(() => button("回复"), "claim:901,claim:902,send,unknown-send,claim:902,claim:902,unknown-send,claim:902,claim:902", "new login no old draft");
    button("回复").click(); await expectState(() => field()?.value==="", "claim:901,claim:902,send,unknown-send,claim:902,claim:902,unknown-send,claim:902,claim:902", "no cross-login draft");
    return;
  }
  if (scenario === "claim-labels") {
    const rows = () => [...document.querySelectorAll(".after-sales-record")];
    const labels = row => [...row.querySelectorAll(".after-sales-claim-meta > span")].map(el =>
      el.classList.contains("una-tooltip-anchor") ? el.querySelector("span[aria-describedby]").textContent : el.textContent
    );
    await expectState(() => rows().length === 6, "", "claims list");
    const [unknown, known, pnr, cs, malformed, unclassified] = rows();
    if (!["状态：已关闭","阶段：买卖双方协商","类型：买卖双方索赔","原因：商品错误或有缺陷（具体原因待核实）","责任证据：证据待核实"].every(text => labels(unknown).includes(text))) throw Error("unknown claim translation");
    if (!["阶段：平台介入调解","类型：卖家取消交易","原因：卖家未回复"].every(text => labels(known).includes(text))) throw Error("verified claim translation");
    if (!["类型：退货","原因：商品未收到（具体原因待核实）"].every(text => labels(pnr).includes(text))) throw Error("PNR and returns category");
    if (!labels(cs).includes("原因：取消购买（具体原因待核实）")) throw Error("CS category");
    if (![malformed, unclassified].every(row => labels(row).includes("原因：待核实"))) throw Error("unverified category guessed");
    const diagnostic = (row, expected) => {
      // Count actual sequential focus targets, not all tooltip anchors.
      const anchors = [...row.querySelectorAll(".una-tooltip-anchor > [aria-describedby]")];
      const tabStops = anchors.filter(el => el.tabIndex >= 0);
      if (tabStops.length !== 1) throw Error("expected exactly one diagnostic tab stop per record");
      const target = tabStops[0];
      if (!target.closest(".after-sales-record-scope")) throw Error("diagnostic focus not in record identity");
      const tip = document.getElementById(target.getAttribute("aria-describedby"));
      if (!tip?.classList.contains("una-visually-hidden") || tip.textContent !== expected) throw Error("combined diagnostics missing");
      if (anchors.some(el => el.textContent.includes("345"))) throw Error("seller id exposed by default");
      target.focus();
      if (document.activeElement !== target) throw Error("combined diagnostic cannot receive keyboard focus");
      target.blur();
    };
    for (const [index, [stage, type, reason]] of [
      ["claim", "mediations", "PDD9949"], ["dispute", "cancel_sale", "PNR9502"],
      ["claim", "returns", "PNR1234"], ["claim", "cancel_purchase", "CS1234"],
      ["claim", "unknown", "PDD-invalid"], ["claim", "unknown", "XYZ1234"],
    ].entries()) diagnostic(rows()[index], "子账号：345 · 阶段原码：" + stage + " · 类型原码：" + type + " · 原因原码：" + reason);
    if (![...unknown.querySelectorAll("[role=tooltip]")].some(el => el.classList.contains("una-visually-hidden") && el.textContent === "平台原码：PDD9949")) throw Error("field hover lost unknown reason code");
    button("售后消息").click();
    await expectState(() => rows().length === 1 && button("查看本单消息"), "", "message list");
    diagnostic(rows()[0], "子账号：345");
    button("售前问答").click();
    await expectState(() => rows().length === 1 && button("回复"), "", "question list");
    diagnostic(rows()[0], "子账号：345");
    button("回复").click();
    await expectState(() => document.querySelector('[aria-label="回复编辑"]'), "", "reply editor opens locally");
    diagnostic(rows()[0], "子账号：345");
    if (document.querySelector('[aria-label="回复编辑"] .una-tooltip-anchor')) throw Error("duplicate diagnosis in reply editor");
    await expectState(() => rows().length === 1, "", "diagnostics cause zero platform dispatch");
    return;
  }
  button("售后消息").click();
  await expectState(() => button("查看本单消息"), "", "list");
  button("查看本单消息").click();
  if (explicit) {
    const label = "读取美客多会话（可能标为已读）";
    const retryLabel = "重试读取美客多会话（可能标为已读）";
    await expectState(() => showing(saved) && button(label), "read", "explicit navigation must remain local");
    button(label).click();
    if (scenario === "open-preflight") {
      await expectState(() => showing(saved) && document.body.innerText.includes("未向美客多发起会话读取") &&
        button(retryLabel), "read,open", "confirmed local admission failure permits manual retry");
      await new Promise(resolve => setTimeout(resolve, 50));
      await expectState(() => showing(saved) && button(retryLabel), "read,open", "no automatic safe retry");
      button(retryLabel).click();
      await expectState(() => showing(messages) && document.body.innerText.includes("已从美客多更新"),
        "read,open,open,read", "explicit retry reads once");
    } else {
      await expectState(() => showing(saved) && document.body.innerText.includes("平台可能已将消息标为已读") &&
        !button(retryLabel) && !button(label) && !button("重试更新"), "read,open", "same HTTP 429 with unknown dispatch is not safe to retry");
      await new Promise(resolve => setTimeout(resolve, 50));
      await expectState(() => showing(saved) && !button(retryLabel) && !button(label), "read,open", "unknown does not resend");
    }
    return;
  }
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
  const chrome = requireChrome();
  if (!chrome) return t.skip("NOT_RUN: Chrome 未找到，请安装 Chrome 或设置 CHROME_BIN 指向可执行文件");
  t.diagnostic("Chrome executable: " + chrome);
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
          let session = new AbortController();
          export const authLifetime = () => session.signal;
          export const rotateFixtureSession = () => { session.abort(); session = new AbortController(); };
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
      "claim-labels": "known claim fields localized and unknown reason/seller code hidden in diagnostics",
      "claim-dialog": "native claim modal explicit reads, Escape/IME, exact draft retention, one send and login isolation",
      blocked: "blocked conversation is readable without a reply entry",
      partial: "partial conversation hides reply and keeps history available",
      retry: "failed readback keeps saved messages and retries only the GET",
      success: "successful refresh reads back new messages once",
      local: "disabled refresh and active tab preserve local conversation",
      "open-preflight": "explicit open pre-dispatch refusal permits only a manual retry",
      "open-unknown": "explicit open unknown result never offers or performs a safe retry",
      leave: "returning to list cancels refresh and ignores late success",
    })) {
      await t.test(label, async () => {
        const { stdout, stderr } = await promisify(execFile)(chrome, [
          "--headless", ...(process.platform === "linux" ? ["--no-sandbox"] : []), "--disable-background-networking", "--user-data-dir=" + profile,
          "--enable-logging=stderr", "--dump-dom", "--virtual-time-budget=10000",
          "http://127.0.0.1:" + server.httpServer.address().port + "/conversation#" + scenario,
        ], { timeout: 30000 }).catch(error => {
          throw new Error("Chrome process failed (" + scenario + "): " + error.message, { cause: error });
        });
        assert.ok(stdout.includes('data-result="' + scenario + '"'), stdout.slice(stdout.indexOf("<body"), stdout.indexOf("<body")+600) + stderr.slice(-1200));
      });
    }
  } finally {
    await server.close();
    await rm(profile, { recursive: true, force: true, maxRetries: 5 });
  }
});

const claimFixture = String.raw`
import React from "react";
import { createRoot } from "react-dom/client";
import { ClaimActions } from "/src/ClaimActions.tsx";

const scenario = location.hash.slice(1);
const item = { store_id: "store-claim", site_id: "MLM", seller_id: "345", resource_id: "900", kind: "claim", can_claim_actions: scenario !== "disabled" };
const scope = { store_id: item.store_id, site_id: item.site_id, seller_id: item.seller_id, resource_id: item.resource_id };
const key = "una.claim-action.v1:" + JSON.stringify([item.store_id, item.site_id, item.seller_id, item.resource_id]);
localStorage.clear();
const root = createRoot(document.querySelector("main"));
const options = {
  claim_status: "opened", stage: "claim", claim_type: "PDD", reason_code: "PDD9000",
  allowed_actions: ["allow_partial_refund", "refund"], can_refund: true, can_partial_refund: true,
  can_open_dispute: false, currency_id: "USD", available_offers: [{ percentage: "50.125", amount: "10.10125" }],
};
let receipt, intent, allowConfirm = false, failRead = false, confirmCount = 0;
const calls = [];
const unexpected = [];
const postBarrier = Promise.withResolvers();
const oldRead = Promise.withResolvers();
window.confirm = message => {
  confirmCount++;
  if (!message.includes("50.125%") || !message.includes("10.10125 USD")) unexpected.push("confirmation differs");
  return allowConfirm;
};
window.fetch = async (input, init) => {
  const path = new URL(input).pathname;
  const body = JSON.parse(init.body);
  if (init.method !== "POST") throw Error("unexpected method");
  if (body.resource_id !== item.resource_id && !(scenario === "scope" && body.resource_id === "901")) throw Error("wrong target");
  if (path.endsWith("/claim-actions/options")) {
    calls.push("options:" + body.resource_id);
    if (scenario === "scope" && body.resource_id === "900") {
      await oldRead.promise;
      return Response.json(options);
    }
    if (failRead) return Response.json({ error: "after_sales_incomplete" }, { status: 503 });
    if (receipt) return Response.json({ ...options, claim_status: receipt.state === "accepted" ? "closed" : "opened", can_refund: false, can_partial_refund: false, operation: receipt });
    return Response.json(options);
  }
  if (path.endsWith("/claim-actions/recover")) {
    calls.push("recover:" + body.resource_id);
    if (body.request_id !== intent.request_id) throw Error("wrong recovery identity");
    if (scenario === "missing") return Response.json({ request_id: body.request_id, sealed: true });
    if (scenario === "mismatch") return Response.json({ request_id: "different", sealed: true });
    if (scenario === "unreachable") return Response.json({ error: "after_sales_incomplete" }, { status: 503 });
    receipt = { ...receipt, state: "accepted" };
    return Response.json({ request_id: body.request_id, sealed: false, operation: receipt });
  }
  if (path.endsWith("/claim-actions")) {
    calls.push("submit:" + body.resource_id);
    intent = body;
    if (body.action !== "partial_refund" || body.percentage !== "50.125" || body.amount !== "10.10125" ||
        body.currency_id !== "USD" || body.confirmed !== true || localStorage.getItem(key) !== body.request_id) {
      unexpected.push("intent was not durably bound before dispatch");
    }
    await postBarrier.promise;
    if (scenario === "drift") return Response.json({ error: "after_sales_claim_action_conflict" }, { status: 409 });
    if (!["missing","mismatch","unreachable"].includes(scenario)) receipt = { request_id: body.request_id, action: body.action, percentage: body.percentage, amount: body.amount, currency_id: body.currency_id, state: "unknown" };
    throw new TypeError("mock connection lost");
  }
  unexpected.push(path);
  throw Error("unexpected request");
};
const button = label => [...document.querySelectorAll("button:enabled")].find(el => el.innerText === label && el.checkVisibility());
const tick = () => new Promise(resolve => setTimeout(resolve, 10));
async function wait(check, label) {
  for (let i = 0; i < 200 && !check(); i++) await tick();
  if (!check() || unexpected.length) throw Error([label, calls, unexpected, document.body.innerText].join(" | "));
}
function expectCalls(sequence) {
  if (calls.join() !== sequence) throw Error("unexpected call sequence " + calls.join() + ", want " + sequence);
}
async function run() {
  root.render(React.createElement(ClaimActions, { item }));
  if (scenario === "disabled") {
    await tick(); await tick(); await tick();
    if (document.querySelector('[aria-label="索赔处理操作"]')) throw Error("default-off panel rendered");
    expectCalls("");
    return;
  }
  await wait(() => button("读取可用操作"), "explicit entry");
  expectCalls("");
  button("读取可用操作").click();
  if (scenario === "scope") {
    await wait(() => calls.length === 1, "old read started");
    root.render(React.createElement(ClaimActions, { item: { ...item, resource_id: "901" } }));
    await wait(() => button("读取可用操作"), "new claim requires explicit read");
    oldRead.resolve();
    await tick(); await tick();
    if (button("全额退款")) throw Error("old permissions leaked into new claim");
    expectCalls("options:900");
    button("读取可用操作").click();
    await wait(() => button("全额退款"), "new permissions");
    expectCalls("options:900,options:901");
    return;
  }
  await wait(() => button("全额退款"), "live options");
  expectCalls("options:900");
  if (scenario === "readfail") {
    failRead = true;
    button("刷新操作权限").click();
    await wait(() => document.querySelector('[role="alert"]') && !button("全额退款"), "stale permissions removed");
    expectCalls("options:900,options:900");
    return;
  }
  const select = document.querySelector('select[aria-label="选择平台允许的部分退款比例和金额"]');
  select.value = "50.125";
  select.dispatchEvent(new Event("change", { bubbles: true }));
  await wait(() => button("部分退款"), "exact offer selected");
  button("部分退款").click();
  await tick();
  if (confirmCount !== 1) throw Error("missing user confirmation");
  expectCalls("options:900");
  allowConfirm = true;
  const submit = button("部分退款");
  submit.click();
  submit.click();
  await wait(() => !!intent, "one dispatch");
  expectCalls("options:900,submit:900");
  postBarrier.resolve();
  if (scenario === "drift") {
    await wait(() => button("全额退款") && !localStorage.getItem(key), "explicit conflict refreshed options");
    expectCalls("options:900,submit:900,options:900");
    if (button("部分退款")) throw Error("old offer selection retained");
    return;
  }
  await wait(() => button("核验平台结果") && !button("全额退款"), "unknown operation fenced");
  expectCalls("options:900,submit:900,options:900");
  if (localStorage.getItem(key) !== intent.request_id) throw Error("ambiguous receipt lost");
  root.render(null);
  await tick();
  root.render(React.createElement(ClaimActions, { item }));
  await wait(() => button("核验平台结果"), "persisted across remount");
  expectCalls("options:900,submit:900,options:900");
  button("核验平台结果").click();
  if (scenario === "missing") {
    await wait(() => document.body.innerText.includes("服务端已封存原请求") && !localStorage.getItem(key) && button("全额退款"), "sealed missing request safely re-arms");
  } else if (scenario === "mismatch" || scenario === "unreachable") {
    await wait(() => button("核验平台结果") && button("刷新操作权限"), "recovery error finished");
    if (localStorage.getItem(key) !== intent.request_id || button("全额退款")) throw Error("ambiguous recovery cleared pending");
  } else {
    await wait(() => document.body.innerText.includes("平台已确认部分退款完成") && !localStorage.getItem(key) && button("刷新操作权限"), "recheck terminal");
  }
  expectCalls("options:900,submit:900,options:900,recover:900,options:900");
}
run().then(() => { document.body.dataset.result = scenario; }).catch(error => { document.body.innerText = error.stack; });
`;

test("CS-05 claim actions browser behavior", async (t) => {
  const chrome = requireChrome();
  if (!chrome) return t.skip("NOT_RUN: Chrome 未找到，请安装 Chrome 或设置 CHROME_BIN 指向可执行文件");
  t.diagnostic("Chrome executable: " + chrome);
  const server = await createServer({
    server: { host: "127.0.0.1", port: 0, hmr: false },
    define: { "import.meta.env.VITE_API_BASE_URL": JSON.stringify("http://127.0.0.1") },
    plugins: [{
      name: "claim-action-fixture", enforce: "pre",
      resolveId(id) {
        if (id === "./auth") return "\0mock-claim-auth";
        if (id === "/claim-actions.js") return "\0claim-actions.js";
      },
      load(id) {
        if (id === "\0claim-actions.js") return claimFixture;
        if (id === "\0mock-claim-auth") return `
          const signal = new AbortController().signal;
          export const authLifetime = () => signal;
          export const getAccessToken = async () => "fixture";
          export const rejectSession = () => { throw Error("unexpected rejection"); };
        `;
      },
      configureServer(server) {
        server.middlewares.use(async (req, res, next) => {
          if (req.url !== "/claim-actions") return next();
          res.setHeader("Content-Type", "text/html; charset=utf-8");
          res.setHeader("Content-Security-Policy", "default-src 'self' 'unsafe-inline' data:; connect-src 'self'");
          res.end(await server.transformIndexHtml(req.url,
            '<!doctype html><html><head></head><body><main></main><script type="module" src="/claim-actions.js"></script></body></html>'));
        });
      },
    }],
  });
  const profile = await mkdtemp(join(tmpdir(), "una-claim-actions-"));
  try {
    await server.listen();
    for (const [scenario, label] of Object.entries({
      disabled: "disabled feature renders nothing and makes zero calls",
      readfail: "explicit load and failed refresh revoke old permissions",
      scope: "late response cannot authorize another claim",
      drift: "amount confirmation, one dispatch and explicit offer conflict",
      unknown: "ambiguous write persists identity across remount and only rechecks",
      missing: "missing receipt clears pending only after durable server seal",
      mismatch: "mismatched recovery keeps pending and prevents writes",
      unreachable: "unreachable recovery keeps pending and prevents writes",
    })) {
      await t.test(label, async () => {
        const { stdout, stderr } = await promisify(execFile)(chrome, [
          "--headless", ...(process.platform === "linux" ? ["--no-sandbox"] : []), "--disable-background-networking", "--user-data-dir=" + profile,
          "--enable-logging=stderr", "--dump-dom", "--virtual-time-budget=10000",
          "http://127.0.0.1:" + server.httpServer.address().port + "/claim-actions#" + scenario,
        ], { timeout: 30000 }).catch(error => {
          throw new Error("Chrome process failed (" + scenario + "): " + error.message, { cause: error });
        });
        assert.ok(stdout.includes('data-result="' + scenario + '"'), stdout.slice(stdout.indexOf("<body"), stdout.indexOf("<body")+1200) + stderr.slice(-1200));
      });
    }
  } finally {
    await server.close();
    await rm(profile, { recursive: true, force: true, maxRetries: 5 });
  }
});
