import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { authLifetime } from "./auth";
import { storeRequest } from "./stores";
import { readHiddenStoreSites, withStoreSiteVisibility, type HiddenStoreSites } from "./storeSiteVisibility";

const path = "/api/v1/account/store-site-visibility";
const empty: HiddenStoreSites = new Set();
const StoreSiteContext = createContext<{
  hidden: HiddenStoreSites; ready: boolean; busy: boolean; loadError: boolean;
  refresh: () => Promise<void>;
  setVisible: (storeId: string, siteId: string, visible: boolean) => Promise<boolean>;
}>({ hidden: empty, ready: false, busy: false, loadError: false, refresh: async () => {}, setVisible: async () => false });

// The authenticated workspace remounts this provider on account change. Cloud
// is the only persistent copy; keep confirmed preferences in memory only.
export function StoreSitePreferences({ children }: { children: ReactNode }) {
  const [hidden, setHidden] = useState(empty);
  const [ready, setReady] = useState(false);
  const [busy, setBusy] = useState(false);
  const [loadError, setLoadError] = useState(false);
  const active = useRef<AbortController>(null);
  const mounted = useRef<AbortController>(null);
  const refresh = useCallback(async () => {
    if (!mounted.current || active.current) return;
    const request = new AbortController();
    active.current = request;
    const signal = AbortSignal.any([request.signal, authLifetime(), AbortSignal.timeout(8_000)]);
    setBusy(true);
    try {
      const result = await storeRequest<{ items?: unknown }>(path, "GET", signal);
      if (!signal.aborted) {
        setHidden(readHiddenStoreSites(result?.items));
        setReady(true);
        setLoadError(false);
      }
    } catch {
      if (!request.signal.aborted && mounted.current) setLoadError(true);
    } finally {
      if (active.current === request) {
        active.current = null;
        setBusy(false);
      }
    }
  }, []);
  useEffect(() => {
    mounted.current = new AbortController();
    void refresh();
    const focus = () => { void refresh(); };
    window.addEventListener("focus", focus);
    return () => {
      window.removeEventListener("focus", focus);
      mounted.current = null;
      const request = active.current;
      active.current = null;
      request?.abort();
    };
  }, [refresh]);
  const setVisible = useCallback(async (storeId: string, siteId: string, visible: boolean) => {
    if (!mounted.current || active.current || !ready || loadError) return false;
    const request = new AbortController();
    active.current = request;
    const signal = AbortSignal.any([request.signal, authLifetime(), AbortSignal.timeout(8_000)]);
    setBusy(true);
    try {
      const result = await storeRequest<{ visible: boolean }>(path, "PUT", signal, false,
        JSON.stringify({ store_id: storeId, site_id: siteId, visible }));
      if (signal.aborted || result?.visible !== visible) return false;
      setHidden(current => withStoreSiteVisibility(current, storeId, siteId, visible));
      return true;
    } catch {
      // Do not automatically retry a write that may already have landed.
      return false;
    } finally {
      if (active.current === request) {
        active.current = null;
        setBusy(false);
      }
    }
  }, [ready, loadError]);
  const value = useMemo(() => ({ hidden, ready, busy, loadError, refresh, setVisible }),
    [hidden, ready, busy, loadError, refresh, setVisible]);
  return <StoreSiteContext.Provider value={value}>{children}</StoreSiteContext.Provider>;
}

export function useStoreSitePreferences() {
  return useContext(StoreSiteContext);
}
