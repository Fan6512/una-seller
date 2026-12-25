import { SITE_NAMES } from "./marketplaceLabels.ts";
import type { StorePerformance } from "./storePerformance";

export type InformationSite = { site_id: string; logistic_type: string };
export type InformationChange = InformationSite & {
  kind: "reputation_level" | "listing_quota";
  before: string; after: string; checked_at: string;
};
export type InformationNotice = {
  id: string; label: string; description: string; highlighted: boolean;
  from_date: string; category: string; sub_category: string;
};
export type InformationSnapshot = {
  checked_at: string;
  restriction?: { list_allow: boolean | null; sell_allow: boolean | null; site_status: string; checked_at: string;
    list_checked_at: string | null; sell_checked_at: string | null; site_status_checked_at: string | null };
  mapping?: { state: "exact" | "additions_pending" | "mismatch"; added: InformationSite[]; checked_at: string };
  notices?: { items: InformationNotice[]; total: number; truncated: boolean; checked_at: string };
  performance?: StorePerformance;
  changes: InformationChange[];
  errors: string[];
};
export type StoreInformation = {
  store_id: string; store_name: string; authorization: string; operations_enabled: boolean;
  operation_mode_status: string; marketplaces_status: string;
  sync_issues: (InformationSite & { state: string; updated_at: string })[];
  sync_issues_truncated: boolean;
  snapshot?: InformationSnapshot;
};

const authLabels: Readonly<Record<string, string>> = {
  connected: "已连接", token_expired: "访问令牌过期，等待续签或核实", reauth_required: "需要重新授权",
  refresh_unknown: "续签结果待核实", disconnected: "已断开",
};
export function informationAuthorization(value: string): string {
  return Object.hasOwn(authLabels, value) ? authLabels[value] : "授权状态待核实";
}
export function informationPermission(value: boolean | null | undefined, kind: "listing" | "selling"): string {
  if (value === false) return kind === "listing" ? "平台暂停刊登" : "平台限制销售";
  if (value === true) return kind === "listing" ? "平台允许刊登状态" : "平台允许销售状态";
  return kind === "listing" ? "刊登限制待核实" : "销售限制待核实";
}
export function informationTime(value?: string | null): string {
  return value && Number.isFinite(Date.parse(value))
    ? new Date(value).toLocaleString("zh-CN", { timeZone: "Asia/Shanghai", hour12: false }) : "未核实";
}
export function informationSiteName(site: string): string {
  // Display labels do not imply publication support or authorization.
  return Object.hasOwn(SITE_NAMES, site) ? SITE_NAMES[site] : site;
}
export function informationChannelLabel(channel: string): string {
  const names: Readonly<Record<string, string>> = {
    restriction: "经营限制", mapping: "站点映射", notices: "官方公告",
    reputation: "信誉", capacity: "刊登额度",
  };
  return Object.hasOwn(names, channel) ? names[channel] : "信息";
}
export function informationIsFresh(time: string | null | undefined, snapshot: InformationSnapshot, channel: string): boolean {
  return !!time && Number.isFinite(Date.parse(time)) && !snapshot.errors.includes(channel);
}
