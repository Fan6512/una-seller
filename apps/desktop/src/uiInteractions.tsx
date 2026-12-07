import { useEffect, useId, useLayoutEffect, useRef, useState,
  type ComponentPropsWithoutRef, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { createPortal } from "react-dom";
import Icon, { type IconName, type IconSize } from "./Icon";
import { Button, type ButtonVariant, type ControlSize } from "./ui";

type TooltipBinding = { ref: RefObject<HTMLButtonElement | null>; "aria-describedby": string };

type Rect = { left: number; top: number; right: number; bottom: number; width: number; height: number };
export function tooltipPosition(a: Rect, b: Pick<Rect, "width" | "height">, view: Rect) {
  if (a.bottom < view.top || a.top > view.bottom || a.right < view.left || a.left > view.right) return null;
  const left = Math.max(view.left + 8, Math.min(a.left + (a.width - b.width) / 2, view.right - b.width - 8));
  const below = a.bottom + 6;
  const above = a.top - b.height - 6;
  const top = below + b.height <= view.bottom - 8 ? below :
    Math.max(view.top + 8, Math.min(above, view.bottom - b.height - 8));
  return { left, top, ready: true };
}


// Non-interactive short description. The mounted description is always available
// to assistive technology; the visual bubble is a separate, inert portal.
export function Tooltip({ text, children }: { text: string; children: (binding: TooltipBinding) => ReactNode }) {
  const id = useId();
  const anchor = useRef<HTMLButtonElement>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const hovered = useRef(false);
  const overBubble = useRef(false);
  const focused = useRef(false);
  const dismissed = useRef(false);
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
    overBubble.current = false;
    setVisible(false);
    setEngaged(false);
    setPosition(p => p.ready ? { ...p, ready: false } : p);
  }
  function schedule() {
    cancelTimer();
    if (dismissed.current) return;
    setEngaged(true);
    timer.current = setTimeout(() => {
      timer.current = null;
      if ((hovered.current || focused.current) && !dismissed.current) setVisible(true);
    }, 400);
  }
  function leave() {
    if (!hovered.current && !focused.current && !overBubble.current) {
      dismissed.current = false;
      cancelTimer();
      // Bridge the small physical gap from trigger to portal bubble.
      timer.current = setTimeout(hide, 150);
    }
  }
  useEffect(() => {
    if (!engaged) return;
    function escape(event: globalThis.KeyboardEvent) {
      if (event.key === "Escape" && !event.isComposing && (hovered.current || focused.current || overBubble.current)) {
        event.preventDefault();
        dismissed.current = true;
        hide();
      }
    }
    document.addEventListener("keydown", escape);
    return () => document.removeEventListener("keydown", escape);
  }, [engaged]);
  useEffect(() => () => cancelTimer(), []);

  useLayoutEffect(() => {
    if (!visible) return;
    const trigger = anchor.current, tip = bubble.current;
    if (!trigger || !tip) return;
    function place() {
      if (!trigger!.isConnected) { hide(); return; }
      if (!trigger!.getClientRects().length) { hide(); return; }
      const a = trigger!.getBoundingClientRect(), b = tip!.getBoundingClientRect();
      const view = window.visualViewport;
      const left = view?.offsetLeft ?? 0, top = view?.offsetTop ?? 0;
      const width = view?.width ?? document.documentElement.clientWidth;
      const height = view?.height ?? document.documentElement.clientHeight;
      const next = tooltipPosition(a, b, { left, top, width, height, right: left + width, bottom: top + height });
      if (next) setPosition(next); else hide();
    }
    place();
    window.addEventListener("resize", place);
    window.addEventListener("scroll", place, true);
    window.visualViewport?.addEventListener("resize", place);
    window.visualViewport?.addEventListener("scroll", place);
    const observer = typeof ResizeObserver === "function" ? new ResizeObserver(place) : null;
    observer?.observe(trigger);
    observer?.observe(tip);
    return () => {
      window.removeEventListener("resize", place);
      window.removeEventListener("scroll", place, true);
      window.visualViewport?.removeEventListener("resize", place);
      window.visualViewport?.removeEventListener("scroll", place);
      observer?.disconnect();
    };
  }, [visible, text]);

  // Native dialog top-layer content must portal into that dialog, not behind it.
  const host = anchor.current?.closest("dialog[open]") ?? (typeof document === "undefined" ? null : document.body);
  return <><span className="una-tooltip-anchor"
    onPointerEnter={event => { if (event.pointerType === "touch") return; hovered.current = true; schedule(); }}
    onPointerLeave={() => { hovered.current = false; leave(); }}
    onFocus={() => { focused.current = true; schedule(); }}
    onBlur={() => { focused.current = false; leave(); }}
    onPointerDown={() => { dismissed.current = true; hide(); }}
    onKeyDown={event => {
      if (engaged && event.key === "Escape" && !event.nativeEvent.isComposing) {
        event.preventDefault(); dismissed.current = true; hide();
      }
    }}>
    {children({ ref: anchor, "aria-describedby": id })}
    <span id={id} role="tooltip" className="una-visually-hidden">{text}</span>
  </span>
    {visible && host && createPortal(<span ref={bubble} aria-hidden="true" className="una-tooltip-bubble"
      style={{ left: position.left, top: position.top, visibility: position.ready ? "visible" : "hidden" }}
      onPointerEnter={() => { overBubble.current = true; cancelTimer(); }}
      onPointerLeave={() => { overBubble.current = false; leave(); }}>{text}</span>, host)}
  </>;
}

type IconButtonProps = Omit<ComponentPropsWithoutRef<"button">, "children" | "aria-label" | "aria-describedby"> & {
  icon: IconName; label: string; tooltip?: string; size?: ControlSize; iconSize?: IconSize;
  variant?: ButtonVariant; loading?: boolean;
};
export function IconButton({ icon, label, tooltip, size = "standard", iconSize = 16,
  variant = "ghost", loading = false, disabled, type = "button", className, ...props }: IconButtonProps) {
  return <Tooltip text={tooltip ?? label}>{binding =>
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
  items: readonly (Choice & { panel: ReactNode })[]; vertical?: boolean;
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
      aria-labelledby={id + "-tab-" + index} hidden={item.id !== selected} tabIndex={0} className="una-tab-panel">{item.panel}</div>)}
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
  onUnavailable: () => void; returnFocusRef?: RefObject<HTMLElement | null>;
};

// Fail closed if native modal semantics are unavailable. Do not fall back to
// an untrapped pseudo-modal that could allow underlying business operations.
export function Dialog({ open, title, description, children, onRequestClose, closeDisabled = false,
  initialFocusRef, returnFocusRef, onUnavailable }: DialogProps) {
  const id = useId();
  const ref = useRef<HTMLDialogElement>(null);
  const titleRef = useRef<HTMLHeadingElement>(null);
  const restore = useRef<HTMLElement | null>(null);
  const unavailable = useRef(onUnavailable);
  const focusRefs = useRef({ initialFocusRef, returnFocusRef });
  useLayoutEffect(() => { unavailable.current = onUnavailable; focusRefs.current = { initialFocusRef, returnFocusRef }; });
  useLayoutEffect(() => {
    if (!open) return;
    const node = ref.current;
    if (!node) return;
    restore.current = focusRefs.current.returnFocusRef?.current ?? (document.activeElement instanceof HTMLElement ? document.activeElement : null);
    const restoreFocus = () => {
      const target = restore.current;
      restore.current = null;
      if (target?.isConnected && !target.matches(":disabled, [hidden], [inert]") && !target.closest("[hidden], [inert]")) {
        target.focus({ preventScroll: true });
      }
    };
    try {
      if (typeof node.showModal !== "function" || typeof node.close !== "function") throw new Error("native modal unavailable");
      node.showModal();
      const target = focusRefs.current.initialFocusRef?.current;
      if (target && node.contains(target) && !target.matches(":disabled, [hidden], [inert]") && !target.closest("[hidden], [inert]")) target.focus();
      if (!target || document.activeElement !== target) titleRef.current?.focus();
    } catch {
      try { if (node.open) node.close?.(); }
      finally { restoreFocus(); unavailable.current(); }
      return;
    }
    return () => {
      try { if (node.open) node.close(); }
      finally { restoreFocus(); }
    };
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
