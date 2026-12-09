import { useLayoutEffect, useRef } from "react";

const REDUCED_MOTION = "(prefers-reduced-motion: reduce)";

function cancelAnimation(running: { current: Animation | null }) {
  const animation = running.current;
  running.current = null;
  try {
    animation?.cancel();
  } catch {
    // Broken optional animation APIs must not interrupt rendering or cleanup.
  }
}

function motionAllowed(media: MediaQueryList | null) {
  try {
    return media !== null && !media.matches;
  } catch {
    return false;
  }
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
  const preference = useRef<MediaQueryList | null>(null);

  // Subscribe before the value effect; never animate without a working listener.
  useLayoutEffect(() => {
    let active = true;
    let remove: (() => void) | undefined;
    const stop = () => {
      if (active && !motionAllowed(preference.current)) cancelAnimation(running);
    };
    const cleanup = () => {
      active = false;
      preference.current = null;
      try {
        remove?.();
      } catch {
        // Even a partially installed or broken listener cannot prevent cleanup.
      } finally {
        cancelAnimation(running);
      }
    };
    try {
      if (typeof window === "undefined" || typeof window.matchMedia !== "function") return cleanup;
      const media = window.matchMedia(REDUCED_MOTION);
      if (typeof media.addEventListener === "function" && typeof media.removeEventListener === "function") {
        remove = () => media.removeEventListener("change", stop);
        media.addEventListener("change", stop);
      } else if (typeof media.addListener === "function" && typeof media.removeListener === "function") {
        remove = () => media.removeListener(stop);
        media.addListener(stop);
      } else {
        return cleanup;
      }
      preference.current = media;
      stop();
    } catch {
      cleanup();
      return;
    }
    return cleanup;
  }, []);

  useLayoutEffect(() => {
    if (Object.is(previous.current, value)) return;
    previous.current = value;
    const node = ref.current;
    if (!node || !motionAllowed(preference.current)) {
      cancelAnimation(running);
      return;
    }
    try {
      if (typeof node.animate !== "function") {
        cancelAnimation(running);
        return;
      }
      // Read only this small label on semantic change, not the full document.
      const style = getComputedStyle(node);
      const from = running.current?.playState === "running" ? Number(style.opacity) : .76;
      const duration = Number.parseFloat(style.getPropertyValue("--motion-standard")) || 160;
      const easing = style.getPropertyValue("--motion-ease").trim() || "ease-out";
      cancelAnimation(running);
      running.current = node.animate([{ opacity: from }, { opacity: 1 }], { duration, easing });
    } catch {
      cancelAnimation(running);
      // Animation is enhancement only; exact text is always rendered below.
    }
  }, [value]);

  return <span ref={ref} className="motion-value">{value}</span>;
}
