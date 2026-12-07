// One instance per authenticated workspace; no global account data or extra poll.
export type BackgroundTaskStatus = "running" | "waiting" | "attention";
export type BackgroundTaskScope = {
  id: string; label: string; description: string; status: string; progress: number | null;
};
export type BackgroundTaskSnapshot = {
  id: string; title: string; description: string; status: BackgroundTaskStatus;
  progress: number | null; scopes: readonly BackgroundTaskScope[];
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
    publish(tasks: readonly BackgroundTaskSnapshot[], incompleteIds: readonly string[] = []) {
      const incomplete = new Set(incompleteIds);
      const previous = new Map(snapshot.tasks.map(task => [task.id, task]));
      // Keep last confirmed data for incomplete runs, not a percentage
      // computed from a temporarily incomplete denominator.
      const next = tasks.filter(task => !incomplete.has(task.id));
      for (const id of incomplete) {
        const last = previous.get(id) ?? tasks.find(task => task.id === id);
        if (last) next.push(last);
      }
      const copy = next.map(task => ({ ...task, scopes: task.scopes.map(scope => ({ ...scope })) }));
      replace({ freshness: incomplete.size ? "stale" : "fresh", tasks: copy.sort((a,b) => a.id.localeCompare(b.id)) });
    },
    markStale() { replace({ freshness: "stale", tasks: snapshot.tasks }); },
    clear() { replace({ freshness: "loading", tasks: [] }); },
  };
}
export type BackgroundTaskStore = ReturnType<typeof createBackgroundTaskStore>;
export type RunNotice = { id: string; kind: "success" | "error" | "warning" | "info"; title: string; description?: string };
export type RunObservation = {
  id: string; members: readonly string[]; active: boolean; attention: boolean;
  label: string; attentionDescription?: string; terminal: Omit<RunNotice, "id">;
};

// Transition notifications only. Caller persists account-scoped IDs, not payloads.
export function createRunNoticeTracker(initial: { active?: readonly string[]; terminal?: readonly string[]; attention?: readonly string[] } = {}) {
  const active = new Set(initial.active), terminal = new Set(initial.terminal), attention = new Set(initial.attention);
  const members = new Map<string, readonly string[]>();
  const missing = new Set<string>();
  function reconcile(runs: readonly RunObservation[]): RunNotice[] {
    const notices: RunNotice[] = [];
    const byId = new Map(runs.map(run => [run.id, run]));
    for (const run of runs) {
      const id = run.id, prior = members.get(id);
      const completeMembership = !prior || prior.every(member => run.members.includes(member));
      if (run.active) {
        if (!active.has(id)) {
          terminal.delete(id); attention.delete(id);
          if (!run.attention) notices.push({id,kind:"info",title:"商品后台同步已开始",description:run.label});
        }
        if (run.attention && !attention.has(id)) {
          attention.add(id);
          notices.push({id,kind:"warning",title:"商品同步需要关注",description:run.attentionDescription || run.label});
        }
        if (!completeMembership) {
          if (!missing.has(id)) notices.push({id,kind:"warning",title:"商品同步状态暂时不可用",description:run.label});
          missing.add(id);
        } else {
          if (prior && prior.length !== run.members.length)
            notices.push({id,kind:"warning",title:"商品同步任务范围已更新",description:run.label});
          missing.delete(id);
        }
        active.add(id); members.set(id,[...new Set([...(prior??[]),...run.members])]);
      } else if (completeMembership) {
        if (active.has(id) && !terminal.has(id)) notices.push({id,...run.terminal});
        terminal.add(id); active.delete(id); attention.delete(id); members.delete(id); missing.delete(id);
      } else if (!missing.has(id)) {
        missing.add(id); notices.push({id,kind:"warning",title:"商品同步状态暂时不可用",description:run.label});
      }
    }
    for (const id of active) if (!byId.has(id) && !missing.has(id)) {
      missing.add(id); notices.push({id,kind:"warning",title:"商品同步状态暂时不可用"});
    }
    return notices;
  }
  return { reconcile, incompleteIds: () => [...missing],
    keys: () => ({active:[...active],terminal:[...terminal].slice(-50),attention:[...attention].slice(-50)}) };
}
