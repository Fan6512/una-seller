import assert from "node:assert/strict";
import test from "node:test";
import { marketplaceScopeLabel, logisticLabel } from "../src/marketplaceLabels.ts";

test("published and order scopes use the same localized site and logistics labels", () => {
  assert.equal(marketplaceScopeLabel("MLB", "remote"), "巴西 · 自发货");
  assert.equal(marketplaceScopeLabel("MLM", "fulfillment"), "墨西哥 · 海外仓");
  assert.equal(marketplaceScopeLabel("MLA", "fulfilment"), "阿根廷 · 海外仓");
});

test("unknown logistics values remain visible rather than being guessed", () => {
  assert.equal(logisticLabel("future_mode"), "future_mode");
  assert.equal(marketplaceScopeLabel("MCO", "future_mode"), "哥伦比亚 · future_mode");
  assert.equal(marketplaceScopeLabel("XYZ", ""), "XYZ · —");
});
