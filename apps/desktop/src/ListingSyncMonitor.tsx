import { useEffect } from "react";
import { cachedStores, copyBatchEnabled, requestCopyBatch, getCopyBatchHistory, getCopyBatchCapabilities, listingAccessDenied, getCopyTask, listingErrorMessage, storeRequest, watchStoreList, type ListingSyncTask, type StoreConnection } from "./stores";
import { storeDisplayName } from "./storeDisplayName";
import { copyAttentionKey, copyImageNeedsAttention, copyTaskActive, copyTaskObservation, type CopyTaskStatus } from "./copyTaskModel";
import { batchActive, batchSummary, validBatchSummary, type CopyBatchStatus, type CopyTaskStore } from "./copyTaskStore";
import { listingSyncAggregateProgress, listingSyncCountLabel, listingSyncGroupTitle } from "./listingSyncProgress";
import { useOperationFeedback } from "./operationFeedbackContext";
import { createRunNoticePersistence, createRunNoticeTracker, writeRunNoticeState, type BackgroundTaskStore, type BackgroundTaskSnapshot, type RunObservation, type RunNoticeState } from "./backgroundTaskStore";

const STORAGE_PREFIX = "una-seller:listing-sync:";
function storageKey(accountId:string) { return STORAGE_PREFIX+"evidence-v2:"+encodeURIComponent(accountId); }
function readState(accountId:string):Partial<RunNoticeState> {
  const strings=(value:unknown):string[]=>Array.isArray(value)?[...new Set(value.filter((x):x is string=>typeof x==="string"&&x.length>0))]:[];
  try {
    const raw=window.localStorage.getItem(storageKey(accountId));
    if(raw===null) {
      // Previous release saved only IDs, not membership. Never infer success
      // from them without the current authoritative run scope count.
      const suffix=":"+encodeURIComponent(accountId);
      const read=(name:string)=>strings(JSON.parse(window.localStorage.getItem(STORAGE_PREFIX+name+suffix)??"[]"));
      return {active:read("previous-active"),terminal:read("seen-terminal"),attention:read("seen-attention")};
    }
    const value=JSON.parse(raw) as Partial<RunNoticeState>;
    const active=strings(value.active),activeSet=new Set(active);
    const members:[string,string[]][]=[];
    if(Array.isArray(value.members)) for(const pair of value.members) {
      if(!Array.isArray(pair)||!activeSet.has(pair[0]))continue;
      const ids=strings(pair[1]);
      if(ids.length>=1&&ids.length<=32)members.push([pair[0],ids]);
    }
    const missingSince:[string,number][]=[];
    if(Array.isArray(value.missingSince)) for(const pair of value.missingSince) {
      if(Array.isArray(pair)&&activeSet.has(pair[0])&&Number.isFinite(pair[1])&&pair[1]>=0)
        missingSince.push([pair[0],Math.min(pair[1],Date.now())]);
    }
    return {active,terminal:strings(value.terminal),attention:strings(value.attention),members,missingSince};
  }catch{return {};}
}
function writeState(accountId:string,serialized:string):boolean {
  const suffix=":"+encodeURIComponent(accountId);
  const legacyKeys=["previous-active","seen-terminal","seen-attention"]
    .map(key=>STORAGE_PREFIX+key+suffix);
  // In-memory evidence remains available when the primary storage write fails.
  try {
    return writeRunNoticeState(window.localStorage,storageKey(accountId),serialized,legacyKeys);
  } catch {
    return false;
  }
}
function copyStateLabel(task:CopyTaskStatus) {
  return ({queued:"排队中",running:"读取商品资料",retry_wait:"等待自动重试",needs_review:"等待核实",completed:"已入库",cancelled:"已取消",failed:"失败"})[task.state];
}
function copyErrorLabel(code:string) {
  const labels:Record<string,string>={source_review:"来源商品资料无法可靠读取",persistence_review:"商品入库结果需要核实",
    authorization_changed:"来源店铺授权已变化",retry_exhausted:"自动重试已达到上限"};
  return labels[code]??"复制任务需要关注";
}
function validTask(value:unknown):value is ListingSyncTask {
  if(!value||typeof value!=="object")return false;
  const task=value as ListingSyncTask;
  return typeof task.id==="string"&&task.id.length>0&&
    (task.run_id===undefined||typeof task.run_id==="string")&&
    ["queued","running","retry_wait","needs_review","completed","failed"].includes(task.state)&&
    typeof task.scan_complete==="boolean"&&
    (task.total===null||Number.isSafeInteger(task.total)&&task.total>=0)&&
    [task.discovered,task.processed,task.saved,task.partial,task.skipped].every(n=>Number.isSafeInteger(n)&&n>=0);
}
function expectedMembers(group:ListingSyncTask[]):number|null {
  if(!group[0]?.run_id)return group.length===1?1:null;
  const count=group[0].run_total_scopes;
  return typeof count==="number"&&Number.isSafeInteger(count)&&count>=1&&count<=32&&
    group.every(task=>task.run_total_scopes===count)?count:null;
}

const reviewReasons: Record<string, string> = {
  detail_field_format: "商品详情字段格式异常",
  detail_payload_unreadable: "商品详情无法解析，归属待核实",
  detail_identity_mismatch: "商品归属与店铺授权不一致",
  listing_scan_incomplete: "平台报告的商品总数尚未全部发现，已暂停以防漏同步",
  listing_scan_restart_limit: "扫描游标多次过期，已暂停自动同步，可重新扫描",
  listing_scan_cursor_rejected: "平台拒绝了扫描游标，可重新开始扫描",
};

function tracked(task: ListingSyncTask) {
  return task.state === "queued" || task.state === "running" ||
    task.state === "retry_wait" || task.state === "needs_review";
}

function pendingReviewCount(task: ListingSyncTask) {
  return task.needs_review ?? (task.state === "needs_review" ? 1 : 0);
}



function taskCounts(task: ListingSyncTask) {
  const parts = ["保存 " + task.saved];
  if (task.skipped > 0) parts.push("跳过 " + task.skipped);
  if (task.partial > 0) parts.push("部分响应 " + task.partial);
  const review = pendingReviewCount(task);
  if (review > 0) parts.push("待核实 " + review);
  return parts.join(" · ");
}

function taskDescription(task:ListingSyncTask) {
  const parts=[listingSyncCountLabel(listingSyncAggregateProgress([task])),taskCounts(task)];
  if(task.state==="needs_review") {
    const reason=task.review?.reason;
    parts.push(reason?(reviewReasons[reason]??reason):listingErrorMessage(task.error_code));
  } else if(task.state==="failed"||task.state==="retry_wait") {
    if(task.error_code)parts.push(listingErrorMessage(task.error_code));
  }
  return parts.filter(Boolean).join(" · ");
}

function terminalResult(tasks: ListingSyncTask[], storeNames?: Record<string, string>) {
  const failed = tasks.find(task => task.state === "failed");
  const review = tasks.find(task => task.state === "needs_review");
  const partial = tasks.some(task => task.skipped > 0 || task.partial > 0);
  if (failed) {
    return { kind: "error" as const, title: "商品后台同步失败", description: taskLabel(failed, storeNames) + " · " + listingErrorMessage(failed.error_code) };
  }
  if (review) {
    const reason = review.review?.reason
      ? (reviewReasons[review.review.reason] ?? review.review.reason)
      : listingErrorMessage(review.error_code);
    const counts = taskCounts(review);
    return {
      kind: "warning" as const,
      title: "商品同步暂停，等待人工核实",
      description: taskLabel(review, storeNames) + " · " + reason + " · " + counts,
    };
  }
  const total = tasks.reduce((sum, task) => sum + task.discovered, 0);
  const saved = tasks.reduce((sum, task) => sum + task.saved, 0);
  const skipped = tasks.reduce((sum, task) => sum + task.skipped, 0);
  const partialCount = tasks.reduce((sum, task) => sum + task.partial, 0);
  const counts = ["共 " + total + " 件", "保存 " + saved];
  if (skipped > 0) counts.push("跳过 " + skipped);
  if (partialCount > 0) counts.push("部分响应 " + partialCount);
  return {
    kind: partial ? "warning" as const : "success" as const,
    title: partial ? "商品同步完成，部分商品需注意" : "商品同步完成",
    description: counts.join(" · "),
  };
}

function taskLabel(task: ListingSyncTask, storeNames?: Record<string, string>) {
  const store = (task.store_id && storeNames?.[task.store_id]) || task.store_nickname || (task.store_id ? "店铺 " + task.store_id.slice(0, 8) : "店铺");
  const scope = [task.site_id, task.logistic_type].filter(Boolean).join("/");
  return store + (scope ? " · " + scope : "");
}

function listingGroupLabel(group: ListingSyncTask[], storeNames: Record<string, string>) {
  const first = group[0]!;
  const store = (first.store_id && storeNames[first.store_id]) || first.store_nickname || "店铺";
  return group.length === 1 ? taskLabel(first, storeNames) : store + " · 全站点";
}

function listingAttentionDescription(group: ListingSyncTask[], storeNames: Record<string, string>) {
  return group.filter(task => task.state === "failed" || task.state === "needs_review")
    .map(task => taskLabel(task, storeNames)+" · "+describeScope(task)).join("；");
}

function scopeStatus(task: ListingSyncTask) {
  return {queued:"排队中",running:"运行中",retry_wait:"等待重试",needs_review:"待核实",completed:"已完成",failed:"失败"}[task.state];
}
function describeScope(task: ListingSyncTask) {
  return taskDescription(task);
}

// Existing single poll is the only producer. Ding receives finite notices;
// the toolbar owns the long-running progress snapshot.
export default function ListingSyncMonitor({accountId, taskStore, copyTaskStore}: {accountId:string;taskStore:BackgroundTaskStore;copyTaskStore?:CopyTaskStore}) {
  const feedback = useOperationFeedback();
  useEffect(() => {
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let controller: AbortController | undefined;
    const tracker = createRunNoticeTracker(readState(accountId));
    let copyPollAfter="";
    let historyCapabilityKnown=false, historyDisabledUntil=0;
    const activeBatch=(item:CopyBatchStatus)=>item.state==="resolving"||item.state==="copying";
    // The existing monitor is the sole producer. Discover active summaries
    // from the authenticated server, including batches with no local key.
    const recoverBatches=async(signal:AbortSignal,incomplete:string[],deny:(requestId:string)=>void):Promise<boolean>=>{
      if(!copyBatchEnabled||!copyTaskStore)return true;
      const previous=copyTaskStore.getRecoveredBatches();
      const next=new Map<string,CopyBatchStatus>();
      const seenCursors=new Set<string>();
      const seenRequests=new Set<string>();
      const unavailable=()=>{
        for(const item of previous.values())incomplete.push("copy-batch:"+item.request_id);
        const local=copyTaskStore.getSnapshot().batch;
        if(local?.id)incomplete.push("copy-batch:"+local.request_id);
        // A tracker-only ID after restart is not a confirmed snapshot.
        // Explicitly disabled history must not synthesize stale placeholders.
        const known=new Set([...previous.values()].map(item=>"copy-batch:"+item.request_id));
        if(local)known.add("copy-batch:"+local.request_id);
        for(const id of tracker.keys().active)if(id.startsWith("copy-batch:")&&!known.has(id))tracker.forget(id);
        return !previous.size&&!local?.id;
      };
      try {
        if(historyDisabledUntil>Date.now())return unavailable();
        if(!historyCapabilityKnown||historyDisabledUntil!==0) {
          const caps=await getCopyBatchCapabilities(signal);
          if(stopped)return false;
          signal.throwIfAborted();
          if(caps.history!==true) {
            if(caps.history===false&&(caps.reason_code==="copy_batch_api_disabled"||caps.reason_code==="copy_batch_legacy_isolated")) {
              historyDisabledUntil=Date.now()+30_000;
              return unavailable();
            }
            throw new Error("copy batch history capability temporarily unavailable");
          }
          historyCapabilityKnown=true;
          historyDisabledUntil=0;
        }
        let cursor="";
        do {
          const page=await getCopyBatchHistory(signal,cursor,"",true);
          if(stopped)return false;
          signal.throwIfAborted();
          if(!Array.isArray(page.items))throw new Error("invalid active batches");
          for(const item of page.items) {
            if(!validBatchSummary(item)||!activeBatch(item)||next.has(item.id)||seenRequests.has(item.request_id))
              throw new Error("invalid active batch summary");
            next.set(item.id,item);seenRequests.add(item.request_id);
          }
          cursor=page.next_cursor??"";
          if(cursor&&seenCursors.has(cursor))throw new Error("repeated active cursor");
          seenCursors.add(cursor);
        } while(cursor);
      } catch(e) {
        if(stopped)return false;
        historyCapabilityKnown=false;
        if(listingAccessDenied(e)) {
          for(const item of previous.values())deny(item.request_id);
          const local=copyTaskStore.getSnapshot().batch;
          if(local)deny(local.request_id);
          copyTaskStore.setRecoveredBatches(new Map());
        } else {
          for(const item of previous.values())incomplete.push("copy-batch:"+item.request_id);
        }
        return false;
      }
      // A missing active row is not proof of completion. Look up the same
      // request only on disappearance, never issue a new POST or read all history.
      for(const old of previous.values()) {
        if(!activeBatch(old)||next.has(old.id))continue;
        const id="copy-batch:"+old.request_id;
        try {
          const page=await getCopyBatchHistory(signal,"",old.request_id);
          if(stopped)return false;
          signal.throwIfAborted();
          if(!Array.isArray(page.items)||page.items.length>1)throw new Error("invalid batch lookup");
          const item=page.items[0];
          if(!item){deny(old.request_id);continue;}
          if(!validBatchSummary(item)||item.id!==old.id||item.request_id!==old.request_id)throw new Error("invalid batch identity");
          next.set(item.id,item);
        } catch(e) {
          if(stopped)return false;
          if(listingAccessDenied(e))deny(old.request_id);
          else {next.set(old.id,old);incomplete.push(id);}
        }
      }
      if(!stopped)copyTaskStore.setRecoveredBatches(next);
      return !signal.aborted;
    };
    const persistNoticeState = createRunNoticePersistence(serialized => writeState(accountId, serialized));
    let lastListingItems: ListingSyncTask[] = [];
    let storeNames: Record<string, string> = Object.fromEntries(
      (cachedStores() ?? []).map(store => [store.id, storeDisplayName(store)]));
    // Keep the identity sources for the displayed (including stale) snapshot.
    // Renaming a store must never restart a poll or reconcile task evidence.
    const labelSources = new Map<string, ListingSyncTask[]>();
    const relabel = () => taskStore.relabel(task => {
      const group = labelSources.get(task.id);
      if (!group?.length) return task;
      const byId = new Map(group.map(source => [source.id, source]));
      return {...task, title: listingGroupLabel(group, storeNames) + " · 商品同步",
        scopes: task.scopes.map(scope => {
          const source = byId.get(scope.id);
          return source ? {...scope, label: taskLabel(source, storeNames)} : scope;
        })};
    });
    const relabelNotices = () => {
      const state = tracker.keys();
      for (const [id, group] of labelSources) {
        if (!state.active.includes(id)) continue;
        const attention = group.some(task => task.state === "failed" || task.state === "needs_review");
        if (state.attention.includes(id)) {
          // A prior attention notice remains historical once the condition clears.
          if (attention) feedback.relabelNotice({scope:"listing-sync",key:id},
            "商品同步需要关注",listingAttentionDescription(group,storeNames));
        } else {
          feedback.relabelNotice({scope:"listing-sync",key:id},
            "商品后台同步已开始",listingGroupLabel(group,storeNames));
        }
      }
    };
    taskStore.clear();
    const syncStoreNames = (items: StoreConnection[]) => {
      storeNames = Object.fromEntries(items.map(store => [store.id, storeDisplayName(store)]));
      relabel();
      relabelNotices();
    };
    const unsubscribe = watchStoreList(syncStoreNames);
    const current = cachedStores();
    if (current) syncStoreNames(current);
    const poll = async () => {
      controller = new AbortController();
      try {
        // Copy recovery is independent of the legacy listing-sync feed. A
        // temporary failure in one endpoint must not starve the other.
        const copyEntries=(copyTaskStore?.activeEntries()??[]).sort((a,b)=>a.request_id.localeCompare(b.request_id));
        const nextIndex=copyEntries.findIndex(entry=>entry.request_id.localeCompare(copyPollAfter)>0);
        const start=nextIndex<0?0:nextIndex;
        const copyBatch=Array.from({length:Math.min(4,copyEntries.length)},(_,i)=>copyEntries[(start+i)%copyEntries.length]!);
        if(copyBatch.length)copyPollAfter=copyBatch[copyBatch.length-1]!.request_id;
        const copyIncomplete:string[]=[];
        const deniedBatches=new Set<string>();
        const denyBatch=(requestId:string)=>{
          if(stopped||deniedBatches.has(requestId))return;
          deniedBatches.add(requestId);
          // Fence the local replay as soon as a denial is observed, before
          // waiting for other independent reads to finish.
          copyTaskStore?.invalidateBatchAccess(requestId);
        };
        const batch=copyBatchEnabled?copyTaskStore?.getSnapshot().batch:undefined;
        const batchPoll=batch?.id&&batchActive(batch)?copyTaskStore?.requestBatch(batch.request_id,
          entry=>requestCopyBatch(entry,AbortSignal.any([controller!.signal,AbortSignal.timeout(8_000)])))
          .catch(e=>{
            if(listingAccessDenied(e))denyBatch(batch.request_id);
            else copyIncomplete.push("copy-batch:"+batch.request_id);
          }):undefined;
        const discoveryPoll=recoverBatches(AbortSignal.any([controller.signal,AbortSignal.timeout(8_000)]),copyIncomplete,denyBatch);
        const copyPoll=Promise.all(copyBatch.map(async entry=>{
          try {
            await copyTaskStore?.requestStatus(entry.request_id,()=>getCopyTask(entry.task_id!,
              AbortSignal.any([controller!.signal,AbortSignal.timeout(8_000)])));
          } catch {
            if(!stopped&&!controller?.signal.aborted) {
              copyTaskStore?.markStale(entry.task_id!);
              copyIncomplete.push((entry.state==="completed"?"copy-images:":"copy:")+entry.task_id);
            }
          }
        }));
        if(stopped)return;
        let listingFailed=false;
        try {
          const response = await storeRequest<{ items: ListingSyncTask[] }>(
            "/api/v1/stores/listing-sync-tasks", "GET",
            AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)]),
          );
          if(!Array.isArray(response.items)||!response.items.every(validTask)||
             new Set(response.items.map(task=>task.id)).size!==response.items.length)
            throw new Error("invalid listing task snapshot");
          lastListingItems=response.items;
        } catch {
          if(stopped||controller?.signal.aborted)return;
          listingFailed=true;
        }
        await copyPoll;
        await batchPoll;
        const discoveryOK=await discoveryPoll;
        if (stopped) return;
        // Explicit invisibility wins over concurrent reads and stale local
        // snapshots. Never retain a denied ID through the incomplete path.
        if(deniedBatches.size&&copyTaskStore) {
          const recovered=new Map(copyTaskStore.getRecoveredBatches());
          for(const [id,item] of recovered)if(deniedBatches.has(item.request_id))recovered.delete(id);
          copyTaskStore.setRecoveredBatches(recovered);
          for(const requestId of deniedBatches) {
            tracker.forget("copy-batch:"+requestId);
          }
        }
        const groups = new Map<string, ListingSyncTask[]>();
        for (const task of lastListingItems) {
          const key = task.run_id || "task:" + task.id;
          const group = groups.get(key) ?? [];
          group.push(task); groups.set(key, group);
        }
        const observations: RunObservation[] = [];
        const islandTasks: BackgroundTaskSnapshot[] = [];
        for (const [id, group] of groups) {
          const active = group.some(tracked);
          const attention = group.some(task => task.state === "failed" || task.state === "needs_review");
          const running = group.some(task => task.state === "running");
          const label = listingGroupLabel(group, storeNames);
          const reason = listingAttentionDescription(group,storeNames);
          observations.push({id,members:group.map(task=>task.id),expectedMembers:expectedMembers(group),active,attention,label,
            attentionDescription:reason,terminal:terminalResult(group, storeNames)});
          if (!active) continue;
          const aggregate = listingSyncAggregateProgress(group);
          const completed = group.filter(task => task.state === "completed").length;
          const failed = group.filter(task => task.state === "failed").length;
          const review = group.reduce((sum,task)=>sum+pendingReviewCount(task),0);
          const skipped = group.reduce((sum,task)=>sum+task.skipped,0);
          const partial = group.reduce((sum,task)=>sum+task.partial,0);
          const saved = group.reduce((sum,task)=>sum+task.saved,0);
          islandTasks.push({
            id, title: label + " · 商品同步",
            description: [listingSyncGroupTitle(group),"站点 "+completed+"/"+(expectedMembers(group)??"未知"),
              listingSyncCountLabel(aggregate),"保存 "+saved,
              ...(skipped?["跳过 "+skipped]:[]),...(partial?["部分响应 "+partial]:[]),
              ...(review?["待核实 "+review]:[]),...(failed?["失败站点 "+failed]:[])].join(" · "),
            progress: aggregate.ratio ?? null, status: attention ? "attention" : running ? "running" :
              group.some(task=>task.state==="retry_wait")?"retry_wait":"queued",
            scopes: group.map(task => ({id:task.id,label:taskLabel(task, storeNames),status:scopeStatus(task),
              description:describeScope(task),progress:listingSyncAggregateProgress([task]).ratio ?? null})).sort((a,b)=>a.id.localeCompare(b.id)),
          });
        }
        for(const entry of copyTaskStore?.getEntries()??[]) {
          const copy=entry.last_status;
          if(!entry.task_id||!copy)continue;
          const label=entry.source_title||("刊登 "+entry.item_id);
          const missingProductIdentity=copy.state==="completed"&&!copy.product_id;
          const copyActive=copyTaskActive(copy.state);
          const attention=copy.state==="needs_review"||copy.state==="failed"||missingProductIdentity;
          const attentionKey=copyAttentionKey(copy);
          const dismissed=!!attentionKey&&entry.dismissed_attention===attentionKey;
          const counts=copyTaskObservation(copy).imageCounts;
          const imageSummary=counts
            ? "图片就绪 "+counts.ready+"/"+counts.total+" · 待处理 "+counts.pending+" · 失败 "+counts.failed+" · 来源缺失 "+counts.unresolved
            : copy.product_id?"图片状态待核实":"商品资料尚未入库，图片统计暂不可用";
          const detail=missingProductIdentity?"原入库商品已不存在或待核实":
            copy.state==="needs_review"||copy.state==="failed"
              ? copyErrorLabel(copy.error_code??"")
              : imageSummary;
          observations.push({
            id:"copy:"+copy.id,members:[copy.id],expectedMembers:1,active:copyActive,attention,label:"商品复制 · "+label,
            attentionDescription:detail,notifyInitialTerminal:attention&&!dismissed,
            terminal:copy.state==="completed"&&copy.product_id
              ? {kind:"success",title:"商品已复制到产品库",description:label+" · 独立副本已入库，尚未刊登"}
              : copy.state==="completed"
                ? {kind:"warning",title:"商品入库结果待核实",description:label+" · "+detail}
                : copy.state==="needs_review"
                  ? {kind:"warning",title:"商品复制需要核实",description:label+" · "+detail}
                  : copy.state==="failed"
                    ? {kind:"error",title:"商品复制失败",description:label+" · "+detail}
                  : {kind:"info",title:"商品复制已取消",description:label},
          });
          if(copyActive||attention&&!dismissed) islandTasks.push({
            id:"copy:"+copy.id,title:"商品复制 · "+label,
            description:attention?detail:copyStateLabel(copy)+" · "+imageSummary,
            dismissible:attention&&!copyActive,
            progress:null,status:attention?"attention":copy.state==="running"?"running":copy.state==="retry_wait"?"retry_wait":"queued",
            scopes:[{id:copy.id,label:"商品资料",status:missingProductIdentity?"待核实":copyStateLabel(copy),description:attention?detail:"独立副本入库完成后仍需核对图片与刊登资料",progress:null},
              {id:copy.id+":images",label:"图片资产",status:counts?counts.ready+"/"+counts.total+" 已就绪":copy.product_id?"待核实":"待生成",
                description:imageSummary,progress:null}],
          });
          if(copy.state==="completed"&&copy.product_id) {
            const imagePending=copy.pending_images>0;
            const imageAttention=copyImageNeedsAttention(copy);
            const imageDetail=(counts?imageSummary:"图片状态待核实")+
              (copy.missing_image_groups==null?" · 主图完整性待核实":copy.missing_image_groups>0?" · "+copy.missing_image_groups+" 组缺少主图":"");
            observations.push({
              id:"copy-images:"+copy.id,members:[copy.id+":images"],expectedMembers:1,active:imagePending,
              attention:false,label:"图片处理 · "+label,attentionDescription:imageDetail,notifyInitialTerminal:imageAttention&&!dismissed,
              terminal:imageAttention
                ? {kind:"warning",title:"商品图片处理结束，需要检查",description:label+" · "+imageDetail}
                : {kind:"success",title:"当前图片槽位处理完成",description:label+" · "+imageDetail},
            });
            if(imagePending||imageAttention&&!dismissed) islandTasks.push({
              id:"copy-images:"+copy.id,title:"图片处理 · "+label,description:imageDetail,
              progress:null,status:imagePending?"running":"attention",dismissible:!imagePending,
              scopes:[{id:copy.id+":images",label:"图片资产",status:counts?counts.ready+"/"+counts.total+" 已就绪":"待核实",
                description:imageDetail,progress:null}],
            });
          }
        }
        const latest=copyBatchEnabled?copyTaskStore?.getSnapshot().batch:undefined;
        const discovered=Array.from(copyTaskStore?.getRecoveredBatches().values()??[]);
        const batchViews:{request_id:string;id?:string;result?:CopyBatchStatus;stale:boolean}[]=discovered.map(item=>({request_id:item.request_id,id:item.id,result:item,stale:false}));
        if(latest&&!deniedBatches.has(latest.request_id)&&!batchViews.some(item=>item.request_id===latest.request_id))batchViews.push({
          request_id:latest.request_id,id:latest.id,result:latest.result,stale:!!latest.stale});
        for(const view of batchViews) {
          const id="copy-batch:"+view.request_id;
          const active=!view.result||activeBatch(view.result);
          const title="批量复制到产品库";
          const description=view.result?batchSummary(view.result):"请前往已刊登商品确认原请求";
          const success=view.result?.state==="completed";
          observations.push({id,members:[view.request_id],expectedMembers:1,active,attention:false,label:title,
            terminal:{kind:success?"success":view.result?.state==="cancelled"?"info":"warning",
              title:success?"批量复制已入库":"批量复制已结束",description}});
          if(active)islandTasks.push({id,title,description,progress:null,status:view.stale||!view.id?"attention":"running",
            scopes:[{id,label:"商品资料",status:view.stale||!view.id?"待确认":"进行中",description,progress:null}]});
        }
        const notices = tracker.reconcile(observations);
        const listingIncomplete=listingFailed?[...groups].filter(([,group])=>group.some(tracked)).map(([id])=>id):[];
        const incompleteIds = [...tracker.incompleteIds(),...listingIncomplete,...copyIncomplete]
          .filter(id=>!id.startsWith("copy-batch:")||!deniedBatches.has(id.slice("copy-batch:".length)));
        const incompleteSet = new Set(incompleteIds);
        // publish retains previous confirmed data for incomplete IDs. Keep its
        // corresponding label sources rather than replacing them with partial membership.
        for (const [id, group] of groups) {
          if (!incompleteSet.has(id) || !labelSources.has(id)) labelSources.set(id, group);
        }
        taskStore.publish(islandTasks, incompleteIds, listingFailed||!discoveryOK?"stale":"fresh");
        const displayedIds = new Set(taskStore.getSnapshot().tasks.map(task => task.id));
        for (const id of labelSources.keys()) if (!displayedIds.has(id)) labelSources.delete(id);
        relabel();
        persistNoticeState(tracker.keys());
        if (notices.length === 1) {
          const notice = notices[0]!;
          feedback.notice({scope:"listing-sync",key:notice.id},notice.kind,notice.title,notice.description);
        } else if (notices.length > 1) {
          const kind = notices.some(n=>n.kind==="error") ? "error" : notices.some(n=>n.kind==="warning") ? "warning" :
            notices.some(n=>n.kind==="success") ? "success" : "info";
          feedback.notice({scope:"listing-sync",key:"transitions"},kind,notices.length+" 项商品同步状态更新",
            notices.slice(0,3).map(n=>n.title).join(" · ") + (notices.length>3?" · 另 "+(notices.length-3)+" 项":""));
        }
        feedback.flushNotices();
        const activeListing=islandTasks.some(task=>!task.id.startsWith("copy"));
        const activeCopy=copyEntries.some(entry=>entry.task_id&&(entry.state===undefined||copyTaskActive(entry.state)))&&copyIncomplete.length===0;
        const pendingImages=copyEntries.some(entry=>entry.state==="completed"&&(entry.last_status?.pending_images??0)>0)&&copyIncomplete.length===0;
        timer = setTimeout(poll, !discoveryOK||listingFailed||copyIncomplete.length>0 ? 5_000 :
          activeListing||activeCopy||discovered.some(activeBatch) ? 2_000 : pendingImages ? 10_000 : 5_000);
      } catch {
        if (!stopped && !controller?.signal.aborted) {
          for(const entry of copyTaskStore?.activeEntries()??[])
            if(entry.task_id)copyTaskStore?.markStale(entry.task_id);
          taskStore.markStale(); feedback.flushNotices(); timer = setTimeout(poll, 5_000);
        }
      }
    };
    void poll();
    return () => {
      stopped = true;
      unsubscribe();
      if (timer) clearTimeout(timer);
      controller?.abort();
      // Persist the final tracker snapshot; a failed prior write gets one last attempt.
      try { persistNoticeState(tracker.keys()); } catch { /* Keep teardown best-effort. */ }
      try { feedback.flushNotices(); } catch { /* Cleanup must still release resources. */ }
      copyTaskStore?.setRecoveredBatches(new Map());
      taskStore.clear();
    };
  }, [feedback,accountId,taskStore,copyTaskStore]);
  return null;
}
