import { useCallback, useEffect, useRef, useState } from "react";
import { authLifetime } from "./auth";
import { logisticLabel } from "./marketplaceLabels";
import { informationAuthorization, informationChannelLabel, informationIsFresh, informationPermission, informationSiteName, informationTime,
  type InformationSnapshot, type StoreInformation } from "./operationsInformation";
import { performanceCapacity, performanceLevel } from "./storePerformance";
import { storeRequest } from "./stores";
import "./operationsInformation.css";

const localPath = "/api/v1/stores/information";
const scopeLabel = (site: string, logistic: string) => informationSiteName(site) + " · " + logisticLabel(logistic);
function quotaLabel(value: string) {
  return value === "0" ? "不限额" : value;
}

function SnapshotSummary({ snapshot, site }: { snapshot?: InformationSnapshot; site: string }) {
  if (!snapshot) return <p className="operations-note">尚无官方观测记录，不能判断限制或是否存在公告。</p>;
  const { restriction, mapping, performance, notices } = snapshot;
  const visible = (value: { site_id: string }) => !site || value.site_id === site;
  const known = (date: string | null | undefined, channel: string) => informationIsFresh(date, snapshot, channel)
    ? informationTime(date) : "证据待核实 / 上次 " + informationTime(date);
  return <>
    <p className="operations-note">上次核实尝试：{informationTime(snapshot.checked_at)}。以下仅为已观察信息，不证明实时状态或实际刊登权限。</p>
    {snapshot.errors.length > 0 && <p role="status" className="operations-note">本次未完整核实：{snapshot.errors.map(informationChannelLabel).join("、")}；保留上次已核实证据。</p>}
    <ul className="information-status-list">
      <li>{informationPermission(restriction?.list_allow, "listing")} · {known(restriction?.list_checked_at, "restriction")}</li>
      <li>{informationPermission(restriction?.sell_allow, "selling")} · {known(restriction?.sell_checked_at, "restriction")}</li>
      {!!restriction?.site_status && <li>平台站点状态：{restriction.site_status} · {known(restriction.site_status_checked_at, "restriction")}</li>}
      <li>站点映射：{mapping?.state === "exact" ? "上次与已授权映射一致"
        : mapping?.state === "additions_pending" ? "平台返回新增站点，待店铺管理同步"
        : mapping?.state === "mismatch" ? "站点或子账号映射异常，待核实" : "待核实"} · {known(mapping?.checked_at, "mapping")}</li>
      {mapping?.added.filter(visible).map(item => <li key={item.site_id + "|" + item.logistic_type}>{scopeLabel(item.site_id, item.logistic_type)} · 新站点待核实，不代表刊登许可</li>)}
    </ul>
    {snapshot.changes.filter(visible).length > 0 && <details>
      <summary>最近已确认的信誉与额度变化</summary>
      <ul className="information-status-list">
        {snapshot.changes.filter(visible).map(change => <li key={[change.kind, change.site_id, change.logistic_type].join("|")}>
          <strong>{scopeLabel(change.site_id, change.logistic_type)} · {change.kind === "reputation_level" ? "信誉" : "刊登额度"}</strong>
          <span>{change.kind === "reputation_level" ? performanceLevel(change.before) + " → " + performanceLevel(change.after)
            : quotaLabel(change.before) + " → " + quotaLabel(change.after)} · {informationTime(change.checked_at)}</span>
        </li>)}
      </ul>
    </details>}
    {performance && <details>
      <summary>上次信誉与额度</summary>
      <p className="operations-note">信誉：{known(performance.reputation_checked_at, "reputation")}；额度：{known(performance.capacity_checked_at, "capacity")}</p>
      <ul className="information-status-list">
        {performance.items.filter(visible).map(item => <li key={item.site_id + "|" + item.logistic_type}>
          <strong>{scopeLabel(item.site_id, item.logistic_type)}</strong>
          <span>{performanceLevel(item.reputation?.level_id, item.reputation?.power_seller_status)} · {performanceCapacity(item.capacity)}</span>
        </li>)}
      </ul>
    </details>}
    <h4>官方公告</h4>
    {!notices ? <p className="operations-note">尚未取得官方公告证据。</p> : <>
      <p className="operations-note">上次读取：{known(notices.checked_at, "notices")} · {notices.truncated ? "仅显示当前查询的前 20 条" : "本次查询 " + notices.total + " 条"}。</p>
      {!notices.items.length && <p className="operations-note">上次查询未返回公告，不代表平台当前没有。</p>}
      <ul className="operations-list">
        {notices.items.map(notice => <li key={notice.id}>
          <details className="information-notice">
            <summary>{notice.highlighted && <strong>重点 · </strong>}{notice.label}</summary>
            <span>{notice.category} {notice.sub_category} · {informationTime(notice.from_date)}</span>
            <p>{notice.description}</p>
          </details>
        </li>)}
      </ul>
    </>}
  </>;
}

// The component mounts only a local owner-scoped read model. One refresh
// click reads exactly one store, never all stores, with no background polling.
export function useOperationsInformation() {
  const [items, setItems] = useState<StoreInformation[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const active = useRef<AbortController | null>(null);
  const read = useCallback(async (controller: AbortController) => {
    const response = await storeRequest<{items: StoreInformation[]}>(localPath, "GET",
      AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]));
    if (!Array.isArray(response?.items)) throw new Error("信息中心响应无效");
    if (!controller.signal.aborted) setItems(response.items);
  }, []);
  const load = useCallback(async () => {
    if (active.current) return;
    const controller = new AbortController();
    active.current = controller;
    const life = authLifetime();
    const abort = () => controller.abort();
    life.addEventListener("abort", abort, {once:true});
    setLoading(true); setError("");
    try { await read(controller); }
    catch { if (!controller.signal.aborted) setError("本地信息暂不可用，请重新读取。"); }
    finally {
      life.removeEventListener("abort", abort);
      if (active.current === controller) { active.current = null; setLoading(false); }
    }
  }, [read]);
  useEffect(() => {
    const life = authLifetime();
    const cancel = () => { const request = active.current; active.current = null; request?.abort(); };
    const retire = () => { cancel(); setItems([]); setLoading(false); setBusy(""); setError(""); };
    life.addEventListener("abort", retire, {once:true});
    void load();
    return () => { life.removeEventListener("abort", retire); cancel(); };
  }, [load]);
  async function refresh(item: StoreInformation) {
    if (active.current || !item.operations_enabled || item.authorization !== "connected" || item.marketplaces_status !== "verified") return;
    const controller = new AbortController();
    const life = authLifetime();
    const abort = () => controller.abort();
    life.addEventListener("abort", abort, {once:true});
    active.current = controller;
    setBusy(item.store_id); setError("");
    try {
      await storeRequest<InformationSnapshot>("/api/v1/stores/" + encodeURIComponent(item.store_id) + "/information/refresh", "POST",
        AbortSignal.any([controller.signal, AbortSignal.timeout(32_000)]), false, undefined,
        (code, status) => code === "store_operations_paused" ? "店铺已停用，本次未读取。"
          : status === 429 ? "另一项核实正在进行，请稍后手动核实。" : "本次核实未完成，请重新读取本地结果。");
      if (!controller.signal.aborted) await read(controller);
    } catch (e) {
      if (controller.signal.aborted) return;
      // No mutation replay after an uncertain outcome. Read local snapshots.
      try { await read(controller); } catch { /* keep visible previous snapshot */ }
      if (!controller.signal.aborted) setError(e instanceof Error ? e.message : "本次核实未完成，未自动重试。");
    } finally {
      life.removeEventListener("abort", abort);
      if (active.current === controller) { active.current = null; setBusy(""); }
    }
  }
  return {items, loading, busy, error, load, refresh};
}

type InformationPanelProps = {
  state: ReturnType<typeof useOperationsInformation>;
  storeId?: string; siteId?: string; availableVersion?: string | null;
};

// Both screen presentations are views of one parent-owned read/refresh
// controller. Opening or closing the large screen cannot initiate a request.
export default function OperationsInformationPanel({state, storeId = "", siteId = "", availableVersion = null}: InformationPanelProps) {
  const {items,loading,busy,error,load,refresh}=state;
  const selected = items.filter(item => !storeId || item.store_id === storeId);
  return <section className="operations-panel information-center" aria-label="信息中心">
    <header><h2>信息中心</h2>
      <button type="button" className="refresh-button" disabled={loading || !!busy} onClick={() => void load()}>读取本地状态</button>
    </header>
    <p className="operations-note">店铺授权与同步异常来自现有本地状态；官方公告、限制、映射及信誉额度需逐店手动核实。售前售后请在消息中心查看。</p>
    {availableVersion && <p role="status" className="operations-note">客户端已检测到可用新版本：{availableVersion}。请在设置中查看更新信息。</p>}
    {loading && <p role="status">正在读取本地信息…</p>}
    {error && <p className="operations-error" role="alert">{error}</p>}
    {!loading && !error && selected.length === 0 && <p className="operations-note">没有当前范围的店铺信息。</p>}
    {selected.map(item => <details className="information-store" key={item.store_id}>
      <summary><strong>{item.store_name}</strong><span>{informationAuthorization(item.authorization)}{item.operations_enabled ? "" : " · 已停用"}
        {!item.snapshot ? " · 官方信息待核实" : item.snapshot.errors.length ? " · 部分待核实" : ""}</span></summary>
      <div className="operations-store-header">
        <button type="button" className="refresh-button" disabled={loading || !!busy || !item.operations_enabled || item.authorization !== "connected" || item.marketplaces_status !== "verified"}
          onClick={() => void refresh(item)}>{busy === item.store_id ? "核实中…" : "核实官方信息"}</button>
      </div>
      <p className="operations-note">{informationAuthorization(item.authorization)} · {item.operations_enabled ? "店铺已启用" : "店铺已停用，不会请求平台"}
        {item.marketplaces_status !== "verified" ? " · 站点映射待核实" : ""}
        {item.operation_mode_status === "failed" || item.operation_mode_status === "paused" ? " · 经营模式核实失败 / 待复核" : ""}</p>
      <SnapshotSummary snapshot={item.snapshot} site={siteId}/>
      <h4>系统通知</h4>
      {item.sync_issues_truncated && <p className="operations-note">当前查询最多显示 500 项异常，其余任务待核实。</p>}
      {item.sync_issues.filter(issue => !siteId || issue.site_id === siteId).length === 0
        ? <p className="operations-note">{item.sync_issues_truncated ? "当前返回范围未显示异常，完整状态待核实。" : "本地当前授权范围未记录刊登同步失败或待核实任务。"}</p>
        : <ul className="information-status-list">{item.sync_issues.filter(issue => !siteId || issue.site_id === siteId).map(issue =>
          <li key={issue.site_id + "|" + issue.logistic_type}>{scopeLabel(issue.site_id, issue.logistic_type)} · {issue.state === "failed" ? "刊登同步失败" : "刊登同步待核实"} · {informationTime(issue.updated_at)}</li>)}</ul>}
    </details>)}
  </section>;
}
