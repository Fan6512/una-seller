import { useEffect, useRef } from "react";
import { listingErrorMessage, storeRequest, type ListingSyncTask } from "./stores";
import { useOperationFeedback } from "./operationFeedbackContext";

type FeedbackTaskHandle = {
  update(title: string, progress?: number, description?: string): void;
  finish(kind: "success" | "error" | "warning" | "info", title: string, description?: string): void;
};

const reviewReasons: Record<string, string> = {
  detail_field_format: "商品详情字段格式异常",
  detail_payload_unreadable: "商品详情无法解析，归属待核实",
  detail_identity_mismatch: "商品归属与店铺授权不一致",
  listing_scan_cursor_rejected: "平台拒绝了扫描游标，可重新开始扫描",
};

function tracked(task: ListingSyncTask) {
  return task.state === "queued" || task.state === "running" ||
    task.state === "retry_wait" || task.state === "needs_review";
}

function executing(task: ListingSyncTask) {
  return task.state === "queued" || task.state === "running" || task.state === "retry_wait";
}

function taskLabel(task: ListingSyncTask) {
  const store = task.store_nickname || (task.store_id ? "店铺 " + task.store_id.slice(0, 8) : "店铺");
  const scope = [task.site_id, task.logistic_type].filter(Boolean).join("/");
  return store + (scope ? " · " + scope : "");
}

function pendingReviewCount(task: ListingSyncTask) {
  return task.needs_review ?? (task.state === "needs_review" ? 1 : 0);
}

function taskProgress(task: ListingSyncTask) {
  const count = task.scan_complete ? task.processed : task.discovered;
  const total = task.total ?? (task.scan_complete ? task.discovered : null);
  return { count, total, ratio: total && total > 0 ? Math.min(0.99, count / total) : undefined };
}

function taskDescription(task: ListingSyncTask) {
  const progress = taskProgress(task);
  const label = taskLabel(task);
  const counts = "保存 " + task.saved + " · 跳过 " + task.skipped + " · 部分响应 " + task.partial +
    " · 待核实 " + pendingReviewCount(task);
  if (task.state === "needs_review") {
    const reason = task.review?.reason
      ? (reviewReasons[task.review.reason] ?? task.review.reason)
      : listingErrorMessage(task.error_code);
    return label + " · 等待人工核实 · " + reason + " · " + counts;
  }
  if (task.state === "retry_wait") {
    return label + " · 等待自动重试 · " + counts + " · 服务器后台同步中，关闭客户端不影响同步";
  }
  if (task.state === "queued" && !task.scan_complete && task.discovered === 0) {
    return label + " · 任务排队中 · " + counts + " · 服务器后台同步中，关闭客户端不影响同步";
  }
  if (!task.scan_complete) {
    return label + " · 已发现 " + progress.count + "/" + (progress.total ?? "未知") +
      " 件 · " + counts + " · 服务器后台同步中，关闭客户端不影响同步";
  }
  return label + " · 已处理 " + task.processed + "/" + (progress.total ?? task.discovered) +
    " 件 · " + counts + " · 服务器后台同步中，关闭客户端不影响同步";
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
    return {
      kind: "warning" as const,
      title: "商品同步暂停，等待人工核实",
      description: taskLabel(review) + " · " + reason + " · 保存 " + review.saved +
        " · 跳过 " + review.skipped + " · 部分响应 " + review.partial + " · 待核实 " + pendingReviewCount(review),
    };
  }
  const total = tasks.reduce((sum, task) => sum + task.discovered, 0);
  const saved = tasks.reduce((sum, task) => sum + task.saved, 0);
  const skipped = tasks.reduce((sum, task) => sum + task.skipped, 0);
  const partialCount = tasks.reduce((sum, task) => sum + task.partial, 0);
  return {
    kind: partial ? "warning" as const : "success" as const,
    title: partial ? "商品同步完成，部分商品需注意" : "商品同步完成",
    description: "共 " + total + " 件 · 保存 " + saved + " · 跳过 " + skipped + " · 部分响应 " + partialCount,
  };
}

// Mounted for the authenticated desktop session, independent of the visible page.
// The server owns the work; this monitor only reads durable status and drives Ding.
export default function ListingSyncMonitor() {
  const feedback = useOperationFeedback();
  const current = useRef<{ ids: string[]; handle: FeedbackTaskHandle } | null>(null);
  const seenTerminal = useRef(new Set<string>());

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
        const running = tasks.filter(tracked);
        const executingTasks = running.filter(executing);
        if (running.length > 0) {
          const ids = running.map(task => task.id).sort();
          const key = ids.join(",");
          if (!current.current || current.current.ids.join(",") !== key) {
            if (current.current) current.current.handle.finish("warning", "商品同步任务范围已变化");
            current.current = {
              ids,
              handle: feedback.task({ scope: "listing-sync", key }, "正在后台同步商品"),
            };
          }
          const knownTotals = running.every(task => {
            const value = task.total ?? (task.scan_complete ? task.discovered : null);
            return value !== null && value > 0;
          });
          const total = running.reduce((sum, task) => sum + (task.total ?? (task.scan_complete ? task.discovered : 0)), 0);
          const count = running.reduce((sum, task) => sum + (task.scan_complete ? task.processed : task.discovered), 0);
          const progress = knownTotals && total > 0 ? Math.min(0.99, count / total) : undefined;
          const needsReview = running.some(task => task.state === "needs_review");
          const rateLimited = running.some(task => task.state === "retry_wait" && task.error_code === "listing_rate_limited");
          const retrying = running.some(task => task.state === "retry_wait");
          const waitingToStart = running.every(task =>
            task.state === "queued" && !task.scan_complete && task.discovered === 0);
          const detailProcessing = executingTasks.length > 0 && executingTasks.every(task => task.scan_complete);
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
          const saved = running.reduce((sum, task) => sum + task.saved, 0);
          const skipped = running.reduce((sum, task) => sum + task.skipped, 0);
          const partial = running.reduce((sum, task) => sum + task.partial, 0);
          const needsReviewCount = running.reduce((sum, task) => sum + pendingReviewCount(task), 0);
          const counts = "保存 " + saved + " · 跳过 " + skipped + " · 部分响应 " + partial +
            " · 待核实 " + needsReviewCount;
          const description = running.length === 1
            ? taskDescription(running[0]!)
            : "正在同步 " + running.length + " 个店铺/站点范围 · 已处理或发现 " + count + "/" +
              (knownTotals ? total : "未知") + " 件 · " + counts + " · 服务器后台同步中，关闭客户端不影响同步";
          current.current.handle.update(title, progress, description);
        } else if (current.current) {
          const previous = current.current;
          const finished = tasks.filter(task => previous.ids.includes(task.id));
          if (finished.length === previous.ids.length && finished.every(task => !tracked(task))) {
            const result = terminalResult(finished);
            previous.handle.finish(result.kind, result.title, result.description);
            for (const task of finished) seenTerminal.current.add(task.id);
          } else {
            previous.handle.finish("warning", "商品同步状态已变化", "请重新进入已刊登商品查看服务器保存的同步结果");
          }
          current.current = null;
        } else {
          const recent = tasks.find(task =>
            !seenTerminal.current.has(task.id) &&
            (task.state === "needs_review" ||
              (task.finished_at && Date.now() - Date.parse(task.finished_at) < 10 * 60_000)));
          if (recent) {
            const result = terminalResult([recent]);
            const handle = feedback.task({ scope: "listing-sync", key: recent.id }, "商品同步状态");
            handle.finish(result.kind, result.title, result.description);
            seenTerminal.current.add(recent.id);
          }
        }
        if (seenTerminal.current.size > 50) {
          seenTerminal.current = new Set([...seenTerminal.current].slice(-25));
        }
        timer = setTimeout(poll, executingTasks.length > 0 ? 2_000 : 5_000);
      } catch {
        if (!stopped && !controller?.signal.aborted) timer = setTimeout(poll, 5_000);
      }
    };

    void poll();
    return () => {
      stopped = true;
      if (timer) clearTimeout(timer);
      controller?.abort();
    };
  }, [feedback]);

  return null;
}
