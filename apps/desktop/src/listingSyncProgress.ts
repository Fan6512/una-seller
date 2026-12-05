export type ListingSyncProgress = { current: number; total: number; percent: number };

export function listingSyncProgress(
  current: number,
  total: number | null | undefined,
  completed = false,
): ListingSyncProgress | null {
  if (!Number.isFinite(current) || total == null || !Number.isFinite(total) || total <= 0) return null;
  const safeCurrent = Math.max(0, Math.min(total, Math.trunc(current)));
  const percent = completed ? 100 : Math.min(99, Math.round(safeCurrent / total * 100));
  return { current: safeCurrent, total, percent };
}

export type ListingSyncProgressItem = {
  state?: string;
  scan_complete: boolean;
  discovered: number;
  processed: number;
  total: number | null;
};

export type ListingSyncAggregateProgress = {
  scanning: boolean;
  processing: boolean;
  discovered: number;
  processed: number;
  current: number;
  total: number | null;
  ratio?: number;
};

const executing = (item: ListingSyncProgressItem) =>
  item.state === undefined || item.state === "running" || item.state === "queued" || item.state === "retry_wait";
const scopeTotal = (item: ListingSyncProgressItem) =>
  item.total ?? (item.scan_complete ? item.discovered : null);
const safeCount = (count: number, total: number) =>
  Number.isFinite(count) ? Math.max(0, Math.min(count, total)) : 0;

// Each discovered and processed item is one work unit, not elapsed time. Keep both phases in the
// numerator regardless of the active phase; terminal scopes remain accounted for.
export function listingSyncAggregateProgress(
  items: readonly ListingSyncProgressItem[],
): ListingSyncAggregateProgress {
  const scanning = items.some(item => executing(item) && !item.scan_complete);
  const processing = items.some(item => executing(item) && item.scan_complete);
  const discovered = items.reduce((sum, item) => sum + safeCount(item.discovered, Infinity), 0);
  const processed = items.reduce((sum, item) => sum + safeCount(item.processed, Infinity), 0);
  const totalKnown = items.length > 0 && items.every(item => {
    const value = scopeTotal(item);
    return value !== null && Number.isFinite(value) && value >= 0;
  });
  const total = totalKnown ? items.reduce((sum, item) => sum + scopeTotal(item)!, 0) : null;
  const work = items.reduce((sum, item) => {
    const limit = scopeTotal(item);
    if (limit === null || !Number.isFinite(limit) || limit < 0) return sum;
    return sum + (safeCount(item.discovered, limit) + safeCount(item.processed, limit)) / 2;
  }, 0);
  const completed = items.length > 0 && items.every(item => item.state === "completed");
  const ratio = total !== null && total > 0
    ? completed ? 1 : Math.min(0.99, work / total)
    : undefined;
  return { scanning, processing, discovered, processed, current: scanning ? discovered : processed, total, ratio };
}

export function listingSyncPercent(ratio: number | undefined): number | null {
  return ratio === undefined ? null : ratio === 1 ? 100 : Math.min(99, Math.round(ratio * 100));
}

export function listingSyncTaskPercent(item: ListingSyncProgressItem): number | null {
  return listingSyncPercent(listingSyncAggregateProgress([item]).ratio);
}

export function listingSyncCountLabel(progress: ListingSyncAggregateProgress): string {
  const total = progress.total ?? "未知";
  return "发现 " + progress.discovered + "/" + total + " · 处理 " + progress.processed + "/" + total;
}

export function listingSyncActivePhaseTitle(progress: ListingSyncAggregateProgress, failed: boolean): string {
  if (failed) return "部分站点失败，其他站点继续同步";
  if (progress.scanning && progress.processing) return "正在同步商品";
  if (progress.processing) return "正在处理商品详情";
  if (progress.scanning) return "正在扫描商品";
  return "商品同步等待中";
}
