export type AfterSalesRefreshResult = { status: "refreshed"; history_partial?: boolean; history_cursor?: string; reply_preflight_eligible?: boolean; reply_unavailable_reason?: "conversation_blocked" | "conversation_unverified" | "history_too_long" };

type LocalReadback<P> = {
  signal: AbortSignal;
  read: () => Promise<P>;
  present: (page: P) => void;
  complete: (result: AfterSalesRefreshResult) => void;
  readbackFailed: (result: AfterSalesRefreshResult) => void;
};

type RefreshFlow<P> = LocalReadback<P> & {
  refresh: () => Promise<AfterSalesRefreshResult>;
  syncing: () => void;
  refreshFailed: (error: unknown) => void;
};

// An acknowledged refresh must not be replayed just because the local GET failed.
export async function readRefreshedAfterSales<P>(options: LocalReadback<P>, result: AfterSalesRefreshResult) {
  if (options.signal.aborted) return;
  let page: P;
  try {
    page = await options.read();
  } catch {
    if (!options.signal.aborted) options.readbackFailed(result);
    return;
  }
  if (options.signal.aborted) return;
  options.present(page);
  options.complete(result);
}

export async function refreshAndReadAfterSales<P>(options: RefreshFlow<P>) {
  if (options.signal.aborted) return;
  options.syncing();
  let result: AfterSalesRefreshResult;
  try {
    result = await options.refresh();
  } catch (error) {
    if (!options.signal.aborted) options.refreshFailed(error);
    return;
  }
  await readRefreshedAfterSales(options, result);
}

// Present local data before optionally updating it from the platform.
export async function readThenRefreshAfterSales<P extends { can_refresh?: boolean; can_open?: boolean }>(
  options: RefreshFlow<P> & { isConversation: boolean },
) {
  const cached = await options.read();
  if (options.signal.aborted) return;
  options.present(cached);
  if (!options.isConversation || !cached.can_refresh || cached.can_open) return;
  await refreshAndReadAfterSales(options);
}
