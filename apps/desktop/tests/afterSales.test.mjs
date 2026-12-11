import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { readThenRefreshAfterSales } from "../src/afterSalesConversation.ts";

const page = readFileSync(new URL("../src/AfterSalesPage.tsx", import.meta.url), "utf8");
const api = readFileSync(new URL("../src/stores.ts", import.meta.url), "utf8");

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
  assert.match(page, /不含索赔沟通记录/);
  assert.match(page, /error && items\.length === 0[\s\S]*重试读取/);
  assert.match(page, /item\.time_kind === "updated"/);
  assert.match(page, /item\.claim_evidence !== "verified"/);
  assert.match(page, /if \(item\.seller_mandatory\)/);
  assert.match(page, /item\.due_kind === "resource"/);
  assert.match(page, /平台资源中已确认的卖家强制动作与期限仍会保留/);
  assert.match(page, /未收到事件时，空列表不代表平台没有买家消息/);
  assert.match(page, /item\.evidence_current && item\.claim_evidence === "verified"/);
  assert.match(page, /不提供回复、发消息或处理索赔等平台写入操作/);
  assert.doesNotMatch(page, /mark_as_read|sendMessage|replyToQuestion|resolveClaim/);
});

test("local GET and refresh POST remain separately scoped", () => {
  assert.match(api, /\/api\/v1\/stores\/after-sales/);
  assert.match(api, /"GET"/);
  assert.match(api, /query\.set\("pack_id", options\.conversation\.packId\)/);
  assert.match(api, /query\.set\("seller_id", options\.conversation\.sellerId\)/);
  assert.match(page, /查看本单消息/);
  assert.match(page, /仅已保存记录，不是完整平台会话/);
  assert.match(api, /\/api\/v1\/stores\/after-sales\/refresh", "POST"/);
});


test("open presents local records before background refresh and then reads fresh data", async () => {
  const events = [];
  let reads = 0;
  await readThenRefreshAfterSales({
    isConversation: true, signal: new AbortController().signal,
    read: async () => (++reads === 1 ? { can_refresh: true, items: ["cached"] } : { items: ["cached", "new"] }),
    present: (page) => events.push(page.items.join(",")),
    syncing: () => events.push("syncing"),
    refresh: async () => { events.push("fetch"); },
    complete: () => events.push("complete"),
    refreshFailed: () => assert.fail("unexpected refresh failure"),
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
    refresh: async () => { controller.abort(); },
    complete: () => assert.fail("stale completion"),
    refreshFailed: () => assert.fail("stale error"),
  });
  assert.equal(reads, 1);
});
