import { authLifetime, getAccessToken } from "./auth";
import { apiBase } from "./collections";
import { ORDER_WRITE_TIMEOUT_MS, OrderRequestError, orderRead, type OrderScope } from "./orders";
import { isUnknownWriteOutcome, unknownWriteOutcomeCode } from "./apiErrors";
import { beginRequestDiagnostic } from "./DevelopmentDiagnostics";

export type OrderPurchase = {
  order_id: string;
  purchase_order_id: string;
  cost_cny: string | null;
  source: "manual" | "extension";
  warehouse_address?: string;
  purchase_tracking_number?: string;
  updated_at: string;
};

export const emptySourcing = { supplier: "", offer_url: "", freight_cny: "", dispatched: false, updated_at: null as string | null };
export type ManualSourcing = typeof emptySourcing;

function cents(value:string) {
  const [whole,fraction=""] = value.split(".");
  return whole + fraction.padEnd(2,"0");
}

export function purchasePath(scope: OrderScope, orderId: string) {
  if (!/^\d{1,30}$/.test(orderId)) throw new Error("美客多订单号不正确");
  return "/api/v1/stores/" + encodeURIComponent(scope.storeId) +
    "/orders/" + encodeURIComponent(orderId) + "/purchase?" +
    new URLSearchParams({ site: scope.site, logistic_type: scope.logistic });
}

export async function loadPurchase(scope: OrderScope, orderId: string, signal?: AbortSignal) {
  return orderRead<{ purchase: OrderPurchase | null; sourcing?: ManualSourcing; hxy_enabled?: boolean; buyer_read_enabled?: boolean; warehouse_addresses?: string[]; tracking_purchase_enabled?:boolean }>(purchasePath(scope, orderId), signal);
}

// Explicit user action only. Do not automatically repeat a POST after ambiguous network failure.
export async function savePurchase(scope: OrderScope, orderId: string, purchaseId: string,
  costCNY: string, updatedAt: string | null, signal: AbortSignal, warehouse = "", tracking = "", sourcing?: ManualSourcing) {
  const pending = !purchaseId && !tracking && !costCNY && !warehouse && !updatedAt && (sourcing?.supplier || sourcing?.offer_url);
  if (sourcing) {
    if (sourcing.offer_url) {
      const match = sourcing.offer_url.match(/^https:\/\/detail\.1688\.com\/offer\/[1-9]\d{0,29}\.html(?=[?#]|$)/);
      if (!match) throw new Error("请填写 1688 商品详情链接（https://detail.1688.com/offer/商品编号.html）");
      sourcing = { ...sourcing, offer_url: match[0] };
    }
    if (sourcing.freight_cny && (!/^(0|[1-9]\d{0,11})(\.\d{1,2})?$/.test(sourcing.freight_cny) ||
        !costCNY || Number(cents(sourcing.freight_cny)) > Number(cents(costCNY)))) {
      throw new Error("国内运费应为非负金额，最多两位小数，且不能超过采购总价");
    }
    if (sourcing.dispatched && !tracking) throw new Error("请填写厂家发货的国内运单号");
  }
  if (!pending && !purchaseId && (!tracking || !costCNY)) throw new Error("请填写国内运单号和人民币采购总价");
  if (purchaseId && !/^\d{8,40}$/.test(purchaseId)) throw new Error("1688 采购订单号应为 8–40 位数字");
  if (costCNY && !/^(0|[1-9]\d{0,11})(\.\d{1,2})?$/.test(costCNY)) {
    throw new Error("采购金额应为非负人民币金额，最多保留两位小数");
  }
  if (warehouse.length > 300 || /[\r\n\0]/.test(warehouse)) {
    throw new Error("货代仓地址最长 300 字，不能包含换行");
  }
  if (tracking && !/^[A-Za-z0-9][A-Za-z0-9_/-]{2,79}$/.test(tracking)) {
    throw new Error("国内采购运单号应为 3–80 位字母、数字、横线或斜线");
  }
  const diagnostic = beginRequestDiagnostic(purchasePath(scope, orderId), "POST");
  const lifetime = authLifetime();
  const timedSignal = AbortSignal.any([signal, AbortSignal.timeout(ORDER_WRITE_TIMEOUT_MS)]);
  lifetime.throwIfAborted();
  let token: string;
  try {
    token = await getAccessToken(false, diagnostic
      ? (cached) => diagnostic("token_preflight", undefined, undefined, cached) : undefined);
  } catch (error) {
    diagnostic?.("failed", undefined, "token_preflight");
    throw error;
  }
  lifetime.throwIfAborted();
  timedSignal.throwIfAborted();
  let response: Response;
  try {
    response = await fetch(apiBase + purchasePath(scope, orderId), {
      method: "POST", cache: "no-store", signal: timedSignal,
      headers: { Authorization: "Bearer " + token, "Content-Type": "application/json" },
      body: JSON.stringify({ purchase_order_id: purchaseId, cost_cny: costCNY,
        warehouse_address: warehouse, purchase_tracking_number: tracking, updated_at: updatedAt, sourcing }),
    });
    diagnostic?.("response_headers", response);
  } catch (error) {
    diagnostic?.("failed", undefined, timedSignal.reason?.name === "TimeoutError" ? "timeout"
      : signal.aborted || lifetime.aborted ? "aborted" : "network");
    if (lifetime.aborted || signal.aborted) throw error;
    if (timedSignal.aborted) throw new Error("采购关联保存超时，结果尚未确认；请重新读取订单，不要盲目重复保存");
    throw new Error("采购关联写入结果未确认，请重新打开订单核对，不要盲目重复操作");
  }
  lifetime.throwIfAborted();
  timedSignal.throwIfAborted();
  const result = await response.json().catch(() => null) as {
    order_id?: string; purchase?: OrderPurchase | null; sourcing?: ManualSourcing; error?: string;
  } | null;
  lifetime.throwIfAborted();
  timedSignal.throwIfAborted();
  if (!response.ok) {
    diagnostic?.("failed", response, result?.error);
    if (isUnknownWriteOutcome(result)) throw new OrderRequestError(unknownWriteOutcomeCode, response.status);
    if (result?.error==="store_operations_paused" || result?.error==="store_read_only") throw new OrderRequestError(result.error,response.status);
    if (result?.error==="tracking_purchase_unavailable") throw new OrderRequestError("tracking_purchase_unavailable",409);
    if (response.status === 409) throw new OrderRequestError("order_purchase_conflict", 409);
    if (response.status === 401) {
      await getAccessToken(true);
      throw new Error("会话已刷新，请检查采购关联是否保存后再操作");
    }
    if (response.status === 404) throw new Error("当前订单已不存在或子卖家映射已变化");
    if (response.status === 400) throw new Error("采购资料格式不正确，请核对单号、链接和金额");
    throw new Error("保存采购信息失败（HTTP " + response.status + "）");
  }
  if (sourcing) {
    const saved = result?.sourcing;
    const receipt = result?.purchase;
    if (!saved || result?.order_id !== orderId || saved.offer_url !== sourcing.offer_url || saved.supplier !== sourcing.supplier ||
        saved.dispatched !== sourcing.dispatched || (saved.freight_cny || sourcing.freight_cny
          ? !saved.freight_cny || !sourcing.freight_cny || cents(saved.freight_cny) !== cents(sourcing.freight_cny) : false) ||
        (pending ? receipt !== null || !saved.updated_at : !receipt || receipt.purchase_tracking_number !== tracking ||
          receipt.warehouse_address !== warehouse || !receipt.updated_at ||
          (costCNY ? !receipt.cost_cny || cents(receipt.cost_cny) !== cents(costCNY) : receipt.cost_cny !== null))) {
      diagnostic?.("failed", response, "invalid_body");
      throw new Error("采购保存结果无法确认，请重新读取订单后核对");
    }
    if (pending) {
      diagnostic?.("response_body", response);
      return null;
    }
  }
  if (!result?.purchase || result.purchase.order_id!==orderId || result.purchase.purchase_order_id!==purchaseId ||
      (!purchaseId && (result.purchase.purchase_tracking_number!==tracking || typeof result.purchase.cost_cny!=="string" || !/^(0|[1-9]\d{0,11})(\.\d{1,2})?$/.test(result.purchase.cost_cny) || cents(result.purchase.cost_cny)!==cents(costCNY)))) {
    diagnostic?.("failed", response, "invalid_body");
    throw new Error("采购保存结果无法确认，请重新读取订单后核对");
  }
  diagnostic?.("response_body", response);
  return result.purchase;
}
