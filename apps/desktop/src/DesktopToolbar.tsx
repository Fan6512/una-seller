import { createContext, useContext, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Button } from "./ui";
import type { StoreConnection } from "./stores";

// The toolbar owns layout only. Each business page still owns its selection,
// authorization, query and draft guard. Standalone pages keep their inline controls.
const ScopeOutlet = createContext<{ target: HTMLDivElement | null } | null>(null);

export function DesktopToolbarScope({ children, visible = true }: { children: ReactNode; visible?: boolean }) {
  const outlet = useContext(ScopeOutlet);
  if (!visible) return null;
  if (!outlet) return <>{children}</>;
  return outlet.target ? createPortal(children, outlet.target) : null;
}

// No guessed UP badge: the mode must have existing read-only evidence.
export function toolbarStoreLabel(store: StoreConnection) {
  const name = store.nickname || store.seller_id;
  if (!store.publication_mode_checked_at) return name;
  const mode = store.publication_mode === "standard_up" ? "UP"
    : store.publication_mode === "fully_managed" ? "全托"
      : store.publication_mode === "legacy_candidate" ? "传统待确认" : "";
  return mode ? mode + " · " + name : name;
}

export default function DesktopToolbar({ pageLabel, onManageStores, task, children }: {
  pageLabel: string; onManageStores?: () => void; task?: ReactNode; children: ReactNode;
}) {
  const [target, setTarget] = useState<HTMLDivElement | null>(null);
  return <ScopeOutlet.Provider value={{ target }}>
    <header className="desktop-toolbar" aria-label="全局工具栏">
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
