import type { StoreConnection } from "./stores";

type StoreModeEvidence = Pick<StoreConnection, "status" | "marketplaces_status" | "marketplaces" | "publication_evidence">;

// This display group is not a publishing route or proof of an individual FTI account.
export function storeOperatingModeLabel(store: StoreModeEvidence): "自发货" | "待确认" {
  const sites = store.publication_evidence?.sites;
  if (store.status !== "connected" || store.marketplaces_status !== "verified"
      || !Array.isArray(sites) || !sites.length || sites.length !== store.marketplaces.length) {
    return "待确认";
  }
  const remaining = new Set(store.marketplaces.map(({ site_id, logistic_type }) => site_id + "|" + logistic_type));
  for (const site of sites) {
    if (site.logistic_type !== "remote" || site.official_business_model !== "CBT CN International Drop Shipping"
        || !remaining.delete(site.site_id + "|" + site.logistic_type)) {
      return "待确认";
    }
  }
  return remaining.size === 0 ? "自发货" : "待确认";
}

export function storeOperatingModeDescription(label: "自发货" | "待确认"): string {
  return label === "自发货"
    ? "产品分组：包含中国跨境 IDS 与 FTI；当前官方枚举无法区分普通 IDS 与 FTI，FTI 独立身份仍待核实"
    : "尚无完整且匹配当前授权站点的经营模式证据；系统将在满足条件时自动核实";
}
