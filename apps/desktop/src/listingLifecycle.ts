// Platform evidence only. Never infer it from stock, a local draft, publication
// attempt, or a description-read result. Unknown official codes remain visible.
const labels: Readonly<Record<string, string>> = {
  active: "在售", paused: "已暂停", closed: "已关闭", under_review: "审核中",
  inactive: "已失效", payment_required: "待付款",
};
export function listingLifecycle(status: unknown, subStatus: unknown, site: string) {
  const raw = typeof status === "string" && status.trim() ? status : null;
  const label = raw === null ? "状态未返回" : raw === "active" && site === "CBT" ? "已启用"
    : Object.hasOwn(labels, raw) ? labels[raw] : `未知状态（${raw}）`;
  const sub = Array.isArray(subStatus) && subStatus.every(value => typeof value === "string" && value.trim())
    ? subStatus.length ? subStatus.join(" / ") : "无" : "未返回或无法识别";
  return { label, raw, sub, active: raw === "active" };
}