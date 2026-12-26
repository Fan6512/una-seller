import type { StoreConnection } from "./stores";

type ModeLabel = { short: string; description: string };

const unknownOperation: ModeLabel = { short: "经营待核", description: "店铺经营模式待核实" };
const unknownListing: ModeLabel = { short: "刊登待核", description: "UP/Legacy 刊登模式待核实" };

const operations: Readonly<Record<string, ModeLabel>> = {
  self_shipping: { short: "自发货", description: "自发货产品分组；中国 IDS 与 FTI 独立身份仍待核实" },
  cn_fulfillment: { short: "中国仓", description: "中国仓履约；半托管对应关系待真实店铺验证" },
  semi_managed: { short: "半托", description: "半托管经营模式" },
  fully_managed: { short: "全托", description: "全托管经营模式" },
  local_fulfillment: { short: "海外仓", description: "本地仓履约经营模式" },
  us_fulfillment: { short: "美国仓", description: "美国仓履约经营模式" },
  cross_dock: { short: "中转", description: "本地中转履约经营模式" },
  mixed: { short: "混合经营", description: "已核实子站点存在不同经营模式" },
};

const listings: Readonly<Record<string, ModeLabel>> = {
  up: { short: "UP", description: "已核实启用 UP 商品模式，不代表已获刊登权限" },
  legacy_candidate: { short: "Legacy待核", description: "非 UP 刊登候选，Legacy 路由及写入权限仍待核实" },
  mixed: { short: "混合刊登", description: "已核实子站点存在不同 UP/非 UP 模式" },
};

export function storeOperationLabel(store: StoreConnection): ModeLabel {
  // Old publication routing evidence is not independent operating evidence.
  const mode = store.operation_mode ?? "";
  return Object.hasOwn(operations, mode) ? operations[mode] : unknownOperation;
}

export function storeListingLabel(store: StoreConnection): ModeLabel {
  // Current independent evidence only. A historical C0 response lacks child
  // seller IDs, so cannot establish that the current mapping is still valid.
  const mode = store.status === "connected" && store.marketplaces_status === "verified" &&
    store.operation_mode_status === "verified" ? store.listing_mode ?? "" : "";
  return Object.hasOwn(listings, mode) ? listings[mode] : unknownListing;
}

export function storeToolbarModes(store: StoreConnection): string {
  return [storeOperationLabel(store), storeListingLabel(store)]
    .filter(label => label !== unknownOperation && label !== unknownListing)
    .map(label => label.short).join(" · ");
}

export function shouldEnsureStoreMode(store: StoreConnection, now = Date.now()): boolean {
  if (store.operations_enabled === false || store.status !== "connected" || store.marketplaces_status !== "verified" || !store.marketplaces.length) return false;
  if (store.operation_mode_status === "pending") return true;
  return (store.operation_mode_status === "failed" || store.operation_mode_status === "verifying") &&
    Number.isFinite(Date.parse(store.operation_mode_retry_at ?? "")) && Date.parse(store.operation_mode_retry_at ?? "") <= now;
}

export function storeModeStatusLabel(store: StoreConnection, checking = false): string {
  if (checking || store.operation_mode_status === "verifying") return "正在核实经营模式";
  if (store.operation_mode_status === "failed") return "核实失败（尚未取得完整经营证据，不代表授权失效），系统退避后自动重试";
  if (store.operation_mode_status === "paused") return "连续核实失败，已暂停自动重试；请先检查或同步站点，必要时重新授权";
  if (store.operation_mode_status === "verified") return "已取得官方只读证据";
  if (store.operation_mode_status === "unavailable") return "暂不可核实";
  return store.operation_mode_status === "pending" ? "经营模式待自动核实" : "当前服务尚未提供独立经营证据";
}

// Original publication recovery is independent of automatic operating evidence.
export function canRecoverPublicationMode(store: StoreConnection): boolean {
  return store.operations_enabled !== false && store.status === "connected" && store.marketplaces_status === "verified" &&
    store.marketplaces.length > 0 && (!store.publication_mode_checked_at ||
      !store.publication_mode || store.publication_mode === "undetermined");
}

// C0's independent legacy proof is history, not a current listing-mode badge.
// Require a valid timestamp, explicitly read-only evidence and matching
// site/logistic shape before displaying the historical classification.
export function historicalPublicationEvidence(store:StoreConnection,now=Date.now()):string {
  const proof=store.publication_evidence;
  const checked=Date.parse(store.publication_mode_checked_at??"");
  const observed=Date.parse(proof?.checked_at??"");
  if(!proof||proof.mode_evidence_level!=="c0_read_only_not_publish_approved"||
    store.status!=="connected"||store.marketplaces_status!=="verified"||
    !Number.isFinite(checked)||checked>now||checked!==observed||
    proof.publication_mode!==store.publication_mode||!Array.isArray(proof.sites))return "";
  const scope=store.marketplaces.map(x=>x.site_id+"|"+x.logistic_type).sort();
  const prior=proof.sites.map(x=>x.site_id+"|"+x.logistic_type).sort();
  if(!scope.length||new Set(scope).size!==scope.length||scope.length!==prior.length||
    !scope.every((x,i)=>x===prior[i]))return "";
  const mode=proof.publication_mode==="standard_up"?"UP":proof.publication_mode==="legacy_candidate"?"非UP候选":"待核实";
  return "历史 C0 刊登只读证据："+mode+"（"+new Date(checked).toLocaleString()+"）。当前子账号映射/刊登权限仍需核实。";
}
