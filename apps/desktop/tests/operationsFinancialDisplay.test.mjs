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


import { dashboardCards, dashboardMoney, dashboardTrendGeometry, dashboardRanges } from "../src/operationsDashboardDisplay.ts";

const dashboard = {
  order_count: 5, sales_usd: "100.00", sales_orders: 4, review_orders: 1, quantity: 7, quantity_orders: 5,
  expected_profit_usd: "-4.25", profit_orders: 2, manual_expected_orders: 1, billing_expected_orders: 1,
  profit_margin_percent: "-8.5", margin_orders: 1, margin_sales_usd:"50.00",
  settlement_profit_usd:null, settlement_available:false, refunded_orders:1, cancelled_orders:1, other_orders:0,
};
test("dashboard keeps verified sales, profit, comparable margin and settlement distinct", () => {
  const cards = dashboardCards(dashboard, true, false);
  assert.deepEqual(cards.map(x=>x.value), ["$100.00","5","7","−$4.25","-8.5%","待核实"]);
  assert.match(cards[0].detail,/4\/5/);
  assert.match(cards[3].detail,/2\/5/);
  assert.match(cards[3].note,/人工预计 1 · 账单估算 1/);
  assert.match(cards[4].detail,/同一有效订单集 1 笔/);
  assert.match(cards[5].detail,/结算凭据/);
  assert.deepEqual(dashboardRanges,[1,7,30,90]);
});
test("dashboard does not fabricate zero, display truncated amounts, or manufacture settlement", () => {
  const incomplete={...dashboard, sales_usd:null, quantity:null, expected_profit_usd:null, profit_margin_percent:null};
  assert.deepEqual(dashboardCards(incomplete,true,false).map(x=>x.value), ["—","5","—","—","—","待核实"]);
  assert.deepEqual(dashboardCards(dashboard,true,true).map(x=>x.value), ["—","—","—","—","—","待核实"]);
  assert.deepEqual(dashboardCards(dashboard,false,false).map(x=>x.value), ["—","—","—","—","—","待核实"]);
  assert.equal(dashboardMoney("0.00"),"$0.00");
  assert.equal(dashboardMoney("1234567890123456.78"),"$1,234,567,890,123,456.78");
  assert.equal(dashboardMoney(null),"—");
});
test("dashboard chart preserves unknown gaps and negative/confirmed-zero profit", () => {
  const row=(day,sales,profit)=>({day,sales_usd:sales,expected_profit_usd:profit,sales_orders:0,profit_orders:0});
  assert.equal(dashboardTrendGeometry([row("2026-12-23",null,null)]),null);
  const g=dashboardTrendGeometry([row("2026-12-23","20.00","0.00"),row("2026-12-24",null,null),row("2026-12-25","10.00","-5.00")]);
  assert.equal(g.sales.length,2);
  assert.equal(g.profit.length,2);
  assert.equal(g.min,-5);
  assert.equal(g.profit[0][0].value,0);
  assert.equal(g.profit[1][0].value,-5);
});
