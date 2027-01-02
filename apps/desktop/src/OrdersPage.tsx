import { useConfirmation } from "./uiInteractions";
import { visibleStoreMarkets } from "./storeSiteVisibility";
import { StoreSitePreferenceStatus, useStoreSitePreferences } from "./StoreSitePreferences";
import Icon from "./Icon";
import { authLifetime } from "./auth";
import { invoke, isTauri } from "@tauri-apps/api/core";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { cachedStores, listStores, watchStoreList, StoreRequestError, type AfterSalesConversation, type StoreConnection } from "./stores";
import {
  hasProcurement, getOrder, getOrderSyncState, listShipmentRefreshCandidates, listOrders, searchOrders, orderRecordScope, orderRecordKey, orderDate, orderUSD, officialTrackingURL,
  OrderRequestError, refreshOrderImage, refreshOneOrder, refreshOrderLogistics, resetOrderCursor, skipOrder, syncOrders,
  shouldApplyOrderRefresh, shouldStopLogisticsBatch, displayOrderStatus, orderBusinessStatus, orderStatusLabel, orderVariationText, shipmentStatusLabel,
  type OrderPage, type OrderProgress, type OrderRecord, type OrderReview, type OrderScope, type OrderSyncState,
} from "./orders";
import { emptySourcing, loadPurchase, savePurchase, type OrderPurchase, type ManualSourcing } from "./orderPurchases";
import OrderProfitCard from "./OrderProfitCard";
import TranslatedOrderTitle, { useOrderTitleTranslations } from "./TranslatedOrderTitle";
import { useOperationFeedback } from "./operationFeedbackContext";
import { DesktopToolbarScope, toolbarStoreLabel } from "./DesktopToolbar";
import { Button, Checkbox, Input, Select } from "./ui";
import { storeDisplayName } from "./storeDisplayName";
import { SITE_NAMES, logisticLabel, marketplaceScopeLabel } from "./marketplaceLabels";
import OrderEvidence from "./OrderEvidence";
import OrderPurchaseProductDialog,{type OrderProductSelection} from "./OrderPurchaseProductDialog";
import {copyVerifiedOrderImage,copyOrderText,trustedOrderImage,verifiedOriginalDimensions} from "./orderImageClipboard";
import "./orders.css";

const PAGE_SIZE = 20;
// Account-lifetime only: navigating away does not discard explicit scope,
// and a new login signal never inherits another account's selection.
const orderScopeBySession=new WeakMap<AbortSignal,{store:string;scope:string}>();
const FILTERS = [
  { value: "", label: "全部订单" },
  { value: "business_unpurchased", label: "未采购" },
  { value: "business_purchased", label: "已采购" },
  { value: "business_shipped", label: "已发货" },
  { value: "business_delivered", label: "已签收" },
  { value: "business_cancelled", label: "已取消" },
  { value: "business_refunded", label: "已退款" },
  { value: "business_logistics_exception", label: "物流异常" },
];
const REVIEW_LABELS: Record<string, string> = {
  invalid_detail: "平台订单详情字段异常",
  detail_not_found: "搜索到订单，但详情接口返回 404",
};
type BeginSync = () => (() => void) | undefined;

function displayError(error: unknown) {
  if (error instanceof Error && error.name === "AbortError") return "已停止操作，请刷新以确认服务端最终状态";
  if (error instanceof Error && error.name === "TimeoutError") return "请求超时，请刷新后继续";
  return error instanceof Error ? error.message : "订单请求失败";
}
function orderCount(order: OrderRecord) {
  return order.order_items_review_required ? "件数待核实" : order.order_items.reduce((sum, item) => sum + item.quantity, 0) + " 件";
}
export function safeOrderStatus(order: OrderRecord) {
  // Presentation only: keep business status, labels, filters and finance unchanged.
  const status = orderBusinessStatus(order);
  switch (status) {
    case "delivered": return "paid";
    case "cancelled": case "refunded": case "logistics_exception":
    case "shipped": case "unpurchased": case "purchased": return status;
    default: return "other";
  }
}
// The absolute cutoff is in China time; the countdown uses epoch milliseconds.
// Never infer that a shipment was dispatched from the Shipment ID or deadline.
export function dispatchDeadlineLabel(order: OrderRecord, now = Date.now(), logistic = "") {
  if (["cancelled", "cancellation_requested", "refunded"].includes(order.status))
    return { date: "不适用", countdown: "不适用", hint: orderStatusLabel(order.status), state: "neutral" };
  if (logistic.toLowerCase() === "fulfillment" || logistic.toLowerCase() === "fulfilment")
    return { date: "不适用", countdown: "不适用", hint: "Fulfillment 不适用", state: "neutral" };
  if (!order.shipment_id)
    return { date: "无平台物流", countdown: "无平台物流", hint: "", state: "neutral" };
  const currentShipment = order.shipment?.shipment_id === order.shipment_id ? order.shipment : undefined;
  if (currentShipment && (["shipped", "delivered", "not_delivered"].includes(currentShipment.status) ||
      (currentShipment.status === "cancelled" && currentShipment.shipped_at))) {
    return { date: order.dispatch_deadline ? orderDate(order.dispatch_deadline) : "暂无截止时间",
      countdown: currentShipment.status === "delivered" ? "已签收" : "已发货",
      hint: ["not_delivered", "cancelled"].includes(currentShipment.status) ? shipmentStatusLabel(currentShipment) : "", state: "neutral" };
  }
  if (currentShipment?.status === "cancelled")
    return { date: order.dispatch_deadline ? orderDate(order.dispatch_deadline) : "暂无截止时间",
      countdown: "物流已取消", hint: "请核实订单及物流", state: "neutral" };
  if (order.dispatch_sla_status === "unavailable")
    return { date: "待核实", countdown: "待核实", hint: "官方 SLA 暂不可用", state: "neutral" };
  if (!order.dispatch_deadline) {
    if (order.dispatch_sla_status === "delayed")
      return { date: "暂无截止时间", countdown: "平台标记逾期", hint: "请核实是否已发货", state: "late" };
    const checked = Boolean(order.dispatch_checked_at);
    return {
      date: checked ? "暂无截止时间" : "待获取",
      countdown: checked ? "暂无截止时间" : "待获取",
      hint: checked ? "官方未提供，请后台核实" : "等待后台更新，可手动核验",
      state: "neutral",
    };
  }
  const date = new Date(order.dispatch_deadline);
  if (!Number.isFinite(date.getTime()))
    return { date: "时间格式异常", countdown: "时间格式异常", hint: "请重新获取", state: "neutral" };
  const dateLabel = orderDate(order.dispatch_deadline);
  const remaining = date.getTime() - now;
  const platformLate = order.dispatch_sla_status === "delayed";
  const hours = Math.floor(remaining / 3_600_000);
  const countdown = platformLate ? "平台标记逾期"
    : remaining <= 0 ? "已逾期"
      : remaining < 3_600_000 ? "不足1小时"
        : remaining < 86_400_000 ? "剩余" + Math.floor(remaining / 3_600_000) + "小时"
          : "剩余" + Math.floor(hours / 24) + "天" + (hours % 24) + "小时";
  const hint = platformLate || remaining <= 0 ? "请核实是否已发货" : "";
  // Red only in the final 24 hours (and for overdue/officially delayed).
  const state = platformLate || remaining < 86_400_000 ? "late" : "neutral";
  return { date: dateLabel, countdown, hint, state };
}
function OrderMargin({order}: {order: OrderRecord}) {
  const value = order.expected_margin_percent;
  const known = order.status === "paid" && typeof value === "string" && /^-?\d+(?:\.\d+)?$/.test(value);
  return <small className="orders-margin" data-loss={known && value.startsWith("-")}
    title="预计利润 ÷ 预计净回款，非实际结算。详见订单详情。">
    预计利润率 <b>{known ? value + "%" : order.status === "paid" ? "待核算" : "—"}</b>
  </small>;
}

function DispatchCountdown({ order, now, logistic }: {
  order: OrderRecord; now: number; logistic: string;
}) {
  const result = dispatchDeadlineLabel(order, now, logistic);
  return <div className={"orders-dispatch orders-dispatch-" + result.state}
    title={order.dispatch_checked_at ? "官方 SLA 最近核验（北京时间）：" + orderDate(order.dispatch_checked_at) : "此订单尚未读取官方发货 SLA"}>
    <strong>{result.countdown}</strong>
    {order.dispatch_deadline && result.date !== "—" && !["不适用", "时间格式异常", "无平台物流"].includes(result.date) &&
      !["已发货", "已签收"].includes(result.countdown) && <small title="北京时间">截止：{result.date}</small>}
    {result.hint && <small>{result.hint}</small>}
  </div>;
}
function ProductThumbnail({ src, originalSrc, originalSize, title, size = "list", onOpen, onNotice }: {
  src?: string; originalSrc?:string; originalSize?:string; title: string; size?: "list" | "detail"; onOpen?:()=>void; onNotice:(message:string)=>void;
}) {
  const [failed, setFailed] = useState(false);
  const [menu,setMenu]=useState<{left:number;top:number}|null>(null);
  const [manualLink,setManualLink]=useState(false);
  useEffect(() => {setFailed(false);setMenu(null);}, [src,originalSrc,originalSize]);
  const original=trustedOrderImage(originalSrc)&&verifiedOriginalDimensions(originalSize)?originalSrc:undefined;
  const copyImage=async()=>{
    try{await copyVerifiedOrderImage(original,originalSize);setMenu(null);onNotice("已复制平台最大尺寸主图。");}
    catch{setManualLink(true);onNotice("无法核实或复制原图，请手动复制原图链接后打开；未使用缩略图。");}
  };
  const copyLink=async()=>{
    if(original&&await copyOrderText(original)){setMenu(null);onNotice("已复制原图链接。");}
    else{setManualLink(true);onNotice("复制链接失败，请手动选择链接文字。");}
  };
  return <span className="orders-image-control" onBlur={event=>{if(!event.currentTarget.contains(event.relatedTarget))setMenu(null);}} onKeyDown={event=>{if(event.key==="Escape")setMenu(null);}}>
    <button type="button" className={"orders-image orders-image-" + size} aria-label="查看商品详情" onClick={onOpen}
      disabled={!onOpen} onContextMenu={event=>{event.preventDefault();setManualLink(false);setMenu({left:Math.max(4,Math.min(event.clientX,window.innerWidth-270)),top:Math.max(4,Math.min(event.clientY,window.innerHeight-152))});}}>
      {trustedOrderImage(src) && !failed
        ? <img src={src} loading="lazy" decoding="async" referrerPolicy="no-referrer" alt={title ? "商品主图：" + title : "商品主图"} onError={() => setFailed(true)} />
        : <span className="orders-image-placeholder" aria-label="暂无商品主图">暂无图片</span>}
    </button>
    {menu&&<span className="orders-image-menu" style={menu} role="group" aria-label="商品主图操作">
      <button autoFocus type="button" disabled={!original} onClick={()=>void copyImage()}>复制主图原图</button>
      <button type="button" disabled={!original} onClick={()=>void copyLink()}>复制原图链接</button>
      {manualLink&&original&&<input readOnly value={original} aria-label="手动复制原图链接" onFocus={event=>event.currentTarget.select()}/>}
      {!original&&<small>原图未核实，不复制缩略图</small>}
    </span>}
  </span>;
}

export default function OrdersPage({ beginSync, installingUpdate, visible = true, onOpenStoreSettings, onOpenAfterSales }: {
  beginSync: BeginSync;
  installingUpdate: boolean;
  visible?: boolean;
  onOpenStoreSettings: () => void;
  onOpenAfterSales?: (value: AfterSalesConversation) => void;
}) {
  const { hidden } = useStoreSitePreferences();
  const [stores, setStores] = useState<StoreConnection[]>(() => cachedStores() ?? []);
  const [storeError, setStoreError] = useState("");
  const [lifetime]=useState(authLifetime);
  const [storeChoice, setStoreChoice] = useState(()=>orderScopeBySession.get(lifetime)?.store??"all");
  const [scopeChoice, setScopeChoice] = useState(()=>orderScopeBySession.get(lifetime)?.scope??"all");
  useLayoutEffect(()=>{
    if(!lifetime.aborted)orderScopeBySession.set(lifetime,{store:storeChoice,scope:scopeChoice});
  },[lifetime,storeChoice,scopeChoice]);
  const [statusFilter, setStatusFilter] = useState("");
  const [searchText, setSearchText] = useState("");
  const [activeQuery, setActiveQuery] = useState("");
  const reloadStores = useCallback(async () => {
    setStoreError("");
    try {
      // Read the latest store/token state; a cached status may have changed
      // after a connection check, OAuth callback, or another page's action.
      const items = await listStores(true);
      setStores(items);
    } catch (error) {
      setStoreError(displayError(error));
    }
  }, []);

  useEffect(() => {
    // Keep the order page in sync when Store Management renews or changes
    // a connection. This does not start or repeat an order synchronization.
    const unsubscribe = watchStoreList(setStores);
    void reloadStores();
    return unsubscribe;
  }, [reloadStores]);

  const availableStores = useMemo(() =>
    stores.filter((store) => store.status !== "disconnected" &&
      store.marketplaces_status === "verified" && store.marketplaces.length > 0), [stores]);
  const allStores = storeChoice === "all" || !availableStores.some(item=>item.id===storeChoice);
  const store = allStores ? undefined : availableStores.find((item) => item.id === storeChoice);
  const marketplaces = useMemo(() => {
    if (!allStores) return store ? visibleStoreMarkets(hidden, store.id, store.marketplaces) : [];
    const unique = new Map<string, StoreConnection["marketplaces"][number]>();
    for (const item of availableStores) for (const market of visibleStoreMarkets(hidden, item.id, item.marketplaces))
      unique.set(market.site_id + "|" + market.logistic_type, market);
    return [...unique.values()];
  }, [allStores, store, availableStores, hidden]);
  const hasMarkets = allStores ? availableStores.length > 0 : !!store?.marketplaces.length;
  const choiceIsVisible = marketplaces.some((m) => m.site_id + "|" + m.logistic_type === scopeChoice);
  const scopeKey = !hasMarkets ? "" : scopeChoice === "all" || allStores && !scopeChoice ? "all"
    : choiceIsVisible ? scopeChoice
      : !scopeChoice && marketplaces[0] ? marketplaces[0].site_id + "|" + marketplaces[0].logistic_type : "all";
  useEffect(() => {
    if (hasMarkets && scopeChoice && scopeChoice !== "all" && !choiceIsVisible) setScopeChoice("all");
  }, [choiceIsVisible, hasMarkets, scopeChoice]);
  const selectedMarket = marketplaces.find((m) => m.site_id + "|" + m.logistic_type === scopeKey);
  const scope = useMemo<OrderScope | null>(() => store && selectedMarket
    ? { storeId: store.id, site: selectedMarket.site_id, logistic: selectedMarket.logistic_type } : null,
    [store?.id, selectedMarket?.site_id, selectedMarket?.logistic_type]);

  // Keep native scope controls outside the keyed data subtree. Switching a
  // scope must abort the old business work without destroying keyboard focus.
  const storeFilter = allStores ? "all" : store?.id ?? "";
  return <>
    <DesktopToolbarScope visible={visible} inlineClassName="orders-filters orders-scope-inline">
      <label><span>店铺</span>
        <Select size="compact" aria-label="订单店铺" value={storeFilter} onChange={(event) => { const id = event.target.value; setStoreChoice(id); setScopeChoice(id === "all" ? "all" : ""); }}>
          {availableStores.length > 0 && <option value="all">所有店铺</option>}
          {availableStores.map((item) => <option key={item.id} value={item.id}>{toolbarStoreLabel(item)}</option>)}
        </Select>
      </label>
      <label><span>站点 / 物流模式</span>
        <Select size="compact" aria-label="站点和物流模式" value={scopeKey} onChange={(event) => setScopeChoice(event.target.value)}>
          {hasMarkets && <option value="all">所有站点</option>}
          {marketplaces.map((market) => <option key={market.site_id + market.logistic_type} value={market.site_id + "|" + market.logistic_type}>
            {marketplaceScopeLabel(market.site_id, market.logistic_type)}
          </option>)}
        </Select>
      </label>
    </DesktopToolbarScope>
    <StoreSitePreferenceStatus />
    <ScopedOrders key={JSON.stringify([scope, selectedMarket?.user_id, scopeKey, allStores])}
    scope={scope} scopeKey={scopeKey} store={store} stores={availableStores} storeError={storeError}
    statusFilter={statusFilter} setStatusFilter={setStatusFilter}
    searchText={searchText} setSearchText={setSearchText} activeQuery={activeQuery} setActiveQuery={setActiveQuery}
    storeFilter={storeFilter}
    siteFilter={scopeKey === "all" ? "*" : selectedMarket?.site_id ?? "*"}
    logisticFilter={scopeKey === "all" ? "*" : selectedMarket?.logistic_type ?? "*"}
    marketplaces={marketplaces}
    selectScope={setScopeChoice}
    beginSync={beginSync} installingUpdate={installingUpdate} visible={visible}
    reloadStores={reloadStores} onOpenStoreSettings={onOpenStoreSettings} onOpenAfterSales={onOpenAfterSales} />
  </>;
}

function ScopedOrders({ scope, scopeKey, store, stores, storeError, statusFilter, setStatusFilter,
  searchText, setSearchText, activeQuery, setActiveQuery, storeFilter, siteFilter, logisticFilter, marketplaces,
  selectScope, beginSync, installingUpdate, visible, reloadStores, onOpenStoreSettings, onOpenAfterSales }: {
  scope: OrderScope | null;
  scopeKey: string;
  store: StoreConnection | undefined;
  stores: StoreConnection[];
  storeError: string;
  statusFilter: string;
  setStatusFilter: (value: string) => void;
  searchText: string;
  setSearchText: (value: string) => void;
  activeQuery: string;
  setActiveQuery: (value: string) => void;
  storeFilter: string;
  siteFilter: string;
  logisticFilter: string;
  marketplaces: StoreConnection["marketplaces"];
  selectScope: (key: string) => void;
  beginSync: BeginSync;
  installingUpdate: boolean;
  visible: boolean;
  reloadStores: () => Promise<void>;
  onOpenStoreSettings: () => void;
  onOpenAfterSales?: (value: AfterSalesConversation) => void;
}) {
  const ask = useConfirmation(scopeKey);
  const manualProtected = (target:OrderScope|null|undefined) => !!target && stores.some(row=>row.id===target.storeId&&(row.read_only_protection===true||row.operations_enabled===false));
  const feedback = useOperationFeedback();
  const feedbackScope = JSON.stringify([scope, storeFilter, siteFilter, logisticFilter]);
  const mounted = useRef(false);
  const [purchaseLink, setPurchaseLink] = useState<"" | "linked" | "unlinked">("");
  const [offset, setOffset] = useState(0);
  const [nonce, setNonce] = useState(0);
  const [page, setPage] = useState<OrderPage>({ items: [], has_more: false });
  const translatedTitles = useOrderTitleTranslations(page.items, scope, visible);
  const [loading, setLoading] = useState(false);
  const [imageBusy, setImageBusy] = useState(false);
  const [listError, setListError] = useState("");
  const [selectedId, setSelectedId] = useState("");
  const selectedIdRef = useRef(selectedId);
  useLayoutEffect(() => { selectedIdRef.current = selectedId; }, [selectedId]);
  const [purchaseSelectedId, setPurchaseSelectedId] = useState("");
  const detailDialogRef = useRef<HTMLDialogElement>(null);
  const purchaseDialogRef = useRef<HTMLDialogElement>(null);
  const [detail, setDetail] = useState<OrderRecord | null>(null);
  const billingCooldown = useRef({until:0});
  const [detailError, setDetailError] = useState("");
  const [trackingError, setTrackingError] = useState("");
  const [trackingProvider, setTrackingProvider] = useState<"track718" | "17track">("track718");
  const [detailLoading, setDetailLoading] = useState(false);
  const [selectedRowScope, setSelectedRowScope] = useState<OrderScope | null>(null);
  const conversationScope = selectedRowScope ?? scope;
  const conversationStore = stores.find(s => s.id === conversationScope?.storeId &&
    s.status === "connected" && s.marketplaces_status === "verified");
  const conversationSellers = Array.from(new Set(conversationStore?.marketplaces
    .filter(m => m.site_id === conversationScope?.site && m.logistic_type === conversationScope?.logistic)
    .map(m => String(m.user_id)) ?? []));
  const orderConversation = detail?.order_id === selectedId && detail?.pack_id && conversationScope &&
    conversationSellers.length === 1 && /^[1-9][0-9]{0,29}$/.test(conversationSellers[0])
    ? { storeId: conversationScope.storeId, siteId: conversationScope.site, sellerId: conversationSellers[0], packId: detail.pack_id }
    : null;
  const billingKey = detail ? JSON.stringify([orderRecordKey(detail, selectedRowScope ?? scope), detail.last_updated, detail.shipment_id]) : "";
  const updateMargin = useCallback((order: OrderRecord, target: OrderScope, margin: string | null) => {
    const key = orderRecordKey(order, target);
    setPage(previous => ({ ...previous, items: previous.items.map(row =>
      orderRecordKey(row, scope) === key && row.last_updated === order.last_updated && row.status === order.status
        ? { ...row, expected_margin_percent: margin } : row) }));
  }, [scope]);
  const [purchaseRowScope, setPurchaseRowScope] = useState<OrderScope | null>(null);
  const [running, setRunning] = useState(false);
  const [logisticsAction, setLogisticsAction] = useState<"sla" | "shipment" | null>(null);
  const [slaProgress, setSLAProgress] = useState("");
  const [actionBusy, setActionBusy] = useState(false);
  const [notice, setNotice] = useState("");
  const [productSelection,setProductSelection]=useState<OrderProductSelection|null>(null);
  useEffect(()=>{if(!visible)setProductSelection(null);},[visible]);
  const openProduct=(order:OrderRecord,line:OrderProductSelection["line"]|undefined)=>{
    const target=orderRecordScope(order,order===detail?selectedRowScope??scope:scope);
    if(!line||!target){setNotice("订单商品身份无法核实。");return;}
    setProductSelection({orderId:order.order_id,scope:target,line});
  };
  const [review, setReview] = useState<OrderReview | null>(null);
  const [syncState, setSyncState] = useState<OrderSyncState | null>(null);
  const [purchase, setPurchase] = useState<OrderPurchase | null>(null);
  const [trackingEnabled,setTrackingEnabled] = useState(false);
  const [purchaseNumber, setPurchaseNumber] = useState("");
  const [purchaseCost, setPurchaseCost] = useState("");
  const [warehouseAddress, setWarehouseAddress] = useState("");
  const [warehouseOptions, setWarehouseOptions] = useState<string[]>([]);
  const [purchaseTracking, setPurchaseTracking] = useState("");
  const [purchaseBusy, setPurchaseBusy] = useState(false);
  const [purchaseLines, setPurchaseLines] = useState<OrderRecord["order_items"]>([]);
  const [savedSourcing, setSavedSourcing] = useState<ManualSourcing>();
  const [sourcing, setSourcing] = useState(emptySourcing);
  const pendingSource = !purchase && !purchaseNumber.trim() && !purchaseTracking.trim() && !purchaseCost.trim() &&
    !warehouseAddress.trim() && !sourcing.freight_cny.trim() && !!(sourcing.supplier.trim() || sourcing.offer_url.trim());
  const [purchaseReady, setPurchaseReady] = useState(false);
  const sourcingDisabled = !purchaseReady || purchaseBusy || manualProtected(purchaseRowScope ?? scope) ||
    (!!purchase && !purchase.purchase_order_id && !trackingEnabled);
  const [refreshingOrder, setRefreshingOrder] = useState(false);
  const [purchaseError, setPurchaseError] = useState("");
  const [purchaseMessage, setPurchaseMessage] = useState("");
  const syncAbort = useRef<AbortController | null>(null);
  const slaAbort = useRef<AbortController | null>(null);
  const imageAbort = useRef<AbortController | null>(null);
  const loadedImageView = useRef("");
  const autoImageView = useRef("");
  const autoImageController = useRef<AbortController | null>(null);
  const imageAttempts = useRef(new Map<string, AbortController>());
  const imageView = JSON.stringify([scope?.storeId, scope?.site, scope?.logistic,
    storeFilter, siteFilter, logisticFilter, activeQuery, statusFilter, purchaseLink, offset, nonce]);
  const orderRefreshAbort = useRef<AbortController | null>(null);
  const listAbort = useRef<AbortController | null>(null);

  const reviewAbort = useRef<AbortController | null>(null);
  const purchaseRequest = useRef<AbortController | null>(null);
  const [hxyEnabled, setHxyEnabled] = useState(false);
  const [buyerEnabled, setBuyerEnabled] = useState(false);
  const [purchaseReload, setPurchaseReload] = useState(0);
  const [clockNow, setClockNow] = useState(() => Date.now());

  useEffect(() => {
    const updateClock = () => setClockNow(Date.now());
    const interval = window.setInterval(updateClock, 60_000);
    window.addEventListener("focus", updateClock);
    document.addEventListener("visibilitychange", updateClock);
    return () => {
      window.clearInterval(interval);
      window.removeEventListener("focus", updateClock);
      document.removeEventListener("visibilitychange", updateClock);
    };
  }, []);

  useLayoutEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      syncAbort.current?.abort();
      imageAbort.current?.abort();
      slaAbort.current?.abort();
      orderRefreshAbort.current?.abort();
      reviewAbort.current?.abort();
    };
  }, []);

  // Closing or switching orders invalidates the previous detail refresh.
  useLayoutEffect(() => {
    orderRefreshAbort.current?.abort();
    orderRefreshAbort.current = null;
    setRefreshingOrder(false);
  }, [selectedId, selectedRowScope?.storeId, selectedRowScope?.site, selectedRowScope?.logistic,
    scope?.storeId, scope?.site, scope?.logistic]);

  const loadRows = useCallback(() => setNonce((x) => x + 1), []);
  const closeOrder = () => { setSelectedId(""); setSelectedRowScope(null); };
  const closePurchase = async () => {
    if (purchaseBusy) return;
    if (purchaseReady && (purchaseNumber !== (purchase?.purchase_order_id ?? "") ||
        purchaseCost !== (purchase?.cost_cny ?? "") ||
        warehouseAddress !== (purchase?.warehouse_address ?? "") ||
        purchaseTracking !== (purchase?.purchase_tracking_number ?? "") || (savedSourcing && sourcing !== savedSourcing)) &&
        !await ask("采购信息尚未保存，确定关闭采购窗口吗？", "放弃采购修改", true)) return;
    setPurchaseSelectedId("");
    setPurchaseRowScope(null);
  };
  const openPurchase = (id: string, targetScope: OrderScope | null = scope) => {
    setSelectedId("");
    setSelectedRowScope(null);
    setPurchaseRowScope(targetScope);
    setPurchaseSelectedId(id);
  };
  useLayoutEffect(() => {
    const dialog = detailDialogRef.current;
    if (!dialog) return;
    if (selectedId && !dialog.open) dialog.showModal();
    if (!selectedId && dialog.open) dialog.close();
  }, [selectedId]);
  useLayoutEffect(() => {
    const dialog = purchaseDialogRef.current;
    if (!dialog) return;
    if (purchaseSelectedId && !dialog.open) dialog.showModal();
    if (!purchaseSelectedId && dialog.open) dialog.close();
  }, [purchaseSelectedId]);
  // Server cursor and Review survive page refresh and process restarts.
  useEffect(() => {
    const controller = new AbortController();
    if (!scope || !visible) return () => controller.abort();
    void getOrderSyncState(scope, controller.signal).then((state) => {
      if (controller.signal.aborted) return;
      setSyncState(state);
      if (state.review) setReview(state.review);
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setNotice("无法读取订单同步位置：" + displayError(error));
    });
    return () => controller.abort();
  }, [scope, nonce, visible]);

  useEffect(() => {
    const controller = new AbortController();
    if (!visible) return () => controller.abort();
    listAbort.current = controller;
    const release = () => {
      if (listAbort.current === controller) {
        listAbort.current = null;
        setLoading(false);
      }
    };
    const global = !scope || activeQuery !== "";
    if (!storeFilter || !stores.length) {
      setPage({ items: [], has_more: false });
      release();
      return () => controller.abort();
    }
    setLoading(true);
    setListError("");
    const requestedSite = /^\d{1,30}$/.test(activeQuery) ? "*" : siteFilter;
    const read = global
      ? searchOrders(storeFilter, requestedSite, requestedSite === "*" ? "*" : logisticFilter,
          activeQuery, statusFilter, purchaseLink, offset, controller.signal)
      : listOrders(scope, statusFilter, purchaseLink, offset, controller.signal);
    void read.then((value) => {
      if (controller.signal.aborted) return;
      if (global && /^\d{1,30}$/.test(activeQuery) && scopeKey !== "all" &&
        value.items.some((record) => record.site_id !== siteFilter ||
          record.logistic_type !== logisticFilter)) {
        selectScope("all");
        return;
      }
      // A state change can empty the last filtered page. Return to the preceding page.
      if (statusFilter && offset > 0 && !value.items.length) {
        setOffset(Math.max(0, offset - PAGE_SIZE));
        return;
      }
      loadedImageView.current = imageView;
      setPage(value);
    }).catch((error: unknown) => {
      if (controller.signal.aborted) return;
      setListError(displayError(error));
      setPage({ items: [], has_more: false });
    }).finally(release);
    return () => { controller.abort(); release(); };
  }, [scope?.storeId, scope?.site, scope?.logistic, storeFilter, siteFilter, logisticFilter,
    stores.length, activeQuery, scopeKey, statusFilter, purchaseLink, offset, nonce, imageView, visible]);

  // Only read the server's local order cache while the idle first page is
  // visible. Do not reload the manual sync cursor, trigger an official search,
  // interrupt a detail/purchase dialog, or restart automatic image requests.
  useEffect(() => {
    if (!visible || !storeFilter || !stores.length || offset !== 0 || activeQuery ||
        loading || running || imageBusy || logisticsAction || actionBusy || refreshingOrder ||
        selectedId || purchaseSelectedId || purchaseBusy || installingUpdate) return;
    let stopped = false;
    let request: AbortController | undefined;
    const refresh = async () => {
      if (stopped || document.hidden || request || loadedImageView.current !== imageView ||
          autoImageView.current !== imageView) return;
      const current = new AbortController();
      request = current;
      try {
        const value = scope
          ? await listOrders(scope, statusFilter, purchaseLink, 0, current.signal)
          : await searchOrders(storeFilter, siteFilter, siteFilter === "*" ? "*" : logisticFilter,
              "", statusFilter, purchaseLink, 0, current.signal);
        if (!stopped && !current.signal.aborted && !document.hidden) {
          setPage(previous => JSON.stringify(previous) === JSON.stringify(value) ? previous : value);
          setListError("");
        }
      } catch {
        // A failed background read leaves the last visible snapshot intact.
      } finally {
        if (request === current) request = undefined;
      }
    };
    const timer = window.setInterval(() => void refresh(), 30_000);
    const visibilityChanged = () => { if (document.hidden) request?.abort(); };
    document.addEventListener("visibilitychange", visibilityChanged);
    return () => {
      stopped = true;
      window.clearInterval(timer);
      request?.abort();
      document.removeEventListener("visibilitychange", visibilityChanged);
    };
  }, [visible, scope, storeFilter, siteFilter, logisticFilter, stores.length, offset, activeQuery,
    statusFilter, purchaseLink, loading, running, imageBusy, logisticsAction, actionBusy,
    refreshingOrder, selectedId, purchaseSelectedId, purchaseBusy, installingUpdate, imageView]);

  useLayoutEffect(() => {
    const controller = new AbortController();
    setDetail(null);
    setDetailError("");
    setTrackingError("");
    const target = selectedRowScope ?? scope;
    if (!target || !selectedId) {
      setDetailLoading(false);
      return () => controller.abort();
    }
    setDetailLoading(true);
    void getOrder(target, selectedId, controller.signal).then((result) => {
      if (!controller.signal.aborted) setDetail(result);
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setDetailError(displayError(error));
    }).finally(() => {
      if (!controller.signal.aborted) setDetailLoading(false);
    });
    return () => controller.abort();
  }, [scope?.storeId, scope?.site, scope?.logistic,
    selectedRowScope?.storeId, selectedRowScope?.site, selectedRowScope?.logistic, selectedId, nonce]);

  useLayoutEffect(() => {
    const controller = new AbortController();
    purchaseRequest.current = controller;
    setTrackingEnabled(false);
    setPurchaseReady(false);
    setPurchaseBusy(false);
    setPurchase(null);
    setPurchaseNumber("");
    setPurchaseCost("");
    setWarehouseAddress("");
    setPurchaseTracking("");
    setPurchaseLines([]);
    setSourcing(emptySourcing);
    setSavedSourcing(undefined);
    setWarehouseOptions([]);
    setPurchaseError("");
    setPurchaseMessage("");
    const target = purchaseRowScope ?? scope;
    if (!target || !purchaseSelectedId) return () => controller.abort();
    void Promise.all([loadPurchase(target, purchaseSelectedId, controller.signal),
      getOrder(target, purchaseSelectedId, controller.signal)]).then(([value, order]) => {
      if (controller.signal.aborted) return;
      if (order.order_id !== purchaseSelectedId) throw new Error("采购订单身份不一致，请重新读取");
      setPurchaseLines(order.order_items);
      setSavedSourcing(value.sourcing);
      setSourcing(value.sourcing ?? emptySourcing);
      setTrackingEnabled(value.tracking_purchase_enabled===true && !value.purchase?.purchase_order_id);
      setHxyEnabled(value.hxy_enabled === true);
      setBuyerEnabled(value.buyer_read_enabled === true);
      setPurchase(value.purchase);
      setPurchaseNumber(value.purchase?.purchase_order_id ?? "");
      setPurchaseCost(value.purchase?.cost_cny ?? "");
      setWarehouseAddress(value.purchase?.warehouse_address ?? "");
      setPurchaseTracking(value.purchase?.purchase_tracking_number ?? "");
      setWarehouseOptions(value.warehouse_addresses ?? []);
      setPurchaseReady(true);
    }).catch((error: unknown) => {
      if (!controller.signal.aborted) setPurchaseError(displayError(error));
    });
    return () => controller.abort();
  }, [scope, purchaseRowScope?.storeId, purchaseRowScope?.site, purchaseRowScope?.logistic,
    purchaseSelectedId, purchaseReload]);

  const refreshSelectedOrder = async (action: "order" | "shipment" = "order") => {
    const target = selectedRowScope ?? scope;
    if (!target || !selectedId || refreshingOrder || running || logisticsAction || installingUpdate) return;
    const id = selectedId;
    const controller = new AbortController();
    orderRefreshAbort.current?.abort();
    orderRefreshAbort.current = controller;
    setRefreshingOrder(true);
    setDetailError("");
    try {
      let fresh = action === "shipment"
        ? await refreshOrderLogistics(target, id, "shipmentDetails", controller.signal)
        : await refreshOneOrder(target, id, controller.signal);
      if (controller.signal.aborted) return;
      let logisticsNote = "";
      if (action === "order" && fresh.status === "paid" && /^[1-9]\d{0,29}$/.test(fresh.shipment_id ?? "")) {
        try {
          const summary = await refreshOrderLogistics(target, id, "shipment", controller.signal);
          controller.signal.throwIfAborted();
          const previousDetails = fresh.shipment?.shipment_id === summary.shipment?.shipment_id ? fresh.shipment?.details : undefined;
          fresh = { ...summary, shipment: summary.shipment && { ...summary.shipment, details: summary.shipment.details ?? previousDetails } };
          logisticsNote = "，官方物流概要已更新";
        } catch (error) {
          if (controller.signal.aborted) return;
          logisticsNote = "，物流未更新：" + displayError(error);
        }
      }
      if (controller.signal.aborted) return;
      if (shouldApplyOrderRefresh(id, selectedIdRef.current, controller.signal.aborted)) setDetail(fresh);
      setNotice(action === "shipment" ? "已读取订单 " + id + " 的官方物流。" :
        "已读取订单 " + id + " 的交易状态" + logisticsNote + "。退款金额与最终净回款仍需单独核账。");
      setPage((previous) => ({ ...previous, items: previous.items.map((record) =>
        record.order_id === fresh.order_id && orderRecordKey(record, scope) ===
          orderRecordKey(fresh, target)
          ? { ...record, ...fresh, expected_margin_percent: fresh.expected_margin_percent, shipment: fresh.shipment && { ...fresh.shipment, details: undefined } }
          : record) }));
      // Requery the server rather than locally dropping a row or losing pagination.
      if (statusFilter) loadRows();
    } catch (error) {
      if (!controller.signal.aborted) setDetailError(displayError(error));
    } finally {
      if (orderRefreshAbort.current === controller) {
        orderRefreshAbort.current = null;
        setRefreshingOrder(false);
      }
    }
  };

  const savePurchaseInfo = async () => {
    const signal = purchaseRequest.current?.signal;
    const target = purchaseRowScope ?? scope;
    if (!target || manualProtected(target) || !purchaseSelectedId || !purchaseReady || purchaseBusy || (!pendingSource && !purchaseNumber && !trackingEnabled) || !signal) return;
    setPurchaseBusy(true);
    setPurchaseError("");
    setPurchaseMessage("");
    try {
      const result = await savePurchase(target, purchaseSelectedId, purchaseNumber.trim(), purchaseCost.trim(),
        purchase?.updated_at ?? null, signal, warehouseAddress.trim(), purchaseTracking.trim(),
        savedSourcing && { ...sourcing, supplier: sourcing.supplier.trim(), offer_url: sourcing.offer_url.trim(),
          freight_cny: sourcing.freight_cny.trim() });
      if (signal.aborted) return;
      setNotice(result ? "采购关联已保存，金额为人工录入；未自动推送至货代仓。" : "采购来源已保存，订单仍待采购。");
      setPurchaseSelectedId("");
      loadRows();
    } catch (error) {
      if (signal.aborted) return;
      if (error instanceof OrderRequestError && error.status === 409) setPurchaseReady(false);
      setPurchaseError(displayError(error));
    } finally {
      if (!signal.aborted) setPurchaseBusy(false);
    }
  };

  // No local-page pseudo-search: global search and pagination are server-scoped.
  const visibleOrders = page.items;

  useLayoutEffect(() => {
    const interrupted = imageAbort.current;
    if (interrupted && autoImageController.current === interrupted) {
      // Only an actively interrupted automatic batch may resume this view.
      // Completed batches and actual upstream errors retain their stop marker.
      autoImageView.current = "";
      autoImageController.current = null;
    }
    interrupted?.abort();
    imageAbort.current = null;
    setImageBusy(false);
  }, [imageView, running, logisticsAction, refreshingOrder, installingUpdate]);

  const refreshPageImages = useCallback(async (manual: boolean) => {
    if (imageAbort.current || running || logisticsAction || refreshingOrder ||
        installingUpdate || loading || loadedImageView.current !== imageView) return;
    const seen = new Set<string>();
    const snapshot = page.items.flatMap((order) => {
      const target = orderRecordScope(order, scope);
      const first = order.order_items[0];
      if (!target || stores.some(row=>row.id===target.storeId&&row.operations_enabled===false) || !first || trustedOrderImage(first.image_url) ||
          !new RegExp("^" + target.site + "\\d+$").test(first.item_id)) return [];
      const key = JSON.stringify([target.storeId, target.site, target.logistic, first.item_id]);
      if (seen.has(key) || (!manual && imageAttempts.current.has(key))) return [];
      seen.add(key);
      return [{ order, target, key, itemId: first.item_id }];
    }).slice(0, manual ? 5 : PAGE_SIZE);
    if (!manual) autoImageView.current = imageView;
    if (!snapshot.length) {
      if (manual) {
        setNotice("");
        feedback.notify({ scope: feedbackScope, key: "order-images" }, "info", "本页无待补全主图");
      }
      return;
    }
    const controller = new AbortController();
    imageAbort.current = controller;
    const batch = manual ? feedback.batch({ scope: feedbackScope, key: "order-images" }, "补全订单主图", snapshot.length) : null;
    if (manual) setNotice("");
    else autoImageController.current = controller;
    setImageBusy(true);
    let completed = 0;
    try {
      for (const { order, target, key, itemId } of snapshot) {
        if (controller.signal.aborted) break;
        if (imageAttempts.current.size >= 500) {
          const oldest = imageAttempts.current.keys().next();
          if (!oldest.done) imageAttempts.current.delete(oldest.value);
        }
        imageAttempts.current.set(key, controller);
        try {
          const updated = await refreshOrderImage(target, order.order_id, controller.signal);
          if (controller.signal.aborted) break;
          const url = updated.order_items.find((line) => line.item_id === itemId)?.image_url;
          if (!trustedOrderImage(url)) {
            batch?.record(key, "skipped");
            continue;
          }
          batch?.record(key, "success");
          const applyImage = (row: OrderRecord, rowScope: OrderScope | null) =>
            rowScope?.storeId === target.storeId && rowScope.site === target.site &&
            rowScope.logistic === target.logistic && row.order_items.some((line) => line.item_id === itemId)
              ? { ...row, order_items: row.order_items.map((line) =>
                line.item_id === itemId && !trustedOrderImage(line.image_url) ? { ...line, image_url: url } : line) }
              : row;
          setPage((previous) => ({ ...previous, items: previous.items.map((row) =>
            applyImage(row, orderRecordScope(row, scope))) }));
          completed++;
        } catch (error) {
          if (controller.signal.aborted) break;
          if (error instanceof StoreRequestError && ((error.status===409 && error.code==="store_operations_paused") || ([404, 422].includes(error.status) &&
              ["order_not_found", "order_image_unavailable"].includes(error.code)))) {
            batch?.record(key, "skipped");
            continue;
          }
          batch?.record(key, "failed");
          if (manual) setNotice("已补全 " + completed + " 张主图，暂时停止：" + displayError(error));
          return;
        } finally {
          if (controller.signal.aborted && imageAttempts.current.get(key) === controller) imageAttempts.current.delete(key);
        }
      }
    } finally {
      batch?.finish(controller.signal.aborted ? "订单主图补全已停止" : "订单主图补全结果");
      if (autoImageController.current === controller) autoImageController.current = null;
      if (imageAbort.current === controller) {
        imageAbort.current = null;
        setImageBusy(false);
      }
    }
  }, [scope, stores, imageView, page.items, running, logisticsAction, refreshingOrder, installingUpdate, loading, feedback, feedbackScope]);
  useEffect(() => {
    if (!visible || loading || imageBusy || running || logisticsAction || refreshingOrder || installingUpdate ||
        autoImageView.current === imageView || loadedImageView.current !== imageView) return;
    const timer = window.setTimeout(() => void refreshPageImages(false), 400);
    return () => window.clearTimeout(timer);
  }, [imageView, loading, imageBusy, running, logisticsAction, refreshingOrder, installingUpdate, refreshPageImages, visible]);

  const selectStatus = (value: string) => {
    setStatusFilter(value);
    setOffset(0);
  };

  useEffect(() => () => {
    slaAbort.current?.abort();
    slaAbort.current = null;
    setLogisticsAction(null);
  }, [scope?.storeId, scope?.site, scope?.logistic, activeQuery, statusFilter, purchaseLink, offset]);

  const refreshPageLogistics = async (action: "sla" | "shipment") => {
    if (slaAbort.current || running || refreshingOrder || installingUpdate || loading) return;
    const isSLA = action === "sla";
    if (isSLA && (!scope || activeQuery ||
        (store?.status !== "connected" && store?.status !== "token_expired") || store?.operations_enabled===false)) return;
    if (isSLA && scope && /^fulfil+ment$/i.test(scope.logistic)) {
      setNotice("Fulfillment 订单不适用发货截止 SLA。");
      return;
    }
    const snapshot = page.items.slice(0, PAGE_SIZE).flatMap((item) => {
      const target = orderRecordScope(item, scope);
      if (!target || stores.some(row=>row.id===target.storeId&&row.operations_enabled===false) || !/^[1-9]\d{0,29}$/.test(item.shipment_id ?? "") ||
          (isSLA && ["cancelled", "cancellation_requested", "refunded"].includes(item.status))) return [];
      return [{ item, target }];
    });
    const label = isSLA ? "官方发货截止时间" : "平台物流";
    if (!snapshot.length) {
      setNotice(page.items.some(item => orderRecordScope(item, scope)) || scope
        ? "本页暂无可用于查询" + label + "的 Shipment ID。"
        : "请先选择已验证的店铺、站点和物流类型，或使用跨店铺订单搜索。");
      return;
    }
    const controller = new AbortController();
    slaAbort.current = controller;
    setLogisticsAction(action);
    setSLAProgress("0/" + snapshot.length);
    let done = 0;
    let failed = 0;
    let haveDate = 0;
    let stoppedReason = "";
    try {
      // One user click, up to one page (20 orders), sequential and cancellable.
      // This manual fallback is independent of server-side compensation.
      for (const { item, target } of snapshot) {
        if (controller.signal.aborted) break;
        try {
          const refreshed = await refreshOrderLogistics(target, item.order_id, action, controller.signal);
          if (controller.signal.aborted) break;
          setPage((previous) => ({ ...previous, items: previous.items.map((order) =>
            orderRecordKey(order, scope) === orderRecordKey(refreshed, target) &&
              order.shipment_id === item.shipment_id && refreshed.shipment_id === item.shipment_id
              ? isSLA ? { ...order, dispatch_deadline: refreshed.dispatch_deadline,
                dispatch_sla_status: refreshed.dispatch_sla_status, dispatch_checked_at: refreshed.dispatch_checked_at }
                : { ...order, shipment: refreshed.shipment }
              : order) }));
          done++;
          if (refreshed.dispatch_deadline) haveDate++;
        } catch (error) {
          if (controller.signal.aborted) break;
          failed++;
          const status = error instanceof StoreRequestError ? error.status : 0;
          const code = error instanceof StoreRequestError ? error.code : "";
          // An upstream 403 may be translated into a sanitized 502 response.
          if (shouldStopLogisticsBatch(status, code)) {
            stoppedReason = displayError(error);
            break;
          }
        }
        setSLAProgress((done + failed) + "/" + snapshot.length);
      }
      if (!controller.signal.aborted && !isSLA && done && statusFilter.startsWith("business_")) loadRows();
      if (!controller.signal.aborted && stoppedReason) {
        const unattempted = snapshot.length - done - failed;
        setNotice(label + "读取已停止：" + stoppedReason + "。成功 " + done +
          " 笔，失败 " + failed + " 笔，剩余未尝试 " + unattempted + " 笔；不会自动重试。");
      } else if (!controller.signal.aborted && !failed) {
        setNotice("本页已核验 " + done + " 笔" + label + (isSLA ? "，其中有有效截止时间 " + haveDate + " 笔。" : "。"));
      } else if (!controller.signal.aborted) {
        setNotice(label + "读取成功 " + done + " 笔，未获取 " + failed + " 笔。请在卖家后台核实。");
      }
    } finally {
      if (slaAbort.current === controller) {
        slaAbort.current = null;
        setLogisticsAction(null);
      }
    }
  };

  // Visibility changes must not cancel the explicit order sync, but they should
  // cancel image work. A disabled or no longer usable scope is a real stop.
  useEffect(() => {
    if (!visible) {
      imageAbort.current?.abort();
      slaAbort.current?.abort();
      const refresh = orderRefreshAbort.current;
      if (refresh) {
        orderRefreshAbort.current = null;
        refresh.abort();
        setRefreshingOrder(false);
      }
    }
  }, [visible]);
  useEffect(() => {
    if (store?.operations_enabled === false || (store?.status !== "connected" && store?.status !== "token_expired"))
      syncAbort.current?.abort();
  }, [store?.operations_enabled, store?.status]);
  const performSync = async () => {
    if (!scope || running || logisticsAction || actionBusy || installingUpdate ||
        (store?.status !== "connected" && store?.status !== "token_expired") || store?.operations_enabled===false) return;
    const endSync = beginSync();
    if (!endSync) return;
    const controller = new AbortController();
    syncAbort.current = controller;
    const task = feedback.task({ scope: feedbackScope, key: "order-sync" }, "准备同步订单");
    setRunning(true);
    setNotice("");
    setReview(null);
    setListError("");
    let saved = 0;
    let batches = 0;
    let last: OrderProgress | null = null;
    try {
      task.update("正在同步订单");
      // Bound one user action to avoid unbounded request loops/rate-limit storms.
      for (; batches < 20; batches++) {
        const current = await syncOrders(scope, controller.signal);
        controller.signal.throwIfAborted();
        saved += current.saved;
        last = current;
        task.update("正在同步订单", undefined, "已处理 " + (batches + 1) + " 批 · 已保存 " + saved + " 笔");
        if (!current.has_more) break;
      }
      const orderNote = last?.has_more
        ? "本轮已保存 " + saved + " 笔订单，达到 20 批安全上限。点击继续同步可从已保存位置接着处理。"
        : "订单同步完成：本轮保存 " + saved + " 笔，已同步到当前搜索窗口末尾。";
      // Only explicit sync triggers this bounded pass, even when no order changed.
      // The server selects stale active shipments independently of UI filters.
      let logisticsNote = "";
      let logisticsIncomplete = false;
      let logisticsFailed = false;
      try {
        task.update("正在读取待更新物流");
        const candidates = await listShipmentRefreshCandidates(scope, controller.signal);
        controller.signal.throwIfAborted();
        let done = 0, failed = 0, attempted = 0;
        let stop = "";
        for (const id of candidates.order_ids) {
          controller.signal.throwIfAborted();
          task.update("正在更新物流概要", attempted / candidates.order_ids.length,
            "已处理 " + attempted + "/" + candidates.order_ids.length + " 笔");
          attempted++;
          try {
            await refreshOrderLogistics(scope, id, "shipment", controller.signal);
            controller.signal.throwIfAborted();
            done++;
          } catch (error) {
            controller.signal.throwIfAborted();
            failed++;
            const status = error instanceof StoreRequestError ? error.status : 0;
            const code = error instanceof StoreRequestError ? error.code : "";
            if (shouldStopLogisticsBatch(status, code) || code === "order_auth_changed") {
              stop = displayError(error);
              break;
            }
          }
        }
        logisticsFailed = failed > 0 || Boolean(stop);
        logisticsIncomplete = logisticsFailed || candidates.has_more;
        logisticsNote = candidates.order_ids.length
          ? " 物流概要更新 " + done + " 笔，未更新 " + (failed + candidates.order_ids.length - attempted) + " 笔。" +
            (stop ? " 已停止：" + stop + "；不会自动重试。" : "") +
            (candidates.has_more ? " 仍有待更新物流，后续可再次同步。" : "")
          : " 当前没有到期的未完结物流需要刷新。";
      } catch (error) {
        controller.signal.throwIfAborted();
        logisticsIncomplete = true;
        logisticsFailed = true;
        logisticsNote = " 物流未更新：" + displayError(error) + "。已保存的订单不受影响。";
      }
      controller.signal.throwIfAborted();
      const needsFollowup = last?.has_more || logisticsIncomplete;
      // A bounded normal pass is not an error. Keep its continuation hint
      // in the single capsule; only actual failures need durable page detail.
      if (logisticsFailed) setNotice(orderNote + logisticsNote);
      task.finish(needsFollowup ? "warning" : "success",
        needsFollowup ? "本轮同步结束，仍有待处理项" : "订单同步完成",
        logisticsFailed ? undefined : "本轮保存 " + saved + " 笔。" +
          (last?.has_more ? "订单尚未同步完，可继续同步。" : "") + logisticsNote);
      if (store?.status === "token_expired") void reloadStores();
    } catch (error) {
      if (controller.signal.aborted) {
        task.finish("warning", "订单同步已停止");
        setNotice("同步已停止。请刷新后查看服务器上的已保存订单与进度。");
      } else if (error instanceof OrderRequestError && error.review) {
        task.finish("warning", "订单详情待核实");
        setReview(error.review);
        const committed = error.progress?.saved ?? 0;
        saved += committed;
        setNotice("本轮已保存 " + saved + " 笔订单，有一笔详情异常，等待核实。");
      } else {
        const detail = error instanceof OrderRequestError
          ? "（HTTP " + error.status + " · " + error.code + "）" : "";
        if (error instanceof OrderRequestError) saved += error.progress?.saved ?? 0;
        task.finish("error", "订单同步中断");
        setNotice("本轮已保存约 " + saved + " 笔。同步中断：" + displayError(error) + detail +
          "。如请求结果未知，请先刷新确认，不要连续重试。");
      }
    } finally {
      if (syncAbort.current === controller) syncAbort.current = null;
      setRunning(false);
      endSync();
      loadRows();
    }
  };

  const performSkip = async () => {
    if (!scope || !review || actionBusy || running) return;
    if (!await ask("仅跳过本次无法解析的订单 " + review.order_id +
      "，不操作美客多平台。该决定会被记录。确定继续吗？", "跳过此单")) return;
    const controller = new AbortController();
    reviewAbort.current = controller;
    setActionBusy(true);
    try {
      await skipOrder(scope, review, controller.signal);
      if (controller.signal.aborted) return;
      setReview(null);
      setNotice("已记录人工跳过订单 " + review.order_id + "；其他订单仍可正常同步。");
      loadRows();
    } catch (error) {
      if (!controller.signal.aborted) setNotice(displayError(error));
    } finally {
      if (reviewAbort.current === controller) reviewAbort.current = null;
      if (!controller.signal.aborted) setActionBusy(false);
    }
  };
  const performReset = async () => {
    if (!scope || !syncState?.can_reset || syncState.next_offset <= 0 || running || actionBusy || review) return;
    if (!await ask("将当前订单搜索窗口从第 0 页重新扫描，不删除已保存的订单。确定重扫吗？", "重新扫描")) return;
    const controller = new AbortController();
    reviewAbort.current = controller;
    setActionBusy(true);
    try {
      await resetOrderCursor(scope, syncState.next_offset, controller.signal);
      if (controller.signal.aborted) return;
      setSyncState({ next_offset: 0, can_reset: false });
      setNotice("重扫游标已归零，不会删除已有订单或人工 Skip 审计。");
      loadRows();
    } catch (error) {
      if (!controller.signal.aborted) setNotice(displayError(error));
    } finally {
      if (reviewAbort.current === controller) reviewAbort.current = null;
      if (!controller.signal.aborted) setActionBusy(false);
    }
  };
  const openOrder = (id: string, targetScope: OrderScope | null = scope) => {
    setSelectedRowScope(targetScope);
    setSelectedId(id);
  };
  const searchOrder = () => {
    const input = searchText.trim();
    if (/^\d{1,5}$/.test(input)) {
      setListError("请输入完整的 Mercado Libre 销售订单号（至少 6 位），数字不支持部分匹配。");
      return;
    }
    if (input && !/^\d{1,30}$/.test(input) && [...input].length < 2) {
      setListError("商品标题搜索至少输入 2 个字符。");
      return;
    }
    if ([...input].length > 120) {
      setListError("搜索内容不能超过 120 字符。");
      return;
    }
    setOffset(0);
    if (activeQuery === input) loadRows();
    else setActiveQuery(input);
  };
  const trackingURL = officialTrackingURL(detail?.shipment?.details?.tracking_url);
  const trackingNumber = detail?.shipment?.tracking_number?.trim() || "";
  const providerURL = trackingProvider === "track718" ? "https://www.track718.com/zh-CN" : "https://www.17track.net/zh-cn";
  const openTracking = async (url: string, carrier: string, external: boolean, copyNumber = false) => {
    if (!url) return;
    setTrackingError("");
    if (!external && !isTauri()) {
      setTrackingError("当前运行环境无法打开客户端独立窗口，请选择在浏览器中打开。");
      return;
    }
    if (copyNumber && trackingNumber) void copyTrackingNumber(trackingNumber);
    if (!isTauri()) {
      window.open(url, "_blank", "noopener,noreferrer");
      return;
    }
    try {
      await invoke("official_tracking", {url, carrier, external});
    } catch (error) {
      setTrackingError(typeof error === "string" ? error : "无法加载物流查询，请在浏览器中打开。");
    }
  };
  const copyTrackingNumber = async (value: string) => {
    const notify = feedback.notify({
      scope: JSON.stringify(selectedRowScope ?? scope ?? feedbackScope), key: "copy-tracking-number",
    });
    try {
      await navigator.clipboard.writeText(value);
      if (mounted.current) notify("success", "已复制平台运单号");
    } catch {
      if (!mounted.current) return;
      setNotice("复制失败，请手动选择平台运单号复制。");
      notify("error", "运单号复制失败");
    }
  };

  const copy = (value: string) => {
    void navigator.clipboard.writeText(value).then(() => setNotice("已复制 " + value))
      .catch(() => setNotice("复制失败，请手动选择文字复制。"));
  };

  const canSync = Boolean(scope &&
    (store?.status === "connected" || store?.status === "token_expired") && store?.operations_enabled !== false && !installingUpdate);
  const storeStatusText: Record<StoreConnection["status"], string> = {
    connected: "已连接", token_expired: "访问令牌已到期",
    reauth_required: "需要重新授权", refresh_unknown: "续签状态待确认", disconnected: "已断开",
  };
  const allSitesHidden = Boolean(store?.marketplaces.length && !marketplaces.length);
  const disabledReason = store?.operations_enabled===false ? "店铺已停用，请在店铺管理重新启用" : !scope ? allSitesHidden ? "该店铺没有显示的站点" : "请先选择已验证的店铺、站点和物流类型"
    : store?.status === "reauth_required" ? "店铺需要重新授权"
      : store?.status === "refresh_unknown" ? "令牌续签状态未知，请核实连接"
        : installingUpdate ? "正在安装应用更新" : "当前店铺暂不可同步，请检查连接状态";

  return (
    <div className="orders-page">


      <p className="orders-heading orders-filter-note" role="status">
        <span>
          {store ? "当前店铺：" + storeDisplayName(store) + " · " +
            (storeStatusText[store.status] ?? "状态未知") : "全部已验证店铺"}
          {" · "}{marketplaces.length ? "站点与物流组合 " + marketplaces.length + " 个" : "无可选站点"}
        </span>
        <span>{loading ? "读取中…" : "本页 " + visibleOrders.length + " 笔"}</span>
      </p>
      {store?.status === "token_expired" && <p className="orders-filter-note" role="status">
        美客多访问令牌已到期。点击「同步订单」后服务端将尝试续签；若失败，请验证连接。{" "}
        <Button variant="ghost" size="compact" onClick={onOpenStoreSettings}>前往店铺管理</Button>
      </p>}
      {allSitesHidden && <p className="orders-filter-note" role="status">
        该店铺没有显示的站点。仍可查看全部站点的历史订单。{" "}
        <Button variant="ghost" size="compact" onClick={onOpenStoreSettings}>前往店铺管理</Button>
      </p>}
      {scope && !canSync && !installingUpdate && <p className="orders-filter-note" role="status">{disabledReason}{" "}
        <Button variant="ghost" size="compact" onClick={onOpenStoreSettings}>前往店铺管理</Button>
      </p>}
      <div className="orders-filters orders-search-toolbar">
        <div className="orders-filter-search">
          <span className="orders-search-inner">
            <input type="search" aria-label="搜索订单或商品标题" value={searchText} placeholder="完整销售订单号 / 商品标题（全部订单）"
              onChange={(event) => { setSearchText(event.target.value);
                if (!event.target.value) { setActiveQuery(""); setOffset(0); }
              }}
              onKeyDown={(event) => { if (event.key === "Enter" && !event.nativeEvent.isComposing && event.nativeEvent.keyCode !== 229 && !event.repeat) searchOrder(); }} />
            <button type="button" onClick={searchOrder} title="在所选店铺的全部已同步订单中查找">搜索</button>
          </span>
        </div>
        <div className="orders-heading-actions">
          <button className="refresh-button" type="button" onClick={loadRows} disabled={loading || running}>刷新订单</button>
          <button className="refresh-button" type="button" disabled={!visibleOrders.length || imageBusy || loading || running}
            onClick={() => void refreshPageImages(true)}>{imageBusy ? "补图中…" : "补全本页主图"}</button>
          {running ? (
            <button type="button" className="orders-main-button orders-stop" onClick={() => syncAbort.current?.abort()}>停止同步</button>
          ) : (
            <button type="button" className="orders-main-button" onClick={() => void performSync()}
              disabled={!canSync || actionBusy} title={!canSync ? disabledReason : "同步所选店铺、站点及物流模式的服务端搜索窗口，不限于当前列表页"}>
              {installingUpdate ? "正在安装更新" : "同步订单"}</button>
          )}
        </div>
      </div>

      {storeError && <p className="orders-alert" role="alert">{storeError}</p>}
      {!stores.length && <div className="orders-empty">
        <strong>还没有可查看订单的店铺</strong>
        <p>请先完成美客多 OAuth 授权并验证站点映射。</p>
        <Button size="compact" onClick={onOpenStoreSettings}>前往店铺管理</Button>
      </div>}

      {stores.length > 0 && <>
        <div className="orders-filter-bar">
          <div className="orders-tabs" role="group" aria-label="订单状态筛选">
            {FILTERS.map((filter) => <button type="button" key={filter.value}
              className={filter.value === "business_logistics_exception" ? "orders-issue-filter" : undefined}
              aria-pressed={statusFilter === filter.value} onClick={() => selectStatus(filter.value)}>
              {filter.label}
            </button>)}
          </div>
          <div className="orders-procurement-toolbar" role="group" aria-label="1688采购关联筛选">
            <strong>采购</strong>
            {([
              { value: "", label: "全部" },
              { value: "unlinked", label: "待关联" },
              { value: "linked", label: "已关联" },
            ] as const).map((item) => <button type="button" key={item.value}
              aria-pressed={purchaseLink === item.value}
              onClick={() => { setPurchaseLink(item.value); setOffset(0); }}>
              {item.label}
            </button>)}
          </div>
          <details className="orders-manual-check">
            <summary>手动核验{logisticsAction ? " · " + slaProgress : ""}</summary>
            <div className="orders-manual-actions">
              <button type="button" className="orders-sla-update" disabled={!scope || Boolean(activeQuery) || Boolean(logisticsAction) || running || loading || installingUpdate ||
                  scope?.logistic.toLowerCase() === "fulfillment" || scope?.logistic.toLowerCase() === "fulfilment" ||
                  (store?.status !== "connected" && store?.status !== "token_expired") || store?.operations_enabled===false}
                title="按本页有 Shipment ID 的订单逐笔读取官方 SLA，最多 20 笔，不自动重复"
                onClick={() => void refreshPageLogistics("sla")}>
                {logisticsAction === "sla" ? "读取发货截止 " + slaProgress : "更新本页发货截止"}
              </button>
              <button type="button" className="orders-sla-update"
                disabled={Boolean(logisticsAction) || running || loading || installingUpdate || !page.items.some(order => Boolean(order.shipment_id))}
                onClick={() => void refreshPageLogistics("shipment")}>
                {logisticsAction === "shipment" ? "读取物流 " + slaProgress : "更新本页物流"}
              </button>
                {syncState?.can_reset && !review && !running &&
                  <button type="button" className="orders-sla-update" disabled={actionBusy} onClick={() => void performReset()}>重扫当前窗口</button>}
            </div>
          </details>
        </div>

        {notice && <div className="orders-notice" role="status">
          <span>{notice}</span>
          <div className="orders-notice-actions">
            <button type="button" aria-label="关闭提示" onClick={() => setNotice("")}>关闭</button>
          </div>
        </div>}
        {review && <div className="orders-review" role="alert">
          <div>
            <strong>订单 {review.order_id} 需要核查</strong>
            <p>{REVIEW_LABELS[review.reason] ?? review.reason}。仅在人工确认后才能跳过，跳过不会取消美客多订单。</p>
            <small>搜索页位置：{review.offset} · 审核编号：{review.review_id}</small>
          </div>
          <div className="orders-review-actions">
            <button type="button" onClick={() => copy(review.order_id)}>复制订单号</button>
            <button type="button" className="orders-main-button" disabled={actionBusy} onClick={() => void performSkip()}>确认跳过此单</button>
          </div>
        </div>}

        {listError && <p className="orders-alert" role="alert">{listError}</p>}
        <div className="orders-main-layout">
          <section className="orders-list-panel" aria-label="订单列表">
            <div className="orders-table-scroll">
              <table className="orders-table" aria-label="订单明细">
                <colgroup>
                  <col className="orders-col-id"/><col/><col className="orders-col-money"/>
                  <col className="orders-col-status"/><col className="orders-col-shipment"/>
                  <col className="orders-col-dispatch"/><col className="orders-col-date"/><col className="orders-col-actions"/>
                </colgroup>
                <thead><tr>
                  <th>订单信息</th><th>商品标题 / 规格</th><th className="orders-numeric">销售金额</th><th>订单状态</th><th>采购与物流</th><th>发货倒计时</th><th>下单时间</th><th>操作</th>
                </tr></thead>
                <tbody>
                  {loading && page.items.length === 0 && <tr><td colSpan={8} className="orders-table-empty">正在读取订单…</td></tr>}
                  {!loading && visibleOrders.length === 0 && <tr><td colSpan={8} className="orders-table-empty">没有符合条件的订单，请调整筛选或同步订单。</td></tr>}
                  {visibleOrders.map((order) => <tr key={orderRecordKey(order, scope)}
                    className={selectedId === order.order_id &&
                      orderRecordKey(order, scope) === [selectedRowScope?.storeId ?? scope?.storeId ?? "",
                        selectedRowScope?.site ?? scope?.site ?? "",
                        selectedRowScope?.logistic ?? scope?.logistic ?? "", selectedId].join("|") ? "selected" : ""}>
                    <td><button type="button" className="orders-id" title={order.pack_id ? "销售订单号" : "内部 Order ID"} onClick={() =>
                        openOrder(order.order_id, orderRecordScope(order, scope))}>{order.pack_id || order.order_id}</button>
                      <span className="orders-subline" title={(
                        storeDisplayName(stores.find((item) => item.id === (order.store_id ?? scope?.storeId)) ?? store ?? { seller_id: "" })).trim()}>
                        {Array.from(storeDisplayName(stores.find((item) => item.id === (order.store_id ?? scope?.storeId)) ?? store ?? { seller_id: "" }).trim()).slice(0, 12).join("")}
                        {Array.from(storeDisplayName(stores.find((item) => item.id === (order.store_id ?? scope?.storeId)) ?? store ?? { seller_id: "" }).trim()).length > 12 ? "…" : ""}（{
                        SITE_NAMES[order.site_id ?? scope?.site ?? ""] ?? order.site_id ?? scope?.site
                      }）<span style={{whiteSpace:"nowrap"}}> · {logisticLabel(order.logistic_type ?? scope?.logistic)}</span></span>
                    </td>
                    <td className="orders-product-cell">
                      <div className="orders-product-preview">
                        <ProductThumbnail src={order.order_items[0]?.image_url} originalSrc={order.order_items[0]?.original_image_url} originalSize={order.order_items[0]?.original_image_size} title={order.order_items[0]?.title || ""} onOpen={order.order_items[0]?()=>openProduct(order,order.order_items[0]):undefined} onNotice={setNotice} />
                        <div className="orders-product-info">
                          <button className="order-product-open" type="button" onClick={()=>openProduct(order,order.order_items[0])} disabled={!order.order_items[0]}><TranslatedOrderTitle title={order.order_items[0]?.title || "平台未返回商品标题"} specification={orderVariationText(order.order_items[0], false)}
                            translated={translatedTitles.get(order.order_items[0]?.title || "")} /></button>
                          <span className="orders-product-meta">
                            {order.order_items.length > 1 ? order.order_items.length + " 个商品行 · " : ""}
                            {orderCount(order)} · {order.order_items[0]?.item_id || "商品 ID 未返回"}
                          </span>

                        </div>
                      </div>
                    </td>
                    <td className="orders-money-cell"><strong className="orders-money" title={order.sales_amount_usd ? "精确金额 USD " + order.sales_amount_usd : undefined}>{orderUSD(order.sales_amount_usd)}</strong>
                      <OrderMargin order={order}/>
                    </td>
                    <td><span className={"orders-status " + safeOrderStatus(order)}>{displayOrderStatus(order)}</span>
                    </td>
                    <td className="orders-shipping-refs">
                      {order.purchase_order_id && <span><small title="1688 采购单号">1688</small>{order.purchase_order_id}</span>}
                      {order.purchase_tracking_number && <span><small title="国内运单号">国内</small>{order.purchase_tracking_number}</span>}
                      {order.shipment?.tracking_number && <span><small title="平台运单号">平台</small>{order.shipment.tracking_number}</span>}
                      {!order.purchase_order_id && !order.purchase_tracking_number && !order.shipment?.tracking_number &&
                        <span className="orders-muted">暂无单号</span>}
                    </td>
                    <td><DispatchCountdown order={order} now={clockNow}
                      logistic={order.logistic_type ?? scope?.logistic ?? ""} /></td>
                    <td><span className="orders-date">{orderDate(order.date_created)}</span></td>
                    <td><div className="orders-row-actions">
                      <button className="orders-table-action" type="button"
                        onClick={() => openOrder(order.order_id, orderRecordScope(order, scope))}>订单详情</button>
                      <button className="orders-table-action orders-row-purchase" type="button" disabled={manualProtected(orderRecordScope(order, scope))}
                        onClick={() => openPurchase(order.order_id, orderRecordScope(order, scope))}>{hasProcurement(order) ? "编辑采购" : "采购"}</button>
                    </div></td>
                  </tr>)}
                </tbody>
              </table>
            </div>
            <div className="orders-pagination">
              <span>第 {Math.floor(offset / PAGE_SIZE) + 1} 页 · 本页 {visibleOrders.length} 笔{loading ? " · 读取中…" : ""}</span>
              <div><button type="button" disabled={offset === 0 || loading} onClick={() => setOffset((n) => Math.max(0, n - PAGE_SIZE))}>上一页</button>
                <button type="button" disabled={!page.has_more || loading} onClick={() => setOffset((n) => n + PAGE_SIZE)}>下一页</button></div>
            </div>
          </section>

          <dialog ref={detailDialogRef} className="orders-modal" aria-labelledby="orders-detail-title"
            onCancel={(event) => { event.preventDefault(); closeOrder(); }}
            onClick={(event) => { if (event.target === event.currentTarget) closeOrder(); }}>
            <div className="orders-detail" aria-label="订单详情">
              <header className="orders-detail-head"><div><small>订单详情 · {SITE_NAMES[selectedRowScope?.site ?? scope?.site ?? ""] ?? selectedRowScope?.site ?? scope?.site}</small>
                <h2 id="orders-detail-title">{detail?.pack_id || selectedId || "订单详情"}</h2></div>
                <div className="orders-detail-head-actions">
                  {orderConversation && onOpenAfterSales && <button type="button" className="orders-detail-refresh"
                    disabled={Boolean(logisticsAction) || installingUpdate}
                    onClick={() => { closeOrder(); onOpenAfterSales(orderConversation); }}>查看本单消息</button>}
                  <button type="button" className="orders-detail-refresh" disabled={refreshingOrder || running || Boolean(logisticsAction) || installingUpdate}
                    onClick={() => void refreshSelectedOrder()}>
                    {refreshingOrder ? "读取中…" : "更新订单状态"}
                  </button>
                  <button type="button" aria-label="关闭订单详情" onClick={closeOrder}><Icon name="close" size={16}/></button>
                </div>
              </header>
              <div className="orders-modal-scroll">
            {detailLoading && <p className="orders-detail-loading">正在读取最新订单详情…</p>}
            {detailError && <p className="orders-alert" role="alert">{detailError}</p>}
            {detail && <>
              <div className="orders-detail-summary">
                <span className={"orders-status " + safeOrderStatus(detail)}>{displayOrderStatus(detail)}</span>
                <strong title={detail.sales_amount_usd ? "精确金额 USD " + detail.sales_amount_usd : undefined}>{orderUSD(detail.sales_amount_usd)}</strong>
                <small>下单 {orderDate(detail.date_created)}</small>
                <small>更新 {orderDate(detail.last_updated)}</small>
              </div>
              <div className="orders-detail-column orders-detail-left">
              <section className="orders-detail-block">
                <h3>商品清单 <small>{orderCount(detail)}</small></h3>
                {detail.order_items_review_required && <p className="orders-alert">存在无法确认是否重复的商品行。请更新订单状态后核实销售金额与件数，不自动删除商品行。</p>}
                {detail.order_items.length === 0 && <p className="orders-muted">平台未返回商品明细。</p>}
                {detail.order_items.map((line, i) =>
                  <div className="orders-line-item" key={line.item_id + ":" + (line.variation_id ?? "") + ":" + i}>
                    <ProductThumbnail src={line.image_url} originalSrc={line.original_image_url} originalSize={line.original_image_size} title={line.title || line.item_id} size="detail" onOpen={()=>openProduct(detail,line)} onNotice={setNotice} />
                    <div className="orders-line-content">
                      <TranslatedOrderTitle title={line.title || line.item_id} translated={translatedTitles.get(line.title)} specification={orderVariationText(line, false)} detail />
                      <small>商品 ID：{line.item_id}</small>
                      {line.variation_id && <small>变体 ID：{line.variation_id}</small>}
                      <span title={line.currency_id === "USD" && line.unit_price ? "精确单价 USD " + line.unit_price : undefined}>{orderUSD(line.currency_id === "USD" ? line.unit_price : undefined)} × {line.quantity}</span>
                    </div>
                    <Button size="compact" variant="ghost" onClick={()=>openProduct(detail,line)}>查看商品详情</Button>
                  </div>)}
              </section>
              <OrderProfitCard key={billingKey} onMargin={updateMargin} rateLimit={billingCooldown.current}
                order={detail} scope={selectedRowScope ?? scope} protectedManual={manualProtected(selectedRowScope ?? scope)}
                disabled={running || Boolean(logisticsAction) || refreshingOrder || installingUpdate}/>
              </div>
              <div className="orders-detail-column orders-detail-right">
              <section className="orders-detail-block">
                <h3>订单与物流</h3>
                <dl className="orders-detail-fields">
                  <dt>{detail.pack_id ? "销售订单号" : "内部 Order ID"}</dt>
                  <dd><button type="button" onClick={() => copy(detail.pack_id || detail.order_id)}>
                    {detail.pack_id || detail.order_id}　复制</button></dd>
                  {detail.pack_id && <><dt>内部 Order ID</dt><dd><button type="button" onClick={() => copy(detail.order_id)}>{detail.order_id}　复制</button></dd></>}
                  {detail.shipment_id && <><dt>官方 Shipment ID</dt><dd>{detail.shipment_id}</dd></>}
                  <dt>交易状态</dt><dd>{orderStatusLabel(detail.status)}</dd>
                  <dt>物流模式</dt><dd>{logisticLabel(selectedRowScope?.logistic ?? scope?.logistic)}</dd>
                  <dt>采购快递运单</dt><dd>{detail.purchase_tracking_number || "待填写"}</dd>
                  <dt>平台运单号</dt><dd>{detail.shipment?.tracking_number ? <button type="button" onClick={() => void copyTrackingNumber(trackingNumber)}>{detail.shipment.tracking_number}　复制</button> : (detail.shipment ? "平台未提供" : "尚未读取")}</dd>
                  <dt>平台物流状态</dt><dd title={[detail.shipment?.status, detail.shipment?.substatus].filter(Boolean).join(" / ")}>
                    {shipmentStatusLabel(detail.shipment)}</dd>
                  {detail.shipment?.first_mile_carrier && <><dt>首程承运商</dt><dd>{detail.shipment.first_mile_carrier}</dd></>}
                  <dt>官方承运商</dt><dd>{detail.shipment?.details
                    ? (detail.shipment.details.carrier_name || "平台未提供") : "尚未读取"}</dd>
                  <dt>第三方物流查询</dt><dd>
                    {trackingNumber ? <div className="orders-tracking-actions">
                      <select aria-label="物流查询平台" value={trackingProvider} onChange={e=>{setTrackingProvider(e.target.value==="17track"?"17track":"track718");setTrackingError("");}}>
                        <option value="track718">Track718</option><option value="17track">17TRACK</option>
                      </select>
                      <button type="button" onClick={()=>void openTracking(providerURL,trackingProvider==="track718"?"Track718":"17TRACK",false,true)}>独立窗口查询</button>
                      <button type="button" onClick={()=>void openTracking(providerURL,trackingProvider==="track718"?"Track718":"17TRACK",true,true)}>浏览器查询</button>
                      <small>打开查询平台并复制运单号，粘贴后查询。</small>
                    </div> : <small>平台未提供运单号</small>}
                    {trackingURL && <>
                      <button type="button" onClick={()=>void openTracking(trackingURL,detail.shipment?.details?.carrier_name??"",false)}>官方承运商原始查询（备用）</button>{" "}
                      <button type="button" onClick={()=>void openTracking(trackingURL,detail.shipment?.details?.carrier_name??"",true)}>官方地址浏览器打开（备用）</button>{" "}
                      <button type="button" onClick={()=>copy(trackingURL)}>复制地址</button>
                    </>}
                    {trackingError && <small role="alert">{trackingError}</small>}
                  </dd>
                  <dt>官方实际发货</dt><dd>{detail.shipment?.shipped_at
                    ? <time title="北京时间" dateTime={detail.shipment.shipped_at}>{orderDate(detail.shipment.shipped_at)}</time>
                    : (detail.shipment?.details ? "平台未提供时间" : "尚未读取详情")}</dd>
                  <dt>{detail.shipment?.delivered_at && ["not_delivered", "cancelled"].includes(detail.shipment.status)
                    ? "平台记录的历史签收时间" : "买家签收时间"}</dt><dd>{detail.shipment?.delivered_at
                    ? <time title="北京时间" dateTime={detail.shipment.delivered_at}>{orderDate(detail.shipment.delivered_at)}</time>
                    : (detail.shipment?.details ? "平台未提供时间" : "尚未读取详情")}</dd>
                  <dt title="北京时间">物流最近核验</dt><dd>{detail.shipment ? orderDate(detail.shipment.checked_at) : "尚未读取"}</dd>
                  {detail.shipment?.last_updated && <><dt title="北京时间">平台物流更新时间</dt><dd>{orderDate(detail.shipment.last_updated)}</dd></>}
                  <dt>官方发货截止</dt><dd title="北京时间">{dispatchDeadlineLabel(detail, clockNow, selectedRowScope?.logistic ?? scope?.logistic).date}
                    {dispatchDeadlineLabel(detail, clockNow, selectedRowScope?.logistic ?? scope?.logistic).hint &&
                      <small> · {dispatchDeadlineLabel(detail, clockNow, selectedRowScope?.logistic ?? scope?.logistic).hint}</small>}</dd>
                </dl>
                <button type="button" className="orders-table-action"
                  disabled={!detail.shipment_id || refreshingOrder || running || Boolean(logisticsAction) || installingUpdate}
                  onClick={() => void refreshSelectedOrder("shipment")}>更新平台物流</button>
              </section>
              {detail.shipment?.details && <section className="orders-detail-block">
                <h3>官方物流时间轴</h3>
                {detail.shipment.details.checked_at && <p className="orders-muted" title="北京时间">详情最近核验：{orderDate(detail.shipment.details.checked_at)}
                  {detail.shipment.checked_at && Date.parse(detail.shipment.checked_at) > Date.parse(detail.shipment.details.checked_at) && " · 概要已更新，详情可能较旧，可手动刷新"}</p>}
                {detail.shipment.details.history?.length ? <ol className="orders-fulfillment-steps">
                  {detail.shipment.details.history.map((event, index) => <li key={index}>
                    <b>{shipmentStatusLabel(event)}</b>
                    <small><time title="北京时间" dateTime={event.date}>{orderDate(event.date)}</time> · {event.status}
                      {event.substatus && " / " + event.substatus}</small>
                  </li>)}
                </ol> : <p className="orders-muted">{detail.shipment.details.history
                  ? "平台暂无物流事件。" : "平台未提供物流历史。"}</p>}
              </section>}
              <section className="orders-detail-block">
                <div className="orders-detail-block-title">
                  <h3>采购</h3>
                  <button type="button" className="orders-table-action"
                    disabled={manualProtected(selectedRowScope ?? scope)} onClick={() => openPurchase(detail.order_id, selectedRowScope ?? scope)}>
                    {hasProcurement(detail) ? "编辑采购" : "采购"}</button>
                </div>
                <p className="orders-muted">采购单：{detail.purchase_order_id || (hasProcurement(detail) ? "已按运单录入" : "待关联")}；采购成本：{
                  detail.purchase_cost_cny == null ? "待补录" : "¥" + detail.purchase_cost_cny
                }（CNY）；货代签收及采购快递状态需另行核实。</p>
              </section>
              </div>
            </>}
              </div>
            </div>
          </dialog>
        </div>
        <dialog ref={purchaseDialogRef} className="orders-modal orders-purchase-modal"
          aria-label="1688采购关联" onCancel={(event) => { event.preventDefault(); closePurchase(); }}
          onClose={(event) => {
            // close() queues an event; a later purchase may already have reopened this element.
            if (event.currentTarget.open) return;
            setPurchaseSelectedId("");
            setPurchaseRowScope(null);
          }}>
          <header className="orders-detail-head">
            <div><small>手动采购信息 · 不自动推送货代仓</small>
              <h2>采购物流</h2></div>
            <button type="button" aria-label="关闭采购关联" disabled={purchaseBusy}
              onClick={closePurchase}><Icon name="close" size={16}/></button>
          </header>
          <div className="orders-purchase-compact">
            <p className="orders-muted">美客多订单：{purchaseSelectedId}</p>
            <p className="orders-muted" data-testid="purchase-target-scope">
              店铺：{(() => {
                const current = stores.find((item) => item.id === (purchaseRowScope?.storeId ?? scope?.storeId));
                return current ? storeDisplayName(current) : "未知店铺";
              })()} · 站点：{SITE_NAMES[purchaseRowScope?.site ?? scope?.site ?? ""] ??
                purchaseRowScope?.site ?? scope?.site ?? "未知站点"} · 物流：{
                logisticLabel(purchaseRowScope?.logistic ?? scope?.logistic)}
            </p>
            <p className="orders-muted">{trackingEnabled ? "单商品行可只填国内运单号和采购总价，不查询 1688 或物流。" : "手动保存采购关联，不自动推送货代仓。"}</p>
            {purchase && <p className="orders-muted">{!purchase.purchase_order_id && !trackingEnabled
              ? "当前订单不再符合单行运单录入条件，原采购信息只读，请核对订单明细。"
              : "已保存的采购方式不能切换，避免重复计算成本。"}</p>}
            {!purchaseReady && !purchaseError && <p role="status">正在读取整单采购资料…</p>}
            {purchaseReady && <p className="orders-muted">整单采购 · {purchase ? savedSourcing?.dispatched ? "厂家已发货（人工确认）" : "已采购" : "待采购"}</p>}
            {purchaseLines.map((line, index) => <div className="orders-line-item" key={index}>
              <ProductThumbnail src={line.purchase_product?.pictures?.find(trustedOrderImage) ?? line.image_url}
                title={line.title} onNotice={setNotice} />
              <div className="orders-line-content">
                <strong>{line.title || line.item_id}</strong>
                <small>SKU {line.purchase_product?.sku || "未核实"} · {orderVariationText(line) || "规格未提供"}</small>
              </div>
              <span>采购 {line.quantity} 件</span>
            </div>)}
            <div className="orders-purchase-form">
              {savedSourcing && <>
                <label>1688 商品链接（仅保存商品地址）
                  <Input aria-label="1688 商品链接" type="url" maxLength={2048} disabled={sourcingDisabled}
                    placeholder="https://detail.1688.com/offer/…" value={sourcing.offer_url}
                    onChange={event => setSourcing({ ...sourcing, offer_url: event.target.value })} />
                </label>
                <label>供应商
                  <Input aria-label="供应商" maxLength={120} disabled={sourcingDisabled} value={sourcing.supplier}
                    onChange={event => setSourcing({ ...sourcing, supplier: event.target.value })} />
                </label>
                <label>其中，国内运费 CNY
                  <Input aria-label="国内运费" maxLength={15} inputMode="decimal" disabled={sourcingDisabled}
                    placeholder="未知留空" value={sourcing.freight_cny}
                    onChange={event => setSourcing({ ...sourcing, freight_cny: event.target.value })} />
                </label>
              </>}
              <label className="orders-warehouse">货代仓收货地址
                <select aria-label="货代仓地址选择" disabled={!purchaseReady || purchaseBusy || (!!purchase && !purchase.purchase_order_id && !trackingEnabled)}
                  value={warehouseOptions.includes(warehouseAddress) ? warehouseAddress : warehouseAddress ? "custom" : ""}
                  onChange={(event) => setWarehouseAddress(event.target.value === "custom" ? "" : event.target.value)}>
                  <option value="">不指定仓库</option>
                  {warehouseOptions.map((address) => <option key={address} value={address}>{address}</option>)}
                  <option value="custom">手动录入新地址</option>
                </select>
                <input type="text" maxLength={300} aria-label="货代仓收货地址"
                  placeholder="填写仓库收货地址，保存后供下次选择"
                  value={warehouseAddress} disabled={!purchaseReady || purchaseBusy || (!!purchase && !purchase.purchase_order_id && !trackingEnabled)}
                  onChange={(event) => setWarehouseAddress(event.target.value)} />
              </label>
              <label>1688 采购订单号{trackingEnabled && "（手填运单时留空）"}
                <input type="text" inputMode="numeric" maxLength={40}
                  placeholder="填写实际采购单号" aria-label="1688 采购订单号"
                  value={purchaseNumber} disabled={!purchaseReady || purchaseBusy || (!!purchase && !purchase.purchase_order_id)}
                  onChange={(event) => {
                    setPurchaseNumber(event.target.value);
                    if (sourcing.dispatched) setSourcing({ ...sourcing, dispatched: false });
                  }} />
              </label>
              <label>实际采购总价 CNY（含国内运费）{trackingEnabled && !purchaseNumber && !pendingSource ? "（必填）" : "（可选）"}
                <input type="text" inputMode="decimal" maxLength={20}
                  placeholder="例如 16.50" aria-label="人民币采购总金额"
                  value={purchaseCost} disabled={!purchaseReady || purchaseBusy || (!!purchase && !purchase.purchase_order_id && !trackingEnabled)}
                  onChange={(event) => setPurchaseCost(event.target.value)} />
              </label>
              <label>国内采购快递单号{trackingEnabled && !purchaseNumber && !pendingSource ? "（必填）" : "（可选）"}
                <input type="text" maxLength={80} aria-label="国内采购运单号"
                  placeholder="厂家发货后填写实际快递单号"
                  value={purchaseTracking} disabled={!purchaseReady || purchaseBusy || (!!purchase && !purchase.purchase_order_id && !trackingEnabled)}
                  onChange={(event) => {
                    setPurchaseTracking(event.target.value);
                    if (sourcing.dispatched) setSourcing({ ...sourcing, dispatched: false });
                  }} />
              </label>
              {savedSourcing && <div><Checkbox label="已核实厂家发货（仅国内物流）"
                checked={sourcing.dispatched} disabled={sourcingDisabled || !purchaseTracking.trim()}
                onChange={event => setSourcing({ ...sourcing, dispatched: event.target.checked })} /></div>}
              {purchaseError && <p className="orders-alert" role="alert">{purchaseError}</p>}
              {purchaseMessage && <p className="orders-purchase-success" role="status">{purchaseMessage}</p>}
              {purchase && <p className="orders-purchase-state">已关联：{purchase.purchase_order_id || purchase.purchase_tracking_number}
                {purchase.cost_cny !== null ? " · ¥" + purchase.cost_cny : " · 金额待补"}</p>}
              {purchaseReady && purchase && (purchaseRowScope ?? scope) && !purchaseBusy &&
                <OrderEvidence key={purchase.updated_at} scope={(purchaseRowScope ?? scope)!} saved={purchase} enabled={buyerEnabled} hxy={hxyEnabled} />}
              <div className="orders-purchase-actions">
                <button type="button" className="orders-main-button"
                  disabled={manualProtected(purchaseRowScope ?? scope) || !purchaseReady || purchaseBusy || (!pendingSource && (trackingEnabled && !purchaseNumber ? !purchaseTracking.trim() || !purchaseCost.trim() : !/^\d{8,40}$/.test(purchaseNumber)))}
                  onClick={() => void savePurchaseInfo()}>{purchaseBusy ? "保存中…" : pendingSource ? "保存采购来源" : "保存采购关联"}</button>
                {!purchaseReady && purchaseError && <button type="button"
                  onClick={() => setPurchaseReload((n) => n + 1)}>重新读取采购关联</button>}
                <button type="button" disabled={purchaseBusy} onClick={closePurchase}>取消</button>
              </div>
            </div>
          </div>
        </dialog>
      </>}
      {productSelection&&visible&&<OrderPurchaseProductDialog selection={productSelection}
        onPurchase={!stores.some(row=>row.id===productSelection.scope.storeId)||manualProtected(productSelection.scope)?undefined:()=>{
          setProductSelection(null);
          openPurchase(productSelection.orderId,productSelection.scope);
        }} onClose={()=>setProductSelection(null)} onNotice={setNotice}/>}
    </div>
  );
}
