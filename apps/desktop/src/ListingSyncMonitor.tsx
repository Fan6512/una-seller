import { useEffect } from "react";
import { getCopyTask, listingErrorMessage, storeRequest, type ListingSyncTask } from "./stores";
import { copyTaskActive, copyTaskObservation, type CopyTaskStatus } from "./copyTaskModel";
import type { CopyTaskStore } from "./copyTaskStore";
import { listingSyncAggregateProgress, listingSyncCountLabel, listingSyncGroupTitle } from "./listingSyncProgress";
import { useOperationFeedback } from "./operationFeedbackContext";
import { createRunNoticeTracker, type BackgroundTaskStore, type BackgroundTaskSnapshot, type RunObservation, type RunNoticeState } from "./backgroundTaskStore";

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
function writeState(accountId:string,state:RunNoticeState) {
  try {
    window.localStorage.setItem(storageKey(accountId),JSON.stringify(state));
    const suffix=":"+encodeURIComponent(accountId);
    for(const key of ["previous-active","seen-terminal","seen-attention"])
      window.localStorage.removeItem(STORAGE_PREFIX+key+suffix);
  }catch{/* In-memory evidence remains available. */}
}
function validCopyTask(value:unknown):value is CopyTaskStatus {
  if(!value||typeof value!=="object")return false;
  const task=value as CopyTaskStatus;
  return typeof task.id==="string"&&task.id.length>0&&
    ["queued","running","retry_wait","needs_review","completed","cancelled","failed"].includes(task.state)&&
    (task.product_id===null||typeof task.product_id==="string")&&
    (task.state!=="completed"||typeof task.product_id==="string"&&task.product_id.trim().length>0)&&
    typeof task.publication_blocked==="boolean"&&
    [task.image_count,task.pending_images,task.ready_images,task.failed_images,task.unresolved_images,task.review_count]
      .every(n=>Number.isSafeInteger(n)&&n>=0)&&typeof task.updated_at==="string"&&Number.isFinite(Date.parse(task.updated_at));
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

function terminalResult(tasks: ListingSyncTask[]) {
  const failed = tasks.find(task => task.state === "failed");
  const review = tasks.find(task => task.state === "needs_review");
  const partial = tasks.some(task => task.skipped > 0 || task.partial > 0);
  if (failed) {
    return { kind: "error" as const, title: "商品后台同步失败", description: taskLabel(failed) + " · " + listingErrorMessage(failed.error_code) };
  }
  if (review) {
    const reason = review.review?.reason
      ? (reviewReasons[review.review.reason] ?? review.review.reason)
      : listingErrorMessage(review.error_code);
    const counts = taskCounts(review);
    return {
      kind: "warning" as const,
      title: "商品同步暂停，等待人工核实",
      description: taskLabel(review) + " · " + reason + " · " + counts,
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

function taskLabel(task: ListingSyncTask) {
  const store = task.store_nickname || (task.store_id ? "店铺 " + task.store_id.slice(0, 8) : "店铺");
  const scope = [task.site_id, task.logistic_type].filter(Boolean).join("/");
  return store + (scope ? " · " + scope : "");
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
    let copyPollOffset=0;
    let lastListingItems: ListingSyncTask[] = [];
    taskStore.clear();
    const poll = async () => {
      controller = new AbortController();
      try {
        // Copy recovery is independent of the legacy listing-sync feed. A
        // temporary failure in one endpoint must not starve the other.
        const copyEntries=(copyTaskStore?.getEntries()??[]).filter(entry=>entry.task_id&&
          (entry.state===undefined||copyTaskActive(entry.state)||
            entry.state==="completed"&&(entry.last_status?.pending_images??0)>0));
        const copyBatch=copyEntries.length<=4?copyEntries:Array.from({length:4},(_,i)=>copyEntries[(copyPollOffset+i)%copyEntries.length]!);
        if(copyEntries.length>4)copyPollOffset=(copyPollOffset+copyBatch.length)%copyEntries.length;
        const copyIncomplete:string[]=[];
        const copyPoll=Promise.all(copyBatch.map(async entry=>{
          try {
            const result=await getCopyTask(entry.task_id!,AbortSignal.any([controller!.signal,AbortSignal.timeout(8_000)]));
            if(!validCopyTask(result)||result.id!==entry.task_id)throw new Error("invalid copy task snapshot");
            copyTaskStore?.observe(result,entry.request_id);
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
        if (stopped) return;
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
          const label = group.length === 1 ? taskLabel(group[0]!) : (group[0]?.store_nickname || "店铺") + " · 全站点";
          const reason = group.filter(task => task.state === "failed" || task.state === "needs_review")
            .map(task => taskLabel(task)+" · "+describeScope(task)).join("；");
          observations.push({id,members:group.map(task=>task.id),expectedMembers:expectedMembers(group),active,attention,label,
            attentionDescription:reason,terminal:terminalResult(group)});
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
            scopes: group.map(task => ({id:task.id,label:taskLabel(task),status:scopeStatus(task),
              description:describeScope(task),progress:listingSyncAggregateProgress([task]).ratio ?? null})).sort((a,b)=>a.id.localeCompare(b.id)),
          });
        }
        for(const entry of copyTaskStore?.getEntries()??[]) {
          const copy=entry.last_status;
          if(!entry.task_id||!copy)continue;
          const label=entry.source_title||("刊登 "+entry.item_id);
          const missingProductIdentity=copy.state==="completed"&&!copy.product_id;
          const copyActive=copyTaskActive(copy.state)||copy.state==="needs_review"||missingProductIdentity;
          const attention=copy.state==="needs_review"||copy.state==="failed"||missingProductIdentity;
          const counts=copyTaskObservation(copy).imageCounts;
          const imageSummary=counts
            ? "图片就绪 "+counts.ready+"/"+counts.total+" · 待处理 "+counts.pending+" · 失败 "+counts.failed+" · 来源缺失 "+counts.unresolved
            : copy.product_id?"图片状态待核实":"商品资料尚未入库，图片统计暂不可用";
          const detail=missingProductIdentity?"入库结果缺少产品编号，请用原请求编号恢复并核实":
            copy.state==="needs_review"||copy.state==="failed"
              ? copyErrorLabel(copy.error_code??"")
              : imageSummary;
          observations.push({
            id:"copy:"+copy.id,members:[copy.id],expectedMembers:1,active:copyActive,attention,label:"商品复制 · "+label,
            attentionDescription:detail,
            terminal:copy.state==="completed"&&copy.product_id
              ? {kind:"success",title:"商品已复制到产品库",description:label+" · 独立副本已入库，尚未刊登"}
              : copy.state==="completed"
                ? {kind:"warning",title:"商品入库结果待核实",description:label+" · "+detail}
                : copy.state==="failed"
                  ? {kind:"error",title:"商品复制失败",description:label+" · "+detail}
                  : {kind:"info",title:"商品复制已取消",description:label},
          });
          if(copyActive) islandTasks.push({
            id:"copy:"+copy.id,title:"商品复制 · "+label,
            description:copyStateLabel(copy)+" · "+imageSummary,
            progress:null,status:attention?"attention":copy.state==="running"?"running":copy.state==="retry_wait"?"retry_wait":"queued",
            scopes:[{id:copy.id,label:"商品资料",status:copyStateLabel(copy),description:copy.state==="needs_review"?detail:"独立副本入库完成后仍需核对图片与刊登资料",progress:null},
              {id:copy.id+":images",label:"图片资产",status:counts?counts.ready+"/"+counts.total+" 已就绪":copy.product_id?"待核实":"待生成",
                description:imageSummary,progress:null}],
          });
          if(copy.state==="completed"&&copy.product_id) {
            const imagePending=copy.pending_images>0;
            const imageAttention=!imagePending&&(!counts||copy.failed_images>0||copy.unresolved_images>0);
            const imageDetail=counts?imageSummary:"图片状态待核实";
            observations.push({
              id:"copy-images:"+copy.id,members:[copy.id+":images"],expectedMembers:1,active:imagePending,
              attention:false,label:"图片处理 · "+label,attentionDescription:imageDetail,
              terminal:imageAttention
                ? {kind:"warning",title:"商品图片处理结束，需要检查",description:label+" · "+imageDetail}
                : {kind:"success",title:"商品图片处理完成",description:label+" · "+imageDetail},
            });
            if(imagePending) islandTasks.push({
              id:"copy-images:"+copy.id,title:"图片处理 · "+label,description:imageSummary,
              progress:null,status:"running",
              scopes:[{id:copy.id+":images",label:"图片资产",status:counts?counts.ready+"/"+counts.total+" 已就绪":"待核实",
                description:imageSummary,progress:null}],
            });
          }
        }
        const notices = tracker.reconcile(observations);
        const listingIncomplete=listingFailed?[...groups].filter(([,group])=>group.some(tracked)).map(([id])=>id):[];
        taskStore.publish(islandTasks, [...tracker.incompleteIds(),...listingIncomplete,...copyIncomplete], listingFailed?"stale":"fresh");
        writeState(accountId,tracker.keys());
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
        timer = setTimeout(poll, listingFailed||copyIncomplete.length>0 ? 5_000 :
          activeListing||activeCopy ? 2_000 : pendingImages ? 10_000 : 5_000);
      } catch {
        if (!stopped && !controller?.signal.aborted) {
          for(const entry of copyTaskStore?.getEntries()??[])
            if(entry.task_id&&(entry.state===undefined||copyTaskActive(entry.state)||
              entry.state==="completed"&&(entry.last_status?.pending_images??0)>0))copyTaskStore?.markStale(entry.task_id);
          taskStore.markStale(); feedback.flushNotices(); timer = setTimeout(poll, 5_000);
        }
      }
    };
    void poll();
    return () => { stopped = true; if (timer) clearTimeout(timer); controller?.abort(); taskStore.clear(); };
  }, [feedback,accountId,taskStore,copyTaskStore]);
  return null;
}
