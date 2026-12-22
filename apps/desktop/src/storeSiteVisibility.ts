export type HiddenStoreSites = ReadonlySet<string>;
export type HiddenStoreSite = { store_id: string; site_id: string };

function pair(storeId: string, siteId: string) {
  return JSON.stringify([storeId, siteId]);
}

export function readHiddenStoreSites(value: unknown): HiddenStoreSites {
  if (!Array.isArray(value)) throw new Error("站点显示设置响应无效");
  return new Set(value.map((entry: unknown) => {
    if (!entry || typeof entry !== "object" || !("store_id" in entry) || !("site_id" in entry) ||
        typeof entry.store_id !== "string" || !entry.store_id ||
        typeof entry.site_id !== "string" || !/^[A-Z][A-Z0-9]{2,7}$/.test(entry.site_id)) {
      throw new Error("站点显示设置响应无效");
    }
    return pair(entry.store_id, entry.site_id);
  }));
}

export function isStoreSiteVisible(hidden: HiddenStoreSites, storeId: string, siteId: string): boolean {
  return !hidden.has(pair(storeId, siteId));
}

export function withStoreSiteVisibility(hidden: HiddenStoreSites, storeId: string, siteId: string, visible: boolean): HiddenStoreSites {
  if (isStoreSiteVisible(hidden, storeId, siteId) === visible) return hidden;
  const next = new Set(hidden);
  const key = pair(storeId, siteId);
  if (visible) next.delete(key);
  else next.add(key);
  return next;
}

export function visibleStoreMarkets<T extends { site_id: string }>(hidden: HiddenStoreSites, storeId: string, markets: readonly T[]): T[] {
  return markets.filter(market => isStoreSiteVisible(hidden, storeId, market.site_id));
}

// Cloud visibility is a display preference, not an authorization decision.
// Keep a dirty editor only while its exact scope is still verified.
export function resolvePublishedScope(verified: readonly string[], visible: readonly string[], selected: string, editing: string): string {
  if (editing && verified.includes(editing)) return editing;
  return visible.includes(selected) ? selected : (visible[0] ?? "");
}
