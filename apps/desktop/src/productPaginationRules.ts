export function validProductTotal(value: unknown): number | null {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0 ? value : null;
}
export function lastProductPageOffset(total: number, size: number) {
  return Math.min(Math.floor(100000 / size) * size, Math.max(0, Math.ceil(total / size) - 1) * size);
}
