import { useEffect, useRef, useState } from "react";
import { recordCacheHit } from "./DevelopmentDiagnostics";
import { cachedListingPage, cachedStores, ensureStoreConnection, invalidateListingPages, listingAccessDenied, listingErrorMessage, listStores, loadListingPage, storeRequest, watchStoreList, readableStoreError, StoreRequestError, type ListingInitializationStatus, type ListingPage, type ListingSyncTask, type Review, type StoreConnection, type StoreMarketplace } from "./stores";
import PublishedListingView, { type PublishedViewMode } from "./PublishedListingView";
import { usePublishedDraftGuard } from "./publishedDraftGuard";

const eligibleStores = (items: StoreConnection[]) =>
  items.filter((store) => store.status === "connected" || store.status === "token_expired");
const reviewReasons: Record<string, string> = {
  detail_field_format: "详情字段格式异常",
  detail_payload_unreadable: "详情响应无法解析，归属待核实",
  detail_identity_mismatch: "详情归属与授权范围不一致",
  search_response_invalid: "搜索响应格式异常",
  search_identity_mismatch: "搜索归属与授权范围不一致",
  listing_scan_incomplete: "平台报告的商品总数尚未全部发现，已暂停以防漏同步",
};
const pageSize = 20;
type BeginSync = () => (() => void) | undefined;

const SITE_LABELS: Record<string, string> = { MLM: "墨西哥 MX", MLB: "巴西 BR", MLA: "阿根廷 AR", MLC: "智利 CL", MCO: "哥伦比亚 CO" };

function message(error: unknown) {
  if (error instanceof Error && error.name === "TimeoutError") {
    return "请求超时，请检查网络后重试。服务器后台任务状态不会丢失。";
  }
  if (error instanceof Error && /Failed to fetch/i.test(error.message)) {
    return "网络请求未完成，已保存的商品不会丢失。可检查网络后继续同步。";
  }
  return readableStoreError(error, "无法读取已刊登商品");
}

export default function PublishedListingsPage({ beginSync, installingUpdate }: {
  beginSync: BeginSync; installingUpdate: boolean;
}) {
  const [stores, setStores] = useState(() => {
    const cached = cachedStores();
    return cached && eligibleStores(cached);
  });
  const storeCacheReported = useRef(false);
  const [storeId, setStoreId] = useState("");
  const [scope, setScope] = useState("");
  const { allowDiscard, onDirtyChange, hasUnsaved } = usePublishedDraftGuard();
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
      const expired = items.filter((store) => store.status === "token_expired");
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
  const markets = store?.marketplaces_status === "verified"
    ? store.marketplaces.filter((market) => market.site_id && market.logistic_type) : [];
  const scopeValue = markets.some((market) => market.site_id + ":" + market.logistic_type === scope)
    ? scope : markets[0] ? markets[0].site_id + ":" + markets[0].logistic_type : "";
  return <div className="published-page">
    <div className="page-heading">
      <div><h1>已刊登商品</h1><p>按站点管理已同步的商品与 SKU</p></div>
    </div>
    {error && <p role="alert" className="published-alert">{error}</p>}
    {!stores && !error && <p role="status">正在读取店铺…</p>}
    {stores?.length === 0 && <p className="published-empty">暂无已连接店铺。请先在店铺管理检查授权状态。</p>}
    {store && <>
      <div className="published-top-filters">
        <label>店铺
          <select value={store.id} onChange={(event) => { if (allowDiscard()) { setStoreId(event.target.value); setScope(""); } }}>
            {stores?.map((item) => <option key={item.id} value={item.id}>{item.nickname || item.seller_id}</option>)}
          </select>
        </label>
        <label>站点
          <select value={scopeValue} onChange={(event) => { if (allowDiscard()) setScope(event.target.value); }} disabled={markets.length === 0}>
            {markets.map((market) => {
              const value = market.site_id + ":" + market.logistic_type;
              return <option key={value} value={value}>{SITE_LABELS[market.site_id] || market.site_id} · {market.logistic_type}</option>;
            })}
          </select>
        </label>
        <span className="published-filter-hint">每个站点的数据独立显示</span>
      </div>
      <ListingInitialization key={store.id} store={store} markets={markets}
        beginSync={beginSync} installingUpdate={installingUpdate}
        allowDiscard={allowDiscard} hasUnsaved={hasUnsaved} />
      {scopeValue
        ? <ListingScope key={store.id + ":" + scopeValue} store={store.id} scope={scopeValue}
            beginSync={beginSync} installingUpdate={installingUpdate} allowDiscard={allowDiscard}
            onDirtyChange={onDirtyChange} hasUnsaved={hasUnsaved} />
        : <p className="published-empty">该店铺尚无已验证的站点，请到店铺管理检查站点关联。</p>}
    </>}
  </div>;
}

function ListingInitialization({ store, markets, beginSync, installingUpdate, allowDiscard, hasUnsaved }: {
  store: StoreConnection;
  markets: StoreMarketplace[];
  beginSync: BeginSync;
  installingUpdate: boolean;
  allowDiscard: () => boolean;
  hasUnsaved: () => boolean;
}) {
  const [status, setStatus] = useState<ListingInitializationStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const path = "/api/v1/stores/" + encodeURIComponent(store.id) + "/published-listings/sync";
  const verified = store.marketplaces_status === "verified" && markets.length > 0;
  const active = status?.state === "queued" || status?.state === "running" || status?.state === "retry_wait";
  const needsReview = status?.state === "needs_review";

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
  }, [path, refresh, store.id, verified]);

  async function start() {
    if (busy || !verified || active || needsReview || installingUpdate) return;
    if (hasUnsaved() && !allowDiscard()) return;
    if (status && !window.confirm("这将重新扫描当前店铺全部 " + markets.length +
      " 个已验证站点/物流范围，并更新本地商品数据。已保存的商品不会删除。确认重新初始化全部站点吗？")) return;
    const finish = beginSync();
    if (!finish) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await storeRequest<{ run_id: string; state: string }>(path, "POST", undefined, true);
      setNotice("全店全站点初始化任务已提交。服务器将分别执行各站点子任务，关闭客户端不影响进度。");
      setRefresh(value => value + 1);
    } catch (e) {
      setError(message(e));
      setNotice("如果提交响应中断，请刷新初始化状态确认服务器是否已接收。");
      setRefresh(value => value + 1);
    } finally {
      finish();
      setBusy(false);
    }
  }

  function childState(item: ListingSyncTask) {
    if (item.state === "completed") return "已完成";
    if (item.state === "failed") return "失败：" + listingErrorMessage(item.error_code);
    if (item.state === "needs_review") return "等待人工核实";
    if (item.state === "retry_wait") return item.error_code === "listing_scan_incomplete" ? "商品总数未对齐，等待重新扫描" : "限流/等待重试";
    if (item.state === "running") return item.scan_complete
      ? "处理详情 " + item.processed + "/" + (item.total ?? item.discovered)
      : "扫描中，已发现 " + item.discovered + "/" + (item.total ?? "未知");
    return "排队中";
  }

  const stateLabel = status?.scopes_changed ? "店铺站点映射已变化，以下为旧任务进度"
    : status?.state === "completed" ? "全部站点初始化完成"
      : status?.state === "failed" ? "初始化有站点失败"
        : status?.state === "needs_review" ? "初始化暂停，等待人工核实"
          : status?.state === "retry_wait" ? "初始化等待自动重试"
            : status ? "正在初始化全店商品" : "尚未初始化";
  const progressText = status
    ? "站点范围 " + status.total_scopes + " · 已完成 " + status.completed_scopes +
      " · 执行中 " + status.active_scopes + " · 待核实 " + status.needs_review_scopes +
      " · 失败 " + status.failed_scopes + " · 发现 " + status.discovered +
      " · 保存 " + status.saved + " · 跳过 " + status.skipped + " · 部分响应 " + status.partial
    : "一次创建全部已验证站点的独立子任务；不自动开始，只有点击后才执行。";

  return <section className="published-sync-bar" aria-label="全店全站点初始化同步">
    <div>
      <h2>全店全站点初始化同步</h2>
      <p>{verified
        ? "当前店铺已验证 " + markets.length + " 个站点/物流范围。一次点击，后台分别创建子任务并按平台限流调度。"
        : "当前店铺尚未完成站点映射验证，暂不能执行全站点初始化同步。"}</p>
    </div>
    <p className="page-actions">
      <button className="primary-action" type="button" onClick={() => void start()}
        disabled={!verified || installingUpdate || busy || loading || !!active || !!needsReview}>
        {busy ? "正在提交…" : active ? "全站点初始化进行中" : needsReview ? "部分站点待人工核实"
          : status?.state === "completed" || status?.state === "failed" ? "重新初始化全部站点" : "全店全站点初始化同步"}
      </button>
      {!!status?.needs_review_scopes && <span role="status">有 {status.needs_review_scopes} 个站点/物流范围待人工核实；其他范围按各自状态继续执行，处理后可恢复。</span>}
    </p>
    {loading && <p role="status">正在读取服务器初始化状态…</p>}
    {status && <p role="status">{stateLabel} · {progressText}</p>}
    {status?.scopes_changed && <p role="alert">当前店铺的站点或卖家映射已变化。这里显示的是旧范围的进度，不代表新范围已同步；旧任务结束后，可按当前已验证映射重新初始化。</p>}
    {!status && !loading && verified && <p>{progressText}</p>}
    {notice && <p role="status">{notice}</p>}
    {error && <p role="alert">{error}</p>}
    {status?.items?.length ? <ul className="published-initialization-sites">
      {status.items.map(item => <li key={item.id}>
        <strong>{SITE_LABELS[item.site_id ?? ""] || item.site_id} · {item.logistic_type}</strong>
        <span>{childState(item)} · 发现 {item.discovered} · 保存 {item.saved} · 跳过 {item.skipped} · 部分响应 {item.partial}</span>
      </li>)}
    </ul> : null}
  </section>;
}

function ListingScope({ store, scope, beginSync, installingUpdate, allowDiscard, onDirtyChange, hasUnsaved }: {
  store: string; scope: string; beginSync: BeginSync; installingUpdate: boolean;
  allowDiscard: () => boolean; onDirtyChange: (dirty: boolean) => void; hasUnsaved: () => boolean;
}) {
  const [offset, setOffset] = useState(0);
  const [revision, setRevision] = useState(0);
  const [selectedId, setSelectedId] = useState("");
  const [mode, setMode] = useState<PublishedViewMode>("family");
  const [notice, setNotice] = useState("");
  const active = useRef(false);
  const lastCacheHitPath = useRef("");
  const lastProcessed = useRef<number | null>(null);
  const [task, setTask] = useState<ListingSyncTask | null>(null);
  const [taskLoading, setTaskLoading] = useState(true);
  const [taskRefresh, setTaskRefresh] = useState(0);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [readError, setReadError] = useState("");
  const [reading, setReading] = useState(true);
  const [site, logistic = ""] = scope.split(":");
  const path = "/api/v1/stores/" + encodeURIComponent(store) + "/published-listings?" +
    new URLSearchParams({ site, logistic_type: logistic }).toString();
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
        if (lastProcessed.current !== status.processed || status.state === "completed") {
          lastProcessed.current = status.processed;
          invalidateListingPages(store);
          setRevision((value) => value + 1);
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
    loadListingPage(pagePath, controller.signal).then((next) => {
      if (controller.signal.aborted) return;
      setLoaded({ path: pagePath, page: next });
      setSelectedId((old) => next.items.some((item) => item.id === old) ? old : "");
    }).catch((e: unknown) => {
      if (!controller.signal.aborted) {
        if (listingAccessDenied(e)) {
          invalidateListingPages(store);
          setSelectedId("");
          setLoaded({ path: pagePath });
        }
        setReadError(message(e));
      }
    }).finally(() => {
      if (!controller.signal.aborted) setReading(false);
    });
    return () => controller.abort();
  }, [pagePath, revision, store]);

  async function sync(restart = false, skip?: Review, retryReview?: Review) {
    if (active.current) return;
    if (hasUnsaved() && !allowDiscard()) return;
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
      setNotice("同步任务已提交到服务器。关闭客户端不影响同步。");
      setTaskLoading(true);
      setTaskRefresh((value) => value + 1);
    } catch (e) {
      setError(message(e));
      setNotice("如果提交响应中断，请刷新任务状态确认服务器是否已接收。");
      setTaskRefresh((value) => value + 1);
    } finally {
      finishSync();
      active.current = false;
      setBusy(false);
    }
  }

  const taskActive = task?.state === "queued" || task?.state === "running" || task?.state === "retry_wait";
  const taskNeedsReview = task?.state === "needs_review";
  const canRestart = task?.state === "failed" || (taskNeedsReview &&
    (!task?.review || task.review.reason === "listing_scan_incomplete"));

  return <>
    <div className="published-sync-bar">
    <p className="page-actions">
      {canRestart && <button className="primary-action" type="button" onClick={() => void sync(true)}
        disabled={installingUpdate || busy || reading || taskLoading || !!readError || !!taskActive}>
        {taskNeedsReview ? "重新开始此站点扫描" : "重新扫描此站点"}
      </button>}
      {task?.state === "needs_review" && task.review?.listing_id &&
        <button type="button" disabled={installingUpdate || busy || reading || taskLoading || !!readError}
          onClick={() => {
            const current = task.review;
            if (current && window.confirm("请先在 Mercado Libre 后台核实刊登 " + current.listing_id +
              " 的归属或数据。此操作不会跳过商品，而是重新读取；若异常仍存在会再次暂停。确认已核实并重新读取吗？")) {
              void sync(false, undefined, current);
            }
          }}>重新读取此商品</button>}
      {task?.state === "needs_review" && task.review?.skippable && task.review.listing_id &&
        <button type="button" disabled={installingUpdate || busy || reading || taskLoading || !!readError}
          onClick={() => {
            const current = task.review;
            if (current && window.confirm("若刊登 " + current.listing_id + " 复核后仍有格式异常，将记录跳过并继续。确认吗？")) {
              void sync(false, current);
            }
          }}>确认跳过并继续</button>}
    </p>
    {installingUpdate && <p role="status">正在启动更新安装，重启后可查看服务器同步任务。</p>}
    {task && <p role="status">
      {task.state === "queued" || task.state === "running" || task.state === "retry_wait"
        ? task.state === "retry_wait" && task.error_code === "listing_scan_incomplete"
          ? `平台报告总数尚未全部发现，正在重新扫描：已发现 ${task.discovered}/${task.total ?? "未知"} 件。`
          : task.scan_complete
            ? `正在处理商品详情：已处理 ${task.processed}/${task.total ?? task.discovered} 件，保存 ${task.saved}，跳过 ${task.skipped}，部分响应 ${task.partial}。`
            : `正在扫描商品：已发现 ${task.discovered}/${task.total ?? "未知"} 件。`
        : task.state === "completed"
          ? `同步完成：共 ${task.discovered} 件，保存 ${task.saved}，跳过 ${task.skipped}，部分响应 ${task.partial}。`
          : task.state === "needs_review"
            ? "同步暂停，等待人工核实：" + (task.review?.reason ? (reviewReasons[task.review.reason] ?? task.review.reason) : listingErrorMessage(task.error_code))
            : "同步失败：" + listingErrorMessage(task.error_code)}
      {taskActive && " 服务器后台同步中，关闭客户端不影响同步。"}
    </p>}
    {notice && <p role="status">{notice}</p>}
    {taskLoading && <p role="status">正在读取服务器同步状态…</p>}
    <p className="published-sync-time">最近成功 {page?.synced_at
      ? new Date(page.synced_at).toLocaleString("zh-CN", { timeZone: "Asia/Shanghai", hourCycle: "h23" })
      : "暂无"}（北京时间） · 服务器后台任务独立运行</p>
    </div>
    {error && <p role="alert">{error}</p>}
    {readError && <p role="alert">{readError} <button type="button" disabled={busy || reading}
      onClick={() => { if (hasUnsaved() && !allowDiscard()) return; setSelectedId(""); setReading(true); setRevision((old) => old + 1); }}>重新读取商品列表</button></p>}
    {reading && <p role="status">{page ? "正在更新已保存商品…" : "正在读取已保存商品…"}</p>}
    {!reading && page?.items.length === 0 && <p>此范围暂无已保存商品。</p>}
    {!!page?.items.length && <PublishedListingView
      key={pagePath} items={page.items} selectedId={selectedId} onSelect={setSelectedId} mode={mode} onModeChange={setMode} site={site} logistic={logistic} store={store}
      allowDiscard={allowDiscard} onDirtyChange={onDirtyChange} selectionDisabled={busy || reading}
    />}
    {(offset > 0 || page?.has_more) && <p className="page-actions">
      <button type="button" disabled={reading || offset === 0} onClick={() => { if (allowDiscard()) { setSelectedId(""); setOffset(offset - pageSize); } }}>上一页</button>
      <span>第 {offset / pageSize + 1} 页</span>
      <button type="button" disabled={reading || !page?.has_more} onClick={() => { if (allowDiscard()) { setSelectedId(""); setOffset(offset + pageSize); } }}>下一页</button>
    </p>}
  </>;
}
