import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { authLifetime } from "./auth";
import { storeRequest } from "./stores";
import { isStoreSiteVisible, readHiddenStoreSites, withStoreSiteVisibility, type HiddenStoreSites } from "./storeSiteVisibility";

const path = "/api/v1/account/store-site-visibility";
const empty: HiddenStoreSites = new Set();
const StoreSiteContext = createContext<{
  hidden: HiddenStoreSites; ready: boolean; busy: boolean; loadError: boolean;
  refresh: () => Promise<void>;
  setVisible: (storeId: string, siteId: string, visible: boolean) => Promise<boolean>;
  confirmVisible: (storeId: string, siteId: string) => Promise<boolean>;
}>({ hidden: empty, ready: true, busy: false, loadError: false, refresh: async () => {},
  setVisible: async () => false, confirmVisible: async () => false });

// A signed-in workspace takes one successful startup snapshot. Window focus
// does not import another computer's changes into an active editor.
export function StoreSitePreferences({ children }: { children: ReactNode }) {
  const [hidden, setHidden] = useState(empty);
  const [ready, setReady] = useState(false);
  const [busy, setBusy] = useState(false);
  const [loadError, setLoadError] = useState(false);
  const active = useRef<AbortController>(null);
  const mounted = useRef(false);
  const initialized = useRef(false);
  const run = useCallback(async (work: (signal: AbortSignal) => Promise<boolean>) => {
    if (!mounted.current || active.current) return false;
    const request = new AbortController();
    active.current = request;
    const signal = AbortSignal.any([request.signal, authLifetime(), AbortSignal.timeout(8_000)]);
    setBusy(true);
    try { return await work(signal); } catch { return false; } finally {
      if (active.current === request) {
        active.current = null;
        setBusy(false);
      }
    }
  }, []);
  const refresh = useCallback(async () => {
    if (initialized.current) return;
    await run(async signal => {
      try {
        const result = await storeRequest<{ items?: unknown }>(path, "GET", signal);
        if (signal.aborted) return false;
        const next = readHiddenStoreSites(result?.items);
        initialized.current = true;
        setHidden(next);
        setReady(true);
        setLoadError(false);
        return true;
      } catch {
        if (mounted.current && (!signal.aborted || signal.reason?.name === "TimeoutError")) setLoadError(true);
        return false;
      }
    });
  }, [run]);
  useEffect(() => {
    mounted.current = true;
    void refresh();
    return () => {
      mounted.current = false;
      const request = active.current;
      active.current = null;
      request?.abort();
    };
  }, [refresh]);
  const setVisible = useCallback(async (storeId: string, siteId: string, visible: boolean) => {
    if (!initialized.current) return false;
    return run(async signal => {
      const result = await storeRequest<{ visible: boolean }>(path, "PUT", signal, false,
        JSON.stringify({ store_id: storeId, site_id: siteId, visible }));
      if (signal.aborted || result?.visible !== visible) return false;
      setHidden(current => withStoreSiteVisibility(current, storeId, siteId, visible));
      return true;
    });
  }, [run]);
  const confirmVisible = useCallback(async (storeId: string, siteId: string) => {
    if (!initialized.current) return false;
    return run(async signal => {
      const result = await storeRequest<{ items?: unknown }>(path, "GET", signal);
      if (signal.aborted) return false;
      // An uncertain write may already have landed. Read back only that pair,
      // without importing unrelated cross-device changes into this session.
      const actual = isStoreSiteVisible(readHiddenStoreSites(result?.items), storeId, siteId);
      setHidden(current => withStoreSiteVisibility(current, storeId, siteId, actual));
      return true;
    });
  }, [run]);
  const value = useMemo(() => ({ hidden, ready, busy, loadError, refresh, setVisible, confirmVisible }),
    [hidden, ready, busy, loadError, refresh, setVisible, confirmVisible]);
  return <StoreSiteContext.Provider value={value}>{children}</StoreSiteContext.Provider>;
}

export function useStoreSitePreferences() {
  return useContext(StoreSiteContext);
}

export function StoreSitePreferenceStatus() {
  const { ready, busy, loadError, refresh } = useStoreSitePreferences();
  if (ready) return null;
  return <p className="store-note" role="status">
    {loadError ? "云端站点设置暂不可用，当前暂显示全部已核实站点。" : "正在读取云端站点设置，当前暂显示全部已核实站点。"}
    {loadError && <> <button type="button" className="refresh-button" disabled={busy} onClick={() => void refresh()}>重试</button></>}
  </p>;
}
