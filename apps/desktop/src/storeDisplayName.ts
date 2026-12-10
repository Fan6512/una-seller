export type StoreDisplayNameSource = {
  display_name?: string | null;
  nickname?: string | null;
  seller_id: string;
};

export function storeDisplayName(store: StoreDisplayNameSource): string {
  return store.display_name?.trim() || store.nickname?.trim() || store.seller_id || "未知店铺";
}
