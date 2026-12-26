import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { explicitOpenFailure, readRefreshedAfterSales, readThenRefreshAfterSales, refreshAndReadAfterSales } from "../src/afterSalesConversation.ts";

const page = readFileSync(new URL("../src/AfterSalesPage.tsx", import.meta.url), "utf8");
const api = readFileSync(new URL("../src/stores.ts", import.meta.url), "utf8");
const actions = readFileSync(new URL("../src/ClaimActions.tsx", import.meta.url), "utf8");

test("after-sales page explains cached results without claiming unread state", () => {
  assert.match(page, /listAfterSales\(/);
  assert.match(page, /暂未观测到记录/);
  assert.match(page, /请勿将空列表理解为平台没有待处理事项/);
  assert.match(page, /页面不会自动标记已读/);
  assert.match(page, /setConversation\(null\); setStoreId\(event\.currentTarget\.value\)/);
  assert.match(page, /setConversation\(null\); setSiteId\(event\.currentTarget\.value\)/);
  assert.match(page, /visibleStoreMarkets\(hidden, store\.id, store\.marketplaces\)/);
  assert.match(page, /storeDisplayName\(store\)/);
  assert.match(page, /平台记录的回复/);
  assert.match(page, /item\.direction === "outgoing" \? "卖家发出"/);
  assert.match(page, /仅展示已核实本地记录/);
  assert.match(page, /item.can_read_claim \? <ClaimMessages/);
  assert.match(page, /读取可能改变平台已读状态/);
  assert.match(api, /claim-messages", "POST"/);
  assert.match(page, /error && items\.length === 0[\s\S]*重试读取/);
  assert.match(page, /item\.time_kind === "updated"/);
  assert.match(page, /item\.claim_evidence !== "verified"/);
  assert.match(page, /if \(item\.seller_mandatory\)/);
  assert.match(page, /item\.due_kind === "resource"/);
  assert.match(page, /卖家强制动作期限/);
  assert.match(page, /空列表不代表平台没有待办/);
  assert.match(page, /item\.evidence_current && item\.claim_evidence === "verified"/);
  assert.match(page, /回复、调解和退款操作均需单独核验平台权限/);
  assert.match(page, /ClaimActions item=\{item\}/);
  assert.doesNotMatch(page, /refreshSignal/);
  assert.match(actions, /window\.confirm\(/);
  assert.match(actions, /核验平台结果/);
  assert.match(actions, /买家接受后才会实际退款/);
  assert.match(actions, /禁止重复提交/);
  assert.match(api, /available_offers/);
  assert.match(actions, /request_id: crypto\.randomUUID\(\)/);
  assert.match(page, /item.can_claim_actions \? <ClaimActions/);
  assert.match(api, /\.\.\.intent, confirmed: true/);
  assert.match(api, /claim-actions\/recheck/);
  assert.match(page, /submitted.current \|\| step !== "review"/);
  assert.match(page, /item.kind === "question" && item.can_reply/);
  assert.match(api, /after-sales\/reply", "POST"/);
  assert.match(api, /confirmed: true/);
  assert.doesNotMatch(page, /mark_as_read|sendMessage|replyToQuestion|resolveClaim/);
});

test("question confirmation reports platform observation, never request attribution or re-arm", () => {
  assert.match(page, /已在美客多核实相同答复，无需重发/);
  assert.match(page, /setMessage\(verifiedQuestionReply\)/);
  assert.match(page, /accepted \? \(item.kind === "claim" \? verifiedClaimReply : verifiedQuestionReply\)/);
  assert.match(page, /item.reply_state === "accepted" \? \(item.kind === "claim" \? verifiedClaimReply : verifiedQuestionReply\)/);
  assert.match(page, /thread\?\.can_reply && thread.receiver_role/);
  assert.match(api, /revision: thread\?\.revision, receiver_role: thread\?\.receiver_role/);
  assert.doesNotMatch(page, /平台已接收|replyRetry/);
  assert.doesNotMatch(api, /retry_attempt|replyRetry/);
});

test("local GET and refresh POST remain separately scoped", () => {
  assert.match(api, /\/api\/v1\/stores\/after-sales/);
  assert.match(api, /"GET"/);
  assert.match(api, /query\.set\("pack_id", options\.conversation\.packId\)/);
  assert.match(api, /query\.set\("seller_id", options\.conversation\.sellerId\)/);
  assert.match(page, /查看本单消息/);
  assert.match(page, /item.kind === "message" && packReady && item.can_reply/);
  assert.match(api, /after_sales_translation_pending[^\n]*正在翻译/);
  assert.match(page, /这笔订单有回复待确认，先不要重发[^\n]*美客多卖家中心确认原回复是否已发出/);
  assert.match(page, /当前订单包会话较长[\s\S]*暂不提供回复[\s\S]*美客多卖家中心处理/);
  assert.match(page, /refreshState.kind === "success" && !refreshState.result.history_partial/);
  assert.match(page, /仅已保存记录，不是完整平台会话/);
  assert.match(api, /\/api\/v1\/stores\/after-sales\/refresh", "POST"/);
  assert.match(api, /history_cursor: historyCursor/);
  assert.match(page, /kind: "readback", result: refreshState\.result[\s\S]*重试读取本地消息/);
  assert.match(page, /refreshState\.kind === "success" && refreshState\.result\.history_cursor[\s\S]*补更多历史/);
  assert.match(page, /仍有历史待补/);
});


test("open presents local records before background refresh and then reads fresh data", async () => {
  const events = [];
  let reads = 0;
  await readThenRefreshAfterSales({
    isConversation: true, signal: new AbortController().signal,
    read: async () => (++reads === 1 ? { can_refresh: true, items: ["cached"] } : { items: ["cached", "new"] }),
    present: (page) => events.push(page.items.join(",")),
    syncing: () => events.push("syncing"),
    refresh: async () => { events.push("fetch"); return { status: "refreshed" }; },
    complete: () => events.push("complete"),
    refreshFailed: () => assert.fail("unexpected refresh failure"),
    readbackFailed: () => assert.fail("unexpected readback failure"),
  });
  assert.deepEqual(events, ["cached", "syncing", "fetch", "cached,new", "complete"]);
});

test("provider failure keeps cached content; disabled mode never dispatches", async () => {
  const events = [];
  const options = {
    isConversation: true, signal: new AbortController().signal,
    read: async () => ({ can_refresh: true, items: ["cached"] }),
    present: (page) => events.push(page.items.join(",")),
    syncing: () => events.push("syncing"),
    refresh: async () => { throw new Error("provider"); },
    complete: () => assert.fail("unexpected refresh success"),
    refreshFailed: (e) => events.push(e.message),
    readbackFailed: () => assert.fail("refresh failure mislabeled as readback failure"),
  };
  await readThenRefreshAfterSales(options);
  assert.deepEqual(events, ["cached", "syncing", "provider"]);
  events.length = 0;
  await readThenRefreshAfterSales({ ...options, read: async () => ({ items: ["cached"] }) });
  assert.deepEqual(events, ["cached"]);
});

test("switching conversation discards refresh completion", async () => {
  const controller = new AbortController();
  let reads = 0;
  await readThenRefreshAfterSales({
    isConversation: true, signal: controller.signal,
    read: async () => { reads++; return { can_refresh: true }; },
    present: () => {},
    syncing: () => {},
    refresh: async () => { controller.abort(); return { status: "refreshed" }; },
    complete: () => assert.fail("stale completion"),
    refreshFailed: () => assert.fail("stale refresh error"),
    readbackFailed: () => assert.fail("stale readback error"),
  });
  assert.equal(reads, 1);
});


test("confirmed refresh with failed local GET preserves cache and retries only the GET", async () => {
  const events = [];
  let reads = 0;
  let postCount = 0;
  const result = { status: "refreshed", history_partial: true, history_cursor: "next-history" };
  const options = {
    isConversation: true, signal: new AbortController().signal,
    read: async () => {
      reads++;
      if (reads === 2) throw new Error("Local store temporarily unavailable");
      return { can_refresh: true, items: reads === 1 ? ["cached"] : ["cached", "new"] };
    },
    present: (page) => events.push(page.items.join(",")),
    syncing: () => events.push("syncing"),
    refresh: async () => { postCount++; return result; },
    complete: (info) => events.push(["read back", info]),
    refreshFailed: () => assert.fail("successful POST mislabeled as failed"),
    readbackFailed: (info) => events.push(["readback unavailable", info]),
  };
  await readThenRefreshAfterSales(options);
  assert.deepEqual(events, ["cached", "syncing", ["readback unavailable", result]]);
  await readRefreshedAfterSales(options, result);
  assert.deepEqual(events, ["cached", "syncing", ["readback unavailable", result], "cached,new", ["read back", result]]);
  assert.equal(postCount, 1);
  assert.equal(reads, 3);
});

test("manual history sync stays bounded to one POST and retains the server continuation", async () => {
  const events = [];
  const result = { status: "refreshed", history_partial: true, history_cursor: "further-history" };
  await refreshAndReadAfterSales({
    signal: new AbortController().signal,
    read: async () => { events.push("GET"); return { items: ["previous", "history"] }; },
    present: (page) => events.push(page.items),
    syncing: () => events.push("syncing"),
    refresh: async () => { events.push("POST"); return result; },
    complete: (info) => events.push(info),
    refreshFailed: () => assert.fail("unexpected refresh failure"),
    readbackFailed: () => assert.fail("unexpected readback failure"),
  });
  assert.deepEqual(events, ["syncing", "POST", "GET", ["previous", "history"], result]);
});

test("aborted local readback never publishes or reports a stale failure", async () => {
  const controller = new AbortController();
  await readRefreshedAfterSales({
    signal: controller.signal,
    read: async () => { controller.abort(); throw new Error("canceled"); },
    present: () => assert.fail("stale data"),
    complete: () => assert.fail("stale completion"),
    readbackFailed: () => assert.fail("stale readback error"),
  }, { status: "refreshed" });
});

test("explicit platform-open capability never dispatches on conversation navigation", async () => {
  let localReads = 0;
  await readThenRefreshAfterSales({
    isConversation: true, signal: new AbortController().signal,
    read: async () => { localReads++; return { can_open: true, can_refresh: true }; },
    present: () => {},
    syncing: () => assert.fail("automatic platform read"),
    refresh: async () => assert.fail("automatic platform read"),
    complete: () => assert.fail("unexpected result"),
    refreshFailed: () => assert.fail("unexpected result"),
    readbackFailed: () => assert.fail("unexpected result"),
  });
  assert.equal(localReads, 1);
  assert.match(page, /读取美客多会话（可能标为已读）/);
  assert.match(page, /dispatchedOpen\.current === retry/);
  assert.match(api, /after-sales\/open", "POST"/);
  assert.match(api, /confirmed_platform_read: true/);
});

test("unread hints remain separate from cached message records", () => {
  assert.match(page, /上次观察 .*条未读/);
  assert.match(page, /不代表当前未读状态/);
  assert.match(page, /setUnreadHints\(page.unread_hints \?\? \[\]\)/);
  assert.match(page, /packId: hint.pack_id/);
});

test("explicit open certainty trusts only a known pre-dispatch code or no API dispatch", () => {
  assert.equal(explicitOpenFailure("after_sales_open_not_dispatched").kind, "open_not_dispatched");
  for (const code of ["store_operations_paused","store_messages_paused","store_read_only"]) assert.equal(explicitOpenFailure(code).kind,"open_not_dispatched");
  assert.equal(explicitOpenFailure("", false).kind, "open_not_dispatched");
  for (const code of ["", "after_sales_open_unknown", "after_sales_limited", "after_sales_incomplete"]) {
    assert.equal(explicitOpenFailure(code).kind, "open_unknown");
  }
});

test("explicit click opens at most one exact local conversation; unknown is retained", () => {
  assert.match(page, /function enterConversation/);
  assert.match(page, /kind:"enter_open"/);
  assert.match(page, /page.can_open\) await refreshAndReadAfterSales/);
  assert.match(page, /unknownScopes.has\(scopeKey\)/);
  assert.match(page, /unknownScopes.add\(scopeKey\)/);
  assert.match(page, /open_not_dispatched"\) unknownScopes.delete/);
  assert.match(api, /after-sales\/discover-unread", "POST"/);
  assert.match(api, /after-sales\/resolve-order", "POST"/);
});
test("only confirmed affected evidence labels a list row; translation is explicitly adopted", () => {
  assert.match(page, /evidence\?\.affects_reputation==="affected"/);
  // The former local wall-clock age test was replaced by a server-relative
  // lease. Keep this structural gate aligned with the actual server and UI
  // behavior tests, rather than allowing a new five-minute lease on receipt.
  const server = readFileSync(new URL("../../../backend/internal/httpapi/stores.go", import.meta.url), "utf8");
  assert.match(server, /claimEvidenceValidForMS\(result\.CheckedAt, time\.Now\(\)\)/);
  assert.match(server, /if checked\.IsZero\(\) \|\| checked\.After\(now\) \{\s*return 0\s*\}/);
  assert.match(server, /remaining := 5\*time\.Minute - now\.Sub\(checked\)\s*if remaining <= 0 \{\s*return 0\s*\}\s*return remaining\.Milliseconds\(\)/);
  assert.match(api, /const startMono=performance\.now\(\),startWall=Date\.now\(\);\s*const proof=await storeRequest/);
  assert.match(api, /const ttl=proof\.valid_for_ms;\s*if\(!Number\.isSafeInteger\(ttl\)\|\|ttl<=0\|\|ttl>300000\|\|!Number\.isFinite\(Date\.parse\(proof\.checked_at\)\)\) throw Error/);
  assert.match(api, /const timed=\{\.\.\.proof,expiresMono:startMono\+ttl,expiresWall:startWall\+ttl\};\s*if\(claimEvidenceRemaining\(timed\)<=0\) throw Error/);
  assert.match(api, /return Math\.min\(proof\.expiresMono-performance\.now\(\),proof\.expiresWall-Date\.now\(\)\);/);
  assert.match(page, /if\(!proof\|\|proof\.claim_checked_at!==item\.checked_at\|\|proof\.reason_id!==item\.reason_code\) return undefined;\s*return claimEvidenceRemaining\(proof\)>0 \? proof:undefined;/);
  assert.match(page, /old\.claim_checked_at===proof\.claim_checked_at && old\.reason_id===proof\.reason_id && claimEvidenceRemaining\(old\)>0/);
  assert.match(page, /checked_at:old\.checked_at,\s*expiresMono:Math\.min\(old\.expiresMono,proof\.expiresMono\),\s*expiresWall:Math\.min\(old\.expiresWall,proof\.expiresWall\)/);
  assert.match(page, /currentText.current===source/);
  assert.match(page, /采用译文到回复草稿/);
  assert.match(api, /confirmed_provider:true/);
});
