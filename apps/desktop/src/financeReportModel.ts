// Finance report accepts only a complete, current, source-separated local snapshot.
export type FinanceFilters = { store_id:string; site:string; from_day:string; to_day:string };
export type FinanceSource = { net_usd:string|null; net_orders:number; profit_usd:string|null; profit_cny:string|null; profit_orders:number };
export type FinanceMetrics = {
  observed_orders:number; paid_orders:number; sales_usd:string|null; sales_orders:number;
  manual:FinanceSource; billing:FinanceSource; billing_shipment_unknown:number;
  profit_missing:{reason:string;orders:number}[];
  refunded_orders:number; cancelled_orders:number; other_orders:number;
  settlement_available:false; settlement_profit_usd:null;
};
export type FinanceRow = {store_id:string;site:string;logistic_type:string;metrics:FinanceMetrics};
export type FinanceReport = FinanceFilters & { checked_at:string;cache_only:true;scope_available:boolean;truncated:boolean;metrics:FinanceMetrics|null;rows:FinanceRow[] };
export const financeReasons: Record<string,string> = {
  net_unconfirmed:"待核实预计净收益", order_or_billing_unavailable:"订单或账单缺失", confirmation_stale:"人工确认已失效",
  estimate_stale:"账单估算已失效", billing_review:"账单需核查", purchase_missing:"采购成本缺失", fx_missing:"订单日汇率缺失",
  packing_missing:"包装成本缺失", inputs_invalid:"输入需核查",
};
const dayMs=86400000;
export function beijingDay(now=Date.now(),offset=0) {return new Date(now+8*3600000+offset*dayMs).toISOString().slice(0,10);}
function day(value:string) {
  if(!/^\d{4}-\d{2}-\d{2}$/.test(value)||value.startsWith("0000"))return NaN;
  const n=Date.parse(value+"T00:00:00Z");
  return Number.isFinite(n)&&new Date(n).toISOString().slice(0,10)===value?n:NaN;
}
export function validFinanceDates(from:string,to:string,now=Date.now()) {
  const a=day(from),b=day(to);
  return Number.isFinite(a)&&Number.isFinite(b)&&a<=b&&b-a<90*dayMs&&to<=beijingDay(now);
}
const object=(v:unknown):v is Record<string,unknown>=>!!v&&typeof v==="object"&&!Array.isArray(v);
const count=(n:unknown):n is number=>typeof n==="number"&&Number.isInteger(n)&&n>=0&&n<=10000;
const amount=(s:unknown):s is string=>typeof s==="string"&&/^-?(?:0|[1-9]\d{0,29})\.\d{2}$/.test(s);
function covered(n:unknown,v:unknown):boolean {return count(n)&&(n===0?v===null:amount(v));}
function source(v:unknown,paid:number):v is FinanceSource {
  return object(v)&&count(v.net_orders)&&v.net_orders<=paid&&count(v.profit_orders)&&v.profit_orders<=v.net_orders&&
    covered(v.net_orders,v.net_usd)&&covered(v.profit_orders,v.profit_usd)&&covered(v.profit_orders,v.profit_cny);
}
function metrics(v:unknown):v is FinanceMetrics {
  if(!object(v)||!count(v.observed_orders)||!count(v.paid_orders)||!count(v.refunded_orders)||!count(v.cancelled_orders)||
    !count(v.other_orders)||v.observed_orders!==v.paid_orders+v.refunded_orders+v.cancelled_orders+v.other_orders||
    !count(v.sales_orders)||v.sales_orders>v.paid_orders||!covered(v.sales_orders,v.sales_usd)||!source(v.manual,v.paid_orders)||
    !source(v.billing,v.paid_orders)||v.manual.net_orders+v.billing.net_orders>v.paid_orders||!count(v.billing_shipment_unknown)||
    v.billing_shipment_unknown>v.billing.net_orders||!Array.isArray(v.profit_missing)||v.profit_missing.length>Object.keys(financeReasons).length||
    v.settlement_available!==false||v.settlement_profit_usd!==null)return false;
  const seen=new Set<string>();let missing=0;
  for(const row of v.profit_missing) {
    if(!object(row)||typeof row.reason!=="string"||!Object.hasOwn(financeReasons,row.reason)||seen.has(row.reason)||!count(row.orders)||row.orders===0)return false;
    seen.add(row.reason);missing+=row.orders;
  }
  return missing+v.manual.profit_orders+v.billing.profit_orders===v.paid_orders;
}
const uuid=/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const site=/^[A-Z]{3,8}$/;
const logistic=/^[a-z_]{1,40}$/;
export function parseFinanceReport(v:unknown,filters:FinanceFilters):FinanceReport|null {
  if(!object(v)||Object.entries(filters).some(([key,value])=>v[key]!==value)||v.cache_only!==true||
    typeof v.scope_available!=="boolean"||typeof v.truncated!=="boolean"||typeof v.checked_at!=="string"||
    !Number.isFinite(Date.parse(v.checked_at))||!Array.isArray(v.rows)||v.rows.length>1000)return null;
  if(!v.scope_available||v.truncated)return v.metrics===null&&v.rows.length===0?v as unknown as FinanceReport:null;
  if(!metrics(v.metrics))return null;
  const seen=new Set<string>();let totals=[0,0,0,0,0,0,0,0,0,0],missing=new Map<string,number>();
  const counts=(m:FinanceMetrics)=>[m.observed_orders,m.paid_orders,m.sales_orders,m.manual.net_orders,m.manual.profit_orders,m.billing.net_orders,m.billing.profit_orders,m.billing_shipment_unknown,m.refunded_orders,m.cancelled_orders];
  for(const r of v.rows) {
    if(!object(r)||typeof r.store_id!=="string"||!uuid.test(r.store_id)||typeof r.site!=="string"||!site.test(r.site)||
      typeof r.logistic_type!=="string"||!logistic.test(r.logistic_type)||filters.store_id&&r.store_id!==filters.store_id||
      filters.site&&r.site!==filters.site||!metrics(r.metrics)||r.metrics.observed_orders===0)return null;
    const key=JSON.stringify([r.store_id,r.site,r.logistic_type]);if(seen.has(key))return null;seen.add(key);
    const groupCounts=counts(r.metrics);totals=totals.map((n,i)=>n+groupCounts[i]);
    for(const reason of r.metrics.profit_missing)missing.set(reason.reason,(missing.get(reason.reason)??0)+reason.orders);
  }
  if(counts(v.metrics).some((n,i)=>n!==totals[i])||v.metrics.profit_missing.length!==missing.size||
    v.metrics.profit_missing.some(r=>missing.get(r.reason)!==r.orders))return null;
  return v as unknown as FinanceReport;
}
export const financeMoney=(v:string|null)=>v===null?"待核实":v;
const missingText=(m:FinanceMetrics)=>m.profit_missing.map(r=>financeReasons[r.reason]+" "+r.orders).join("；");
export {missingText};
// Retain decimal signs only for already shape-validated exact money values.
// Protect labels (including spreadsheet leading controls/whitespace) separately.
const safeText=(s:string)=>/^[\s\u0000-\u001f\u007f-\u009f\uFEFF]*[=+@\-＝＋＠－]/.test(s)||/^[\u0000-\u001f\u007f-\u009f]/.test(s)?"'"+s:s;
const cell=(s:string|number|null, money=false)=>{
  const value=s===null?"":String(s);
  return '"'+(money&&amount(s)||typeof s==="number"?value:safeText(value)).replace(/"/g,'""')+'"';
};
export function financeCSV(report:FinanceReport,storeLabel:(id:string)=>string):string|null {
  if(!report.metrics||!report.scope_available||report.truncated||!parseFinanceReport(report,{store_id:report.store_id,site:report.site,from_day:report.from_day,to_day:report.to_day}))return null;
  const header=["范围","店铺ID","店铺","站点","物流","订单创建日始(北京时间)","订单创建日止(北京时间)","快照读取UTC",
    "本地观察订单","已付款订单","商品销售额USD","销售额覆盖订单","人工确认预计净收益USD","人工净收益覆盖订单",
    "人工来源预计利润USD","人工来源预计利润CNY","人工利润覆盖订单","账单估算预计净收益USD","账单净收益覆盖订单",
    "账单来源预计利润USD","账单来源预计利润CNY","账单利润覆盖订单","账单配送费用未知","利润缺失原因及订单数",
    "退款状态排除","取消状态排除","其他状态排除","实际结算利润状态"];
  const line=(kind:string,id:string,label:string,siteId:string,mode:string,m:FinanceMetrics)=>{
    const a=[kind,id,label,siteId,mode,report.from_day,report.to_day,new Date(report.checked_at).toISOString(),
      m.observed_orders,m.paid_orders,m.sales_usd,m.sales_orders,m.manual.net_usd,m.manual.net_orders,m.manual.profit_usd,m.manual.profit_cny,
      m.manual.profit_orders,m.billing.net_usd,m.billing.net_orders,m.billing.profit_usd,m.billing.profit_cny,m.billing.profit_orders,
      m.billing_shipment_unknown,missingText(m),m.refunded_orders,m.cancelled_orders,m.other_orders,"未接入实际结算凭据"];
    return a.map((v,i)=>cell(v,[10,12,14,15,17,19,20].includes(i))).join(",");
  };
  return "\uFEFF"+[header.map(s=>cell(s)).join(","),line("合计",report.store_id,report.store_id?storeLabel(report.store_id):"全部店铺",report.site,"",report.metrics),
    ...report.rows.map(r=>line("分组",r.store_id,storeLabel(r.store_id),r.site,r.logistic_type,r.metrics))].join("\r\n")+"\r\n";
}
