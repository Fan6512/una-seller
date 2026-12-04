export type VariantCombinationInput = {
  sku: string;
  combination: string;
  key: string;
  complete: boolean;
};

export type VariantCombinationRow = VariantCombinationInput & {
  status: "incomplete" | "duplicate" | "complete";
};

export function buildVariantCombinationPreview(items: VariantCombinationInput[]): VariantCombinationRow[] {
  const counts = new Map<string, number>();
  for (const item of items) {
    if (item.complete && item.key) counts.set(item.key, (counts.get(item.key) ?? 0) + 1);
  }
  return items.map(item => ({
    ...item,
    status: !item.complete || !item.key
      ? "incomplete"
      : counts.get(item.key)! > 1 ? "duplicate" : "complete",
  }));
}
