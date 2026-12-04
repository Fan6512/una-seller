export type OwnProductDatePreset = "all" | "today" | "7d" | "30d" | "custom";
export type OwnProductSort = "created_at_desc" | "created_at_asc";

function formatBeijingDate(date: Date): string {
  const parts = new Intl.DateTimeFormat("en-US", {
    timeZone: "Asia/Shanghai", year: "numeric", month: "2-digit", day: "2-digit",
  }).formatToParts(date);
  const part = (type: string) => parts.find(item => item.type === type)?.value ?? "";
  return part("year") + "-" + part("month") + "-" + part("day");
}

export function getBeijingDate(now: Date = new Date()): string {
  return formatBeijingDate(now);
}

export function shiftCalendarDate(date: string, days: number): string {
  const [year, month, day] = date.split("-").map(Number);
  const shifted = new Date(Date.UTC(year, month - 1, day + days));
  return shifted.getUTCFullYear() + "-" +
    String(shifted.getUTCMonth() + 1).padStart(2, "0") + "-" +
    String(shifted.getUTCDate()).padStart(2, "0");
}

export function resolveOwnProductDateRange(
  preset: OwnProductDatePreset,
  customFrom: string,
  customTo: string,
  now: Date = new Date(),
): { createdFrom?: string; createdTo?: string } {
  if (preset === "all") return {};
  if (preset === "custom") {
    return {
      ...(customFrom ? { createdFrom: customFrom } : {}),
      ...(customTo ? { createdTo: customTo } : {}),
    };
  }
  const today = getBeijingDate(now);
  if (preset === "today") return { createdFrom: today, createdTo: today };
  if (preset === "7d") return { createdFrom: shiftCalendarDate(today, -6), createdTo: today };
  return { createdFrom: shiftCalendarDate(today, -29), createdTo: today };
}

export function formatOwnProductAddedAt(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "时间未知";
  const parts = new Intl.DateTimeFormat("en-US", {
    timeZone: "Asia/Shanghai", year: "numeric", month: "2-digit", day: "2-digit",
    hour: "2-digit", minute: "2-digit", hourCycle: "h23",
  }).formatToParts(date);
  const part = (type: string) => parts.find(item => item.type === type)?.value ?? "";
  return part("year") + "-" + part("month") + "-" + part("day") + " " + part("hour") + ":" + part("minute");
}
