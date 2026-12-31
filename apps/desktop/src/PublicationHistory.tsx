import { useConfirmation } from "./uiInteractions";
import { useEffect, useId, useState } from "react";
import { authLifetime } from "./auth";
import { publicationJobs, queuePublication, type PublicationJob, retryPublicationSite, confirmPublication, publicationHistory, publicationRejectionReason, siteFailureReason } from "./ownProducts";
import { publicationRecordLabel } from "./publicationRecords";
import { ProductImage } from "./ProductImage";
import { marketDetails, PublicationMarketDetails } from "./PublicationMarketDetails";
import OwnProductsPage, { PublicationQueue } from "./OwnProductsPage";
import { Button, Checkbox, Input } from "./ui";
import { Dialog, SegmentedControl } from "./uiInteractions";
import { marketplaceScopeLabel } from "./marketplaceLabels";
import "./publicationHistory.css";

type Page = Awaited<ReturnType<typeof publicationHistory>>;

type Props = { edit?:(record:HistoryRecord)=>void; open: (id: string, guard: () => boolean) => void };
const filters = [
  { id: "", label: "全部" }, { id: "publishing", label: "刊登中" },
  { id: "success", label: "刊登成功" }, { id:"failed",label:"刊登失败" },
];

type HistoryRecord = Page["records"][number];
function canRetry(r: HistoryRecord) {
  return r.state==="confirmed_not_created" && r.scope_current===true && r.logistic_type==="remote" &&
    Boolean(r.product_id && r.store_id && r.site_id && r.request_id && r.parent_seller_id && r.site_seller_id);
}

function HistoryRow({ record: r, open, edit, selected, toggle, refresh }: Props & {
  refresh:()=>void; record: HistoryRecord; selected: boolean; toggle: () => void;
}) {
  const ask = useConfirmation();
  const [expanded, setExpanded] = useState(false);
  const [progress,setProgress]=useState("");
  const [working,setWorking]=useState(false);
  const failures=Object.entries(r.site_errors??{});
  const canRetrySite=r.guidance==="retry_destination_only"&&!r.pending_ups?.length;
  const retry=r.state==="site_failed"&&failures.length>0;
  async function reconcile(add:boolean){
    if(working||add&&!await ask("确认仅补刊 "+r.store_name+" · "+r.site_id+" 的 "+failures.length+" 个失败变体？将沿用原刊登条件。", "补刊变体"))return;
    setWorking(true);setProgress("处理中…");
    const signal=AbortSignal.any([authLifetime(),AbortSignal.timeout(65000)]);
    try{
      const result=add?await retryPublicationSite(r,signal):await confirmPublication(r.product_id,r,signal);
      if(result.request_id!==r.request_id||result.site_id!==r.site_id)throw Error("回执与记录不符");
      setProgress("");
      refresh();
    }catch(e){
      setProgress((e instanceof Error?e.message:"操作未确认")+"，请刷新记录并核实结果。");
    }finally{setWorking(false);}
  }
  const detailsId = useId();
  const show = () => edit&&["confirmed_not_created","not_submitted"].includes(r.state)?edit(r):open(r.product_id, () => true);
  const status=r.platform_http_status??0;
  const checks:Record<string,string>={
    empty:"按本站卖家和变体 SKU 查询无结果，需再次核实",
    missing:"多次按本站卖家和未确认变体 SKU 查询均无结果。仅空查不能解除防重锁，请核对平台并保留未创建凭据，确认未创建后可重新上架",
    limited:"平台查询限频（HTTP 429），自动核实已停止，请稍后手动重新提交核实",
    timeout:"平台查询超时，自动核实已停止，请稍后手动重新提交核实",
    authorization:"店铺授权或站点卖家未能核实，自动查询已暂停。修复连接后可手动核实原请求，不要重新创建",
    candidate:"查到同 SKU 商品，无法确认是否属于本次刊登。请核对平台商品后重新提交核实",
    not_found:"平台回读返回 HTTP 404，未能核实商品或关联信息",
    identity:"未能核对商品、变体或站点映射，请核实平台商品",
    incomplete:"平台查询结果不完整或卖家不符，无法判断是否创建",
    unavailable:"平台查询异常，已停止自动核实，请稍后手动重新提交核实",
  };
  const failed=r.state==="failed_locked";
  const pending=failed||r.state==="pending_verify";
  const reason = r.state==="success" ? "" : status===429 ? "提交被平台限流（HTTP 429）"
    : status>=500 ? "平台服务异常（HTTP "+status+"），未确认创建结果"
    : pending&&!status ? "未收到平台创建回执，无法确定原始原因"
    : pending&&status<400&&!r.verification ? "平台回执尚未核实全部变体和站点"
    : publicationRejectionReason({ ...r, state:undefined }, true);
  const label=failed?"刊登失败":r.state==="queued"?"刊登中 · 排队中":
    r.state==="not_submitted"?"刊登失败 · 未提交":pending?"刊登中 · 待核实":publicationRecordLabel(r);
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
      <td><strong>{label}</strong>
        {r.skip_reason&&<small className="history-warning">{r.skip_reason}</small>}
        {reason && reason!==r.skip_reason && <small className="history-warning">{reason}</small>}
        {pending&&!r.verification&&(r.checks??0)>=5&&<small>已达到自动核实上限，请手动核实结果。</small>}
        {pending&&r.verification&&<small>{checks[r.verification]}{(r.checks??0)>=5&&r.verification!=="missing"?"。已停止自动查询，请点击核实结果":""}</small>}
        {failures.map(([id,code])=><small key={id}>{id} · {siteFailureReason(code)}</small>)}
        {r.pending_ups?.map(id=><small key={id}>{id} · 补刊待核实，请勿重发</small>)}
        {retry&&<small>{!canRetrySite?"请先核实原请求、变体身份及原版本授权。修改了商品的，不会把新标题、属性、图片或类目自动写回已有 UP。":"仅按原获批版本补刊。将先核实全球变体和目标站点，已存在时不重复刊登。"}</small>}
        {progress&&<small role="status">{progress}</small>}</td>
      <td><time dateTime={r.submitted_at}>{date.toLocaleDateString("zh-CN")}
        <small>{date.toLocaleTimeString("zh-CN", { hourCycle: "h23" })}</small></time></td>
      <td>{r.scope_current&&r.logistic_type==="remote"&&(retry||pending)&&<>
        {retry&&canRetrySite&&<Button size="compact" disabled={working} onClick={()=>void reconcile(true)}>仅补刊本站</Button>}
        <Button size="compact" variant="ghost" disabled={working} onClick={()=>void reconcile(false)}>{failed?"重新提交核实":"核实结果"}</Button>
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

function BatchProgress({onFinished}:{onFinished:()=>void}){
  const ask = useConfirmation();
  const [jobs,setJobs]=useState<PublicationJob[]>([]);
  const [offset,setOffset]=useState(0);
  const [refresh,reload]=useState(0);
  const [error,setError]=useState("");
  const [retryNotice,setRetryNotice]=useState("");
  const [busy,setBusy]=useState(false);
  useEffect(()=>{
    const controller=new AbortController();
    const life=AbortSignal.any([authLifetime(),controller.signal]);
    let timer:number|undefined;
    async function read(){
      try{
        const data=await publicationJobs(offset,AbortSignal.any([life,AbortSignal.timeout(15000)]));
        if(life.aborted)return;
        if(!Array.isArray(data.jobs))throw Error();
        setJobs(data.jobs);
        setError("");
        timer=window.setTimeout(read,3000);
      }catch{if(!life.aborted){setError("刊登进度读取失败，请刷新");timer=window.setTimeout(read,10000);}}
    }
    if(!busy)void read();
    return ()=>{controller.abort();window.clearTimeout(timer);};
  },[offset,refresh,busy]);
  const batches=new Map<string,PublicationJob[]>();
  for(const job of jobs){
    if(!batches.has(job.batch_id))batches.set(job.batch_id,[]);
    batches.get(job.batch_id)!.push(job);
  }
  async function retry(rows:PublicationJob[]){
    const items=new Map<string,{product_id:string;revision:number;generation:number;sites:Record<string,number>}>();
    for(const r of rows){
      if(r.retry==null)continue;
      const item=items.get(r.product_id)??{product_id:r.product_id,revision:r.revision,generation:r.generation,sites:{} as Record<string,number>};
      item.sites[r.site_id]=r.retry;
      items.set(r.product_id,item);
    }
    if(!await ask((rows.some(r=>r.retry===-2)?"创建结果未确认的目标将重新核实，不会重复创建。":"")+"确认按当前商品版本及原批次设置重试以下目标？\n"+rows.map(r=>r.title+" · "+r.site_id+" · 版本 "+r.revision).join("\n"), "重试刊登"))return;
    setBusy(true);
    try{
      await queuePublication({batch_id:rows[0].batch_id,retry:[...items.values()]},AbortSignal.any([authLifetime(),AbortSignal.timeout(15000)]));
      setJobs([]);
      onFinished();
    }catch{setRetryNotice("批次状态待核实，请先刷新进度，勿重复提交。");}
    finally{setBusy(false);}
  }
  const labels:Record<string,string>={failed_locked:"刊登失败，仅可核实",queued:"排队中",running:"执行中",resuming:"等待自动恢复",success:"成功",site_failed:"站点失败",confirmed_not_created:"确认未创建，需新审批",not_submitted:"未提交"};
  return <section className="publication-batches" aria-label="后台刊登进度">
    <div className="history-retry">
      <strong>后台刊登批次</strong>
      <Button size="compact" variant="ghost" disabled={busy} onClick={()=>{setRetryNotice("");reload(n=>n+1);}}>刷新进度</Button>
      {retryNotice&&<span role="alert">{retryNotice}</span>}
      {error&&<span role="alert">{error}</span>}
      {offset>0&&<Button size="compact" disabled={busy} onClick={()=>setOffset(offset-10)}>较新批次</Button>}
      {batches.size===10&&<Button size="compact" disabled={busy} onClick={()=>setOffset(offset+10)}>较早批次</Button>}
    </div>
    {[...batches].map(([id,rows])=>{
      const failed=rows.filter(r=>r.retry!=null);
      const done=rows.filter(r=>r.done).length;
      return <details key={id}>
        <summary>{rows[0].store_name} · {new Date(rows[0].created_at).toLocaleString()} · {id.slice(0,8)}　刊登中 {rows.filter(r=>["queued","running","resuming","pending_verify","unknown","submitting"].includes(r.state)).length} · 刊登成功 {rows.filter(r=>r.state==="success").length} · 刊登失败 {rows.filter(r=>["site_failed","not_submitted","confirmed_not_created","failed_locked"].includes(r.state)).length} · 可重试 {failed.length}</summary>
        {done===rows.length&&failed.length>0&&<Button size="compact" disabled={busy} onClick={()=>void retry(failed)}>只重试失败目标（{failed.length}）</Button>}
        {rows.map(r=><div key={r.product_id+r.site_id}>{r.title} · {marketplaceScopeLabel(r.site_id,"remote")} · {labels[r.state]??"待核实，请勿重发"} {r.reason}</div>)}
      </details>;
    })}
  </section>;
}

type Editor = Pick<React.ComponentProps<typeof OwnProductsPage>,"onRegisterSave"|"onDirtyChange"|"onRequestLeave"|"copyTaskStore">;
export default function PublicationHistory({open,editor}: Props & {editor?:Editor}) {
  const ask = useConfirmation();
  const [editing,setEditing]=useState<HistoryRecord>();
  const [locked,setLocked]=useState(false);
  const [sending,setSending]=useState(false);
  const [failure,setFailure]=useState("");
  function closeEditor(){
    if(!editor||locked||sending)return;
    editor.onRequestLeave(()=>{setEditing(undefined);setFailure("");move(0);});
  }
  async function resubmit(r:HistoryRecord,revision:number){
    if(locked||sending||failure)return;
    if(canRetry(r)){setEditing(undefined);setQueue([r]);return;}
    if(r.generation==null||!r.batch_id||r.state!=="not_submitted")return;
    if(!await ask("确认沿用原批次设置，仅重新刊登 "+(r.product_number||r.product_title)+" · "+r.store_name+" · "+r.site_id+"（版本 "+revision+"）？", "重新刊登"))return;
    setSending(true);setFailure("");
    try{
      await queuePublication({batch_id:r.batch_id,retry:[{product_id:r.product_id,generation:r.generation,revision,sites:{[r.site_id]:-1}}]},
        AbortSignal.any([authLifetime(),AbortSignal.timeout(15000)]));
      setEditing(undefined);move(0);
    }catch{setFailure("未能确认重提结果，请关闭详情并刷新原批次，核对版本和站点后再操作。");}
    finally{setSending(false);}
  }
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
    let timer:number|undefined;
    const life=AbortSignal.any([authLifetime(),controller.signal]);
    async function read(){
      try{
        const data=await publicationHistory(filter.query,filter.state,filter.offset,
          AbortSignal.any([life,AbortSignal.timeout(15000)]));
        if(life.aborted)return;
        if(!Array.isArray(data?.records)||typeof data.more!=="boolean")throw Error();
        setPage(data);
        setError(false);
        timer=window.setTimeout(read,3000);
      }catch{
        if(life.aborted)return;
        setError(true);
        timer=window.setTimeout(read,10000);
      }
    }
    void read();
    return ()=>{controller.abort();window.clearTimeout(timer);};
  },[filter]);

  const move = (delta:number)=>search(filter.state,filter.offset+delta,filter.query);
  return <section className="publication-history" aria-label="刊登记录">
    {editing&&editor&&<Dialog open title={"修改原商品 · "+editing.store_name+" / "+editing.site_id}
      closeDisabled={locked||sending} onRequestClose={closeEditor}
      onUnavailable={()=>{setEditing(undefined);open(editing.product_id,()=>true);}}
      onCloseFailure={()=>setFailure("无法关闭商品详情，请重试")}>
      {failure&&<p role="alert">{failure}</p>}
      <OwnProductsPage {...editor} initialSelectedId={editing.product_id}
        recovery={{record:editing,lock:setLocked,busy:sending||!!failure,retry:canRetry(editing)||(editing.state==="not_submitted"&&editing.generation!=null&&editing.batch_id)
          ?revision=>void resubmit(editing,revision):undefined}}/>
    </Dialog>}
    {!editing&&failure&&<p role="alert">{failure}</p>}
    {queue.length>0 && <PublicationQueue items={queue.map(retry=>({id:retry.product_id,title:retry.product_title,retry}))}
      close={(_,error)=>{setFailure(error??"");setQueue([]);move(0);}} viewRecords={()=>{setQueue([]);setQuery("");search("",0,"");}}
      edit={id=>{setQueue([]);open(id,()=>true);}}/>}
    <h1 className="una-visually-hidden">刊登记录</h1>
    <BatchProgress onFinished={()=>setFilter(current=>({...current}))}/>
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
          <tbody>{page.records.map(record => <HistoryRow refresh={()=>move(0)} key={record.request_id} record={record} open={open} edit={editor?r=>{setFailure("");setEditing(r);}:undefined}
            selected={checked.includes(record.request_id)}
            toggle={()=>setChecked(ids=>ids.includes(record.request_id)?ids.filter(id=>id!==record.request_id):[...ids,record.request_id])}/>)}</tbody>
        </table></div>}
    {page && <footer><span>本页 {page.records.length} 条</span><Button variant="secondary" size="compact" disabled={!filter.offset} onClick={()=>move(-50)}>上一页</Button>
      第 {filter.offset/50+1} 页
      <Button variant="secondary" size="compact" disabled={!page.more} onClick={()=>move(50)}>下一页</Button></footer>}
  </section>;
}
