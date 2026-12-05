import { useEffect, useRef, useState } from "react";
import { type OrderRecord, type OrderScope } from "./orders";
import { storeRequest } from "./stores";

type OrderProfit = {
  day: string;
  revision: string;
  can_edit: boolean;
  has_confirmation: boolean;
  reason: string;
  net_usd: string | null;
  net_source?: string;
  net_observed_at?: string;
  purchase_cny: string | null;
  packing_cost_cny: string | null;
  fx: { rate: string; source: string; as_of: string } | null;
  profit: { net_usd: string; profit_usd: string; profit_cny: string; margin_percent: string | null } | null;
};

const reasons: Record<string, string> = {
  net_unconfirmed: "订单净收益尚未人工核对",
  net_stale: "订单或费用证据已变化，请重新核对 Seller Center 总计",
  purchase_missing: "1688 采购成本待补录",
  packing_missing: "打包成本待补录（实际为零请填写 0）",
  fx_missing: "订单创建日固定汇率不可用",
  order_or_scope_unavailable: "订单状态、站点或货件归属尚不满足单订单核算条件",
  inputs_invalid: "利润计算输入异常，请刷新后核对",
  ready: "订单净收益、采购成本、打包成本和订单日汇率均已核实",
};

const usdPattern = /^-?(0|[1-9][0-9]{0,15})(\.[0-9]{1,8})?$/;
const cnyPattern = /^(0|[1-9][0-9]{0,11})(\.[0-9]{1,2})?$/;

export default function OrderActualProfitPanel({ order, scope, disabled }: {
  order: OrderRecord; scope: OrderScope | null; disabled: boolean;
}) {
  const [data, setData] = useState<OrderProfit | null>(null);
  const [net, setNet] = useState("");
  const [packing, setPacking] = useState("");
  const [editing, setEditing] = useState(false);
  const [costOnly, setCostOnly] = useState(false);
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [needsRefresh, setNeedsRefresh] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const loadedPath = useRef("");
  const action = useRef<AbortController | null>(null);
  const store = scope?.storeId, site = scope?.site, logistic = scope?.logistic;
  const path = store && site && logistic ? "/api/v1/stores/" + encodeURIComponent(store) +
    "/orders/" + encodeURIComponent(order.order_id) + "/order-profit?" +
    new URLSearchParams({ site, logistic_type: logistic }) : "";

  useEffect(() => {
    const controller = new AbortController();
    if (loadedPath.current !== path) {
      loadedPath.current = path;
      action.current?.abort();
      action.current = null;
      setData(null); setEditing(false); setCostOnly(false); setNet(""); setPacking("");
      setError(""); setNeedsRefresh(false); setBusy(false);
    }
    if (!path || action.current) {
      setLoading(false);
      return () => controller.abort();
    }
    setLoading(true);
    void storeRequest<OrderProfit>(path, "GET",
      AbortSignal.any([controller.signal, AbortSignal.timeout(10_000)]), false, undefined,
      () => "订单利润暂不可用（可能尚未完成服务端升级）").then(value => {
        if (!controller.signal.aborted) {
          setData(value); setNeedsRefresh(false); setError("");
        }
      }).catch(problem => {
        if (!controller.signal.aborted) {
          setError(problem instanceof Error ? problem.message : "读取订单利润失败");
          setNeedsRefresh(true);
        }
      }).finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [path, order.status, order.last_updated, order.purchase_cost_cny, refresh]);

  useEffect(() => () => { action.current?.abort(); }, [path]);

  function openEditor(onlyPacking: boolean) {
    setCostOnly(onlyPacking);
    setNet(onlyPacking ? "" : data?.net_usd ?? "");
    setPacking(data?.packing_cost_cny ?? "");
    setEditing(true);
    setError("");
  }

  async function save() {
    if (!path || loadedPath.current !== path || !data || !data.can_edit ||
      disabled || loading || needsRefresh || action.current) return;
    if (net && !usdPattern.test(net)) {
      setError("请输入 Seller Center 订单总计中的有效 USD 金额");
      return;
    }
    if (packing && !cnyPattern.test(packing)) {
      setError("请输入有效人民币打包成本，最多两位小数");
      return;
    }
    if (!net && !packing) {
      setError("至少填写订单净收益或打包成本；实际为零请明确填写 0");
      return;
    }
    if (net && !window.confirm("已核对当前这笔订单的 Seller Center「收款详情 → 总计」金额？该金额作为订单净收益，不再重复扣除页面已包含的费用。")) return;
    if (!net && !window.confirm("确认只修改这笔订单的人民币打包成本？订单净收益确认记录保持不变。")) return;

    const request = new AbortController();
    action.current = request;
    setBusy(true); setError("");
    try {
      const value = await storeRequest<OrderProfit>(path, "POST",
        AbortSignal.any([request.signal, AbortSignal.timeout(10_000)]), false,
        JSON.stringify({
          revision: data.revision,
          net_usd: net,
          packing_cost_cny: packing,
          clear_net: false,
          confirmed: net !== "",
        }),
        (_code, status) => status === 409
          ? "订单、采购成本或汇率记录已变化，请刷新后重新核对"
          : "订单利润保存结果未确认，请刷新核对");
      if (!request.signal.aborted) {
        setData(value); setEditing(false); setCostOnly(false); setNeedsRefresh(false);
      }
    } catch (problem) {
      if (!request.signal.aborted) {
        setError(problem instanceof Error ? problem.message : "保存结果未确认，请刷新核对");
        setNeedsRefresh(true);
      }
    } finally {
      if (action.current === request) action.current = null;
      if (!request.signal.aborted) setBusy(false);
    }
  }

  async function clearNet() {
    if (!path || !data || !data.has_confirmation || !data.can_edit ||
      disabled || loading || needsRefresh || action.current) return;
    if (!window.confirm("清除这笔订单的 Seller Center 净收益确认？采购成本和打包成本会保留。")) return;
    const request = new AbortController();
    action.current = request; setBusy(true); setError("");
    try {
      const value = await storeRequest<OrderProfit>(path, "POST",
        AbortSignal.any([request.signal, AbortSignal.timeout(10_000)]), false,
        JSON.stringify({ revision: data.revision, clear_net: true, confirmed: true }),
        (_code, status) => status === 409
          ? "订单或成本记录已变化，请刷新后重试"
          : "清除结果未确认，请刷新核对");
      if (!request.signal.aborted) { setData(value); setEditing(false); }
    } catch (problem) {
      if (!request.signal.aborted) {
        setError(problem instanceof Error ? problem.message : "清除结果未确认，请刷新核对");
        setNeedsRefresh(true);
      }
    } finally {
      if (action.current === request) action.current = null;
      if (!request.signal.aborted) setBusy(false);
    }
  }

  const ready=data?.reason==="ready";
  const observedAt=data?.net_observed_at && Number.isFinite(Date.parse(data.net_observed_at))
    ? new Date(data.net_observed_at).toLocaleString("zh-CN",{
      timeZone:"Asia/Shanghai",year:"numeric",month:"2-digit",day:"2-digit",
      hour:"2-digit",minute:"2-digit",hourCycle:"h23",
    }) : "";
  return <section className="orders-detail-block orders-finance-panel" aria-label={ready ? "已核实订单利润" : "订单利润待补齐"}>
    <div className="orders-finance-heading">
      <div>
        <h4>{ready ? "已核实订单利润（人民币）" : "订单利润（待补齐）"}</h4>
        <span className="orders-finance-source">Seller Center 净收益</span>
        {observedAt && <span className="orders-finance-source">核对时间 · {observedAt}</span>}
      </div>
      <strong className="orders-finance-result">{data?.profit?"¥"+data.profit.profit_cny:"—"}</strong>
    </div>
    <dl className="orders-finance-grid">
      <div><dt>订单净收益</dt><dd>{data?.net_usd==null?"待核实":"USD "+data.net_usd}</dd></div>
      <div><dt>订单日汇率</dt><dd>{data?.fx?data.fx.rate+" · "+data.day:"待获取"}</dd></div>
      <div><dt>采购成本</dt><dd>{data?.purchase_cny==null?"待补录":"¥"+data.purchase_cny}</dd></div>
      <div><dt>打包成本</dt><dd>{data?.packing_cost_cny==null?"待补录":"¥"+data.packing_cost_cny}</dd></div>
      <div><dt>利润率</dt><dd>{data?.profit?.margin_percent==null?"—":data.profit.margin_percent+"%"}</dd></div>
    </dl>
    <p className="orders-finance-note">按 Seller Center「收款详情 → 总计」核算，不代表平台实际结算或银行到账</p>
    {data && !ready && <p className="orders-finance-note">{reasons[data.reason]??"待核实"}</p>}
    {error && <p className="orders-alert" role="alert">{error}{needsRefresh?" · 请刷新后重新核对。":""}</p>}
    <div className="orders-finance-actions">
      <button type="button" className="orders-table-action" disabled={disabled || busy || loading || !path}
        onClick={() => setRefresh(n => n + 1)}>刷新</button>
      {data?.can_edit && !editing && <>
        <button type="button" className="orders-table-action" disabled={disabled || busy || loading || needsRefresh}
          onClick={() => openEditor(false)}>{data.net_usd==null?"录入净收益":"修改净收益"}</button>
        <button type="button" className="orders-table-action" disabled={disabled || busy || loading || needsRefresh}
          onClick={() => openEditor(true)}>修改打包成本</button>
        {data.has_confirmation && <details className="orders-finance-more">
          <summary>更多</summary>
          <button type="button" className="orders-table-action" disabled={disabled || busy || loading || needsRefresh}
            onClick={() => void clearNet()}>清除净收益确认</button>
        </details>}
      </>}
    </div>
    {editing && data?.can_edit && <div className="orders-finance-editor">
      {!costOnly && <label>Seller Center 总计（USD）
        <input value={net} inputMode="decimal" disabled={busy || disabled}
          onChange={event => setNet(event.target.value)} placeholder="例如 7.90"/>
      </label>}
      <label>打包成本（CNY）
        <input value={packing} inputMode="decimal" disabled={busy || disabled} onChange={event => setPacking(event.target.value)} placeholder="0"/>
      </label>
      <div className="orders-finance-actions">
        <button type="button" className="orders-table-action" disabled={busy || disabled || loading || needsRefresh}
          onClick={() => void save()}>保存</button>
        <button type="button" className="orders-table-action" disabled={busy}
          onClick={() => setEditing(false)}>取消</button>
      </div>
    </div>}
  </section>;
}
