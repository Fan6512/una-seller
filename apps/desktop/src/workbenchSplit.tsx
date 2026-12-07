import { useCallback, useEffect, useState, type PointerEvent, type RefObject, type KeyboardEvent } from "react";
import { SegmentedControl } from "./uiInteractions";
import { parseWorkbenchView, effectiveWorkbenchView, type WorkbenchView } from "./workbenchPresentation";

const PRESETS = [30, 50, 70] as const;
const MIN_RATIO = 25;
const MAX_RATIO = 75;

function clampRatio(value: number): number {
  return Math.max(MIN_RATIO, Math.min(MAX_RATIO, value));
}

function snapRatio(value: number): number {
  return PRESETS.reduce((nearest, candidate) =>
    Math.abs(candidate - value) < Math.abs(nearest - value) ? candidate : nearest, PRESETS[0]);
}

export function useWorkbenchSplit(storageKey: string, defaultRatio = 30) {
  const [ratio, setRatio] = useState(defaultRatio);
  // Persist only explicit preference, not the temporary list-only fallback.
  const viewKey=storageKey+":view";
  const [view, setView] = useState<WorkbenchView>(() => {
    try { return parseWorkbenchView(window.localStorage.getItem(viewKey)); }
    catch { return "split"; }
  });
  useEffect(()=>{
    try { window.localStorage.setItem(viewKey,view); }
    catch { /* restricted profile: keep session preference */ }
  },[viewKey,view]);

  useEffect(() => {
    try {
      const stored = Number(window.localStorage.getItem(storageKey));
      if (PRESETS.includes(stored as typeof PRESETS[number])) setRatio(stored);
    } catch {
      // Storage can be unavailable in restricted desktop profiles; keep the default.
    }
  }, [storageKey]);

  const update = useCallback((value: number) => setRatio(clampRatio(value)), []);
  const commit = useCallback((value = ratio) => {
    const snapped = snapRatio(clampRatio(value));
    setRatio(snapped);
    try {
      window.localStorage.setItem(storageKey, String(snapped));
    } catch {
      // The current session still keeps the selected ratio if persistence is blocked.
    }
  }, [ratio, storageKey]);

  const revealDetail = () => setView(current => current === "list" ? "split" : current);
  return { ratio, update, commit, view, setView, revealDetail };
}

type WorkbenchSplitterProps = {
  containerRef: RefObject<HTMLDivElement | null>;
  ratio: number;
  onRatioChange: (value: number) => void;
  onCommit: (value: number) => void;
};

export function WorkbenchSplitter({ containerRef, ratio, onRatioChange, onCommit }: WorkbenchSplitterProps) {
  const valueFromPointer = (event: PointerEvent<HTMLDivElement>) => {
    const bounds = containerRef.current?.getBoundingClientRect();
    if (!bounds || bounds.width <= 0) return ratio;
    return clampRatio(((event.clientX - bounds.left) / bounds.width) * 100);
  };

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    let next: number | null = null;
    if (event.key === "ArrowLeft") next = ratio > 50 ? 50 : 30;
    if (event.key === "ArrowRight") next = ratio < 50 ? 50 : 70;
    if (event.key === "Home") next = PRESETS[0];
    if (event.key === "End") next = PRESETS[PRESETS.length - 1];
    if (next === null) return;
    event.preventDefault();
    const value = clampRatio(next);
    onRatioChange(value);
    onCommit(value);
  };

  return <div
    className="workspace-splitter"
    role="separator"
    aria-label="调整列表与编辑区宽度"
    aria-orientation="vertical"
    aria-valuemin={25}
    aria-valuemax={75}
    aria-valuenow={Math.round(ratio)}
    aria-valuetext={`${Math.round(ratio)} : ${Math.round(100 - ratio)}，释放后吸附到 30、50 或 70`}
    tabIndex={0}
    title="拖动调整比例；释放后吸附到 30:70、50:50 或 70:30"
    onKeyDown={onKeyDown}
    onPointerDown={event => {
      if (event.button !== 0) return;
      event.preventDefault();
      event.currentTarget.setPointerCapture(event.pointerId);
      onRatioChange(valueFromPointer(event));
    }}
    onPointerMove={event => {
      if (event.currentTarget.hasPointerCapture(event.pointerId)) {
        onRatioChange(valueFromPointer(event));
      }
    }}
    onPointerUp={event => {
      if (!event.currentTarget.hasPointerCapture(event.pointerId)) return;
      const value = valueFromPointer(event);
      event.currentTarget.releasePointerCapture(event.pointerId);
      onRatioChange(value);
      onCommit(value);
    }}
    onPointerCancel={event => {
      if (!event.currentTarget.hasPointerCapture(event.pointerId)) return;
      event.currentTarget.releasePointerCapture(event.pointerId);
      onCommit(ratio);
    }}
  />;
}

export function WorkbenchViewControls({view,onChange,detailAvailable=true}: {
  view:WorkbenchView;onChange:(view:WorkbenchView)=>void;detailAvailable?:boolean;
}) {
  return <div className="workbench-view-controls">
    <SegmentedControl label="工作台视图" value={effectiveWorkbenchView(view,detailAvailable)}
      items={[{id:"split",label:"分栏",disabled:!detailAvailable},{id:"list",label:"完整列表"},
        {id:"editor",label:"完整编辑",disabled:!detailAvailable}]}
      onChange={value=>{if(value==="split"||value==="list"||value==="editor")onChange(value);}}/>
  </div>;
}
