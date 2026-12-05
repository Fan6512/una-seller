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
