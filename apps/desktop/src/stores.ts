import { isUnknownWriteOutcome, unknownWriteOutcomeCode, unknownWriteOutcomeMessage } from "./apiErrors";
import { explicitOpenFailure, type AfterSalesRefreshResult } from "./afterSalesConversation";
import { copyTaskPath, copyTaskPayload, type CopyTaskSelection, type CopyTaskStatus } from "./copyTaskModel";
import { authLifetime, getAccessToken, rejectSession } from "./auth";
import { apiBase } from "./collections";
import { beginRequestDiagnostic } from "./DevelopmentDiagnostics";
import type { Listing } from "./PublishedListingView";
import type { CopyBatchEntry, CopyBatchStatus, CopySource } from "./copyTaskStore";

export type StoreMarketplace = {
  user_id: number | string;
  site_id: string;
  logistic_type: string;
};

export type StoreConnection = {
  id: string;
  seller_id: string;
  nickname: string;
  display_name?: string;
  status: "connected" | "token_expired" | "reauth_required" | "refresh_unknown" | "disconnected";
  token_expires_at?: string | null;
  updated_at: string;
  can_unbind?: boolean;
  marketplaces_status: "verified" | "unverified";
  operations_enabled?: boolean;
  messages_enabled?: boolean;
  read_only_protection?: boolean;
  publication_enabled?: boolean;
  marketplaces: StoreMarketplace[];
  operation_mode?: "self_shipping" | "cn_fulfillment" | "semi_managed" | "fully_managed" | "local_fulfillment" | "us_fulfillment" | "cross_dock" | "mixed" | "undetermined";
  listing_mode?: "up" | "legacy_candidate" | "mixed" | "undetermined";
  operation_mode_status?: "unavailable" | "pending" | "verifying" | "verified" | "failed" | "paused";
  operation_mode_checked_at?: string | null;
  operation_mode_retry_at?: string | null;
  // Reserved only: FTI subtype recognition is not implemented.
  fti_subtype?: "unknown";
  // Compatibility route, not the two display dimensions above.
  publication_mode?: "fully_managed" | "standard_up" | "legacy_candidate" | "undetermined";
  publication_mode_checked_at?: string | null;
  publication_evidence?: PublicationEvidence | null;
};

export type AfterSalesConversation = { storeId: string; siteId: string; sellerId: string; packId: string };
export type AfterSalesKind = "question" | "message" | "claim";
export type AfterSalesProduct = { order_id?: string; item_id?: string; product_title?: string; product_image_url?: string };
export type AfterSalesItem = AfterSalesProduct & {
  can_read_claim?: boolean;
  can_read_claim_evidence?: boolean;
  can_claim_actions?: boolean;
  can_reply?: boolean;
  reply_state?: "reserved" | "verifying" | "unknown" | "accepted" | "rejected";
  kind: AfterSalesKind;
  store_id: string;
  site_id: string;
  seller_id: string;
  resource_id: string;
  related_id: string;
  status: string;
  stage: string;
  claim_type: string;
  reason_code: string;
  body: string;
  translated_body: string;
  answer: string;
  direction: string;
  created_at: string;
  checked_at: string;
  time_kind: "created" | "updated";
  due_at?: string | null;
  due_kind: "" | "resource" | "detail";
  seller_mandatory: boolean;
  action_responsible: string;
  claim_evidence: string;
  evidence_current: boolean;
};
export type AfterSalesUnreadHint = AfterSalesProduct & { store_id: string; site_id: string; seller_id: string; pack_id: string; unread_count: number; observed_at: string };
export type AfterSalesPage = { items: AfterSalesItem[]; next_cursor?: string; can_refresh?: boolean; can_open?: boolean; unread_hints?: AfterSalesUnreadHint[] };

export type PublicationEvidence = {
  publication_mode: "fully_managed" | "standard_up" | "legacy_candidate" | "undetermined";
  mode_evidence_level: "c0_read_only_not_publish_approved";
  sell_allowed: "enabled" | "disabled" | "unverified";
  user_product_seller: "present" | "absent" | "unverified";
  warehouse_management: "present" | "absent" | "unverified";
  sites: {
    site_id: string;
    logistic_type: string;
    business_model: string;
    official_business_model?: string;
    pricing_model: string;
    user_product: string;
  }[];
  checked_at: string;
};

export type Review = { listing_id?: string; reason: string; skippable: boolean };
export type ListingPage = { items: Listing[]; has_more: boolean; synced_at: string | null; total?:number; search_query?:string; search_kind?:"id"|"all"|"sku" };
export type ListingSyncTask = {
  id: string;
  run_id?: string;
  run_total_scopes?: number;
  store_id?: string;
  store_nickname?: string;
  site_id?: string;
  logistic_type?: string;
  state: "queued" | "running" | "retry_wait" | "needs_review" | "completed" | "failed";
  total: number | null;
  discovered: number;
  scan_complete: boolean;
  processed: number;
  saved: number;
  partial: number;
  skipped: number;
  snapshot_rejected?: number;
  needs_review?: number;
  error_code: string;
  updated_at: string;
  finished_at?: string;
  review?: Review;
};

export type ListingInitializationStatus = {
  id: string;
  scopes_changed?: boolean;
  state: "queued" | "running" | "retry_wait" | "needs_review" | "completed" | "failed";
  total_scopes: number;
  completed_scopes: number;
  active_scopes: number;
  needs_review_scopes: number;
  failed_scopes: number;
  total: number | null;
  discovered: number;
  processed: number;
  saved: number;
  partial: number;
  skipped: number;
  snapshot_rejected?: number;
  created_at: string;
  items: ListingSyncTask[];
};

export class StoreRequestError extends Error {
  readonly status: number;
  readonly code: string;
  readonly retryAfter: string | null;

  constructor(message: string, status: number, code = "", retryAfter: string | null = null) {
    super(message);
    this.status = status;
    this.code = code;
    this.retryAfter = retryAfter;
  }
}

const cacheTTL = 60_000;
const refreshAhead = 60_000;
type StoreSession = {
  stores?: { items: StoreConnection[]; expires: number };
  storesRead?: Promise<StoreConnection[]>;
  storesRevision: number;
  storeListeners: Set<(items: StoreConnection[]) => void>;
  checks: Map<string, Promise<{ status: string; marketplaces_verified: boolean }>>;
  unconfirmedChecks: Set<string>;
  pages: Map<string, { page: ListingPage; expires: number }>;
  listingRevision: number;
};
const storeSessions = new WeakMap<AbortSignal, StoreSession>();

function storeSession(lifetime = authLifetime()) {
  lifetime.throwIfAborted();
  let session = storeSessions.get(lifetime);
  if (!session) {
    const fresh: StoreSession = {
      storesRevision: 0, storeListeners: new Set(), checks: new Map(), unconfirmedChecks: new Set(), pages: new Map(), listingRevision: 0,
    };
    storeSessions.set(lifetime, fresh);
    lifetime.addEventListener("abort", () => {
      fresh.stores = undefined;
      fresh.pages.clear();
      fresh.checks.clear();
      fresh.unconfirmedChecks.clear();
      fresh.storeListeners.clear();
      storeSessions.delete(lifetime);
    }, { once: true });
    session = fresh;
  }
  return session;
}

export function listingErrorMessage(code: string, platformStatus?: number): string {
  switch (code) {
    case "description_unavailable": return "平台暂未提供该商品的完整描述";
    case "description_link_missing": return "这条商品缺少可读取描述的关联标识";
    case "listing_unavailable": return "商品服务暂不可用，请稍后重试";
    case "listing_method": return "此接口不支持当前请求方式";
    case "category_invalid": return "类目 ID 与当前站点不匹配";
    case "category_unavailable": return "无法读取该类目的平台属性规则，请核对分类或稍后重试";
    case "store_operations_paused": return "店铺已停用，请在店铺管理重新启用";
    case "listing_store_missing": return "店铺不存在或无权访问";
    case "listing_site_unverified": return "该站点尚未验证";
    case "listing_reauthorization": return "此店铺需要重新授权";
    case "listing_platform_auth": return "美客多拒绝商品访问，请在店铺管理验证连接和权限";
    case "listing_token_expired": return "店铺访问令牌已到期，请重新发起操作以先检查续签状态";
    case "listing_refresh_unknown": return "店铺 Token 续签状态待确认，请在店铺管理处理";
    case "listing_auth_changed": return "店铺授权在请求期间变化，请重试";
    case "listing_scope_changed": return "店铺站点/卖家映射已变化，请等待旧任务结束后重新初始化";
    case "listing_task_not_found": return "商品同步任务不存在或已被重建，请刷新任务状态";
    case "listing_scan_incomplete": return "平台报告的商品总数尚未全部发现，扫描已重新开始；多次仍不一致会暂停等待核实";
    case "listing_scan_restarted": return "扫描游标已过期，正在重新扫描，已发现的商品不会丢失";
    case "listing_scan_restart_limit": return "扫描游标多次过期，已暂停自动同步，请核实后重新扫描";
    case "listing_scan_cursor_rejected": return "平台拒绝了当前扫描游标，可重新开始扫描，已保存的商品不会丢失";
    case "listing_rate_limited": return "美客多限制请求频率，请稍后继续";
    case "listing_search_invalid": return "搜索条件无效，请输入不超过 120 个字符。";
    case "listing_timeout": return "商品请求超时，请稍后查看后台任务状态或重试读取";
    case "listing_transport": return "连接美客多时网络中断，请重试";
    case "listing_identity_mismatch": return "刊登归属与授权范围不一致，需要人工核实";
    case "listing_review_changed": return "待核实商品状态已变化，请重新读取任务状态";
    case "listing_canceled": return "读取请求已取消，请重新读取商品";
    case "listing_invalid_response": return "美客多返回了无法识别的刊登数据，需要人工核实";
    default: return platformStatus ? "美客多商品请求失败（HTTP " + platformStatus + "）" : "商品请求失败";
  }
}

export function readableStoreError(error: unknown, fallback: string): string {
  if (error instanceof Error && error.name === "TimeoutError") {
    return "请求超时，请检查网络后重试";
  }
  return error instanceof Error ? error.message : fallback;
}

export async function storeRequest<T>(path: string, method: "GET" | "POST" | "PATCH" | "PUT", signal?: AbortSignal, listing = false, body?: string,
  errorLabel?: (code: string, status: number, detail?: {reason_code?:string; normalized_selection?:CopySource}) => string, onDispatch?: () => void): Promise<T> {
  const lifetime = authLifetime();
  const diagnostic = beginRequestDiagnostic(path, method);
  const assertActive = () => {
    lifetime.throwIfAborted();
    signal?.throwIfAborted();
  };
  const unreadable = () => new Error(method === "POST"
    ? "未收到可读取的任务响应，请刷新任务状态确认服务器是否已接收"
    : method === "PATCH" ? "店铺名称保存结果未能确认，请刷新店铺列表核实"
    : "无法读取服务端已保存商品，请重试读取");
  const request = async (refresh = false) => {
    let duringPreflight = true;
    try {
      assertActive();
      const token = await getAccessToken(refresh, diagnostic
        ? (cached) => diagnostic("token_preflight", undefined, undefined, cached) : undefined);
      duringPreflight = false;
      assertActive();
      onDispatch?.();
      const response = await fetch(apiBase + path, {
        method,
        signal,
        cache: "no-store",
        headers: body === undefined ? { Authorization: "Bearer " + token } : {
          Authorization: "Bearer " + token, "Content-Type": "application/json",
        },
        body,
      });
      assertActive();
      diagnostic?.("response_headers", response);
      return response;
    } catch (error) {
      diagnostic?.("failed", undefined,
        signal?.reason?.name === "TimeoutError" ? "timeout" :
        lifetime.aborted || signal?.aborted ? "aborted" :
        duringPreflight ? "token_preflight" : "network");
      assertActive();
      if ((listing || (method === "PATCH" && !duringPreflight)) && error instanceof TypeError) throw unreadable();
      if (error instanceof TypeError) throw new Error("无法连接店铺服务，请检查网络后重试");
      throw error;
    }
  };
  let response = await request();
  assertActive();
  if (response.status === 401) {
    if (method === "POST" || (method === "PUT" && path !== "/api/v1/account/store-site-visibility")) {
      // Keep non-idempotent operations on the explicit recovery path.
      diagnostic?.("failed", response);
      await getAccessToken(true, diagnostic
        ? (cached) => diagnostic("token_preflight", undefined, undefined, cached) : undefined);
      assertActive();
      throw new StoreRequestError("登录令牌已刷新，请确认状态后重新发起操作", 401);
    }
    // The site preference handler returns 401 before writing. A definitive
    // refusal can retry once with the same authenticated account; transport
    // failures never replay the mutation.
    response = await request(true);
    assertActive();
    if (response.status === 401) {
      diagnostic?.("failed", response);
      rejectSession();
      if (method === "PUT" && path === "/api/v1/account/store-site-visibility") {
        throw new StoreRequestError("登录已过期，请重新登录", 401, "session_expired");
      }
      throw new Error("登录已过期，请重新登录");
    }
  }
  if (!response.ok) {
    if (response.status===503) {
      const detail=await response.clone().json().catch(()=>null) as {code?:string}|null;
      assertActive();
      if(isUnknownWriteOutcome(detail)){
        diagnostic?.("failed",response,unknownWriteOutcomeCode);
        throw new StoreRequestError(unknownWriteOutcomeMessage,503,unknownWriteOutcomeCode);
      }
    }
    if (listing) {
      const detail = await response.json().catch((error: unknown) => {
        assertActive();
        if (error instanceof Error && error.name === "AbortError") throw error;
        return null;
      }) as { code?: string; platform_status?: number; skipped?: number } | null;
      diagnostic?.("failed", response, detail?.code);
      const reason = detail?.code ? listingErrorMessage(detail.code, detail.platform_status)
        : "商品请求失败（HTTP " + response.status + "）";
      assertActive();
      throw new StoreRequestError(detail?.skipped ? reason + "，该批已跳过 " + detail.skipped + " 条" : reason, response.status, detail?.code);
    }
    if (errorLabel) {
      const detail = await response.json().catch(() => null) as { error?: string; reason_code?:string; normalized_selection?:CopySource } | null;
      assertActive();
      diagnostic?.("failed", response, detail?.error);
      const code = detail?.error || "order_unavailable";
      throw new StoreRequestError(errorLabel(code, response.status, detail??undefined), response.status, code, response.headers.get("Retry-After"));
    }
    if (response.status === 409) {
      const detail = await response.json().catch(() => null) as {error?:string; code?:string} | null;
      assertActive();
      const code=detail?.code??detail?.error;
      if (code==="store_operations_paused") {
        diagnostic?.("failed",response,code);
        throw new StoreRequestError(listingErrorMessage(code),response.status,code);
      }
    }
    diagnostic?.("failed", response);
    const reason = ({
      503: "暂时无法检查店铺连接，请稍后验证",
      404: "店铺不存在或无权访问",
      403: "此店铺需要重新授权",
      409: "续签结果待确认，请在店铺管理检查后处理",
    } as Record<number, string>)[response.status];
    throw new StoreRequestError(reason ?? "店铺操作失败（HTTP " + response.status + "）", response.status);
  }
  try {
    const result = await response.json() as T;
    assertActive();
    diagnostic?.("response_body", response, (result as { interruption?: { code?: unknown } } | null)?.interruption?.code);
    return result;
  } catch (error) {
    diagnostic?.("failed", response, signal?.reason?.name === "TimeoutError" ? "timeout" :
      lifetime.aborted || signal?.aborted ? "aborted" : "invalid_body");
    assertActive();
    if (listing && !(error instanceof Error && error.name === "AbortError")) throw unreadable();
    throw error;
  }
}

// Cache reads are safe even while a sign-out abort listener is running.
export function cachedStores() {
  const lifetime = authLifetime();
  if (lifetime.aborted) return undefined;
  const cached = storeSession(lifetime).stores;
  return cached && cached.expires > Date.now() ? cached.items : undefined;
}

export function watchStoreList(listener: (items: StoreConnection[]) => void) {
  const lifetime = authLifetime();
  if (lifetime.aborted) return () => {};
  const { storeListeners } = storeSession(lifetime);
  storeListeners.add(listener);
  return () => { storeListeners.delete(listener); };
}

export type ReplyDraftEvidence = { revision: string; content_hash: string };

export function recheckAfterSalesReply(item: AfterSalesItem, draft?: ReplyDraftEvidence) {
  return storeRequest<{ status: "accepted" }>("/api/v1/stores/after-sales/recheck", "POST",
    AbortSignal.timeout(20000), false,
    JSON.stringify({ kind: item.kind, store_id: item.store_id, site_id: item.site_id,
      seller_id: item.seller_id, ...(item.kind === "message" ? { pack_id: item.related_id } : { resource_id: item.resource_id }), ...(draft ? { draft } : {}) }),
    () => "尚未确认发送结果，请核对平台或稍后重新核验；不会重发");
}

export const claimReplyLocked = "发送结果待确认，此索赔已暂停在工作台回复。请先到美客多核对，勿重复发送。";

export function submitAfterSalesReply(item: AfterSalesItem, text: string, thread?: ClaimThread) {
  const { kind, store_id, site_id, seller_id, resource_id, checked_at } = item;
  return storeRequest<{ status: "accepted" }>("/api/v1/stores/after-sales/reply", "POST",
    AbortSignal.timeout(20000), false,
    JSON.stringify({ kind, store_id, site_id, seller_id, resource_id, checked_at, text, confirmed: true,
      revision: thread?.revision, receiver_role: thread?.receiver_role }),
    code => {
      if (code === "after_sales_conversation_blocked") return "美客多已限制此会话回复，仍可查看已同步消息。";
      if (code === "after_sales_conversation_unverified") return "暂时无法确认美客多会话状态，未发送。请重新更新会话。";
      if (code === "after_sales_reply_history_too_long") return "会话超过工作台的回复范围，仍可补齐和查看历史。";
      if (code === "after_sales_translation_pending") return "这笔订单有消息正在翻译，暂不能核验回复。请稍后再试，或到美客多卖家中心回复。";
      if (code === "after_sales_history_changed" || code === "after_sales_scope") return "记录或权限已变化，请重新读取后核实";
      if (code === "store_read_only") return "店铺已开启只读保护，本次未执行。";
      if (code === "store_operations_paused" || code === "store_messages_paused") return "店铺或消息接收已暂停，请在店铺管理重新启用";
      if (code === "after_sales_disabled") return "发送功能未启用";
      if (code === "after_sales_invalid") return "回复内容或目标无效";
      if (code === "after_sales_claim_rejected") return "美客多明确拒绝了此次发送。请检查店铺授权，再更新索赔对话。";
      return kind === "claim" ? claimReplyLocked : "发送结果待确认，请先到平台查看，勿重复发送";
    });
}

export type ClaimThread = {
  reply_state?: AfterSalesItem["reply_state"] | "rejected";
  ambiguous_messages?: boolean;
  draft_receipt_state?: "accepted" | "rejected";
  can_reply?: boolean;
  revision: string; seller_role: string; receiver_role?: string;
  messages: { sender_role: string; receiver_role: string; date_created: string; message: string; translated_message: string }[];
};

export type ClaimActionTarget = Pick<AfterSalesItem, "store_id" | "site_id" | "seller_id" | "resource_id">;

export type ClaimActionOperation = {
  request_id: string;
  action: "open_dispute" | "partial_refund" | "refund";
  state: "reserved" | "verifying" | "unknown" | "submitted" | "accepted" | "rejected";
  percentage?: string;
  amount?: string;
  currency_id?: string;
  claim_status?: string;
  claim_stage?: string;
  resolution_reason?: string;
  expected_resolution?: string;
  expected_resolution_status?: string;
  check_reason?: string;
  created_at: string;
  last_checked_at?: string;
};

export type ClaimActionOptions = {
  claim_status: string;
  stage: string;
  claim_type: string;
  reason_code: string;
  resolution_reason?: string;
  allowed_actions: string[];
  currency_id?: string;
  available_offers?: { amount: string; percentage: string }[];
  can_open_dispute: boolean;
  can_partial_refund: boolean;
  can_refund: boolean;
  operation?: ClaimActionOperation;
};

function claimActionError(code: string) {
  if (code === "after_sales_claim_action_unknown") return "操作结果尚未确认。请先核验平台状态，勿重复执行。";
  if (code === "after_sales_claim_action_rejected") return "美客多未接受此次操作。请重新读取索赔状态后再决定。";
  if (code === "after_sales_claim_action_conflict") return "退款确认内容已变化，请重新读取并确认。";
  if (code === "after_sales_claim_action_unavailable") return "美客多当前未开放此操作，未执行。";
  if (code === "after_sales_claim_action_restricted") return "当前卖家类型受美客多接口限制，不能通过此接口处理索赔。";
  if (code === "after_sales_claim_action_not_found") return "没有找到待核验的索赔操作。";
  if (code === "store_read_only") return "店铺已开启只读保护，本次未执行。";
      if (code === "store_operations_paused" || code === "store_messages_paused") return "店铺或消息接收已暂停，请在店铺管理重新启用";
  if (code === "after_sales_disabled") return "索赔处理操作尚未启用。";
  if (code === "after_sales_limited") return "平台限流，请稍后再核验。";
  return "索赔操作暂不可用，请检查店铺授权及平台状态。";
}

export function readClaimActionOptions(item: ClaimActionTarget, signal: AbortSignal = AbortSignal.timeout(25000)) {
  return storeRequest<ClaimActionOptions>("/api/v1/stores/after-sales/claim-actions/options", "POST", signal, false,
    JSON.stringify({ store_id: item.store_id, site_id: item.site_id, seller_id: item.seller_id, resource_id: item.resource_id }),
    claimActionError);
}

export type ClaimActionIntent = {
  request_id: string;
  action: ClaimActionOperation["action"];
  percentage?: string;
  amount?: string;
  currency_id?: string;
};

export function submitClaimAction(item: ClaimActionTarget, intent: ClaimActionIntent) {
  return storeRequest<ClaimActionOperation>("/api/v1/stores/after-sales/claim-actions", "POST",
    AbortSignal.timeout(60000), false,
    JSON.stringify({
      store_id: item.store_id, site_id: item.site_id, seller_id: item.seller_id, resource_id: item.resource_id,
      ...intent, confirmed: true,
    }), claimActionError);
}

export type ClaimActionRecovery = {
  request_id: string;
  sealed: boolean;
  operation?: ClaimActionOperation;
};

export function recoverClaimAction(item: ClaimActionTarget, requestID: string) {
  return storeRequest<ClaimActionRecovery>("/api/v1/stores/after-sales/claim-actions/recover", "POST",
    AbortSignal.timeout(35000), false,
    JSON.stringify({ store_id: item.store_id, site_id: item.site_id, seller_id: item.seller_id, resource_id: item.resource_id, request_id: requestID }),
    claimActionError);
}

export function recheckClaimAction(item: ClaimActionTarget) {
  return storeRequest<ClaimActionOperation>("/api/v1/stores/after-sales/claim-actions/recheck", "POST",
    AbortSignal.timeout(35000), false,
    JSON.stringify({ store_id: item.store_id, site_id: item.site_id, seller_id: item.seller_id, resource_id: item.resource_id }),
    claimActionError);
}

export function readClaimThread({ store_id, site_id, seller_id, resource_id }: AfterSalesItem, signal: AbortSignal, draft?: ReplyDraftEvidence) {
  return storeRequest<ClaimThread>("/api/v1/stores/after-sales/claim-messages", "POST", signal, false,
    JSON.stringify({ store_id, site_id, seller_id, resource_id, ...(draft ? { draft } : {}) }),
    code => code === "after_sales_limited" ? "平台限流，请稍后再试" : "无法读取索赔对话，请检查授权及读取开关");
}

export async function openAfterSalesConversation(conversation: AfterSalesConversation, signal: AbortSignal) {
  let requestStarted = false;
  try {
    return await storeRequest<AfterSalesRefreshResult>(
      "/api/v1/stores/after-sales/open", "POST", signal, false, JSON.stringify({
        store_id: conversation.storeId, site_id: conversation.siteId,
        seller_id: conversation.sellerId, pack_id: conversation.packId, confirmed_platform_read: true,
      }), code => explicitOpenFailure(code).error, () => { requestStarted = true; });
  } catch (error) {
    const response = error instanceof StoreRequestError ? error : undefined;
    const failure = explicitOpenFailure(response?.code ?? "", requestStarted);
    throw new StoreRequestError(failure.error, response?.status ?? 0, failure.code, response?.retryAfter ?? null);
  }
}

export async function refreshAfterSalesConversation(
  conversation: AfterSalesConversation, signal: AbortSignal, historyCursor?: string,
): Promise<AfterSalesRefreshResult> {
  return storeRequest<AfterSalesRefreshResult>(
    "/api/v1/stores/after-sales/refresh", "POST", signal, false, JSON.stringify({
      store_id: conversation.storeId, site_id: conversation.siteId,
      seller_id: conversation.sellerId, pack_id: conversation.packId,
      history_cursor: historyCursor,
    }), (code) => {
      if (code === "after_sales_platform_access") return "平台未授权读取该会话";
      if (code === "after_sales_limited") return "平台限流，请稍后再试";
      if (code === "after_sales_cursor_expired") return "历史补齐进度已失效，请重新更新会话";
      if (code === "after_sales_history_changed") return "平台会话有变化，请重新更新后再补历史";
      return "未能从美客多更新会话";
    });
}

export type AfterSalesTranslationLanguage = "zh" | "es" | "pt";
export function translateAfterSalesText(text:string, target:AfterSalesTranslationLanguage,signal:AbortSignal) {
  return storeRequest<{text:string}>("/api/v1/stores/after-sales/translate", "POST", signal, false,
    JSON.stringify({text,target_language:target,confirmed_provider:true}),
    (code, status) => {
      switch (code) {
        case "after_sales_translation_method": return "此接口仅支持用户主动发起翻译。";
        case "after_sales_translation_invalid": return "请确认将本次文字提交给已配置的翻译服务，输入 1–500 字符并选择中文、西语或葡语。";
        case "after_sales_translation_sensitive": return "请先去除订单号、联系方式、链接或凭据等敏感内容，再翻译所需文字。";
        case "after_sales_translation_paragraphs": return "当前翻译服务不支持含空行的文字，请调整后手动重试。";
        case "after_sales_translation_limited": return "本次翻译频率或字符额度已达上限，请稍后手动重试。";
        case "after_sales_translation_busy": return "翻译服务正在处理或冷却，请稍后手动重试。";
        case "after_sales_translation_rebind": return "账号翻译 Key 已失效，请进入账号管理重新绑定。";
        case "after_sales_translation_unconfigured": return "请先在账号管理绑定个人翻译服务。";
        case "after_sales_translation_config_unavailable": return "暂时无法读取当前账号翻译配置，请稍后手动重试。";
        case "after_sales_translation_unavailable": return "翻译暂未成功，原文不变；未发送任何回复。";
        default:
          // Older servers may return human-readable error strings. Never
          // surface arbitrary upstream content or automatically replay a POST.
          if (status === 429) return "翻译服务限流，请稍后手动重试。";
          if (status === 422 || status === 400) return "翻译输入未通过校验，请检查文字、语言及敏感内容。";
          return "翻译未完成，原文与草稿保持不变。请核对翻译服务配置。";
      }
    });
}

export type AfterSalesClaimEvidence = {
  claim_checked_at:string; checked_at:string; reason_id?:string; reason_detail?:string;
  affects_reputation?:"affected"|"not_affected"|"not_applies";
  has_incentive?:boolean; reputation_due_date?:string
};
export type TimedAfterSalesClaimEvidence = AfterSalesClaimEvidence & { expiresMono:number; expiresWall:number };
export function claimEvidenceRemaining(proof:TimedAfterSalesClaimEvidence) {
  return Math.min(proof.expiresMono-performance.now(),proof.expiresWall-Date.now());
}
export async function readAfterSalesClaimEvidence(item:AfterSalesItem,signal:AbortSignal):Promise<TimedAfterSalesClaimEvidence> {
  // Use server-relative TTL, conservatively counting the entire request
  // against it. Client wall-clock offset is not a server timestamp check.
  const startMono=performance.now(),startWall=Date.now();
  const proof=await storeRequest<AfterSalesClaimEvidence & {valid_for_ms:number}>("/api/v1/stores/after-sales/claim-evidence","POST",signal,false,
    JSON.stringify({store_id:item.store_id,site_id:item.site_id,seller_id:item.seller_id,resource_id:item.resource_id}),
    code=>code==="after_sales_limited"?"平台限流，请稍后手动重试":"未能核实平台原因或绩效；保持未知");
  const ttl=proof.valid_for_ms;
  if(!Number.isSafeInteger(ttl)||ttl<=0||ttl>300000||!Number.isFinite(Date.parse(proof.checked_at))) throw Error("索赔核验证据的有效期无法确认，请重新核实。");
  const timed={...proof,expiresMono:startMono+ttl,expiresWall:startWall+ttl};
  if(claimEvidenceRemaining(timed)<=0) throw Error("索赔核验证据已过期，请重新核实。");
  return timed;
}

export function discoverAfterSalesUnread(storeId: string, signal: AbortSignal) {
  return storeRequest<{status: "empty" | "unmatched" | "observed"}>(
    "/api/v1/stores/after-sales/discover-unread", "POST", signal, false,
    JSON.stringify({store_id: storeId}),
    code => code === "after_sales_limited" ? "平台限流，请稍后手动重试" : "无法检查未读索引，请核对店铺授权和消息开关");
}

export function resolveAfterSalesOrder(storeId: string, orderId: string, signal: AbortSignal) {
  return storeRequest<{store_id: string; site_id: string; seller_id: string; pack_id: string}>(
    "/api/v1/stores/after-sales/resolve-order", "POST", signal, false,
    JSON.stringify({store_id: storeId, order_id: orderId}),
    () => "没有唯一已核实的本地订单会话；请核对订单号及店铺");
}

export async function listAfterSales(options: {
  storeId?: string;
  siteId?: string;
  kind?: AfterSalesKind;
  conversation?: { packId: string; sellerId: string };
  status?: string;
  cursor?: string;
  limit?: number;
}, signal: AbortSignal): Promise<AfterSalesPage> {
  const query = new URLSearchParams();
  if (options.storeId) query.set("store_id", options.storeId);
  if (options.siteId) query.set("site_id", options.siteId);
  if (options.kind) query.set("kind", options.kind);
  if (options.conversation) {
    query.set("pack_id", options.conversation.packId);
    query.set("seller_id", options.conversation.sellerId);
  }
  if (options.status) query.set("status", options.status);
  if (options.cursor) query.set("cursor", options.cursor);
  if (options.limit) query.set("limit", String(options.limit));
  return storeRequest<AfterSalesPage>(
    "/api/v1/stores/after-sales?" + query.toString(),
    "GET",
    signal,
  );
}

export function listStores(fresh = false): Promise<StoreConnection[]> {
  const lifetime = authLifetime();
  const session = storeSession(lifetime);
  if (fresh) {
    session.storesRevision++;
    session.storesRead = undefined;
  }
  const revision = session.storesRevision;
  session.storesRead ??= storeRequest<{ items: StoreConnection[] }>(
    "/api/v1/stores", "GET", AbortSignal.any([lifetime, AbortSignal.timeout(8_000)]),
  ).then(({ items }) => {
    if (session.storesRevision !== revision) return listStores();
    for (const previous of session.stores?.items ?? []) {
      const latest = items.find((item) => item.id === previous.id);
      if (!latest || previous.seller_id !== latest.seller_id || previous.marketplaces_status !== latest.marketplaces_status ||
        previous.marketplaces.length !== latest.marketplaces.length ||
        previous.marketplaces.some((market) => !latest.marketplaces.some((next) =>
          next.site_id === market.site_id && next.logistic_type === market.logistic_type &&
          String(next.user_id) === String(market.user_id))) ||
        ((previous.status === "connected" || previous.status === "token_expired") &&
          latest.status !== "connected" && latest.status !== "token_expired")) {
        invalidateListingPages(previous.id, lifetime);
      }
      if (!latest || latest.status === "disconnected") session.unconfirmedChecks.delete(previous.id);
    }
    session.stores = { items, expires: Date.now() + cacheTTL };
    for (const listener of session.storeListeners) listener(items);
    return items;
  }).finally(() => {
    if (session.storesRevision === revision) session.storesRead = undefined;
  });
  return session.storesRead;
}

export async function updateStoreDisplayName(id: string, displayName: string): Promise<string> {
  const lifetime = authLifetime();
  const deadline = AbortSignal.timeout(10_000);
  const result = await storeRequest<{ display_name: string }>(
    "/api/v1/stores/" + encodeURIComponent(id) + "/display-name",
    "PATCH",
    AbortSignal.any([lifetime, deadline]),
    false,
    JSON.stringify({ display_name: displayName }),
    (_code, status) => {
      if (status === 405 || status === 501) return "当前店铺服务暂不支持自定义名称";
      if (status === 404) return "未找到此店铺或无权修改，请刷新店铺列表核实";
      if (status === 400) return "自定义名称不符合要求，请检查是否超过 32 个字符";
      return "未能保存店铺名称（HTTP " + status + "），请刷新店铺列表核实";
    },
  ).catch((error: unknown) => {
    lifetime.throwIfAborted();
    if (deadline.aborted || error instanceof SyntaxError) {
      throw new Error("店铺名称保存结果未能确认，请刷新店铺列表核实");
    }
    throw error;
  });
  lifetime.throwIfAborted();
  if (typeof result?.display_name !== "string") throw new Error("店铺名称保存结果未能确认，请刷新店铺列表核实");
  const session = storeSession(lifetime);
  session.storesRevision++;
  session.storesRead = undefined;
  if (session.stores) {
    const items = session.stores.items.map((item) => item.id === id
      ? { ...item, display_name: result.display_name } : item);
    session.stores = { items, expires: Date.now() + cacheTTL };
    for (const listener of session.storeListeners) listener(items);
  }
  return result.display_name;
}

export const storeOperationFields = {
  operations: "operations_enabled",
  messages: "messages_enabled",
  read_only: "read_only_protection",
  publication: "publication_enabled",
} as const;
export type StoreOperationSetting = keyof typeof storeOperationFields;
export type StoreOperationSettings = Record<(typeof storeOperationFields)[StoreOperationSetting], boolean>;
export function completeStoreOperationSettings(row: Partial<StoreOperationSettings> | undefined): row is StoreOperationSettings {
  return !!row && Object.values(storeOperationFields).every(field => typeof row[field] === "boolean");
}
export async function setStoreOperationPreference(id: string, setting: StoreOperationSetting, enabled: boolean): Promise<StoreOperationSettings> {
  const lifetime = authLifetime();
  const result = await storeRequest<StoreOperationSettings>(
    "/api/v1/account/store-operation-settings", "PUT",
    AbortSignal.any([lifetime, AbortSignal.timeout(10_000)]), false,
    JSON.stringify({store_id:id, setting, enabled}),
    (_code,status) => status===404 ? "店铺不存在或无权限" : "未能确认云端店铺设置，请重新读取。",
  );
  lifetime.throwIfAborted();
  if (!completeStoreOperationSettings(result)) {
    throw new Error("未能确认云端店铺设置，请重新读取。");
  }
  const session=storeSession(lifetime);
  session.storesRevision++;
  session.storesRead=undefined;
  if(session.stores) {
    const items=session.stores.items.map(item=>item.id===id?{...item,...result}:item);
    session.stores={items,expires:Date.now()+cacheTTL};
    for(const listener of session.storeListeners) listener(items);
  }
  return result;
}

export async function startStoreAuthorization() {
  const response = await storeRequest<{ authorization_url: string }>("/api/v1/stores/oauth/start", "POST");
  const url = new URL(response.authorization_url);
  if (url.origin !== "https://global-selling.mercadolibre.com" || url.pathname !== "/authorization") {
    throw new Error("服务器返回的授权地址无效");
  }
  return response.authorization_url;
}

// Explicit C0-only probe. The backend uses the store's owner-scoped encrypted
// OAuth connection and only makes official GET requests (plus token refresh).
// No implicit retry after an uncertain local status write.
// This endpoint uses only an already valid access token and a durable server lease.
export async function ensureStoreOperatingMode(id: string, signal: AbortSignal) {
  const lifetime = authLifetime();
  return storeRequest<{ status: StoreConnection["operation_mode_status"] }>(
    "/api/v1/stores/" + encodeURIComponent(id) + "/operating-mode/ensure",
    "POST", AbortSignal.any([lifetime, signal, AbortSignal.timeout(15_000)]),
  );
}

export async function syncStoreMarketplaces(id: string): Promise<number> {
  const lifetime = authLifetime();
  const result = await storeRequest<{ added: number }>(
    "/api/v1/stores/" + encodeURIComponent(id) + "/marketplaces/sync",
    "POST", AbortSignal.any([lifetime, AbortSignal.timeout(18_000)]), false,
    JSON.stringify({ confirmed: true }), (code, status) => {
      if (code === "marketplace_mapping_mismatch") return "官方站点存在减少、子账号变化或无效映射；未同步，请核实授权。";
      if (code === "marketplace_sync_unknown") return "同步结果待核实，请先刷新店铺列表。";
      if (code === "marketplace_sync_stale") return "当前授权或站点已变化，请刷新店铺列表。";
      if (code === "store_operations_paused") return "店铺已停用，本次未同步。";
      if (status === 429) return "近期已核实站点，请稍后再操作。";
      if (status === 404) return "店铺不存在或无权限。";
      if (status === 403) return "店铺授权已失效，请检查授权。";
      return "同步未能确认，请刷新店铺列表后处理。";
    },
  );
  lifetime.throwIfAborted();
  if (!Number.isSafeInteger(result?.added) || result.added < 0 || result.added > 32) {
    throw new Error("同步结果待核实，请先刷新店铺列表。");
  }
  return result.added;
}

export async function probeStorePublicationMode(id: string): Promise<PublicationEvidence> {
  const lifetime = authLifetime();
  return storeRequest<PublicationEvidence>(
    "/api/v1/stores/" + encodeURIComponent(id) + "/publication-mode/probe",
    "POST", AbortSignal.any([lifetime, AbortSignal.timeout(55_000)]), false, undefined,
    (code, status) => code === "marketplace_additions_pending" ? "官方有新增站点，请先同步站点，再核实刊登模式。"
      : code === "store_operations_paused" ? "店铺已停用，本次未核实。"
      : status === 429 ? "其他核实正在进行，请稍后操作。"
      : status === 404 ? "店铺不存在或无权限。"
      : status === 403 ? "此店铺需要检查授权。"
      : "刊登模式核实失败，请刷新店铺列表后处理。",
  );
}

export function disconnectStore(id: string) {
  return releaseStore(id);
}

export function unbindStore(item: StoreConnection) {
  if (!item.can_unbind || !item.updated_at) throw new Error("请先刷新店铺");
  return releaseStore(item.id, item.updated_at);
}

async function releaseStore(id: string, version?: string) {
  const lifetime = authLifetime();
  const session = storeSession(lifetime);
  const path = "/api/v1/stores/" + encodeURIComponent(id);
  if (version) {
    const result = await storeRequest<{ status: string }>(path + "/unbind", "POST", lifetime, false,
      JSON.stringify({ confirm: true, updated_at: version }));
    if (result.status !== "unbound") throw new Error("请刷新核对店铺状态");
  } else {
    await storeRequest<{ status: string }>(path + "/disconnect", "POST");
  }
  lifetime.throwIfAborted();
  session.storesRevision++;
  session.storesRead = undefined;
  const remaining = session.stores?.items.filter((item) => item.id !== id) ?? [];
  session.stores = { items: remaining, expires: Date.now() + cacheTTL };
  session.unconfirmedChecks.delete(id);
  invalidateListingPages(id, lifetime);
  for (const listener of session.storeListeners) listener(remaining);
}

export function checkStoreConnection(id: string, manual = true) {
  const lifetime = authLifetime();
  const session = storeSession(lifetime);
  const active = session.checks.get(id);
  if (active) return active;

  const read = async () => (await listStores(true)).find((item) => item.id === id);
  const check = (async () => {
    const unconfirmed = session.unconfirmedChecks.has(id);
    if (manual || unconfirmed) {
      const item = await read();
      assertStoreCanRenew(item);
      if (unconfirmed && item.status === "connected" && Date.parse(item.token_expires_at ?? "") > Date.now() + refreshAhead) {
        session.unconfirmedChecks.delete(id);
        return { status: item.status, marketplaces_verified: item.marketplaces_status === "verified" };
      }
    }

    // The server lease guards rotation even when the client stops waiting.
    let confirmedResponse = false;
    let requestError: unknown;
    try {
      await storeRequest<{ status: string }>(
        "/api/v1/stores/" + encodeURIComponent(id) + "/connection-check", "POST",
        AbortSignal.any([lifetime, AbortSignal.timeout(25_000)]),
      );
      confirmedResponse = true;
    } catch (error) {
      lifetime.throwIfAborted();
      requestError = error;
    }
    if (requestError instanceof StoreRequestError && requestError.code==="store_operations_paused") throw requestError;
    session.unconfirmedChecks.add(id);
    const item = await read().catch(() => undefined);
    lifetime.throwIfAborted();
    if (item?.operations_enabled===false) assertStoreCanRenew(item);
    if (item?.status === "connected" &&
        Date.parse(item.token_expires_at ?? "") > Date.now() + (confirmedResponse ? 10_000 : refreshAhead)) {
      session.unconfirmedChecks.delete(id);
      return { status: item.status, marketplaces_verified: item.marketplaces_status === "verified" };
    }
    if (item) assertStoreCanRenew(item);
    if (requestError instanceof StoreRequestError) throw requestError;
    throw new Error("续签结果尚未确认，请检查网络后在店铺管理点击验证连接");
  })().finally(() => session.checks.delete(id));
  session.checks.set(id, check);
  return check;
}

function assertStoreCanRenew(item: StoreConnection | undefined): asserts item is StoreConnection {
  if (item?.operations_enabled===false) throw new StoreRequestError(listingErrorMessage("store_operations_paused"),409,"store_operations_paused");
  if (!item || item.status === "disconnected") throw new Error("店铺已断开或无权访问");
  if (item.status === "reauth_required") throw new Error(listingErrorMessage("listing_reauthorization"));
  if (item.status === "refresh_unknown") throw new Error(listingErrorMessage("listing_refresh_unknown"));
}

export async function ensureStoreConnection(id: string, signal?: AbortSignal) {
  const lifetime = authLifetime();
  const session = storeSession(lifetime);
  signal?.throwIfAborted();
  const item = (session.stores?.items ?? await listStores()).find((store) => store.id === id);
  lifetime.throwIfAborted();
  signal?.throwIfAborted();
  assertStoreCanRenew(item);
  if (!session.unconfirmedChecks.has(id) && item.status === "connected" &&
      Date.parse(item.token_expires_at ?? "") > Date.now() + refreshAhead) return;

  const result = checkStoreConnection(id, false);
  if (!signal) {
    await result;
  } else {
    await new Promise<void>((resolve, reject) => {
      const onAbort = () => reject(signal.reason);
      signal.addEventListener("abort", onAbort, { once: true });
      result.then(() => resolve(), reject).finally(() => signal.removeEventListener("abort", onAbort));
    });
  }
  lifetime.throwIfAborted();
  signal?.throwIfAborted();
}

export function cachedListingPage(path: string) {
  const lifetime = authLifetime();
  if (lifetime.aborted) return undefined;
  const entry = storeSession(lifetime).pages.get(path);
  return entry && entry.expires > Date.now() ? entry.page : undefined;
}

export async function loadListingPage(path: string, signal: AbortSignal, includeTotal=false) {
  const session = storeSession();
  const revision = session.listingRevision;
  const page = await storeRequest<ListingPage>(path+(includeTotal?"&include_total=1":""), "GET", signal, true);
  signal.throwIfAborted();
  const query=new URLSearchParams(path.split("?")[1]).get("q");
  if(query&&page.search_query!==query)throw new Error("服务端未确认搜索条件，请升级后端或重试。");
  if (session.listingRevision === revision) {
    session.pages.delete(path);
    session.pages.set(path, { page, expires: Date.now() + cacheTTL });
    if (session.pages.size > 24) session.pages.delete(session.pages.keys().next().value!);
  }
  return page;
}

export function invalidateListingPages(id: string, lifetime = authLifetime()) {
  if (lifetime.aborted) return;
  const session = storeSession(lifetime);
  session.listingRevision++;
  const prefix = "/api/v1/stores/" + encodeURIComponent(id) + "/";
  for (const path of session.pages.keys()) if (path.startsWith(prefix)) session.pages.delete(path);
}

export function listingAccessDenied(error: unknown) {
  return error instanceof StoreRequestError && (error.status === 403 || error.status === 404);
}

// 202 is a successful enqueue/readback; do not use the product-save helper
// that interprets 202 as unknown. The caller owns request_id across retries.
export const copyBatchEnabled=import.meta.env.VITE_COPY_BATCH_ENABLED==="true";

export type CopyBatchCapabilities={history:boolean;control:boolean;admit:boolean;execute:boolean;store_ids:string[];reason_code?:string};
export type CopyBatchHistory={items:CopyBatchStatus[];next_cursor?:string};
const copyBatchPath="/api/v1/stores/copy-batches";
export function getCopyBatchCapabilities(signal:AbortSignal) {
  return storeRequest<CopyBatchCapabilities>(copyBatchPath+"/capabilities","GET",signal);
}
export function getCopyBatchHistory(signal:AbortSignal,cursor="",requestId="",active=false) {
  const query=new URLSearchParams({limit:"20"});
  if(cursor)query.set("cursor",cursor);
  if(requestId)query.set("request_id",requestId);
  if(active)query.set("active","true");
  return storeRequest<CopyBatchHistory>(copyBatchPath+"?"+query,"GET",signal);
}
export function getCopyBatchDetail(id:string,signal:AbortSignal) {
  return storeRequest<CopyBatchStatus>(copyBatchPath+"/"+encodeURIComponent(id),"GET",signal);
}
export function controlCopyBatch(id:string,action:"pause"|"resume"|"cancel"|"continue",body:{control_version:number}|{request_id:string},signal:AbortSignal) {
  return storeRequest<CopyBatchStatus>(copyBatchPath+"/"+encodeURIComponent(id)+"/"+action,"POST",signal,false,JSON.stringify(body));
}
export class CopyBatchError extends StoreRequestError {
  selection?:CopySource;
}
export async function requestCopyBatch(entry:CopyBatchEntry,signal:AbortSignal,cancel=false):Promise<CopyBatchStatus> {
  if(!copyBatchEnabled||cancel&&!entry.id)throw new Error("批量复制未启用或批次待确认");
  const path="/api/v1/stores/copy-batches"+(entry.id?"/"+encodeURIComponent(entry.id)+(cancel?"/cancel":""):"");
  try {
    return await storeRequest<CopyBatchStatus>(path,entry.id&&!cancel?"GET":"POST",signal,false,
      entry.id?undefined:JSON.stringify({request_id:entry.request_id,selections:entry.selections}),
      (_,status,detail)=>{
        const code=detail?.reason_code;
        const error=new CopyBatchError(code==="copy_batch_api_disabled"?"服务端暂未启用批量复制":
          code==="batch_anchor_unavailable"?"所选店铺授权不可用，请核对店铺和站点":
          code==="invalid_copy_batch"?"批次无效，请重新选择刊登":
          code==="request_id_payload_conflict"?"请求编号与原批次不一致，请先核实":
          "批量复制结果待确认，请恢复原请求",status,code);
        error.selection=detail?.normalized_selection;
        throw error;
      });
  } catch(error) {
    if(cancel&&error instanceof CopyBatchError&&error.status===409)return requestCopyBatch(entry,signal);
    throw error;
  }
}

function copyTaskError(code: string, status: number): string {
  if (code === "product copy disabled") return "商品复制暂未启用";
  if (code === "copy task already terminal") return "复制任务已结束，正在核实最终状态";
  if (status === 409) return "复制请求或来源授权发生冲突，请核对原请求和店铺授权";
  if (status === 404) return "复制任务或来源店铺不存在，或无权访问";
  if (status === 400) return "复制商品选择无效";
  return "复制任务状态未确认，请使用原请求编号核实，不要重复创建";
}

export function startCopyTask(selection: CopyTaskSelection, signal?: AbortSignal) {
  return storeRequest<CopyTaskStatus>(copyTaskPath(), "POST", signal, false,
    JSON.stringify(copyTaskPayload(selection)), copyTaskError);
}

export function getCopyTask(id: string, signal?: AbortSignal) {
  return storeRequest<CopyTaskStatus>(copyTaskPath(id), "GET", signal, false,
    undefined, copyTaskError);
}

export function cancelCopyTask(id: string, signal?: AbortSignal) {
  return storeRequest<CopyTaskStatus>(copyTaskPath(id, true), "POST", signal, false,
    undefined, copyTaskError);
}
