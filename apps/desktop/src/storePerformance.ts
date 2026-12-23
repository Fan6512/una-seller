export type PerformanceTransactions = { period: string; total: number | null; completed: number | null; canceled: number | null };
export type PerformanceRate = { period: string; rate: number | null; value: number | null };
export type PerformanceReputation = {
  level_id: string; power_seller_status: string; protected: boolean;
  transactions: PerformanceTransactions;
  metrics: { sales: { period: string; completed: number | null }; claims: PerformanceRate;
    delayed_handling_time: PerformanceRate; cancellations: PerformanceRate };
};
export type PerformanceCapacity = { quota: number; used: number; remaining: number | null };
export type PerformanceSite = {
  site_id: string; logistic_type: string;
  reputation: PerformanceReputation | null; capacity: PerformanceCapacity | null;
};
export type StorePerformance = {
  items: PerformanceSite[]; reputation_checked_at: string | null; capacity_checked_at: string | null;
};

export function performanceCount(value?: number | null): string {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0 ? String(value) : "待核实";
}
export function performanceRate(value?: number | null): string {
  if (typeof value !== "number" || !Number.isFinite(value) || value < 0 || value > 1) return "待核实";
  return (value * 100).toLocaleString("zh-CN", { maximumFractionDigits: 4 }) + "%";
}
export function performancePeriod(value?: string | null): string {
  if (value === "historic") return "历史累计";
  const days = /^(\d{1,4}) days$/.exec(value ?? "");
  return days ? "近 " + days[1] + " 天" : "周期待核实";
}
export function performanceLevel(level?: string | null, power?: string | null): string {
  const grades: Record<string,string> = { "1_red":"红色", "2_orange":"橙色", "3_yellow":"黄色", "4_light_green":"浅绿色", "5_green":"绿色" };
  const badges: Record<string,string> = { silver:"银牌", gold:"金牌", platinum:"铂金" };
  return (grades[level ?? ""] ?? "待核实") + " · " + (badges[power ?? ""] ?? "勋章待核实");
}
export function performanceCapacity(value?: PerformanceCapacity | null): string {
  if (!value || performanceCount(value.quota) === "待核实" || performanceCount(value.used) === "待核实") return "待核实";
  if (value.quota === 0) return "不限额 · 已使用 " + value.used;
  return "总额度 " + value.quota + " · 已使用 " + value.used + " · 剩余 " + performanceCount(value.remaining);
}
export function performanceCheckedAt(value?: string | null): string {
  return value && Number.isFinite(Date.parse(value)) ? new Date(value).toLocaleString() : "待核实";
}
