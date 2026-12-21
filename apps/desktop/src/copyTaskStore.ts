import { copyAttentionKey, copyTaskActive, type CopyTaskSelection, type CopyTaskStatus } from "./copyTaskModel.ts";

export type CopyTaskEntry = CopyTaskSelection & {
  source_title: string;
  task_id?: string;
  state?: CopyTaskStatus["state"];
  product_id?: string | null;
  last_status?: CopyTaskStatus;
  dismissed_attention?: string;
  updated_at: string;
};
export type CopySource = Omit<CopyTaskSelection,"request_id">;
export type CopyBatchRequest = { request_id:string; selections:CopySource[] };
export type CopyBatchRow = CopySource & {
  state:string; group_state?:string; reason_code?:string; product_id?:string; reason_message?:string; suggested_action?:string; continuation_eligible?:boolean;
};
export type CopyBatchStatus = {
  id:string; request_id:string;
  state:"resolving"|"copying"|"completed"|"partial"|"needs_review"|"cancelled";
  stats:{selection_count:number;completed_rows:number;completed_products:number;deduplicated_rows:number;
    active_rows:number;needs_review_rows:number;rejected_rows:number;cancelled_rows:number};
  selections:CopyBatchRow[]; cancelled_at?:string;
  created_at?:string; updated_at?:string; display_state?:string; paused_at?:string|null;
  control_version?:number; actions?:string[]; execution_block?:string; next_due_at?:string|null;
  parent_batch_id?:string|null; successor_id?:string|null; continuation_candidates?:number;
};
export type CopyBatchEntry = CopyBatchRequest & { id?:string; result?:CopyBatchStatus; stale?:boolean };
export function batchActive(batch:CopyBatchEntry) {
  return !batch.result || batch.result.state==="resolving" || batch.result.state==="copying";
}
export function batchRowState(row:CopyBatchRow) {
  if(row.group_state==="completed")return "completed";
  if(row.state==="rejected"||row.state==="cancelled")return row.state;
  if(row.state==="unresolved"||row.state==="needs_review"||row.group_state==="blocked"||row.group_state==="needs_review")
    return "needs_review";
  return "active";
}
// Presentation only: the status snapshot retains the original reason_code for diagnosis.
export function batchReasonLabel(code?: string): string | undefined {
  if (!code?.trim()) return;
  switch (code) {
    case "authorization_changed":
      return "店铺授权已变化。请到店铺管理重新授权，核实产品库后新建批次；原批次不会自动恢复。";
    case "store_not_found":
      return "找不到来源店铺。请到店铺管理核对绑定后重选。";
    case "authorization_unavailable":
      return "来源店铺授权不可用。请到店铺管理核对授权后重选。";
    case "site_not_authorized":
      return "所选站点或物流模式未获授权。请核对店铺授权后重选。";
    case "marketplace_mapping_invalid":
    case "marketplace_mapping_unverified":
      return "店铺站点信息未能核实。请到店铺管理核对站点和物流模式。";
    case "batch_capacity_exceeded":
      return "超出批次容量。请先核对产品库，再减少选择。";
    case "identity_conflict":
    case "identity_unresolved":
    case "merchant_identity_invalid":
      return "无法确认来源商品身份。请先核对店铺、站点和来源刊登。";
    case "uptin_migration_deadline":
      return "平台商品迁移尚未完成。请在平台确认迁移结果后再处理。";
    case "source_review":
      return "来源商品资料需要核实。请先检查原刊登和产品库。";
    case "retry_exhausted":
      return "系统已停止重试。请先核对产品库，再处理仍未入库的商品。";
    case "user_cancelled":
      return "已取消剩余复制，已入库商品不受影响。";
    default:
      return "复制结果待核实。请先检查产品库，不要直接重复复制。";
  }
}
export function batchSummary({stats:s,state,cancelled_at,display_state}:CopyBatchStatus) {
  const label={resolving:"识别中",copying:"进行中",partial:"部分成功",completed:"已完成",needs_review:"待核实",cancelled:"已取消"}[state];
  const display:Record<string,string>={queued:"排队中",running:"复制中",retry_wait:"等待自动重试",paused:"已暂停",pausing:"正在暂停"};
  return (display[display_state??""]??label)+(state==="partial"&&cancelled_at?"（已取消剩余任务）":"")+" · 成功 "+s.completed_rows+"/"+s.selection_count+
    " 行（入库 "+s.completed_products+" 件，去重 "+s.deduplicated_rows+" 行） · 进行中 "+s.active_rows+
    " · 失败 "+s.rejected_rows+" · 待核实 "+s.needs_review_rows+" · 已取消 "+s.cancelled_rows;
}
export function sourceKey(source:CopySource) {
  return JSON.stringify([source.store_id.toLowerCase(),source.site_id,source.logistic_type,source.item_id]);
}
const uuid=/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
export function validBatchSummary(value:CopyBatchStatus):boolean {
  if(!value||!uuid.test(value.id)||!uuid.test(value.request_id)||
    !["resolving","copying","completed","partial","needs_review","cancelled"].includes(value.state)||!value.stats)return false;
  const s=value.stats;
  return [s.selection_count,s.completed_rows,s.completed_products,s.deduplicated_rows,s.active_rows,s.needs_review_rows,s.rejected_rows,s.cancelled_rows]
    .every(n=>Number.isSafeInteger(n)&&n>=0)&&s.selection_count>=1&&s.selection_count<=100&&
    s.selection_count===s.completed_rows+s.active_rows+s.needs_review_rows+s.rejected_rows+s.cancelled_rows&&
    s.completed_rows===s.completed_products+s.deduplicated_rows&&
    (s.completed_rows===0?s.completed_products===0:s.completed_products>0)&&
    (value.state==="resolving"||value.state==="copying"||s.active_rows===0);
}
function validBatchResult(entry:CopyBatchEntry,result:CopyBatchStatus) {
  if(!result||!uuid.test(result.id)||result.request_id!==entry.request_id||entry.id&&entry.id!==result.id||
    !["resolving","copying","completed","partial","needs_review","cancelled"].includes(result.state))return false;
  const s=result.stats, rows=result.selections;
  const keys=new Set(entry.selections.map(sourceKey));
  if(!s||!Array.isArray(rows)||s.selection_count!==keys.size||rows.length!==keys.size||
    !rows.every(row=>keys.delete(sourceKey(row))&&(!row.product_id||uuid.test(row.product_id)&&row.group_state==="completed")&&
      (row.reason_code===undefined||typeof row.reason_code==="string")&&
      ["pending_identity","resolved","grouped","needs_review","unresolved","rejected","cancelled"].includes(row.state)))return false;
  const count=(state:string)=>rows.filter(row=>batchRowState(row)===state).length;
  return s.completed_rows===count("completed")&&s.active_rows===count("active")&&s.rejected_rows===count("rejected")&&
    s.cancelled_rows===count("cancelled")&&s.needs_review_rows===count("needs_review")&&
    Number.isSafeInteger(s.completed_products)&&s.completed_products>=0&&Number.isSafeInteger(s.deduplicated_rows)&&
    s.deduplicated_rows>=0&&s.completed_products+s.deduplicated_rows===s.completed_rows&&
    (s.completed_rows===0?s.completed_products===0:s.completed_products>0)&&
    (result.state!=="completed"||s.completed_rows===rows.length)&&
    (result.state!=="partial"||s.completed_rows>0)&&
    (result.state!=="cancelled"||s.completed_rows===0)&&
    (s.active_rows===0||result.state==="resolving"||result.state==="copying");
}
export type CopyTaskSnapshot = {
  selected:CopySource[];
  batch?:CopyBatchEntry;
  batchError?:string;
  entries: readonly CopyTaskEntry[];
  statuses: Readonly<Record<string, CopyTaskStatus>>;
  staleTaskIds: readonly string[];
};
const LIMIT = 30;
const PREFIX = "una-seller:copy-tasks:v1:";
// Go RFC3339Nano trims trailing zeroes; compare normalized instants, not strings.
export function copyTimestamp(value:string):bigint|null {
  const match=/^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?(Z|[+-]\d{2}:\d{2})$/.exec(value);
  if(!match)return null;
  const seconds=Date.parse(match[1]+match[3]);
  if(!Number.isFinite(seconds))return null;
  return BigInt(seconds)*1_000_000n+BigInt((match[2]??"").padEnd(9,"0"));
}
const states = ["queued","running","retry_wait","needs_review","completed","cancelled","failed"];

function storageKey(accountId: string) {
  return PREFIX + encodeURIComponent(accountId);
}
export function validCopyTaskStatus(value: unknown): value is CopyTaskStatus {
  if (!value || typeof value !== "object") return false;
  const v = value as CopyTaskStatus;
  return typeof v.id === "string" && !!v.id &&
    states.includes(v.state) &&
    (v.product_id === null || typeof v.product_id === "string") &&
    typeof v.publication_blocked === "boolean" &&
    [v.image_count,v.pending_images,v.ready_images,v.failed_images,v.unresolved_images,v.review_count]
      .every(n => Number.isSafeInteger(n) && n >= 0) &&
    (v.missing_image_groups===undefined||v.missing_image_groups===null||Number.isSafeInteger(v.missing_image_groups)&&v.missing_image_groups>=0) &&
    typeof v.updated_at === "string" && copyTimestamp(v.updated_at)!==null;
}
function validEntry(value: unknown): value is CopyTaskEntry {
  if (!value || typeof value !== "object") return false;
  const v = value as CopyTaskEntry;
  return typeof v.request_id === "string" && /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i.test(v.request_id) &&
    [v.store_id,v.site_id,v.logistic_type,v.item_id].every(x => typeof x === "string" && x.length > 0) &&
    typeof v.source_title === "string" &&
    (v.task_id === undefined || typeof v.task_id === "string" && !!v.task_id) &&
    (v.state === undefined || states.includes(v.state)) &&
    (v.product_id === undefined || v.product_id === null || typeof v.product_id === "string") &&
    (v.last_status === undefined || validCopyTaskStatus(v.last_status)) &&
    typeof v.updated_at === "string";
}
function pendingFollowupWork(entry: CopyTaskEntry) {
  return entry.state==="completed"&&!!entry.product_id&&((entry.last_status?.pending_images??0)>0 ||
    !!entry.last_status&&!!copyAttentionKey(entry.last_status)&&entry.dismissed_attention!==copyAttentionKey(entry.last_status));
}
function compactEntries(next: CopyTaskEntry[]) {
  const active=next.filter(entry=>!entry.task_id||entry.state===undefined||copyTaskActive(entry.state)||
    entry.state==="needs_review"||pendingFollowupWork(entry)||entry.state==="completed"&&!entry.product_id);
  const terminal=next.filter(entry=>!active.includes(entry)).slice(-LIMIT);
  // Keep creation order even when a newer request moves from active to terminal.
  const retained=new Set([...active,...terminal]);
  return next.filter(entry=>retained.has(entry));
}
function readEntries(accountId: string): CopyTaskEntry[] {
  try {
    const raw = window.localStorage.getItem(storageKey(accountId));
    const parsed: unknown = raw ? JSON.parse(raw) : [];
    if (!Array.isArray(parsed)) return [];
    return compactEntries(parsed.filter(validEntry));
  } catch { return []; }
}
export function newRequestId(): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") return crypto.randomUUID();
  if (typeof crypto === "undefined" || typeof crypto.getRandomValues !== "function")
    throw new Error("当前环境无法安全生成复制请求编号");
  const bytes = crypto.getRandomValues(new Uint8Array(16));
  bytes[6] = (bytes[6]! & 0x0f) | 0x40;
  bytes[8] = (bytes[8]! & 0x3f) | 0x80;
  const hex = Array.from(bytes, b => b.toString(16).padStart(2,"0")).join("");
  return hex.slice(0,8)+"-"+hex.slice(8,12)+"-"+hex.slice(12,16)+"-"+hex.slice(16,20)+"-"+hex.slice(20);
}
function sameSource(a: CopyTaskEntry, b: Omit<CopyTaskSelection,"request_id">) {
  return a.store_id===b.store_id && a.site_id===b.site_id &&
    a.logistic_type===b.logistic_type && a.item_id===b.item_id;
}

function currentSourceEntry(entries: readonly CopyTaskEntry[], selection: Omit<CopyTaskSelection,"request_id">) {
  const matches=entries.filter(entry=>sameSource(entry,selection));
  // A request with an uncertain outcome always wins over a completed copy.
  const unresolved=matches.filter(entry=>!entry.task_id||!entry.state||copyTaskActive(entry.state)||
    entry.state==="needs_review"||entry.state==="completed"&&!entry.product_id);
  return unresolved[unresolved.length-1]??matches[matches.length-1];
}

export function createCopyTaskStore(accountId: string) {
  let entries = readEntries(accountId);
  let statuses: Record<string,CopyTaskStatus> = {};
  let stale = new Set<string>();
  let persistenceDirty = false;
  const batchKey="una-seller:copy-batch:v1:"+encodeURIComponent(accountId);
  let selected:CopySource[]=[];
  let batch:CopyBatchEntry|undefined;
  let batchAccessRevision=0;
  let recoveredBatches = new Map<string,CopyBatchStatus>();
  let batchError="";
  let raw:string|null|undefined;
  try {
    raw=window.localStorage.getItem(batchKey);
    if(raw!==null) {
      const value=JSON.parse(raw);
      if(!uuid.test(value.request_id)||value.id!==undefined&&!uuid.test(value.id)||!Array.isArray(value.selections)||
        value.selections.length<2||value.selections.length>100||!value.selections.every((row:CopySource)=>
          uuid.test(row.store_id)&&[row.site_id,row.logistic_type,row.item_id].every(v=>typeof v==="string"&&!!v)))
        throw new Error();
      batch={request_id:value.request_id,selections:value.selections,id:value.id};
    }
  } catch { batchError="无法读取本机批量复制记录，请先核实产品库和本机存储。"; }
  let snapshot: CopyTaskSnapshot = {entries,statuses,staleTaskIds:[],selected,batch,batchError};
  const listeners = new Set<() => void>();
  const requests = new Map<string,Promise<unknown>>();
  function publish() {
    statuses = Object.fromEntries(entries.flatMap(entry => entry.last_status ? [[entry.last_status.id,entry.last_status] as const] : []));
    snapshot = {selected,batch,batchError,entries:entries.map(entry=>({...entry})),statuses:{...statuses},staleTaskIds:[...stale]};
    listeners.forEach(listener=>listener());
  }
  function persist(next: CopyTaskEntry[]) {
    try {
      window.localStorage.setItem(storageKey(accountId),JSON.stringify(compactEntries(next)));
      persistenceDirty = false;
      return true;
    } catch {
      persistenceDirty = true;
      return false;
    }
  }
  function replace(next: CopyTaskEntry[], requirePersistence = false) {
    const saved = persist(next);
    if (requirePersistence && !saved) return false;
    entries = compactEntries(next);
    publish();
    return saved;
  }
  // Status reads and mutations for one request never overlap. Image counters
  // can change without changing the task updated_at.
  function serial<T>(requestId:string,load:()=>Promise<T>):Promise<T> {
    const prior=requests.get(requestId)??Promise.resolve();
    const next=prior.catch(()=>undefined).then(load);
    requests.set(requestId,next);
    const clear=()=>{if(requests.get(requestId)===next)requests.delete(requestId);};
    void next.then(clear,clear);
    return next;
  }
  function saveBatch(value:CopyBatchEntry|undefined, nextSelection:CopySource[]) {
    const next=value?JSON.stringify({request_id:value.request_id,selections:value.selections,id:value.id}):null;
    if(next!==null)window.localStorage.setItem(batchKey,next);
    else window.localStorage.removeItem(batchKey);
    raw=next;
    batch=value;
    selected=nextSelection;
    batchError="";
    publish();
  }
  const store = {
    selectSources(rows:CopySource[]) {
      if(rows.length>100)throw new Error("每批最多选择 100 条刊登");
      selected=[...new Map(rows.map(row=>[sourceKey(row),row])).values()];
      publish();
    },
    beginBatch() {
      if(batchError||batch&&batchActive(batch)||selected.length<2||selected.length>100)
        throw new Error("请先确认上一批请求或重新选择刊登");
      for(const row of selected) {
        const single=currentSourceEntry(entries,row);
        if(single&&(!single.state||copyTaskActive(single.state)||single.state==="needs_review"||
          single.state==="completed"&&!single.product_id))throw new Error("所选刊登有单件复制结果待确认，请先核实");
      }
      const current={request_id:newRequestId(),selections:selected};
      saveBatch(current,[]);
      return current;
    },
    resetLocalBatch(requestId?:string) {
      if((!batchError&&!batch)||batch?.request_id!==requestId||batch?.id||
        requests.has("batch:"+requestId)||window.localStorage.getItem(batchKey)!==raw)
        throw new Error("批次已变化或存储不可用，请重新打开核实");
      saveBatch(undefined,[]);
    },
    rejectBatch(requestId:string) {
      if(batch?.request_id!==requestId||batch.id)return;
      saveBatch(undefined,batch.selections);
    },
    invalidateBatchAccess(requestId:string) {
      if(batch?.request_id!==requestId)return;
      // Invalidate both queued and in-flight reads/replays. An unconfirmed
      // request keeps its durable idempotency key, but not its old response.
      batchAccessRevision++;
      if(!batch.id)return;
      try {
        if(window.localStorage.getItem(batchKey)!==raw)throw new Error("batch changed");
        saveBatch(undefined,[]);
      } catch {
        // A storage failure must not leave denied business data visible or
        // permit a new submission before the original local key is checked.
        batch=undefined;selected=[];
        batchError="无法清除本机批次记录，请重新打开核实。";
        publish();
      }
    },
    async requestBatch(requestId:string,load:(entry:CopyBatchEntry)=>Promise<CopyBatchStatus>) {
      const accessRevision=batchAccessRevision;
      const assertAccess=()=>{
        if(accessRevision!==batchAccessRevision)throw new Error("批次授权已变化，请核实原请求");
      };
      return serial("batch:"+requestId,async()=>{
        assertAccess();
        if(!batch||batch.request_id!==requestId||!batchActive(batch))return;
        try {
          const result=await load(batch);
          assertAccess();
          if(batch?.request_id!==requestId)return;
          if(!validBatchResult(batch,result))throw new Error("批次响应无法核实，请用原请求恢复");
          const updated={...batch,id:result.id,result,stale:false};
          if(!batch.id)saveBatch(updated,[]);
          else {batch=updated;publish();}
        } catch(error) {
          // Do not forward stale structured errors (which may permit a
          // fallback POST or discard the original request) to the caller.
          assertAccess();
          if(batch?.request_id!==requestId)throw error;
          batch={...batch,stale:true};
          publish();
          throw error;
        }
      });
    },
    async requestStatus(requestId:string,load:()=>Promise<CopyTaskStatus>):Promise<{result:CopyTaskStatus;persisted:boolean}> {
      return serial(requestId,async()=>{
        const result=await load();
        if(!validCopyTaskStatus(result))throw new Error("复制任务响应无法核实");
        const current=entries.find(entry=>entry.request_id===requestId);
        if(!current||current.task_id&&current.task_id!==result.id)throw new Error("复制任务编号不一致");
        return {result,persisted:store.observe(result,requestId)};
      });
    },
    dismissAttention(id:string) {
      const entry=entries.find(e=>e.task_id&&("copy:"+e.task_id===id||"copy-images:"+e.task_id===id));
      const key=entry?.last_status&&copyAttentionKey(entry.last_status);
      if(!entry||!key||id.startsWith("copy-images:")!==key.startsWith('["images"'))return false;
      return replace(entries.map(e=>e.request_id===entry.request_id?{...e,dismissed_attention:key}:e),true);
    },
    subscribe(listener: () => void) {listeners.add(listener);return()=>listeners.delete(listener);},
    // Account-scoped in-memory server summaries; never persisted as requests.
    getRecoveredBatches: () => recoveredBatches,
    setRecoveredBatches(next:Map<string,CopyBatchStatus>) { recoveredBatches=next; },
    getSnapshot: () => snapshot,
    getEntries: () => snapshot.entries,
    getStatus: (id: string) => snapshot.statuses[id],
    getEntry: (store: string,site: string,logistic: string,item: string) =>
      currentSourceEntry(snapshot.entries,{store_id:store,site_id:site,logistic_type:logistic,item_id:item}),
    begin(selection: Omit<CopyTaskSelection,"request_id">, title: string, againFrom?: string, fallbackRequestId?:string) {
      if(batch&&batchActive(batch)&&batch.request_id!==fallbackRequestId&&
        batch.selections.some(row=>sourceKey(row)===sourceKey(selection)))
        throw new Error("该刊登的批量复制尚未确认，请先核实原批次");
      const existing = currentSourceEntry(entries,selection);
      const explicitAgain=!!againFrom&&existing?.request_id===againFrom&&existing.state==="completed"&&!!existing.product_id;
      if(againFrom&&!explicitAgain) {
        // The confirmation may be stale, or the new request may already have
        // been persisted before a lost response. Never allocate another UUID.
        if(existing&&existing.state!=="cancelled"&&existing.state!=="failed")
          return {entry:existing,created:false,persisted:true};
        throw new Error("复制状态已变化，请重新确认");
      }
      if(existing&&!explicitAgain&&existing.state!=="cancelled"&&existing.state!=="failed")
        return {entry:existing,created:false,persisted:true};
      const entry: CopyTaskEntry = {...selection,request_id:fallbackRequestId??newRequestId(),source_title:title,updated_at:new Date().toISOString()};
      const next = [...entries,entry];
      if (!replace(next,true)) return {entry:null,created:false,persisted:false};
      return {entry,created:true,persisted:true};
    },
    observe(status: CopyTaskStatus, requestId?: string) {
      if (!validCopyTaskStatus(status)) return false;
      const index = entries.findIndex(entry => requestId ? entry.request_id===requestId : entry.task_id===status.id);
      if (index<0) return false;
      const current=entries[index]!;
      if(current.task_id&&current.task_id!==status.id)return false;
      if(current.last_status) {
        const nextTime=copyTimestamp(status.updated_at),currentTime=copyTimestamp(current.last_status.updated_at);
        if(nextTime===null||currentTime===null||nextTime<currentTime)return false;
      }
      const changed=current.task_id!==status.id||current.state!==status.state||
        current.product_id!==status.product_id||JSON.stringify(current.last_status)!==JSON.stringify(status);
      const wasStale=stale.delete(status.id);
      if(!changed&&!wasStale&&!persistenceDirty)return true;
      const next = entries.map((entry,i)=>i===index?{
        ...entry,dismissed_attention:entry.dismissed_attention===copyAttentionKey(status)?entry.dismissed_attention:undefined,
        task_id:status.id,state:status.state,product_id:status.product_id,
        last_status:status,updated_at:status.updated_at,
      }:entry);
      const saved=persist(next);
      entries=compactEntries(next);
      publish();
      return saved;
    },
    removeRequest(requestId: string) {
      return replace(entries.filter(entry=>entry.request_id!==requestId));
    },
    markStale(taskId: string) {if(!stale.has(taskId)){stale.add(taskId);publish();}},
    clearStale(taskId: string) {if(stale.delete(taskId))publish();},
    activeEntries: () => snapshot.entries.filter(entry=>entry.task_id&&
      (entry.state===undefined||copyTaskActive(entry.state)||pendingFollowupWork(entry)||stale.has(entry.task_id))),
  };
  return store;
}
export type CopyTaskStore = ReturnType<typeof createCopyTaskStore>;
