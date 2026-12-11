// The initial read must render before the optional platform refresh. An
// incomplete refresh leaves the previous local result intact.
export async function readThenRefreshAfterSales<P extends { can_refresh?: boolean }>(options: {
  isConversation: boolean;
  signal: AbortSignal;
  read: () => Promise<P>;
  refresh: () => Promise<void>;
  present: (page: P) => void;
  syncing: () => void;
  complete: () => void;
  refreshFailed: (error: unknown) => void;
}) {
  const cached = await options.read();
  if (options.signal.aborted) return;
  options.present(cached);
  if (!options.isConversation || !cached.can_refresh) return;
  options.syncing();
  try {
    await options.refresh();
    if (options.signal.aborted) return;
    const page = await options.read();
    if (options.signal.aborted) return;
    options.present(page);
    options.complete();
  } catch (error) {
    if (!options.signal.aborted) options.refreshFailed(error);
  }
}
