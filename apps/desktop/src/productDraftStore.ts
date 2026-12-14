import type { ListingFields, ListingVariant } from "./listingFields";

// UI-only identities live alongside the payload, never inside it.
export type SkuUid = string;
export type ProductDraft = { title: string; description: string; notes: string; listing_fields: ListingFields };
export type ProductDraftBase = Omit<ProductDraft, "listing_fields"> & {
  listing_fields: Omit<ListingFields, "variants">;
};
type Listener = () => void;
// The list/combination/image picker only needs these display fields.
// Price/stock edits must not recreate this snapshot or the list subtree.
export type SkuOverview = Pick<ListingVariant,"seller_sku"|"price"|"currency"|"attributes"|"category_attributes"|"image_urls">;
const overviewOf=(row:ListingVariant):SkuOverview=>({
  seller_sku:row.seller_sku,price:row.price,currency:row.currency,attributes:row.attributes,
  category_attributes:row.category_attributes,image_urls:row.image_urls,
});
const sameOverview=(a:SkuOverview,b:SkuOverview)=>a.seller_sku===b.seller_sku&&a.price===b.price&&a.currency===b.currency&&
  a.attributes===b.attributes&&a.category_attributes===b.category_attributes&&a.image_urls===b.image_urls;

export function sameDraftValue(a: unknown, b: unknown): boolean {
  if (typeof a === "number" && !Number.isFinite(a)) a = null;
  if (typeof b === "number" && !Number.isFinite(b)) b = null;
  if (a === b) return true;
  if (typeof a !== "object" || a === null || typeof b !== "object" || b === null) return false;
  if (Array.isArray(a) || Array.isArray(b)) {
    return Array.isArray(a) && Array.isArray(b) && a.length === b.length &&
      a.every((value, i) => sameDraftValue(value ?? null, b[i] ?? null));
  }
  const left = a as Record<string, unknown>, right = b as Record<string, unknown>;
  const keys = Object.keys(left).filter(k => left[k] !== undefined);
  return keys.length === Object.keys(right).filter(k => right[k] !== undefined).length &&
    keys.every(k => Object.hasOwn(right, k) && sameDraftValue(left[k], right[k]));
}
function baseOf(draft: ProductDraft): ProductDraftBase {
  const { variants: _variants, ...listing_fields } = draft.listing_fields;
  return { title: draft.title, description: draft.description, notes: draft.notes, listing_fields };
}
const EMPTY: ListingVariant[] = [];
const rowsOf = (draft: ProductDraft) => draft.listing_fields.variants ?? EMPTY;
function subscribeTo(set: Set<Listener>, listener: Listener) {
  set.add(listener);
  return () => { set.delete(listener); };
}

/**
 * One editor session owns one draft. Published snapshots are immutable by contract:
 * callers use commands, never mutate returned objects. A command publishes all
 * snapshots before notifying anyone, so a subscriber can read a coherent draft.
 */
export function createProductDraftStore(initial: ProductDraft, initialBaseline: ProductDraft | null = initial) {
  let snapshot = initial;
  let baseline = initialBaseline;
  let serial = 0;
  const allocate = (): SkuUid => "draft-sku-" + (++serial);
  let ids: readonly SkuUid[] = rowsOf(initial).map(allocate);
  let rowById = new Map(ids.map((id, i) => [id, rowsOf(initial)[i]]));
  let base = baseOf(initial);
  let overview=rowsOf(initial).map(overviewOf);
  let dirty = false;
  const allListeners = new Set<Listener>(), baseListeners = new Set<Listener>();
  const idListeners = new Set<Listener>(), dirtyListeners = new Set<Listener>();
  const rowListeners = new Map<SkuUid, Set<Listener>>();
  function publish(next: ProductDraft, nextIds: readonly SkuUid[], nextDirty: boolean) {
    const previous = snapshot, previousRows = rowById;
    const nextBase = baseOf(next);
    const baseChanged = !sameDraftValue(base, nextBase);
    const idsChanged = ids !== nextIds;
    const dirtyChanged = dirty !== nextDirty;
    if(rowsOf(previous)!==rowsOf(next)||idsChanged){
      const oldById=new Map(ids.map((id,i)=>[id,overview[i]]));
      const projected=rowsOf(next).map((row,i)=>{
        const prior=oldById.get(nextIds[i]),candidate=overviewOf(row);
        return prior&&sameOverview(prior,candidate)?prior:candidate;
      });
      if(idsChanged||projected.length!==overview.length||projected.some((row,i)=>row!==overview[i]))overview=projected;
    }
    snapshot = next;
    ids = nextIds;
    rowById = new Map(ids.map((id, i) => [id, rowsOf(next)[i]]));
    if (baseChanged) base = nextBase;
    dirty = nextDirty;
    // Coalesce callbacks across subscriptions, including when multiple rows change.
    const listeners = new Set<Listener>();
    if (previous !== next) allListeners.forEach(l => listeners.add(l));
    if (baseChanged) baseListeners.forEach(l => listeners.add(l));
    if (idsChanged) idListeners.forEach(l => listeners.add(l));
    if (dirtyChanged) dirtyListeners.forEach(l => listeners.add(l));
    for (const [id, set] of rowListeners)
      if (previousRows.get(id) !== rowById.get(id)) set.forEach(l => listeners.add(l));
    listeners.forEach(l => l());
  }
  function change(next: ProductDraft, nextIds = ids) {
    if (sameDraftValue(snapshot, next) && nextIds === ids) return;
    publish(next, nextIds, baseline === null || !sameDraftValue(next, baseline));
  }
  function changeRows(rows: ListingVariant[], nextIds = ids) {
    change({ ...snapshot, listing_fields: { ...snapshot.listing_fields, variants: rows } }, nextIds);
  }
  return {
    getSnapshot: () => snapshot,
    getBaseSnapshot: () => base,
    getSkuIds: () => ids,
    getSkuOverview: () => overview,
    getSku: (id: SkuUid) => rowById.get(id),
    getDirty: () => dirty,
    subscribe: (listener: Listener) => subscribeTo(allListeners, listener),
    subscribeBase: (listener: Listener) => subscribeTo(baseListeners, listener),
    subscribeSkuIds: (listener: Listener) => subscribeTo(idListeners, listener),
    subscribeDirty: (listener: Listener) => subscribeTo(dirtyListeners, listener),
    subscribeSku(id: SkuUid, listener: Listener) {
      let set = rowListeners.get(id);
      if (!set) { set = new Set(); rowListeners.set(id, set); }
      const subscribed = set;
      subscribed.add(listener);
      return () => {
        subscribed.delete(listener);
        if (!subscribed.size && rowListeners.get(id) === subscribed) rowListeners.delete(id);
      };
    },
    // Only authoritative load/save may replace the session and its baseline.
    reset(next: ProductDraft, saved: ProductDraft | null = next) {
      baseline = saved;
      publish(next, rowsOf(next).map(allocate), false);
    },
    updateBase(update: (current: ProductDraftBase) => ProductDraftBase) {
      const next = update(base);
      const { variants } = snapshot.listing_fields;
      change({ ...next, listing_fields: { ...next.listing_fields, ...(variants === undefined ? {} : { variants }) } });
    },
    updateSku(id: SkuUid, update: (current: ListingVariant) => ListingVariant) {
      const index = ids.indexOf(id);
      if (index < 0) return false;
      const current = rowsOf(snapshot)[index], next = update(current);
      if (!sameDraftValue(current, next)) {
        const rows = rowsOf(snapshot).slice();
        rows[index] = next;
        changeRows(rows);
      }
      return true;
    },
    // A preview is bound to the exact variants snapshot it was calculated from.
    // Never apply an old plan after another row edit, removal or reorder.
    applySkuPlan(expected: readonly ListingVariant[], next: readonly ListingVariant[]) {
      const current = rowsOf(snapshot);
      if (expected !== current || next.length !== current.length) return false;
      changeRows(next.map((row, i) => sameDraftValue(row, current[i]) ? current[i] : row));
      return true;
    },
    applySkuMatrix(expected: readonly SkuOverview[], retained: {index:number; fields:ListingVariant["category_attributes"]}[], added:ListingVariant[]) {
      if(expected!==overview || retained.length+added.length>100 ||
        retained.some(({index},i)=>!ids[index] || (i>0 && retained[i-1].index>=index)))return false;
      const current=rowsOf(snapshot);
      const kept=retained.map(({index,fields})=>current[index].category_attributes===fields?current[index]:{...current[index],category_attributes:fields});
      const nextIds=retained.length===ids.length&&!added.length?ids:[...retained.map(({index})=>ids[index]),...added.map(()=>allocate())];
      changeRows([...kept,...added],nextIds);
      return true;
    },
    addSku(row: ListingVariant): SkuUid | null {
      if (ids.length >= 100) return null;
      const id = allocate();
      changeRows([...rowsOf(snapshot), row], [...ids, id]);
      return id;
    },
    removeSku(id: SkuUid) {
      const index = ids.indexOf(id);
      if (index < 0) return false;
      changeRows(rowsOf(snapshot).filter((_, i) => i !== index), ids.filter(uid => uid !== id));
      return true;
    },
    moveSku(id: SkuUid, target: number) {
      const index = ids.indexOf(id);
      if (index < 0 || !Number.isInteger(target) || target < 0 || target >= ids.length) return false;
      if (index === target) return true;
      const rows = rowsOf(snapshot).slice(), nextIds = ids.slice();
      rows.splice(target, 0, rows.splice(index, 1)[0]);
      nextIds.splice(target, 0, nextIds.splice(index, 1)[0]);
      changeRows(rows, nextIds);
      return true;
    },
  };
}
export type ProductDraftStore = ReturnType<typeof createProductDraftStore>;
