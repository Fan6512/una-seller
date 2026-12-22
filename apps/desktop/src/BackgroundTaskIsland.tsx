import { useEffect, useId, useLayoutEffect, useRef, useState, useSyncExternalStore } from "react";
import { toast } from "@yusufceng1z/ding-react";
import Icon from "./Icon";
import { Tooltip } from "./uiInteractions";
import { Button } from "./ui";
import type { BackgroundTaskStore, BackgroundTaskSnapshot } from "./backgroundTaskStore";
import CopyBatchHistory from "./CopyBatchHistory";
import { copyBatchEnabled } from "./stores";
import { listingSyncPercent } from "./listingSyncProgress";

function Progress({task,stale}: {task:Pick<BackgroundTaskSnapshot,"title"|"progress">;stale:boolean}) {
  const percent = stale ? null : listingSyncPercent(task.progress ?? undefined);
  if (percent === null) return null;
  return <div className="background-task-progress" role="progressbar" aria-label={task.title+"进度"}
    aria-valuemin={0} aria-valuemax={100} aria-valuenow={percent}>
    <span style={{transform:"scaleX("+percent/100+")"}}/>
  </div>;
}

export default function BackgroundTaskIsland({store,onOpenListings,onOpenChange,onDismissAttention,accountId,copyDisabled,onOpenProduct}: {accountId?:string;copyDisabled?:boolean;onOpenProduct?:(id:string)=>void;store:BackgroundTaskStore;onOpenListings:()=>void;onOpenChange?:(open:boolean)=>void;onDismissAttention?:(id:string)=>boolean}) {
  const {tasks,freshness} = useSyncExternalStore(store.subscribe,store.getSnapshot,store.getSnapshot);
  // Collapse throughout Ding's enter/open/exit lifecycle, including foreground
  // loading. The toolbar entry remains reachable; the panel is independent.
  const ding = useSyncExternalStore(toast.subscribe,toast.getState,toast.getState);
  const dingVisible = ding.toasts.length>0;
  const [open,setOpen] = useState(false);
  const island = useRef<HTMLDivElement>(null);
  const id = useId();
  const stale = freshness==="stale";
  const attention = tasks.filter(task=>task.stale||task.status==="attention").length;
  const running = tasks.filter(task=>!task.stale&&task.status==="running").length;
  const waiting = tasks.filter(task=>!task.stale&&["queued","retry_wait","waiting"].includes(task.status)).length;
  const single = tasks.length===1 ? tasks[0] : undefined;
  const compact = tasks.length===0 || dingVisible;
  const percent = !stale && single && !single.stale ? listingSyncPercent(single.progress ?? undefined) : null;
  const label = stale ? "任务状态待刷新" : tasks.length>1 ? tasks.length+" 项后台任务" :
    single?.stale ? "任务待核实" : attention ? attention+" 项待处理" :
    single ? (single.status==="retry_wait"?"等待重试":single.status==="queued"?"排队中":single.status==="waiting"?"等待执行":"商品同步") :
    freshness==="loading" ? "正在读取后台任务" : "后台任务";
  const summary = label + (single ? " · "+single.title : "") + (percent!==null ? " · "+percent+"%" : "");
  function restoreFocus() { island.current?.querySelector<HTMLButtonElement>(".background-task-trigger")?.focus({preventScroll:true}); }
  function changeOpen(next:boolean) {setOpen(next);onOpenChange?.(next);}
  function dismiss(restore:boolean) {changeOpen(false);if(restore)restoreFocus();}
  useLayoutEffect(()=>{if(open)island.current?.querySelector<HTMLButtonElement>(".background-task-close")?.focus({preventScroll:true});},[open]);
  useEffect(()=>{
    if(!open)return;
    const outside=(event:PointerEvent)=>{if(event.target instanceof Node && !island.current?.contains(event.target))changeOpen(false);};
    const escape=(event:KeyboardEvent)=>{
      const root=island.current;
      if(event.key==="Escape" && !event.isComposing && !event.defaultPrevented && root?.contains(document.activeElement)){
        event.preventDefault();event.stopPropagation();changeOpen(false);
        root.querySelector<HTMLButtonElement>(".background-task-trigger")?.focus({preventScroll:true});
      }
    };
    document.addEventListener("pointerdown",outside,true);
    document.addEventListener("keydown",escape,true);
    return()=>{document.removeEventListener("pointerdown",outside,true);document.removeEventListener("keydown",escape,true);};
  },[open,onOpenChange]);
  return <div ref={island} className="background-task-island" data-compact={compact} data-stale={stale}>
    <Tooltip<HTMLButtonElement> text={summary} enabled={!open}>{binding=>
      <button {...binding} type="button" className="background-task-trigger" data-attention={attention>0||stale}
        aria-label={"后台任务："+summary} aria-expanded={open} aria-controls={open?id:undefined}
        onClick={()=>open?dismiss(true):changeOpen(true)}>
        <span className={"background-task-glyph"+(!stale&&running>0&&!attention?" is-running":"")}>
          <Icon name={attention||stale?"warning":running>0?"refresh":"operations"} size={16}/>
        </span>
        {!compact&&<><span className="background-task-label">{label}</span>
          {percent!==null&&<span className="background-task-number">{percent}%</span>}
          {percent!==null&&<span className="background-task-track" aria-hidden="true"><span style={{transform:"scaleX("+percent/100+")"}}/></span>}
        </>}
      </button>}</Tooltip>
    {open&&<section id={id} className="background-task-popover" role="region" aria-label="后台任务详情">
      <header><strong>后台任务</strong><Button variant="ghost" size="compact" className="background-task-close" onClick={()=>dismiss(true)}>收起</Button></header>
      {stale&&<p className="background-task-stale">状态暂时不可用，等待自动刷新。以下为上次状态。</p>}
      {!tasks.length?<p className="background-task-empty">{freshness==="loading"?"正在读取后台任务…":stale?"暂无已确认任务状态":"当前没有运行中的后台任务"}</p>:
        <ul>{tasks.map(task=><li key={task.id}>
          <div className="background-task-row"><strong>{task.title}</strong><span data-status={task.stale?"attention":task.status}>{task.stale?"证据不足":task.status==="attention"?"待处理":task.status==="retry_wait"?"等待重试":task.status==="queued"?"排队中":task.status==="waiting"?"等待中":"运行中"}</span></div>
          {task.stale&&<p className="background-task-stale">范围未确认，以下为上次已确认信息（如有）。</p>}
          <p>{task.description}</p>{task.dismissible&&onDismissAttention&&<Button variant="ghost" size="compact" onClick={()=>{if(onDismissAttention(task.id)){store.dismiss(task.id);island.current?.querySelector<HTMLButtonElement>(".background-task-close")?.focus();}}}>清除提醒</Button>}<Progress task={task} stale={stale||!!task.stale}/>
          <ul className="background-task-scopes">{task.scopes.map(scope=><li key={scope.id}>
            <div className="background-task-row"><strong>{scope.label}</strong><span>{scope.status}</span></div>
            <p>{scope.description}</p><Progress task={{title:scope.label,progress:scope.progress}} stale={stale||!!task.stale}/>
          </li>)}</ul>
        </li>)}</ul>}
      {copyBatchEnabled&&accountId&&onOpenProduct&&<CopyBatchHistory key={accountId} accountId={accountId} disabled={!!copyDisabled} onOpenProduct={id=>{dismiss(true);onOpenProduct(id);}}/>}
      <footer><span>{stale?"等待刷新":running+" 运行 · "+waiting+" 等待 · "+attention+" 待处理"}</span>
        <Button variant="ghost" size="compact" onClick={()=>{dismiss(true);onOpenListings();}}>已刊登商品</Button></footer>
    </section>}
  </div>;
}
