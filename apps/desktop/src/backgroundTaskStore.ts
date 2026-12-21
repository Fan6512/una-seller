// One instance per authenticated workspace; no global account data or extra poll.
export type BackgroundTaskStatus = "running" | "queued" | "retry_wait" | "attention" | "waiting";
export type BackgroundTaskScope = { id: string; label: string; description: string; status: string; progress: number | null };
export type BackgroundTaskSnapshot = {
  id: string; title: string; description: string; status: BackgroundTaskStatus;
  progress: number | null; scopes: readonly BackgroundTaskScope[]; stale?: boolean; dismissible?: boolean;
};
export type BackgroundTaskView = { freshness: "loading" | "fresh" | "stale"; tasks: readonly BackgroundTaskSnapshot[] };
export function createBackgroundTaskStore() {
  let snapshot: BackgroundTaskView = { freshness: "loading", tasks: [] };
  const listeners = new Set<() => void>();
  function replace(next: BackgroundTaskView) {
    if (JSON.stringify(snapshot) === JSON.stringify(next)) return;
    snapshot = next;
    listeners.forEach(listener => listener());
  }
  return {
    getSnapshot: () => snapshot,
    subscribe(listener: () => void) { listeners.add(listener); return () => { listeners.delete(listener); }; },
    publish(tasks: readonly BackgroundTaskSnapshot[], incompleteIds: readonly string[] = [], freshness: "fresh" | "stale" = "fresh") {
      const incomplete = new Set(incompleteIds);
      const previous = new Map(snapshot.tasks.map(task => [task.id, task]));
      const next = tasks.filter(task => !incomplete.has(task.id));
      for (const id of incomplete) {
        const last = previous.get(id);
        const observed = tasks.find(task => task.id === id);
        // Never promote an incomplete first observation to confirmed counts.
        // Keep only a safe identity/label if no confirmed snapshot exists.
        next.push(last ? {...last,stale:true} : {
          id,title:observed?.title ?? "商品同步",description:"任务范围证据不足，等待核实",
          status:"attention",progress:null,scopes:[],stale:true,
        });
      }
      const copy = next.map(task => ({...task,scopes:task.scopes.map(scope=>({...scope}))}));
      replace({freshness,tasks:copy.sort((a,b)=>a.id.localeCompare(b.id))});
    },
    // A presentation-only change must not discard the evidence or change freshness.
    relabel(map: (task: BackgroundTaskSnapshot) => BackgroundTaskSnapshot) {
      replace({...snapshot,tasks:snapshot.tasks.map(map)});
    },
    dismiss(id:string) { replace({...snapshot,tasks:snapshot.tasks.filter(task=>task.id!==id||!task.dismissible)}); },
    markStale() { replace({freshness:"stale",tasks:snapshot.tasks}); },
    clear() { replace({freshness:"loading",tasks:[]}); },
  };
}
export type BackgroundTaskStore = ReturnType<typeof createBackgroundTaskStore>;
export type RunNotice = { id:string; kind:"success"|"error"|"warning"|"info"; title:string; description?:string };
export type RunObservation = {
  id:string; members:readonly string[]; expectedMembers:number|null; active:boolean; attention:boolean;
  label:string; attentionDescription?:string; notifyInitialTerminal?:boolean; terminal:Omit<RunNotice,"id">;
};
export type RunNoticeState = {
  active: string[]; terminal: string[]; attention: string[];
  members: [string,string[]][]; missingSince: [string,number][];
};
const missingRetentionMs = 10 * 60_000;
const historyLimit = 50;
function remember(set:Set<string>,id:string) {
  set.delete(id);set.add(id);
  while(set.size>historyLimit) set.delete(set.values().next().value!);
}

// Persist only identities and evidence timestamps, never task payloads.
// The parent count is authoritative even when the feed hits LIMIT 500.
export function createRunNoticeTracker(initial: Partial<RunNoticeState> = {}, now = Date.now) {
  const active = new Set(initial.active), terminal = new Set((initial.terminal??[]).slice(-historyLimit));
  const attention = new Set((initial.attention??[]).filter(id=>active.has(id)));
  const members = new Map((initial.members??[]).filter(([id])=>active.has(id)));
  const missing = new Map((initial.missingSince??[]).filter(([id])=>active.has(id)));
  const warned = new Set(missing.keys());
  function retire(id:string) {
    active.delete(id);attention.delete(id);members.delete(id);missing.delete(id);warned.delete(id);
  }
  function noteMissing(id:string,notices:RunNotice[],label?:string) {
    if (!missing.has(id)) missing.set(id,now());
    if (!warned.has(id)) {
      warned.add(id);
      notices.push({id,kind:"warning",title:"商品同步状态暂时不可用",description:label});
    }
  }
  function reconcile(runs:readonly RunObservation[]):RunNotice[] {
    const notices:RunNotice[]=[];
    const byId=new Map(runs.map(run=>[run.id,run]));
    for(const run of runs) {
      const id=run.id,prior=members.get(id),ids=[...new Set(run.members)].sort();
      const complete=Number.isInteger(run.expectedMembers) && run.expectedMembers!>=1 && run.expectedMembers!<=32 &&
        ids.length===run.members.length && ids.length===run.expectedMembers &&
        (!prior || (prior.length===ids.length && prior.every(member=>ids.includes(member))));
      if(run.active) {
        if(!active.has(id)) {
          terminal.delete(id);attention.delete(id);
          if(!run.attention && complete) notices.push({id,kind:"info",title:"商品后台同步已开始",description:run.label});
        }
        active.add(id);
        if(run.attention&&!attention.has(id)) {
          attention.add(id);
          notices.push({id,kind:"warning",title:"商品同步需要关注",description:run.attentionDescription||run.label});
        }
        if(complete) {members.set(id,ids);missing.delete(id);warned.delete(id);}
        else noteMissing(id,notices,run.label);
      } else if(complete) {
        // First terminal history is silent. A persisted active ID is sufficient
        // only with current authoritative full membership, even after restart.
        if((active.has(id)||run.notifyInitialTerminal)&&!terminal.has(id)) notices.push({id,...run.terminal});
        remember(terminal,id);retire(id);
      } else if(active.has(id)) noteMissing(id,notices,run.label);
    }
    for(const id of [...active]) {
      const run=byId.get(id);
      if(!run) noteMissing(id,notices);
      // A still-observed active run stays visible as evidence-insufficient.
      // Absent/terminal incomplete history expires without claiming success.
      const since=missing.get(id);
      if(since!==undefined&&!run?.active&&now()-since>=missingRetentionMs) {
        retire(id);remember(terminal,id);
      }
    }
    return notices;
  }
  return {reconcile,forget:retire,incompleteIds:()=>[...missing.keys()],keys:():RunNoticeState=>({
    active:[...active],terminal:[...terminal],attention:[...attention],
    members:[...members].map(([id,ids])=>[id,[...ids]]),missingSince:[...missing],
  })};
}

// A successful primary write is authoritative even when obsolete-key cleanup fails.
export function writeRunNoticeState(
  storage: Pick<Storage, "setItem" | "removeItem">,
  key: string,
  serialized: string,
  legacyKeys: readonly string[],
): boolean {
  try {
    storage.setItem(key, serialized);
  } catch {
    return false;
  }
  for (const legacyKey of legacyKeys) {
    try { storage.removeItem(legacyKey); } catch { /* Legacy cleanup is best-effort. */ }
  }
  return true;
}

// Cache only confirmed writes; failed persistence must be retried next poll.
export function createRunNoticePersistence(write: (serialized: string) => boolean) {
  let persisted: string | undefined;
  return (state: RunNoticeState) => {
    const serialized = JSON.stringify(state);
    if (serialized !== persisted && write(serialized)) persisted = serialized;
  };
}
