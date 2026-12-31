import { useConfirmation } from "./uiInteractions";
import { listingTaskRefreshDecision } from "./productPaginationRules";
import { ProductPagination,lastProductPageOffset,validProductTotal } from "./ProductPagination";
import { resolvePublishedScope, visibleStoreMarkets } from "./storeSiteVisibility";
import { StoreSitePreferenceStatus, useStoreSitePreferences } from "./StoreSitePreferences";
import { useEffect, useRef, useState } from "react";
import { recordCacheHit } from "./DevelopmentDiagnostics";
import CopyBatchActions from "./CopyBatchActions";
import { copyBatchEnabled, cachedListingPage, cachedStores, ensureStoreConnection, invalidateListingPages, listingAccessDenied, listingErrorMessage, listStores, loadListingPage, storeRequest, watchStoreList, readableStoreError, StoreRequestError, type ListingInitializationStatus, type ListingPage, type ListingSyncTask, type Review, type StoreConnection, type StoreMarketplace } from "./stores";
import PublishedListingView, { type PublishedViewMode } from "./PublishedListingView";
import { listingSyncAggregateProgress, listingSyncPercent, listingSyncTaskPercent, listingSyncCountLabel, listingSyncScopeCounts } from "./listingSyncProgress";
import { usePublishedDraftGuard } from "./publishedDraftGuard";
import { DesktopToolbarScope, toolbarStoreLabel } from "./DesktopToolbar";
import { Button, Input, Select } from "./ui";
import { marketplaceScopeLabel } from "./marketplaceLabels";
import type { CopyTaskStore } from "./copyTaskStore";

const eligibleStores = (items: StoreConnection[]) =>
  items.filter((store) => store.status === "connected" || store.status === "token_expired");
const reviewReasons: Record<string, string> = {
  detail_field_format: "详情字段格式异常",
  detail_payload_unreadable: "详情响应无法解析，归属待核实",
  detail_identity_mismatch: "详情归属与授权范围不一致",
  search_response_invalid: "搜索响应格式异常",
  search_identity_mismatch: "搜索归属与授权范围不一致",
  listing_scan_incomplete: "平台报告的商品总数尚未全部发现，已暂停以防漏同步",
  listing_scan_restart_limit: "扫描游标多次过期，已暂停自动同步，可重新扫描",
};
function listingRetryReason(errorCode: string) {
  if (!errorCode) return "";
  if (errorCode === "listing_scan_incomplete") return "商品总数未对齐，正在重新扫描";
  return listingErrorMessage(errorCode);
}

const pageSize = 20;
type BeginSync = () => (() => void) | undefined;


function message(error: unknown) {
  if (error instanceof Error && error.name === "TimeoutError") {
    return "请求超时，请检查网络后重试。服务器后台任务状态不会丢失。";
  }
  if (error instanceof Error && /Failed to fetch/i.test(error.message)) {
    return "网络请求未完成，已保存的商品不会丢失。可检查网络后继续同步。";
  }
  return readableStoreError(error, "无法读取已刊登商品");
}

export default function PublishedListingsPage({ beginSync, installingUpdate, visible = true, copyTaskStore, onOpenOwnProduct, onOpenStoreSettings }: {
  beginSync: BeginSync; installingUpdate: boolean; visible?: boolean; copyTaskStore: CopyTaskStore;
  onOpenOwnProduct: (id:string, guard:()=>boolean)=>void;
  onOpenStoreSettings: () => void;
}) {
  const { hidden } = useStoreSitePreferences();
  const [stores, setStores] = useState(() => {
    const cached = cachedStores();
    return cached && eligibleStores(cached);
  });
  const storeCacheReported = useRef(false);
  const [storeId, setStoreId] = useState("");
  const [scope, setScope] = useState("");
  const draftGuard = usePublishedDraftGuard();
  const { hasUnsaved } = draftGuard;
  const [editing, setEditing] = useState<{ store: string; scope: string } | null>(null);
  async function openProduct(id: string) {
    if (hasUnsaved() && !await draftGuard.confirmDiscard()) return;
    onOpenOwnProduct(id, () => {
      setEditing(null);
      return draftGuard.discard();
    });
  }
  async function allowDiscard() {
    if (!await draftGuard.allowDiscard()) return false;
    setEditing(null);
    return true;
  }
  const [error, setError] = useState("");
  useEffect(() => {
    if (!storeCacheReported.current && cachedStores()) {
      storeCacheReported.current = true;
      recordCacheHit("/api/v1/stores");
    }
    const controller = new AbortController();
    const unwatch = watchStoreList((items) => setStores(eligibleStores(items)));
    listStores().then(async (items) => {
      if (controller.signal.aborted) return;
      const expired = items.filter((store) => store.operations_enabled !== false && store.status === "token_expired");
      if (!expired.length) return;
      const outcomes = await Promise.allSettled(expired.map((store) => ensureStoreConnection(store.id, controller.signal)));
      if (controller.signal.aborted) return;
      const failure = outcomes.find((outcome) => outcome.status === "rejected");
      if (failure) setError(message(failure.reason));
    }).catch((e: unknown) => {
      if (!controller.signal.aborted) setError(message(e));
    });
    return () => { controller.abort(); unwatch(); };
  }, []);

  const store = stores?.find((item) => item.id === storeId) ?? stores?.[0];
  const verifiedMarkets = store?.marketplaces_status === "verified"
    ? store.marketplaces.filter((market) => market.site_id && market.logistic_type) : [];
  const markets = store ? visibleStoreMarkets(hidden, store.id, verifiedMarkets) : [];
  const marketKey = (market: StoreMarketplace) => market.site_id + ":" + market.logistic_type;
  const scopeValue = resolvePublishedScope(verifiedMarkets.map(marketKey), markets.map(marketKey), scope,
    editing && editing.store === store?.id ? editing.scope : "");
  const scopeSeller = verifiedMarkets.find(market => marketKey(market) === scopeValue)?.user_id;
  const pinnedMarket = scopeValue && !markets.some(market => marketKey(market) === scopeValue)
    ? verifiedMarkets.find(market => marketKey(market) === scopeValue) : undefined;
  function onDirtyChange(dirty: boolean) {
    draftGuard.onDirtyChange(dirty);
    setEditing(current => !dirty || !store || !scopeValue ? null
      : current?.store === store.id && current.scope === scopeValue ? current
        : { store: store.id, scope: scopeValue });
  }
  return <div className="published-page">
    <div className="page-heading">
      <h1>已刊登商品</h1>
    </div>
    <StoreSitePreferenceStatus />
    {copyBatchEnabled&&copyTaskStore&&<CopyBatchActions store={copyTaskStore} disabled={installingUpdate||hasUnsaved()}
      openProduct={openProduct} storeLabel={id=>{
        const item=stores?.find(entry=>entry.id===id);
        return item?toolbarStoreLabel(item):id;
      }}/>}
    {error && <p role="alert" className="published-alert">{error}</p>}
    {!stores && !error && <p role="status">正在读取店铺…</p>}
    {stores?.length === 0 && <div className="published-empty"><p>暂无已连接店铺。请检查授权状态。</p><Button size="compact" onClick={onOpenStoreSettings}>前往店铺管理</Button></div>}
    {store && <>
      <div className="published-top-filters">
        <DesktopToolbarScope visible={visible}>
        <label><span>店铺</span>
          <Select className="published-scope-select" aria-label="刊登店铺" value={store.id} onChange={async (event) => { const next = event.target.value; if (!hasUnsaved() || await allowDiscard()) { setStoreId(next); setScope(""); } }}>
            {stores?.map((item) => <option key={item.id} value={item.id}>{toolbarStoreLabel(item)}</option>)}
          </Select>
        </label>
        <label><span>站点</span>
          <Select className="published-scope-select" aria-label="刊登站点和物流模式" value={scopeValue} onChange={async (event) => { const next = event.target.value; if (!hasUnsaved() || await allowDiscard()) setScope(next); }} disabled={markets.length === 0 && !pinnedMarket}>
            {pinnedMarket && <option value={scopeValue}>{marketplaceScopeLabel(pinnedMarket.site_id, pinnedMarket.logistic_type)} · 编辑中</option>}
            {markets.map((market) => {
              const value = market.site_id + ":" + market.logistic_type;
              return <option key={value} value={value}>{marketplaceScopeLabel(market.site_id, market.logistic_type)}</option>;
            })}
          </Select>
        </label>
        </DesktopToolbarScope>
        <span className="published-filter-hint">{pinnedMarket ? "当前站点已隐藏。保存或放弃修改后生效。" : "每个站点的数据独立显示"}</span>
      </div>
      {store.operations_enabled===false&&<p className="published-filter-hint">店铺已停用，历史商品仍可查看；请在店铺管理重新启用后继续操作。</p>}
      <div className="published-sync-layout">
      <ListingInitialization key={store.id} store={store} markets={verifiedMarkets} scope={scopeValue}
        beginSync={beginSync} installingUpdate={installingUpdate}
        allowDiscard={allowDiscard} hasUnsaved={hasUnsaved} />
      {scopeValue
        ? <ListingScope key={store.id + ":" + scopeValue + ":" + scopeSeller} store={store.id} storeLabel={toolbarStoreLabel(store)} scope={scopeValue}
            beginSync={beginSync} installingUpdate={installingUpdate} storePaused={store.operations_enabled===false} allowDiscard={allowDiscard}
            onDirtyChange={onDirtyChange} hasUnsaved={hasUnsaved} copyTaskStore={copyTaskStore} onOpenOwnProduct={openProduct} />
        : <div className="published-empty"><p>{verifiedMarkets.length ? "该店铺没有显示的站点，可在店铺管理中重新打开。" : "该店铺尚无已验证的站点，请检查站点关联。"}</p><Button size="compact" onClick={onOpenStoreSettings}>前往店铺管理</Button></div>}
      </div>
    </>}
  </div>;
}

function ListingInitialization({ store, markets, scope, beginSync, installingUpdate, allowDiscard, hasUnsaved }: {
  store: StoreConnection;
  markets: StoreMarketplace[];
  scope: string;
  beginSync: BeginSync;
  installingUpdate: boolean;
  allowDiscard: () => Promise<boolean>;
  hasUnsaved: () => boolean;
}) {
  const ask = useConfirmation();
  const [status, setStatus] = useState<ListingInitializationStatus | null>(null);
  const [expandedRun,setExpandedRun]=useState<string|null>(null);
  useEffect(()=>setExpandedRun(null),[scope]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const path = "/api/v1/stores/" + encodeURIComponent(store.id) + "/published-listings/sync";
  const verified = store.marketplaces_status === "verified" && markets.length > 0;
  const mappingKey = markets.map(market => [market.site_id, market.logistic_type, market.user_id].join(":")).sort().join("|");
  const scopesChanged = status?.scopes_changed === true;
  const active = !scopesChanged && (status?.state === "queued" || status?.state === "running" || status?.state === "retry_wait");
  const needsReview = !scopesChanged && status?.state === "needs_review";

  useEffect(() => {
    if (!verified) {
      setStatus(null);
      setLoading(false);
      return;
    }
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let controller: AbortController | undefined;
    const poll = async () => {
      controller = new AbortController();
      try {
        const next = await storeRequest<ListingInitializationStatus>(path, "GET",
          AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)]), true);
        if (cancelled) return;
        setStatus(next);
        setError("");
        setLoading(false);
        // Keep the parent summary in sync while any child is running or awaits
        // manual review; a child can be restarted from its selected site view.
        timer = setTimeout(poll, next.state === "queued" || next.state === "running" ||
          next.state === "retry_wait" || next.state === "needs_review" ? 3_000 : 8_000);
      } catch (e) {
        if (cancelled || controller?.signal.aborted) return;
        setLoading(false);
        if (e instanceof StoreRequestError && e.status === 404) {
          setStatus(null);
          setError("");
          timer = setTimeout(poll, 10_000);
          return;
        }
        setError(message(e));
        timer = setTimeout(poll, 8_000);
      }
    };
    setLoading(true);
    void poll();
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
      controller?.abort();
    };
  }, [path, refresh, store.id, verified, mappingKey]);

  async function start() {
    if (store.operations_enabled===false || busy || !verified || active || needsReview || installingUpdate) return;
    if (hasUnsaved() && !await allowDiscard()) return;
    if (status && !scopesChanged && !await ask("这将重新扫描当前店铺全部 " + markets.length +
      " 个已验证站点/物流范围，并更新本地商品数据。已保存的商品不会删除。确认重新初始化全部站点吗？", "重新扫描")) return;
    const finish = beginSync();
    if (!finish) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await storeRequest<{ run_id: string; state: string }>(scopesChanged ? path + "?resume=1" : path, "POST", undefined, true);
      setNotice("已提交 · 后台运行，关闭客户端不影响同步。");
      setRefresh(value => value + 1);
    } catch (e) {
      setError(message(e));
      setNotice(e instanceof StoreRequestError && e.code==="store_operations_paused" ? "店铺已停用，本次未提交，历史任务仍可查看。" : "提交结果未确认，请刷新进度核实。");
      setRefresh(value => value + 1);
    } finally {
      finish();
      setBusy(false);
    }
  }

  function childState(item: ListingSyncTask) {
    if (item.state === "completed") return "已完成";
    if (item.state === "failed") return "失败 · " + listingErrorMessage(item.error_code);
    if (item.state === "needs_review") return "待核实";
    if (item.state === "retry_wait") {
      const reason = listingRetryReason(item.error_code);
      return "等待重试" + (reason ? " · " + reason : "");
    }
    if (item.state === "running") return item.scan_complete ? "处理中" : "扫描中";
    return "排队中";
  }

  const stateLabel = !status&&loading ? "读取状态…" : !status&&error ? "状态待核实" : status?.scopes_changed ? "站点范围已变化"
    : status?.state === "completed" ? "全部站点初始化完成"
      : status?.state === "failed" ? "初始化有站点失败"
        : status?.state === "needs_review" ? "初始化暂停，等待人工核实"
          : status?.state === "retry_wait" ? "初始化等待自动重试"
            : status ? "正在初始化全店商品" : "尚未初始化";
  const aggregate = status ? listingSyncAggregateProgress(status.items) : null;
  const progress = listingSyncPercent(aggregate?.ratio === 1 && status?.state !== "completed" ? 0.99 : aggregate?.ratio);
  const progressLabel = aggregate ? listingSyncCountLabel(aggregate) : "";

  const attention=!!(status?.scopes_changed||status?.state==="failed"||needsReview||status?.failed_scopes||status?.needs_review_scopes||(!active&&status?.active_scopes));
  const canToggle=!!status&&!active&&!attention&&!error&&!busy&&verified;
  const expanded=!!status&&(!!active||attention||expandedRun===status.id);
  useEffect(()=>{if(active)setExpandedRun(null);},[active,status?.id]);
  return <section className={"published-sync-bar published-init-bar"+(!expanded?" is-compact":"")} aria-label="全店全站点初始化同步">
    <div className="published-sync-main">
      <div className="published-sync-heading">
        <h2>全店全站点初始化</h2>
        <span className="published-sync-state">{scopesChanged ? "站点映射已变化" : stateLabel}</span>
        <span className="published-sync-context">{verified ? markets.length + " 个站点已验证" : "请先完成店铺站点映射验证"}</span>
        {!expanded&&!!status?.partial&&<span className="published-sync-attention">部分响应 {status.partial}</span>}
        {!expanded&&!!status?.snapshot_rejected&&<span className="published-sync-attention">其中未采用快照 {status.snapshot_rejected}</span>}
        {!expanded&&!!status?.skipped&&<span className="published-sync-attention">跳过 {status.skipped}</span>}
      </div>
      {status && expanded && <>
        {progress !== null && <div className="published-progress" role="progressbar" aria-label="全店初始化进度"
          aria-valuemin={0} aria-valuemax={100} aria-valuenow={progress}>
          <span style={{ width: progress + "%" }} />
        </div>}
        <div className="published-sync-stats">
          <span>{status.completed_scopes}/{status.total_scopes} 站点完成</span>
          <span>{progressLabel}</span>
          <span>保存 {status.saved}</span>
          {!!status.skipped && <span>跳过 {status.skipped}</span>}
          {!!status.snapshot_rejected && <span>其中未采用快照 {status.snapshot_rejected}</span>}
          {!!status.partial && <span>部分响应 {status.partial}</span>}
          {!scopesChanged && status.active_scopes>0 && <span>后台运行 · 关闭客户端不影响同步</span>}
          {!!status.needs_review_scopes && <span>待核实 {status.needs_review_scopes}</span>}
          {!!status.failed_scopes && <span>失败 {status.failed_scopes}</span>}
        </div>
      </>}
    </div>
    <div className="published-sync-actions">
      {canToggle && <Button size="compact" variant="secondary" onClick={() => setExpandedRun(expanded ? null : status!.id)}
        aria-expanded={expanded}>{expanded ? "收起初始化详情" : "查看初始化详情"}</Button>}
      <button className="primary-action" type="button" onClick={() => void start()}
        disabled={store.operations_enabled===false || !verified || installingUpdate || busy || loading || !!active || !!needsReview}>
        {busy ? "提交中…" : active ? "初始化中" : needsReview ? "等待核实" :
          scopesChanged ? "按新站点继续同步" :
          status?.state === "completed" || status?.state === "failed" ? "重新初始化" : "开始全店同步"}
      </button>
    </div>
    {loading && <p className="published-sync-loading" role="status">读取进度…</p>}
    {status?.scopes_changed && <p className="published-alert" role="alert">店铺站点映射已变化，下方为历史进度。可按当前站点继续同步，已有断点会保留。</p>}
    {notice && <p role="status">{notice}</p>}
    {error && <p role="alert">{error}</p>}
    {expanded && status?.items?.length ? <ul className="published-initialization-sites">
      {status.items.map(item => {
        const counts = listingSyncScopeCounts(item);
        const current = item.scan_complete ? counts.processed : counts.discovered;
        const itemProgress = listingSyncTaskPercent(item);
        const itemProgressLabel = item.scan_complete ? "处理" : "发现";
        return <li key={item.id}>
          <div className="published-site-heading">
            <strong>{marketplaceScopeLabel(item.site_id ?? "", item.logistic_type)}</strong>
            <span>{childState(item)}</span>
          </div>
          {itemProgress !== null && <div className="published-progress" role="progressbar"
            aria-label={marketplaceScopeLabel(item.site_id ?? "", item.logistic_type) + " 同步进度"}
            aria-valuemin={0} aria-valuemax={100} aria-valuenow={itemProgress}>
            <span style={{ width: itemProgress + "%" }} />
          </div>}
          <span>{itemProgressLabel} {current}{counts.total !== null ? "/" + counts.total : " 件"} · 保存 {item.saved}
            {item.skipped>0 ? " · 跳过 "+item.skipped : ""}
            {item.partial>0 ? " · 部分响应 "+item.partial : ""}</span>
        </li>;
      })}
    </ul> : null}
  </section>;
}

function ListingScope({ store, storeLabel, scope, beginSync, installingUpdate, storePaused, allowDiscard, onDirtyChange, hasUnsaved, copyTaskStore, onOpenOwnProduct }: {
  store: string; storeLabel: string; scope: string; beginSync: BeginSync; installingUpdate: boolean; storePaused:boolean;
  allowDiscard: () => Promise<boolean>; onDirtyChange: (dirty: boolean) => void; hasUnsaved: () => boolean;
  copyTaskStore: CopyTaskStore; onOpenOwnProduct: (id:string)=>void;
}) {
  const ask = useConfirmation();
  const [offset, setOffset] = useState(0);
  const [searchDraft,setSearchDraft]=useState("");
  const [query,setQuery]=useState("");
  const searchActive=useRef(false);
  const [revision, setRevision] = useState(0);
  const [total,setTotal]=useState<number|null>(null);
  const [totalCurrent,setTotalCurrent]=useState(false);
  const countRequested=useRef(true);
  const lastCountPath=useRef('');
  const [selectedId, setSelectedId] = useState("");
  const [mode, setMode] = useState<PublishedViewMode>("family");
  const [listingGrid, setListingGrid] = useState(false);
  const [notice, setNotice] = useState("");
  const active = useRef(false);
  const lastCacheHitPath = useRef("");
  const lastTask = useRef<{id:string;state:ListingSyncTask["state"];processed:number;saved:number}|null>(null);
  const [task, setTask] = useState<ListingSyncTask | null>(null);
  const [expandedTask,setExpandedTask]=useState<string|null>(null);
  const [taskLoading, setTaskLoading] = useState(true);
  const [taskRefresh, setTaskRefresh] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [readError, setReadError] = useState("");
  const [reading, setReading] = useState(true);
  const [site, logistic = ""] = scope.split(":");
  const path = "/api/v1/stores/" + encodeURIComponent(store) + "/published-listings?" +
    new URLSearchParams({ site, logistic_type: logistic, ...(query?{q:query}:{}) }).toString();
  const taskPath = "/api/v1/stores/" + encodeURIComponent(store) + "/published-listings/sync?" +
    new URLSearchParams({ site, logistic_type: logistic }).toString();
  const pagePath = path + "&offset=" + offset;
  const [loaded, setLoaded] = useState<{ path: string; page?: ListingPage }>();
  const page = loaded?.path === pagePath ? loaded.page : cachedListingPage(pagePath);

  useEffect(() => {
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let controller: AbortController | undefined;
    const poll = async () => {
      controller = new AbortController();
      try {
        const status = await storeRequest<ListingSyncTask>(taskPath, "GET",
          AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)]), true);
        if (cancelled) return;
        setTask(status);
        setError("");
        setTaskLoading(false);
        const decision=listingTaskRefreshDecision(lastTask.current,status);
        lastTask.current={id:status.id,state:status.state,processed:status.processed,saved:status.saved};
        if(decision.changed)setTotalCurrent(false);
        // All settled/paused child states can have a committed prefix, not
        // only completed. Recount once per observed id/state transition.
        if(decision.count)countRequested.current=true;
        if(decision.refresh&&(!searchActive.current||decision.count)){
          invalidateListingPages(store);
          setRevision(value=>value+1);
        }
        if (status.state === "queued" || status.state === "running" || status.state === "retry_wait") {
          timer = setTimeout(poll, 2_000);
        }
      } catch (e) {
        if (cancelled || controller?.signal.aborted) return;
        setTaskLoading(false);
        if (e instanceof StoreRequestError && e.status === 404) {
          // The parent initialization may have just created this child task,
          // or the selected scope may not have one yet. Keep a slow poll so
          // this panel recovers without changing stores or reopening the app.
          if(lastTask.current){setTotalCurrent(false);}
          setTask(null);
          setError("");
          timer = setTimeout(poll, 30_000);
          return;
        }
        setError(message(e));
        timer = setTimeout(poll, 5_000);
      }
    };
    setTaskLoading(true);
    void poll();
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
      controller?.abort();
    };
  }, [taskPath, taskRefresh, store]);

  useEffect(() => {
    // One cache-hit event per page navigation; background GET still revalidates.
    if (lastCacheHitPath.current !== pagePath && loaded?.path !== pagePath && cachedListingPage(pagePath)) {
      lastCacheHitPath.current = pagePath;
      recordCacheHit(pagePath);
    }
    const controller = new AbortController();
    setReading(true);
    setReadError("");
    const needCount=countRequested.current||lastCountPath.current!==pagePath;
    if(needCount){
      // Consume before dispatch. Failure or ordinary progress polling must not
      // retry a potentially expensive count; manual refresh/page changes can.
      countRequested.current=false;
      lastCountPath.current=pagePath;
      setTotalCurrent(false);
    }
    loadListingPage(pagePath, controller.signal, needCount).then((next) => {
      if (controller.signal.aborted) return;
      if(needCount){const count=validProductTotal(next.total);setTotal(count);setTotalCurrent(count!==null);
        if(count!==null&&offset>lastProductPageOffset(count,pageSize)&&!hasUnsaved()){
          const fallback=lastProductPageOffset(count,pageSize);
          // Same scope, known total; the fallback needs rows, not another count.
          lastCountPath.current=path+"&offset="+fallback;
          setOffset(fallback);return;}}
      setLoaded({ path: pagePath, page: next });
      setSelectedId((old) => next.items.some((item) => item.id === old) ? old : "");
    }).catch((e: unknown) => {
      if (!controller.signal.aborted) {
        if (listingAccessDenied(e)) {
          invalidateListingPages(store);
          setTotal(null);
          setTotalCurrent(false);
          setSelectedId("");
          setLoaded({ path: pagePath });
        }
        setTotalCurrent(false);
        setReadError(message(e));
      }
    }).finally(() => {
      if (!controller.signal.aborted) setReading(false);
    });
    return () => controller.abort();
  }, [pagePath, revision, store]);

  async function submitSearch(value:string) {
    const next=value.trim();
    if(Array.from(next).length>120||busy||(hasUnsaved()&&!await allowDiscard()))return;
    setSearchDraft(next);
    searchActive.current=!!next;
    countRequested.current=true;
    setTotal(null);setTotalCurrent(false);setSelectedId("");setOffset(0);setReading(true);
    setQuery(next);setRevision(value=>value+1);
  }

  async function sync(restart = false, skip?: Review, retryReview?: Review) {
    if (storePaused || installingUpdate || active.current) return;
    if (hasUnsaved() && !await allowDiscard()) return;
    const finishSync = beginSync();
    if (!finishSync) return;
    active.current = true;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      // Only this explicit user action creates or resumes a durable server task.
      // The request is short-lived; aborting the client request must never own
      // the lifetime of the background worker.
      if (retryReview) {
        await storeRequest<{ state: string }>(taskPath + "&retry_review=1", "POST", undefined, true,
          JSON.stringify({ listing_id: retryReview.listing_id }));
      } else if (skip) {
        await storeRequest<{ state: string }>(taskPath + "&skip_invalid=1", "POST", undefined, true,
          JSON.stringify({ listing_id: skip.listing_id }));
      } else if (restart) {
        await storeRequest<{ task_id: string; state: string }>(taskPath + "&restart=1", "POST", undefined, true);
      } else {
        throw new Error("全量初始化请使用页面顶部的全店全站点入口");
      }
      setNotice("已提交 · 后台运行，关闭客户端不影响同步。");
      setTaskLoading(true);
      setTaskRefresh((value) => value + 1);
    } catch (e) {
      setError(message(e));
      setNotice(e instanceof StoreRequestError && e.code==="store_operations_paused" ? "店铺已停用，本次未提交，历史任务仍可查看。" : "提交结果未确认，请刷新进度核实。");
      setTaskRefresh((value) => value + 1);
    } finally {
      finishSync();
      active.current = false;
      setBusy(false);
    }
  }

  const taskPercent = task ? listingSyncTaskPercent(task) : null;
  const taskCounts = task ? listingSyncScopeCounts(task) : null;
  const taskActive = task?.state === "queued" || task?.state === "running" || task?.state === "retry_wait";
  const taskNeedsReview = task?.state === "needs_review";
  const taskAttention=taskNeedsReview||task?.state==="failed";
  const taskExpanded=!!task&&(!!taskActive||taskAttention||expandedTask===task.id);
  useEffect(()=>{if(taskActive)setExpandedTask(null);},[taskActive,task?.id]);
  const canRestart = task?.state === "failed" || (taskNeedsReview &&
    (!task?.review || task.review.reason === "listing_scan_incomplete" || task.review.reason === "listing_scan_restart_limit"));

  return <>
    <div className={"published-sync-bar published-scope-bar"+(!taskExpanded?" is-compact":"")}>
    {(canRestart||taskNeedsReview)&&<p className="page-actions">
      {canRestart && <button className="primary-action" type="button" onClick={() => void sync(true)}
        disabled={storePaused || installingUpdate || busy || reading || taskLoading || !!readError || !!taskActive}>
        {taskNeedsReview ? "重新开始此站点扫描" : "重新扫描此站点"}
      </button>}
      {task?.state === "needs_review" && task.review?.listing_id &&
        <button type="button" disabled={storePaused || installingUpdate || busy || reading || taskLoading || !!readError}
          onClick={async () => {
            const current = task.review;
            if (current && await ask("请先在 Mercado Libre 后台核实刊登 " + current.listing_id +
              " 的归属或数据。此操作不会跳过商品，而是重新读取；若异常仍存在会再次暂停。确认已核实并重新读取吗？", "重新读取")) {
              void sync(false, undefined, current);
            }
          }}>重新读取此商品</button>}
      {task?.state === "needs_review" && task.review?.skippable && task.review.listing_id &&
        <button type="button" disabled={storePaused || installingUpdate || busy || reading || taskLoading || !!readError}
          onClick={async () => {
            const current = task.review;
            if (current && await ask("若刊登 " + current.listing_id + " 复核后仍有格式异常，将记录跳过并继续。确认吗？", "跳过并继续")) {
              void sync(false, current);
            }
          }}>确认跳过并继续</button>}
    </p>}
    {installingUpdate && <p role="status">正在启动更新安装，重启后可查看服务器同步任务。</p>}
    {task && <div className="published-task-status" role="status">
      <div className="published-task-status-heading">
        <strong>{task.state === "completed" ? "同步完成" : task.state === "failed" ? "同步失败" :
          task.state === "needs_review" ? "等待核实" : task.state === "retry_wait" ? "等待重试" :
            task.state === "queued" ? "排队中" : task.scan_complete ? "处理商品详情" : "扫描商品"}</strong>
        {!taskExpanded&&!!task.partial&&<span className="published-sync-attention">部分响应 {task.partial}</span>}
        {!taskExpanded&&!!task.snapshot_rejected&&<span className="published-sync-attention">其中未采用快照 {task.snapshot_rejected}</span>}
        {!taskExpanded&&!!task.skipped&&<span className="published-sync-attention">跳过 {task.skipped}</span>}
        {taskExpanded&&<span>{task.scan_complete ? "处理 " + taskCounts!.processed : "发现 " + taskCounts!.discovered}
          {taskCounts!.total !== null ? "/" + taskCounts!.total : " 件"} · 保存 {task.saved}
          {task.skipped>0 ? " · 跳过 "+task.skipped : ""}
          {task.snapshot_rejected ? " · 其中未采用快照 "+task.snapshot_rejected : ""}
          {task.partial>0 ? " · 部分响应 "+task.partial : ""}</span>}
      </div>
      {taskExpanded&&taskPercent !== null && <div className="published-progress"
        role="progressbar" aria-label="当前站点同步进度" aria-valuemin={0} aria-valuemax={100}
        aria-valuenow={taskPercent}>
        <span style={{ width: taskPercent + "%" }} />
      </div>}
      {task.state === "needs_review" && <span>{task.review?.reason ? reviewReasons[task.review.reason] ?? task.review.reason : listingErrorMessage(task.error_code)}</span>}
      {task.state === "failed" && <span>{listingErrorMessage(task.error_code)}</span>}
      {task.state === "retry_wait" && !!task.error_code && <span>{listingRetryReason(task.error_code)}</span>}
      {taskActive && <span>后台运行 · 关闭客户端不影响同步</span>}
    </div>}
    {task&&!taskActive&&!taskAttention&&<Button size="compact" variant="secondary" onClick={()=>setExpandedTask(taskExpanded?null:task.id)} aria-expanded={taskExpanded}>{taskExpanded?"收起同步详情":"查看同步详情"}</Button>}
    {notice && <p role="status">{notice}</p>}
    {taskLoading && <p role="status">正在读取服务器同步状态…</p>}
    <p className="published-sync-time">最近同步 · {page?.synced_at
      ? new Date(page.synced_at).toLocaleString("zh-CN", { timeZone: "Asia/Shanghai", hourCycle: "h23" })
      : "暂无"}</p>
    </div>
    {error && <p role="alert">{error}</p>}
    {readError && <p role="alert">{readError} <button type="button" disabled={busy || reading}
      onClick={async () => { if (hasUnsaved() && !await allowDiscard()) return; setSelectedId(""); countRequested.current=true;setReading(true); setRevision((old) => old + 1); }}>重新读取商品列表</button></p>}
    <form className="published-browser-toolbar" onSubmit={e=>{e.preventDefault();submitSearch(searchDraft);}}>
      <label className="published-search"><span className="una-visually-hidden">搜索本站点全部已保存商品</span>
        <Input type="search" aria-label="搜索本站点全部商品" value={searchDraft} onChange={e=>setSearchDraft(e.target.value)} maxLength={120} placeholder="本站点 · 商品 ID / 标题 / SKU" title="完整商品 ID 优先查找；仅查 SKU 可输入 sku:商品规格码" /></label>
      <Button type="submit" disabled={busy}>搜索</Button>
      {(searchDraft||query)&&<Button type="button" disabled={busy} onClick={()=>submitSearch("")}>清空搜索</Button>}
      {page?.search_kind==="id"&&query&&<Button type="button" onClick={()=>submitSearch("sku:"+query)} disabled={busy}>按 SKU 查找同名编码</Button>}{query&&<span role="status">{page?.search_kind==="id"?"精确商品 ID":page?.search_kind==="sku"?"SKU 匹配":"匹配"}“{query}”{total!==null?` · ${total} 条${totalCurrent&&!taskActive?"":"（上次核实）"}`:""}</span>}
    </form>
    {reading && <p role="status">{page ? "正在更新已保存商品…" : "正在读取已保存商品…"}</p>}
    {!reading && page?.items.length === 0 && <p>{query?"本站点已保存商品中没有匹配项。":"此范围暂无已保存商品。"}</p>}
    {!!page?.items.length && <PublishedListingView
      onUpdated={()=>{invalidateListingPages(store);setRevision(v=>v+1);}} key={pagePath} listingGrid={listingGrid} onGridChange={setListingGrid} items={page.items} selectedId={selectedId} onSelect={setSelectedId} mode={mode} onModeChange={setMode} site={site} logistic={logistic} store={store} storeLabel={storeLabel}
      copyTaskStore={copyTaskStore} onOpenOwnProduct={onOpenOwnProduct} copyDisabled={storePaused || installingUpdate || busy || reading || hasUnsaved()}
      hasUnsaved={hasUnsaved} allowDiscard={allowDiscard} onDirtyChange={onDirtyChange} selectionDisabled={busy || reading}
    />}
    {(offset>0||page?.items.length||total!==null)?<ProductPagination offset={offset} pageSize={pageSize} total={total}
      hasMore={!!page?.has_more} disabled={reading} refreshing={!!taskActive||!totalCurrent}
      onChange={async value=>{if(!hasUnsaved()||await allowDiscard()){countRequested.current=true;setSelectedId("");setOffset(value);}}}/>:null}
  </>;
}
