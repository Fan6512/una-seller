// Platform evidence only. Never infer it from stock, a local draft, publication
// attempt, or a description-read result.
const labels: Readonly<Record<string, string>> = {
  active: "在售", paused: "已暂停", closed: "已关闭", under_review: "审核中",
  inactive: "已失效", payment_required: "待付款",
};
const reasons: Readonly<Record<string, string>> = {
  out_of_stock: "库存不足", paused_by_seller: "卖家主动暂停",
  warning: "平台警告", waiting_for_patch: "待修改商品信息",
  held: "等待人工审核", forbidden: "平台审核下架",
  pending_documentation: "待补充资料", deleted: "已删除",
};

export function listingLifecycle(status: unknown, subStatus: unknown, site: string) {
  const code = typeof status === "string" ? status.trim() : "";
  const active = code === "active";
  const label = !code ? "状态未返回" : active && site === "CBT" ? "已启用"
    : Object.hasOwn(labels, code) ? labels[code] : "未知状态";
  const details = new Set<string>();
  if (Array.isArray(subStatus)) {
    for (const value of subStatus) {
      if (typeof value !== "string" || !value.trim()) continue;
      const reason = value.trim();
      details.add(Object.hasOwn(reasons, reason) ? reasons[reason] : "原因待确认");
    }
  }
  return { label: [label, ...details].join(" · "), active };
}
