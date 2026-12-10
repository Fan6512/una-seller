export type OperationsWorkRowDeadline = {
  kind: string;
  status: string;
  due_at?: string;
};

export function operationsDeadlineLabel(
  row: OperationsWorkRowDeadline,
  bucket: "activity" | "todo",
): string | null {
  if (!row.due_at) return null;
  if (bucket === "activity" && row.kind === "order" && row.status === "label_printed") return null;
  if (row.kind === "claim") return "处理期限：";
  if (row.kind === "order" && row.status === "label_printed") return "交运期限：";
  if (row.kind === "order") return "预计交运期限：";
  return "缓存期限：";
}
