import { useEffect, useRef, useState } from "react";
import { authLifetime } from "./auth";
import { batchReasonLabel, batchRowState, batchSummary, copyTimestamp, newRequestId, sourceKey, type CopyBatchStatus } from "./copyTaskStore";
import { controlCopyBatch, getCopyBatchCapabilities, getCopyBatchDetail, getCopyBatchHistory, listingAccessDenied, type CopyBatchCapabilities } from "./stores";
import { Button } from "./ui";

type Action="pause"|"resume"|"cancel"|"continue";
const labels:Record<Action,string>={pause:"暂停",resume:"继续",cancel:"取消",continue:"安全续接"};
const uuid=/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const states={completed:"成功",active:"进行中",needs_review:"待核实",rejected:"失败",cancelled:"已取消"};

// Only a pending continuation key is durable. Server history is authoritative.
export function continuationKey(account:string,parent:string,storage:Storage=window.localStorage):string {
  const key="una-seller:copy-continuation:v1:"+encodeURIComponent(account)+":"+parent;
  const saved=storage.getItem(key);
  if(saved!==null) {
    if(!uuid.test(saved))throw new Error("续接编号无法核实");
    return saved;
  }
  const id=newRequestId();
  storage.setItem(key,id);
  if(storage.getItem(key)!==id)throw new Error("续接编号未保存");
  return id;
}

export default function CopyBatchHistory({accountId,disabled,onOpenProduct}:{accountId:string;disabled:boolean;onOpenProduct:(id:string)=>void}) {
  const [items,setItems]=useState<CopyBatchStatus[]>();
  const [cursor,setCursor]=useState("");
  const [failedCursor,setFailedCursor]=useState("");
  const [cap,setCap]=useState<CopyBatchCapabilities>();
  const [detail,setDetail]=useState<CopyBatchStatus>();
  const [selected,setSelected]=useState("");
  const [filter,setFilter]=useState("all");
  const [busy,setBusy]=useState(false);
  const [error,setError]=useState("");
  const [stale,setStale]=useState(false);
  const [confirm,setConfirm]=useState<Action>();
  const lock=useRef(false);
  const lifetime=useRef<AbortController|null>(null);
  const signal=()=>AbortSignal.any([authLifetime(),lifetime.current!.signal,AbortSignal.timeout(12_000)]);
  async function loadPage(next="") {
    if(lock.current)return;
    lock.current=true;setBusy(true);setError("");setFailedCursor(next);
    const life=lifetime.current!;
    try {
      const sig=signal();
      const caps=await getCopyBatchCapabilities(sig);
      if(life.signal.aborted)return;
      setCap(caps);
      if(!caps.history){
        if(caps.reason_code==="copy_batch_api_disabled"||caps.reason_code==="copy_batch_legacy_isolated"){
          setItems(undefined);setDetail(undefined);setCursor("");
        } else setStale(true);
        setError("批次历史暂不可用");return;
      }
      const result=await getCopyBatchHistory(sig,next);
      if(life.signal.aborted)return;
      if(!Array.isArray(result.items))throw new Error("invalid history");
      setItems(prev=>next?[...new Map([...(prev??[]),...result.items].map(x=>[x.id,x])).values()]:result.items);
      setCursor(result.next_cursor??"");
    }catch(e){if(!life.signal.aborted){if(listingAccessDenied(e)){setItems(undefined);setDetail(undefined);setCursor("");}setError("加载失败，重试本页");}}
    finally{if(!life.signal.aborted){lock.current=false;setBusy(false);}}
  }
  useEffect(()=>{
    const life=new AbortController();lifetime.current=life;lock.current=false;
    void loadPage();
    return()=>life.abort();
  },[accountId]);
  async function open(id:string) {
    if(lock.current)return;
    lock.current=true;setBusy(true);setError("");setStale(true);setConfirm(undefined);setSelected(id);setDetail(undefined);setFilter("all");
    const life=lifetime.current!;
    try {
      const value=await getCopyBatchDetail(id,signal());
      if(life.signal.aborted)return;
      if(value.id!==id||!Array.isArray(value.selections))throw new Error("invalid detail");
      setDetail(value);setStale(false);
    }catch{if(!life.signal.aborted)setError("详情读取失败，请刷新后确认");}
    finally{if(!life.signal.aborted){lock.current=false;setBusy(false);}}
  }
  async function act(action:Action) {
    if(lock.current||disabled||stale||!detail?.actions?.includes(action)||!cap?.control)return;
    if(action==="continue"&&!cap.admit||action!=="continue"&&!Number.isSafeInteger(detail.control_version))return;
    const before=detail,life=lifetime.current!;
    lock.current=true;setBusy(true);setError("");setConfirm(undefined);
    try {
      const sig=signal();
      let result:CopyBatchStatus;
      if(action==="continue") {
        const requestId=continuationKey(accountId,before.id);
        // A lost response is looked up by exactly the same key before any replay.
        const found=await getCopyBatchHistory(sig,"",requestId);
        if(found.items.length>1)throw new Error("ambiguous request");
        result=found.items.length===1?await getCopyBatchDetail(found.items[0]!.id,sig):
          await controlCopyBatch(before.id,action,{request_id:requestId},sig);
        if(result.parent_batch_id!==before.id||result.request_id!==requestId)throw new Error("invalid successor");
      } else {
        result=await controlCopyBatch(before.id,action,{control_version:before.control_version!},sig);
        if(result.id!==before.id)throw new Error("invalid detail");
      }
      if(life.signal.aborted)return;
      setDetail(result);setSelected(result.id);setStale(false);
      setItems(prev=>[result,...(prev??[]).filter(x=>x.id!==result.id)].sort((a,b)=>{
        const at=copyTimestamp(a.created_at??""),bt=copyTimestamp(b.created_at??"");
        if(at!==null&&bt!==null&&at!==bt)return at>bt?-1:1;
        return a.id.localeCompare(b.id);
      }));
    } catch(e) {
      if(life.signal.aborted)return;
      setStale(true);
      setError("操作结果待确认，请刷新原批次；不要重新创建。");
      try {
        const fresh=await getCopyBatchDetail(before.id,signal());
        if(!life.signal.aborted&&fresh.id===before.id){setDetail(fresh);setStale(false);}
      } catch(readError) {
        if(!life.signal.aborted&&listingAccessDenied(readError))setDetail(undefined);
      }
    } finally {if(!life.signal.aborted){lock.current=false;setBusy(false);}}
  }
  const actions=(detail?.actions??[]).filter((x):x is Action=>Object.hasOwn(labels,x));
  return <section aria-label="批次历史" className="copy-batch-history">
    <div className="background-task-row"><strong>批次历史</strong><Button size="compact" variant="ghost" disabled={busy} onClick={()=>{setSelected("");setDetail(undefined);void loadPage();}}>刷新历史</Button></div>
    {error&&<p role="alert">{error}</p>}
    {selected?<div>
      <Button size="compact" variant="ghost" disabled={busy} onClick={()=>{setSelected("");setDetail(undefined);setConfirm(undefined);setError("");}}>返回历史</Button>
      <Button size="compact" variant="ghost" disabled={busy} onClick={()=>void open(selected)}>刷新详情</Button>
      {detail&&<>
        <p role="status">{batchSummary(detail)}{stale?" · 状态待确认":""}</p>
        {detail.execution_block&&<p>当前执行不可用，已保存任务不会丢失。</p>}
        {detail.next_due_at&&<p>下一次可重试：{new Date(detail.next_due_at).toLocaleString()}</p>}
        <div className="copy-batch-history-actions">
          {detail.parent_batch_id&&<Button size="compact" variant="outline" disabled={busy} onClick={()=>void open(detail.parent_batch_id!)}>上一批次</Button>}
          {detail.successor_id&&<Button size="compact" variant="outline" disabled={busy} onClick={()=>void open(detail.successor_id!)}>后继批次</Button>}
          {actions.map(action=><Button key={action} size="compact" variant="outline" disabled={disabled||busy||stale||!cap?.control||(action==="continue"&&!cap.admit)} onClick={()=>setConfirm(action)}>{labels[action]}</Button>)}
        </div>
        {confirm&&<div role="group" aria-label={"确认"+labels[confirm]}>
          <p>{confirm==="pause"?"暂停后本段已领取任务仍可能完成。":confirm==="resume"?"继续原批次，保留已有重试及冷却时间。":confirm==="cancel"?`取消剩余复制，已入库 ${detail.stats.completed_products} 件不会撤回。`:`将建立关联批次：可评估 ${detail.continuation_candidates??0} 行，排除 ${detail.stats.selection_count-(detail.continuation_candidates??0)} 行；提交前仍会复验，已成功商品不会再次复制。`}</p>
          <Button size="compact" disabled={busy||disabled||stale} onClick={()=>void act(confirm)}>确认{labels[confirm]}</Button>
          <Button size="compact" variant="ghost" onClick={()=>setConfirm(undefined)}>返回</Button>
        </div>}
        <label>商品状态 <select value={filter} onChange={e=>setFilter(e.target.value)}><option value="all">全部</option>{Object.entries(states).map(([key,value])=><option key={key} value={key}>{value}</option>)}</select></label>
        <ul>{detail.selections.filter(row=>filter==="all"||batchRowState(row)===filter).map(row=><li key={sourceKey(row)}>
          <strong>{row.item_id} · {row.site_id} · {states[batchRowState(row)]}</strong>
          <p>{row.reason_message??batchReasonLabel(row.reason_code)} {row.suggested_action}{row.continuation_eligible?" · 可评估续接":""}</p>
          {row.product_id&&batchRowState(row)==="completed"&&<Button size="compact" variant="ghost" disabled={disabled||stale} onClick={()=>onOpenProduct(row.product_id!)}>查看产品库</Button>}
        </li>)}</ul>
      </>}
    </div>:<>
      {items===undefined&&!error&&<p role="status">正在读取批次历史…</p>}
      {items?.length===0&&<p>暂无批次记录</p>}
      <ul>{items?.map(item=><li key={item.id}><Button size="compact" variant="ghost" disabled={busy} onClick={()=>void open(item.id)}>{item.created_at?new Date(item.created_at).toLocaleString():item.id}</Button><p>{batchSummary(item)}</p></li>)}</ul>
      {(cursor||error)&&<Button size="compact" variant="outline" disabled={busy} onClick={()=>void loadPage(error?failedCursor:cursor)}>{error?"重试本页":"加载更多"}</Button>}
    </>}
  </section>;
}
