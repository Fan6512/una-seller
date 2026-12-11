export type HiddenStoreSites = ReadonlySet<string>;

export function storeSitePreferenceKey(accountId: string) {
  return "una-seller:store-hidden-sites:v1:" + encodeURIComponent(accountId);
}

function pair(storeId: string, siteId: string) {
  return JSON.stringify([storeId, siteId]);
}

export function readHiddenStoreSites(raw: string | null): HiddenStoreSites {
  if (!raw) return new Set();
  try {
    const value: unknown = JSON.parse(raw);
    if (!Array.isArray(value)) return new Set();
    return new Set(value.flatMap((entry: unknown) => {
      if (typeof entry !== "string") return [];
      try {
        const ids: unknown = JSON.parse(entry);
        return Array.isArray(ids) && ids.length === 2 && ids.every(id => typeof id === "string" && id.length > 0)
          ? [pair(ids[0], ids[1])] : [];
      } catch {
        return [];
      }
    }));
  } catch {
    return new Set();
  }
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
