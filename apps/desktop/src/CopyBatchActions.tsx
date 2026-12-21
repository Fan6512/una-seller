import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { authLifetime } from "./auth";
import { batchActive, batchReasonLabel, batchRowState, batchSummary, sourceKey, type CopyBatchEntry, type CopySource, type CopyTaskStore } from "./copyTaskStore";
import { CopyBatchError, getCopyBatchCapabilities, requestCopyBatch, startCopyTask, type CopyBatchCapabilities } from "./stores";
import { Button, Checkbox } from "./ui";
import { Dialog } from "./uiInteractions";
import CopyToOwnProductAction from "./CopyToOwnProductAction";

export function BatchCheckbox({store,source,disabled}:{store:CopyTaskStore;source:CopySource;disabled?:boolean}) {
  const {selected,batch,batchError}=useSyncExternalStore(store.subscribe,store.getSnapshot);
  const key=sourceKey(source);
  const checked=selected.some(row=>sourceKey(row)===key);
  return <Checkbox label="选择复制" aria-label={"选择复制 "+source.item_id} checked={checked}
    disabled={disabled||!!batchError||!!batch&&batchActive(batch)||!checked&&selected.length>=100}
    onChange={()=>store.selectSources(checked?selected.filter(row=>sourceKey(row)!==key):[...selected,source])}/>;
}

export default function CopyBatchActions({store,disabled,openProduct,storeLabel}:{
  store:CopyTaskStore;disabled:boolean;openProduct:(id:string)=>void;storeLabel:(id:string)=>string;
}) {
  const {selected,batch,batchError}=useSyncExternalStore(store.subscribe,store.getSnapshot);
  const [confirm,setConfirm]=useState<"submit"|"reset">();
  const [disabledRequest,setDisabledRequest]=useState<string>();
  const [busy,setBusy]=useState(false);
  const [error,setError]=useState("");
  const [cap,setCap]=useState<CopyBatchCapabilities>();
  useEffect(()=>{
    if(selected.length<2)return;
    const ctl=new AbortController();
    const refresh=()=>{void getCopyBatchCapabilities(AbortSignal.any([ctl.signal,authLifetime(),AbortSignal.timeout(8000)]))
      .then(value=>{if(!ctl.signal.aborted)setCap(value);},()=>{if(!ctl.signal.aborted)setCap(undefined);});};
    refresh();
    return()=>ctl.abort();
  },[store,selected.length]);
  const focus=useRef<HTMLDivElement>(null);
  const result=batch?.result;
  const active=!!batch&&batchActive(batch);

  const label=(row:CopySource)=>[storeLabel(row.store_id),row.site_id,row.logistic_type,row.item_id].join(" · ");

  async function run(operation:"submit"|"recover") {
    if(busy||disabled)return;
    const lifetime=authLifetime();
    const signal=AbortSignal.any([lifetime,AbortSignal.timeout(12_000)]);
    setError("");setDisabledRequest(undefined);setBusy(true);
    let current:CopyBatchEntry|undefined;
    try {
      if(operation==="submit") {
        const capability=await getCopyBatchCapabilities(signal);
        if(!capability.admit||!selected.every(row=>capability.store_ids.includes(row.store_id))) {
          setError("当前暂不受理批量复制或所选店铺不可用。");return;
        }
      }
      current=operation==="submit"?store.beginBatch():batch;
      if(!current)return;
      if(operation==="recover"&&!current.id) {
        // An unconfirmed replay is a POST, not necessarily a readback.
        // Legacy isolated execution is not a desktop admission path.
        const capability=await getCopyBatchCapabilities(signal);
        if(capability.reason_code==="copy_batch_legacy_isolated") {
          setError("旧批量接口仅供隔离测试，请核实原请求后使用正式受控模式。");return;
        }
        if(capability.history!==true&&capability.reason_code!=="copy_batch_api_disabled")
          throw new Error("批次能力待确认");
      }
      try {
        await store.requestBatch(current.request_id,entry=>requestCopyBatch(entry,signal));
      } catch(e) {
        if(lifetime.aborted)return;
        if(e instanceof CopyBatchError&&!current.id) {
          if((operation==="recover"&&((e.status===503&&e.code==="copy_batch_api_disabled")||
              (e.status===400&&e.code==="invalid_copy_batch")))||
            (e.status===409&&e.code==="request_id_payload_conflict"))
            setDisabledRequest(current.request_id);
          const sole=e.selection;
          if(e.status===400&&e.code==="batch_selection_too_small"&&sole&&
            current.selections.every(row=>sourceKey(row)===sourceKey(sole))) {
            // Hand off only after the single request key is durable. Never allocate a second key on recovery.
            const {entry,created}=store.begin(sole,sole.item_id,undefined,current.request_id);
            if(!entry)throw new Error("无法保存单件复制请求");
            store.rejectBatch(current.request_id);
            store.selectSources([sole]);
            if(created)await store.requestStatus(entry.request_id,()=>startCopyTask(entry,signal));
            return;
          }
          if((operation==="submit"&&["copy_batch_api_disabled","invalid_copy_batch"].includes(e.code))||
            (e.status===422&&e.code==="batch_anchor_unavailable"))
            store.rejectBatch(current.request_id);
        }
        throw e;
      }
    } catch(e) {
      if(e instanceof CopyBatchError)setError(e.message);
      else if(current)setError("结果待确认，请恢复原请求，勿重新复制。");
      else setError(e instanceof Error&&!(e instanceof DOMException)?e.message:"无法保存本机请求，未提交批量复制。");
    } finally {setBusy(false);setConfirm(undefined);}
  }

  return <div className="copy-batch" ref={focus} tabIndex={-1}>
    <div className="copy-product-status">
      {(batchError||batch&&!batch.id&&batch.request_id===disabledRequest)&&
        <Button size="compact" variant="outline" disabled={disabled||busy} onClick={()=>setConfirm("reset")}>
          {batchError?"重置本机批次记录":"退出待确认批次"}</Button>}
      {!batchError&&!active&&!selected.length&&<span>在刊登视图中勾选商品，可跨页、跨站点选择，最多 100 条。</span>}
      {!!selected.length&&<>
        <strong role="status">已选 {selected.length}/100</strong>
        {selected.length===1?<CopyToOwnProductAction key={sourceKey(selected[0])} taskStore={store}
          selection={selected[0]} sourceTitle={selected[0].item_id} storeLabel={storeLabel(selected[0].store_id)}
          disabled={disabled||busy} onOpenProduct={openProduct}/>:
          <Button size="compact" disabled={disabled||busy||active||!cap?.admit||!selected.every(row=>cap.store_ids.includes(row.store_id))} onClick={()=>setConfirm("submit")}>复制到产品库</Button>}
        {selected.length>1&&(!cap?.admit||!selected.every(row=>cap.store_ids.includes(row.store_id)))&&<span>批量受理暂不可用，请核对授权或稍后重新选择。</span>}
        <Button size="compact" variant="ghost" disabled={busy} onClick={()=>{store.selectSources([]);setError("");}}>清空选择</Button>
      </>}
      {batch&&<>
        <strong role="status">{busy?"正在确认批量复制…":batch.stale?"批量复制结果待刷新":result?batchSummary(result):batch.id?"正在读取批次…":"批量复制请求待确认"}</strong>
        {active&&(!batch.id||batch.stale)&&<Button size="compact" disabled={disabled||busy}
          onClick={()=>void run("recover")}>{batch.id?"刷新批次":"恢复原请求"}</Button>}
        {batch.id&&result&&<span>暂停、继续、取消及安全续接请在顶部后台任务的批次历史中操作。</span>}
      </>}
    </div>
    {(batchError||error)&&<p role="alert">{error||batchError}</p>}
    {!!selected.length&&<details>
      <summary>查看或移除已选刊登</summary>
      <ul className="copy-batch-sources">{selected.map(row=><li key={sourceKey(row)}>{label(row)}
        <Button size="compact" variant="ghost" disabled={disabled||busy}
          onClick={()=>store.selectSources(selected.filter(item=>sourceKey(item)!==sourceKey(row)))}>移除 {row.item_id}</Button>
      </li>)}</ul>
    </details>}
    {result&&<details>
      <summary>查看最近批次 · 入库后仍需核对图片和刊登资料</summary>
      <ul>{result.selections.map(row=>{
        const state=batchRowState(row);
        const reason=batchReasonLabel(row.reason_code);
        return <li key={sourceKey(row)}>{label(row)} · {{completed:"成功",active:"进行中",needs_review:"待核实",rejected:"失败",cancelled:"已取消"}[state]}
          {reason&&<span> · {reason}</span>}
          {state==="completed"&&(row.product_id?<Button size="compact" variant="ghost" disabled={busy}
            onClick={()=>openProduct(row.product_id!)}>查看产品库</Button>:" · 商品已删除或编号待核实")}
        </li>;
      })}</ul>
    </details>}
    {confirm&&<Dialog open title={confirm==="reset"?"确认清除本机批次记录":"确认批量复制"} closeDisabled={busy}
      returnFocusFallbackRef={focus} onRequestClose={()=>setConfirm(undefined)}
      onUnavailable={()=>{setConfirm(undefined);setError("无法打开确认窗口，未提交请求");}}
      onCloseFailure={()=>setError("确认窗口无法关闭，请重试")}>
      {confirm==="reset"?<>
        <p>原请求可能已入库或仍在执行。请先核实产品库，跨批重复复制会新建副本。清除后无法在本机恢复原请求，不会取消服务端任务。</p>
        {batch&&<p>原请求编号 {batch.request_id}</p>}
        <Button disabled={disabled||busy} onClick={()=>{
          try {
            store.resetLocalBatch(batch?.request_id);
            setError("");setDisabledRequest(undefined);
          } catch {setError("无法清除记录，请检查本机存储并重新打开核实。");}
          setConfirm(undefined);
        }}>已核实产品库，清除本机记录</Button>
      </>:<>
      {confirm==="submit"?<>
        <p>将按 {selected.length} 条刊登创建独立商品。同批按来源去重，跨批不去重，重复复制会新建副本。不会自动刊登。</p>
        <ul className="copy-batch-sources">{selected.map(row=><li key={sourceKey(row)}>{label(row)}</li>)}</ul>
      </>:<p>仅取消未完成的复制，已入库的商品将保留。</p>}
      <Button disabled={disabled||busy} onClick={()=>void run(confirm)}>{"确认复制"}</Button>
      </>}
    </Dialog>}
  </div>;
}
