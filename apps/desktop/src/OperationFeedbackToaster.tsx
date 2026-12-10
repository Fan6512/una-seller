import { useLayoutEffect } from "react";
import { Toaster, toast } from "@yusufceng1z/ding-react";
import type { FeedbackView } from "./operationFeedback";

const capsuleId = "una-operation-feedback";
let layer: HTMLDivElement | null = null;
let lastModal: Element | null = null;
let queued: FeedbackView | null = null;
let frame = 0;
let activeView: FeedbackView | null = null;
let dingToastId: string | null = null;

function present(view: FeedbackView) {
  if (!layer?.isConnected) return;
  // Only change top-layer ordering when a new native modal actually opens.
  if (layer.showPopover) {
    const modal = document.querySelector("dialog:modal");
    if (layer.matches(":popover-open")) {
      if (modal && modal !== lastModal) {
        layer.hidePopover();
        layer.showPopover();
      }
    } else {
      layer.showPopover();
    }
    lastModal = modal;
  }
  const previous = activeView?.id === view.id ? activeView : null;
  const meta = view.count && view.count > 1 ? "×" + view.count : undefined;
  const live = dingToastId !== null && toast.getState().toasts.some(item =>
    item.id === dingToastId && (item.phase === "enter" || item.phase === "open"));
  if (previous && view.presentationOnly && !live) {
    // Update the remembered notice, but never resurrect a toast the user closed.
    activeView = { ...view };
    return;
  }
  const same = previous && previous.kind === view.kind && previous.title === view.title &&
    previous.description === view.description && previous.progress === view.progress && previous.count === view.count;
  if (same) return;
  // Dismissal hides subsequent ticks for this task; its terminal result is a new
  // meaningful notification. A new operation or actual repeat can still appear.
  if (previous && !live && view.kind === "loading" && previous.kind === "loading") {
    activeView = { ...view };
    return;
  }
  if (previous && live && dingToastId !== null) {
    const kindChanged = previous.kind !== view.kind;
    const phaseChanged = view.kind === "loading" && previous.title !== view.title;
    if (view.kind === "loading") {
      // Ding 0.0.9 treats undefined as "keep", null as "remove progress".
      // Ordinary count ticks omit type to use Ding's silent progress path.
      toast.update(dingToastId, {
        ...(kindChanged || phaseChanged ? { type: "loading" as const, duration: 0 } : {}),
        title: view.title, description: view.description ?? "", progress: view.progress ?? null,
        meta: meta ?? null,
      });
    } else if (kindChanged) {
      toast.update(dingToastId, { type: view.kind, title: view.title,
        description: view.description ?? "", progress: null, meta: meta ?? null, duration: 5000 });
    } else {
      // Same short-lived notice: refresh its count/timer without re-announcing text.
      toast.update(dingToastId, {
        ...(previous.title !== view.title ? { title: view.title } : {}),
        ...(previous.description !== view.description ? { description: view.description ?? "" } : {}),
        progress: null, meta: meta ?? null, duration: 5000,
      });
    }
  } else {
    const options = { id: capsuleId, description: view.description ?? "", meta,
      progress: view.progress, duration: view.kind === "loading" ? 0 : 5000 };
    dingToastId = toast.show(view.kind, view.title, options);
  }
  activeView = { ...view };
}

export function renderOperationFeedback(view: FeedbackView | null) {
  if (!view) {
    if (frame) cancelAnimationFrame(frame);
    frame = 0;
    queued = null;
    lastModal = null;
    // Ding's global singleton keeps both live-region strings even after dismiss.
    // This module is the sole toast owner. Replace private content silently before
    // closing all its slots (including a slot already animating out).
    const { status, alert } = toast.getState();
    toast.configure({ sound: false });
    if (status.trim()) toast.info("", { id: capsuleId, description: "", duration: 0 });
    if (alert.trim()) toast.error("", { id: capsuleId, description: "", duration: 0 });
    toast.dismiss(undefined, { immediate: true });
    dingToastId = null;
    activeView = null;
    return;
  }
  // Synchronous bursts (e.g. local variant reuse) need only their latest
  // visual state, not one spring restart and React render per item.
  queued = view;
  if (frame) return;
  frame = requestAnimationFrame(() => {
    frame = 0;
    const next = queued;
    queued = null;
    if (!next) return;
    try {
      present(next);
    } catch {
      // Deferred presentation must preserve the same failure isolation as
      // the business feedback boundary. Do not log customer content.
    }
  });
}

export function OperationFeedbackToaster({ sound = false, position = "top-center" }: { sound?: boolean; position?: "top-center"|"bottom-center" }) {
  useLayoutEffect(() => {
    toast.configure({
      held: "replace", sound,
      springs: { enter: { stiffness: 360, damping: 36 }, morph: { stiffness: 360, damping: 36 } },
    });
  }, [sound]);
  // Mounted inside desktop-content: the popover inherits the shell sidebar width.
  // CSS constrains the viewport to that pane even in the native top layer.
  return <div ref={(element) => { layer = element; }} className="una-feedback-layer" popover="manual"
    style={{ inset: 0, margin: 0, border: 0, padding: 0, background: "transparent",
      overflow: "visible", pointerEvents: "none" }}>
    <Toaster position={position} theme="light"
      labels={{ region: "操作反馈", dismiss: "关闭操作反馈" }} />
  </div>;
}
