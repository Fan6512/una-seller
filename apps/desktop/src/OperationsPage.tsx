import { isStoreSiteVisible } from "./storeSiteVisibility";
import { StoreSitePreferenceStatus, useStoreSitePreferences } from "./StoreSitePreferences";
import { useEffect, useState, type ReactNode } from "react";
import OperationsInformationPanel, { useOperationsInformation } from "./OperationsInformationPanel";
import { authLifetime } from "./auth";
import FinanceReportPanel from "./FinanceReportPanel";
import { cachedStores, storeRequest, watchStoreList, type StoreConnection } from "./stores";
import { storeDisplayName } from "./storeDisplayName";
import "./operations.css";
import { DesktopToolbarScope } from "./DesktopToolbar";
import { messageCardDisplay, type MessageMetric } from "./operationsMessageDisplay";
import { Button, Select } from "./ui";
import { Dialog } from "./uiInteractions";
import { SITE_NAMES } from "./marketplaceLabels";
import { dashboardCards, dashboardCount, dashboardMoney, dashboardNumeric, dashboardRanges, dashboardTrendGeometry,
  type DashboardDays, type DashboardMetrics, type DashboardProduct, type DashboardRank, type DashboardTrend } from "./operationsDashboardDisplay";

type StoreSummary = { store_id:string; nickname:string; official_nickname: string; connected:boolean; sites:string[] };
type MessageCounts = {scope_count:number; questions:MessageMetric; messages:MessageMetric; claims:MessageMetric};
type Dashboard = {
  stores:StoreSummary[]; checked_at:string; last_order_sync_at?:string|null; truncated:boolean; cache_only:boolean;
  scope_available:boolean; days:number; from_day:string; to_day:string;
  metrics:DashboardMetrics; trend:DashboardTrend[]; store_ranking:DashboardRank[]; site_ranking:DashboardRank[];
  product_sales:DashboardProduct[]; product_profit:DashboardProduct[]; product_ranking_truncated?:boolean; messages:MessageCounts;
  work:{truncated?:boolean; unpurchased:number|null; awaiting_dispatch:number|null; overdue_dispatch:number|null; logistics_exception:number|null};
};
type Target = "orders" | "published" | "afterSales";
const date = (value: string | null | undefined) => value && Number.isFinite(Date.parse(value))
  ? new Date(value).toLocaleString("zh-CN", {timeZone:"Asia/Shanghai",hour12:false}) : "待核实";

function TrendChart({rows}: {rows:DashboardTrend[]}) {
  const geometry=dashboardTrendGeometry(rows);
  if(!geometry) return <p className="operations-empty">本期暂无已核实的销售额或预计利润。</p>;
  const ticks=[geometry.max, (geometry.max+geometry.min)/2, geometry.min];
  const positions=[0,90,180];
  const plot=(segments:typeof geometry.sales,kind:string)=>segments.map((segment,i)=><g key={i} className={"operations-trend-"+kind}>
    {segment.length>1&&<polyline fill="none" points={segment.map(p=>p.x+","+p.y).join(" ")} vectorEffect="non-scaling-stroke" strokeWidth="2"/>}
    {segment.map((p,j)=><circle key={j} r={segment.length===1?3:1.6} cx={p.x} cy={p.y}/>)}
  </g>);
  return <>
    <div className="operations-chart-legend"><span><i className="operations-legend-sales"/>销售额</span><span><i className="operations-legend-profit"/>预计利润</span><small>USD / 日 · 缺失留空</small></div>
    <svg className="operations-chart" viewBox="0 0 810 230" role="img" aria-label={"销售额与预计利润趋势，按订单创建日，北京时间，未知数据不连线"}>
      <g transform="translate(76 12)">
        {positions.map((y,i)=><g key={i}><line className="operations-chart-grid" x1={0} x2={720} y1={y} y2={y}/>
          <text x={-9} y={y+4} textAnchor="end">{ticks[i].toLocaleString("zh-CN",{maximumFractionDigits:2})}</text></g>)}
        {geometry.min<0&&geometry.max>0&&<line className="operations-chart-zero" x1={0} x2={720} y1={geometry.zero} y2={geometry.zero}/>}
        {plot(geometry.sales,"sales")}{plot(geometry.profit,"profit")}
        {rows.map((row,i)=>i===0||i===rows.length-1||i%Math.max(1,Math.ceil(rows.length/5))===0
          ?<text key={row.day} x={rows.length===1?360:i/(rows.length-1)*720} y={204} textAnchor={i===0?"start":i===rows.length-1?"end":"middle"}>{row.day.slice(5).replace("-","/")}</text>:null)}
      </g>
    </svg>
    <details className="operations-chart-detail"><summary>查看逐日金额及核算覆盖</summary><div className="operations-chart-table-wrap">
      <table><thead><tr><th>北京时间</th><th>销售额</th><th>纳入订单</th><th>预计利润</th><th>核算订单</th></tr></thead>
        <tbody>{rows.map(row=><tr key={row.day}><td>{row.day}</td><td>{dashboardMoney(row.sales_usd)}</td><td>{dashboardCount(row.sales_orders)}</td><td>{dashboardMoney(row.expected_profit_usd)}</td><td>{dashboardCount(row.profit_orders)}</td></tr>)}</tbody></table>
    </div></details>
  </>;
}

function Rankings({records, siteRecords, storeLabel:displayStoreName}: {records:DashboardRank[]; siteRecords:DashboardRank[];storeLabel:(id:string,fallback?:string)=>string}) {
  const known=records.filter(row=>dashboardNumeric(row.sales_usd)!==null);
  const max=Math.max(0,...known.map(row=>dashboardNumeric(row.sales_usd)??0));
  const sites=siteRecords.filter(row=>dashboardNumeric(row.sales_usd)!==null);
  const total=sites.reduce((sum,row)=>sum+(dashboardNumeric(row.sales_usd)??0),0);
  return <>
    {!known.length?<p className="operations-empty">尚无可核实的店铺销售额。</p>:<ol className="operations-ranking">
      {known.slice(0,8).map((rank,i)=>{
        const row={...rank,store_id:rank.id};
        return <li key={row.id}><span className="operations-rank-index">{String(i+1).padStart(2,"0")}</span>
          <span className="operations-rank-label" title={displayStoreName(row.store_id,row.label)}>{displayStoreName(row.store_id,row.label)}</span>
          <span className="operations-rank-track" aria-hidden="true"><span style={{width:(max>0?Math.max(0,(dashboardNumeric(row.sales_usd)??0)/max*100):0)+"%"}}/></span>
          <strong>{dashboardMoney(row.sales_usd)}</strong></li>;
      })}</ol>}
    <section className="operations-site-share">
      <h3>站点占比 · 已核实销售额</h3>
      {total > 0 ? <ul>{sites.map(row => {
        const percent = (dashboardNumeric(row.sales_usd) ?? 0) / total * 100;
        return <li key={row.id}>
          <span>{SITE_NAMES[row.id] ?? row.label}</span>
          <span className="operations-rank-track" aria-hidden="true">
            <span style={{width: Math.min(100, Math.max(0, percent)) + "%"}}/>
          </span>
          <strong>{percent.toFixed(1)}%</strong>
        </li>;
      })}</ul> : <span>待核实</span>}
    </section>
  </>;
}

function Products({sales,profit,storeLabel}: {sales:DashboardProduct[];profit:DashboardProduct[];storeLabel:(id:string,fallback?:string)=>string}) {
  const [sort,setSort]=useState<"sales"|"profit">("sales");
  const rows=sort==="sales"?sales:profit;
  const other=new Map((sort==="sales"?profit:sales).map(row=>[row.id,row]));
  return <>
    <div className="operations-product-sort" aria-label="商品排名口径">
      <Button size="compact" variant={sort==="sales"?"secondary":"ghost"} aria-pressed={sort==="sales"} onClick={()=>setSort("sales")}>销量</Button>
      <Button size="compact" variant={sort==="profit"?"secondary":"ghost"} aria-pressed={sort==="profit"} onClick={()=>setSort("profit")}>预计利润</Button>
    </div>
    {rows.length?<ol className="operations-product-rank">{rows.slice(0,10).map((row,i)=>{
      const peer=other.get(row.id), quantity=row.quantity??peer?.quantity, profitValue=row.expected_profit_usd??peer?.expected_profit_usd;
      return <li key={row.id}><span className="operations-rank-index">{i+1}</span><div><strong title={row.label}>{row.label||row.product_id}</strong>
        <small>{storeLabel(row.store_id)} · {SITE_NAMES[row.site]??row.site} · {row.logistic_type} · {row.product_id}</small></div>
        <span title="已核实数量">{dashboardCount(quantity)}</span><span title="仅单商品订单的已核实预计利润">{dashboardMoney(profitValue)}</span></li>;
    })}</ol>:<p className="operations-empty">暂无可用商品排名。</p>}
    <small className="operations-note">仅排名已核实记录；多商品订单不分摊预计利润。空白不计为零。</small>
  </>;
}

function DashboardView({data, stale, onNavigate, storeLabel, information}: {data:Dashboard|null; stale:boolean; onNavigate:(target:Target)=>void; storeLabel:(id:string,fallback?:string)=>string; information:ReactNode}) {
  const cards=dashboardCards(data?.metrics,data?.scope_available??false,data?.truncated??false);
  const visible=data?.scope_available&&!data.truncated?data:null;
  const scopeCount=data?.messages?.scope_count??0;
  const msgs=(["questions","messages","claims"] as const).map(key=>messageCardDisplay(data?.messages?.[key],scopeCount,stale,"已同步的本地待办"));
  const todo=[
    {label:"待发货",count:data?.work?.awaiting_dispatch,target:"orders" as const,priority:"warning",note:"仅待发货及官方期限已超的已打印面单订单"},
    {label:"已超交运期限",count:data?.work?.overdue_dispatch,target:"orders" as const,priority:"danger",note:"仅官方期限已核实的订单；与待发货可能重合"},
    {label:"未采购",count:data?.work?.unpurchased,target:"orders" as const,priority:"warning",note:"按当前本地订单状态；未发现采购记录不代表无仓库备货"},
    {label:"物流异常",count:data?.work?.logistics_exception,target:"orders" as const,priority:"danger",note:"本地已同步异常"},
    {label:"待回答问答",count:msgs[0].count,target:"afterSales" as const,priority:"warning",note:msgs[0].title},
    {label:"待回复会话",count:msgs[1].count,target:"afterSales" as const,priority:"warning",note:msgs[1].title},
    {label:"待处理索赔",count:msgs[2].count,target:"afterSales" as const,priority:"danger",note:msgs[2].title},
  ];
  const actionable=todo.filter(row=>row.count!=null&&row.count>0);
  const unverified=todo.filter(row=>row.count==null).map(row=>row.label);
  return <>
    <div className="operations-dashboard-kpis" aria-label="经营总览">
      {cards.map(card=><article className="operations-kpi" key={card.label}><span>{card.label}</span>
        <strong className={card.value==="—"||card.value==="待核实"?"operations-unknown":undefined}>{card.value}</strong>
        <small>{card.detail}</small>{card.note&&<small>{card.note}</small>}</article>)}
    </div>
    {visible&&<details className="operations-coverage"><summary>销售额统计范围 · 按北京时间订单创建日</summary>已纳入 {dashboardCount(visible.metrics.sales_orders)}/{dashboardCount(visible.metrics.order_count)} 笔已付款订单；退款排除 {dashboardCount(visible.metrics.refunded_orders)} · 已取消 {dashboardCount(visible.metrics.cancelled_orders)} · 其他状态 {dashboardCount(visible.metrics.other_orders)} · 销售额待核实 {dashboardCount(visible.metrics.review_orders)}</details>}
    <div className="operations-dashboard-middle">
      <section className="operations-panel"><header><h2>销售与利润趋势</h2><small>{data?data.from_day+" 至 "+data.to_day:"—"}</small></header><TrendChart rows={visible?.trend??[]}/></section>
      <section className="operations-panel"><header><h2>店铺销售排行</h2><small>按已核实销售额 · 前 8</small></header>
        <Rankings records={visible?.store_ranking??[]} siteRecords={visible?.site_ranking??[]} storeLabel={storeLabel}/></section>
    </div>
    <div className="operations-dashboard-bottom">
      <section className="operations-panel"><header><h2>需要处理</h2><small>当前本地待办 · 不受日期筛选限制</small></header>
        {actionable.length?<ul className="operations-todos">{actionable.map(row=><li key={row.label}><button type="button" onClick={()=>onNavigate(row.target)} title={row.note+"；进入对应业务页，手动选择筛选"}>
          <i className={"operations-todo-dot operations-todo-"+row.priority} aria-hidden="true"/><span>{row.label}</span><strong>{dashboardCount(row.count)}</strong><span aria-hidden="true">›</span>
        </button></li>)}</ul>:<p className="operations-empty">{unverified.length?"暂无可展示的已核实待办；不能视为平台无待办。":"当前已核实记录中没有待办；不代表平台没有待办。"}</p>}
        {unverified.length>0&&<p className="operations-note">尚待核实：{unverified.join("、")}</p>}
        {data?.work?.truncated&&<p className="operations-note">待办订单过多，请减少所选店铺或站点。</p>}
        <small className="operations-note">仅含已同步记录，平台可能还有待办。点击后请手动筛选。</small>
      </section>
      {information}
      <section className="operations-panel"><header><h2>畅销商品</h2><small>独立统计口径</small></header>{visible?.product_ranking_truncated?<p className="operations-empty">商品范围超过汇总上限，请缩小日期或店铺后查看。</p>:<Products sales={visible?.product_sales??[]} profit={visible?.product_profit??[]} storeLabel={storeLabel}/>}</section>
    </div>
    <p className="operations-financial-footnote">口径：销售额为已核实的订单商品销售总额（订单行合计），不含未知费用或退款调整；预计利润取订单原有净利润，利润率仅用同一有销售额与预计利润的订单集。预计利润人民币成本使用原订单日核算汇率折算，订单销售额不换汇。实际结算利润待接入核实凭据。</p>
  </>;
}

export default function OperationsPage({ onNavigate, availableVersion = null }: { onNavigate: (target: Target) => void; availableVersion?: string | null }) {
  const { hidden }=useStoreSitePreferences();
  const [summary,setSummary]=useState<Dashboard|null>(null);
  const [scope,setScope]=useState("");
  const [site,setSite]=useState("");
  const [days,setDays]=useState<DashboardDays>(30);
  const [loadedScope,setLoadedScope]=useState("");
  const [error,setError]=useState("");
  const [loading,setLoading]=useState(false);
  const [refresh,setRefresh]=useState(0);
  const [bigScreen,setBigScreen]=useState(false);
  const [finance,setFinance]=useState(false);
  const [screenError,setScreenError]=useState("");
  const information=useOperationsInformation();
  const stores=summary?.stores??[];
  const selected=stores.filter(s=>!scope||s.store_id===scope);
  const sites=[...new Set(selected.flatMap(s=>(s.sites??[]).filter(id=>isStoreSiteVisible(hidden,s.store_id,id))))].sort();
  const activeSite=site;
  const scopeKey=JSON.stringify([scope,activeSite,days]);
  useEffect(()=>{if(summary&&site&&!sites.includes(site))setSite("");},[summary,site,sites.join("|")]);
  const [storeNames,setStoreNames]=useState<Record<string,string>>(()=>Object.fromEntries((cachedStores()??[]).map(store=>[store.id,storeDisplayName(store)])));
  useEffect(()=>{
    const sync=(items:StoreConnection[])=>setStoreNames(Object.fromEntries(items.map(store=>[store.id,storeDisplayName(store)])));
    const unsubscribe=watchStoreList(sync), current=cachedStores();
    if(current)sync(current);
    return unsubscribe;
  },[]);
  const displayStoreName=(storeId:string,fallback?:string)=>storeNames[storeId]||fallback?.trim()||"店铺";
  useEffect(()=>{
    const controller=new AbortController(), lifetime=authLifetime();
    const timeout=setTimeout(()=>controller.abort(),15000);
    const retire=()=>{setSummary(null);setLoadedScope("");setStoreNames({});setBigScreen(false);setFinance(false);};
    lifetime.addEventListener("abort",retire,{once:true});
    let stopped=false;
    setLoading(true);setError("");
    const query=new URLSearchParams({store_id:scope,site:activeSite,days:String(days)});
    void storeRequest<Dashboard>("/api/v1/stores/operations-dashboard?"+query,"GET",AbortSignal.any([controller.signal,lifetime])).then(next=>{
      if(stopped||controller.signal.aborted||lifetime.aborted)return;
      if(!next.cache_only||next.days!==days||!Array.isArray(next.stores)||!Array.isArray(next.trend)||!next.metrics||!next.work||!next.messages||
        !Array.isArray(next.store_ranking)||!Array.isArray(next.site_ranking)||!Array.isArray(next.product_sales)||!Array.isArray(next.product_profit))throw Error("dashboard contract unavailable");
      setSummary(next);setLoadedScope(scopeKey);
    }).catch(()=>{
      if(!stopped&&!lifetime.aborted)setError("暂时无法读取经营概览，请稍后手动刷新。");
    }).finally(()=>{clearTimeout(timeout);if(!stopped)setLoading(false);});
    return()=>{stopped=true;clearTimeout(timeout);controller.abort();lifetime.removeEventListener("abort",retire);};
  },[scope,activeSite,days,scopeKey,refresh]);
  const current=loadedScope===scopeKey?summary:null;
  const navigate=(target:Target)=>{setBigScreen(false);onNavigate(target);};
  const informationPanel=()=> <OperationsInformationPanel state={information} storeId={scope} siteId={activeSite} availableVersion={availableVersion}/>;
  const screenTitle=(data:Dashboard|null)=>"运营大屏 · "+(scope?(selected[0]?displayStoreName(selected[0].store_id,selected[0].nickname):displayStoreName(scope)):"全部店铺")+" · "+(site?(SITE_NAMES[site]??site):"全部站点")+" · "+(data?data.from_day+" 至 "+data.to_day:"当前筛选");
  return <section className="operations-page operations-dashboard">
    <div className="page-heading operations-heading">
      <h1>经营概览</h1>
      <div className="operations-heading-controls">
        <DesktopToolbarScope>
          <label><span>店铺</span> <Select size="compact" aria-label="运营店铺" value={scope} onChange={e => { setScope(e.target.value); setSite(""); }}><option value="">全部店铺</option>{stores.map(store=><option key={store.store_id} value={store.store_id}>{displayStoreName(store.store_id,store.nickname)}</option>)}</Select></label>
          <label><span>站点</span> <Select size="compact" aria-label="运营站点" value={activeSite} onChange={e => setSite(e.target.value)}><option value="">全部站点</option>{sites.map(id=><option key={id} value={id}>{SITE_NAMES[id]??id}</option>)}</Select></label>
        </DesktopToolbarScope>
        <div className="operations-range" role="group" aria-label="订单日期范围">{dashboardRanges.map(range=><button key={range} type="button" aria-pressed={days===range} onClick={()=>setDays(range)}>{range===1?"今日":range+" 天"}</button>)}</div>
        <Button variant="outline" size="compact" loading={loading} onClick={()=>setRefresh(n=>n+1)}>刷新</Button>
        <Button size="compact" variant="secondary" onClick={()=>{setScreenError("");setFinance(true);}}>财务报表</Button>
        <Button size="compact" onClick={()=>{setScreenError("");setBigScreen(true);}}>运营大屏</Button>
      </div>
    </div>
    <StoreSitePreferenceStatus />
    <div className="operations-data-time"><span role="status">{loading?"正在更新…":current?"本地概览更新于 "+date(current.checked_at):"尚未读取当前范围"}</span>
      <span>本地订单更新于 {date(current?.last_order_sync_at)} · 非平台实时数据</span></div>
    {error&&<p role="alert" className="operations-error">{error}{current?" 显示上次成功读取的数据。":""}</p>}
    {screenError&&<p role="alert" className="operations-error">{screenError}</p>}
    {current?.truncated&&<p className="operations-note">记录过多，无法显示金额和排名。请缩短日期范围或减少店铺。</p>}
    {summary&&stores.length===0&&<p className="operations-note">还没有绑定店铺。</p>}
    {/* Keep one network/data owner; the presentation mode renders the same
      locally read snapshot, never starts a second polling loop or provider read. */}
    <DashboardView data={current} stale={!!error} onNavigate={navigate} storeLabel={displayStoreName} information={informationPanel()}/>
    {finance&&<FinanceReportPanel initialStore={scope} initialSite={activeSite} initialFrom={current?.from_day} initialTo={current?.to_day} stores={stores} storeLabel={displayStoreName} onClose={()=>setFinance(false)} onError={setScreenError}/>}
    {bigScreen&&<Dialog open title={screenTitle(current)} description={"本地缓存 · 摘要读取 "+date(current?.checked_at)}
      onRequestClose={()=>setBigScreen(false)} onUnavailable={()=>{setBigScreen(false);setScreenError("当前环境不支持运营大屏，已保留普通视图。");}}
      onCloseFailure={()=>setScreenError("暂时无法关闭大屏，请稍后重试。")}>
      <div className="operations-screen"><div className="operations-screen-refresh"><Button size="compact" variant="outline" loading={loading} onClick={()=>setRefresh(n=>n+1)}>刷新</Button>
        {error&&<p role="alert" className="operations-error">{error}</p>}</div>
        <DashboardView data={current} stale={!!error} onNavigate={navigate} storeLabel={displayStoreName} information={informationPanel()}/></div>
    </Dialog>}
  </section>;
}
