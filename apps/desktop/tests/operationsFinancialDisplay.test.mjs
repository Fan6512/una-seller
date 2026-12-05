import assert from "node:assert/strict";
import test from "node:test";
import { operationsFinancialCards } from "../src/operationsFinancialDisplay.ts";

const sales = {
  day: "2026-12-05",
  amount_usd: "128.50",
  included_orders: 8,
  paid_orders: 10,
  review_orders: 2,
  refunded_orders: 1,
  cancelled_orders: 1,
  other_orders: 0,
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
  assert.equal(revenue.detail,
    "已纳入 8/10 笔已付款订单 · 金额待核实 2 · 退款排除 1 · 已取消 1");
  assert.match(confirmed.detail, /Seller Center · 3\/10 笔已付款订单/);
  assert.match(estimated.detail, /自动账单估算 · 4\/10 笔已付款订单/);
});

test("missing, stale, truncated and unavailable scopes explain why values are hidden", () => {
  const cases = [
    [undefined, "2026-12-05", "尚未读取"],
    [sales, "2026-12-06", "数据日期不匹配，等待更新"],
    [{ ...sales, truncated: true }, "2026-12-05", "缓存超过汇总上限，暂不可用"],
    [{ ...sales, scope_available: false }, "2026-12-05", "当前筛选范围不可用"],
  ];
  for (const [input, day, reason] of cases) {
    const cards = operationsFinancialCards(input, day);
    assert.equal(cards.length, 3);
    assert.ok(cards.every(card => card.value === "—" && card.detail === reason));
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

test("sales coverage omits zero-valued review, refund and cancellation suffixes", () => {
  const [revenue] = operationsFinancialCards({
    ...sales, review_orders: 0, refunded_orders: 0, cancelled_orders: 0,
  }, "2026-12-05");
  assert.equal(revenue.detail, "已纳入 8/10 笔已付款订单");
});
