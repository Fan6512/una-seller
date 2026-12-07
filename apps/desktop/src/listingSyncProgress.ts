export type ListingSyncProgressItem = {
  state?: string;
  error_code?: string;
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
const knownTotal = (item: ListingSyncProgressItem): number | null => {
  const total = scopeTotal(item);
  return total !== null && Number.isFinite(total) && total >= 0 ? total : null;
};
export function listingSyncScopeCounts(item: ListingSyncProgressItem) {
  const total = knownTotal(item);
  return { total, discovered: safeCount(item.discovered, total ?? Infinity),
    processed: safeCount(item.processed, total ?? Infinity) };
}

// Each discovered and processed item is one work unit, not elapsed time. Keep both phases in the
// numerator regardless of the active phase; terminal scopes remain accounted for.
export function listingSyncAggregateProgress(
  items: readonly ListingSyncProgressItem[],
): ListingSyncAggregateProgress {
  const scanning = items.some(item => executing(item) && !item.scan_complete);
  const processing = items.some(item => executing(item) && item.scan_complete);
  const counts = items.map(listingSyncScopeCounts);
  const discovered = counts.reduce((sum, item) => sum + item.discovered, 0);
  const processed = counts.reduce((sum, item) => sum + item.processed, 0);
  const totalKnown = counts.length > 0 && counts.every(item => item.total !== null);
  const total = totalKnown ? counts.reduce((sum, item) => sum + item.total!, 0) : null;
  const work = (discovered + processed) / 2;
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

/** Actual scheduling state takes precedence over scan_complete, which is only a phase. */
export function listingSyncGroupTitle(items: readonly ListingSyncProgressItem[]): string {
  const running = items.filter(item => item.state === "running" || item.state === undefined);
  const queued = items.some(item => item.state === "queued");
  const retrying = items.some(item => item.state === "retry_wait");
  const rateLimited = items.some(item => item.state === "retry_wait" && item.error_code === "listing_rate_limited");
  const failed = items.some(item => item.state === "failed");
  const review = items.some(item => item.state === "needs_review");
  if (review && !running.length) return queued || retrying
    ? "部分站点待核实，其余等待执行" : "部分站点等待人工核实";
  if (rateLimited) return running.length ? "部分站点限流，其他站点继续同步" : "商品同步遇到限流，稍后自动继续";
  if (retrying) return running.length ? "部分站点等待重试，其他站点继续同步" : "商品同步暂时中断，稍后自动继续";
  if (review) return "部分站点待核实，其他站点继续同步";
  if (failed && !running.length) return queued ? "部分站点失败，其余等待执行" : "商品后台同步失败";
  if (failed) return "部分站点失败，其他站点继续同步";
  if (queued && !running.length) return "商品同步任务排队中";
  return listingSyncActivePhaseTitle(listingSyncAggregateProgress(running), false);
}
