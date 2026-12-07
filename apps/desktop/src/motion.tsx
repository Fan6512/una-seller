import { useEffect, useLayoutEffect, useRef } from "react";

const REDUCED_MOTION = "(prefers-reduced-motion: reduce)";
function motionPreference() {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") return null;
  const media = window.matchMedia(REDUCED_MOTION);
  // If a WebView cannot report preference changes, use exact static values.
  return (typeof media.addEventListener === "function" && typeof media.removeEventListener === "function") ||
    (typeof media.addListener === "function" && typeof media.removeListener === "function") ? media : null;
}

/**
 * Display the exact new value immediately. A brief opacity cue explains a
 * discrete change without fake intermediate quantities or changing layout.
 * Use for low-frequency aggregate counters only, not typing or table rows.
 */
export function MotionValue({ value }: { value: string | number }) {
  const ref = useRef<HTMLSpanElement>(null);
  const previous = useRef(value);
  const running = useRef<Animation | null>(null);

  useLayoutEffect(() => {
    if (Object.is(previous.current, value)) return;
    previous.current = value;
    const node = ref.current;
    const preference = motionPreference();
    if (!node || typeof node.animate !== "function" || !preference || preference.matches) {
      running.current?.cancel();
      running.current = null;
      return;
    }
    // Read only this small label on semantic change, not the full document.
    const style = getComputedStyle(node);
    const from = running.current?.playState === "running" ? Number(style.opacity) : .76;
    const duration = Number.parseFloat(style.getPropertyValue("--motion-standard")) || 160;
    const easing = style.getPropertyValue("--motion-ease").trim() || "ease-out";
    running.current?.cancel();
    running.current = null;
    try {
      running.current = node.animate([{ opacity: from }, { opacity: 1 }], { duration, easing });
    } catch {
      // Animation is enhancement only; never let an unsupported WebView hide a value.
    }
  }, [value]);

  useEffect(() => {
    const media = motionPreference();
    if (!media) return;
    const stop = () => {
      if (media.matches) {
        running.current?.cancel();
        running.current = null;
      }
    };
    const modern = typeof media.addEventListener === "function" && typeof media.removeEventListener === "function";
    if (modern) media.addEventListener("change", stop);
    else media.addListener(stop);
    return () => {
      if (modern) media.removeEventListener("change", stop);
      else media.removeListener(stop);
      running.current?.cancel();
      running.current = null;
    };
  }, []);

  return <span ref={ref} className="motion-value">{value}</span>;
}
