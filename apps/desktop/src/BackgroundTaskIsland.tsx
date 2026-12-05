import { useEffect, useState, useSyncExternalStore } from "react";
import { getBackgroundTasks, subscribeBackgroundTasks } from "./backgroundTaskStore";

export default function BackgroundTaskIsland() {
  const tasks = useSyncExternalStore(subscribeBackgroundTasks, getBackgroundTasks, getBackgroundTasks);
  const [open, setOpen] = useState(false);

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") setOpen(false);
    };
    const onPointerDown = (event: PointerEvent) => {
      const target = event.target;
      if (target instanceof Element && !target.closest(".background-task-island")) setOpen(false);
    };
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("pointerdown", onPointerDown);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("pointerdown", onPointerDown);
    };
  }, [open]);

  const attention = tasks.filter(task => task.status === "attention").length;
  const waiting = tasks.filter(task => task.status === "waiting").length;
  const running = tasks.filter(task => task.status === "running").length;
  const single = tasks.length === 1 ? tasks[0] : null;
  const label = attention > 0 ? attention + " 项待处理"
    : tasks.length > 1 ? tasks.length + " 个任务运行中"
      : single?.title ?? "";

  return <div className="background-task-island">
    <button type="button" className={"background-task-trigger" + (attention ? " has-attention" : "")}
      aria-expanded={open} aria-controls="background-task-popover"
      aria-label={tasks.length ? "后台任务：" + label : "后台任务"} onClick={() => setOpen(value => !value)}>
      {tasks.length === 1 && single?.status === "running"
        ? <span className="background-task-spinner" aria-hidden="true" />
        : <span className="background-task-symbol" aria-hidden="true">{attention ? "!" : "↗"}</span>}
      <span className="background-task-trigger-label">{tasks.length ? label : "后台任务"}</span>
      {single?.progress !== null && single?.progress !== undefined && tasks.length === 1
        ? <span className="background-task-trigger-progress">{Math.round(single.progress * 100)}%</span>
        : tasks.length > 0 ? <span className="background-task-trigger-count">{tasks.length}</span> : null}
      {single?.progress !== null && single?.progress !== undefined && tasks.length === 1
        ? <span className="background-task-trigger-track"><span style={{ width: Math.round(single.progress * 100) + "%" }} /></span>
        : null}
      <span className="background-task-chevron" aria-hidden="true">{open ? "⌃" : "⌄"}</span>
    </button>
    {open && <section id="background-task-popover" className="background-task-popover"
      role="region" aria-label="后台任务详情">
      <header><strong>后台任务</strong><span>{tasks.length} 项</span></header>
      {tasks.length === 0
        ? <p className="background-task-empty">当前没有运行中的后台任务</p>
        : <ul>{tasks.map(task => <li key={task.id}>
          <div className="background-task-row-title">
            <strong>{task.title}</strong>
            <span className={"background-task-status status-" + task.status}>
              {task.status === "attention" ? "待处理" : task.status === "waiting" ? "等待中" : "运行中"}
            </span>
          </div>
          <p>{task.description}</p>
          {task.progress !== null && <div className="background-task-progress" role="progressbar"
            aria-label={task.title + "进度"} aria-valuemin={0} aria-valuemax={100}
            aria-valuenow={Math.round(task.progress * 100)}>
            <span style={{ width: Math.round(task.progress * 100) + "%" }} />
          </div>}
        </li>)}</ul>}
      <footer>
        <span>{running} 运行 · {waiting} 等待 · {attention} 待处理</span>
        <button type="button" onClick={() => setOpen(false)}>收起</button>
      </footer>
    </section>}
  </div>;
}
