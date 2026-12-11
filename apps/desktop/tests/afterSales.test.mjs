import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const page = readFileSync(new URL("../src/AfterSalesPage.tsx", import.meta.url), "utf8");
const api = readFileSync(new URL("../src/stores.ts", import.meta.url), "utf8");

test("after-sales page uses local read-only projections and explains empty data honestly", () => {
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
  assert.match(page, /该主题当前未启用或尚未收到事件/);
  assert.match(page, /item\.evidence_current && item\.claim_evidence === "verified"/);
  assert.match(page, /不提供回复、发消息或处理索赔等平台写入操作/);
  assert.doesNotMatch(page, /mark_as_read|sendMessage|replyToQuestion|resolveClaim/);
});

test("after-sales client only issues GET projection reads", () => {
  assert.match(api, /\/api\/v1\/stores\/after-sales/);
  assert.match(api, /"GET"/);
  assert.match(api, /query\.set\("pack_id", options\.conversation\.packId\)/);
  assert.match(api, /query\.set\("seller_id", options\.conversation\.sellerId\)/);
  assert.match(page, /查看本单消息/);
  assert.match(page, /仅已保存记录，不是完整平台会话/);
  assert.doesNotMatch(api, /\/api\/v1\/stores\/after-sales[^\n]*"POST"/);
});
