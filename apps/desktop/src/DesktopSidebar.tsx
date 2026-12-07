import Icon from "./Icon";
import { useEffect, useState } from "react";
import { IconButton } from "./uiInteractions";

const SIDEBAR_PREFERENCE = "una-seller:shell:sidebar";
const NARROW_WIDTH = 1000;
const NARROW_WINDOW = "(max-width: " + NARROW_WIDTH + "px)";

function narrowWindow() {
  if (typeof window === "undefined") return false;
  try { return window.matchMedia(NARROW_WINDOW).matches; }
  catch { return window.innerWidth <= NARROW_WIDTH; }
}

// A window-level visual preference, not account or business state. Narrow
// windows temporarily force compact mode without overwriting the saved choice.
export function useDesktopSidebar() {
  const [preferredCollapsed, setPreferredCollapsed] = useState(() => {
    try { return window.localStorage.getItem(SIDEBAR_PREFERENCE) === "collapsed"; }
    catch { return false; }
  });
  const [narrow, setNarrow] = useState(narrowWindow);
  useEffect(() => {
    let active = true;
    let media: MediaQueryList | undefined;
    try { media = window.matchMedia(NARROW_WINDOW); }
    catch { /* Older WebViews can use resize instead. */ }
    const update = () => { if (active) setNarrow(narrowWindow()); };
    update();
    if (media && typeof media.addEventListener === "function" && typeof media.removeEventListener === "function") {
      media.addEventListener("change", update);
      return () => { active = false; media.removeEventListener("change", update); };
    }
    if (media && typeof media.addListener === "function" && typeof media.removeListener === "function") {
      media.addListener(update);
      return () => { active = false; media.removeListener(update); };
    }
    window.addEventListener("resize", update);
    return () => { active = false; window.removeEventListener("resize", update); };
  }, []);
  const collapsed = narrow || preferredCollapsed;
  function toggle() {
    // Read the current viewport too, in case a resize precedes the React commit.
    if (narrow || narrowWindow()) return;
    const next = !preferredCollapsed;
    setPreferredCollapsed(next);
    try { window.localStorage.setItem(SIDEBAR_PREFERENCE, next ? "collapsed" : "expanded"); }
    catch { /* Keep the current window preference even when storage is unavailable. */ }
  }
  return { collapsed, narrow, toggle };
}

// Shell-only navigation. Business modules own their pages, data and permissions.
export type DesktopSection = "operations" | "collections" | "published" | "orders" | "afterSales";
export const desktopSections = [
  { id: "operations", label: "运营中心" },
  { id: "collections", label: "工作台" },
  { id: "published", label: "已刊登商品" },
  { id: "orders", label: "订单管理" },
  { id: "afterSales", label: "售后管理" },
] as const;


type Props = {
  email: string;
  collapsed: boolean;
  narrow: boolean;
  onToggle: () => void;
  section: DesktopSection | null;
  accountSelected: boolean;
  settingsSelected: boolean;
  updateAvailable: boolean;
  onNavigate: (section: DesktopSection) => void;
  onAccount: () => void;
  onSettings: () => void;
};
export default function DesktopSidebar({ email, collapsed, narrow, onToggle, section, accountSelected, settingsSelected, updateAvailable,
  onNavigate, onAccount, onSettings }: Props) {
  return <aside className="desktop-sidebar" aria-label="应用侧边栏">
    <div className="desktop-sidebar-brand">
      <span className="brand-mark" aria-hidden="true">U</span><strong>UNA Seller</strong>
      <IconButton icon={collapsed ? "right" : "left"} size="compact" className="desktop-sidebar-toggle"
        label={narrow ? "窄窗口自动折叠导航" : collapsed ? "展开导航" : "折叠导航"}
        aria-expanded={!collapsed} aria-controls="desktop-primary-navigation" aria-disabled={narrow || undefined}
        onClick={() => { if (!narrow) onToggle(); }}/>
    </div>
    <nav id="desktop-primary-navigation" className="desktop-sidebar-nav" aria-label="主导航">
      {desktopSections.map(item => <button key={item.id} type="button" className="desktop-nav-item"
        aria-current={section === item.id ? "page" : undefined} aria-label={item.label} title={item.label}
        onClick={() => onNavigate(item.id)}>
        <Icon name={item.id === "published" ? "box" : item.id} size={18}/><span>{item.label}</span>
      </button>)}
    </nav>
    <div className="desktop-sidebar-footer">
      <button type="button" className="desktop-profile" aria-label="个人中心" title={email || "个人中心"}
        aria-current={accountSelected ? "page" : undefined} onClick={onAccount}>
        <span className="desktop-avatar"><Icon name="account" size={18}/></span>
        <span className="desktop-profile-text"><strong>个人中心</strong><small>{email || "当前用户"}</small></span>
      </button>
      <button type="button" className="desktop-settings-icon" aria-label={updateAvailable ? "设置，有可用更新" : "设置"}
        title={updateAvailable ? "设置 · 有更新" : "设置"} aria-current={settingsSelected ? "page" : undefined}
        onClick={onSettings}><Icon name="settings" size={18}/>{updateAvailable && <span className="desktop-update-dot" aria-hidden="true"/>}</button>
    </div>
  </aside>;
}

// One dismissible popup per observed failure episode. Unmount on recovery;
// do not re-open on ordinary re-renders or take focus away from business work.
export function ConnectionAlert({ title, message, actionLabel, onAction, hidden = false }: {
  title: string; message: string; actionLabel: string; onAction: () => boolean; hidden?: boolean;
}) {
  const [dismissed, setDismissed] = useState(false);
  if (dismissed || hidden) return null;
  return <aside className="desktop-connection-alert" role="region" aria-label={title}>
    <div className="desktop-connection-copy" role="alert"><strong>{title}</strong><p>{message}</p></div>
    <div className="desktop-connection-actions">
      <button type="button" className="desktop-alert-dismiss" onClick={() => setDismissed(true)}>稍后</button>
      <button type="button" className="desktop-alert-action" onClick={() => { if (onAction()) setDismissed(true); }}>{actionLabel}</button>
    </div>
  </aside>;
}
