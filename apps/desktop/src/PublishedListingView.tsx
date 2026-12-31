import { CatalogCacheDetails } from "./CatalogCacheDetails";
import ListingActions from "./ListingActions";
import Icon from "./Icon";
import { listingLifecycle } from "./listingLifecycle";
import { SegmentedControl } from "./uiInteractions";
import { ProductImage } from "./ProductImage";
import { Fragment, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { hasPublishedImageRecord, publishedCardImageFallbackUrl, publishedCardImageUrl, securePictureUrl } from "./publishedImageSource";
import { expandedRowEnd, galleryColumns } from "./publishedGalleryLayout";
import PublishedListingEditor from "./PublishedListingEditor";
import CopyToOwnProductAction from "./CopyToOwnProductAction";
import ImportPublishedDraftAction from "./ImportPublishedDraftAction";
import type { CopyTaskStore } from "./copyTaskStore";
import { BatchCheckbox } from "./CopyBatchActions";
import { copyBatchEnabled } from "./stores";
import "./publishedListings.css";

export type Attribute = { id: string; name?: string; value_name?: string | null };
type Picture = { id?: string; secure_url?: string; url?: string };
type Variation = {
  id?: string | number;
  attributes?: Attribute[];
  attribute_combinations?: Attribute[];
  seller_custom_field?: string | null;
  available_quantity?: number | null;
  price?: number | null;
  picture_ids?: string[];
};
export type Listing = {
  id: string; title?: string; category_id?: string; status?: string | null; sub_status?: unknown;
  family_id?: number | string | null; siteless_family_id?: number | string | null; family_name?: string;
  detail_unavailable_at?: string; partial?: boolean; una_catalog_evidence?: string; una_catalog_observed_at?: string; user_logistic_type?: string;
  price?: number | null; currency_id?: string | null; available_quantity?: number | null;
  cbt_item_id?: string; user_product_id?: string; siteless_user_product_id?: string;
  cbt_category_path?: { original: string[]; zh?: string[] };
  secure_thumbnail?: string; pictures?: Picture[];
  seller_custom_field?: string | null; attributes?: Attribute[]; variations?: Variation[];
  tags?: string[] | null;
  description?: string;
};
type Group = { key: string; familyId?: string; members: Listing[] };
export type PublishedViewMode = "family" | "listing";
type Props = { onUpdated?:()=>void; listingGrid: boolean; onGridChange: (grid: boolean) => void; mode: PublishedViewMode; onModeChange: (mode: PublishedViewMode) => void; selectionDisabled?: boolean; copyDisabled?: boolean; items: Listing[]; selectedId: string; onSelect: (id: string) => void; site: string; logistic: string; store: string; storeLabel?: string; copyTaskStore?: CopyTaskStore; onOpenOwnProduct?: (id:string)=>void; hasUnsaved: () => boolean; allowDiscard: () => Promise<boolean>; onDirtyChange: (dirty: boolean) => void };
type SkuRow = { key: string; sku?: string; name: string; pictures: Picture[]; stock?: number | null; fromItem: Listing };

function getFamily(item: Listing): { key: string; id?: string } {
  if (item.family_id != null && String(item.family_id) !== "") {
    return { key: "family:" + String(item.family_id), id: String(item.family_id) };
  }
  if (item.siteless_family_id != null && String(item.siteless_family_id) !== "") {
    return { key: "siteless-family:" + String(item.siteless_family_id), id: String(item.siteless_family_id) };
  }
  return { key: "listing:" + item.id };
}

function getSKU(item: Listing, variation?: Variation): string | undefined {
  const sku = variation?.seller_custom_field
    || variation?.attributes?.find((a) => a.id === "SELLER_SKU")?.value_name
    || item.attributes?.find((a) => a.id === "SELLER_SKU")?.value_name
    || item.seller_custom_field || undefined;
  // Some older platform payloads copy the entire title into the custom field.
  return sku?.trim() && sku.trim() !== item.title?.trim() ? sku.trim() : undefined;
}
const optionField = /^(COLOR|MAIN_COLOR|SECONDARY_COLOR|SIZE|SIZE_GRID|MODEL|PATTERN|DESIGN)$/;
function variantName(item: Listing, variation?: Variation): string | undefined {
  const combination = variation?.attribute_combinations?.filter((a) => a.value_name);
  if (combination?.length) return combination.map((a) => a.value_name).join(" / ");
  const options = (variation?.attributes || item.attributes || []).filter((a) => optionField.test(a.id) && a.value_name);
  if (options.length) return options.map((a) => a.value_name).join(" / ");
}

function safePictures(item: Listing, ids?: string[]): Picture[] {
  const all = (item.pictures || []).filter((pic) => Boolean(securePictureUrl(pic)));
  const matched = ids?.length ? all.filter((pic) => pic.id && ids.includes(pic.id)) : [];
  const pictures = matched.length ? matched : all;
  if (!pictures.length && item.secure_thumbnail?.startsWith("https://")) {
    return [{ secure_url: item.secure_thumbnail }];
  }
  return pictures.filter((pic, index, list) =>
    list.findIndex((other) => (other.secure_url || other.url) === (pic.secure_url || pic.url)) === index);
}

function skuRows(items: Listing[]): SkuRow[] {
  return items.flatMap((item) => {
    if (!item.variations?.length) {
      return [{ key: item.id, sku: getSKU(item),
        name: variantName(item) || (items.length > 1 ? item.title?.trim() || item.id : "单规格"),
        pictures: safePictures(item), stock: item.available_quantity, fromItem: item }];
    }
    return item.variations.map((variant, index) => ({
      key: item.id + ":" + (variant.id ?? index),
      sku: getSKU(item, variant),
      name: variantName(item, variant) || "款式 " + (index + 1),
      pictures: safePictures(item, variant.picture_ids), stock: variant.available_quantity, fromItem: item,
    }));
  });
}

function thumb(item: Listing): string | undefined {
  return publishedCardImageUrl(item);
}

function pictureURL(picture: Picture): string | undefined {
  return securePictureUrl(picture);
}

function pictureDisplayURL(picture: Picture): string | undefined {
  // Preserve the fact that the platform supplied a URL even when it is unsafe;
  // ProductImage rejects it locally and reports a failed source, not "no image".
  return pictureURL(picture) ?? picture.secure_url ?? picture.url;
}

function SkuGallery({ members }: { members: Listing[] }) {
  const rows = skuRows(members);
  return <section className="published-block">
    <div className="published-block-head"><h3>款式与图片</h3><span>{rows.length} 个款式</span></div>
    <div className="published-sku-list">
      {rows.map((row) => <div className="published-sku-row" key={row.key}>
        <div className="published-sku-meta"><strong>{row.name}</strong>
          {members.length > 1 && !row.fromItem.variations?.length && row.name !== row.fromItem.id &&
            <small>刊登 {row.fromItem.id}</small>}
          {row.sku && <span>商家 SKU：{row.sku}</span>}
          <small>库存 {row.stock ?? "未获取"}</small></div>
        <div className="published-photo-scroll">
          {row.pictures.length ? row.pictures.map((pic, index) => <div className="published-photo-item" key={row.key + ":" + index}>
            <ProductImage src={pictureDisplayURL(pic)} sourcePresent={true} alt={row.name + " 图片 " + (index + 1)} retryable />
            <span>{index === 0 ? "主图" : "图片 " + (index + 1)}</span>
          </div>) : hasPublishedImageRecord(row.fromItem) ? <div className="published-photo-item">
            <ProductImage sourcePresent={true} alt={row.name + " 图片"} />
          </div> : <div className="published-no-photo">平台未返回图片</div>}
        </div>
      </div>)}
    </div>
    <p className="published-hint">SKU 无独立图片时显示刊登图片。</p>
  </section>;
}

function Detail({ onUpdated, group, selected, site, logistic, store, familyMode, onDirtyChange }: { onUpdated?:()=>void; group: Group; selected: Listing; site: string; logistic: string; store: string; familyMode: boolean; onDirtyChange: (dirty: boolean) => void }) {
  const lifecycle = listingLifecycle(selected.status, selected.sub_status, site);
  return <article className="published-detail-card">
    <header className="published-detail-header">
      <div><span className="published-eyebrow">{site} · 已刊登商品</span>
        <h2>{selected.title || selected.family_name || selected.id}</h2>
        {familyMode && <p>{group.key.startsWith("siteless-family:") ? "Siteless Family ID" : "Family ID"}：{group.familyId || "平台未返回"} · 本页 {group.members.length} 条刊登</p>}
        <p>刊登 ID：{selected.id}</p>
      </div>
      <div>
        <span className={"published-state " + (lifecycle.active ? "is-active" : "")}>平台状态（缓存）：{lifecycle.label}</span>
      </div>
    </header>
    {selected.detail_unavailable_at && <p className="published-warning">平台当前无法取得详情，下方展示上次保存的信息。</p>}
    <CatalogCacheDetails key={[store,site,logistic,selected.id].join(":")} site={site} logistic={logistic} row={selected}/>
    <SkuGallery members={[selected]}/>
    <PublishedListingEditor onUpdated={onUpdated} key={selected.id + ":" + site} listing={selected} site={site} logistic={logistic} store={store} members={group.members} onDirtyChange={onDirtyChange}/>
  </article>;
}

function CardImage({ url, fallbackUrl, sourcePresent, className = "" }: { url?: string; fallbackUrl?: string; sourcePresent?: boolean; className?: string }) {
  return <span className={"published-card-image " + className}>
    <ProductImage src={url} fallbackSrc={fallbackUrl} sourcePresent={sourcePresent} alt="" placeholder={<span>暂无图片</span>} />
  </span>;
}

const priceFormat = new Intl.NumberFormat("zh-CN", { minimumFractionDigits: 2, maximumFractionDigits: 8 });

function ListingFacts({ item, site }: { item: Listing; site: string }) {
  const state = listingLifecycle(item.status, item.sub_status, site);
  return <span className="published-facts">
    <b>{item.price == null ? "—" : [item.currency_id, priceFormat.format(item.price)].filter(Boolean).join(" ")}</b>
    <span className={item.available_quantity === 0 ? "is-empty" : ""}>库存 {item.available_quantity ?? "—"}</span>
    <span className={state.active ? "is-active" : ""}>{state.label}</span>
  </span>;
}

export default function PublishedListingView({ onUpdated, listingGrid, onGridChange, items, selectedId, onSelect, mode, onModeChange, selectionDisabled, copyDisabled, site, logistic, store, storeLabel, copyTaskStore, onOpenOwnProduct, hasUnsaved, allowDiscard, onDirtyChange }: Props) {
  const [expandedKey, setExpandedKey] = useState("");
  const [variantKey, setVariantKey] = useState("");
  const gridRef = useRef<HTMLDivElement>(null);
  const detailRef = useRef<HTMLElement>(null);
  const expansionRef = useRef<HTMLElement>(null);
  const expansionTrigger = useRef<HTMLButtonElement | null>(null);
  const expansionId = useId();
  const [columns, setColumns] = useState(1);
  const groups = useMemo<Group[]>(() => {
    const map = new Map<string, Group>();
    for (const item of items) {
      const family = mode === "family" ? getFamily(item) : { key: "listing:" + item.id };
      const group = map.get(family.key);
      if (group) group.members.push(item);
      else map.set(family.key, { key: family.key, familyId: "id" in family ? family.id : undefined, members: [item] });
    }
    return Array.from(map.values());
  }, [items, mode]);
  const rowsByGroup = useMemo(() => new Map(mode === "family" ? groups.map(group => [group.key, skuRows(group.members)] as const) : []), [groups, mode]);
  const visibleGroups = groups;
  const active = groups.find((group) => group.members.some((member) => member.id === selectedId));
  const selected = active?.members.find((item) => item.id === selectedId);
  const expanded = mode === "family" ? visibleGroups.find((group) => group.key === expandedKey) : undefined;
  const rowEnd = expandedRowEnd(visibleGroups.findIndex((group) => group === expanded), columns, visibleGroups.length);

  useLayoutEffect(() => {
    const grid = gridRef.current;
    if (!grid) return;
    // Measure the inner grid itself; .published-wall padding is outside it.
    const measure = () => setColumns(galleryColumns(grid.clientWidth));
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(grid);
    return () => observer.disconnect();
  }, []);
  useLayoutEffect(() => {
    if (detailRef.current) detailRef.current.scrollTop = 0;
  }, [selectedId]);

  useLayoutEffect(() => {
    if (expandedKey) expansionRef.current?.focus({ preventScroll: true });
  }, [expandedKey]);

  function collapseFamily() {
    setExpandedKey("");
    expansionTrigger.current?.focus({ preventScroll: true });
  }
  async function select(item: Listing, key = item.id) {
    if (selectionDisabled) return;
    if (item.id !== selectedId && hasUnsaved() && !await allowDiscard()) return;
    setVariantKey(key);
    onSelect(item.id);
  }
  async function closeDetail() {
    if (hasUnsaved() && !await allowDiscard()) return;
    onSelect("");
    setVariantKey("");
  }
  useEffect(() => {
    if (!selected) return;
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || event.repeat ||
          !detailRef.current?.getClientRects().length) return;
      const target = event.target;
      if (target instanceof Element && target.closest("dialog[open], [role=dialog], select, [role=combobox], [aria-expanded=true]")) return;
      if (document.querySelector("dialog[open], [role=dialog][aria-modal=true]")) return;
      event.preventDefault();
      closeDetail();
    };
    window.addEventListener("keydown", closeOnEscape);
    return () => window.removeEventListener("keydown", closeOnEscape);
  }, [selected, hasUnsaved, allowDiscard, onSelect]);
  async function switchMode(next: PublishedViewMode) {
    if (next === mode || (hasUnsaved() && !await allowDiscard())) return;
    onModeChange(next);
    setExpandedKey("");
    setVariantKey("");
    onSelect("");
  }

  const [checked,setChecked]=useState<string[]>([]);
  const targets=items.filter(t=>checked.includes(t.id));
  const manage=onUpdated&&mode==="listing"&&site!=="CBT"&&!!logistic;
  const compact = mode === "listing" && !listingGrid;
  return <div className="published-browser">
    <div className="published-browser-toolbar">
      <div className="published-view-switch">
        <SegmentedControl label="商品查看方式" value={mode} onChange={(next) => {
          if (next === "family" || next === "listing") switchMode(next);
        }} items={[
          { id: "family", label: "家族视图" }, { id: "listing", label: "刊登视图" },
        ]} />
      </div>
      <span className="published-browser-count">本页 {items.length} 条刊登{mode === "family" && ` · ${groups.length} 组 · 家族可能跨页`} · 已保存数据</span>
      {mode === "listing" && <SegmentedControl label="刊登布局" value={listingGrid ? "grid" : "rows"}
        onChange={next => onGridChange(next === "grid")} items={[{ id: "rows", label: "列表" }, { id: "grid", label: "图片墙" }]} />}
      {manage&&<ListingActions store={store} site={site} logistic={logistic} rows={targets} disabled={copyDisabled}
        refresh={ids=>{setChecked(old=>old.filter(id=>!ids.includes(id)));onUpdated();}}/>}
    </div>
    <div className={"published-browser-main" + (selected ? " has-detail" : "")}>
      <section className="published-wall" data-layout={compact ? "rows" : "grid"} aria-label={compact ? "刊登列表" : "商品图片墙"}>
        <div className="published-gallery-grid" ref={gridRef} style={{ gridTemplateColumns: "repeat(" + (compact ? 1 : columns) + ", minmax(0, 1fr))" }}>
          {visibleGroups.map((group, index) => {
            const item = group.members[0];
            const title = (mode === "family" ? item.family_name : item.title) || item.title || item.id;
            const rows = rowsByGroup.get(group.key) ?? [];
            const single = group.members.length === 1;
            const sku = single && (item.variations?.length ?? 0) <= 1 ? getSKU(item, item.variations?.[0]) : undefined;
            const isExpanded = expandedKey === group.key && mode === "family";
            return <Fragment key={group.key}>
              <article className={"published-gallery-card" + (group === active ? " selected" : "") + (isExpanded ? " expanded" : "")}>
                {manage&&<label><input type="checkbox" aria-label={"管理刊登 "+item.id} checked={checked.includes(item.id)} disabled={copyDisabled}
                  onChange={e=>{const add=e.target.checked;setChecked(old=>add?[...old,item.id]:old.filter(id=>id!==item.id));}}/> 管理</label>}
                {copyBatchEnabled&&mode==="listing"&&copyTaskStore&&<BatchCheckbox store={copyTaskStore}
                  source={{store_id:store,site_id:site,logistic_type:logistic,item_id:item.id}} disabled={copyDisabled}/>}
                <button type="button" className="published-cover-button" disabled={selectionDisabled} aria-pressed={group === active} onClick={() => select(item)}>
                  <CardImage key={thumb(item)} url={thumb(item)} sourcePresent={hasPublishedImageRecord(item)} fallbackUrl={publishedCardImageFallbackUrl(item, thumb(item))}/>
                  <span className="published-identity">
                    <strong className="published-card-title" title={title}>{title}</strong>
                    <span>{single ? item.id : (group.key.startsWith("siteless-family:") ? "Siteless Family " : "Family ") + group.familyId}
                      {single && (item.detail_unavailable_at ? " · 上次保存" : item.partial ? " · 信息不全" : "")}</span>
                  </span>
                  {mode === "listing" && <span className="published-sku-code" title={sku}>
                    {(item.variations?.length ?? 0) > 1 ? item.variations?.length + " 个规格" : "SKU " + (sku || "—")}
                  </span>}
                  {single && <ListingFacts item={item} site={site}/>}
                </button>
                {mode === "family" && <>
                  {rows.length === 1 ? <span className="published-single-sku" title={sku}>SKU {sku || "—"}</span> : <div className="published-variant-preview">
                    {rows.slice(0, 4).map((row) => <button type="button" key={row.key}
                      title={row.name} disabled={selectionDisabled} aria-label={"查看 " + row.name} onClick={() => select(row.fromItem, row.key)}>
                      <CardImage key={row.pictures[0] && pictureURL(row.pictures[0])}
                        url={row.pictures[0] && pictureURL(row.pictures[0])}
                        sourcePresent={hasPublishedImageRecord(row.fromItem)}
                        fallbackUrl={publishedCardImageFallbackUrl(row.fromItem, row.pictures[0] && pictureURL(row.pictures[0]))}/>
                    </button>)}
                    {rows.length > 4 && <span>+{rows.length - 4}</span>}
                  </div>}
                  <button type="button" className="published-expand-family" aria-expanded={isExpanded} aria-controls={isExpanded ? expansionId : undefined}
                    onClick={event => { expansionTrigger.current = event.currentTarget; if (isExpanded) collapseFamily(); else setExpandedKey(group.key); }}>
                    {rows.length} 个规格 · {group.members.length} 条刊登 <span aria-hidden="true">{isExpanded ? "▴" : "▾"}</span>
                  </button>
                </>}
              </article>
              {index === rowEnd && expanded && <section className="published-family-expansion" id={expansionId} ref={expansionRef} tabIndex={-1} aria-label="当前家族规格">
                <header><div><strong>{expanded.members[0].family_name || expanded.members[0].title || expanded.members[0].id}</strong>
                  <p>{expanded.familyId ? "Family " + expanded.familyId + " · " : ""}当前页 {(rowsByGroup.get(expanded.key) ?? []).length} 个规格</p></div>
                  <button type="button" onClick={collapseFamily}>收起 <Icon name="close" size={14}/></button></header>
                <div className="published-variant-grid">
                  {(rowsByGroup.get(expanded.key) ?? []).map((row) => <button type="button" key={row.key}
                    className={"published-variant-card" + (selectedId === row.fromItem.id && (variantKey === row.key || variantKey === row.fromItem.id && !row.fromItem.variations?.length) ? " selected" : "")}
                    disabled={selectionDisabled} onClick={() => select(row.fromItem, row.key)} title={row.name}>
                    <CardImage key={row.pictures[0] && pictureURL(row.pictures[0])} url={row.pictures[0] && pictureURL(row.pictures[0])} sourcePresent={hasPublishedImageRecord(row.fromItem)}/>
                    <strong>{row.name}</strong><small>{row.sku || row.fromItem.id} · 库存 {row.stock ?? "—"}</small>
                  </button>)}
                </div>
                {expanded.members.some((member) => member.variations?.length) && <p className="published-hint">同一传统刊登内的多个规格共用刊登级详情和本地草稿。</p>}
              </section>}
            </Fragment>;
          })}
        </div>
        {visibleGroups.length === 0 && <p className="published-empty">当前页没有匹配的商品。</p>}
      </section>
      {active && selected && <aside className="published-detail-wrap" ref={detailRef} aria-label="商品详情">
        <div className="published-detail-toolbar"><strong>商品详情</strong>
          <div className="published-detail-actions">{onOpenOwnProduct&&site!=="CBT"&&logistic&&<ImportPublishedDraftAction key={"draft:"+store+":"+site+":"+logistic+":"+selected.id}
            store={store} site={site} logistic={logistic} item={selected.id} disabled={!!copyDisabled}
            onOpenProduct={onOpenOwnProduct}/>}
          {copyTaskStore&&onOpenOwnProduct&&<CopyToOwnProductAction key={store+":"+site+":"+logistic+":"+selected.id} taskStore={copyTaskStore}
            selection={{store_id:store,site_id:site,logistic_type:logistic,item_id:selected.id}}
            sourceTitle={selected.title||selected.family_name||selected.id} storeLabel={storeLabel??store}
            disabled={!!copyDisabled} onOpenProduct={onOpenOwnProduct}/>}
          <button type="button" aria-label="关闭商品详情" title="关闭商品详情 (Esc)" onClick={closeDetail}>关闭 <Icon name="close" size={14}/></button></div></div>
        <Detail onUpdated={onUpdated} key={selected.id + ":" + site} group={active} selected={selected} site={site} logistic={logistic} store={store}
          familyMode={mode === "family"} onDirtyChange={onDirtyChange}/>
      </aside>}
    </div>
  </div>;
}
