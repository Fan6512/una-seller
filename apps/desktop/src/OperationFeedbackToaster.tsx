import { useLayoutEffect } from "react";
import { Toaster, toast } from "@yusufceng1z/ding-react";
import type { FeedbackView } from "./operationFeedback";

const capsuleId = "una-operation-feedback";
let layer: HTMLDivElement | null = null;
let lastModal: Element | null = null;
let queued: FeedbackView | null = null;
let frame = 0;
let activeViewId: number | null = null;
let dingToastId: string | number | null = null;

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
  const options = {
    id: capsuleId,
    description: view.description,
    meta: view.count && view.count > 1 ? "×" + view.count : undefined,
    progress: view.progress,
    duration: view.kind === "loading" ? 0 : 5000,
  };
  if (view.kind === "loading") {
    if (activeViewId !== view.id || dingToastId === null) {
      dingToastId = toast.loading(view.title, options);
    } else {
      toast.update(dingToastId, { type: "loading", title: view.title, description: view.description, progress: view.progress });
    }
  } else if (activeViewId === view.id && dingToastId !== null) {
    toast.update(dingToastId, { type: view.kind, title: view.title, description: view.description, progress: null, duration: 5000 });
  } else {
    switch (view.kind) {
      case "success": dingToastId = toast.success(view.title, options); break;
      case "error": dingToastId = toast.error(view.title, options); break;
      case "warning": dingToastId = toast.warning(view.title, options); break;
      case "info": dingToastId = toast.info(view.title, options); break;
    }
  }
  activeViewId = view.id;
}

export function renderOperationFeedback(view: FeedbackView | null) {
  if (!view) {
    if (frame) cancelAnimationFrame(frame);
    frame = 0;
    queued = null;
    lastModal = null;
    if (dingToastId !== null) toast.dismiss(dingToastId, { immediate: true });
    dingToastId = null;
    activeViewId = null;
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

export function OperationFeedbackToaster({ sound = false }: { sound?: boolean }) {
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
    <Toaster position="top-center" theme="system"
      labels={{ region: "操作反馈", dismiss: "关闭操作反馈" }} />
  </div>;
}
