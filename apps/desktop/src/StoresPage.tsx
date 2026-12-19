import { useStoreSitePreferences, type StoreSiteWriteResult } from "./StoreSitePreferences";
import { isStoreSiteVisible } from "./storeSiteVisibility";
import { useCallback, useEffect, useRef, useState } from "react";
import { recordCacheHit } from "./DevelopmentDiagnostics";
import { cachedStores, checkStoreConnection, disconnectStore, ensureStoreConnection, listStores, probeStorePublicationMode, startStoreAuthorization, updateStoreDisplayName, readableStoreError, type StoreConnection } from "./stores";
import { storeDisplayName } from "./storeDisplayName";
import { storeOperatingModeDescription, storeOperatingModeLabel } from "./storeOperatingMode";
import { sourceSiteLabel } from "./marketplaceLabels";

const statusText: Record<StoreConnection["status"], string> = {
  connected: "已连接",
  token_expired: "访问令牌已到期，系统会尝试续签",
  reauth_required: "需要重新授权",
  refresh_unknown: "续签状态待确认",
  disconnected: "已断开",
};

const publicationModeNames: Record<string, string> = {
  fully_managed: "全托管店铺",
  standard_up: "标准 UP 店铺",
  legacy_candidate: "传统刊登店铺候选（待确认）",
  undetermined: "刊登类型待确认",
};

const publicationModeBadges: Record<string, string> = {
  standard_up: "UP",
  legacy_candidate: "传统",
  fully_managed: "全托",
  undetermined: "待检测",
};

export default function StoresPage({ onConnectionChecked }: { onConnectionChecked?: (storeId: string) => void }) {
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
  const lifecycle = useRef<AbortController>(null);
  const lastLoad = useRef(0);
  const cacheReported = useRef(false);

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
      const expired = result.filter((item) => item.status === "token_expired");
      if (expired.length) {
        void Promise.allSettled(expired.map((item) => ensureStoreConnection(item.id, signal))).then((outcomes) => {
          if (signal.aborted) return;
          const fresh = cachedStores();
          if (fresh) setItems(fresh);
          const failure = outcomes.find((outcome) => outcome.status === "rejected");
          if (failure) setError(readableStoreError(failure.reason, "暂时无法自动续签"));
        });
      }
    } catch (e) {
      if (!signal?.aborted) setError(readableStoreError(e, "无法读取店铺"));
    } finally {
      if (!signal?.aborted) setLoading(false);
    }
  }, []);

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

  async function authorize() {
    setBusy(true);
    setError("");
    setAuthorizationURL("");
    setNotice("");
    try {
      const url = await startStoreAuthorization();
      setAuthorizationURL(url);
      setNotice("请在系统浏览器打开下方官方链接，完成卖家授权后系统会自动核实刊登类型一次；返回此处刷新店铺。");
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
      if (fresh) setItems(fresh);
      setBusy(false);
    }
  }

  async function probeMode(item: StoreConnection) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      const result = await probeStorePublicationMode(item.id);
      const fresh = await listStores(true);
      setItems(fresh);
      setNotice("完成 CBT C0 只读取证："
        + (publicationModeNames[result.publication_mode] ?? "尚未确认")
        + "。仅识别账号刊登模型，官方图片上传和真实发布权限仍需单独验收。");
    } catch (e) {
      setError(readableStoreError(e, "CBT C0 只读取证失败；店铺模式未改变"));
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

  async function disconnect(item: StoreConnection) {
    if (!window.confirm("确定断开店铺“" + storeDisplayName(item) + "”？之后需重新授权才能访问该店铺数据。")) return;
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
        <div><h1>店铺管理</h1><p>连接 Mercado Libre Global Selling 卖家账号。采集箱不需要店铺授权。</p></div>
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
          <p>在浏览器中确认当前登录的是希望绑定的卖家账号。链接包含一次性授权 state，有效期约 10 分钟，请勿公开分享。</p>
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
            const operatingMode = storeOperatingModeLabel(item);
            const siteError = siteErrors[item.id];
            const visibleCount = siteIds.filter(siteId => isStoreSiteVisible(hidden, item.id, siteId)).length;
            return <details key={item.id} className="store-card">
              <summary className="store-card-top">
                <span className="store-card-identity">
                  <strong title={storeDisplayName(item)}>{storeDisplayName(item)}</strong>
                  <span className="store-row-sites">{item.marketplaces_status === "verified"
                    ? ready ? "显示 " + visibleCount + " / " + siteIds.length + " 个站点" : siteIds.length + " 个已核实站点" : "站点待核实"}</span>
                </span>
                <span className="store-card-badges">
                  <span className="store-type-label" title={item.publication_mode_checked_at ? publicationModeNames[item.publication_mode ?? "undetermined"] ?? "刊登类型待确认" : "尚未取得刊登类型证据"}>
                    <span aria-hidden="true">{item.publication_mode_checked_at ? publicationModeBadges[item.publication_mode ?? "undetermined"] ?? "待检测" : "待检测"}</span>
                    <span className="una-visually-hidden">{item.publication_mode_checked_at ? publicationModeNames[item.publication_mode ?? "undetermined"] ?? "刊登类型待确认" : "刊登类型待检测"}</span>
                  </span>
                  <span className="store-type-label" title={storeOperatingModeDescription(operatingMode)}>
                    <span aria-hidden="true">{operatingMode}</span>
                    <span className="una-visually-hidden">经营模式：{operatingMode}</span>
                  </span>
                  <span className={"store-status " + (item.status === "connected" ? "store-connected" : "store-attention")}>{statusText[item.status] || "状态未知"}</span>
                </span>
              </summary>
              <div className="store-card-body">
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
                <details className="store-evidence-details">
                  <summary>高级诊断</summary>
                  <p className="store-note">
                    {item.marketplaces_status === "verified"
                      ? "已核实子账号：" + item.marketplaces.map((site) => site.site_id + "（" + site.user_id + " · " + site.logistic_type + "）").join("、")
                      : "当前没有可用的站点映射证据。"}
                  </p>
                  <p className="store-note">
                    {item.publication_mode_checked_at ? "最近取证：" + new Date(item.publication_mode_checked_at).toLocaleString() : "尚未取得有效刊登类型证据。"}
                  </p>
                  <p className="store-note">C0 是官方只读账号模式识别，不代表具备商品创建或图片上传权限；软件不会修改官方店铺经营模式。</p>
                  <div className="store-card-actions">
                    {item.status !== "disconnected" &&
                      <button type="button" className="refresh-button" disabled={busy || savingAliasId !== null} onClick={() => void check(item)}>检查授权</button>}
                    {item.status !== "disconnected" &&
                      <button type="button" className="refresh-button" disabled={busy || savingAliasId !== null} onClick={() => void probeMode(item)}>核实刊登模式</button>}
                    {item.status !== "disconnected" &&
                      <button type="button" className="refresh-button" disabled={busy || savingAliasId !== null} onClick={() => void disconnect(item)}>断开连接</button>}
                  </div>
                </details>
              </div>
            </details>;
          })}
        </div>
      )}
    </section>
  );
}
