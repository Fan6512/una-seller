// Business state only. The renderer owns display duration and animation.
export type FeedbackKind = "success" | "error" | "warning" | "info" | "loading";
export type FeedbackView = {
  id: number;
  kind: FeedbackKind;
  title: string;
  description?: string;
  count?: number;
  progress?: number;
  // Presentation-only updates may refresh a live notice without reopening a dismissed toast.
  presentationOnly?: boolean;
};
type Outcome = "success" | "failed" | "skipped";
type Identity = { scope: string; key: string };
type BatchCounts = { success: number; failed: number; skipped: number };

// One visible owner; older operations still finish in their business pages,
// but cannot overwrite newer global feedback. No business retries are implied.
export function createFeedback(render: (view: FeedbackView | null) => void, now = Date.now) {
  let sequence = 0;
  let active: { view: FeedbackView; identity: Identity; at: number; single: boolean } | null = null;
  let pendingNotice: Identity | null = null;
  let deferred: {identity:Identity;view:Omit<FeedbackView,"id">;count:number} | null = null;
  let foregroundAt = -Infinity;
  let foregroundId: number | null = null;
  function present(view: FeedbackView | null) {
    try {
      render(view);
    } catch {
      // Feedback is optional presentation. Keep business results, locks and
      // state transitions independent of any synchronous renderer failure.
      // Do not log notification content or retry business operations here.
    }
  }
  function start(identity: Identity, view: Omit<FeedbackView, "id">, single = false) {
    if (!single || pendingNotice?.scope !== identity.scope || pendingNotice.key !== identity.key) {
      pendingNotice = null;
    }
    const id = ++sequence;
    active = { view: { ...view, id }, identity, at: now(), single };
    foregroundId = id; foregroundAt = now();
    present(active.view);
    return id;
  }
  function update(id: number, view: Omit<FeedbackView, "id">) {
    if (active?.view.id !== id) return;
    active.view = { ...view, id };
    if (foregroundId === id) foregroundAt = now();
    present(active.view);
  }
  function notify(identity: Identity, kind: FeedbackKind, title: string): void;
  function notify(identity: Identity): (kind: FeedbackKind, title: string) => void;
  function notify(identity: Identity, kind?: FeedbackKind, title?: string) {
    if (kind === undefined || title === undefined) {
      // Async notifications from the same operation can aggregate. A newer task or scope supersedes them.
      if (pendingNotice?.scope !== identity.scope || pendingNotice.key !== identity.key) pendingNotice = { ...identity };
      const ticket = pendingNotice;
      return (result: FeedbackKind, message: string) => {
        if (pendingNotice === ticket) notify(identity, result, message);
      };
    }
    if (pendingNotice?.scope !== identity.scope || pendingNotice.key !== identity.key) pendingNotice = null;
    if (active?.single && active.identity.scope === identity.scope &&
        active.identity.key === identity.key && active.view.kind === kind &&
        active.view.title === title && now() - active.at <= 1500) {
      active.at = now();
      update(active.view.id, { kind, title, count: (active.view.count ?? 1) + 1 });
      return;
    }
    start(identity, { kind, title }, true);
  }
  // One bounded deferred summary, serviced by the existing monitor poll.
  // Never invalidate foreground task handles or async notification tickets.
  function flushNotices() {
    if (!deferred || (active && active.view.id === foregroundId && active.view.kind === "loading") ||
        now() - foregroundAt < 5_000) return;
    const next = deferred; deferred = null;
    const id = ++sequence;
    active = {view:{...next.view,id},identity:next.identity,at:now(),single:false};
    present(active.view);
  }
  function notice(identity: Identity, kind: Exclude<FeedbackKind, "loading">, title: string, description?: string) {
    const weight = {info:0,success:1,warning:2,error:3,loading:0};
    if (!deferred) deferred={identity,view:{kind,title,description},count:1};
    else {
      const previous=deferred;
      const priority=weight[kind]>=weight[previous.view.kind]?kind:previous.view.kind;
      deferred={identity,view:{kind:priority,title:"后台任务状态更新",description:(previous.count+1)+" 项状态变化 · "+title},count:previous.count+1};
    }
    flushNotices();
  }
  function relabelNotice(identity: Identity, title: string, description?: string) {
    if (deferred?.count === 1 && deferred.identity.scope === identity.scope &&
        deferred.identity.key === identity.key) {
      deferred = {...deferred,view:{...deferred.view,title,description}};
    }
    if (active && !active.single && active.identity.scope === identity.scope &&
        active.identity.key === identity.key && active.view.kind !== "loading" &&
        active.view.title !== "后台任务状态更新" &&
        (active.view.title !== title || active.view.description !== description)) {
      update(active.view.id,{...active.view,title,description,presentationOnly:true});
    }
  }
  function task(identity: Identity, title: string) {
    const id = start(identity, { kind: "loading", title });
    let finished = false;
    return {
      update(title: string, progress?: number, description?: string) {
        if (finished) return;
        if (progress !== undefined && (!Number.isFinite(progress) || progress < 0 || progress > 1)) return;
        update(id, { kind: "loading", title, progress, description });
      },
      finish(kind: Exclude<FeedbackKind, "loading">, title: string, description?: string) {
        if (finished) return;
        finished = true;
        update(id, { kind, title, description });
      },
    };
  }
  function batch(identity: Identity, title: string, total: number) {
    if (!Number.isSafeInteger(total) || total <= 0) throw new RangeError("invalid feedback batch size");
    const id = start(identity, { kind: "loading", title, description: "0/" + total, progress: 0 });
    const seen = new Set<string>();
    const counts: BatchCounts = { success: 0, failed: 0, skipped: 0 };
    let finished = false;
    const description = () => "成功 " + counts.success + " · 失败 " + counts.failed +
      " · 跳过 " + counts.skipped + " · 已处理 " + seen.size + "/" + total;
    return {
      record(itemId: string, outcome: Outcome) {
        if (finished || !itemId || seen.has(itemId) || seen.size >= total) return;
        seen.add(itemId);
        counts[outcome]++;
        update(id, { kind: "loading", title, description: description(), progress: seen.size / total });
      },
      finish(finalTitle = title) {
        if (finished) return;
        finished = true;
        const kind = seen.size < total || counts.skipped > 0 || counts.failed > 0
          ? (counts.failed === total ? "error" : "warning") : "success";
        update(id, { kind, title: finalTitle, description: description() });
      },
    };
  }
  function clear() {
    active = null;
    pendingNotice = null; deferred = null; foregroundId = null; foregroundAt = -Infinity;
    present(null);
  }
  return { notify, notice, relabelNotice, flushNotices, task, batch, clear };
}
