import type { StoreConnection } from "./stores";

type ModeLabel = { short: string; description: string };

const unknownOperation: ModeLabel = { short: "经营待核", description: "店铺经营模式待核实" };
const unknownListing: ModeLabel = { short: "刊登待核", description: "UP/Legacy 刊登模式待核实" };

const operations: Readonly<Record<string, ModeLabel>> = {
  ids_or_fti: { short: "自发货", description: "产品分组：包含中国跨境 IDS 与 FTI；官方枚举无法区分两者，FTI 独立身份仍待核实" },
  self_shipping: { short: "自发货", description: "自发货经营模式" },
  fti: { short: "FTI", description: "工贸一体经营模式" },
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
  // Old API versions have no separate mode. Only their explicit managed
  // evidence may establish a business mode; standard_up cannot do so.
  const mode = store.operation_mode ?? (store.publication_mode_checked_at &&
    store.publication_mode === "fully_managed" ? "fully_managed" : "");
  return Object.hasOwn(operations, mode) ? operations[mode] : unknownOperation;
}

export function storeListingLabel(store: StoreConnection): ModeLabel {
  const mode = store.listing_mode ?? (store.publication_mode_checked_at
    ? store.publication_mode === "standard_up" ? "up"
      : store.publication_mode === "legacy_candidate" ? "legacy_candidate" : ""
    : "");
  return Object.hasOwn(listings, mode) ? listings[mode] : unknownListing;
}

export function storeToolbarModes(store: StoreConnection): string {
  return [storeOperationLabel(store), storeListingLabel(store)]
    .filter(label => label !== unknownOperation && label !== unknownListing)
    .map(label => label.short).join(" · ");
}
