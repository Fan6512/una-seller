import { useConfirmation } from "./uiInteractions";
import { useEffect, useRef, useState } from "react";
import { type OrderRecord, type OrderScope } from "./orders";
import { storeRequest } from "./stores";

type ExpectedProfit = {
  day: string; revision: string; can_confirm: boolean; has_confirmation: boolean; reason: string;
  net_usd: string | null; purchase_cny: string | null; packing_cost_cny?: string | null; extra_cny?: string | null;
  net_source?: string; net_risk?: string; net_observed_at?: string; collection_reason?: string;
  can_set_packing_cost?: boolean; can_set_extra_cost?: boolean;
  fx: { rate: string; source: string; as_of: string } | null;
  profit: { profit_cny: string; profit_usd: string; margin_percent: string | null; kind: "expected" | "billing_estimate" } | null;
};
const reasons: Record<string, string> = {
  net_unconfirmed: "预计净回款待核实",
  billing_review: "自动采集待核实（异常或尝试次数已耗尽）",
  order_or_billing_unavailable: "当前订单或有效账单不可用；退款、取消等订单不自动核算",
  confirmation_stale: "订单或费用证据已变化，请重新核对净额",
  estimate_stale: "账单估算证据已变化，待重新核验",
  packing_missing: "打包成本待补录（真实为零填0）",
  ready_estimate: "账单估算已核算（非平台确认）",
  purchase_missing: "采购成本待补录",
  fx_missing: "订单日期固定汇率待获取",
  inputs_invalid: "核算输入异常",
  ready: "已核算（非实际结算）",
};

const collectionReasons: Record<string, string> = {attempts_exhausted:"采集重试已耗尽",provider_read_failed:"平台读取失败",store_paused:"店铺已暂停",request_busy:"请求繁忙",rate_limited:"平台限流",request_interrupted:"请求中断",billing_unavailable:"账单尚不可用",invalid_saved_preview:"缓存证据无效",estimate_gate_rejected:"费用或归属证据不足"};

export default function ExpectedProfitPanel({order, scope, disabled, billingChecked,onMargin,protectedManual=false}: {
  onMargin?: (order: OrderRecord, scope: OrderScope, margin: string | null) => void;
  order: OrderRecord; scope: OrderScope | null; disabled: boolean; billingChecked: number | null; protectedManual?:boolean;
}) {
  const ask = useConfirmation();
  const [data,setData]=useState<ExpectedProfit|null>(null);
  const [net,setNet]=useState("");
  const [extra,setExtra]=useState("");
  const [editing,setEditing]=useState(false);
  const [costOnly,setCostOnly]=useState(false);
  const [busy,setBusy]=useState(false);
  const [error,setError]=useState("");
  const [refresh,setRefresh]=useState(0);
  const [needsRefresh,setNeedsRefresh]=useState(false);
  const [loading,setLoading]=useState(false);
  const loadedPath=useRef("");
  function applyProfit(value: ExpectedProfit) {
    setData(value);
    if (scope) onMargin?.(order, scope, value.profit?.margin_percent ?? null);
  }
  const action=useRef<AbortController|null>(null);
  const store=scope?.storeId, site=scope?.site, logistic=scope?.logistic;
  const path=store && site && logistic ? "/api/v1/stores/"+encodeURIComponent(store)+"/orders/"+
    encodeURIComponent(order.order_id)+"/expected-profit?"+new URLSearchParams({site,logistic_type:logistic}) : "";
  useEffect(()=>{
    const controller=new AbortController();
    const changed=loadedPath.current!==path;
    if (changed) {
      loadedPath.current=path;
      action.current?.abort(); action.current=null;
      setBusy(false); setData(null); setEditing(false); setCostOnly(false); setNet(""); setExtra(""); setError(""); setNeedsRefresh(false);
    }
    if (!path || action.current) {setLoading(false);return ()=>controller.abort();}
    setLoading(true);
    void storeRequest<ExpectedProfit>(path,"GET",AbortSignal.any([controller.signal,AbortSignal.timeout(10000)]),false,undefined,
      ()=>"预计利润暂不可用（可能尚未完成服务端升级）").then(value=>{
      if (!controller.signal.aborted) {applyProfit(value);setNeedsRefresh(false);setError("");}
    }).catch(problem=>{
      if (!controller.signal.aborted) {setError(problem instanceof Error?problem.message:"读取预计利润失败");setNeedsRefresh(true);}
    }).finally(()=>{if (!controller.signal.aborted) setLoading(false);});
    return ()=>controller.abort();
  },[path,order.status,order.last_updated,order.purchase_cost_cny,billingChecked,refresh]);
  useEffect(()=>()=>{action.current?.abort();},[path]);
  async function save(clear: boolean) {
    if (!path || loadedPath.current!==path || !data || disabled || protectedManual || loading || needsRefresh || action.current) return;
    const onlyCost=costOnly && !clear;
    if (!clear && ((!onlyCost && (!data.can_confirm || !/^-?(0|[1-9][0-9]{0,15})(\.[0-9]{1,8})?$/.test(net))) ||
        (onlyCost && !(data.can_set_packing_cost || data.can_set_extra_cost)) || !/^(0|[1-9][0-9]{0,11})(\.[0-9]{1,2})?$/.test(extra))) {
      setError(onlyCost?"请输入真实人民币打包成本（实际为零请填0）":"请输入已核实的订单级美元预计净额及人民币打包成本（实际为零请填0）"); return;
    }
    if (!await ask(clear ? "清除这笔订单的预计净额确认？打包成本保留。" : onlyCost ?
      "确认这笔订单的人民币打包成本准确？这不会确认平台净额。" :
      "确认卖家中心显示的是当前订单的美元预计净回款（已包含应扣费用与退款，非商品售价或货件合计），且打包成本准确？", "更新订单记录")) return;
    const request=new AbortController();
    action.current=request; setBusy(true); setError("");
    try {
      const value=await storeRequest<ExpectedProfit>(path,"POST",AbortSignal.any([request.signal,AbortSignal.timeout(10000)]),false,
        JSON.stringify({revision:data.revision,net_usd:clear||onlyCost?"":net,packing_cost_cny:clear?"":extra,clear,confirmed:true,...(onlyCost?{packing_cost_only:true}:{})}),
        (code,status)=>code==="store_operations_paused"?"店铺已停用，本次未保存":code==="store_read_only"?"店铺处于只读保护，本次未保存": status===409?"订单、账单或确认记录已变化，请刷新核对":"预计净额保存未确认，请刷新核对");
      if (!request.signal.aborted) {applyProfit(value);setEditing(false);setCostOnly(false);}
    } catch(problem) {
      if (!request.signal.aborted) {setError(problem instanceof Error?problem.message:"保存结果未确认，请刷新核对");setNeedsRefresh(true);}
    } finally {
      if(action.current===request) {action.current=null;setBusy(false);}
    }
  }
  const isEstimate=data?.net_source==="billing_estimate";
  const ready=data?.reason==="ready" || data?.reason==="ready_estimate";
  const packingCost=data?.packing_cost_cny??data?.extra_cny;
  const observedAt=data?.net_observed_at && Number.isFinite(Date.parse(data.net_observed_at))
    ? new Date(data.net_observed_at).toLocaleString("zh-CN",{
      timeZone:"Asia/Shanghai",year:"numeric",month:"2-digit",day:"2-digit",
      hour:"2-digit",minute:"2-digit",hourCycle:"h23"
    }) : "";
  return <section className="orders-detail-block orders-finance-panel" aria-label="预计利润">
    <div className="orders-finance-heading">
      <div>
        <h4>预计利润（估算）</h4>
        <span className="orders-finance-source">{isEstimate?"自动账单估算":data?.net_usd!=null?"Seller Center 净回款":"等待净回款"}{observedAt?" · 数据时间 "+observedAt:""}</span>
      </div>
      <strong className="orders-finance-result">{data?.profit?"¥"+data.profit.profit_cny:"—"}</strong>
    </div>
    <dl className="orders-finance-grid">
      <div><dt>预计净回款</dt><dd>{data?.net_usd==null?"待核实":"USD "+data.net_usd}</dd></div>
      <div><dt>订单日汇率</dt><dd>{data?.fx?data.fx.rate+" · "+data.day:"待获取"}</dd></div>
      <div><dt>采购成本</dt><dd>{data?.purchase_cny==null?"待补录":"¥"+data.purchase_cny}</dd></div>
      <div><dt>打包成本</dt><dd>{packingCost==null?"待确认":"¥"+packingCost}</dd></div>
      <div><dt>利润率</dt><dd>{data?.profit?.margin_percent==null?"—":data.profit.margin_percent+"%"}</dd></div>
    </dl>
    <p className="orders-finance-note">预计利润为估算值，不代表平台实际结算或银行到账。</p>
    {data && !ready && <p className="orders-finance-note">
      {data.reason==="billing_review" && data.collection_reason
        ? collectionReasons[data.collection_reason]??"账单采集待核实"
        : reasons[data.reason]??"待核实"}
    </p>}
    {isEstimate && data?.net_risk==="shipment_membership_unknown" &&
      <p className="orders-finance-risk">官方运费归属尚未完全确认，当前利润为参考估算</p>}
    {error && <p className="orders-alert" role="alert">{error}{needsRefresh?" · 请刷新核对后再保存。":""}</p>}
    <div className="orders-finance-actions">
      <button type="button" className="orders-table-action" disabled={disabled || busy || loading || !path}
        onClick={()=>setRefresh(n=>n+1)}>刷新</button>
      {data?.can_confirm && !editing && <button type="button" className="orders-table-action" disabled={protectedManual || disabled || busy || loading || needsRefresh}
        onClick={()=>{if(!data)return;setCostOnly(false);setNet(isEstimate?"":data.net_usd??"");setExtra(data.packing_cost_cny??data.extra_cny??"");setEditing(true);}}>核实净额</button>}
      {(data?.can_set_packing_cost || data?.can_set_extra_cost) && !editing && <button type="button" className="orders-table-action"
        disabled={protectedManual || disabled || busy || loading || needsRefresh}
        onClick={()=>{if(!data)return;setCostOnly(true);setNet("");setExtra(data.packing_cost_cny??data.extra_cny??"");setEditing(true);}}>编辑打包成本</button>}
      {data?.has_confirmation && !editing && <details className="orders-finance-more">
        <summary>更多</summary>
        <button type="button" className="orders-table-action" disabled={protectedManual || disabled || busy || loading || needsRefresh}
          onClick={()=>void save(true)}>清除净额确认</button>
      </details>}
    </div>
    {editing && (costOnly?(data?.can_set_packing_cost || data?.can_set_extra_cost):data?.can_confirm) &&
      <div className="orders-finance-editor">
        {!costOnly && <label>预计净回款（USD）
          <input value={net} inputMode="decimal" disabled={busy||disabled||protectedManual} onChange={e=>setNet(e.target.value)}/>
        </label>}
        <label>打包成本（CNY）
          <input value={extra} inputMode="decimal" placeholder="0" disabled={busy||disabled||protectedManual} onChange={e=>setExtra(e.target.value)}/>
        </label>
        <div className="orders-finance-actions">
          <button type="button" className="orders-table-action" disabled={busy||disabled||protectedManual||loading||needsRefresh}
            onClick={()=>void save(false)}>保存</button>
          <button type="button" className="orders-table-action" disabled={busy} onClick={()=>setEditing(false)}>取消</button>
        </div>
      </div>}
  </section>;
}
