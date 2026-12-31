import { createRoot } from "react-dom/client";
import { createRef, useCallback, useEffect, useId, useLayoutEffect, useRef, useState,
  type ComponentPropsWithoutRef, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { createPortal } from "react-dom";
import Icon, { type IconName, type IconSize } from "./Icon";
import { Button, type ButtonVariant, type ControlSize } from "./ui";

type TooltipBinding<T extends HTMLElement> = { ref: RefObject<T | null>; "aria-describedby"?: string };
type Rect = { left: number; top: number; right: number; bottom: number; width: number; height: number };

export function tooltipPosition(a: Rect, b: Pick<Rect, "width" | "height">, view: Rect) {
  if (a.bottom <= view.top || a.top >= view.bottom || a.right <= view.left || a.left >= view.right) return null;
  if (b.width <= 0 || b.height <= 0 || b.width > view.width - 16 || b.height > view.height - 16) return null;
  const left = Math.max(view.left + 8, Math.min(a.left + (a.width - b.width) / 2, view.right - b.width - 8));
  const below = Math.max(view.top + 8, a.bottom + 6);
  const above = Math.min(view.bottom - b.height - 8, a.top - b.height - 6);
  const top = below + b.height <= view.bottom - 8 ? below : above >= view.top + 8 ? above : null;
  return top === null ? null : { left, top, ready: true };
}

type TooltipOwner = { dismiss: () => void };
let activeTooltip: TooltipOwner | null = null;

// Only one active short description. Use the binding on a native HTML anchor
// (for table cells, wrap the cell contents, not the td itself).
export function Tooltip<T extends HTMLElement = HTMLElement>({ text, describedBy, enabled = true, children }: {
  text: string; describedBy?: string; enabled?: boolean; children: (binding: TooltipBinding<T>) => ReactNode;
}) {
  const id = useId();
  const anchor = useRef<T>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const hovered = useRef(false);
  const overBubble = useRef(false);
  const focused = useRef(false);
  const dismissed = useRef(false);
  const active = useRef(false);
  const shown = useRef(false);
  const owner = useRef<TooltipOwner | null>(null);
  const [visible, setVisible] = useState(false);
  const [engaged, setEngaged] = useState(false);
  const bubble = useRef<HTMLSpanElement>(null);
  const [position, setPosition] = useState({ left: 0, top: 0, ready: false });

  function cancelTimer() {
    if (timer.current !== null) clearTimeout(timer.current);
    timer.current = null;
  }
  function hide() {
    cancelTimer();
    active.current = shown.current = false;
    if (activeTooltip === owner.current) activeTooltip = null;
    overBubble.current = false;
    setVisible(false);
    setEngaged(false);
    setPosition(p => p.ready ? { ...p, ready: false } : p);
  }
  function dismiss() {
    // Suppress only an ongoing anchor activation. The portal is removed by
    // hide(), so neither its hover nor the 150ms bridge can require a later
    // pointerleave to unlock a fresh anchor hover/focus.
    dismissed.current = hovered.current || focused.current;
    hide();
  }
  if (!owner.current) owner.current = { dismiss };
  // Keep anchor identity/focus across display modes. A disabled hint never
  // schedules a reveal or retains active Escape ownership.
  useLayoutEffect(() => {
    if (!enabled) { dismissed.current = false; hide(); }
  }, [enabled]);
  function schedule() {
    cancelTimer();
    if (!enabled || dismissed.current) return;
    if (activeTooltip !== owner.current) activeTooltip?.dismiss();
    activeTooltip = owner.current;
    active.current = true;
    setEngaged(true);
    if (shown.current) return;
    timer.current = setTimeout(() => {
      timer.current = null;
      if (active.current && (hovered.current || focused.current) && !dismissed.current) {
        shown.current = true;
        setVisible(true);
      }
    }, 400);
  }
  function leave() {
    if (!hovered.current && !focused.current && !overBubble.current) {
      dismissed.current = false;
      cancelTimer();
      // No gap is needed for a tooltip which has not appeared.
      if (!shown.current) { hide(); return; }
      timer.current = setTimeout(hide, 150);
    }
  }
  useLayoutEffect(() => {
    if (!engaged) return;
    function escape(event: globalThis.KeyboardEvent) {
      if (event.key === "Escape" && !event.isComposing && !event.defaultPrevented && active.current) {
        event.preventDefault();
        event.stopPropagation();
        dismiss();
      }
    }
    document.addEventListener("keydown", escape, true);
    return () => document.removeEventListener("keydown", escape, true);
  }, [engaged]);
  useEffect(() => () => {
    cancelTimer();
    active.current = shown.current = false;
    if (activeTooltip === owner.current) activeTooltip = null;
  }, []);

  // Resize/scroll events and observer cover changes in size. An active-only
  // animation frame also catches pure position shifts (e.g. a sibling expands).
  useLayoutEffect(() => {
    if (!visible) return;
    const trigger = anchor.current, tip = bubble.current;
    if (!trigger || !tip) return;
    const viewport = window.visualViewport;
    const dialog = trigger.closest("dialog");
    let stopped = false, frame = 0;
    let last: ReturnType<typeof tooltipPosition> = null;
    function place() {
      if (stopped || !active.current) return;
      if (!trigger!.isConnected || !trigger!.getClientRects().length || (dialog && !dialog.open)) { hide(); return; }
      const left = viewport?.offsetLeft ?? 0, top = viewport?.offsetTop ?? 0;
      const width = viewport?.width ?? document.documentElement.clientWidth;
      const height = viewport?.height ?? document.documentElement.clientHeight;
      if (width <= 40 || height <= 32) { hide(); return; }
      const maxWidth = Math.min(280, width - 16) + "px";
      if (tip!.style.maxWidth !== maxWidth) tip!.style.maxWidth = maxWidth;
      const a = trigger!.getBoundingClientRect(), b = tip!.getBoundingClientRect();
      const next = tooltipPosition(a, b, { left, top, width, height, right: left + width, bottom: top + height });
      if (!next) { hide(); return; }
      if (!last || last.left !== next.left || last.top !== next.top) {
        last = next;
        setPosition(next);
      }
    }
    function tick() {
      if (stopped || !active.current) return;
      place();
      if (active.current) frame = window.requestAnimationFrame(tick);
    }
    place();
    if (!active.current) return;
    window.addEventListener("resize", place);
    window.addEventListener("scroll", place, true);
    viewport?.addEventListener("resize", place);
    viewport?.addEventListener("scroll", place);
    const observer = typeof ResizeObserver === "function" ? new ResizeObserver(place) : null;
    observer?.observe(trigger);
    observer?.observe(tip);
    frame = window.requestAnimationFrame(tick);
    return () => {
      stopped = true;
      window.cancelAnimationFrame(frame);
      window.removeEventListener("resize", place);
      window.removeEventListener("scroll", place, true);
      viewport?.removeEventListener("resize", place);
      viewport?.removeEventListener("scroll", place);
      observer?.disconnect();
    };
  }, [visible, text]);

  const host = anchor.current?.closest("dialog[open]") ?? (typeof document === "undefined" ? null : document.body);
  const descriptionIds = [...new Set([...(describedBy ?? "").split(/\s+/).filter(Boolean), ...(enabled ? [id] : [])])].join(" ");
  return <><span className="una-tooltip-anchor"
    onPointerEnter={event => { if (event.pointerType === "touch") return; hovered.current = true; schedule(); }}
    onPointerLeave={() => { hovered.current = false; leave(); }}
    onFocus={() => { focused.current = true; schedule(); }}
    onBlur={() => { focused.current = false; leave(); }}
    onPointerDown={() => { if (enabled) { dismissed.current = true; hide(); } }}>
    {children({ ref: anchor, "aria-describedby": descriptionIds || undefined })}
    {enabled && <span id={id} role="tooltip" className="una-visually-hidden">{text}</span>}
  </span>
    {enabled && visible && host && createPortal(<span ref={bubble} aria-hidden="true" className="una-tooltip-bubble"
      style={{ left: position.left, top: position.top, visibility: position.ready ? "visible" : "hidden" }}
      onPointerEnter={() => { overBubble.current = true; cancelTimer(); }}
      onPointerLeave={() => { overBubble.current = false; leave(); }}>{text}</span>, host)}
  </>;
}

type IconButtonProps = Omit<ComponentPropsWithoutRef<"button">, "children" | "aria-label"> & {
  icon: IconName; label: string; tooltip?: string; size?: ControlSize; iconSize?: IconSize;
  variant?: ButtonVariant; loading?: boolean;
};
export function IconButton({ icon, label, tooltip, size = "standard", iconSize = 16,
  variant = "ghost", loading = false, disabled, type = "button", className, "aria-describedby": describedBy, ...props }: IconButtonProps) {
  return <Tooltip<HTMLButtonElement> text={tooltip ?? label} describedBy={describedBy}>{binding =>
    <button {...props} {...binding} type={type} aria-label={label} aria-busy={loading || undefined}
      disabled={disabled || loading}
      className={["una-button", "una-icon-button", "una-button-" + variant, "una-size-" + size, className].filter(Boolean).join(" ")}>
      {loading ? <span className="una-button-spinner" aria-hidden="true"/> : <Icon name={icon} size={iconSize}/>}
    </button>}
  </Tooltip>;
}

export type Choice = { id: string; label: string; disabled?: boolean };
type ChoiceProps = { label: string; items: readonly Choice[]; value: string; onChange: (value: string) => void };

export function nextChoice(items: readonly Choice[], current: string, key: string, vertical = false, rtl = false) {
  const enabled = items.filter(item => !item.disabled);
  if (!enabled.length) return undefined;
  if (key === "Home") return enabled[0].id;
  if (key === "End") return enabled[enabled.length - 1].id;
  const step = vertical ? key === "ArrowDown" ? 1 : key === "ArrowUp" ? -1 : 0 :
    key === "ArrowRight" ? (rtl ? -1 : 1) : key === "ArrowLeft" ? (rtl ? 1 : -1) : 0;
  if (!step) return undefined;
  const i = enabled.findIndex(item => item.id === current);
  return enabled[i < 0 ? step > 0 ? 0 : enabled.length - 1 : (i + step + enabled.length) % enabled.length].id;
}
function choiceKey(event: KeyboardEvent<HTMLButtonElement>, items: readonly Choice[], current: string,
  onFocus: (id: string) => void, vertical = false) {
  if (event.nativeEvent.isComposing || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) return;
  const next = nextChoice(items, current, event.key, vertical, getComputedStyle(event.currentTarget).direction === "rtl");
  if (next === undefined) return;
  event.preventDefault();
  onFocus(next);
}

// Manual tab activation: arrow keys move focus; Enter/Space use native button
// activation. Keep panels mounted so switching views never erases draft state.
export function Tabs({ label, items, value, onChange, vertical = false }: Omit<ChoiceProps, "items"> & {
  items: readonly (Choice & { panel: ReactNode; panelTabStop?: boolean })[]; vertical?: boolean;
}) {
  const id = useId();
  const buttons = useRef(new Map<string, HTMLButtonElement>());
  const [focused, setFocused] = useState<string | null>(null);
  const enabled = items.filter(item => !item.disabled);
  const selected = enabled.find(item => item.id === value)?.id;
  const entry = enabled.find(item => item.id === focused)?.id ?? selected ?? enabled[0]?.id;
  return <div className="una-tabs">
    <div role="tablist" aria-label={label} aria-orientation={vertical ? "vertical" : "horizontal"} className={vertical ? "una-tab-list una-tab-list-vertical" : "una-tab-list"}
      onBlur={event => { if (!event.currentTarget.contains(event.relatedTarget)) setFocused(null); }}>
      {items.map((item, index) => <button key={item.id} type="button" role="tab"
        ref={node => { if (node) buttons.current.set(item.id, node); else buttons.current.delete(item.id); }}
        id={id + "-tab-" + index} aria-controls={id + "-panel-" + index} aria-selected={item.id === selected}
        disabled={item.disabled} tabIndex={item.id === entry ? 0 : -1}
        onFocus={() => setFocused(item.id)} onClick={() => onChange(item.id)}
        onKeyDown={event => choiceKey(event, items, item.id, next => buttons.current.get(next)?.focus(), vertical)}>
        {item.label}</button>)}
    </div>
    {items.map((item, index) => <div key={item.id} role="tabpanel" id={id + "-panel-" + index}
      aria-labelledby={id + "-tab-" + index} hidden={item.id !== selected} tabIndex={item.id === selected && item.panelTabStop !== false ? 0 : undefined} className="una-tab-panel">{item.panel}</div>)}
    {selected === undefined && <div className="una-tab-unavailable" role="status">
      <strong>{enabled.length ? "当前分区不可用" : "没有可用分区"}</strong>
      {enabled.length > 0 && <span>请选择其他可用分区。</span>}
    </div>}
  </div>;
}

// Native radio semantics and arrow activation; no invented business value.
// Missing or disabled selection is shown as none until the caller changes it.
export function SegmentedControl({ label, items, value, onChange }: ChoiceProps) {
  const id = useId();
  return <div role="radiogroup" aria-label={label} className="una-segmented">
    {items.map(item => <label key={item.id} className="una-segment">
      <input type="radio" name={id} value={item.id} checked={item.id === value && !item.disabled}
        disabled={item.disabled} onChange={event => { if (event.currentTarget.checked) onChange(item.id); }}/>
      <span>{item.label}</span>
    </label>)}
  </div>;
}

type DialogProps = {
  open: boolean; title: string; description?: string; children: ReactNode;
  onRequestClose: () => void; closeDisabled?: boolean; initialFocusRef?: RefObject<HTMLElement | null>;
  onUnavailable: () => void; onCloseFailure: (error: unknown) => void;
  returnFocusRef?: RefObject<HTMLElement | null>; returnFocusFallbackRef?: RefObject<HTMLElement | null>;
};

// Fail closed if native modal semantics are unavailable. Do not fall back to
// an untrapped pseudo-modal that could allow underlying business operations.
export function Dialog({ open, title, description, children, onRequestClose, closeDisabled = false,
  initialFocusRef, returnFocusRef, returnFocusFallbackRef, onUnavailable, onCloseFailure }: DialogProps) {
  const id = useId();
  const ref = useRef<HTMLDialogElement>(null);
  const titleRef = useRef<HTMLHeadingElement>(null);
  const restore = useRef<HTMLElement | null>(null);
  const callbacks = useRef({ onUnavailable, onCloseFailure });
  const focusRefs = useRef({ initialFocusRef, returnFocusRef, returnFocusFallbackRef });
  useLayoutEffect(() => {
    callbacks.current = { onUnavailable, onCloseFailure };
    focusRefs.current = { initialFocusRef, returnFocusRef, returnFocusFallbackRef };
  });
  useLayoutEffect(() => {
    if (!open) return;
    const node = ref.current;
    if (!node) return;
    // Preserve the explicit return target (or the active trigger); use the
    // fallback only if that original target was removed by the closing action.
    if (!node.open) restore.current = focusRefs.current.returnFocusRef?.current ??
      (document.activeElement instanceof HTMLElement ? document.activeElement : null);
    const restoreFocus = () => {
      const target = restore.current;
      const fallback = focusRefs.current.returnFocusFallbackRef?.current ?? null;
      restore.current = null;
      for (const candidate of [target, fallback]) {
        if (!candidate) continue;
        try {
          if (!candidate.isConnected || candidate.matches(":disabled, [hidden], [inert]") ||
            candidate.closest("[hidden], [inert]")) continue;
          candidate.focus({ preventScroll: true });
          if (document.activeElement === candidate) return;
        } catch {
          // Try the stable fallback if the original trigger cannot be focused.
        }
      }
    };
    const closeNative = () => {
      try {
        if (node.open) node.close();
        if (node.open) throw new Error("native dialog remains open");
      } catch (error) {
        callbacks.current.onCloseFailure(error);
        return false;
      }
      restoreFocus();
      return true;
    };
    try {
      if (typeof node.showModal !== "function" || typeof node.close !== "function") throw new Error("native modal unavailable");
      if (!node.open) node.showModal();
      if (!node.open) throw new Error("native dialog did not open");
      const target = focusRefs.current.initialFocusRef?.current;
      try {
        if (target && node.contains(target) && !target.matches(":disabled, [hidden], [inert]") && !target.closest("[hidden], [inert]")) target.focus();
      } catch { /* Try the safe heading below. */ }
      if (!target || document.activeElement !== target) {
        titleRef.current?.focus();
        if (document.activeElement !== titleRef.current) throw new Error("safe modal focus unavailable");
      }
    } catch {
      if (closeNative()) callbacks.current.onUnavailable();
      // An opening failure with an unclosable native modal must still retain
      // a cleanup attempt on unmount; never claim it was closed.
      else return () => { closeNative(); };
      return;
    }
    return () => { closeNative(); };
  }, [open]);

  return <dialog ref={ref} className="una-dialog" aria-labelledby={id + "-title"}
    aria-describedby={description ? id + "-description" : undefined}
    onCancel={event => { event.preventDefault(); if (!closeDisabled) onRequestClose(); }}
    onSubmit={event => {
      const form = event.target;
      const submitter = (event.nativeEvent as SubmitEvent).submitter;
      const method = submitter?.getAttribute("formmethod") ?? (form instanceof HTMLFormElement ? form.method : "");
      if (!event.defaultPrevented && method.toLowerCase() === "dialog") {
        event.preventDefault();
        if (!closeDisabled) onRequestClose();
      }
    }}>
    <header className="una-dialog-header">
      <h2 ref={titleRef} tabIndex={-1} id={id + "-title"}>{title}</h2>
      <Button variant="ghost" size="compact" disabled={closeDisabled} onClick={onRequestClose}>关闭</Button>
    </header>
    {description && <p id={id + "-description"} className="una-dialog-description">{description}</p>}
    <div className="una-dialog-body">{children}</div>
  </dialog>;
}

let confirming = false;

// The caller owns the request. Navigating away cancels it even if another
// native dialog was underneath it. Never queue a second destructive action.
export function useConfirmation(scope?: unknown) {
  const owner = useRef<AbortController | null>(null);
  useLayoutEffect(() => {
    const controller = new AbortController();
    owner.current = controller;
    return () => controller.abort();
  }, [scope]);

  return useCallback((message: string, label: string, destructive = false) => {
    if (confirming || !owner.current || owner.current.signal.aborted) return Promise.resolve(false);
    const { signal } = owner.current;
    confirming = true;
    const host = document.createElement("div");
    document.body.append(host);
    const root = createRoot(host);
    const cancelRef = createRef<HTMLButtonElement>();
    return new Promise<boolean>(resolve => {
      let settled = false;
      let failed = false;
      const cancel = () => finish(false);
      function finish(accepted: boolean) {
        if (settled) return;
        settled = true;
        signal.removeEventListener("abort", cancel);
        // The owner may be unmounting during a React commit.
        queueMicrotask(() => {
          root.unmount();
          host.remove();
          confirming = false;
          resolve(accepted && !failed && !signal.aborted);
        });
      }
      signal.addEventListener("abort", cancel, { once: true });
      root.render(<Dialog open title={label} description={message} initialFocusRef={cancelRef}
        onRequestClose={cancel} onUnavailable={cancel}
        onCloseFailure={() => { failed = true; cancel(); }}>
        <div className="una-confirm-actions">
          <Button ref={cancelRef} variant="outline" onClick={cancel}>取消</Button>
          <Button variant={destructive ? "destructive" : "primary"} onClick={() => finish(true)}>确认{label}</Button>
        </div>
      </Dialog>);
    });
  }, []);
}
