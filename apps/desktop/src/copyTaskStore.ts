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
export type CopyTaskSnapshot = {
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
function newRequestId(): string {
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
  let snapshot: CopyTaskSnapshot = {entries,statuses,staleTaskIds:[]};
  const listeners = new Set<() => void>();
  const requests = new Map<string,Promise<unknown>>();
  function publish() {
    statuses = Object.fromEntries(entries.flatMap(entry => entry.last_status ? [[entry.last_status.id,entry.last_status] as const] : []));
    snapshot = {entries:entries.map(entry=>({...entry})),statuses:{...statuses},staleTaskIds:[...stale]};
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
  const store = {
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
    getSnapshot: () => snapshot,
    getEntries: () => snapshot.entries,
    getStatus: (id: string) => snapshot.statuses[id],
    getEntry: (store: string,site: string,logistic: string,item: string) =>
      currentSourceEntry(snapshot.entries,{store_id:store,site_id:site,logistic_type:logistic,item_id:item}),
    begin(selection: Omit<CopyTaskSelection,"request_id">, title: string, againFrom?: string) {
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
      const entry: CopyTaskEntry = {...selection,request_id:newRequestId(),source_title:title,updated_at:new Date().toISOString()};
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
