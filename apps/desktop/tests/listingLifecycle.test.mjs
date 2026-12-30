import assert from "node:assert/strict";
import test from "node:test";
import { listingLifecycle } from "../src/listingLifecycle.ts";

test("platform status stays independent of stock and local operations", () => {
  for (const empty of [[], null, undefined, ["  "], [{}]]) {
    assert.deepEqual(listingLifecycle("active", empty, "MLB"), { label: "在售", active: true });
  }
  assert.equal(listingLifecycle("active", [], "CBT").label, "已启用");
  assert.equal(listingLifecycle(undefined, undefined, "MLB").label, "状态未返回");
  assert.equal(listingLifecycle("platform_future_state", null, "MLB").label, "未知状态");
});

test("show only localized, distinct listing reasons beside the status", () => {
  assert.equal(listingLifecycle("paused", ["out_of_stock"], "MLB").label, "已暂停 · 库存不足");
  assert.equal(listingLifecycle("under_review", ["waiting_for_patch"], "MLB").label, "审核中 · 待修改商品信息");
  assert.equal(listingLifecycle("active", ["warning", {}, "warning", "new_reason", "other"], "MLB").label,
    "在售 · 平台警告 · 原因待确认");
});
