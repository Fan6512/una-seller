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
  scan_complete: boolean;
  discovered: number;
  processed: number;
  total: number | null;
};

export type ListingSyncAggregateProgress = {
  scanning: boolean;
  current: number;
  total: number | null;
  ratio?: number;
};

export function listingSyncAggregateProgress(
  items: readonly ListingSyncProgressItem[],
): ListingSyncAggregateProgress {
  const scanning = items.some(item => !item.scan_complete);
  const totalKnown = items.every(item => {
    const value = item.total ?? (item.scan_complete ? item.discovered : null);
    return value !== null && Number.isFinite(value) && value >= 0;
  });
  const totalValue = items.reduce((sum, item) =>
    sum + (item.total ?? (item.scan_complete ? item.discovered : 0)), 0);
  // Keep every site on the same phase: while any site is scanning, use
  // discovered counts for all sites; switch to processed only after all scans finish.
  const current = items.reduce((sum, item) =>
    sum + (scanning ? item.discovered : item.processed), 0);
  const total = totalKnown ? totalValue : null;
  const ratio = total !== null && total > 0
    ? Math.min(0.99, Math.max(0, current) / total)
    : undefined;
  return { scanning, current, total, ratio };
}
