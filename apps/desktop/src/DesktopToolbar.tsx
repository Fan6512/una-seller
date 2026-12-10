import { createContext, useContext, useState, type FocusEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Button } from "./ui";
import type { StoreConnection } from "./stores";
import { storeDisplayName } from "./storeDisplayName";

// The toolbar owns layout only. Each business page still owns its selection,
// authorization, query and draft guard. Standalone pages keep their inline controls.
const ScopeOutlet = createContext<{ target: HTMLDivElement | null } | null>(null);

export function DesktopToolbarScope({ children, visible = true, inlineClassName }: { children: ReactNode; visible?: boolean; inlineClassName?: string }) {
  const outlet = useContext(ScopeOutlet);
  if (!visible) return null;
  if (!outlet) return inlineClassName ? <div className={inlineClassName}>{children}</div> : <>{children}</>;
  return outlet.target ? createPortal(children, outlet.target) : null;
}

// No guessed UP badge: the mode must have existing read-only evidence.
export function toolbarStoreLabel(store: StoreConnection) {
  const name = storeDisplayName(store);
  if (!store.publication_mode_checked_at) return name;
  const mode = store.publication_mode === "standard_up" ? "UP"
    : store.publication_mode === "fully_managed" ? "全托"
      : store.publication_mode === "legacy_candidate" ? "传统待确认" : "";
  return mode ? mode + " · " + name : name;
}

// Focus can land inside the viewport but underneath its sticky toolbar. Only
// correct actual business DOM focus; a portaled select, native modal or other
// overlay must retain its own focus/scroll contract.
export function revealToolbarFocus(event: FocusEvent<HTMLElement>) {
  const target = event.target;
  if (!(target instanceof HTMLElement) || !event.currentTarget.contains(target) ||
      target.closest("dialog, [role=dialog]")) return;
  const toolbar = event.currentTarget.closest(".desktop-content")?.querySelector(".desktop-toolbar");
  if (!toolbar) return;
  const header = toolbar.getBoundingClientRect(), rect = target.getBoundingClientRect();
  if (rect.width > 0 && rect.height > 0 && rect.top < header.bottom && rect.bottom > header.top &&
      rect.left < header.right && rect.right > header.left) {
    target.scrollIntoView({ block: "center", inline: "nearest", behavior: "instant" });
  }
}

export default function DesktopToolbar({ pageLabel, onManageStores, task, children }: {
  pageLabel: string; onManageStores?: () => void; task?: ReactNode; children: ReactNode;
}) {
  const [target, setTarget] = useState<HTMLDivElement | null>(null);
  return <ScopeOutlet.Provider value={{ target }}>
    <header className="desktop-toolbar" aria-label="全局工具栏" data-has-task={Boolean(task)}>
      <div className="desktop-toolbar-context">
        <div className="desktop-toolbar-scope" ref={setTarget}/>
        <span className="desktop-toolbar-page">{pageLabel}</span>
      </div>
      {/* DS-05C / #187 mounts its single real task island here, in normal flow. */}
      <div className="desktop-toolbar-task">{task}</div>
      <div className="desktop-toolbar-actions">
        {onManageStores && <Button variant="ghost" size="compact" onClick={onManageStores}>店铺管理</Button>}
      </div>
    </header>
    {children}
  </ScopeOutlet.Provider>;
}
