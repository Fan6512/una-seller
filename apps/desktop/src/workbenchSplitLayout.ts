export function workbenchGridTemplateColumns(ratio: number, leftMinWidth: number, rightMinWidth: number): string {
  const safeRatio = Number.isFinite(ratio) ? Math.max(25, Math.min(75, ratio)) : 30;
  return `minmax(${leftMinWidth}px, ${safeRatio}fr) 12px minmax(${rightMinWidth}px, ${100 - safeRatio}fr)`;
}
