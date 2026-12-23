import { useEffect, useRef, useState } from "react";
import { authLifetime } from "./auth";
import { marketplaceScopeLabel } from "./marketplaceLabels";
import { readableStoreError, storeRequest, type StoreConnection } from "./stores";
import { performanceCapacity, performanceCheckedAt, performanceCount, performanceLevel, performancePeriod, performanceRate,
  type PerformanceRate, type StorePerformance } from "./storePerformance";

function rateLabel(label: string, metric?: PerformanceRate) {
  return label + " " + performanceRate(metric?.rate) + "（" + performanceCount(metric?.value) + " 单，" + performancePeriod(metric?.period) + "）";
}

// Explicit per-store GET only; no mount-time requests or timer. The parent
// keys this panel to the committed store authorization/mapping/operation scope.
export default function StorePerformancePanel({ item }: { item: StoreConnection }) {
  const [result, setResult] = useState<StorePerformance | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const request = useRef<AbortController | null>(null);
  const eligible = item.operations_enabled === true && item.status === "connected" && item.marketplaces_status === "verified";
  useEffect(() => () => request.current?.abort(), []);
  async function refresh() {
    if (!eligible || request.current) return;
    const controller = new AbortController();
    const lifetime = authLifetime();
    request.current = controller;
    setBusy(true); setError(""); setResult(null);
    try {
      const next = await storeRequest<StorePerformance>("/api/v1/stores/" + encodeURIComponent(item.id) + "/performance", "GET", controller.signal, false, undefined,
        code => code === "store_operations_paused" ? "店铺已停用，请重新启用后同步" : "绩效或额度暂无法核实，请稍后重试");
      if (!controller.signal.aborted && !lifetime.aborted) {
        if (!Array.isArray(next?.items)) throw new Error("绩效响应无效");
        setResult(next);
      }
    } catch (e) {
      if (!controller.signal.aborted && !lifetime.aborted) setError(readableStoreError(e, "绩效或额度暂无法核实"));
    } finally {
      if (!controller.signal.aborted && !lifetime.aborted) setBusy(false);
      if (request.current === controller) request.current = null;
    }
  }
  return <div className="store-site-summary">
    <div className="store-card-actions store-actions">
      <span className="store-section-label">店铺绩效 / 刊登额度</span>
      <button type="button" className="refresh-button" disabled={!eligible || busy} onClick={() => void refresh()}>
        {busy ? "正在同步…" : "同步绩效 / 额度"}
      </button>
    </div>
    {!eligible ? <p className="store-note">店铺停用、连接或站点授权未核实时不请求平台。</p>
      : busy ? <p className="store-note" role="status">正在读取官方数据…</p>
      : error ? <p className="store-note store-error" role="alert">{error}</p>
      : !result ? <p className="store-note">按需读取各已核实站点及物流的经营信息，未同步数据待核实。</p>
      : <>
        <p className="store-note" role="status">绩效读取：{performanceCheckedAt(result.reputation_checked_at)} · 额度读取：{performanceCheckedAt(result.capacity_checked_at)}。实际刊登仍重新校验。</p>
        {!result.items.length && <p className="store-note">没有已核实的经营站点。</p>}
        {result.items.map(row => {
          const rep = row.reputation;
          const tx = rep?.transactions;
          const metrics = rep?.metrics;
          return <div key={row.site_id + ":" + row.logistic_type} className="store-evidence-details">
            <strong className="store-section-label">{marketplaceScopeLabel(row.site_id, row.logistic_type)}</strong>
            <p className="store-note">信誉 / 勋章：{performanceLevel(rep?.level_id, rep?.power_seller_status)}{rep?.protected ? " · 保护期口径，排除项待核实" : ""}</p>
            <p className="store-note">交易（{performancePeriod(tx?.period)}）：总计 {performanceCount(tx?.total)} · 完成 {performanceCount(tx?.completed)} · 取消 {performanceCount(tx?.canceled)}；考核成交 {performanceCount(metrics?.sales?.completed)}（{performancePeriod(metrics?.sales?.period)}）</p>
            <p className="store-note">{rateLabel("投诉率", metrics?.claims)} · {rateLabel("迟发率", metrics?.delayed_handling_time)} · {rateLabel("取消率", metrics?.cancellations)}</p>
            <p className="store-note">刊登：{performanceCapacity(row.capacity)}</p>
          </div>;
        })}
      </>}
  </div>;
}
