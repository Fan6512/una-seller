import type { ReactNode } from "react";

// Existing UNA line artwork, centralized rather than importing a second icon library.
// Decorative only: interactive callers keep their visible text or accessible name.
const glyphs = {
  search: <><circle cx="11" cy="11" r="7" /><path d="m16 16 4 4" /></>,
  refresh: <><path d="M20 11a8 8 0 0 0-14-5L4 8" /><path d="M4 4v4h4" /><path d="M4 13a8 8 0 0 0 14 5l2-2" /><path d="M20 20v-4h-4" /></>,
  box: <><path d="m12 3 8.5 4.5v9L12 21l-8.5-4.5v-9L12 3Z"/><path d="m3.5 7.5 8.5 4.8 8.5-4.8M12 12.3V21"/></>,
  image: <><rect x="3" y="4" width="18" height="16" rx="2" /><circle cx="8.5" cy="9" r="1.5" /><path d="m3 17 5-5 4 4 3-3 6 5" /></>,
  external: <><path d="M13 5h6v6M19 5l-9 9" /><path d="M19 14v4a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1h4" /></>,
  left: <path d="m15 18-6-6 6-6" />,
  right: <path d="m9 18 6-6-6-6" />,
  arrowLeft: <path d="M20 12H4m6-6-6 6 6 6" />,
  arrowRight: <path d="M4 12h16m-6-6 6 6-6 6" />,
  close: <path d="m6 6 12 12M18 6 6 18" />,
  warning: <><path d="m12 3 10 18H2L12 3Z" /><path d="M12 9v5M12 17h.01" /></>,
  operations: <><rect x="3.5" y="3.5" width="17" height="17" rx="3"/><path d="M7 15v2m5-6v6m5-9v9"/></>,
  collections: <><rect x="3.5" y="4" width="17" height="16" rx="2.5"/><path d="M3.5 9h17M10 9v11"/></>,
  orders: <><rect x="5" y="3.5" width="14" height="17" rx="2.5"/><path d="M9 8h6M9 12h6M9 16h4"/></>,
  afterSales: <><path d="M20.5 11a8.5 8.5 0 0 1-8.5 8.5H4l1.7-3.8A8.5 8.5 0 1 1 20.5 11Z"/><path d="M8 11h8M8 14h5"/></>,
  account: <><circle cx="12" cy="8.5" r="3.2"/><path d="M5.5 20v-1.5a6.5 6.5 0 0 1 13 0V20"/></>,
  settings: <><circle cx="12" cy="12" r="3"/><path d="m10 3-.8 2.5-2 .9-2.4-1.2-2 3.4 2 1.7v2.4l-2 1.7 2 3.4 2.4-1.2 2 .9L10 20h4l.8-2.5 2-.9 2.4 1.2 2-3.4-2-1.7v-2.4l2-1.7-2-3.4-2.4 1.2-2-.9L14 3Z"/></>,
} satisfies Record<string, ReactNode>;

export type IconName = keyof typeof glyphs;
// Derived from the registry so UI Lab and tests cannot omit newly added glyphs.
export const iconNames: readonly IconName[] = Object.freeze(Object.keys(glyphs) as IconName[]);
export type IconSize = 14 | 16 | 18 | 20 | 24;

export default function Icon({ name, size = 18 }: { name: IconName; size?: IconSize }) {
  return <svg className="una-icon" width={size} height={size} viewBox="0 0 24 24"
    fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round"
    strokeLinejoin="round" aria-hidden="true" focusable="false">{glyphs[name]}</svg>;
}
