import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { authLifetime } from "./auth";
import { StoreRequestError, storeRequest } from "./stores";
import { isStoreSiteVisible, readHiddenStoreSites, withStoreSiteVisibility, type HiddenStoreSites } from "./storeSiteVisibility";

const path = "/api/v1/account/store-site-visibility";
const empty: HiddenStoreSites = new Set();
export type StoreSiteWriteResult = "ok" | "busy" | "not_sent" | "session_expired" | "rejected" | "unconfirmed";

const StoreSiteContext = createContext<{
  hidden: HiddenStoreSites; ready: boolean; busy: boolean; loadError: boolean;
  loadOnce: () => Promise<void>;
  setVisible: (storeId: string, siteId: string, visible: boolean) => Promise<StoreSiteWriteResult>;
  confirmVisible: (storeId: string, siteId: string) => Promise<boolean>;
}>({ hidden: empty, ready: true, busy: false, loadError: false, loadOnce: async () => {},
  setVisible: async () => "not_sent", confirmVisible: async () => false });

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
  const run = useCallback(async <T,>(work: (signal: AbortSignal, request: AbortController) => Promise<T>, blocked: (busy: boolean) => T): Promise<T> => {
    if (!mounted.current || active.current) return blocked(Boolean(active.current));
    const request = new AbortController();
    active.current = request;
    const signal = AbortSignal.any([request.signal, authLifetime(), AbortSignal.timeout(8_000)]);
    setBusy(true);
    try { return await work(signal, request); } finally {
      if (active.current === request) {
        active.current = null;
        setBusy(false);
      }
    }
  }, []);
  const loadOnce = useCallback(async () => {
    if (initialized.current) return;
    await run(async (signal, request) => {
      try {
        const result = await storeRequest<{ items?: unknown }>(path, "GET", signal);
        signal.throwIfAborted();
        const next = readHiddenStoreSites(result?.items);
        initialized.current = true;
        setHidden(next);
        setReady(true);
        setLoadError(false);
        return true;
      } catch {
        if (mounted.current && active.current === request) setLoadError(true);
        return false;
      }
    }, () => false);
  }, [run]);
  useEffect(() => {
    mounted.current = true;
    void loadOnce();
    return () => {
      mounted.current = false;
      const request = active.current;
      active.current = null;
      request?.abort();
    };
  }, [loadOnce]);
  const setVisible = useCallback(async (storeId: string, siteId: string, visible: boolean): Promise<StoreSiteWriteResult> => {
    if (!initialized.current) return active.current ? "busy" : "not_sent";
    return run<StoreSiteWriteResult>(async signal => {
      let dispatched = false;
      try {
        const result = await storeRequest<{ visible: boolean }>(path, "PUT", signal, false,
          JSON.stringify({ store_id: storeId, site_id: siteId, visible }), undefined, () => { dispatched = true; });
        if (signal.aborted || result?.visible !== visible) return "unconfirmed";
        setHidden(current => withStoreSiteVisibility(current, storeId, siteId, visible));
        return "ok";
      } catch (error) {
        if (!dispatched) return "not_sent";
        if (error instanceof StoreRequestError) {
          if (error.status === 401 && error.code === "session_expired") return "session_expired";
          if ([400, 401, 403, 404, 405].includes(error.status)) return "rejected";
        }
        return "unconfirmed";
      }
    }, busy => busy ? "busy" : "not_sent");
  }, [run]);
  const confirmVisible = useCallback(async (storeId: string, siteId: string) => {
    if (!initialized.current) return false;
    return run(async signal => {
      try {
        const result = await storeRequest<{ items?: unknown }>(path, "GET", signal);
        if (signal.aborted) return false;
        // Read back only the touched pair, without importing unrelated
        // cross-device changes into the active session.
        const actual = isStoreSiteVisible(readHiddenStoreSites(result?.items), storeId, siteId);
        setHidden(current => withStoreSiteVisibility(current, storeId, siteId, actual));
        return true;
      } catch { return false; }
    }, () => false);
  }, [run]);
  const value = useMemo(() => ({ hidden, ready, busy, loadError, loadOnce, setVisible, confirmVisible }),
    [hidden, ready, busy, loadError, loadOnce, setVisible, confirmVisible]);
  return <StoreSiteContext.Provider value={value}>{children}</StoreSiteContext.Provider>;
}

export function useStoreSitePreferences() {
  return useContext(StoreSiteContext);
}

export function StoreSitePreferenceStatus() {
  const { ready, busy, loadError, loadOnce } = useStoreSitePreferences();
  if (ready) return null;
  return <p className="store-note" role="status">
    {loadError ? "云端站点设置暂不可用，当前暂显示全部已核实站点。" : "正在读取云端站点设置，当前暂显示全部已核实站点。"}
    {loadError && <> <button type="button" className="refresh-button" disabled={busy} onClick={() => void loadOnce()}>重试</button></>}
  </p>;
}
