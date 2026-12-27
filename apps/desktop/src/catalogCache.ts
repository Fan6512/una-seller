// A local observation from the scoped listing cache. Never infer competition from
// eligibility tags, the family/UP, the listing price or a previous selection.
export type CatalogCacheRow = {
  id: string; partial?: boolean; detail_unavailable_at?: string;
  user_logistic_type?: string; una_catalog_evidence?: string;
  una_catalog_observed_at?: string;
};

export function catalogCacheLabel(site: string, logistic: string, row: CatalogCacheRow): string {
  if (site === "CBT") return "请在具体站点查看，不使用全球商品判断竞争。";
  if (!/^[A-Z]{3}$/.test(site) || !logistic || !/^[A-Z]{3}[0-9]{1,30}$/.test(row.id) ||
      !row.id.startsWith(site) || row.user_logistic_type !== logistic ||
      row.detail_unavailable_at || row.partial) return "本地详情不足，Catalog 身份未知。";
  const at = row.una_catalog_observed_at;
  if (typeof at !== "string" || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/.test(at) ||
      !Number.isFinite(Date.parse(at)) || new Date(at).toISOString() !== at.replace("Z", ".000Z")) {
    return "本地详情未记录可核实的 Catalog 身份。";
  }
  const historical = "历史完整详情（" + at.replace("T", " ").replace("Z", " UTC") + "）记录：";
  if (row.una_catalog_evidence === "catalog") return historical + "这条刊登属于 Catalog（非实时）。";
  if (row.una_catalog_evidence === "not_catalog") return historical + "这条刊登不是 Catalog 刊登（非实时）。";
  return "本地详情未记录可核实的 Catalog 身份。";
}
