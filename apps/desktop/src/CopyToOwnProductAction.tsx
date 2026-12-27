import { useRef, useState, useSyncExternalStore } from "react";
import { cancelCopyTask, getCopyTask, startCopyTask, StoreRequestError } from "./stores";
import { copyTaskPayload, copyTaskObservation, type CopyTaskSelection, type CopyTaskStatus } from "./copyTaskModel";
import { getCopyReceipt, getCopyWorkerReadiness } from "./copyReceipt";
import { Dialog } from "./uiInteractions";
import { authLifetime } from "./auth";
import type { CopyTaskStore } from "./copyTaskStore";

type Props = {
  taskStore: CopyTaskStore;
  selection: Omit<CopyTaskSelection,"request_id">;
  sourceTitle: string;
  storeLabel: string;
  disabled?: boolean;
  onOpenProduct: (id:string)=>void;
};
function stateLabel(state?: CopyTaskStatus["state"]) {
  switch(state) {
    case "queued": return "复制任务排队中";
    case "running": return "正在读取并导入商品";
    case "retry_wait": return "遇到临时问题，后台等待重试";
    case "needs_review": return "来源资料需要核实";
    case "completed": return "商品已独立保存到产品库";
    case "cancelled": return "复制任务已取消";
    case "failed": return "复制任务失败";
    default: return "复制请求结果待确认";
  }
}
function errorMessage(error: unknown) {
  if(error instanceof StoreRequestError && error.code==="copy_admission_unavailable")
    return "本次提交在创建任务前被拦截。请查看复制服务状态；已有请求仍可只读核实。";
  if (error instanceof Error && error.name === "TimeoutError")
    return "请求等待超时。服务器可能已接收任务，请用同一请求编号恢复，不要重新创建。";
  if (error instanceof TypeError || error instanceof Error && /Failed to fetch|无法连接/.test(error.message))
    return "网络中断，复制结果尚未确认。恢复操作会复用原请求编号。";
  return error instanceof Error ? error.message : "复制任务暂时无法确认";
}

export default function CopyToOwnProductAction({taskStore,selection,sourceTitle,storeLabel,disabled,onOpenProduct}:Props) {
  const snapshot=useSyncExternalStore(taskStore.subscribe,taskStore.getSnapshot,taskStore.getSnapshot);
  const entry=taskStore.getEntry(selection.store_id,selection.site_id,selection.logistic_type,selection.item_id);
  const task=entry?.last_status ?? (entry?.task_id?snapshot.statuses[entry.task_id]:undefined);
  const state=task?.state ?? entry?.state;
  const productId=task?.state==="completed"&&task.product_id?task.product_id:
    entry?.state==="completed"&&entry.product_id?entry.product_id:null;
  const stale=!!entry?.task_id&&snapshot.staleTaskIds.includes(entry.task_id);
  const [confirming,setConfirming]=useState(false);
  const [confirmAgain,setConfirmAgain]=useState<string|undefined>();
  const [resumeRequest,setResumeRequest]=useState<string>();
  const [checkedRequest,setCheckedRequest]=useState<string>();
  const [workerNotice,setWorkerNotice]=useState<{store:string;note:string}>();
  const [confirmCancel,setConfirmCancel]=useState(false);
  const [busy,setBusy]=useState(false);
  const busyRef=useRef(false);
  const focusFallbackRef=useRef<HTMLDivElement>(null);
  const [error,setError]=useState("");
  const [notice,setNotice]=useState("");
  const pending=!!entry&&(!entry.task_id||!state);
  const missingProduct=state==="completed"&&!productId;
  const active=state==="queued"||state==="running"||state==="retry_wait";
  const attention=state==="needs_review";
  const canStart=!entry||state==="cancelled"||state==="failed";
  const counts=task?copyTaskObservation(task).imageCounts:null;

  const canCopyAgain=state==="completed"&&!!productId&&!stale;

  async function submit(reuse?:typeof entry, againFrom?:string, intent:"new"|"lookup"|"continue"="new") {
    if(busyRef.current)return;
    let current=reuse;
    let createdNow=false;
    const lifetime=authLifetime();
    if(!current) {
      try {
        const created=taskStore.begin(selection,sourceTitle,againFrom);
        if(!created.persisted||!created.entry) {
          setError("无法在本机保存复制请求编号，已阻止提交以避免网络中断后重复导入。");
          return;
        }
        current=created.entry;
        createdNow=created.created;
      } catch(e) {
        setError(errorMessage(e));
        return;
      }
    }
    busyRef.current=true;setBusy(true);setError("");setNotice("");
    try {
      const {result,persisted}=await taskStore.requestStatus(current.request_id,()=>{
        lifetime.throwIfAborted();
        if(current!.task_id) return getCopyTask(current!.task_id,AbortSignal.any([lifetime,AbortSignal.timeout(8_000)]));
        // A restored key never POSTs simply because a read/poll/refresh was requested.
        if((intent==="continue" && resumeRequest===current!.request_id) || (intent==="new" && createdNow))
          return startCopyTask(copyTaskPayload(current!),AbortSignal.any([lifetime,AbortSignal.timeout(12_000)]));
        return getCopyReceipt(copyTaskPayload(current!),AbortSignal.any([lifetime,AbortSignal.timeout(8_000)]));
      });
      const latest=taskStore.getEntries().find(item=>item.request_id===current!.request_id);
      if(!persisted&&JSON.stringify(latest?.last_status)===JSON.stringify(result))
        setNotice("服务器已返回任务，但本机恢复记录未能写入。请勿关闭后依赖自动恢复。");
      else if(!persisted)
        setNotice("服务器已返回任务；已保留较新的任务状态，请以后台最新状态为准。");
      else if(result.state==="completed"&&result.product_id) setNotice("商品已独立保存到产品库，可以查看。");
      else if(result.state==="needs_review") setNotice("任务已暂停，等待核实；没有触发刊登。");
      else if(result.state==="failed") setNotice("复制任务失败。请先核对产品库，再决定是否重新复制。");
      else if(result.state==="cancelled") setNotice("复制任务已取消。");
      else if(result.state==="completed") setNotice("任务已完成，但产品编号缺失；请刷新产品库核实。");
      else setNotice("已提交后台复制任务，关闭客户端不会中断服务器任务。");
      setConfirming(false);
    } catch(e) {
      if(lifetime.aborted)return;
      // A missing receipt, denied readback or timeout cannot disprove a committed write.
      // Continuing is a separately confirmed write; never discard the durable key here.
      setConfirming(false);
      if(intent==="lookup"&&!current.task_id)setCheckedRequest(e instanceof StoreRequestError&&e.status===404?current.request_id:undefined);
      setError(errorMessage(e));
    } finally {setResumeRequest(undefined);busyRef.current=false;setBusy(false);}
  }

  async function checkWorker() {
    if(busyRef.current)return;
    const lifetime=authLifetime();busyRef.current=true;setBusy(true);setWorkerNotice(undefined);
    try{const note=await getCopyWorkerReadiness(selection.store_id,AbortSignal.any([lifetime,AbortSignal.timeout(8_000)]));if(!lifetime.aborted)setWorkerNotice({store:selection.store_id,note});}
    catch(e){if(!lifetime.aborted)setWorkerNotice({store:selection.store_id,note:errorMessage(e)});}
    finally{busyRef.current=false;setBusy(false);}
  }

  async function cancel() {
    if(!entry?.task_id||!active||busyRef.current)return;
    const lifetime=authLifetime();
    busyRef.current=true;setBusy(true);setError("");setNotice("");
    try {
      const {result,persisted}=await taskStore.requestStatus(entry.request_id,async()=>{
        lifetime.throwIfAborted();
        try {return await cancelCopyTask(entry.task_id!,AbortSignal.any([lifetime,AbortSignal.timeout(8_000)]));}
        catch(e) {
          if(e instanceof StoreRequestError&&e.status===409)
            return getCopyTask(entry.task_id!,AbortSignal.any([lifetime,AbortSignal.timeout(8_000)]));
          throw e;
        }
      });
      const latest=taskStore.getEntries().find(item=>item.request_id===entry.request_id);
      if(!persisted&&latest?.last_status?.updated_at===result.updated_at)
        setNotice("取消结果已返回，但本机恢复记录未能写入。");
      else if(!persisted)setNotice("已保留较新的任务状态，请以后台最新状态为准。");
      else setNotice(result.state==="cancelled"?"复制任务已取消。":"任务状态已变化，已重新读取服务器结果。");
      setConfirmCancel(false);
    } catch(e) {
      setError(errorMessage(e));
    } finally {busyRef.current=false;setBusy(false);}
  }

  const showStatus=!!entry&&(!!state||pending||!!entry.task_id);
  return <div className="copy-product-action" ref={focusFallbackRef} tabIndex={-1} role="group" aria-label="商品复制操作">
    {canStart&&<button type="button" className="copy-product-button" disabled={disabled||busy}
      onClick={()=>{setError("");setNotice("");setConfirmAgain(undefined);setConfirming(true);}}>
      {state==="cancelled"||state==="failed"?"重新复制":"复制到产品库"}
    </button>}
    {canCopyAgain&&entry&&<button type="button" className="copy-product-button" disabled={disabled||busy}
      onClick={()=>{setError("");setNotice("");setConfirmAgain(entry.request_id);setConfirming(true);}}>再次复制</button>}
    {confirming&&<Dialog open={confirming} title={confirmAgain?"确认创建新副本":"确认复制商品"} closeDisabled={busy} returnFocusFallbackRef={focusFallbackRef} onRequestClose={()=>setConfirming(false)}
      onUnavailable={()=>{setConfirming(false);setError("无法打开确认窗口，未提交复制请求");}}
      onCloseFailure={()=>setError("确认窗口无法关闭，请重试")}>
      <div className="copy-product-confirm">
      <p>将从 <strong>{storeLabel}</strong> · {selection.site_id} / {selection.logistic_type} 读取 <strong>{sourceTitle||selection.item_id}</strong>，导入为独立商品。来源后续变化不会同步到副本，也不会自动刊登。<small className="copy-product-source-id">来源刊登 ID：{selection.item_id}</small></p>
      {confirmAgain&&<p>将新建独立商品，不会覆盖已入库的副本，也不会重新刊登。</p>}
      <div><button type="button" className="copy-product-confirm-primary" disabled={disabled||busy}
        onClick={()=>void submit(confirmAgain?undefined:entry&&entry.state!=="cancelled"&&entry.state!=="failed"?entry:undefined,confirmAgain)}>{busy?"正在提交…":confirmAgain?"创建新副本":"确认复制"}</button>
        <button type="button" className="copy-product-cancel" disabled={busy} onClick={()=>setConfirming(false)}>取消</button></div>
      {error&&<p role="alert">{error}</p>}
    </div></Dialog>}
    {showStatus&&<div className={"copy-product-status"+(attention?" is-attention":"")+(stale?" is-stale":"")} role="group" aria-label="复制任务状态">
      <strong role="status" aria-live="polite">{stale?(state==="completed"?(productId?"图片处理状态待刷新":"入库结果待核实"):"任务状态待刷新"):state==="completed"&&!productId?"入库结果待核实":stateLabel(state)}</strong>
      {counts&&<span>图片 {counts.ready}/{counts.total} 已就绪 · 待处理 {counts.pending} · 失败 {counts.failed} · 来源缺失 {counts.unresolved}{task?.missing_image_groups==null?" · 主图完整性待核实":task.missing_image_groups>0?" · "+task.missing_image_groups+" 组缺少主图":""}</span>}
      {!counts&&active&&!productId&&<span>商品资料尚未入库，图片槽位统计将在入库后显示。</span>}
      {!counts&&state==="completed"&&productId&&<span>图片槽位统计暂不可用，等待重新读取。</span>}
      {attention&&<span>{task?.error_code==="authorization_changed"?"来源店铺授权已变化，请检查店铺连接。":
        task?.error_code==="retry_exhausted"?"自动重试已达到上限，任务已暂停。":
        task?.error_code==="source_review"?"来源商品资料不足，任务已暂停等待核实。":
        "任务已暂停，当前没有可安全继续的操作。"} </span>}
      {state==="failed"&&<span>{task?.error_code==="retry_exhausted"?"自动重试已达到上限。":
        "复制任务未完成。请先核对产品库，确认没有入库结果后再重新复制。"}</span>}
      {pending&&<span>请求结果未确认。先核实原请求：此操作只读，不会创建或重新提交任务。</span>}
      {stale&&<span>显示上次确认状态，等待后台重新读取。</span>}
      {missingProduct&&<span>原入库商品已不存在或待核实；可重新读取任务，不会创建新副本。</span>}
      {active&&entry?.task_id&&!confirmCancel&&<button type="button" className="copy-product-cancel" disabled={busy}
        onClick={()=>setConfirmCancel(true)}>取消任务</button>}
      {confirmCancel&&active&&<div className="copy-product-confirm-inline"><span>确认取消？已完成的入库不会回滚。</span>
        <button type="button" className="copy-product-confirm-primary" disabled={busy} onClick={()=>void cancel()}>{busy?"处理中…":"确认取消"}</button>
        <button type="button" className="copy-product-cancel" disabled={busy} onClick={()=>setConfirmCancel(false)}>保留任务</button></div>}
      {productId&&<button type="button" className="copy-product-open" onClick={()=>onOpenProduct(productId)}>查看产品库 <span aria-hidden="true">→</span></button>}
      {(pending||missingProduct)&&<button type="button" className="copy-product-open" disabled={disabled||busy}
        onClick={()=>void submit(entry,undefined,"lookup")}>{busy?"正在确认…":missingProduct?"刷新任务":"核实原请求（只读）"}</button>}
      {pending&&!entry?.task_id&&checkedRequest===entry?.request_id&&entry&&<button type="button" className="copy-product-cancel" disabled={disabled||busy}
        onClick={()=>setResumeRequest(entry.request_id)}>继续提交原请求…</button>}
      {resumeRequest&&entry&&!entry.task_id&&resumeRequest===entry.request_id&&<Dialog open title="确认继续提交原请求" closeDisabled={busy} returnFocusFallbackRef={focusFallbackRef}
        onRequestClose={()=>setResumeRequest(undefined)} onUnavailable={()=>{setResumeRequest(undefined);setError("无法打开确认窗口，未提交请求");}} onCloseFailure={()=>setError("确认窗口无法关闭，请重试")}>
        <p>如果原请求还没有任务，这一步会创建第一份复制任务。仍使用同一请求编号，不会另建第二份副本。</p>
        <button type="button" className="copy-product-confirm-primary" disabled={disabled||busy} onClick={()=>void submit(entry,undefined,"continue")}>确认继续提交</button>
        <button type="button" className="copy-product-cancel" disabled={busy} onClick={()=>setResumeRequest(undefined)}>取消</button>
      </Dialog>}
      {notice&&<span>{notice}</span>}
    </div>}
    {error&&<p className="copy-product-error" role="alert">{error}</p>}
    {(canStart||pending||active)&&<button type="button" className="copy-product-cancel" disabled={busy||disabled} onClick={()=>void checkWorker()}>查看复制服务状态</button>}
    {workerNotice?.store===selection.store_id&&<span role="status">{workerNotice.note}</span>}
    {disabled&&<p className="copy-product-hint">请先完成当前编辑或等待商品列表读取结束。</p>}
  </div>;
}
