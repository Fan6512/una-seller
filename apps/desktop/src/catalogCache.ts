// A local observation from the scoped listing cache. Never infer competition from
// eligibility tags, the family/UP, the listing price or a previous selection.
export type CatalogCacheRow = {
  id: string; partial?: boolean; detail_unavailable_at?: string;
  una_catalog_evidence?: string;
};

export function catalogCacheLabel(site: string, logistic: string, row: CatalogCacheRow): string {
  if (site === "CBT") return "请在具体站点查看，不使用全球商品判断竞争。";
  if (!/^[A-Z]{3}$/.test(site) || !logistic || !/^[A-Z]{3}[0-9]{1,30}$/.test(row.id) ||
      !row.id.startsWith(site) || row.detail_unavailable_at || row.partial) return "本地详情不足，Catalog 身份未知。";
  if (row.una_catalog_evidence === "catalog") return "上次完整同步确认：这条刊登属于 Catalog。";
  if (row.una_catalog_evidence === "not_catalog") return "上次完整同步确认：这条刊登不是 Catalog 刊登。";
  return "本地详情未记录可核实的 Catalog 身份。";
}
