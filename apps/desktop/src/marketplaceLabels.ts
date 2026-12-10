export const SITE_NAMES: Readonly<Record<string, string>> = {
  MLB: "巴西",
  MLM: "墨西哥",
  MLA: "阿根廷",
  MLC: "智利",
  MCO: "哥伦比亚",
};

export function logisticLabel(value?: string | null): string {
  if (value === "remote") return "自发货";
  if (value === "fulfillment" || value === "fulfilment") return "海外仓";
  return value || "—";
}

export function marketplaceScopeLabel(site: string, logistic?: string | null): string {
  const siteName = SITE_NAMES[site] ?? (site || "站点未确认");
  return siteName + " · " + logisticLabel(logistic);
}
