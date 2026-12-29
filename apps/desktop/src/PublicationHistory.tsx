import { useEffect, useId, useState } from "react";
import { authLifetime } from "./auth";
import { retryPublicationSite, confirmPublication, publicationHistory, publicationRejectionReason } from "./ownProducts";
import { publicationRecordLabel } from "./publicationRecords";
import { ProductImage } from "./ProductImage";
import { marketDetails, PublicationMarketDetails } from "./PublicationMarketDetails";
import { PublicationQueue } from "./OwnProductsPage";
import { Button, Checkbox, Input } from "./ui";
import { SegmentedControl } from "./uiInteractions";
import { marketplaceScopeLabel } from "./marketplaceLabels";
import "./publicationHistory.css";

type Page = Awaited<ReturnType<typeof publicationHistory>>;

type Props = { open: (id: string, guard: () => boolean) => void };
const filters = [
  { id: "", label: "全部" }, { id: "success", label: "成功" },
  { id: "submitting", label: "提交中" }, { id: "pending_verify", label: "待核实" },
  { id:"not_submitted",label:"未提交" }, { id:"site_failed",label:"站点失败" }, { id: "confirmed_not_created", label: "失败 · 确认未创建" }, { id: "unknown", label: "未知" },
];

type HistoryRecord = Page["records"][number];
function canRetry(r: HistoryRecord) {
  return r.state==="confirmed_not_created" && r.scope_current===true && r.logistic_type==="remote" &&
    Boolean(r.product_id && r.store_id && r.site_id && r.request_id && r.parent_seller_id && r.site_seller_id);
}

function HistoryRow({ record: r, open, selected, toggle, refresh }: Props & {
  refresh:()=>void; record: HistoryRecord; selected: boolean; toggle: () => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const [progress,setProgress]=useState("");
  const failures=Object.entries(r.site_errors??{});
  const retry=r.state==="site_failed"&&failures.length>0;
  async function reconcile(add:boolean){
    if(progress||add&&!window.confirm("确认仅补刊 "+r.store_name+" · "+r.site_id+" 的 "+failures.length+" 个失败变体？将沿用原刊登条件。"))return;
    setProgress("处理中…");
    const signal=AbortSignal.any([authLifetime(),AbortSignal.timeout(65000)]);
    try{
      const result=add?await retryPublicationSite(r,signal):await confirmPublication(r.product_id,r,signal);
      if(result.request_id!==r.request_id||result.site_id!==r.site_id)throw Error("回执与记录不符");
      refresh();
    }catch(e){
      setProgress((e instanceof Error?e.message:"操作未确认")+"，请刷新记录并核实结果。");
    }
  }
  const detailsId = useId();
  const show = () => open(r.product_id, () => true);
  const reason = r.platform_http_status === 429 && r.state !== "success" ? "平台限流"
    : publicationRejectionReason({ ...r, state: r.state === "success" ? "success" : undefined }, true);
  const date = new Date(r.submitted_at);
  const thumbnail = r.main_image_url || marketDetails(r).find(item => item.thumbnail)?.thumbnail;
  const title = r.product_title || r.product_number || "查看商品";
  return <>
    <tr className="history-record" data-state={r.state} data-expanded={expanded} onDoubleClick={show}>
      <td><div className="history-product">
        <span onDoubleClick={e=>e.stopPropagation()}>
          <Checkbox label={null} aria-label={"选择重新上架 "+title+" "+r.store_name+" "+r.site_id}
            checked={selected} disabled={!canRetry(r)} onChange={toggle}/>
        </span>
        <ProductImage src={thumbnail} alt={title} className="history-cover"/>
        <div>
        <Button size="compact" variant="ghost" className="history-title" title={title}
          onClick={show} onDoubleClick={e => e.stopPropagation()}>{title}</Button>
        <small>{r.product_number && r.product_title ? r.product_number + " · " : ""}版本 {r.product_revision}</small>
        </div>
      </div></td>
      <td>{r.store_name}<small>{marketplaceScopeLabel(r.site_id, r.logistic_type)}</small>
        {!r.scope_current && r.state!=="not_submitted" && <small className="history-warning">当前映射未确认</small>}</td>
      <td><strong>{publicationRecordLabel(r)}</strong>
        {r.skip_reason&&<small className="history-warning">{r.skip_reason}</small>}
        {reason && <small className="history-warning">{reason}</small>}
        {failures.map(([id,code])=><small key={id}>{id} · {code}</small>)}
        {progress&&<small role="status">{progress}</small>}</td>
      <td><time dateTime={r.submitted_at}>{date.toLocaleDateString("zh-CN")}
        <small>{date.toLocaleTimeString("zh-CN", { hourCycle: "h23" })}</small></time></td>
      <td>{r.scope_current&&r.logistic_type==="remote"&&(retry||r.state==="pending_verify")&&<>
        {retry&&!r.single_site_failure&&<Button size="compact" disabled={!!progress} onClick={()=>void reconcile(true)}>仅补刊本站</Button>}
        <Button size="compact" variant="ghost" disabled={!!progress} onClick={()=>void reconcile(false)}>核实结果</Button>
      </>}<Button size="compact" variant="ghost" aria-expanded={expanded}
        aria-controls={expanded ? detailsId : undefined} aria-label={(expanded ? "收起" : "查看") + title + "的刊登明细"}
        onDoubleClick={e => e.stopPropagation()} onClick={() => setExpanded(value => !value)}>
        {expanded ? "收起" : "明细"}
      </Button></td>
    </tr>
    {expanded && <tr className="history-detail" id={detailsId}><td colSpan={5}>
      <div className="history-request">请求 ID　{r.request_id}</div>
      <PublicationMarketDetails record={r}/>
    </td></tr>}
  </>;
}

export default function PublicationHistory({open}: Props) {
  const [query,setQuery] = useState("");
  const [filter,setFilter] = useState({query:"",state:"",offset:0});
  const [page,setPage] = useState<Page>();
  const [checked,setChecked] = useState<string[]>([]);
  const [queue,setQueue] = useState<HistoryRecord[]>([]);
  const eligible = page?.records.filter(canRetry) ?? [];
  const selected = eligible.filter(row=>checked.includes(row.request_id));
  const [error,setError] = useState(false);
  function search(state=filter.state, offset=0, text=query.trim()) {
    setChecked([]);
    setPage(undefined);
    setError(false);
    setFilter({query:text,state,offset});
  }
  useEffect(()=>{
    const controller = new AbortController();
    publicationHistory(filter.query,filter.state,filter.offset,
      AbortSignal.any([controller.signal,AbortSignal.timeout(15000)]))
      .then(data=>{
        if (!Array.isArray(data?.records) || typeof data.more !== "boolean") throw Error();
        if (!controller.signal.aborted) setPage(data);
      })
      .catch(()=>{ if (!controller.signal.aborted) setError(true); });
    return ()=>controller.abort();
  },[filter]);

  const move = (delta:number)=>search(filter.state,filter.offset+delta,filter.query);
  return <section className="publication-history" aria-label="刊登记录">
    {queue.length>0 && <PublicationQueue items={queue.map(retry=>({id:retry.product_id,title:retry.product_title,retry}))}
      close={()=>{setQueue([]);move(0);}} viewRecords={()=>{setQueue([]);setQuery("");search("",0,"");}}
      edit={id=>{setQueue([]);open(id,()=>true);}}/>}
    <h1 className="una-visually-hidden">刊登记录</h1>
    <header className="history-filters">
      <SegmentedControl label="提交状态" items={filters} value={filter.state} onChange={state=>search(state,0,filter.query)}/>
      <form onSubmit={e=>{e.preventDefault();search();}}>
        <Input type="search" size="compact" aria-label="搜索刊登记录" placeholder="商品、编号、店铺、站点、物流或请求 ID" maxLength={120}
          value={query} onChange={e=>setQuery(e.target.value)}/>
        <Button type="submit" size="compact">搜索</Button>
        <Button type="button" variant="ghost" size="compact" onClick={()=>{setQuery("");search("",0,"");}}>重置筛选</Button>
      </form>
    </header>
    {eligible.length>0 && <div className="history-retry">
      <Checkbox label="全选本页失败记录" checked={selected.length===eligible.length}
        indeterminate={selected.length>0 && selected.length<eligible.length}
        onChange={e=>setChecked(e.target.checked?eligible.map(r=>r.request_id):[])}/>
      <Button size="compact" disabled={!selected.length} onClick={()=>setQueue(selected)}>重新上架（{selected.length}）</Button>
      <span>进入 UP 刊登后逐件确认</span>
    </div>}
    {filter.query && <p className="history-query" role="status">搜索“{filter.query}”</p>}
    {error ? <p role="alert">刊登记录读取失败 <Button onClick={()=>move(0)}>重试读取</Button></p>
      : !page ? <p role="status">正在读取刊登记录…</p>
      : !page.records.length ? <p role="status">{filter.query || filter.state ? "没有匹配的刊登记录" : "本页暂无刊登记录"}</p>
      : <div className="history-scroll" tabIndex={0} role="region" aria-label="刊登明细">
        <table><thead><tr><th>商品</th><th>店铺 / 站点</th><th>提交结果</th><th>提交时间</th><th>操作</th></tr></thead>
          <tbody>{page.records.map(record => <HistoryRow refresh={()=>move(0)} key={record.request_id} record={record} open={open}
            selected={checked.includes(record.request_id)}
            toggle={()=>setChecked(ids=>ids.includes(record.request_id)?ids.filter(id=>id!==record.request_id):[...ids,record.request_id])}/>)}</tbody>
        </table></div>}
    {page && <footer><span>本页 {page.records.length} 条</span><Button variant="secondary" size="compact" disabled={!filter.offset} onClick={()=>move(-50)}>上一页</Button>
      第 {filter.offset/50+1} 页
      <Button variant="secondary" size="compact" disabled={!page.more} onClick={()=>move(50)}>下一页</Button></footer>}
  </section>;
}
