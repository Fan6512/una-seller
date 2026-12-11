import { createContext, useCallback, useContext, useMemo, useRef, useState, type ReactNode } from "react";
import { readHiddenStoreSites, storeSitePreferenceKey, withStoreSiteVisibility, type HiddenStoreSites } from "./storeSiteVisibility";

const empty: HiddenStoreSites = new Set();
const StoreSiteContext = createContext<{ hidden: HiddenStoreSites; setVisible: (storeId: string, siteId: string, visible: boolean) => boolean }>({
  hidden: empty,
  setVisible: () => false,
});

export function StoreSitePreferences({ accountId, children }: { accountId: string; children: ReactNode }) {
  const key = storeSitePreferenceKey(accountId);
  const [hidden, setHidden] = useState(() => {
    try { return readHiddenStoreSites(localStorage.getItem(key)); } catch { return empty; }
  });
  const current = useRef(hidden);
  const setVisible = useCallback((storeId: string, siteId: string, visible: boolean) => {
    const next = withStoreSiteVisibility(current.current, storeId, siteId, visible);
    if (next === current.current) return true;
    try { localStorage.setItem(key, JSON.stringify([...next])); } catch { return false; }
    current.current = next;
    setHidden(next);
    return true;
  }, [key]);
  const value = useMemo(() => ({ hidden, setVisible }), [hidden, setVisible]);
  return <StoreSiteContext.Provider value={value}>{children}</StoreSiteContext.Provider>;
}

export function useStoreSitePreferences() {
  return useContext(StoreSiteContext);
}
