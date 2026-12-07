import Icon from "./Icon";
import { useState } from "react";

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
  section: DesktopSection | null;
  accountSelected: boolean;
  settingsSelected: boolean;
  updateAvailable: boolean;
  onNavigate: (section: DesktopSection) => void;
  onAccount: () => void;
  onSettings: () => void;
};
export default function DesktopSidebar({ email, section, accountSelected, settingsSelected, updateAvailable,
  onNavigate, onAccount, onSettings }: Props) {
  return <aside className="desktop-sidebar" aria-label="应用侧边栏">
    <div className="desktop-sidebar-brand"><span className="brand-mark" aria-hidden="true">U</span><strong>UNA Seller</strong></div>
    <nav className="desktop-sidebar-nav" aria-label="主导航">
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
