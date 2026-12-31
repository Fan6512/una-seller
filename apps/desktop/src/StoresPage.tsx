import { useConfirmation } from "./uiInteractions";
import { Dialog } from "./uiInteractions";
import { authLifetime } from "./auth";
import StorePerformancePanel from "./StorePerformancePanel";
import { useStoreSitePreferences, type StoreSiteWriteResult } from "./StoreSitePreferences";
import { isStoreSiteVisible } from "./storeSiteVisibility";
import { useCallback, useEffect, useRef, useState } from "react";
import { recordCacheHit } from "./DevelopmentDiagnostics";
import { cachedStores, checkStoreConnection, disconnectStore, unbindStore, ensureStoreConnection, listStores, ensureStoreOperatingMode, probeStorePublicationMode, syncStoreMarketplaces, invalidateListingPages, startStoreAuthorization, updateStoreDisplayName, readableStoreError, setStoreOperationPreference, storeOperationFields, completeStoreOperationSettings, type StoreOperationSetting, type StoreConnection } from "./stores";
import { storeDisplayName } from "./storeDisplayName";
import { sourceSiteLabel } from "./marketplaceLabels";
import { storeOperationLabel, storeListingLabel, shouldEnsureStoreMode, storeModeStatusLabel, canRecoverPublicationMode, historicalPublicationEvidence } from "./storeModes";

const statusText: Record<StoreConnection["status"], string> = {
  connected: "已连接",
  token_expired: "访问令牌已到期，系统会尝试续签",
  reauth_required: "需要重新授权",
  refresh_unknown: "续签状态待确认",
  disconnected: "已断开",
};

export default function StoresPage({ onConnectionChecked }: { onConnectionChecked?: (storeId: string) => void }) {
  const ask = useConfirmation();
  const { hidden, ready, busy: siteBusy, loadError, loadOnce: loadSitesOnce, setVisible, confirmVisible } = useStoreSitePreferences();
  const [siteErrors, setSiteErrors] = useState<Record<string, { siteId: string; result: Exclude<StoreSiteWriteResult, "ok"> }>>({});
  const [items, setItems] = useState<StoreConnection[]>(() => cachedStores() ?? []);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [authorizationURL, setAuthorizationURL] = useState("");
  const [notice, setNotice] = useState("");
  const [aliasDrafts, setAliasDrafts] = useState<Record<string, string>>({});
  const [savingAliasId, setSavingAliasId] = useState<string | null>(null);
  const [aliasFeedback, setAliasFeedback] = useState<{ id: string; text: string; error: boolean } | null>(null);
  const aliasSaving = useRef(false);
  const operationWriting = useRef(new Set<string>());
  const [operationBusy, setOperationBusy] = useState<Record<string, boolean>>({});
  const [operationUnknown, setOperationUnknown] = useState<Record<string, boolean>>({});

  const operationLabels: Record<StoreOperationSetting,string> = {
    operations:"启用店铺", messages:"接收消息", read_only:"只读保护", publication:"允许刊登",
  };

  async function changeOperation(item: StoreConnection, setting: StoreOperationSetting, enabled: boolean) {
    if(operationWriting.current.has(item.id) || operationUnknown[item.id]) return;
    if(setting==="operations" && !enabled && !await ask("暂停此店铺的全部同步、复制、刊登及售后操作？已授权和历史保留。暂停期间可能错过新订单和索赔时限。", "暂停店铺")) return;
    if(setting==="read_only" && enabled && !await ask("开启只读保护？商品、订单等可继续同步和查看；禁止刊登、回复、退款及可能改变已读状态的主动操作。已获许可的在途请求可能继续完成。", "开启只读")) return;
    const life=authLifetime();
    operationWriting.current.add(item.id);
    setOperationBusy(current=>({...current,[item.id]:true}));
    try {
      const result=await setStoreOperationPreference(item.id,setting,enabled);
      if(life.aborted)return;
      setItems(current=>current.map(row=>row.id===item.id?{...row,...result}:row));
    } catch {
      if(life.aborted)return;
      // Never issue a second mutation to guess the result of the first one.
      try {
        const latest=await listStores(true);
        if(life.aborted)return;
        setItems(latest);
        const row=latest.find(x=>x.id===item.id);
        if (!row || row[storeOperationFields[setting]]!==enabled)
          setOperationUnknown(current=>({...current,[item.id]:true}));
      } catch { setOperationUnknown(current=>({...current,[item.id]:true})); }
    } finally {
      operationWriting.current.delete(item.id);
      setOperationBusy(current=>({...current,[item.id]:false}));
    }
  }

  async function readOperation(item: StoreConnection) {
    if(operationWriting.current.has(item.id))return;
    const life=authLifetime();
    operationWriting.current.add(item.id);
    setOperationBusy(current=>({...current,[item.id]:true}));
    try {
      const latest=await listStores(true);
      if(life.aborted)return;
      setItems(latest);
      const row=latest.find(x=>x.id===item.id);
      if(completeStoreOperationSettings(row))
        setOperationUnknown(current=>({...current,[item.id]:false}));
    } catch {setOperationUnknown(current=>({...current,[item.id]:true}));}
    finally {operationWriting.current.delete(item.id);setOperationBusy(current=>({...current,[item.id]:false}));}
  }
  const lifecycle = useRef<AbortController>(null);
  const lastLoad = useRef(0);
  const cacheReported = useRef(false);
  const modeAutoActive = useRef(false);
  const [modeChecking, setModeChecking] = useState<string | null>(null);

  const autoVerifyModes = useCallback(async (stores: StoreConnection[], signal: AbortSignal) => {
    if (modeAutoActive.current || signal.aborted) return;
    const candidates = stores.filter(item => shouldEnsureStoreMode(item));
    if (!candidates.length) return;
    modeAutoActive.current = true;
    try {
      // Sequential page-scoped checks; durable server admission protects other clients.
      for (const item of candidates) {
        if (signal.aborted) return;
        setModeChecking(item.id);
        try { await ensureStoreOperatingMode(item.id, signal); }
        catch { if (signal.aborted) return; }
      }
      if (!signal.aborted) {
        const updated = await listStores(true);
        if (!signal.aborted) setItems(updated);
      }
    } catch { /* preserve the last known store snapshot; next eligible reload retries */ }
    finally {
      modeAutoActive.current = false;
      if (!signal.aborted) setModeChecking(null);
    }
  }, []);

  const reload = useCallback(async (fresh = false) => {
    const signal = lifecycle.current?.signal;
    if (!signal || signal.aborted) return;
    lastLoad.current = Date.now();
    setLoading(true);
    setError("");
    try {
      const result = await listStores(fresh);
      if (signal.aborted) return;
      setItems(result);
      const expired = result.filter((item) => item.operations_enabled !== false && item.status === "token_expired");
      if (expired.length) {
        void Promise.allSettled(expired.map((item) => ensureStoreConnection(item.id, signal))).then((outcomes) => {
          if (signal.aborted) return;
          const fresh = cachedStores();
          if (fresh) { setItems(fresh); void autoVerifyModes(fresh, signal); }
          const failure = outcomes.find((outcome) => outcome.status === "rejected");
          if (failure) setError(readableStoreError(failure.reason, "暂时无法自动续签"));
        });
      } else {
        void autoVerifyModes(result, signal);
      }
    } catch (e) {
      if (!signal?.aborted) setError(readableStoreError(e, "无法读取店铺"));
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, [autoVerifyModes]);

  useEffect(() => {
    if (!cacheReported.current && cachedStores()) {
      cacheReported.current = true;
      recordCacheHit("/api/v1/stores");
    }
    const controller = new AbortController();
    lifecycle.current = controller;
    void reload();
    const onFocus = () => {
      if (Date.now() - lastLoad.current >= 15_000) void reload();
    };
    window.addEventListener("focus", onFocus);
    return () => {
      controller.abort();
      window.removeEventListener("focus", onFocus);
    };
  }, [reload]);

  // One page-scoped timer for all pending/retryable stores. Valid evidence
  // schedules no refresh. Durable server backoff is the authority.
  useEffect(() => {
    if (loading || modeChecking !== null) return;
    const now = Date.now();
    const deadlines = items.flatMap(item => {
      if (item.operations_enabled === false || item.status !== "connected" || item.marketplaces_status !== "verified" || !item.marketplaces.length) return [];
      if (item.operation_mode_status === "pending") return [now + 60_000];
      if (item.operation_mode_status === "failed" || item.operation_mode_status === "verifying") {
        const retryAt = Date.parse(item.operation_mode_retry_at ?? "");
        return Number.isFinite(retryAt) ? [retryAt + 200] : [];
      }
      return [];
    });
    if (!deadlines.length) return;
    const timer = window.setTimeout(() => void reload(true), Math.max(1000, Math.min(...deadlines) - now));
    return () => window.clearTimeout(timer);
  }, [items, loading, modeChecking, reload]);

  async function authorize() {
    setBusy(true);
    setError("");
    setAuthorizationURL("");
    setNotice("");
    try {
      const url = await startStoreAuthorization();
      setAuthorizationURL(url);
      setNotice("请在系统浏览器打开下方官方链接，完成卖家授权后系统会自动识别店铺经营模式与 UP/Legacy 刊登模式；返回此处刷新店铺。");
    } catch (e) {
      setError(readableStoreError(e, "无法开始授权"));
    } finally {
      setBusy(false);
    }
  }

  async function copyURL() {
    if (!authorizationURL) return;
    try {
      await navigator.clipboard.writeText(authorizationURL);
      setNotice("授权链接已复制，请粘贴到系统浏览器打开。");
    } catch {
      setNotice("复制失败，请手动选中下方链接复制到系统浏览器。");
    }
  }

  async function check(item: StoreConnection) {
    setBusy(true);
    setError("");
    try {
      const result = await checkStoreConnection(item.id);
      onConnectionChecked?.(item.id);
      setNotice(result.marketplaces_verified
        ? "Token 有效；获准站点映射已核实，具体刊登能力仍需验证。"
        : "Token 有效；站点映射尚未核实，不允许直接刊登。");
    } catch (e) {
      setError(readableStoreError(e, "检查授权失败"));
    } finally {
      const fresh = cachedStores();
      if (fresh) {
        setItems(fresh);
        const signal = lifecycle.current?.signal;
        if (signal && !signal.aborted) void autoVerifyModes(fresh, signal);
      }
      setBusy(false);
    }
  }

  const mappingSyncActive = useRef(false);

  async function syncMarketplaces(item: StoreConnection) {
    if (mappingSyncActive.current || busy || item.operations_enabled === false ||
      item.status !== "connected" || item.marketplaces_status !== "verified") return;
    if (!await ask("同步官方新增站点？仅保留原授权映射不变时更新本地站点。新增站点不代表获准刊登，不会修改凭据或店铺开关。", "同步站点")) return;
    const life = authLifetime();
    mappingSyncActive.current = true;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const added = await syncStoreMarketplaces(item.id);
      if (life.aborted) return;
      invalidateListingPages(item.id, life);
      const refreshed = await listStores(true);
      if (life.aborted) return;
      setItems(refreshed);
      setNotice(added ? "已同步 " + added + " 个新增站点；经营与刊登模式将在原有核实流程确认。"
        : "官方站点与当前映射一致，无新增站点。");
    } catch (e) {
      if (life.aborted) return;
      // Never repeat the mutation after an uncertain result. Read current
      // mapping on the owner-scoped local list, without starting more probes.
      invalidateListingPages(item.id, life);
      try { const refreshed = await listStores(true); if (!life.aborted) setItems(refreshed); }
      catch { /* Preserve current local snapshot for diagnosis. */ }
      if (!life.aborted) setError(readableStoreError(e, "同步结果待核实，请刷新店铺列表；本次未自动重试"));
    } finally {
      mappingSyncActive.current = false;
      if (!life.aborted) setBusy(false);
    }
  }

  async function recoverPublicationMode(item: StoreConnection) {
    if (!canRecoverPublicationMode(item) || busy || savingAliasId !== null) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const result = await probeStorePublicationMode(item.id);
      const signal = lifecycle.current?.signal;
      const refreshed = await listStores(true);
      if (!signal?.aborted) setItems(refreshed);
      setNotice(result.publication_mode === "undetermined"
        ? "刊登路由仍待确认；本次只读取证不代表写入权限。"
        : "原刊登路由证据已重新核实；不代表写入权限。");
    } catch (e) {
      setError(readableStoreError(e, "刊登模式核实失败或其他核实正在进行，请稍后重试"));
    } finally {
      setBusy(false);
    }
  }

  async function saveAlias(item: StoreConnection, reset = false) {
    if (busy || aliasSaving.current) return;
    const raw = reset ? "" : aliasDrafts[item.id] ?? item.display_name ?? "";
    const normalized = raw.trim();
    if (Array.from(normalized).length > 32) {
      setAliasFeedback({ id: item.id, text: "自定义名称不能超过 32 个字符", error: true });
      return;
    }
    aliasSaving.current = true;
    setSavingAliasId(item.id);
    setAliasFeedback(null);
    setError("");
    setNotice("");
    try {
      const displayName = await updateStoreDisplayName(item.id, normalized);
      setItems((current) => current.map((store) => store.id === item.id
        ? { ...store, display_name: displayName } : store));
      setAliasDrafts((current) => { const next = { ...current }; delete next[item.id]; return next; });
      setAliasFeedback({ id: item.id, text: displayName ? "名称已保存" : "已恢复官方昵称", error: false });
    } catch (e) {
      setAliasFeedback({ id: item.id, text: readableStoreError(e, "无法保存店铺自定义名称"), error: true });
    } finally {
      aliasSaving.current = false;
      setSavingAliasId(null);
    }
  }

  async function toggleSite(storeId: string, siteId: string, visible: boolean) {
    const result = await setVisible(storeId, siteId, visible);
    setSiteErrors(current => {
      if (result === "ok") {
        if (!current[storeId]) return current;
        const next = { ...current };
        delete next[storeId];
        return next;
      }
      if (current[storeId]?.result === "unconfirmed") return current;
      return { ...current, [storeId]: { siteId, result } };
    });
  }

  const [pendingUnbind, setPendingUnbind] = useState<StoreConnection | null>(null);
  const [confirmed, setConfirmed] = useState(false);
  const unbinding = useRef(false);
  async function confirmUnbind(item: StoreConnection) {
    if (!confirmed || busy || unbinding.current) return;
    unbinding.current = true;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await unbindStore(item);
      setItems(current => current.filter(row => row.id !== item.id));
      setAuthorizationURL("");
    } catch (e) {
      setError(readableStoreError(e, "请刷新核对店铺状态。如有处理中任务，请稍后再试。"));
    } finally {
      setPendingUnbind(null);
      unbinding.current = false;
      setBusy(false);
    }
  }

  async function disconnect(item: StoreConnection) {
    if (!await ask("确定断开店铺“" + storeDisplayName(item) + "”？之后需重新授权才能访问该店铺数据。", "断开店铺", true)) return;
    setBusy(true);
    setError("");
    try {
      await disconnectStore(item.id);
      setAuthorizationURL("");
      setNotice("已断开本系统中的店铺连接。平台侧授权可在美客多开发者中心另行撤销。");
      await reload();
    } catch (e) {
      setError(readableStoreError(e, "断开店铺失败"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="stores-page" aria-label="美客多店铺管理">
      <div className="page-heading">
        <div><h1>店铺管理</h1><p>采集商品无需授权店铺。</p></div>
        <div className="store-actions">
          <button type="button" className="refresh-button" onClick={() => void reload(true)} disabled={loading || busy || savingAliasId !== null}>刷新店铺</button>
          <button type="button" className="primary-button" onClick={() => void authorize()} disabled={busy || savingAliasId !== null}>添加美客多店铺</button>
        </div>
      </div>

      {error && <p className="store-feedback store-error" role="alert">{error}</p>}
      {notice && <p className="store-feedback" role="status">{notice}</p>}
      {authorizationURL && (
        <div className="store-link-panel">
          <strong>Mercado Libre 官方授权链接</strong>
          <p>请在浏览器确认卖家账号。授权链接仅限使用一次，约 10 分钟内有效，请勿分享。</p>
          <div className="store-actions">
            <a href={authorizationURL} target="_blank" rel="noopener noreferrer">打开官方授权页面</a>
            <button type="button" className="refresh-button" onClick={() => void copyURL()}>复制链接</button>
          </div>
          <input readOnly value={authorizationURL} onFocus={(event) => event.target.select()} aria-label="授权链接（可手动复制）" />
          <button type="button" className="refresh-button" onClick={() => void reload(true)} disabled={loading}>我已完成授权，刷新列表</button>
        </div>
      )}

      {loading && !!items.length && <p role="status">正在更新店铺…</p>}
      {loading && !items.length ? <p className="loading-state">正在读取店铺…</p> : items.length === 0 ? (
        <div className="store-empty">暂无已绑定店铺。点击“添加美客多店铺”启动官方 OAuth 授权。</div>
      ) : (
        <div className="store-list">
          {items.map((item) => {
            const siteIds = [...new Set(item.marketplaces.map(site => site.site_id).filter(Boolean))];
            const siteError = siteErrors[item.id];
            const operation = storeOperationLabel(item);
            const checking = modeChecking === item.id || item.operation_mode_status === "verifying";
            const operationShort = checking ? "核实中" : item.operation_mode_status === "paused" ? "已暂停" : item.operation_mode_status === "failed" ? "核实失败"
              : item.operation_mode_status === "verified" && item.operation_mode === "undetermined" ? "经营未知" : operation.short;
            const listing = storeListingLabel(item);
            const visibleCount = siteIds.filter(siteId => isStoreSiteVisible(hidden, item.id, siteId)).length;
            return <details key={item.id} className="store-card">
              <summary className="store-card-top">
                <span className="store-card-identity">
                  <strong title={storeDisplayName(item)}>{storeDisplayName(item)}</strong>
                  <span className="store-row-sites">{item.marketplaces_status === "verified"
                    ? ready ? "显示 " + visibleCount + " / " + siteIds.length + " 个站点" : siteIds.length + " 个已核实站点" : "站点待核实"}</span>
                </span>
                <span className="store-card-badges">
                  {item.operations_enabled===false?<span className="store-status store-attention">已停用</span>:item.read_only_protection===true?<span className="store-status store-attention">只读保护</span>:item.publication_enabled===false?<span className="store-status store-attention">禁止刊登</span>:null}
                  <span className="store-type-label" title={operation.description + " · " + storeModeStatusLabel(item, modeChecking === item.id)}>
                    <span aria-hidden="true">{operationShort}</span>
                    <span className="una-visually-hidden">经营模式：{operation.description}；{storeModeStatusLabel(item, modeChecking === item.id)}</span>
                  </span>
                  <span className="store-type-label" title={listing.description}>
                    <span aria-hidden="true">{listing.short}</span>
                    <span className="una-visually-hidden">刊登模式：{listing.description}</span>
                  </span>
                  <span className={"store-status " + (item.status === "connected" ? "store-connected" : "store-attention")}>{statusText[item.status] || "状态未知"}</span>
                </span>
              </summary>
              <div className="store-card-body">
                <div className="store-operation-settings">
                  <div className="store-site-chips" role="group" aria-label={"店铺业务设置 "+storeDisplayName(item)}>
                    {(Object.keys(storeOperationFields) as StoreOperationSetting[]).map(setting=>{
                      const enabled=item[storeOperationFields[setting]];
                      return <button key={setting} type="button" className="store-operation-toggle"
                        aria-pressed={enabled===true}
                        disabled={typeof enabled!=="boolean"||!!operationBusy[item.id]||!!operationUnknown[item.id]}
                        onClick={()=>void changeOperation(item,setting,!enabled)}>
                        {operationLabels[setting]} · {typeof enabled==="boolean"?(enabled?"开启":"关闭"):"待读取"}
                      </button>;
                    })}
                  </div>
                  {item.operations_enabled===false&&<p className="store-note">已暂停新的同步及业务操作，已获许可的在途请求可能继续完成。保留授权、任务和历史。接受消息选项在重新启用店铺后生效。</p>}
                  {item.operations_enabled!==false&&item.messages_enabled===true&&<p className="store-note">接收消息还需服务端消息功能与官方订阅可用。</p>}
                  {item.operations_enabled!==false&&item.messages_enabled===false&&<p className="store-note">不接收新订单消息，历史仍可查看。恢复后新通知继续接收，暂停期间可能存在缺口。</p>}
                  {item.operations_enabled!==false&&item.read_only_protection===true&&<p className="store-note">只读保护生效：允许无副作用的同步和查看，禁止新刊登、回复、退款及可能标记已读的读取。刊登偏好仍保留，当前不可刊登。</p>}
                  {item.operations_enabled!==false&&item.read_only_protection!==true&&item.publication_enabled===false&&<p className="store-note">允许刊登已关闭，不能发起新刊登，其他授权业务不受影响。</p>}
                  {operationUnknown[item.id]&&<div className="store-card-actions"><p className="store-row-feedback store-error" role="alert">云端修改结果未确认，请重新读取再操作。</p><button type="button" className="refresh-button" disabled={operationBusy[item.id]} onClick={()=>void readOperation(item)}>重新读取</button></div>}
                </div>
                {item.operation_mode_status==="failed"&&<p className="store-note" role="status">
                  {storeModeStatusLabel(item)}{item.operation_mode_retry_at&&Number.isFinite(Date.parse(item.operation_mode_retry_at))?"；下次可核实："+new Date(item.operation_mode_retry_at).toLocaleString():""}。刊登模式待核不表示已获刊登权限。
                </p>}
                <p className="store-note">官方昵称：{item.nickname || "未提供"} · CBT 主账号 ID：{item.seller_id}</p>
                <div className="store-alias-row">
                  <label>
                    <span>自定义名称</span>
                    <input aria-label={"店铺自定义名称 " + item.seller_id} maxLength={64}
                      aria-invalid={Array.from((aliasDrafts[item.id] ?? item.display_name ?? "").trim()).length > 32}
                      disabled={busy || savingAliasId !== null}
                      value={aliasDrafts[item.id] ?? item.display_name ?? ""}
                      placeholder={item.nickname || item.seller_id}
                      onChange={(event) => {
                        setAliasFeedback(current => current?.id === item.id ? null : current);
                        setAliasDrafts((current) => ({ ...current, [item.id]: event.target.value }));
                      }}/>
                    <small className={Array.from((aliasDrafts[item.id] ?? item.display_name ?? "").trim()).length > 32
                      ? "store-alias-count store-alias-count-over" : "store-alias-count"}>
                      {Array.from((aliasDrafts[item.id] ?? item.display_name ?? "").trim()).length}/32
                    </small>
                  </label>
                  <div className="store-alias-actions">
                    <button type="button" className="refresh-button" disabled={busy || savingAliasId !== null ||
                      (aliasDrafts[item.id] ?? item.display_name ?? "").trim() === (item.display_name ?? "") ||
                      Array.from((aliasDrafts[item.id] ?? item.display_name ?? "").trim()).length > 32}
                      onClick={() => void saveAlias(item)}>保存</button>
                    <button type="button" className="refresh-button" disabled={busy || savingAliasId !== null || !item.display_name}
                      onClick={() => void saveAlias(item, true)}>恢复官方名称</button>
                  </div>
                </div>
                {aliasFeedback?.id === item.id && (
                  <p className={"store-row-feedback" + (aliasFeedback.error ? " store-error" : "")}
                    role={aliasFeedback.error ? "alert" : "status"}>{aliasFeedback.text}</p>
                )}
                <div className="store-site-summary">
                  <span className="store-section-label">站点显示</span>
                  {item.marketplaces_status !== "verified"
                    ? <span className="store-note">站点映射未验证，不开放站点刊登或订单操作。</span>
                    : siteIds.length === 0
                      ? <span className="store-note">该账号目前没有返回可经营站点。</span>
                      : loadError
                        ? <div className="store-actions"><span role="status">云端设置暂不可读取</span><button type="button" className="refresh-button" disabled={siteBusy} onClick={() => void loadSitesOnce()}>重试</button></div>
                        : !ready ? <span role="status">正在读取云端设置…</span>
                        : <div className="store-site-chips" role="group" aria-label={storeDisplayName(item) + " 的筛选站点"}>
                          {siteIds.map(siteId => {
                            const shown = isStoreSiteVisible(hidden, item.id, siteId);
                            return <button key={siteId} type="button" className="store-site-chip"
                              title={(shown ? "已显示，点击隐藏" : "已隐藏，点击显示") + "（同时作用于自发货和海外仓筛选）"}
                              aria-pressed={shown} disabled={siteBusy || siteError?.result === "unconfirmed"} onClick={() => void toggleSite(item.id, siteId, !shown)}>
                              <span aria-hidden="true">{shown ? "✓" : "–"}</span> {sourceSiteLabel(siteId)}
                            </button>;
                          })}
                        </div>}
                  {item.status === "connected" && item.marketplaces_status === "verified" &&
                    <button type="button" className="refresh-button" disabled={busy || checking || savingAliasId !== null || item.operations_enabled === false}
                      title="仅同步官方确认的新增站点，不修改令牌或授予刊登权限" onClick={() => void syncMarketplaces(item)}>同步站点</button>}
                  {siteError && <div className="store-actions">
                    <p className="store-row-feedback store-error" role="alert">{
                      siteError.result === "busy" ? "另一项站点操作正在进行，本次未发送。"
                        : siteError.result === "not_sent" ? "本次未发送，请稍后重试。"
                          : siteError.result === "session_expired" ? "登录已过期，本次未保存，请重新登录。"
                            : siteError.result === "rejected" ? "云端未接受这次修改，请检查店铺状态后重试。"
                              : "未能确认云端保存，请先重新读取。"
                    }</p>
                    {siteError.result === "unconfirmed" && <button type="button" className="refresh-button" disabled={siteBusy}
                      onClick={async () => {
                        if (await confirmVisible(item.id, siteError.siteId)) {
                          setSiteErrors(current => {
                            if (current[item.id] !== siteError) return current;
                            const next = { ...current };
                            delete next[item.id];
                            return next;
                          });
                        }
                      }}>重新读取</button>}
                  </div>}
                </div>
                {(item.status === "reauth_required" || item.status === "refresh_unknown" || item.status === "disconnected") &&
                  <div className="store-card-actions"><button type="button" className="refresh-button"
                    disabled={busy || savingAliasId !== null} onClick={() => void authorize()}>重新授权</button></div>}
                <StorePerformancePanel item={item} key={JSON.stringify([item.id, item.seller_id, item.status, item.token_expires_at, item.updated_at, item.marketplaces_status, item.operations_enabled, item.marketplaces])}/>
                <details className="store-evidence-details">
                  <summary>高级诊断</summary>
                  <p className="store-note">
                    {item.marketplaces_status === "verified"
                      ? "已核实的子账号：" + item.marketplaces.map((site) => site.site_id + "（" + site.user_id + " · " + site.logistic_type + "）").join("、")
                      : "当前没有可用的站点映射证据。"}
                  </p>
                  <p className="store-note">
                    经营模式：{operation.description} · 刊登模式：{listing.description}
                  </p>
                  <p className="store-note" role="status">
                    {storeModeStatusLabel(item, modeChecking === item.id)}{item.operation_mode_checked_at ? " · " + new Date(item.operation_mode_checked_at).toLocaleString() : ""}
                  </p>
                  <p className="store-note">
                    {item.publication_mode_checked_at ? "最近 C0 取证：" + new Date(item.publication_mode_checked_at).toLocaleString() : "尚未取得有效 C0 刊登路由证据。"}
                  </p>
                  <p className="store-note">{historicalPublicationEvidence(item)||"C0 是官方只读账号模式识别，不代表具备商品创建或图片上传权限；软件不会修改官方店铺经营模式。"}</p>
                  <div className="store-card-actions">
                    {item.status !== "disconnected" &&
                      <button type="button" className="refresh-button" disabled={busy || savingAliasId !== null || item.operations_enabled===false} onClick={() => void check(item)}>检查授权</button>}
                    {canRecoverPublicationMode(item) &&
                      <button type="button" className="refresh-button" disabled={busy || savingAliasId !== null || checking}
                        title="仅重新读取原刊登路由证据，不核实经营模式" onClick={() => void recoverPublicationMode(item)}>核实刊登模式</button>}
                    {item.status !== "disconnected" &&
                      <button type="button" className="refresh-button" disabled={busy || savingAliasId !== null} onClick={() => void disconnect(item)}>断开连接</button>}
                    {item.can_unbind && <button type="button" className="refresh-button" disabled={busy || loading || savingAliasId !== null}
                      onClick={() => { setConfirmed(false); setPendingUnbind(item); }}>解除绑定</button>}
                  </div>
                </details>
              </div>
            </details>;
          })}
        </div>
      )}
      {pendingUnbind && <Dialog open title="确认解除店铺绑定？" closeDisabled={busy}
        description={storeDisplayName(pendingUnbind) + " · " + pendingUnbind.seller_id}
        onRequestClose={() => setPendingUnbind(null)}
        onUnavailable={() => { setPendingUnbind(null); setError("无法打开确认窗口，未提交解绑。"); }}
        onCloseFailure={() => setError("请重新打开店铺管理并核对状态。")}>
        <p>解绑后，该店铺将不再显示，并停止所有同步及业务操作。</p>
        <p>历史数据保留 30 天。期间若店铺可绑定，使用当前账号重新授权可恢复。到期后将清除，无法恢复。其他账号重新绑定不会继承你的历史数据。</p>
        <label><input type="checkbox" checked={confirmed} disabled={busy} onChange={event => setConfirmed(event.target.checked)} /> 我已了解并确认解除绑定</label>
        <div className="store-actions">
          <button type="button" className="refresh-button" disabled={busy} onClick={() => setPendingUnbind(null)}>取消</button>
          <button type="button" className="primary-button" disabled={busy || !confirmed}
            onClick={() => void confirmUnbind(pendingUnbind)}>确认解绑</button>
        </div>
      </Dialog>}
    </section>
  );
}
