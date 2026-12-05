import assert from "node:assert/strict";
import test from "node:test";
import { operationsFinancialCards } from "../src/operationsFinancialDisplay.ts";

const sales = {
  day: "2026-12-05",
  amount_usd: "128.50",
  included_orders: 8,
  paid_orders: 10,
  review_orders: 2,
  scope_available: true,
  truncated: false,
  expected_profit_cny: "52.30",
  profit_orders: 3,
  billing_estimated_profit_cny: "76.80",
  billing_estimated_orders: 4,
};

test("sales, confirmed profit and billing estimates remain separate", () => {
  const [revenue, confirmed, estimated] = operationsFinancialCards(sales, "2026-12-05");
  assert.deepEqual([revenue.value, confirmed.value, estimated.value],
    ["USD 128.50", "¥52.30", "¥76.80"]);
  assert.equal(revenue.detail, "已纳入 8/10 笔已付款订单 · 销售额待核实 2");
  assert.match(confirmed.detail, /Seller Center · 3\/10 笔已付款订单/);
  assert.match(estimated.detail, /自动账单估算 · 4\/10 笔已付款订单/);
});

test("missing, stale, incomplete and truncated scopes never display fabricated zeroes", () => {
  for (const [input, day] of [
    [undefined, "2026-12-05"],
    [sales, "2026-12-06"],
    [{ ...sales, scope_available: false }, "2026-12-05"],
    [{ ...sales, truncated: true }, "2026-12-05"],
  ]) {
    const cards = operationsFinancialCards(input, day);
    assert.equal(cards.length, 3);
    assert.ok(cards.every(card => card.value === "—" && card.detail === "暂无可用数据"));
  }
});

test("a genuine zero is preserved while absent profit sources stay unavailable", () => {
  const [revenue, confirmed, estimated] = operationsFinancialCards({
    ...sales,
    amount_usd: "0.00",
    expected_profit_cny: null,
    profit_orders: 0,
    billing_estimated_profit_cny: null,
    billing_estimated_orders: 0,
  }, "2026-12-05");
  assert.equal(revenue.value, "USD 0.00");
  assert.equal(confirmed.value, "—");
  assert.equal(confirmed.detail, "Seller Center · 0/10 笔已付款订单");
  assert.equal(estimated.value, "—");
  assert.equal(estimated.detail, "自动账单估算 · 0/10 笔已付款订单");
});

test("missing order counts remain unknown rather than becoming zero", () => {
  const [confirmed, estimated] = operationsFinancialCards({
    ...sales,
    profit_orders: null,
    billing_estimated_orders: undefined,
  }, "2026-12-05").slice(1);
  assert.equal(confirmed.detail, "Seller Center · 待统计");
  assert.equal(estimated.detail, "自动账单估算 · 待统计");
});

test("sales coverage omits the review suffix when no paid orders need review", () => {
  const [revenue] = operationsFinancialCards({ ...sales, review_orders: 0 }, "2026-12-05");
  assert.equal(revenue.detail, "已纳入 8/10 笔已付款订单");
});
