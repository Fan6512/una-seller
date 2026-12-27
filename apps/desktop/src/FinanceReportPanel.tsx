import { useLayoutEffect, useRef, useState } from "react";
import { authLifetime } from "./auth";
import { storeRequest } from "./stores";
import { Button, Select, Input } from "./ui";
import { Dialog } from "./uiInteractions";
import { SITE_NAMES } from "./marketplaceLabels";
import { beijingDay, validFinanceDates, parseFinanceReport, financeCSV, financeMoney, missingText,
  type FinanceFilters, type FinanceMetrics, type FinanceReport } from "./financeReportModel";

type Store = {store_id:string;nickname:string;connected:boolean;sites:string[]};
type Props = {initialStore:string;initialSite:string;initialFrom?:string;initialTo?:string;stores:Store[];
  storeLabel:(id:string,fallback?:string)=>string;onClose:()=>void;onError:(message:string)=>void};

function ReportValues({m}:{m:FinanceMetrics}) {
  return <>
    <td>{m.paid_orders}/{m.observed_orders}</td>
    <td>{financeMoney(m.sales_usd)}<small>{m.sales_orders}/{m.paid_orders} 笔</small></td>
    <td>{financeMoney(m.manual.net_usd)}<small>{m.manual.net_orders}/{m.paid_orders} 笔</small></td>
    <td>{financeMoney(m.manual.profit_usd)}<small>{financeMoney(m.manual.profit_cny)} CNY · {m.manual.profit_orders}/{m.paid_orders} 笔</small></td>
    <td>{financeMoney(m.billing.net_usd)}<small>{m.billing.net_orders}/{m.paid_orders} 笔</small></td>
    <td>{financeMoney(m.billing.profit_usd)}<small>{financeMoney(m.billing.profit_cny)} CNY · {m.billing.profit_orders}/{m.paid_orders} 笔</small></td>
    <td>{m.billing_shipment_unknown} 笔<small>{missingText(m)||"无未核算付款订单"}</small></td>
    <td>{m.refunded_orders}/{m.cancelled_orders}/{m.other_orders}</td>
  </>;
}
export default function FinanceReportPanel({initialStore,initialSite,initialFrom,initialTo,stores,storeLabel,onClose,onError}:Props) {
  const [filters,setFilters]=useState<FinanceFilters>(()=>({store_id:initialStore,site:initialSite,
    from_day:initialFrom??beijingDay(Date.now(),-29),to_day:initialTo??beijingDay()}));
  const [report,setReport]=useState<FinanceReport|null>(null),[loading,setLoading]=useState(false),[error,setError]=useState("");
  const [csv,setCSV]=useState<string|null>(null);
  const life=useRef(authLifetime()).current, pending=useRef<AbortController|null>(null), download=useRef<string|null>(null);
  const clearDownload=()=>{if(download.current)URL.revokeObjectURL(download.current);download.current=null;setCSV(null);};
  const clear=()=>{pending.current?.abort();pending.current=null;clearDownload();setReport(null);setLoading(false);setError("");};
  useLayoutEffect(()=>{
    const retire=()=>clear();
    life.addEventListener("abort",retire,{once:true});
    return()=>{life.removeEventListener("abort",retire);pending.current?.abort();pending.current=null;if(download.current)URL.revokeObjectURL(download.current);download.current=null;};
  },[life]);
  const selected=stores.filter(s=>!filters.store_id||s.store_id===filters.store_id);
  const sites=[...new Set(selected.flatMap(s=>s.sites??[]))].sort();
  const valid=validFinanceDates(filters.from_day,filters.to_day)&&(!filters.store_id||selected.length>0)&&(!filters.site||sites.includes(filters.site));
  const change=(patch:Partial<FinanceFilters>)=>{clear();setFilters(old=>({...old,...patch}));};
  async function read() {
    if(!valid||life.aborted||pending.current)return;
    clear();const controller=new AbortController();pending.current=controller;setLoading(true);
    const timer=setTimeout(()=>controller.abort(),15000);
    try {
      const raw=await storeRequest<unknown>("/api/v1/stores/finance-report?"+new URLSearchParams(filters),"GET",AbortSignal.any([life,controller.signal]));
      if(pending.current!==controller||life.aborted)return;
      if(controller.signal.aborted)throw Error("timeout");
      const checked=parseFinanceReport(raw,filters);if(!checked)throw Error("finance report contract");
      setReport(checked);
    }catch{if(pending.current===controller&&!life.aborted)setError("读取失败，请手动重试。旧报表及导出已清除。");}
    finally {clearTimeout(timer);if(pending.current===controller){pending.current=null;setLoading(false);}}
  }
  const prepareCSV=()=>{
    if(!report||life.aborted||loading||!valid)return;
    const value=financeCSV(report,id=>{const s=stores.find(x=>x.store_id===id);return storeLabel(id,s?.nickname);});
    if(value===null)return;
    clearDownload();try{const url=URL.createObjectURL(new Blob([value],{type:"text/csv;charset=utf-8"}));download.current=url;setCSV(url);}catch{setError("无法准备 CSV 文件。");}
  };
  const close=()=>{clear();onClose();};
  const ready=report?.scope_available&&!report.truncated&&report.metrics;
  return <Dialog open title="财务报表" description="只读本地订单快照 · 北京时间 · 按订单创建日"
    onRequestClose={close} onUnavailable={()=>{close();onError("当前环境不支持财务报表窗口。");}} onCloseFailure={()=>onError("暂时无法关闭财务报表。")}>
    <div className="operations-finance">
      <div className="operations-heading-controls operations-finance-filters">
        <label>店铺<Select size="compact" value={filters.store_id} aria-label="报表店铺" onChange={e=>change({store_id:e.target.value,site:""})}>
          <option value="">全部店铺</option>{stores.map(s=><option key={s.store_id} value={s.store_id}>{storeLabel(s.store_id,s.nickname)}</option>)}</Select></label>
        <label>站点<Select size="compact" value={filters.site} aria-label="报表站点" onChange={e=>change({site:e.target.value})}>
          <option value="">全部站点</option>{sites.map(s=><option key={s} value={s}>{SITE_NAMES[s]??s}</option>)}</Select></label>
        <label>起始日期<Input size="compact" type="date" aria-label="报表起始日期" max={beijingDay()} value={filters.from_day} onChange={e=>change({from_day:e.target.value})}/></label>
        <label>截止日期<Input size="compact" type="date" aria-label="报表截止日期" max={beijingDay()} min={filters.from_day} value={filters.to_day} onChange={e=>change({to_day:e.target.value})}/></label>
        <Button size="compact" loading={loading} disabled={!valid||life.aborted} onClick={()=>void read()}>生成报表</Button>
      </div>
      {!valid&&<p className="operations-note" role="status">请选择有效店铺、站点及不超过 90 天的日期（不得晚于今天）。</p>}
      {error&&<p className="operations-error" role="alert">{error}</p>}
      {loading&&<p role="status">正在读取本地财务快照…</p>}
      {report&&!report.scope_available&&<p className="operations-note" role="status">授权范围未核实或所选店铺映射不可用；请缩小范围后重读。未生成金额与导出。</p>}
      {report?.truncated&&<p className="operations-note" role="status">记录超过报表上限，请缩小日期或店铺；未生成部分金额与导出。</p>}
      {ready&&<><div className="operations-data-time"><span>本地读取：{new Date(report.checked_at).toLocaleString("zh-CN",{timeZone:"Asia/Shanghai",hour12:false})}（非平台实时）</span><span>实际到账 / 结算利润：未接入结算凭据</span></div>
        <div className="operations-chart-table-wrap operations-finance-table" tabIndex={0} aria-label="财务分组表格">
          <table><caption>按店铺 × 站点 × 物流分组 · 金额 USD（CNY 单列在利润下方）</caption><thead><tr>
            <th scope="col">范围</th><th scope="col">已付/观察</th><th scope="col">商品销售额 USD</th><th scope="col">人工预计净收益 USD</th>
            <th scope="col">人工来源预计利润 USD</th><th scope="col">账单估算净收益 USD</th><th scope="col">账单来源预计利润 USD</th>
            <th scope="col">配送费用未知 / 利润缺失原因</th><th scope="col">退款/取消/其他排除</th></tr></thead>
            <tbody><tr><th scope="row">合计</th><ReportValues m={ready}/></tr>
              {report.rows.map(r=><tr key={JSON.stringify([r.store_id,r.site,r.logistic_type])}><th scope="row">{storeLabel(r.store_id,stores.find(s=>s.store_id===r.store_id)?.nickname)}<small>{SITE_NAMES[r.site]??r.site} · {r.logistic_type}</small></th><ReportValues m={r.metrics}/></tr>)}
            </tbody></table></div>
        {ready.observed_orders===0&&<p role="status">此范围本地未观察到订单；不代表平台无成交。</p>}
        <div className="operations-heading-controls"><Button size="compact" variant="secondary" onClick={prepareCSV}>准备 CSV</Button>
          {csv&&<a href={csv} download={"财务报表-"+filters.from_day+"-"+filters.to_day+".csv"}>下载 CSV（Excel）</a>}</div>
      </>}
      <p className="operations-note">销售额仅统计已付款、USD 订单商品行合计；退款、取消和其他状态独立排除，不视为零。人工预计净收益来源是卖家中心人工确认，账单来源是估算，均非实际入账；预计利润复用原订单采购、包装及订单日汇率核算。待核实金额不参与合计，覆盖数说明纳入订单；汇率或成本缺失不猜测。不新增平台读取或写入。</p>
    </div>
  </Dialog>;
}
