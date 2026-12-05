export type OperationsFinancialSales = {
  day: string;
  amount_usd: string | null;
  included_orders: number;
  paid_orders: number;
  review_orders: number;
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

export function operationsFinancialCards(
  sales: OperationsFinancialSales | undefined,
  day: string,
): OperationsFinancialMetric[] {
  const available = Boolean(sales && sales.day === day && sales.scope_available && !sales.truncated);
  return [
    {
      id: "sales",
      label: "今日销售额",
      value: available && sales?.amount_usd != null ? "USD " + sales.amount_usd : "—",
      detail: available
        ? "已纳入 " + sales!.included_orders + "/" + sales!.paid_orders + " 笔已付款订单" +
          (sales!.review_orders > 0 ? " · 销售额待核实 " + sales!.review_orders : "")
        : "暂无可用数据",
    },
    {
      id: "confirmed-profit",
      label: "已核实预计利润",
      value: available && sales?.expected_profit_cny != null ? "¥" + sales.expected_profit_cny : "—",
      detail: available ? "Seller Center · " + (sales!.profit_orders == null ? "待统计" : sales!.profit_orders + "/" + sales!.paid_orders + " 笔已付款订单") : "暂无可用数据",
    },
    {
      id: "billing-estimate",
      label: "账单估算利润",
      value: available && sales?.billing_estimated_profit_cny != null
        ? "¥" + sales.billing_estimated_profit_cny : "—",
      detail: available ? "自动账单估算 · " + (sales!.billing_estimated_orders == null ? "待统计" : sales!.billing_estimated_orders + "/" + sales!.paid_orders + " 笔已付款订单") : "暂无可用数据",
    },
  ];
}
