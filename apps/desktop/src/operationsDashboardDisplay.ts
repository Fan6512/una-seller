// Monetary values are authoritative decimal strings from the backend. Only
// chart geometry (not financial results) uses floating point.
export type DashboardMetrics = {
  order_count: number | null;
  sales_usd: string | null; sales_orders: number; review_orders: number;
  quantity: number | null; quantity_orders: number;
  expected_profit_usd: string | null; profit_orders: number;
  manual_expected_orders: number; billing_expected_orders: number;
  profit_margin_percent: string | null; margin_orders: number; margin_sales_usd: string | null;
  settlement_profit_usd: null; settlement_available: false;
  refunded_orders: number; cancelled_orders: number; other_orders: number;
};
export type DashboardTrend = {day:string; sales_usd:string|null; expected_profit_usd:string|null; sales_orders:number; profit_orders:number};
export type DashboardRank = {id:string; label:string; sales_usd:string|null; order_count:number; sales_orders:number};
export type DashboardProduct = {
  id:string; product_id:string; store_id:string; site:string; logistic_type:string;
  label:string; quantity?:number|null; sales_usd?:string|null; expected_profit_usd?:string|null; profit_orders?:number;
};

export const dashboardRanges = [1, 7, 30, 90] as const;
export type DashboardDays = typeof dashboardRanges[number];

export function dashboardMoney(value: string | null | undefined): string {
  if (typeof value !== "string" || !/^-?\d+(?:\.\d{1,8})?$/.test(value)) return "—";
  const [whole, fraction = ""] = value.replace(/^-/, "").split(".");
  return (value.startsWith("-") ? "−" : "") + "$" + whole.replace(/\B(?=(\d{3})+(?!\d))/g, ",") + "." + fraction.padEnd(2, "0");
}

export function dashboardCount(value: number | null | undefined): string {
  return value == null || !Number.isSafeInteger(value) || value < 0 ? "—" : value.toLocaleString("zh-CN");
}

export function dashboardRatio(value: string | null | undefined): string {
  return typeof value === "string" && /^-?\d+(?:\.\d+)?$/.test(value) ? value + "%" : "—";
}

export function dashboardNumeric(value: string | null | undefined): number | null {
  if (typeof value !== "string" || !/^-?\d+(?:\.\d+)?$/.test(value)) return null;
  const number = Number(value);
  return Number.isFinite(number) ? number : null;
}

export function dashboardCards(metrics: DashboardMetrics | undefined, available: boolean, truncated: boolean) {
  const unavailable = truncated ? "超过有界汇总上限，请缩小筛选" : !available ? "当前范围尚无可用摘要" : "";
  const m = unavailable ? undefined : metrics;
  const orders = dashboardCount(m?.order_count);
  const coverage = (count: number | undefined) => "已核实 " + dashboardCount(count) + "/" + orders + " 笔";
  const estimateSources = m ? "人工预计 " + m.manual_expected_orders + " · 账单估算 " + m.billing_expected_orders : "尚无核算数据";
  return [
    { label: "销售额（USD）", value: dashboardMoney(m?.sales_usd), detail: unavailable || coverage(m?.sales_orders) },
    { label: "有效订单", value: orders, detail: unavailable || "本地已付款订单" },
    { label: "商品销量", value: dashboardCount(m?.quantity), detail: unavailable || coverage(m?.quantity_orders) },
    { label: "预计利润（USD）", value: dashboardMoney(m?.expected_profit_usd), detail: unavailable || coverage(m?.profit_orders), note: estimateSources },
    { label: "预计利润率", value: dashboardRatio(m?.profit_margin_percent), detail: unavailable || "同一有效订单集 " + dashboardCount(m?.margin_orders) + " 笔" },
    { label: "实际结算利润（USD）", value: "待核实", detail: "尚未取得订单级结算凭据，缺失不计为零" },
  ];
}

// Keep missing days as gaps. A zero is an observed number, not an absent datum.
export function dashboardTrendGeometry(rows: DashboardTrend[], width = 720, height = 180) {
  const values = rows.flatMap(row => [dashboardNumeric(row.sales_usd), dashboardNumeric(row.expected_profit_usd)]).filter((n): n is number => n !== null);
  if (!values.length) return null;
  const min = Math.min(0, ...values), max = Math.max(0, ...values);
  const span = max - min || 1;
  const x = (index: number) => rows.length === 1 ? width / 2 : index / (rows.length - 1) * width;
  const y = (value: number) => height - (value - min) / span * height;
  const series = (key: "sales_usd" | "expected_profit_usd") => {
    const segments: {x:number;y:number;value:number}[][] = [];
    let last: typeof segments[number] | undefined;
    for (const [index, row] of rows.entries()) {
      const value = dashboardNumeric(row[key]);
      if (value === null) { last = undefined; continue; }
      if (!last) { last = []; segments.push(last); }
      last.push({x:x(index),y:y(value),value});
    }
    return segments;
  };
  return {min, max, zero:y(0), sales:series("sales_usd"), profit:series("expected_profit_usd")};
}
