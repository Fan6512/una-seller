import { authLifetime, getAccessToken, rejectSession } from "./auth";
import { isUnknownWriteOutcome, unknownWriteOutcomeMessage } from "./apiErrors";
import { apiBase } from "./collections";

export type ProductPricingTier = {
  min_purchase_cny: string;
  max_purchase_cny: string | null;
  profit_rate_percent: string;
};

export type ProductPricingFX = {
  mode: "auto" | "manual";
  available: boolean;
  rate?: string;
  source?: string;
  accounting_day?: string;
  observation_day?: string;
};

export class ProductPricingConflictError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "ProductPricingConflictError";
  }
}

export type ProductPricingSettings = {
  package_fee_cny: string;
  fx_mode: "auto" | "manual";
  manual_fx_rate?: string;
  tiers: ProductPricingTier[];
  revision: number;
  fx: ProductPricingFX;
};

async function request<T>(method: "GET" | "PUT", body?: unknown, signal?: AbortSignal): Promise<T> {
  const lifetime = authLifetime();
  lifetime.throwIfAborted();
  signal?.throwIfAborted();
  const activeSignal = signal ?? lifetime;
  const token = await getAccessToken();
  lifetime.throwIfAborted();
  const send = (bearer: string) => fetch(apiBase + "/api/v1/account/product-pricing", {
    method,
    headers: {
      Authorization: "Bearer " + bearer,
      ...(method === "PUT" ? { "Content-Type": "application/json" } : {}),
    },
    ...(method === "PUT" ? { body: JSON.stringify(body) } : {}),
    cache: "no-store",
    signal: activeSignal,
  });

  let response = await send(token);
  lifetime.throwIfAborted();
  signal?.throwIfAborted();
  if (response.status === 401) {
    const renewed = await getAccessToken(true);
    lifetime.throwIfAborted();
    if (method !== "GET") {
      throw new Error("登录令牌已更新，请重新读取商品定价设置后再保存。");
    }
    response = await send(renewed);
    if (response.status === 401) {
      rejectSession();
      throw new Error("登录已过期，请重新登录。");
    }
  }
  signal?.throwIfAborted();
  const data = await response.json().catch(() => null) as (T & { error?: string }) | null;
  lifetime.throwIfAborted();
  signal?.throwIfAborted();
  if (!response.ok) {
    if (method === "PUT" && isUnknownWriteOutcome(data)) throw new Error(unknownWriteOutcomeMessage);
    if (response.status === 409) {
      throw new ProductPricingConflictError(data?.error || "商品定价设置已在其他位置更新，请重新读取后再保存。");
    }
    throw new Error(data?.error || "商品定价设置请求失败（HTTP " + response.status + "）");
  }
  if (!data) throw new Error("商品定价设置响应为空");
  return data;
}

export function getProductPricingSettings(signal?: AbortSignal): Promise<ProductPricingSettings> {
  return request<ProductPricingSettings>("GET", undefined, signal);
}

export function saveProductPricingSettings(
  input: Omit<ProductPricingSettings, "fx">,
  signal?: AbortSignal,
): Promise<ProductPricingSettings> {
  return request<ProductPricingSettings>("PUT", input, signal);
}
