import { useEffect } from "react";
import { listingErrorMessage, storeRequest, type ListingSyncTask } from "./stores";
import { listingSyncAggregateProgress, listingSyncCountLabel, listingSyncGroupTitle, listingSyncScopeCounts } from "./listingSyncProgress";
import { useOperationFeedback } from "./operationFeedbackContext";
import { createRunNoticeTracker, type BackgroundTaskStore, type BackgroundTaskSnapshot, type RunObservation } from "./backgroundTaskStore";

const STORAGE_PREFIX = "una-seller:listing-sync:";
function accountKeys(accountId: string) {
  const suffix = ":" + encodeURIComponent(accountId);
  return {active:STORAGE_PREFIX+"previous-active"+suffix,terminal:STORAGE_PREFIX+"seen-terminal"+suffix,attention:STORAGE_PREFIX+"seen-attention"+suffix};
}

function readStoredKeys(key: string): Set<string> {
  try {
    if (typeof window === "undefined") return new Set();
    const value: unknown = JSON.parse(window.localStorage.getItem(key) ?? "[]");
    return Array.isArray(value) ? new Set(value.filter((item): item is string => typeof item === "string")) : new Set();
  } catch {
    return new Set();
  }
}

function writeStoredKeys(key: string, values: readonly string[]) {
  try {
    if (typeof window !== "undefined") {
      window.localStorage.setItem(key, JSON.stringify(values.slice(-50)));
    }
  } catch {
    // In-memory notification tracking remains available if storage is disabled.
  }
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
  if (review > 0 && task.state !== "needs_review") parts.push("待核实 " + review);
  return parts.join(" · ");
}

function taskDescription(task: ListingSyncTask) {
  const label = [task.store_nickname || "店铺", task.site_id, task.logistic_type].filter(Boolean).join(" · ");
  const { total, discovered, processed } = listingSyncScopeCounts(task);
  if (task.state === "needs_review") {
    const reason = task.review?.reason
      ? (reviewReasons[task.review.reason] ?? task.review.reason)
      : listingErrorMessage(task.error_code);
    return label + " · 待核实 · " + reason;
  }
  if (task.state === "retry_wait") {
    const reason = task.error_code ? listingErrorMessage(task.error_code) : "";
    return label + " · 等待自动重试" + (reason ? " · " + reason : "");
  }
  if (task.state === "queued" && !task.scan_complete && task.discovered === 0) {
    return label + " · 排队中";
  }
  return label + (task.scan_complete
    ? " · 已处理 " + processed + "/" + (total ?? "未知")
    : " · 已发现 " + discovered + "/" + (total ?? "未知"));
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
  return task.state === "failed" ? listingErrorMessage(task.error_code) : taskDescription(task);
}

// Existing single poll is the only producer. Ding receives finite notices;
// the toolbar owns the long-running progress snapshot.
export default function ListingSyncMonitor({accountId, taskStore}: {accountId:string;taskStore:BackgroundTaskStore}) {
  const feedback = useOperationFeedback();
  useEffect(() => {
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let controller: AbortController | undefined;
    const keys = accountKeys(accountId);
    const tracker = createRunNoticeTracker({
      active:[...readStoredKeys(keys.active)], terminal:[...readStoredKeys(keys.terminal)],
      attention:[...readStoredKeys(keys.attention)],
    });
    taskStore.clear();
    const poll = async () => {
      controller = new AbortController();
      try {
        const response = await storeRequest<{ items: ListingSyncTask[] }>(
          "/api/v1/stores/listing-sync-tasks", "GET",
          AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)]),
        );
        if (stopped) return;
        const groups = new Map<string, ListingSyncTask[]>();
        for (const task of response.items ?? []) {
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
            .map(task => taskLabel(task) + " · " + describeScope(task)).join("；");
          observations.push({id,members:group.map(task=>task.id),active,attention,label,
            attentionDescription:reason,terminal:terminalResult(group)});
          if (!active) continue;
          const aggregate = listingSyncAggregateProgress(group);
          const completed = group.filter(task => task.state === "completed").length;
          islandTasks.push({
            id, title: label + " · 商品同步",
            description: listingSyncGroupTitle(group) + " · 站点 " + completed + "/" + group.length + " · " + listingSyncCountLabel(aggregate),
            progress: aggregate.ratio ?? null, status: attention ? "attention" : running ? "running" : "waiting",
            scopes: group.map(task => ({id:task.id,label:taskLabel(task),status:scopeStatus(task),
              description:describeScope(task),progress:listingSyncAggregateProgress([task]).ratio ?? null})).sort((a,b)=>a.id.localeCompare(b.id)),
          });
        }
        const notices = tracker.reconcile(observations);
        taskStore.publish(islandTasks);
        const state = tracker.keys();
        writeStoredKeys(keys.active,state.active); writeStoredKeys(keys.terminal,state.terminal); writeStoredKeys(keys.attention,state.attention);
        if (notices.length === 1) {
          const notice = notices[0]!;
          feedback.notice({scope:"listing-sync",key:notice.id},notice.kind,notice.title,notice.description);
        } else if (notices.length > 1) {
          const kind = notices.some(n=>n.kind==="error") ? "error" : notices.some(n=>n.kind==="warning") ? "warning" :
            notices.some(n=>n.kind==="success") ? "success" : "info";
          feedback.notice({scope:"listing-sync",key:"transitions"},kind,notices.length+" 项商品同步状态更新",
            notices.slice(0,3).map(n=>n.title).join(" · ") + (notices.length>3?" · 另 "+(notices.length-3)+" 项":""));
        }
        timer = setTimeout(poll, islandTasks.length > 0 ? 2_000 : 5_000);
      } catch {
        if (!stopped && !controller?.signal.aborted) {
          taskStore.markStale(); timer = setTimeout(poll, 5_000);
        }
      }
    };
    void poll();
    return () => { stopped = true; if (timer) clearTimeout(timer); controller?.abort(); taskStore.clear(); };
  }, [feedback,accountId,taskStore]);
  return null;
}
