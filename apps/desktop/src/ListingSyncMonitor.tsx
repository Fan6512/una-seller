import { useEffect, useRef } from "react";
import { listingErrorMessage, storeRequest, type ListingSyncTask } from "./stores";
import { listingSyncAggregateProgress } from "./listingSyncProgress";
import { useOperationFeedback } from "./operationFeedbackContext";
import { publishBackgroundTasks, type BackgroundTaskSnapshot } from "./backgroundTaskStore";

type FeedbackTaskHandle = {
  update(title: string, progress?: number, description?: string): void;
  finish(kind: "success" | "error" | "warning" | "info", title: string, description?: string): void;
};

type ActiveFeedback = { ids: string[]; handle: FeedbackTaskHandle };

const SEEN_TERMINAL_STORAGE_KEY = "una-seller:listing-sync:seen-terminal";
const PREVIOUS_ACTIVE_STORAGE_KEY = "una-seller:listing-sync:previous-active";

function readStoredKeys(key: string): Set<string> {
  try {
    if (typeof window === "undefined") return new Set();
    const value: unknown = JSON.parse(window.localStorage.getItem(key) ?? "[]");
    return Array.isArray(value) ? new Set(value.filter((item): item is string => typeof item === "string")) : new Set();
  } catch {
    return new Set();
  }
}

function writeStoredKeys(key: string, values: Set<string>) {
  try {
    if (typeof window !== "undefined") {
      window.localStorage.setItem(key, JSON.stringify([...values].slice(-50)));
    }
  } catch {
    // In-memory notification tracking remains available if storage is disabled.
  }
}

function rememberTerminal(seen: Set<string>, active: Set<string>, key: string) {
  seen.add(key);
  if (seen.size > 50) {
    const retained = [...seen].slice(-25);
    seen.clear();
    retained.forEach(value => seen.add(value));
  }
  active.delete(key);
  writeStoredKeys(SEEN_TERMINAL_STORAGE_KEY, seen);
  writeStoredKeys(PREVIOUS_ACTIVE_STORAGE_KEY, active);
}

const reviewReasons: Record<string, string> = {
  detail_field_format: "商品详情字段格式异常",
  detail_payload_unreadable: "商品详情无法解析，归属待核实",
  detail_identity_mismatch: "商品归属与店铺授权不一致",
  listing_scan_incomplete: "平台报告的商品总数尚未全部发现，已暂停以防漏同步",
  listing_scan_cursor_rejected: "平台拒绝了扫描游标，可重新开始扫描",
};

function tracked(task: ListingSyncTask) {
  return task.state === "queued" || task.state === "running" ||
    task.state === "retry_wait" || task.state === "needs_review";
}

function executing(task: ListingSyncTask) {
  return task.state === "queued" || task.state === "running" || task.state === "retry_wait";
}

function pendingReviewCount(task: ListingSyncTask) {
  return task.needs_review ?? (task.state === "needs_review" ? 1 : 0);
}

function taskProgress(task: ListingSyncTask) {
  const count = task.scan_complete ? task.processed : task.discovered;
  const total = task.total ?? (task.scan_complete ? task.discovered : null);
  return { count, total, ratio: total && total > 0 ? Math.min(0.99, count / total) : undefined };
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
  const progress = taskProgress(task);
  const label = [task.store_nickname || "店铺", task.site_id, task.logistic_type].filter(Boolean).join(" · ");
  const counts = taskCounts(task);
  if (task.state === "needs_review") {
    const reason = task.review?.reason
      ? (reviewReasons[task.review.reason] ?? task.review.reason)
      : listingErrorMessage(task.error_code);
    return label + " · 待核实 · " + reason + " · " + counts;
  }
  if (task.state === "retry_wait") {
    const reason = task.error_code ? listingErrorMessage(task.error_code) : "";
    return label + " · 等待重试" + (reason ? " · " + reason : "") + " · " + counts + " · 后台运行 · 关闭客户端不影响同步";
  }
  if (task.state === "queued" && !task.scan_complete && task.discovered === 0) {
    return label + " · 排队中 · " + counts + " · 后台运行 · 关闭客户端不影响同步";
  }
  if (!task.scan_complete) {
    return label + " · 发现 " + progress.count + "/" + (progress.total ?? "未知") +
      " · " + counts + " · 后台运行 · 关闭客户端不影响同步";
  }
  return label + " · 处理 " + task.processed + "/" + (progress.total ?? task.discovered) +
    " · " + counts + " · 后台运行 · 关闭客户端不影响同步";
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

// Mounted for the authenticated desktop session, independent of the visible page.
// One Ding is maintained per durable parent run; completed child scopes remain
// in its aggregate until every child reaches a terminal state.
export default function ListingSyncMonitor() {
  const feedback = useOperationFeedback();
  const current = useRef(new Map<string, ActiveFeedback>());
  const seenTerminal = useRef(readStoredKeys(SEEN_TERMINAL_STORAGE_KEY));
  const previouslyActive = useRef(readStoredKeys(PREVIOUS_ACTIVE_STORAGE_KEY));

  useEffect(() => {
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let controller: AbortController | undefined;

    const poll = async () => {
      controller = new AbortController();
      try {
        const response = await storeRequest<{ items: ListingSyncTask[] }>(
          "/api/v1/stores/listing-sync-tasks", "GET",
          AbortSignal.any([controller.signal, AbortSignal.timeout(8_000)]),
        );
        if (stopped) return;
        const tasks = response.items ?? [];
        const groups = new Map<string, ListingSyncTask[]>();
        for (const task of tasks) {
          const key = task.run_id || "task:" + task.id;
          const group = groups.get(key) ?? [];
          group.push(task);
          groups.set(key, group);
        }

        const activeKeys = new Set<string>();
        for (const [key, group] of groups) {
          if (group.some(tracked)) activeKeys.add(key);
        }

        const islandTasks: BackgroundTaskSnapshot[] = [];
        for (const key of activeKeys) {
          const group = groups.get(key)!;
          const ids = group.map(task => task.id).sort();
          let entry = current.current.get(key);
          if (!entry) {
            entry = {
              ids,
              handle: feedback.task({ scope: "listing-sync", key }, "正在后台同步商品"),
            };
            current.current.set(key, entry);
          } else if (ids.join(",") !== entry.ids.join(",")) {
            // The parent run is immutable after creation. A changed child set
            // means the server replaced/repaired a run while this client was away.
            entry.handle.finish("warning", "商品同步任务范围已更新", "服务器已调整子任务集合，正在按最新状态重新汇总");
            entry = {
              ids,
              handle: feedback.task({ scope: "listing-sync", key: key + ":" + ids.join(",") }, "正在后台同步商品"),
            };
            current.current.set(key, entry);
          }

          const activeTasks = group.filter(tracked);
          const executingTasks = activeTasks.filter(executing);
          const aggregate = listingSyncAggregateProgress(group);
          const { scanning, current: count, total, ratio: progress } = aggregate;
          const needsReview = activeTasks.some(task => task.state === "needs_review");
          const rateLimited = activeTasks.some(task => task.state === "retry_wait" && task.error_code === "listing_rate_limited");
          const retrying = activeTasks.some(task => task.state === "retry_wait");
          const waitingToStart = executingTasks.length > 0 && executingTasks.every(task =>
            task.state === "queued" && !task.scan_complete && task.discovered === 0);
          const detailProcessing = executingTasks.length > 0 && !scanning;
          const title = needsReview && executingTasks.length === 0
            ? "部分站点等待人工核实"
            : needsReview
              ? "部分站点待核实，其他站点继续同步"
              : rateLimited
                ? "商品同步遇到限流，稍后自动继续"
                : retrying
                  ? "商品同步暂时中断，稍后自动继续"
                  : waitingToStart
                    ? "商品同步任务排队中"
                    : detailProcessing ? "正在处理商品详情" : "正在扫描商品";
          const saved = group.reduce((sum, task) => sum + task.saved, 0);
          const skipped = group.reduce((sum, task) => sum + task.skipped, 0);
          const partial = group.reduce((sum, task) => sum + task.partial, 0);
          const completedScopes = group.filter(task => task.state === "completed").length;
          const failedScopes = group.filter(task => task.state === "failed").length;
          const reviewScopes = group.filter(task => task.state === "needs_review").length;
          const description = group.length === 1
            ? taskDescription(group[0]!)
            : [
              "全店全站点",
              "范围 " + completedScopes + "/" + group.length,
              (detailProcessing ? "处理 " : "发现 ") + count + "/" + (total !== null ? total : "未知"),
              "保存 " + saved,
              ...(skipped > 0 ? ["跳过 " + skipped] : []),
              ...(partial > 0 ? ["部分响应 " + partial] : []),
              ...(reviewScopes > 0 ? ["待核实 " + reviewScopes] : []),
              ...(failedScopes > 0 ? ["失败 " + failedScopes] : []),
              ...(executingTasks.length > 0 ? ["后台运行 · 关闭客户端不影响同步"] : reviewScopes > 0 ? ["等待核实"] : []),
            ].join(" · ");
          entry.handle.update(title, progress, description);
          islandTasks.push({
            id: key,
            title: group.length === 1 ? taskLabel(group[0]!) + " 商品同步" : "全店商品同步",
            description: group.length === 1 ? taskDescription(group[0]!) :
              "站点 " + completedScopes + "/" + group.length + " · " + "发现 " + aggregate.current + "/" + (aggregate.total ?? "未知"),
            progress: progress ?? null,
            status: needsReview || hasFailed ? "attention" : retrying || waitingToStart ? "waiting" : "running",
          });
        }
        publishBackgroundTasks(islandTasks);

        for (const [key, entry] of current.current) {
          if (activeKeys.has(key)) continue;
          const group = groups.get(key) ?? [];
          const finished = group.filter(task => entry.ids.includes(task.id));
          if (finished.length === entry.ids.length && finished.every(task => !tracked(task))) {
            const result = terminalResult(finished);
            entry.handle.finish(result.kind, result.title, result.description);
            rememberTerminal(seenTerminal.current, previouslyActive.current, key);
          } else {
            entry.handle.finish("warning", "商品同步状态暂时不可用", "服务器仍保留任务数据；请重新进入已刊登商品查看最新状态");
          }
          current.current.delete(key);
        }

        for (const [key, group] of groups) {
          if (activeKeys.has(key) || current.current.has(key) || seenTerminal.current.has(key)) continue;
          if (!group.every(task => !tracked(task))) continue;
          // Only notify for runs known to be active before the previous app session.
          // Old terminal history is marked seen silently, avoiding a burst on first launch.
          if (previouslyActive.current.has(key)) {
            const result = terminalResult(group);
            const handle = feedback.task({ scope: "listing-sync", key }, "商品同步状态");
            handle.finish(result.kind, result.title, result.description);
          }
          rememberTerminal(seenTerminal.current, previouslyActive.current, key);
        }

        // Preserve active keys temporarily absent from the API response so a run
        // completed while the client was closed can still produce one terminal Ding.
        const nextActive = new Set(activeKeys);
        for (const key of previouslyActive.current) {
          if (!groups.has(key)) nextActive.add(key);
        }
        previouslyActive.current = nextActive;
        writeStoredKeys(PREVIOUS_ACTIVE_STORAGE_KEY, nextActive);
        writeStoredKeys(SEEN_TERMINAL_STORAGE_KEY, seenTerminal.current);
        timer = setTimeout(poll, activeKeys.size > 0 ? 2_000 : 5_000);
      } catch {
        if (!stopped && !controller?.signal.aborted) timer = setTimeout(poll, 5_000);
      }
    };

    void poll();
    return () => {
      stopped = true;
      if (timer) clearTimeout(timer);
      controller?.abort();
      for (const entry of current.current.values()) {
        entry.handle.finish("warning", "商品同步监控已暂停", "服务器后台任务会继续运行，重新打开客户端后可恢复进度");
      }
      current.current.clear();
    };
  }, [feedback]);

  return null;
}
