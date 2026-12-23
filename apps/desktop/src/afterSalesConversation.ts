export type AfterSalesRefreshResult = { status: "refreshed"; history_partial?: boolean; history_cursor?: string; reply_preflight_eligible?: boolean; reply_unavailable_reason?: "conversation_blocked" | "conversation_unverified" | "history_too_long" };

export function explicitOpenFailure(code: string, requestStarted = true) {
  // The server's explicit pre-dispatch code (or a locally proven absence
  // of API dispatch) is the only evidence safe enough to offer retry.
  if (code === "store_operations_paused" || code === "store_messages_paused") return {kind:"open_not_dispatched" as const,code,error:"店铺或消息接收已暂停，本次未读取平台会话，未标记已读。"};
  if (code === "store_read_only") return {kind:"open_not_dispatched" as const,code:"store_read_only",error:"店铺已开启只读保护，本次未读取平台会话，未标记已读。"};
  if (!requestStarted || code === "after_sales_open_not_dispatched") {
    return {
      kind: "open_not_dispatched" as const, code: "after_sales_open_not_dispatched",
      error: "未向美客多发起会话读取；请检查店铺授权、等待限流解除或稍后手动重试",
    };
  }
  return {
    kind: "open_unknown" as const, code: "after_sales_open_unknown",
    error: "未能确认读取结果，平台可能已将消息标为已读；请先核实平台状态，不要重复读取",
  };
}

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
