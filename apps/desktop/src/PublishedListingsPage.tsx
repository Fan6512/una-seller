import { useEffect, useRef, useState } from "react";
import { recordCacheHit } from "./DevelopmentDiagnostics";
import { cachedListingPage, cachedStores, ensureStoreConnection, invalidateListingPages, listingAccessDenied, listingErrorMessage, listStores, loadListingPage, storeRequest, watchStoreList, readableStoreError, StoreRequestError, type ListingPage, type ListingSyncTask, type Review, type StoreConnection } from "./stores";
import { useOperationFeedback } from "./operationFeedbackContext";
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
};
const pageSize = 20;
type BeginSync = () => (() => void) | undefined;
type FeedbackTaskHandle = { update(title: string, progress?: number, description?: string): void; finish(kind: "success" | "error" | "warning" | "info", title: string, description?: string): void };

const SITE_LABELS: Record<string, string> = { MLM: "墨西哥 MX", MLB: "巴西 BR", MLA: "阿根廷 AR", MLC: "智利 CL", MCO: "哥伦比亚 CO" };

function message(error: unknown) {
  if (error instanceof Error && error.name === "TimeoutError") {
    return "请求超时，请检查网络后重试。已保存的商品和同步位置不会丢失。";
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
      {scopeValue
        ? <ListingScope key={store.id + ":" + scopeValue} store={store.id} scope={scopeValue}
            beginSync={beginSync} installingUpdate={installingUpdate} allowDiscard={allowDiscard}
            onDirtyChange={onDirtyChange} hasUnsaved={hasUnsaved} />
        : <p className="published-empty">该店铺尚无已验证的站点，请到店铺管理检查站点关联。</p>}
    </>}
  </div>;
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
  const active = useRef<AbortController | null>(null);
  const lastCacheHitPath = useRef("");
  const feedback = useOperationFeedback();
  const feedbackTask = useRef<{ id: string; handle: FeedbackTaskHandle } | null>(null);
  const lastProcessed = useRef<number | null>(null);
  const activeTaskRef = useRef(false);
  const initialStatusRead = useRef(true);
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

  function showTaskFeedback(status: ListingSyncTask, restoring: boolean) {
    const running = status.state === "queued" || status.state === "running" || status.state === "retry_wait";
    const description = status.scan_complete
      ? `已处理 ${status.processed}/${status.total ?? status.discovered} 件 · 保存 ${status.saved} · 跳过 ${status.skipped} · 部分响应 ${status.partial} · 服务器后台同步中，关闭客户端不影响同步`
      : `已发现 ${status.discovered}/${status.total ?? "未知"} 件 · 服务器后台同步中，关闭客户端不影响同步`;
    if (running) {
      activeTaskRef.current = true;
      if (!feedbackTask.current || feedbackTask.current.id !== status.id) {
        if (feedbackTask.current) feedbackTask.current.handle.finish("warning", "商品同步任务已切换");
        feedbackTask.current = {
          id: status.id,
          handle: feedback.task({ scope: store, key: "published-listing-sync:" + scope }, "正在后台同步商品"),
        };
      }
      const numerator = status.scan_complete ? status.processed : status.discovered;
      const denominator = status.total ?? (status.scan_complete ? status.discovered : null);
      const progress = denominator && denominator > 0 ? Math.min(0.99, numerator / denominator) : undefined;
      const title = status.state === "retry_wait" ? "商品同步遇到限流，稍后自动继续"
        : status.scan_complete ? "正在保存商品详情" : "正在后台扫描商品";
      feedbackTask.current.handle.update(title, progress, description);
      return;
    }
    activeTaskRef.current = false;
    let kind: "success" | "warning" | "error" = "success";
    let title = "商品同步完成";
    let detail = `共发现 ${status.discovered} 件 · 保存 ${status.saved} · 跳过 ${status.skipped} · 部分响应 ${status.partial}`;
    if (status.state === "needs_review") {
      kind = "warning";
      title = "商品同步暂停，等待人工核实";
      detail = status.review?.reason
        ? (reviewReasons[status.review.reason] ?? status.review.reason) + " · 已保存的同步进度不会丢失"
        : listingErrorMessage(status.error_code) + " · 已保存的同步进度不会丢失";
    } else if (status.state === "failed") {
      kind = "error";
      title = "商品同步失败";
      detail = listingErrorMessage(status.error_code);
    } else if (status.state === "completed" && (status.skipped > 0 || status.partial > 0)) {
      kind = "warning";
      title = "商品同步完成，部分商品需注意";
    }
    if (feedbackTask.current?.id === status.id) {
      feedbackTask.current.handle.finish(kind, title, detail);
      feedbackTask.current = null;
    } else if (restoring && (status.state === "needs_review" ||
      (status.finished_at && Date.now() - Date.parse(status.finished_at) < 10 * 60_000))) {
      const handle = feedback.task({ scope: store, key: "published-listing-sync:" + scope }, "商品同步状态");
      handle.finish(kind, title, detail);
    }
  }

  useEffect(() => {
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let controller: AbortController | undefined;
    const poll = async () => {
      controller = new AbortController();
      try {
        const status = await storeRequest<ListingSyncTask>(taskPath, "GET",
          AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)]));
        if (cancelled) return;
        setTask(status);
        setTaskLoading(false);
        showTaskFeedback(status, initialStatusRead.current);
        initialStatusRead.current = false;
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
        initialStatusRead.current = false;
        if (e instanceof StoreRequestError && e.status === 404) {
          setTask(null);
          activeTaskRef.current = false;
          return;
        }
        setError(message(e));
        if (activeTaskRef.current) timer = setTimeout(poll, 5_000);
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

  useEffect(() => () => {
    active.current?.abort();
    active.current = null;
  }, []);
  async function sync(restart = false, skip?: Review) {
    if (active.current) return;
    if (hasUnsaved() && !allowDiscard()) return;
    const finishSync = beginSync();
    if (!finishSync) return;
    const controller = new AbortController();
    active.current = controller;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await ensureStoreConnection(store, controller.signal);
      controller.signal.throwIfAborted();
      if (skip) {
        await storeRequest<{ state: string }>(taskPath + "&skip_invalid=1", "POST", controller.signal, false,
          JSON.stringify({ listing_id: skip.listing_id }));
      } else if (restart) {
        await storeRequest<{ task_id: string; state: string }>(taskPath + "&restart=1", "POST", controller.signal);
      } else {
        await storeRequest<{ task_id: string; state: string }>(taskPath, "POST", controller.signal);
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
      if (active.current === controller) {
        active.current = null;
        setBusy(false);
      }
    }
  }

  const taskActive = task?.state === "queued" || task?.state === "running" || task?.state === "retry_wait";
  const taskNeedsReview = task?.state === "needs_review";
  const canRestart = task?.state === "failed" || (taskNeedsReview && !task?.review);

  return <>
    <div className="published-sync-bar">
    <p className="page-actions">
      <button className="primary-action" type="button" onClick={() => void sync(canRestart)}
        disabled={installingUpdate || busy || reading || taskLoading || !!readError || !!taskActive || (!!taskNeedsReview && !canRestart)}>
        {taskActive ? "后台同步中" : taskNeedsReview ? (canRestart ? "重新开始扫描" : "同步暂停，待人工核实") : task?.state === "completed" ? "重新全量同步" : task?.state === "failed" ? "重新同步" : "全量同步商品"}
      </button>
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
        ? task.scan_complete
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
    <p className="published-sync-time">最近成功 {page?.synced_at ? new Date(page.synced_at).toLocaleString() : "暂无"} · 服务器后台任务独立运行</p>
    </div>
    {error && <p role="alert">{error}</p>}
    {readError && <p role="alert">{readError} <button type="button" disabled={busy || reading}
      onClick={() => { if (hasUnsaved() && !allowDiscard()) return; setSelectedId(""); setReading(true); setRevision((old) => old + 1); }}>刷新同步位置</button></p>}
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
