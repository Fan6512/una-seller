export type OperationsFinancialSales = {
  day: string;
  amount_usd: string | null;
  included_orders: number;
  paid_orders: number;
  review_orders: number;
  refunded_orders?: number;
  cancelled_orders?: number;
  other_orders?: number;
  scope_available: boolean;
  truncated: boolean;
  expected_profit_cny?: string | null;
  profit_orders?: number | null;
  billing_estimated_profit_cny?: string | null;
  billing_estimated_orders?: number | null;
};

export type OperationsFinancialMetric = {
  id: "sales" | "confirmed-profit" | "billing-estimate";
  label: string;
  value: string;
  detail: string;
};

function unavailableReason(sales: OperationsFinancialSales | undefined, day: string): string {
  if (!sales) return "尚未读取";
  if (sales.day !== day) return "数据日期不匹配，等待更新";
  if (sales.truncated) return "缓存超过汇总上限，暂不可用";
  if (!sales.scope_available) return "当前筛选范围不可用";
  return "暂无可用数据";
}

function salesCoverage(sales: OperationsFinancialSales): string {
  const parts = [
    "已纳入 " + sales.included_orders + "/" + sales.paid_orders + " 笔已付款订单",
  ];
  if (sales.review_orders > 0) parts.push("金额待核实 " + sales.review_orders);
  if ((sales.refunded_orders ?? 0) > 0) parts.push("退款排除 " + sales.refunded_orders);
  if ((sales.cancelled_orders ?? 0) > 0) parts.push("已取消 " + sales.cancelled_orders);
  if ((sales.other_orders ?? 0) > 0) parts.push("其他订单 " + sales.other_orders);
  return parts.join(" · ");
}

export function operationsFinancialCards(
  sales: OperationsFinancialSales | undefined,
  day: string,
): OperationsFinancialMetric[] {
  const available = Boolean(sales && sales.day === day && sales.scope_available && !sales.truncated);
  const unavailable = unavailableReason(sales, day);
  return [
    {
      id: "sales",
      label: "今日销售额",
      value: available && sales?.amount_usd != null ? "USD " + sales.amount_usd : "—",
      detail: available ? salesCoverage(sales!) : unavailable,
    },
    {
      id: "confirmed-profit",
      label: "已核实预计利润",
      value: available && sales?.expected_profit_cny != null ? "¥" + sales.expected_profit_cny : "—",
      detail: available ? "Seller Center · " + (sales!.profit_orders == null ? "待统计" : sales!.profit_orders + "/" + sales!.paid_orders + " 笔已付款订单") : unavailable,
    },
    {
      id: "billing-estimate",
      label: "账单估算利润",
      value: available && sales?.billing_estimated_profit_cny != null
        ? "¥" + sales.billing_estimated_profit_cny : "—",
      detail: available ? "自动账单估算 · " + (sales!.billing_estimated_orders == null ? "待统计" : sales!.billing_estimated_orders + "/" + sales!.paid_orders + " 笔已付款订单") : unavailable,
    },
  ];
}
