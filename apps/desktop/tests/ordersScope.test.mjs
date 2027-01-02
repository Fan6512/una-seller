import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdtemp, rm, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { basename, join } from "node:path";
import test from "node:test";
import { setTimeout as sleep } from "node:timers/promises";
import { createServer } from "vite";

const fixture = String.raw`
import "/tests/fixtures/answerConfirmation.mjs";
import React from "react";
import { flushSync } from "react-dom";
import { createRoot } from "react-dom/client";
import OrdersPage, { dispatchDeadlineLabel, safeOrderStatus } from "/src/OrdersPage.tsx";
import { useOrderSyncRetention } from "/src/orderSyncRetention.ts";
import PublishedListingsPage from "/src/PublishedListingsPage.tsx";
import { StoreSitePreferences, useStoreSitePreferences } from "/src/StoreSitePreferences.tsx";
import StoresPage from "/src/StoresPage.tsx";
import CopyImageWall from "/src/CopyImageWall.tsx";
import DesktopToolbar, { revealToolbarFocus } from "/src/DesktopToolbar.tsx";
import "/src/styles.css";
import "/src/desktopShell.css";
import "/src/motion.css";
import BackgroundTaskIsland from "/src/BackgroundTaskIsland.tsx";
import {createBackgroundTaskStore} from "/src/backgroundTaskStore.ts";
import {toast} from "@yusufceng1z/ding-react";
import ListingSyncMonitor from "/src/ListingSyncMonitor.tsx";
import {OperationFeedbackToaster,renderOperationFeedback} from "/src/OperationFeedbackToaster.tsx";
import { createFeedback } from "/src/operationFeedback.ts";
import { listStores, updateStoreDisplayName } from "/src/stores.ts";
import { savePurchase } from "/src/orderPurchases.ts";
import { saveAccountService, testAccountService, deleteAccountService } from "/src/accountServices.ts";
import { saveProductPricingSettings } from "/src/productPricing.ts";
import { syncOrders } from "/src/orders.ts";
import { OperationFeedbackContext } from "/src/operationFeedbackContext.ts";
import { displayOrderStatus, hasProcurement, orderMoney, orderStatusLabel, orderVariationText,
  shouldApplyOrderRefresh, shouldStopLogisticsBatch, shipmentStatusLabel, orderDate, officialTrackingURL, orderUSD, orderFulfillmentStatus, orderBusinessStatus } from "/src/orders.ts";

const assert = (value, message) => { if (!value) throw new Error(message); };
// Bounded fixture progress only: no browser business state or test verdicts.
const fixtureProgress = {stage:"module-loaded",atMs:Math.round(performance.now()),lastWaitStarted:null};
window.fixtureProgressDiagnostic = () => ({...fixtureProgress});
const stage = name => {
  fixtureProgress.stage=name;
  fixtureProgress.atMs=Math.round(performance.now());
  fixtureProgress.lastWaitStarted=null;
};
const waitFor = async (check, message) => {
  fixtureProgress.lastWaitStarted={message,atMs:Math.round(performance.now())};
  for (let i = 0; i < 100; i++) {
    if (check()) return;
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
  throw new Error(message);
};
const markets = [
  { user_id: 1, site_id: "MLB", logistic_type: "remote" },
  { user_id: 2, site_id: "MLB", logistic_type: "fulfillment" },
  { user_id: 3, site_id: "MLA", logistic_type: "remote" },
  { user_id: 4, site_id: "MLM", logistic_type: "remote" },
];
const stores = ["one", "two"].map((id) => ({
  id, nickname: id, status: id === "one" ? "token_expired" : "connected",
  marketplaces_status: "verified", marketplaces: markets, operations_enabled: true, messages_enabled: true, read_only_protection:false, publication_enabled:true,
}));
const deferred = [];
let catalogPaginationFixture=false;
const catalogPages=[];
let catalogInitPosts=0;
let catalogChildState="completed";
let catalogParentState="completed";
let catalogScopesChanged=false;
let catalogCountFailure=false;
let catalogOverrideTotal=null;
let catalogFallbackFailure=false;
const listingSearchRequests=[];
const pendingListingSearches=[];
let catalogChildProcessed=1;
const lifecycleDescriptionRequests = [];
const purchaseRequests = [];
const purchaseFilters = [];
const searchRequests = [];
const imageRequests = [];
let exerciseImages = false;
let distinctImageItems = false;
let pauseOrderRefresh = false;
const pausedRefreshes = [];
const pausedRefreshSignals = [];
let pauseListRead = false;
const pausedLists = [];
const statusReads = [];
const order = { order_id: "102", status: "paid", order_items: [
    { item_id: "MLB101", title: "Original title without translation", variation_id: "123", original_image_url:"https://http2.mlstatic.com/fixture-original.jpg",original_image_size:"120x90", variation_attributes: [{name:"Color",value_name:"Red"}], quantity: 1, unit_price: "12", currency_id: "USD" },
  ], total_amount: "67.23", currency_id: "USD", sales_amount_usd: "12.00",
  shipment_id: "87123456" };
let slaFetchCount = 0;
let billingFetches = 0;
let billingCacheReads = 0;
let expectedProfitReads = 0;
let actualProfitReads = 0;
let savedBilling = null;
let billingRateLimited = false;
let shipmentFetchCount = 0;
let dueShipmentIDs = [];
let dueHasMore = false;
let dueReads = 0;
let shipmentRateLimited = false;
let refreshPaid = false;
let shipmentDetailsCount = 0;
let cachedShipmentDetails;
const pendingShipmentDetails = [];
const shipmentDetails = {
  shipment_id: order.shipment_id, status: "delivered", tracking_number: "OFFICIAL-TRACK-102",
  checked_at: "2026-11-24T04:00:00Z", first_mile_carrier: "Fixture first mile",
  shipped_at: "2026-11-21T04:00:00Z", delivered_at: "2026-11-24T03:30:00Z",
  details: { checked_at: "2026-11-24T04:00:00Z", carrier_name: "Fixture official carrier", tracking_url: "https://www.jtexpress.com.br/track/102",
    history: [{ status: "shipped", date: "2026-11-21T04:00:00Z" },
      { status: "delivered", date: "2026-11-24T03:30:00Z" }] },
};
for (const [status, substatus, label] of [
  ["ready_to_ship", "printed", "待发货"], ["shipped", "", "已发货"], ["shipped", "in_transit", "运输中"],
  ["shipped", "out_for_delivery", "派送中"], ["delivered", "", "已签收"],
  ["cancelled", "", "物流已取消"], ["unknown_new", "", "未知状态"],
]) assert(shipmentStatusLabel({ status, substatus }) === label, "wrong official shipment label: " + status);
let cloudSiteReads = 0;
let cloudHiddenSites = [];
let cloudSiteUnavailable = false;
const cloudSiteWrites = [];
const operationWrites = [];
const performanceReads = [];
const importRequests = [];
let holdSiteWrite = false;
let denySiteWrite = false;
let pendingSiteFailure;
window.fetch = (path, options) => {
  const { pathname, searchParams } = new URL(path, location.href);
  if (pathname === "/api/v1/account/store-site-visibility" && options?.method === "GET") {
    cloudSiteReads++;
    return Promise.resolve(cloudSiteUnavailable ? Response.json({}, { status: 503 }) : Response.json({ items: cloudHiddenSites }));
  }
  if (pathname === "/api/v1/account/store-site-visibility" && options?.method === "PUT") {
    const body = JSON.parse(options.body);
    cloudSiteWrites.push(body);
    if (denySiteWrite) return Promise.resolve(Response.json({}, { status: 401 }));
    if (holdSiteWrite) return new Promise((_, reject) => { pendingSiteFailure = reject; });
    return Promise.resolve(Response.json({ visible: body.visible }));
  }
  if (pathname === "/api/v1/account/store-operation-settings" && options?.method === "PUT") {
    const body=JSON.parse(options.body);operationWrites.push(body);
    const item=stores.find(s=>s.id===body.store_id);
    if(!item)return Promise.resolve(Response.json({}, {status:404}));
    if(body.setting==="operations")item.operations_enabled=body.enabled;
    if(body.setting==="messages")item.messages_enabled=body.enabled;
    if(body.setting==="read_only")item.read_only_protection=body.enabled;
    if(body.setting==="publication")item.publication_enabled=body.enabled;
    return Promise.resolve(Response.json({operations_enabled:item.operations_enabled,messages_enabled:item.messages_enabled,read_only_protection:item.read_only_protection,publication_enabled:item.publication_enabled}));
  }
  if (pathname.endsWith("/performance")) {
    performanceReads.push({pathname, method:options.method});
    return Promise.resolve(Response.json({items:[{site_id:"MLB",logistic_type:"remote",reputation:null,capacity:{quota:0,used:3,remaining:null}}],reputation_checked_at:null,capacity_checked_at:"2026-12-23T09:30:00Z"}));
  }
  if (pathname === "/api/v1/stores") return Promise.resolve(Response.json({ items: stores }));
  if (pathname.endsWith("/display-name") && options.method === "PATCH") {
    const item=stores.find(s=>pathname==="/api/v1/stores/"+s.id+"/display-name");
    if (!item) return Promise.resolve(Response.json({}, {status:404}));
    item.display_name=JSON.parse(options.body).display_name;
    return Promise.resolve(Response.json({display_name:item.display_name}));
  }
  if (pathname.endsWith("/published-listings/MLB123/import-draft")) {
    importRequests.push({pathname,method:options.method,body:JSON.parse(options.body)});
    return Promise.resolve(importRequests.length===1
      ? Response.json({error:"listing_import_unavailable"}, {status:503})
      : importRequests.length===2 ? Response.json({error:"listing_import_unverified",code:"listing_import_unverified"}, {status:403})
      : Response.json({product_id:"imported-draft",created:false}));
  }
  if (pathname.endsWith("/published-listings/MLB123/description")) {
    lifecycleDescriptionRequests.push({pathname, method:options.method, site:searchParams.get("site"), logistic:searchParams.get("logistic_type")});
    return Promise.resolve(lifecycleDescriptionRequests.length===1 ? Response.json({error:"listing_platform_unavailable"},{status:503}) : Response.json({description:"Fixture description"}));
  }
  if (pathname.endsWith("/published-listings/sync")) {
    if(catalogPaginationFixture&&searchParams.get("site")) {
      if(options.method==="POST")catalogInitPosts++;
      if(catalogChildState==="idle")return Promise.resolve(Response.json({},{status:404}));
      return Promise.resolve(Response.json({id:"running-child",state:catalogChildState,total:2,discovered:2,scan_complete:true,
        processed:catalogChildProcessed,saved:catalogChildProcessed,partial:catalogChildState==="completed"?1:0,skipped:0,error_code:catalogChildState==="failed"?"listing_platform_unavailable":"",updated_at:"2026-12-24T00:00:00Z"}));
    }
    if(catalogPaginationFixture&&!searchParams.get("site")) {
      if(options.method==="POST"){assert(searchParams.get("resume")==="1","remap requested a full restart");catalogInitPosts++;catalogScopesChanged=false;}
      if(catalogParentState==="idle")return Promise.resolve(Response.json({},{status:404}));
      const active=catalogParentState==="running",failed=catalogParentState==="failed",review=catalogParentState==="needs_review";
      return Promise.resolve(Response.json({id:"completed-run",state:catalogParentState,scopes_changed:catalogScopesChanged,total_scopes:1,completed_scopes:active||failed||review?0:1,active_scopes:active?1:0,
        needs_review_scopes:review?1:0,failed_scopes:failed?1:0,total:2,discovered:2,processed:active?1:2,saved:active?1:2,partial:1,skipped:0,
        items:[{id:"completed-child",state:catalogParentState,site_id:"MLB",logistic_type:"remote",total:2,discovered:2,scan_complete:true,processed:active?1:2,saved:active?1:2,partial:1,skipped:0,error_code:failed?"listing_platform_unavailable":""}]}));
    }
    return Promise.resolve(Response.json({}, {status: 404}));
  }
  if (pathname.endsWith("/published-listings")) {
    const offset=Number(searchParams.get("offset")??0);
    const q=searchParams.get("q");
    if(q){
      listingSearchRequests.push({q,offset,site:searchParams.get("site"),logistic:searchParams.get("logistic_type"),count:searchParams.get("include_total")==="1"});
      if(q==="legacy-search")return Promise.resolve(Response.json({items:[{id:"MLBFAKE",title:"Must not show",status:"active"}],has_more:false,total:1}));
      if(q==="slow-search"||q==="slow-scope")return new Promise(resolve=>pendingListingSearches.push({q,resolve,signal:options.signal}));
      const results=q==="no-match"?[]:q==="MLB999"?[{id:"MLB999",title:"Cached remote item",status:"active"}]:q==="sku:MLB999"?[{id:"MLB998",title:"Same code SKU",status:"active"}]:Array.from({length:21},(_,i)=>({id:"MLB"+(1000+i),title:"Fixture SKU "+i,status:"active"}));
      return Promise.resolve(Response.json({items:results.slice(offset,offset+20),search_query:q,search_kind:q==="MLB999"?"id":q.startsWith("sku:")?"sku":"all",has_more:offset+20<results.length,synced_at:null,...(searchParams.get("include_total")==="1"?{total:results.length}:{})}));
    }
    if(catalogPaginationFixture)catalogPages.push({offset,count:searchParams.get("include_total")==="1",state:catalogChildState,scope:searchParams.get("logistic_type")});
    if(catalogPaginationFixture&&((catalogCountFailure&&searchParams.get("include_total")==="1")||(catalogFallbackFailure&&offset===0&&searchParams.get("include_total")!=="1")))
      return Promise.resolve(Response.json({error:"fixture count unavailable"},{status:503}));
    return Promise.resolve(Response.json({
    items: [{id: "MLB123", title: "Fixture listing", status: "active", sub_status: ["warning"], price: 12, currency_id: "USD", available_quantity: 10}],
    has_more: catalogPaginationFixture&&offset===0, synced_at: null,
    ...(catalogPaginationFixture&&searchParams.get("include_total")==="1"?{total:catalogOverrideTotal??(catalogChildState==="failed"?22:21)}:{})
  }));}
  if (decodeURIComponent(pathname).endsWith("/image-refresh")) {
    if (exerciseImages) return new Promise(resolve => imageRequests.push({ resolve, path, signal: options.signal }));
    return Promise.resolve(Response.json({ error: "order_image_unavailable" }, { status: 404 }));
  }
  if (pathname.endsWith("/orders/200002/shipment")) {
    assert(searchParams.get("details") === "1", "selected order must request detail mode");
    return new Promise((resolve) => pendingShipmentDetails.push({ resolve, path, signal: options.signal }));
  }
  if (pathname.endsWith("/orders/shipment-refresh-candidates")) {
    dueReads++;
    return Promise.resolve(Response.json({order_ids:dueShipmentIDs,has_more:dueHasMore}));
  }
  if (pathname.endsWith("/orders/102/shipment")) {
    shipmentFetchCount++;
    if(shipmentRateLimited)return Promise.resolve(Response.json({error:"order_rate_limited"},{status:429}));
    if (searchParams.get("details") === "1") {
      shipmentDetailsCount++;
      cachedShipmentDetails = shipmentDetails;
      order.shipment = { ...shipmentDetails, details: undefined };
      return Promise.resolve(Response.json({ ...order, shipment: shipmentDetails }));
    }
    order.shipment = { shipment_id: order.shipment_id, status: "shipped", substatus: "in_transit",
      tracking_number: "OFFICIAL-TRACK-102", checked_at: new Date().toISOString() };
    return Promise.resolve(Response.json(order));
  }
  if (pathname === "/api/v1/stores/order-title-translations") {
    const refs = JSON.parse(options.body);
    assert(refs.every(ref => Object.keys(ref).sort().join(",") === "logistic_type,order_id,site_id,store_id"),
      "translation must send scoped IDs only");
    return Promise.resolve(Response.json(refs.some(ref => ref.order_id === "200002") ? { "Lemon massage tool": "柠檬按摩工具" } : {}));
  }
  if (pathname.endsWith("/expected-profit")) {
    expectedProfitReads++;
    assert(options.method === "GET", "opening order details must not write expected profit");
    return Promise.resolve(Response.json({
      day: "2026-11-24", revision: "0".repeat(64), can_confirm: true,
      has_confirmation: false, reason: "billing_review", collection_reason: "rate_limited", net_usd: null,
      purchase_cny: null, packing_cost_cny: null, fx: null, profit: null,
    }));
  }
  if (pathname.endsWith("/order-profit")) {
    actualProfitReads++;
    assert(options.method === "GET", "legacy order profit route must remain read-only if called");
    return Promise.resolve(Response.json({
      day: "2026-11-24", revision: "0".repeat(64), can_edit: false,
      has_confirmation: false, reason: "order_or_scope_unavailable",
      net_usd: null, purchase_cny: null, packing_cost_cny: null, fx: null, profit: null,
    }));
  }
  if (pathname.endsWith("/orders/102/sla")) {
    slaFetchCount++;
    order.dispatch_deadline = new Date(Date.now() + 3 * 86_400_000).toISOString();
    order.dispatch_sla_status = "on_time";
    order.dispatch_checked_at = new Date().toISOString();
    return Promise.resolve(Response.json(order));
  }
  if (pathname.endsWith("/billing-cache")) {
    assert(options.method === "GET", "billing cache must be read-only");
    const id = pathname.split("/").at(-2);
    if (id === "102" && searchParams.get("site") === "MLB" && searchParams.get("logistic_type") === "remote") {
      billingCacheReads++;
      if (savedBilling) return Promise.resolve(Response.json(savedBilling));
    }
    return Promise.resolve(Response.json({ net_income_usd: null, items: [{ order_id: id, available: false,
      reconciliation: "not_cached", payments: [], taxes: [], charges: [] }] }));
  }
  if (pathname.endsWith("/orders/billing-preview")) {
    billingFetches++;
    const q = new URL(path, location.href).searchParams;
    assert(q.get("site") === "MLB" && q.get("logistic_type") === "remote", "billing used the wrong scope");
    assert(JSON.parse(options.body).order_ids.join(",") === "102", "billing requested the wrong order");
    if (billingRateLimited) return Promise.resolve(Response.json({ error: "order_rate_limited" }, { status: 429, headers:{"Retry-After":"120"} }));
    savedBilling = { net_income_usd: null, items: [{ order_id: "102", available: true, checked_at: "2026-11-24T04:00:00Z",
      payments: [{ status: "approved", money_release_status: "pending" }], taxes: [],
      charges: [
        { detail_id: "91", type: "CHARGE", subtype: "CCSI", amount: "11.10", currency: "USD", shipment_id: "80001" },
        { detail_id: "94", type: "CHARGE", subtype: "CCSI", amount: "2.45", currency: "USD", shipment_id: "80002" },
        { detail_id: "92", type: "BONUS", subtype: "CCSI", amount: "-1.12", currency: "USD", reversal_of: "91" },
        { detail_id: "93", type: "CHARGE", subtype: "LOCAL_ONLY", amount: "1.25", currency: "BRL" },
        { detail_id: "95", type: "CHARGE", amount: "0.40", currency: "USD" },
      ],
      shipping: { buyer_cost_usd: "7.72", seller_charge_usd: "11.10", seller_net_cost_usd: "3.38",
        seller_charge_detail_id: "91" },
      charge_groups: [
        { type: "CHARGE", subtype: "CCSI", currency: "USD", original_total: "13.55" },
        { type: "CHARGE", subtype: "LOCAL_ONLY", currency: "BRL", original_total: "1.25" },
        { type: "BONUS", subtype: "CCSI", currency: "USD", original_total: "-1.12" },
        { type: "CHARGE", currency: "USD", original_total: "0.40" },
      ],
    }] };
    return Promise.resolve(Response.json(savedBilling));
  }
  if (pathname.endsWith("/orders/102/refresh")) {
    if (pauseOrderRefresh) return new Promise(resolve => { pausedRefreshSignals.push(options.signal); pausedRefreshes.push(resolve); });
    order.status = refreshPaid ? "paid" : "partially_refunded";
    return Promise.resolve(Response.json(order));
  }
  if (pathname.endsWith("/orders/search")) {
    const uri = new URL(path, location.href);
    const q = uri.searchParams.get("q") ?? "";
    const storeFilter = pathname.split("/")[4];
    const site = uri.searchParams.get("site") ?? "";
    const purchaseFilter = uri.searchParams.get("purchase") ?? "";
    searchRequests.push({ q, storeFilter, site, uri });
    const lemon = { ...order, order_id: "200002", store_id: "one", site_id: "MLM", logistic_type: "remote",
      purchase_order_id: "", order_items: [{ item_id: "MLM100", title: "Lemon massage tool",
        quantity: 1, unit_price: "12", currency_id: "USD" }] };
    const another = { ...lemon, store_id: "two", site_id: "MLB",
      order_items: [{ ...lemon.order_items[0], item_id: "MLB200" }] };
    const rows = q === "200002" || q.toLowerCase() === "lemon"
      ? storeFilter === "all" ? [lemon, another] : [lemon]
      : site === "*" ? [{ ...lemon, order_id: "10001", site_id: "MLB" }, lemon] : [lemon];
    return Promise.resolve(Response.json({ items: rows, has_more: false, purchase_filter: purchaseFilter,
      query: q, site_filter: site, store_filter: storeFilter }));
  }
  if (pathname.endsWith("/orders")) {
    const filter = new URL(path, location.href).searchParams.get("purchase") ?? "";
    purchaseFilters.push(filter);
    const status = searchParams.get("status") ?? "";
    statusReads.push(status);
    const linked = { ...order, order_id: "103", shipment_id: "", expected_margin_percent: "-12.5",
      purchase_order_id: "12345678", purchase_cost_cny: "16",
      ...(distinctImageItems ? { order_items: [{ ...order.order_items[0], item_id: "MLB702" }] } : {}) };
    const rows = (filter === "linked" ? [linked] : filter === "unlinked" ? [order] : [order, linked])
      .filter(row => !status || (status.startsWith("fulfillment_") ?
        "fulfillment_" + orderFulfillmentStatus(row) === status : status.startsWith("business_") ? "business_" + orderBusinessStatus(row) === status : row.status === status));
    if (pauseListRead) return new Promise(resolve => pausedLists.push({resolve, signal:options.signal, rows}));
    return Promise.resolve(Response.json({ items: rows, has_more: false, purchase_filter: filter }));
  }
   if (pathname.endsWith("/sync-state")) return Promise.resolve(Response.json({ next_offset: 0, can_reset: false }));
  if (pathname.endsWith("/orders/102")) return Promise.resolve(Response.json({ ...order, shipment: cachedShipmentDetails ?? order.shipment }));
  if (pathname.endsWith("/orders/200002")) return Promise.resolve(Response.json({
    ...order, order_id: "200002", order_items: [
      { item_id: "MLM100", title: "Lemon massage tool", quantity: 1, unit_price: "12", currency_id: "USD" },
    ],
  }));
  if (pathname.endsWith("/orders/103")) return Promise.resolve(Response.json({
    ...order, order_id: "103", purchase_order_id: "12345678", purchase_cost_cny: "16",
  }));
  if (pathname.endsWith("/purchase")) {
    return new Promise((resolve) => purchaseRequests.push({ resolve, path, ...options }));
  }
  if (pathname.endsWith("/sync")) {
    // Simulate a response already on its way when the scope is switched.
    return new Promise((resolve) => deferred.push({ resolve, signal: options.signal }));
  }
  throw new Error("unexpected request " + path);
};
const select = (name, value) => {
  const field = document.querySelector('select[aria-label="' + name + '"]');
  // The legacy delayed-response cases deliberately dispatch outside an open
  // native modal; the browser correctly keeps real focus inside that modal.
  const modalOpen = Boolean(document.querySelector("dialog[open]"));
  if (!modalOpen) field.focus();
  field.value = value;
  flushSync(() => field.dispatchEvent(new Event("change", { bubbles: true })));
  assert(document.querySelector('select[aria-label="' + name + '"]') === field, "scope control remounted: " + name);
  if (!modalOpen && !document.querySelector("dialog[open] .una-confirm-actions")) assert(document.activeElement === field, "scope focus lost: " + name);
};
const button = () => [...document.querySelectorAll("button")].find((item) => item.textContent === "同步订单");
const refreshStoreStatus = () => [...document.querySelectorAll("button")]
  .find((item) => item.textContent === "刷新店铺状态");
const purchaseButton = (text) => [...document.querySelectorAll(".orders-purchase-actions button")]
  .find((item) => item.textContent === text);
const takePurchase = async (method) => {
  await waitFor(() => purchaseRequests.length > 0, "purchase request missing");
  const request = purchaseRequests.shift();
  assert(request.method === method, "unexpected purchase method");
  return request;
};
const openPurchase = async () => {
  await waitFor(() => document.querySelector(".orders-id"), "order unavailable");
  flushSync(() => document.querySelector(".orders-row-purchase").click());
  await waitFor(() => document.querySelector("dialog.orders-purchase-modal")?.open,
    "purchase action did not open its own compact dialog");
  assert(!document.querySelector("dialog.orders-modal:not(.orders-purchase-modal)")?.open,
    "purchase and order-details must not share a dialog");
  return takePurchase("GET");
};
const review = { order_id: "102", review_id: "fixture", offset: 3, reason: "invalid_detail" };
const progress = { saved: 7, processed: 1, next_offset: 3, has_more: true };
const reviewResponse = () => Response.json({ ...progress, review, error: "order_needs_review" }, { status: 409 });
const start = async () => {
  await waitFor(() => button() && !button().disabled, "sync button unavailable");
  flushSync(() => button().click());
  await waitFor(() => deferred.length > 0, "sync did not start");
  return deferred.shift();
};
let active = 0;
try {
  if(location.pathname==="/orders-scope-fixture"){
  stage("request-contracts");
  // Exercise the actual request entry points: one dispatch per explicit action,
  // precise UNKNOWN response, no broad status-code reinterpretation.
  const originalRequest=window.fetch;
  try {
    const scope={storeId:"two",site:"MLB",logistic:"remote"};
    const signal=new AbortController().signal;
    const config={provider:"fixture",api_key:"fixture"};
    const receipt={order_id:"102",purchase_order_id:"",purchase_tracking_number:"SF123",cost_cny:"39"};
    window.fetch=async()=>Response.json({purchase:receipt});
    const manual=()=>savePurchase(scope,"102","","39.00",null,signal,"","SF123");
    assert((await manual()).cost_cny==="39","normalized CNY amount rejected");
    receipt.cost_cny="39.01";
    let mismatch;
    try{await manual();}catch(error){mismatch=error;}
    assert(mismatch?.message.includes("无法确认"),"wrong CNY receipt accepted");
    const actions=[
      ()=>savePurchase(scope,"102","12345678","1",null,signal),
      ()=>saveAccountService("ai",config,signal),
      ()=>testAccountService("ai",signal),
      ()=>deleteAccountService("ai",signal),
      ()=>saveProductPricingSettings({},signal),
      ()=>syncOrders(scope,signal),
    ];
    let count=0,status=503;
    let reply={code:"OPERATION_OUTCOME_UNKNOWN",error:"fixture misleading failure"};
    window.fetch=async()=>{count++;return Response.json(reply,{status});};
    for(const action of actions){
      const before=count;
      let failure;
      try {await action();} catch(error){failure=error;}
      assert(failure && /待核实.*勿重复提交/.test(failure.message),"unknown outcome misclassified");
      assert(count===before+1,"unknown outcome replayed request");
    }
    reply={error:"ordinary unavailable"};
    let ordinary;
    try{await testAccountService("ai",signal);}catch(error){ordinary=error;}
    assert(ordinary?.message==="云端密钥功能尚未启用或暂不可用","ordinary 503 changed");
    for(const [code,body,pattern] of [
      [401,{},/登录令牌已更新/],
      [422,{error:"fixture invalid"},/fixture invalid/],
      [429,{},/请求过于频繁/],
    ]){
      status=code;reply=body;
      const before=count;
      let failure;
      try{await testAccountService("ai",signal);}catch(error){failure=error;}
      assert(pattern.test(failure?.message),"ordinary service error changed: "+code);
      assert(count===before+1,"ordinary service write replayed: "+code);
    }
  } finally {window.fetch=originalRequest;}
  let feedbackView;
  const feedback = createFeedback(view => { feedbackView = view; });
  const root = createRoot(document.querySelector("main"));
  const taskStore=createBackgroundTaskStore();
  const backgroundSample={id:"r",title:"Long shop name ".repeat(10),description:"发现 100/100 · 处理 24/100",progress:.62,status:"running",
    scopes:[{id:"s",label:"MLB",description:"处理 24/100",status:"运行中",progress:.62}]};
  let listingNav=0, storeSettingsNav=0;
  let openedDraft="";
  const openStoreSettings=()=>{storeSettingsNav++;};
  const storeSettingsButton=()=>[...document.querySelectorAll("button")].find(b=>b.textContent==="前往店铺管理"&&!b.closest("[hidden]"));
  function Shell({ page = "orders", visible = true }) {
    const retained = useOrderSyncRetention(() => { active++; return () => active--; });
    return React.createElement("div", {className: "app-shell desktop-shell", "data-sidebar-collapsed": true, "data-window-narrow": true},
      React.createElement("aside", {className: "desktop-sidebar"}),
      React.createElement("div", {className: "desktop-content"},
        React.createElement(DesktopToolbar, {pageLabel: visible ? page : "设置",
          task: React.createElement(BackgroundTaskIsland,{store:taskStore,onOpenListings(){listingNav++;}})},
          React.createElement("div", {className: "main-content", onFocusCapture: revealToolbarFocus},
            (page === "orders" || retained.active) && React.createElement("div", {hidden: !visible || page !== "orders"},
              React.createElement(OrdersPage, {visible:visible && page === "orders", onOpenStoreSettings:openStoreSettings, installingUpdate: false, beginSync:retained.begin})),
            React.createElement("div", {hidden: !visible}, page === "orders" ? null
              : page === "stores" ? React.createElement(StoresPage)
                : React.createElement(PublishedListingsPage, {visible, onOpenStoreSettings:openStoreSettings, onOpenOwnProduct:(id,guard)=>{if(guard())openedDraft=id;}, installingUpdate: false, beginSync() { return () => {}; }})),
            React.createElement("div", {id: "toolbar-scroll-fixture", style: {paddingTop: 200}},
              React.createElement("button", {id: "toolbar-focus-target"}, "Focus target"),
              React.createElement("div", {style: {height: 900}}))))));
  }
  let siteSession = 0;
  let sitePrefs;
  function SiteProbe() {
    sitePrefs = useStoreSitePreferences();
    return null;
  }
  const renderShell = (page, visible, task = false) => flushSync(() => {
    taskStore.publish(task?[backgroundSample]:[]);
    root.render(React.createElement(OperationFeedbackContext.Provider, {value: feedback},
      React.createElement(StoreSitePreferences, {key: siteSession}, React.createElement(SiteProbe), React.createElement(Shell, {page, visible}))));
  });
  document.documentElement.classList.add("una-desktop-toolbar-document");
  renderShell("orders", true);
  await waitFor(() => document.querySelector(".desktop-toolbar-scope select[aria-label='订单店铺']"), "real portal missing");
  assert(document.querySelectorAll("select[aria-label='订单店铺']").length === 1 &&
    !document.querySelector(".orders-filters select"), "duplicate order filters");
  await waitFor(()=>document.querySelector('select[aria-label="订单店铺"]')?.value==="all"&&document.querySelector('select[aria-label="站点和物流模式"]')?.value==="all", "new login must default all/all");
  assert(!document.querySelector(".orders-page .page-heading"),"duplicate order heading stayed visible");
  assert(document.querySelector(".orders-search-toolbar .orders-heading-actions"),"actions not colocated with search");
  {
    const toolbar=document.querySelector(".orders-search-toolbar"),search=toolbar.querySelector(".orders-filter-search"),actions=toolbar.querySelector(".orders-heading-actions");
    const bounds=toolbar.getBoundingClientRect(),searchBounds=search.getBoundingClientRect(),actionBounds=actions.getBoundingClientRect();
    assert(actionBounds.left>=searchBounds.right&&Math.abs(actionBounds.right-bounds.right)<20,"search row actions are not right-aligned");
  }
  select("订单店铺","one");
  select("站点和物流模式","MLB|remote");
  const filter = (label) => [...document.querySelectorAll(".orders-procurement-toolbar button")]
    .find((item) => item.textContent === label);
  await waitFor(() => filter("待关联"), "purchase filter unavailable");
  await waitFor(() => document.querySelector(".orders-product-title")?.title?.includes("Color:Red"), "original title missing official variation");
  const margins = () => [...document.querySelectorAll(".orders-money-cell .orders-margin")];
  assert(margins()[0]?.textContent.includes("待核算") && margins()[1]?.textContent.includes("-12.5%") &&
    margins()[1].dataset.loss === "true" && expectedProfitReads === 0, "margin must be scoped to each row without detail requests");
  assert(getComputedStyle(document.querySelector(".orders-product-title")).cursor === "default", "title retained help/question cursor");
  stage("original-image-copy");
  // Exercise the actual menu and PNG transformation without external traffic.
  const clipboardDescriptor=Object.getOwnPropertyDescriptor(navigator,"clipboard");
  const nativeImage=window.Image;
  const originalURL="https://http2.mlstatic.com/fixture-original.jpg";
  let dimensions=[120,90],copiedSizes=[],copiedText=[];
  const imageSource=Object.getOwnPropertyDescriptor(HTMLImageElement.prototype,"src");
  const nativeToBlob=HTMLCanvasElement.prototype.toBlob;
  const copyTrace=[];
  // Stage evidence only. The original 100×10ms wait, browser image loader,
  // encoder, ClipboardItem promise and bitmap decode remain unchanged.
  const trace=(stage,detail="")=>{
    copyTrace.push({stage,detail,atMs:Math.round(performance.now())});
    if(copyTrace.length>60)copyTrace.shift();
  };
  const copyDiagnostic=()=>({
    events:copyTrace.slice(),copiedSizes:copiedSizes.slice(),copiedLinks:copiedText.length,
    menu:!!document.querySelector(".orders-image-menu"),
    manual:!!document.querySelector('input[aria-label="手动复制原图链接"]'),
    notice:document.querySelector(".orders-notice")?.textContent?.slice(0,300)??"",
  });
  let finalCopyDiagnostic;
  window.fixtureOriginalCopyDiagnostic=()=>finalCopyDiagnostic??copyDiagnostic();
  HTMLCanvasElement.prototype.toBlob=function(callback,...args){
    trace("canvas.toBlob:start",this.width+"x"+this.height);
    return nativeToBlob.call(this,function(blob){
      trace("canvas.toBlob:callback",blob?String(blob.size)+" bytes":"null");
      try{return callback.call(this,blob);}
      finally{trace("canvas.toBlob:callback-complete");}
    },...args);
  };
  window.Image=function(){
    const image=new nativeImage();
    Object.defineProperty(image,"src",{set(value){
      if(!value){trace("image.src:cleared");imageSource.set.call(image,"");return;}
      trace("image.src:set");
      assert(value===originalURL,"original-copy requested a thumbnail or unverified URL");
      const load=image.onload,error=image.onerror;
      if(load)image.onload=function(event){
        trace("image.onload:start",this.naturalWidth+"x"+this.naturalHeight);
        try{return load.call(this,event);}
        finally{trace("image.onload:complete");}
      };
      if(error)image.onerror=function(event){
        trace("image.onerror");
        return error.call(this,event);
      };
      const frame=document.createElement("canvas");frame.width=dimensions[0];frame.height=dimensions[1];
      frame.getContext("2d").fillRect(0,0,frame.width,frame.height);
      imageSource.set.call(image,frame.toDataURL("image/png"));
      trace("image.src:assigned",dimensions.join("x"));
    },get(){return imageSource.get.call(image);}});
    return image;
  };
  const installClipboard=value=>Object.defineProperty(navigator,"clipboard",{configurable:true,value});
  const openImageMenu=()=>flushSync(()=>document.querySelector(".orders-image-list").dispatchEvent(new MouseEvent("contextmenu",{bubbles:true,cancelable:true,clientX:50,clientY:50})));
  const menuAction=text=>[...document.querySelectorAll(".orders-image-menu button")].find(btn=>btn.textContent===text);
  try{
    installClipboard({write:async items=>{
      trace("clipboard.write:start");
      try{
        trace("clipboard.getType:start");
        const blob=await items[0].getType("image/png");
        trace("clipboard.getType:complete",String(blob.size)+" bytes");
        trace("createImageBitmap:start");
        const bitmap=await createImageBitmap(blob);
        trace("createImageBitmap:complete",bitmap.width+"x"+bitmap.height);
        copiedSizes.push(bitmap.width+"x"+bitmap.height);bitmap.close();
        trace("clipboard.write:mock-body-complete");
      }catch(error){
        trace("clipboard.write:rejected",error?.name??"Error");
        throw error;
      }
    },writeText:async value=>copiedText.push(value)});
    openImageMenu();
    await waitFor(()=>menuAction("复制主图原图"),"original image menu did not open");
    trace("original-copy:click",menuAction("复制主图原图").disabled?"disabled":"enabled");
    flushSync(()=>menuAction("复制主图原图").click());
    trace("original-copy:dispatched");
    await waitFor(()=>copiedSizes.length===1&&!document.querySelector(".orders-image-menu"),"verified original not copied");
    trace("original-copy:verified");
    assert(copiedSizes[0]==="120x90","copied image lost decoding resolution");
    openImageMenu();flushSync(()=>menuAction("复制原图链接").click());
    await waitFor(()=>copiedText.length===1&&!document.querySelector(".orders-image-menu"),"verified original link not copied");
    assert(copiedText[0]===originalURL,"incorrect copied link");
    dimensions=[60,45];
    openImageMenu();flushSync(()=>menuAction("复制主图原图").click());
    await waitFor(()=>document.querySelector('input[aria-label="手动复制原图链接"]')&&document.body.textContent.includes("无法核实或复制原图"),"size mismatch not explained");
    assert(copiedSizes.length===1,"image smaller than verified evidence copied");
    installClipboard({writeText(){throw Error("clipboard unavailable");}});
    openImageMenu();flushSync(()=>menuAction("复制原图链接").click());
    await waitFor(()=>document.querySelector('input[aria-label="手动复制原图链接"]')&&document.body.textContent.includes("复制链接失败"),"synchronous clipboard error lacked manual path");
    installClipboard(undefined);
    openImageMenu();flushSync(()=>menuAction("复制原图链接").click());
    await waitFor(()=>document.querySelector('input[aria-label="手动复制原图链接"]')&&document.body.textContent.includes("复制链接失败"),"missing clipboard lacked manual path");
    assert(document.querySelector('input[aria-label="手动复制原图链接"]').value===originalURL,"manual link altered verified URL");
    flushSync(()=>document.querySelector(".orders-image-menu").dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true})));
    await waitFor(()=>!document.querySelector(".orders-image-menu"),"image menu ESC did not close");
  }finally{
    finalCopyDiagnostic=copyDiagnostic();
    window.Image=nativeImage;
    HTMLCanvasElement.prototype.toBlob=nativeToBlob;
    if(clipboardDescriptor)Object.defineProperty(navigator,"clipboard",clipboardDescriptor);else delete navigator.clipboard;
  }
  stage("purchase-product-details");
  flushSync(()=>document.querySelector(".order-product-open").click());
  await waitFor(()=>document.querySelector(".order-purchase-dialog-host dialog[open]")&&document.querySelector(".order-purchase-facts"),"purchase evidence popup failed");
  assert(document.querySelector(".order-purchase-dialog-host").textContent.includes("MLB101")&&document.querySelector(".order-purchase-dialog-host").textContent.includes("Color:Red"),"purchase product did not show exact order line");
  const popup=document.querySelector(".order-purchase-dialog-host dialog");
  flushSync(()=>popup.dispatchEvent(new Event("cancel",{cancelable:true})));
  await waitFor(()=>!document.querySelector(".order-purchase-dialog-host"),"purchase popup ESC close failed");
  assert(orderVariationText({variation_id:"123",cached_variation_attributes:[{name:"Color",value_name:"Blue"}]}).includes("Color:Blue（刊登缓存）"),"verified cached variant missing");
  assert(!orderVariationText({variation_id:"123",variation_attributes:[],cached_variation_attributes:[{name:"Color",value_name:"Blue"}]}).includes("Blue"),"explicit empty direct evidence overridden");
  const originalLine = {...order.order_items[0]};
  const refreshRows = () => [...document.querySelectorAll(".orders-heading-actions button")].find(btn => btn.textContent === "刷新订单");
  order.expected_margin_percent = "0.0";
  order.order_items[0] = {...originalLine, title:"Long official title ".repeat(40)};
  flushSync(() => refreshRows().click());
  await waitFor(() => document.querySelector(".orders-product-title")?.textContent.includes("Long official title"), "long title fixture not loaded");
  assert(margins()[0]?.textContent.includes("0.0%") && margins()[0].dataset.loss === "false", "real zero margin must remain visible");
  delete order.expected_margin_percent;
  const visibleSpec = document.querySelector(".orders-product-spec"), titleNode = document.querySelector(".orders-product-title");
  assert(visibleSpec?.textContent === "Color:Red" && visibleSpec.parentElement===titleNode.parentElement && !titleNode.contains(visibleSpec) &&
    visibleSpec.getBoundingClientRect().height>0 && !titleNode.textContent.includes("Color:Red"), "long title swallowed or duplicated its specification");
  order.order_items[0] = {...originalLine, variation_attributes_conflict:true};
  flushSync(() => refreshRows().click());
  await waitFor(() => document.querySelector(".orders-product-spec")?.textContent === "规格待核实", "conflicted specification must not be guessed");
  order.order_items[0] = originalLine;
  flushSync(() => refreshRows().click());
  await waitFor(() => document.querySelector(".orders-product-spec")?.textContent === "Color:Red", "restored specification unavailable");
  // Hiding a retained page aborts its own list request. A late response cannot
  // clear the disabled state owned by the newly visible page request.
  pauseListRead = true;
  flushSync(() => refreshRows().click());
  await waitFor(() => pausedLists.length===1, "list request not pending");
  const oldList = pausedLists.shift();
  renderShell("orders", false);
  await waitFor(() => oldList.signal.aborted && !refreshRows().disabled, "hidden list request retained loading");
  renderShell("orders", true);
  await waitFor(() => pausedLists.length===1 && refreshRows().disabled, "visible list request did not restart");
  const newList = pausedLists.shift();
  oldList.resolve(Response.json({items:oldList.rows,has_more:false}));
  await new Promise(resolve=>setTimeout(resolve,50));
  assert(refreshRows().disabled && !newList.signal.aborted, "late list response released the visible controller");
  pauseListRead=false;
  newList.resolve(Response.json({items:newList.rows,has_more:false}));
  await waitFor(() => !refreshRows().disabled, "visible list request did not release loading");
  // Settings visibility can hide the still-mounted detail view too.
  pauseOrderRefresh = true;
  flushSync(() => document.querySelector(".orders-id").click());
  await waitFor(() => document.querySelector(".orders-detail-refresh")&&!document.querySelector(".orders-detail-refresh").disabled, "detail fixture not ready");
  flushSync(() => document.querySelector(".orders-detail-refresh").click());
  await waitFor(() => pausedRefreshes.length===1, "detail refresh not pending");
  const oldRefresh=pausedRefreshes.shift(), oldRefreshSignal=pausedRefreshSignals.shift();
  renderShell("orders", false);
  await waitFor(() => oldRefreshSignal.aborted && !document.querySelector(".orders-detail-refresh").disabled, "hidden detail refresh retained busy");
  renderShell("orders", true);
  flushSync(() => document.querySelector(".orders-detail-refresh").click());
  await waitFor(() => pausedRefreshes.length===1, "new detail refresh unavailable");
  const newRefresh=pausedRefreshes.shift(), newRefreshSignal=pausedRefreshSignals.shift();
  oldRefresh(Response.json(order));
  await new Promise(resolve=>setTimeout(resolve,50));
  assert(document.querySelector(".orders-detail-refresh").disabled && !newRefreshSignal.aborted, "late refresh released a new owner");
  pauseOrderRefresh=false;
  newRefresh(Response.json({...order,shipment_id:""}));
  await waitFor(() => !document.querySelector(".orders-detail-refresh").disabled, "new detail refresh did not release busy");
  flushSync(() => document.querySelector('button[aria-label="关闭订单详情"]').click());
  const actions = document.querySelector(".orders-row-actions");
  await waitFor(() => document.querySelector(".orders-row-actions"), "direct row actions missing");
  assert([...document.querySelector(".orders-row-actions").querySelectorAll("button")]
    .map((b) => b.textContent).join("|") === "订单详情|采购",
    "purchase must be directly below order details, not inside details modal");
  assert([...document.querySelectorAll(".orders-heading-actions button")]
    .some((btn) => btn.textContent === "补全本页主图"), "explicit image backfill missing");
  flushSync(() => filter("待关联").click());
  await waitFor(() => purchaseFilters.includes("unlinked") &&
    document.querySelector(".orders-row-purchase")?.textContent === "采购",
    "unlinked row must expose direct purchase CTA");
  flushSync(() => filter("已关联").click());
  await waitFor(() => purchaseFilters.includes("linked") &&
    document.querySelector(".orders-row-purchase")?.textContent === "编辑采购",
    "linked row must expose edit purchase CTA");
  assert(!document.querySelector(".orders-row-cost") && !document.querySelector(".orders-shipping-refs .orders-purchase-badge") &&
    document.querySelector(".orders-shipping-refs")?.textContent.includes("12345678"),
    "list must show the actual 1688 purchase ID, without duplicate procurement badge or cost");
  assert(document.querySelector(".orders-status")?.textContent === "已采购",
    "linked order must display purchased business state");
  flushSync(() => filter("全部").click());
  await waitFor(() => purchaseFilters.at(-1) === "", "clear purchase filter not sent");
  for (const [field, value, response] of [
    ["订单店铺", "two", reviewResponse()],
    ["站点和物流模式", "MLB|fulfillment", Response.json(progress)],
    ["站点和物流模式", "MLA|remote", reviewResponse()],
  ]) {
    const stale = await start();
    select(field, value);
    stale.resolve(response);
    await waitFor(() => active === 0 || deferred.length > 0, "previous sync did not settle");
    assert(stale.signal.aborted && deferred.length === 0, "previous sync continued after scope change");
    assert(!document.querySelector(".orders-notice, .orders-review"), "previous result appeared in current scope");
  }
  const acrossSection = await start();
    renderShell("stores", true);
    assert(!acrossSection.signal.aborted && active === 1, "section change cancelled an explicit synchronization");
    assert(document.querySelector(".orders-page")?.closest("[hidden]"), "retained order page must be hidden");
    renderShell("orders", true);
    assert(!acrossSection.signal.aborted && !deferred.length && active === 1, "return started duplicate synchronization");
    acrossSection.resolve(Response.json({ ...progress, has_more: false }));
  await waitFor(() => feedbackView?.kind === "success" && feedbackView.title === "订单同步完成", "current success missing");
  assert(!document.querySelector(".orders-notice")?.textContent.includes("订单同步完成"), "duplicate legacy success notice");
  for (const [status, error] of [[429, "order_rate_limited"], [502, "order_platform_unavailable"]]) {
    (await start()).resolve(Response.json(progress));
    await waitFor(() => deferred.length > 0, "second sync batch missing");
    deferred.shift().resolve(Response.json({ error, saved: 2, processed: 0, next_offset: 3, has_more: true }, { status }));
    await waitFor(() => document.querySelector(".orders-notice")?.textContent.includes("本轮已保存约 9 笔"),
      "interrupted sync did not count the committed prefix for HTTP " + status);
  }
  (await start()).resolve(reviewResponse());
  await waitFor(() => document.querySelector(".orders-review")?.textContent.includes("102"), "current Review missing");
  assert(document.querySelector(".orders-notice")?.textContent.includes("本轮已保存 7 笔"), "review progress counted twice");

  stage("purchase-cas");
  const staleRead = await openPurchase();
  select("订单店铺", "one");
  const currentRead = await openPurchase();
  const purchase = { order_id: "102", purchase_order_id: "12345678", cost_cny: "16",
    source: "manual", warehouse_address: "", purchase_tracking_number: "",
    updated_at: "2026-11-20T00:00:00.123456Z" };
  const sourcing = {supplier:"测试供应商",offer_url:"https://detail.1688.com/offer/123.html",freight_cny:"2",dispatched:false,updated_at:purchase.updated_at};
  const fillPurchase = (name, value) => flushSync(() => {
    const input = document.querySelector('.orders-purchase-modal input[aria-label="'+name+'"]');
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set.call(input, value);
    input.dispatchEvent(new Event("input", {bubbles:true}));
  });
  currentRead.resolve(Response.json({ sourcing, purchase:{...purchase, purchase_tracking_number:"SF001"}, buyer_read_enabled:true, hxy_enabled:true }));
  staleRead.resolve(Response.json({ purchase: { ...purchase, purchase_order_id: "87654321" } }));
  const save = () => purchaseButton("保存采购关联");
  await waitFor(() => save() && !save().disabled, "purchase form unavailable after read");
  const modal = document.querySelector(".orders-purchase-modal");
  assert(modal.textContent.includes("整单采购 · 已采购") && modal.textContent.includes("Color:Red") &&
    modal.textContent.includes("采购 1 件") && modal.querySelector('[aria-label="供应商"]').value === sourcing.supplier, "purchase context missing");
  fillPurchase("国内运费", "16.01");
  flushSync(() => save().click());
  await waitFor(() => modal.textContent.includes("不能超过采购总价"), "overstated freight accepted");
  assert(!purchaseRequests.length, "invalid freight sent");
  fillPurchase("国内运费", "1.20");
  fillPurchase("国内采购运单号", "SF123");
  flushSync(() => modal.querySelector('input[type="checkbox"]').click());
  fillPurchase("1688 采购订单号", "12345679");
  assert(!modal.querySelector('input[type="checkbox"]').checked, "dispatch confirmation followed a different buyer order");
  fillPurchase("1688 采购订单号", purchase.purchase_order_id);
  flushSync(() => modal.querySelector('input[type="checkbox"]').click());
  assert(staleRead.signal.aborted, "previous purchase read was not canceled");
  flushSync(() => document.querySelector('section[aria-label="采购核对"] button').click());
  const buyerRead = await takePurchase("GET");
  assert(buyerRead.path.includes("&evidence=buyer&revision=" + encodeURIComponent(purchase.updated_at)), "buyer read scope");
  buyerRead.resolve(Response.json({ revision:purchase.updated_at, reference:"match", cost:"different", domestic:"multiple",
    tracking:["SF001","SF002"], net_cny:"10.00", refund_cny:"2.00", review:true }));
  await waitFor(() => document.body.textContent.includes("包裹 2 · SF002"), "buyer parcel missing");
  assert(document.body.textContent.includes("人工成本 冲突") && document.body.textContent.includes("已退 ¥2.00"),
    "buyer conflict or refund missing");
  flushSync(() => [...document.querySelectorAll('section[aria-label="采购核对"] button')].find(b => b.textContent === "核对货小易物流").click());
  const hxyRead = await takePurchase("GET");
  assert(hxyRead.path.includes("&evidence=hxy&revision=" + encodeURIComponent(purchase.updated_at)), "hxy read scope");
  hxyRead.resolve(Response.json({ revision:purchase.updated_at, domestic:"different", purchase:"match",
    processing:"unknown", warehouse:"unknown", international:"INT-001" }));
  await waitFor(() => document.body.textContent.includes("美客多官方运单 INT-001"), "official evidence missing");
  assert(document.body.textContent.includes("国内运单 冲突") && document.body.textContent.includes("仓库 待核实"),
    "conflict displayed as warehouse fact");
  flushSync(() => document.querySelector('section[aria-label="采购核对"] button').click());
  (await takePurchase("GET")).resolve(Response.json({error:"order_unavailable"}, {status:503}));
  await waitFor(() => document.body.textContent.includes("无法核对，请检查账号授权"), "failed read not reported");
  assert(!document.body.textContent.includes("INT-001") && !document.body.textContent.includes("包裹 2 · SF002"),
    "stale evidence remained after failed revalidation");
  flushSync(() => save().click());
  const conflict = await takePurchase("POST");
  const submitted = JSON.parse(conflict.body);
  assert(submitted.cost_cny === purchase.cost_cny && submitted.purchase_order_id === purchase.purchase_order_id, "previous purchase read entered current form");
  assert(submitted.warehouse_address === "" && submitted.purchase_tracking_number === "SF123" && submitted.sourcing.dispatched && submitted.sourcing.freight_cny === "1.20" && submitted.sourcing.updated_at === sourcing.updated_at,
    "compact purchase form must submit explicit forwarding fields");
  assert(submitted.updated_at === purchase.updated_at, "save did not send the full version");
  conflict.resolve(Response.json({ error: "order_purchase_conflict" }, { status: 409 }));
  const reread = () => purchaseButton("重新读取采购关联");
  await waitFor(reread, "purchase conflict did not offer to reread");
  assert(save().disabled, "stale version can still be submitted");
  flushSync(() => reread().click());
  const latest = { ...purchase, updated_at: "2026-11-20T00:00:01.123456Z" };
  (await takePurchase("GET")).resolve(Response.json({ purchase: latest }));
  await waitFor(() => save() && !save().disabled, "reread did not enable save");
  flushSync(() => save().click());
  const staleSave = await takePurchase("POST");
  assert(JSON.parse(staleSave.body).updated_at === latest.updated_at, "reread version was not used");
  select("站点和物流模式", "MLB|fulfillment");
  const blank = { supplier:"",offer_url:"",freight_cny:"",dispatched:false,updated_at:null };
  (await openPurchase()).resolve(Response.json({ purchase: null, sourcing:blank }));
  staleSave.resolve(Response.json({ purchase }));
  await waitFor(() => document.querySelector('input[aria-label="1688 采购订单号"]:enabled'), "new purchase form unavailable");
  assert(staleSave.signal.aborted && !document.querySelector(".orders-purchase-success, .orders-purchase-state"),
    "previous purchase save entered current form");

  const pendingModal = document.querySelector(".orders-purchase-modal");
  assert(pendingModal.textContent.includes("整单采购 · 待采购"), "missing pending state");
  fillPurchase("供应商", "供货商");
  fillPurchase("1688 商品链接", sourcing.offer_url+"?spm=discard");
  flushSync(() => purchaseButton("保存采购来源").click());
  const pendingWrite = await takePurchase("POST");
  const pendingBody = JSON.parse(pendingWrite.body);
  assert(pendingBody.sourcing.offer_url===sourcing.offer_url && !pendingBody.purchase_order_id &&
    !pendingBody.cost_cny && !pendingBody.sourcing.updated_at && !pendingBody.sourcing.dispatched, "pending source carried previous data");
  pendingWrite.resolve(Response.json({order_id:"102",purchase:null,sourcing:{...pendingBody.sourcing,updated_at:purchase.updated_at}}));
  await waitFor(() => !pendingModal.open, "pending purchase save failed");

  const reopened = await openPurchase(), reopenedModal = document.querySelector("dialog.orders-purchase-modal");
  // A native close event from the saved dialog can be delivered after the same element reopens.
  flushSync(() => reopenedModal.dispatchEvent(new Event("close")));
  assert(reopenedModal.open && !reopened.signal.aborted, "stale close cancelled the newly opened purchase");
  reopened.resolve(Response.json({purchase:{...purchase,purchase_tracking_number:"SF123"},sourcing:{...sourcing,dispatched:true}}));
  await waitFor(() => document.querySelector(".orders-purchase-modal").textContent.includes("厂家已发货（人工确认）"), "dispatched sourcing did not reload");

  // A verified expired-token store must still be able to start one explicit
  // sync. Show the upstream failure code without leaking any request token.
  const failed = await start();
  failed.resolve(Response.json({ error: "order_platform_unavailable" }, { status: 502 }));
  await waitFor(() => document.querySelector(".orders-notice")?.textContent.includes("HTTP 502"),
    "order failure HTTP status not surfaced");
  assert(document.querySelector(".orders-notice").textContent.includes("order_platform_unavailable"),
    "upstream failure error code not surfaced");

  // Store state can change after a connection check while OrdersPage is open;
  // use a fresh status read, rather than a stale snapshot, to gate actions.
  assert(!refreshStoreStatus(), "redundant store refresh control must be removed");
  stores[0].status = "reauth_required";
  await listStores(true);
  await waitFor(() => button()?.disabled && document.querySelector(".orders-filter-note")?.textContent.includes("重新授权"),
    "reauthorization status did not disable sync");
  assert(storeSettingsButton(), "reauthorization has no recovery action");
  flushSync(()=>storeSettingsButton().click());
  assert(storeSettingsNav===1,"reauthorization action did not navigate");
  stores[0].status = "refresh_unknown";
  await listStores(true);
  await waitFor(()=>button()?.disabled && document.querySelector(".orders-filter-note[role=status] + .orders-filter-note")?.textContent.includes("续签") && storeSettingsButton(), "unknown refresh recovery missing");
  flushSync(()=>storeSettingsButton().click());
  assert(storeSettingsNav===2,"unknown refresh action did not navigate");
  stores[0].status = "token_expired";
  await listStores(true);
  await waitFor(() => button() && !button().disabled &&
    document.querySelector(".orders-filter-note")?.textContent.includes("访问令牌已到期"),
    "expired-token store remained disabled after refreshing status");
  assert(storeSettingsButton(),"expired token recovery action missing");
  flushSync(()=>storeSettingsButton().click());
  assert(storeSettingsNav===3,"expired-token action did not navigate");
  const afterRefresh = await start();
  stores[0].status = "connected";
  afterRefresh.resolve(Response.json({ ...progress, has_more: false }));
  await waitFor(() => feedbackView?.kind === "success" && feedbackView.title === "订单同步完成",
    "sync success not confirmed");
  await waitFor(() => [...document.querySelectorAll(".orders-filter-note")]
    .some((item) => item.textContent.includes("当前店铺") && item.textContent.includes("已连接")),
    "successful token renewal left the expired banner visible");
  const sheet = document.querySelector("dialog.orders-purchase-modal");
  assert(sheet?.open, "purchase dialog closed unexpectedly");
  flushSync(() => document.querySelector('button[aria-label="关闭采购关联"]').click());
  await waitFor(() => !sheet.open, "purchase dialog did not close");
  const closingRead = await openPurchase();
  sheet.close();
  await waitFor(() => !sheet.open && closingRead.signal.aborted, "current native close did not clear the purchase selection");
  closingRead.resolve(Response.json({ purchase: null }));

  // Presentation must not collapse exceptions into neutral cancellation.
  for (const [record, expectedClass, expectedLabel] of [
    [{ ...order, status: "paid", shipment: undefined, purchase_order_id: undefined }, "unpurchased", "未采购"],
    [{ ...order, status: "paid", shipment: undefined, purchase_order_id: "12345678" }, "purchased", "已采购"],
    [{ ...order, status: "paid", shipment: { ...shipmentDetails, status: "shipped", substatus: "in_transit" } }, "shipped", "已发货"],
    [{ ...order, status: "paid", shipment: shipmentDetails }, "paid", "已签收"],
    [{ ...order, status: "cancelled", shipment: { ...shipmentDetails, status: "not_delivered" } }, "cancelled", "已取消"],
    [{ ...order, status: "refunded", shipment: shipmentDetails }, "refunded", "已退款"],
    [{ ...order, status: "partially_refunded", shipment: { ...shipmentDetails, status: "not_delivered" } }, "refunded", "已退款"],
    [{ ...order, status: "paid", shipment: { ...shipmentDetails, status: "cancelled" } }, "logistics_exception", "物流异常"],
    [{ ...order, status: "paid", shipment: { ...shipmentDetails, status: "not_delivered" } }, "logistics_exception", "物流异常"],
    [{ ...order, status: "paid", shipment: { ...shipmentDetails, status: "shipped", substatus: "bad_address" } }, "logistics_exception", "物流异常"],
    [{ ...order, status: "payment_required" }, "other", "待付款"],
    [{ ...order, status: "unknown_new" }, "other", "unknown_new"],
  ]) {
    assert(safeOrderStatus(record) === expectedClass, "incorrect presentation class: " + expectedClass);
    assert(displayOrderStatus(record) === expectedLabel, "business label changed: " + expectedLabel);
  }

  // Preserve both existing purchase filters and the new SLA/refund behavior.
  assert(orderStatusLabel("partially_refunded") === "部分退款", "partial refund label missing");
  assert(displayOrderStatus({ ...order, purchase_order_id: "12345678" }) === "已采购",
    "purchase link must select purchased business state");
  assert(displayOrderStatus({ ...order, shipment: shipmentDetails }) === "已签收", "delivered order must display fulfillment state");
  assert(displayOrderStatus({ ...order, status: "refunded", shipment: shipmentDetails }) === "已退款", "refund must win over delivery");
  assert(displayOrderStatus({ ...order, shipment: { ...shipmentDetails, shipment_id: "stale" } }) === "未采购", "stale shipment must not change order state");
  assert(displayOrderStatus({ ...order, shipment: { ...shipmentDetails, status: "ready_to_ship", substatus: "printed" } }) === "未采购", "printed label must not imply dispatch");
  assert(displayOrderStatus({ ...order, shipment: { ...shipmentDetails, status: "not_delivered" } }) === "物流异常", "failed delivery must enter the exception bucket");
  assert(orderFulfillmentStatus({ ...order, shipment: { ...shipmentDetails, status: "not_delivered" } }) === "logistics_exception", "failed delivery must retain warning/filter evidence");
  assert(displayOrderStatus({ ...order, shipment: { ...shipmentDetails, status: "shipped", substatus: "bad_address" } }) === "物流异常", "shipped exception substatus must enter exception bucket");
  assert(displayOrderStatus({ ...order, status: "partially_refunded", shipment: { ...shipmentDetails, status: "not_delivered" } }) === "已退款", "refund must win over exception");
  assert(displayOrderStatus({ ...order, status: "cancelled", shipment: { ...shipmentDetails, status: "not_delivered" } }) === "已取消", "transaction cancellation must win over exception");
  assert(displayOrderStatus({ ...order, shipment: { ...shipmentDetails, status: "shipped", substatus: "in_transit" } }) === "已发货", "recovered shipment must leave exception bucket");
  assert(displayOrderStatus({ ...order, shipment: { ...shipmentDetails, status: "cancelled", shipped_at: undefined } }) === "物流异常", "cancelled shipment must be an exception, not a cancelled transaction");
  assert(displayOrderStatus({ ...order, shipment: { ...shipmentDetails, status: "cancelled", shipped_at: "2026-11-20T00:00:00Z" } }) === "物流异常", "shipment cancelled after dispatch must enter exception bucket");
  assert(displayOrderStatus({ ...order, shipment: { ...shipmentDetails, shipment_id: "stale", status: "not_delivered" } }) === "未采购", "stale exception must not prove dispatch");
  assert(orderDate("2026-11-09T16:14:00-03:00").includes("2026/11/10") && orderDate("2026-11-09T16:14:00-03:00").includes("03:14"), "Beijing timezone must be independent of machine timezone");
  assert(hasProcurement({ ...order, purchase_order_id: "12345678" }), "purchase badge predicate incorrect");
  assert(hasProcurement({ ...order, purchase_tracking_number: "TRACK", purchase_cost_cny: "0" }), "manual purchase needs tracking with explicit amount");
  assert(!hasProcurement(order) && !hasProcurement({ ...order, purchase_tracking_number: "TRACK" }), "tracking alone must not be marked procured");
  assert(displayOrderStatus({ ...order, status: "partially_refunded", shipment: shipmentDetails }) === "已退款", "partial refund must win over delivery");
  assert(orderBusinessStatus({ ...order, status: "payment_required" }) === "", "unpaid order must not enter a paid bucket");
  assert(orderVariationText({ item_id: "MLM111", title: "", variation_id: "998" }) ===
    "变体 998（属性未返回）", "variation ID fallback missing");
  assert(orderVariationText({ item_id: "MLM111", title: "",
    variation_attributes: [{ name: "Color", value_name: "Amarillo" }] }) ===
    "Color:Amarillo", "official variation attributes missing");
  assert(orderVariationText({ item_id: "MLM111", title: "" }) === "", "absent variation must not render noise");
  assert(orderMoney("12", "BRL") === "BRL R$ 12", "BRL symbol regresssed");
  assert(orderMoney("23.78", "USD") === "USD $ 23.78", "USD currency symbol regresssed");
  assert(shouldApplyOrderRefresh("102", "102", false), "same order refresh must apply");
  assert(!shouldApplyOrderRefresh("102", "103", false), "stale A must not replace selected B");
  assert(!shouldApplyOrderRefresh("102", "102", true), "aborted request must not apply");
  assert(shouldStopLogisticsBatch(502, "order_platform_unavailable"), "upstream 502 must stop");
  assert(shouldStopLogisticsBatch(504, "order_timeout"), "timeout must stop");
  assert(shouldStopLogisticsBatch(429, "order_rate_limited"), "429 must stop");
  assert(shouldStopLogisticsBatch(0, ""), "network loss must stop");
  assert(!shouldStopLogisticsBatch(404, "order_sla_no_shipment"), "one no-shipment row may be skipped");
  const now = Date.UTC(2026, 10, 21, 0, 0);
  const sample = (hours, status = "on_time") => ({
    ...order, status: "paid", dispatch_sla_status: status,
    dispatch_deadline: new Date(now + hours * 3600_000).toISOString(),
  });
  assert(dispatchDeadlineLabel(sample(42), now, "remote").countdown === "剩余1天18小时", "show remaining days and hours");
  assert(dispatchDeadlineLabel({ ...sample(-2), shipment: shipmentDetails }, now, "remote").countdown === "已签收", "delivered orders must not show expired countdown");
  assert(dispatchDeadlineLabel({ ...sample(-2), shipment: { ...shipmentDetails, status: "not_delivered" } }, now, "remote").countdown === "已发货", "failed delivery must not show pre-dispatch deadline");
  assert(dispatchDeadlineLabel({ ...sample(-2), shipment: { ...shipmentDetails, status: "cancelled", shipped_at: undefined } }, now, "remote").countdown === "物流已取消", "cancelled shipment must not show active countdown");
  assert(dispatchDeadlineLabel(sample(24), now, "remote").state === "neutral",
    "24h must not be red");
  assert(dispatchDeadlineLabel(sample(23.9), now, "remote").state === "late",
    "under 24h must be red");
  assert(dispatchDeadlineLabel(sample(0.5), now, "remote").countdown === "不足1小时",
    "under 1h boundary lost");
  assert(dispatchDeadlineLabel({ ...sample(72, "delayed"), dispatch_deadline: undefined },
    now, "remote").countdown === "平台标记逾期", "official delay without date lost");
  assert(dispatchDeadlineLabel(sample(72), now, "fulfillment").countdown === "不适用",
    "fulfillment incorrectly displays SLA");
  assert(slaFetchCount === 0, "client must not run automatic SLA requests");
  assert(document.querySelector(".orders-product-title")?.textContent === "Original title without translation" && document.querySelector(".orders-product-spec")?.textContent === "Color:Red",
    "an untranslated title did not fall back to the original");
  assert([...document.querySelectorAll("th")].filter((h) => h.textContent.trim()).length === 8,
    "table columns must be 8 after moving purchase action");
  assert([...document.querySelectorAll("td.orders-table-empty")].every((cell) => cell.colSpan === 8),
    "empty-state colSpan should be 8");
  const manualCheck = document.querySelector(".orders-manual-check");
  assert(manualCheck && !manualCheck.open, "manual checks must be collapsed by default");
  manualCheck.open = true;
  const slaButton = () => [...document.querySelectorAll(".orders-manual-check button")]
    .find((item) => item.textContent.includes("更新本页发货截止"));
  assert(slaButton()?.disabled, "fulfillment SLA control must be disabled");
  select("站点和物流模式", "MLB|remote");
  await waitFor(() => document.querySelector(".orders-id")?.textContent === "102" &&
    Boolean(slaButton()) && !slaButton().disabled, "remote SLA control not ready");
  flushSync(() => slaButton().click());
  await waitFor(() => slaFetchCount === 1 &&
    document.querySelector(".orders-dispatch")?.textContent.includes("剩余"),
    "manual SLA refresh did not update list");
  assert(shipmentFetchCount === 0, "opening/listing must not trigger logistics refresh");
  stage("order-logistics");
  // Even a zero-new-order sync must refresh the server-selected stale shipment.
  dueShipmentIDs=["102"]; order.shipment={shipment_id:order.shipment_id,status:"ready_to_ship",substatus:"printed",checked_at:"2026-11-24T00:00:00Z"};
  const beforeDue=dueReads;
  (await start()).resolve(Response.json({...progress,saved:0,has_more:false}));
  await waitFor(()=>dueReads===beforeDue+1&&shipmentFetchCount===1&&document.querySelector(".orders-status")?.textContent.includes("已发货"),"zero-new-order sync failed to refresh stale logistics");
  assert(shipmentDetailsCount===0,"sync must not read full history");
  // A successful bounded pass with more due shipments is not a legacy banner.
  dueShipmentIDs=["102"]; dueHasMore=true;
  (await start()).resolve(Response.json({...progress,saved:0,has_more:false}));
  await waitFor(()=>feedbackView?.kind==="warning" && feedbackView.description?.includes("仍有待更新物流"),"normal bounded pass must explain continuation in Ding");
  assert(!document.querySelector(".orders-notice"),"normal bounded pass must not show legacy banner");
  dueHasMore=false;
  shipmentFetchCount=1;
  dueShipmentIDs=["102","999"]; shipmentRateLimited=true;
  (await start()).resolve(Response.json({...progress,saved:0,has_more:false}));
  await waitFor(()=>document.querySelector(".orders-notice")?.textContent.includes("已停止")&&shipmentFetchCount===2,"rate limit did not stop sync logistics pass");
  assert(document.querySelector(".orders-notice").textContent.includes("未更新 2 笔"),"partial logistics result not reported");
  dueShipmentIDs=[]; shipmentRateLimited=false;
  shipmentFetchCount=0;
  const batchShipment = [...document.querySelectorAll(".orders-manual-check button")]
    .find((item) => item.textContent === "更新本页物流");
  flushSync(() => batchShipment.click());
  await waitFor(() => shipmentFetchCount === 1 &&
    document.querySelector(".orders-shipping-refs")?.textContent.includes("OFFICIAL-TRACK-102") &&
    !document.querySelector(".orders-shipping-refs")?.textContent.includes("运输中") &&
    document.querySelector(".orders-status")?.textContent.includes("已发货"),
    "main order state must follow current shipment");
  const stateFilter = label => [...document.querySelectorAll(".orders-tabs button")].find(item => item.textContent === label);
  flushSync(() => stateFilter("已发货").click());
  await waitFor(() => statusReads.at(-1) === "business_shipped" && document.querySelectorAll(".orders-id").length === 1,
    "server transport filter did not select the expected order");
  let transportReads = statusReads.length;
  flushSync(() => document.querySelector(".orders-id").click());
  await waitFor(() => document.querySelector("dialog.orders-modal:not(.orders-purchase-modal)")?.open,
    "real order detail modal did not open after purchase modal closed");
  const shipmentButton = () => [...document.querySelectorAll(".orders-detail-block button")]
    .find((item) => item.textContent === "更新平台物流");
  await waitFor(() => shipmentButton() && !shipmentButton().disabled, "order shipment button unavailable");
  assert(shipmentDetailsCount === 0 && shipmentFetchCount === 1,
    "batch/automatic order opening must not load tracking details");
  refreshPaid=true;
  flushSync(()=>document.querySelector(".orders-detail-refresh").click());
  await waitFor(()=>shipmentFetchCount===2&&!document.querySelector(".orders-detail-refresh").disabled,"single order status refresh did not read shipment summary");
  assert(shipmentDetailsCount===0,"single combined refresh must not read history");
  refreshPaid=false;
  transportReads=statusReads.length;
  flushSync(() => shipmentButton().click());
  await waitFor(() => shipmentDetailsCount === 1 &&
    document.querySelector(".orders-detail-right .orders-detail-fields time")?.dateTime === shipmentDetails.shipped_at &&
    document.querySelector(".orders-detail-right .orders-detail-fields")?.textContent.includes("Fixture official carrier"),
    "single-order shipment refresh did not show carrier and dispatch time");
  await waitFor(() => statusReads.length > transportReads && statusReads.at(-1) === "business_shipped" &&
    document.querySelectorAll(".orders-id").length === 0 && document.querySelector("dialog.orders-modal:not(.orders-purchase-modal)")?.open,
    "single-order delivery must requery the filtered list without closing details");
  const detailsFields = document.querySelector(".orders-detail-right .orders-detail-fields");
  assert(detailsFields.textContent.includes("OFFICIAL-TRACK-102") &&
    detailsFields.textContent.includes("物流最近核验") &&
    detailsFields.textContent.includes("首程承运商Fixture first mile") &&
    [...detailsFields.querySelectorAll("time")].some(time => time.dateTime === shipmentDetails.delivered_at),
    "tracking, first-mile carrier and exact receipt time must stay distinct");
  const trackingActions = [...detailsFields.querySelectorAll("button")];
  const browserTracking = trackingActions.find(button => button.textContent === "官方地址浏览器打开（备用）");
  const opened = [];
  window.open = (...args) => opened.push(args);
  browserTracking?.click();
  assert(trackingActions.some(button => button.textContent === "官方承运商原始查询（备用）") &&
    trackingActions.some(button => button.textContent === "复制地址") &&
    opened[0]?.[0] === shipmentDetails.details.tracking_url && opened[0]?.[2] === "noopener,noreferrer",
    "carrier actions must offer popup, clipboard and safe browser fallback");
  const providerSelect = detailsFields.querySelector('select[aria-label="物流查询平台"]');
  assert(providerSelect?.value === "track718","Track718 must be the default query provider");
  const providerBrowser = trackingActions.find(button=>button.textContent==="浏览器查询");
  providerBrowser.click();
  assert(opened.at(-1)?.[0]==="https://www.track718.com/zh-CN","Track718 destination changed");
  flushSync(()=>{providerSelect.value="17track";providerSelect.dispatchEvent(new Event("change",{bubbles:true}));});
  providerBrowser.click();
  assert(opened.at(-1)?.[0]==="https://www.17track.net/zh-cn","17TRACK destination changed");
  const beforePopup = opened.length;
  flushSync(()=>trackingActions.find(button=>button.textContent==="独立窗口查询").click());
  assert(opened.length===beforePopup&&detailsFields.textContent.includes("无法打开客户端独立窗口"),"popup must not silently open a browser tab");
  assert(officialTrackingURL("file:///tmp/example") === "" &&
    officialTrackingURL("https://10.0.0.1/track") === "" &&
    officialTrackingURL("https://u@jtexpress.com.br/track") === "", "unsafe tracking address accepted");
  assert(orderUSD("11.28") === "USD 11.28" && orderUSD() === "待核实" &&
    orderUSD("22.59000003") === "USD 22.59" && orderUSD("9.995") === "USD 10.00", "USD display must round exactly and fail closed");
  const timeline = [...document.querySelectorAll(".orders-detail-block h3")]
    .find(item => item.textContent === "官方物流时间轴");
  assert(timeline?.parentElement.querySelectorAll("time").length === 2 &&
    !document.querySelector(".orders-shipping-refs")?.textContent.includes("Fixture official carrier"),
    "timeline must be rendered inside the selected detail");
  const beforeReopen = shipmentFetchCount;
  flushSync(() => document.querySelector('button[aria-label="关闭订单详情"]').click());
  await waitFor(() => !document.querySelector("dialog.orders-modal:not(.orders-purchase-modal)")?.open,
    "detail did not close");
  flushSync(() => stateFilter("全部订单").click());
  await waitFor(() => statusReads.at(-1) === "" && document.querySelector(".orders-id")?.textContent === "102",
    "all orders were not restored after leaving the transport filter");
  flushSync(() => document.querySelector(".orders-id").click());
  await waitFor(() => document.querySelector(".orders-detail-right .orders-detail-fields")?.textContent.includes("Fixture official carrier") &&
    [...document.querySelectorAll(".orders-detail-block h3")].some(item => item.textContent === "官方物流时间轴"),
    "reopening detail did not display cached carrier and history");
  assert(shipmentFetchCount === beforeReopen && shipmentDetailsCount === 1,
    "reopening cached detail must not request official shipment");
  flushSync(() => [...document.querySelectorAll(".orders-detail-refresh")][0].click());
  await waitFor(() => document.querySelector(".orders-detail-summary")?.textContent.includes("已退款") && document.querySelector(".orders-detail-right .orders-detail-fields")?.textContent.includes("部分退款"),
    "manual order refresh did not display refunded state");
  assert(!document.querySelector(".orders-money-net") &&
    ![...document.querySelectorAll("button")].some((item) => item.textContent === "订单设置"),
    "nonexistent finance settings should not be visible");
  const profit = () => document.querySelector('section[aria-label="订单账单与利润"]');
  const expectedPanel = () => profit()?.querySelector('section[aria-label="预计利润"]');
  const left = document.querySelector(".orders-detail-left");
  const right = document.querySelector(".orders-detail-right");
  assert(![...document.querySelectorAll(".orders-detail-block h3")].some(item => item.textContent === "订单履约流程"),
    "placeholder fulfillment explanation must not be shown in order detail");
  const productList = left?.querySelector(".orders-detail-block");
  const productHeading = productList?.querySelector("h3");
  assert(left?.contains(profit()) && productHeading?.textContent.startsWith("商品清单") &&
    Boolean(productList?.compareDocumentPosition(profit()) & Node.DOCUMENT_POSITION_FOLLOWING) &&
    right?.querySelector("h3")?.textContent === "订单与物流" && !right.contains(profit()),
    "finance must follow the product list in the left column independently of logistics");
  await waitFor(() => billingCacheReads > 0 && expectedProfitReads > 0, "opening order must read local billing cache and expected profit");
  assert(billingFetches === 0 && actualProfitReads === 0 &&
    profit()?.querySelectorAll(".orders-finance-panel").length === 1 &&
    expectedPanel()?.textContent.includes("预计利润（估算）") &&
    expectedPanel()?.textContent.includes("平台限流") &&
    [...expectedPanel().querySelectorAll("button")].some(button => button.textContent === "核实净额") &&
    !profit()?.textContent.includes("实际结算回款"),
    "order detail must keep manual net fallback and show one expected-profit panel");
  flushSync(() => profit().querySelector("button").click());
  await waitFor(() => billingFetches === 1 && profit()?.textContent.includes("-USD 3.38") &&
    profit()?.textContent.includes("+USD 7.72") && profit()?.textContent.includes("-USD 11.10") &&
    profit()?.textContent.includes("预计利润（估算）") && !profit()?.textContent.includes("待释放"),
    "billing must show scoped shipping amounts without payout-release status");
  assert(profit().textContent.includes("USD 12.00") && profit().textContent.includes("-USD 1.12") &&
    profit().textContent.match(/11\.10/g)?.length === 1 &&
    !["67.23", "1.25", "7.90"].some(amount => profit().textContent.includes(amount)),
    "wrong sale, currency, duplicate shipping charge or unverified net was displayed");
  assert(profit().textContent.includes("同类物流扣项逐项展示") && profit().querySelector("details")?.open &&
    profit().textContent.includes("USD 2.45") && !profit().textContent.includes("USD 13.55"),
    "mixed shipping group must expose remaining charges without showing a misleading subtotal");
  assert(profit().textContent.includes("不可相加或重复扣减") && profit().textContent.includes("同货件多单时未分摊") &&
    !profit().textContent.includes("已批准") && !profit().textContent.includes("待释放"),
    "shipping scope must be explicit without payout-release status");
  const subtotal = [...profit().querySelectorAll("dl")].find(dl => dl.textContent.includes("CHARGE 小计"));
  assert(subtotal && getComputedStyle(subtotal).display === "grid" && subtotal.children.length === 4,
    "subtotal groups must be direct grid pairs");
  const pairs = [...subtotal.children];
  for (let i = 0; i < pairs.length; i += 2) {
    const label = pairs[i].getBoundingClientRect(), value = pairs[i+1].getBoundingClientRect();
    assert(pairs[i].tagName === "DT" && pairs[i+1].tagName === "DD" && Math.abs(label.top-value.top)<1 &&
      value.left >= label.right, "subtotal grid label and value must share a row");
  }
  assert(subtotal.textContent.includes("USD 0.40") && subtotal.textContent.includes("-USD 1.12") &&
    profit().textContent.includes("部分官方费用缺少已核实的美元金额，暂不展示") &&
    !["BRL", "LOCAL_ONLY", "1.25", "USD 待核实"].some(value => profit().textContent.includes(value)),
    "non-USD subtotals and line items must stay hidden while confirmed USD rows remain visible");
  const beforeBillingReopen = billingCacheReads;
  flushSync(() => document.querySelector('button[aria-label="关闭订单详情"]').click());
  flushSync(() => document.querySelector(".orders-id").click());
  await waitFor(() => billingCacheReads > beforeBillingReopen && profit()?.textContent.includes("-USD 3.38") &&
    profit()?.textContent.includes("账单最近成功保存") && profit()?.textContent.includes("2026/11/24 12:00"),
    "reopening detail must read the persisted server snapshot and timestamp");
  assert(billingFetches === 1, "reopening detail made another official Billing request");
  billingRateLimited = true;
  flushSync(() => profit().querySelector("button").click());
  await waitFor(() => billingFetches === 2 && profit().querySelector("button").disabled &&
    profit().querySelector("button").textContent === "限流冷却中" && profit().textContent.includes("平台暂时限流"),
    "rate limit must stop manual billing retries");
  assert(profit().textContent.includes("-USD 3.38"), "rate limited read must retain prior scoped bill");
  assert(profit().textContent.includes("120 秒")||profit().textContent.includes("119 秒"),"server Retry-After ignored");
  flushSync(() => document.querySelector('button[aria-label="关闭订单详情"]').click());
  flushSync(() => document.querySelector(".orders-id").click());
  await waitFor(()=>profit()?.querySelector("button").textContent==="限流冷却中","reopening bypassed shared billing cooldown");
  assert(billingFetches===2&&profit().querySelector("button").disabled,"reopening triggered an upstream call");
  billingRateLimited = false;

  stage("order-search");
  // Issue #53: numeric Order ID crosses sites; title searches respect selected site.
  flushSync(() => document.querySelector('button[aria-label="关闭订单详情"]').click());
  await waitFor(() => !document.querySelector("dialog.orders-modal:not(.orders-purchase-modal)")?.open,
    "detail dialog remained open before global search");
  select("站点和物流模式", "MLB|remote");
  const searchInput = () => document.querySelector('input[type="search"]');
  const submitSearch = () => [...document.querySelectorAll(".orders-search-inner button")]
    .find((item) => item.textContent === "搜索");
  flushSync(() => {
    const input = searchInput();
    const nativeSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set;
    nativeSetter.call(input, "200002");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  const pressEnter = options => flushSync(() => searchInput().dispatchEvent(
    new KeyboardEvent("keydown", { key: "Enter", bubbles: true, ...options })));
  const beforeEnter = searchRequests.length;
  pressEnter({ isComposing: true });
  pressEnter({ keyCode: 229 });
  pressEnter({ repeat: true });
  assert(searchRequests.length === beforeEnter, "IME or repeated Enter submitted a search");
  pressEnter({});
  await waitFor(() => searchRequests.some((q) => q.q === "200002" && q.site === "*") &&
    document.querySelector('select[aria-label="站点和物流模式"]')?.value === "all" &&
    document.querySelector(".orders-id")?.textContent === "200002",
    "cross-site Order ID must change to all sites and show exactly the matching order");
  assert(document.querySelectorAll(".orders-id").length === 1, "numeric search returned extra orders");
  await waitFor(() => document.querySelector(".orders-product-title")?.textContent === "柠檬按摩工具",
    "Chinese translation was not the visible title");
  assert(document.querySelector(".orders-product-title")?.title === "Lemon massage tool",
    "official title is missing from the tooltip");
  flushSync(() => document.querySelector(".orders-id").click());
  await waitFor(() => document.querySelector(".orders-line-content strong")?.textContent === "柠檬按摩工具" &&
    document.querySelector(".orders-line-content")?.textContent.includes("原标题：Lemon massage tool"),
    "order details must show the translation and the complete original title");
  flushSync(() => document.querySelector('button[aria-label="关闭订单详情"]').click());
  flushSync(() => document.querySelector(".order-product-open").click());
  const fromProduct = () => [...document.querySelectorAll(".order-purchase-dialog-host button")].find(b=>b.textContent==="关联整单采购");
  await waitFor(() => fromProduct()&&!fromProduct().disabled,"verified product cannot open purchase");
  assert(!purchaseRequests.length,"preview triggered purchase");
  flushSync(() => fromProduct().click());
  assert(!document.querySelector(".order-purchase-dialog-host"),"overlapping purchase dialogs");
  const crossSitePurchase = await takePurchase("GET");
  assert(new URL(crossSitePurchase.path, location.href).searchParams.get("site") === "MLM" &&
    crossSitePurchase.path.includes("/stores/one/orders/200002/purchase"),
    "cross-site purchase opened under the wrong site or store");
  assert(document.querySelector('[data-testid="purchase-target-scope"]')?.textContent.includes("店铺：one") &&
    document.querySelector('[data-testid="purchase-target-scope"]')?.textContent.includes("墨西哥"),
    "purchase modal must identify the first-store MLM target");
  crossSitePurchase.resolve(Response.json({ purchase: null }));
  await waitFor(() => document.querySelector('button[aria-label="关闭采购关联"]:enabled'),
    "cross-site purchase dialog not ready");
  flushSync(() => document.querySelector('button[aria-label="关闭采购关联"]').click());

  select("站点和物流模式", "MLM|remote");
  flushSync(() => {
    const input = searchInput();
    const nativeSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set;
    nativeSetter.call(input, "Lemon");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  flushSync(() => submitSearch().click());
  await waitFor(() => searchRequests.some((q) => q.q === "Lemon" && q.site === "MLM") &&
    document.querySelector('select[aria-label="站点和物流模式"]')?.value === "MLM|remote",
    "title search must remain in MLM, not switch sites");

  select("订单店铺", "all");
  await waitFor(() => searchRequests.some((q) => q.storeFilter === "all") &&
    document.querySelectorAll(".orders-id").length === 2, "all-store search must merge both stores");
  flushSync(() => [...document.querySelectorAll(".orders-row-purchase")][1].click());
  const secondStorePurchase = await takePurchase("GET");
  assert(secondStorePurchase.path.includes("/stores/two/orders/200002/purchase") &&
    new URL(secondStorePurchase.path, location.href).searchParams.get("site") === "MLB",
    "second-store row must not reuse first-store purchase scope");
  assert(document.querySelector('[data-testid="purchase-target-scope"]')?.textContent.includes("店铺：two") &&
    document.querySelector('[data-testid="purchase-target-scope"]')?.textContent.includes("巴西"),
    "purchase modal must identify second-store MLB target");
  secondStorePurchase.resolve(Response.json({ purchase: null }));
  await waitFor(() => document.querySelector('button[aria-label="关闭采购关联"]:enabled'),
    "second store purchase did not settle");
  flushSync(() => document.querySelector('button[aria-label="关闭采购关联"]').click());
  const openShipping = async (index) => {
    flushSync(() => [...document.querySelectorAll(".orders-id")][index].click());
    await waitFor(() => shipmentButton() && !shipmentButton().disabled, "scoped shipment button unavailable");
    flushSync(() => shipmentButton().click());
    await waitFor(() => pendingShipmentDetails.length === 1, "scoped shipment request missing");
    return pendingShipmentDetails.shift();
  };
  const oldShipment = await openShipping(0);
  flushSync(() => document.querySelector('button[aria-label="关闭订单详情"]').click());
  const newShipment = await openShipping(1);
  assert(oldShipment.signal.aborted && oldShipment.path.includes("/stores/one/") && newShipment.path.includes("/stores/two/"),
    "same order ID across stores reused the wrong request or did not abort the old response");
  // Chromium can deliver the previous dialog's close event after reopening.
  flushSync(() => document.querySelector('dialog[aria-labelledby="orders-detail-title"]').dispatchEvent(new Event("close")));
  newShipment.resolve(Response.json({ ...order, order_id: "200002", shipment: shipmentDetails }));
  await waitFor(() => document.querySelector(".orders-detail-right .orders-detail-fields")?.textContent.includes("Fixture official carrier"),
    "new scoped shipment did not render");
  oldShipment.resolve(Response.json({ ...order, order_id: "200002", shipment: {
    ...shipmentDetails, details: { ...shipmentDetails.details, carrier_name: "Stale carrier" },
  } }));
  await new Promise(resolve => setTimeout(resolve, 20));
  assert(!document.querySelector(".orders-detail-right .orders-detail-fields")?.textContent.includes("Stale carrier"),
    "delayed result escaped the store selection guard");
  flushSync(() => document.querySelector('button[aria-label="关闭订单详情"]').click());
  exerciseImages = true;
  const testingThumbnail = "https://http2.mlstatic.com/D_700-I.jpg";
  select("订单店铺", "one");
  select("站点和物流模式", "MLB|remote");
  const imageField = searchInput();
  flushSync(() => {
    const nativeSetter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set;
    nativeSetter.call(imageField, "");
    imageField.dispatchEvent(new Event("input", { bubbles: true }));
  });
  order.order_items[0] = { ...order.order_items[0], item_id: "MLB700" };
  flushSync(() => submitSearch().click());
  await waitFor(() => imageRequests.length === 1, "new order did not start non-blocking image backfill");
  assert(document.querySelectorAll(".orders-id").length === 2, "image read blocked order rows");
  const staleImage = imageRequests.shift();
  select("订单店铺", "two");
  await waitFor(() => imageRequests.length === 1, "next store did not start independent image backfill");
  const matchingImage = imageRequests.shift();
  assert(staleImage.signal.aborted && staleImage.path.includes("/stores/one/") &&
    matchingImage.path.includes("/stores/two/"), "image work did not follow the store scope");
  staleImage.resolve(Response.json({ ...order, order_items: [{ ...order.order_items[0], image_url: "https://http2.mlstatic.com/stale.jpg" }] }));
  matchingImage.resolve(Response.json({ ...order, order_items: [{ ...order.order_items[0], image_url: testingThumbnail }] }));
  await waitFor(() => document.querySelectorAll(".orders-product-preview img").length === 2,
    "same-shop orders for one item did not share the image");
  assert([...document.querySelectorAll(".orders-product-preview img")].every(img => img.src === testingThumbnail) &&
    imageRequests.length === 0, "late image update or repeat item request escaped its scope");
  stage("order-image-backfill");
  // A user operation interrupts automatic images without changing the view.
  distinctImageItems = true;
  order.order_items[0] = { ...order.order_items[0], item_id: "MLB701" };
  flushSync(() => [...document.querySelectorAll(".orders-heading-actions button")].find(btn => btn.textContent === "刷新订单").click());
  await waitFor(() => imageRequests.length === 1, "new automatic image batch missing");
  const interrupted = imageRequests.shift();
  pauseOrderRefresh = true;
  flushSync(() => document.querySelector(".orders-id").click());
  await waitFor(() => document.querySelector(".orders-detail-summary") && !document.querySelector(".orders-detail-refresh").disabled,
    "order detail not ready for image interruption");
  flushSync(() => document.querySelector(".orders-detail-refresh").click());
  await waitFor(() => pausedRefreshes.length === 1 && interrupted.signal.aborted, "user refresh did not cancel images");
  interrupted.resolve(Response.json({ ...order, order_items: [{ ...order.order_items[0], image_url: "https://http2.mlstatic.com/interrupted.jpg" }] }));
  pausedRefreshes.shift()(Response.json(order));
  pauseOrderRefresh = false;
  await waitFor(() => imageRequests.length === 1, "automatic images did not resume on the same view");
  const resumed = imageRequests.shift();
  resumed.resolve(Response.json({ ...order, order_items: [{ ...order.order_items[0], image_url: testingThumbnail }] }));
  await waitFor(() => imageRequests.length === 1, "unattempted image was not processed after interruption");
  const remaining = imageRequests.shift();
  assert(decodeURIComponent(new URL(remaining.path, location.href).pathname).endsWith("/orders/103/image-refresh"),
    "remaining distinct item was not requested: " + remaining.path);
  remaining.resolve(Response.json({ error: "order_rate_limited" }, { status: 429 }));
  await waitFor(() => [...document.querySelectorAll(".orders-heading-actions button")].some(btn => btn.textContent === "补全本页主图"),
    "image batch did not stop after rate limit");
  await new Promise(resolve => setTimeout(resolve, 500));
  assert(imageRequests.length === 0, "rate-limited automatic batch retried itself");
  // Exercise actual layout and the visible money / Pack / review fields.
  flushSync(() => document.querySelector('button[aria-label="关闭订单详情"]').click());
  const tabs = document.querySelector(".orders-tabs");
  const originalWidth = tabs.style.width;
  for (const width of [1024, 1280, 1440]) {
    tabs.style.width = width + "px";
    const bounds = tabs.getBoundingClientRect();
    assert(getComputedStyle(tabs).flexWrap === "wrap" &&
      [...tabs.querySelectorAll("button")].every(btn => {
        const rect = btn.getBoundingClientRect();
        return rect.left >= bounds.left - 1 && rect.right <= bounds.right + 1;
      }), "order status toolbar overflow at " + width);
  }
  tabs.style.width = originalWidth;
  exerciseImages = false;
  order.pack_id = "920";
  order.sales_amount_usd = "22.59000003";
  order.order_items = [{ ...order.order_items[0], quantity: 2, image_url: testingThumbnail }];
  flushSync(() => [...document.querySelectorAll(".orders-heading-actions button")].find(btn => btn.textContent === "刷新订单").click());
  await waitFor(() => document.querySelectorAll(".orders-id").length === 2 &&
    [...document.querySelectorAll(".orders-id")].every(btn => btn.textContent === "920") &&
    document.querySelector(".orders-money")?.textContent === "USD 22.59", "Pack ID or rounded list sale missing");
  const packRows = [...document.querySelectorAll(".orders-id")].map(btn => btn.closest("tr"));
  assert(packRows.every(row => !row.textContent.includes("内部 Order ID：")) &&
    packRows[0].querySelector(".orders-product-meta").textContent.includes("2 件") &&
    packRows[0].querySelector(".orders-money").title.includes("22.59000003"), "Pack rows, exact sale tooltip or count incorrect");
  flushSync(() => packRows[0].querySelector(".orders-id").click());
  await waitFor(() => document.querySelector("#orders-detail-title")?.textContent === "920" &&
    document.querySelector(".orders-detail-summary strong")?.textContent === "USD 22.59" &&
    [...document.querySelectorAll(".orders-detail-right .orders-detail-fields button")].some(btn => btn.textContent.includes("102") && btn.textContent.includes("复制")),
    "detail must expose Pack and internal Order ID copy");
  assert(document.querySelector(".orders-detail-summary strong").title.includes("22.59000003"), "detail exact sale missing");
  flushSync(() => document.querySelector('button[aria-label="关闭订单详情"]').click());
  delete order.sales_amount_usd;
  order.order_items_review_required = true;
  order.order_items = [...order.order_items, { ...order.order_items[0] },
    { ...order.order_items[0], item_id: "MLB703", unit_price: "" }];
  flushSync(() => [...document.querySelectorAll(".orders-heading-actions button")].find(btn => btn.textContent === "刷新订单").click());
  await waitFor(() => document.querySelector(".orders-money")?.textContent === "待核实" &&
    document.querySelector(".orders-product-meta")?.textContent.includes("件数待核实"), "legacy review list must not show unverified total");
  flushSync(() => document.querySelector(".orders-id").click());
  await waitFor(() => document.querySelector(".orders-detail-summary strong")?.textContent === "待核实" &&
    document.querySelector(".orders-detail-block h3")?.textContent.includes("件数待核实") &&
    document.querySelector(".orders-alert")?.textContent.includes("无法确认是否重复") &&
    document.querySelectorAll(".orders-line-item").length === 3, "legacy review detail must retain all lines and withhold totals");
  const missingPrice = [...document.querySelectorAll(".orders-line-content span")]
    .find(span => span.textContent.includes("待核实 ×"));
  assert(missingPrice && !missingPrice.hasAttribute("title") &&
    !document.querySelector(".orders-detail-summary strong").hasAttribute("title"),
    "missing monetary values must not show an empty exact-money tooltip");
  // Finish the existing order detail scenario before exercising normal
  // document focus. An open native modal makes the rest of the page inert.
  flushSync(() => document.querySelector('button[aria-label="关闭订单详情"]').click());
  await waitFor(() => !document.querySelector("dialog[open]"), "order detail modal still open");
  const previousStore = document.querySelector('select[aria-label="订单店铺"]').value;
  const previousScope = document.querySelector('select[aria-label="站点和物流模式"]').value;
  renderShell("orders", false);
  assert(!document.querySelector(".desktop-toolbar-scope select"), "hidden order leaked scope");
  renderShell("orders", true);
  await waitFor(() => document.querySelector('.desktop-toolbar-scope select[aria-label="订单店铺"]'), "order scope did not recover");
  assert(document.querySelector('select[aria-label="订单店铺"]').value === previousStore &&
    document.querySelector('select[aria-label="站点和物流模式"]').value === previousScope, "order choice changed after settings");
  stage("toolbar-focus");
  // Actual sticky header and focus correction, not a mocked portal or CSS regex.
  const focusTarget = document.querySelector("#toolbar-focus-target");
  const header = document.querySelector(".desktop-toolbar");
  const focusGeometry = () => {
    const bounds = element => {
      const rect = element.getBoundingClientRect();
      return {top:rect.top,bottom:rect.bottom,left:rect.left,right:rect.right,width:rect.width,height:rect.height};
    };
    return {active:document.activeElement?.id || document.activeElement?.tagName,
      target:bounds(focusTarget),header:bounds(header),scrollY:window.scrollY,
      hasFocus:document.hasFocus(),modal:!!document.querySelector("dialog[open]")};
  };
  const focusTrace = [];
  const noteFocus = stage => focusTrace.push({stage,...focusGeometry()});
  window.fixtureToolbarFocusDiagnostic = () => focusTrace.slice();
  noteFocus("initial");
  // React's onFocusCapture only runs on a new focus transition. A previous
  // dialog can restore focus, so never rely on the fixture's current focus.
  if (document.activeElement === focusTarget) focusTarget.blur();
  noteFocus("before-scroll");
  assert(document.activeElement !== focusTarget, "focus fixture target already active");
  window.scrollTo(0, focusTarget.getBoundingClientRect().top + window.scrollY - 24);
  noteFocus("occluded");
  const assertToolbarHeight = () => {
    const bounds = header.getBoundingClientRect();
    const safeTop = parseFloat(getComputedStyle(document.documentElement).scrollPaddingTop);
    assert(getComputedStyle(header).boxSizing === "border-box" &&
      Math.abs(bounds.height - 48) < 0.5 && Math.abs(safeTop - 56) < 0.5 &&
      Math.abs(bounds.top - 8) < 0.5 && Math.abs(bounds.bottom - safeTop) < 0.5,
      "toolbar height/safe area mismatch: " + JSON.stringify({top: bounds.top, height: bounds.height, bottom: bounds.bottom, safeTop}));
  };
  assertToolbarHeight();
  assert(focusTarget.getBoundingClientRect().top < header.getBoundingClientRect().bottom, "focus fixture not occluded");
  assert(document.hasFocus(), "orders fixture document is not focused");
  // Native document capture precedes React's focusin capture; document
  // bubbling follows it. Observe both without intercepting the real handler.
  let focusEntered = false;
  const captureFocus = event => {
    if (event.target === focusTarget && event.isTrusted) {focusEntered = true; noteFocus("focusin-capture");}
  };
  const bubbleFocus = event => {
    if (event.target === focusTarget) noteFocus("focusin-bubble");
  };
  document.addEventListener("focusin", captureFocus, true);
  document.addEventListener("focusin", bubbleFocus);
  try {
    focusTarget.focus({preventScroll: true});
    noteFocus("after-focus");
  } finally {
    document.removeEventListener("focusin", captureFocus, true);
    document.removeEventListener("focusin", bubbleFocus);
  }
  assert(focusEntered, "focus fixture did not deliver a new native focusin");
  assert(document.hasFocus(), "orders fixture lost document focus during transition");
  assert(document.activeElement === focusTarget && focusTarget.getBoundingClientRect().top >= header.getBoundingClientRect().bottom,
    "focused business control hidden under toolbar: active=" + document.activeElement?.id + ", target=" + focusTarget.getBoundingClientRect().top + ", header=" + header.getBoundingClientRect().bottom);
  stage("toolbar-layout-and-task");
  window.scrollTo(0, 0);
  const shell = document.querySelector(".desktop-shell");
  const capsule = () => document.querySelector(".desktop-toolbar-scope").getBoundingClientRect();
  const assertToolbarBounds = width => {
    const bounds=header.getBoundingClientRect(), style=getComputedStyle(header);
    const innerLeft=bounds.left+parseFloat(style.paddingLeft)+parseFloat(style.borderLeftWidth);
    const innerRight=bounds.right-parseFloat(style.paddingRight)-parseFloat(style.borderRightWidth);
    const task=document.querySelector(".desktop-toolbar-task").getBoundingClientRect();
    const trigger=document.querySelector(".background-task-trigger").getBoundingClientRect();
    assert(!document.querySelector(".desktop-toolbar-actions")&&!header.textContent.includes("店铺管理"),"global toolbar still exposes store management or an empty slot");
    assert(capsule().left>=innerLeft-1 && capsule().right<=task.left+1 && task.right<=innerRight+1 && trigger.left>=task.left-1 && trigger.right<=innerRight+1,
      "toolbar collision/overflow at "+width);
  };
  const oldNick=stores[0].nickname;
  await updateStoreDisplayName("one","自定义主店");
  await waitFor(()=>document.querySelector('select[aria-label="订单店铺"] option[value="one"]')?.textContent.includes("自定义主店"),"alias did not refresh the live selector");
  assert(stores[0].nickname===oldNick,"alias overwrote official name");
  await updateStoreDisplayName("one","");
  await waitFor(()=>document.querySelector('select[aria-label="订单店铺"] option[value="one"]')?.textContent.includes(oldNick),"alias reset did not refresh selector");
  stores[0].nickname="Long store name ".repeat(12);
  await listStores(true);
  for (const width of [780, 1000, 1001, 1440]) {
    shell.style.width = width + "px";
    shell.dataset.sidebarCollapsed = String(width <= 1000);
    shell.dataset.windowNarrow = String(width <= 1000);
    renderShell("orders", true, false);
    const emptyWidth = capsule().width;
    assert(document.querySelector(".background-task-trigger").getBoundingClientRect().width <= 33,"idle must be icon only");
    assertToolbarHeight();
    assertToolbarBounds(width);
    renderShell("orders", true, true);
    assertToolbarHeight();
    const scopeSelects = [...document.querySelectorAll(".desktop-toolbar-scope select")];
    assert(scopeSelects.length === 2, "order store/site selectors missing from the shared toolbar");
    for (const control of scopeSelects) {
      const style = getComputedStyle(control);
      assert(style.height === "30px" && style.borderTopLeftRadius === "999px" &&
        style.borderTopRightRadius === "999px" && style.borderTopWidth === "0px",
        "order store/site selectors must share rounded toolbar geometry: " + JSON.stringify({
          height: style.height, radius: style.borderTopLeftRadius, border: style.borderTopWidth,
        }));
    }
    assertToolbarBounds(width);
    assert(emptyWidth >= capsule().width && capsule().width > 180, "scope squeezed at " + width);
    const trigger=document.querySelector(".background-task-trigger");
    assert(trigger.textContent.includes("62%"),"real progress missing");
    flushSync(()=>trigger.click());
    const panel=document.querySelector(".background-task-popover");
    const rect=panel.getBoundingClientRect(), bounds=header.getBoundingClientRect();
    assert(rect.left>=bounds.left-1&&rect.right<=bounds.right+1&&rect.top>=bounds.bottom-1&&rect.bottom<=innerHeight+1,"popover escaped toolbar/viewport "+width);
    assert(document.activeElement===panel.querySelector(".background-task-close"),"open focus missing");
    assert(panel.querySelector('[role="progressbar"][aria-valuenow="62"]'),"popover real progress missing");
    flushSync(()=>document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true})));
    assert(!document.querySelector(".background-task-popover")&&document.activeElement===trigger,"escape focus restore");

  }
  stores[0].nickname=oldNick;
  await listStores(true);
  renderShell("orders", true, true);
  shell.style.width = "";
  const trigger=()=>document.querySelector(".background-task-trigger");
  flushSync(()=>taskStore.publish([{...backgroundSample,progress:null}]));
  assert(!trigger().textContent.includes("%"),"unknown progress invented");
  flushSync(()=>taskStore.publish([backgroundSample,{...backgroundSample,id:"other",status:"waiting",progress:.9}]));
  assert(trigger().textContent.includes("2 项")&&!trigger().textContent.includes("%"),"multi-task fabricated aggregate");
  flushSync(()=>taskStore.markStale());
  assert(!trigger().textContent.includes("%")&&trigger().getAttribute("aria-label").includes("待刷新"),"stale snapshot mislabeled");
  flushSync(()=>trigger().click());
  assert(document.querySelector(".background-task-stale")&&!document.querySelector(".background-task-popover [role=progressbar]"),"stale panel pretends live");
  flushSync(()=>document.querySelector("#toolbar-focus-target").dispatchEvent(new PointerEvent("pointerdown",{bubbles:true})));
  assert(!document.querySelector(".background-task-popover"),"outside click did not close");
  flushSync(()=>{taskStore.publish([backgroundSample]);toast.info("即时反馈",{id:"fixture",duration:5000});});
  assert(document.querySelector(".background-task-island").dataset.compact==="true","Ding transient competes with long capsule");
  flushSync(()=>toast.dismiss("fixture",{immediate:true}));
  await waitFor(()=>trigger().textContent.includes("62%"),"durable progress did not restore after exit");
  flushSync(()=>trigger().click());
  const nav=[...document.querySelectorAll(".background-task-popover button")].find(b=>b.textContent==="已刊登商品");
  flushSync(()=>nav.click());
  assert(listingNav===1&&!document.querySelector(".background-task-popover"),"listing navigation contract");
  renderShell("orders", true, false);
  stage("listing-sync-and-pagination");
  // Real listing editor and real draft guard: cancel must restore the
  // controlled store and site selectors without dropping dirty data.
  for (const item of stores) { item.status = "connected"; item.token_expires_at = new Date(Date.now() + 86400000).toISOString(); }
  await listStores(true);
  catalogPaginationFixture=true;
  catalogParentState="idle";catalogChildState="idle";
  renderShell("published", true);
  await waitFor(() => document.querySelector(".published-cover-button:not(:disabled)"), "published fixture not loaded");
  const catalogButton=(title)=>[...document.querySelectorAll("button")].find(b=>b.textContent===title&&!b.closest("[hidden]"));
  const initBar=()=>document.querySelector(".published-init-bar"),scopeBar=()=>document.querySelector(".published-scope-bar");
  const bothCompact=()=>initBar()?.classList.contains("is-compact")&&scopeBar()?.classList.contains("is-compact");
  await waitFor(()=>catalogButton("开始全店同步")&&!catalogButton("开始全店同步").disabled&&bothCompact()&&scopeBar().textContent.includes("暂无"),"idle sync not compact");
  assert(!document.querySelector(".published-initialization-sites")&&!scopeBar().querySelector("[role=progressbar]"),"idle detail cards rendered");
  const originalCatalogStore=document.querySelector('select[aria-label="刊登店铺"]').value;
  catalogPages.length=0;
  catalogParentState="completed";catalogChildState="completed";
  select("刊登店铺",originalCatalogStore==="one"?"two":"one");
  await waitFor(()=>catalogButton("查看初始化详情")&&catalogButton("查看同步详情")&&document.querySelector(".product-pagination")?.textContent.includes("共 2 页"),"initial completed detail not compact");
  assert(bothCompact()&&initBar().textContent.includes("部分响应 1")&&scopeBar().textContent.includes("部分响应 1")&&!document.querySelector(".published-initialization-sites"),"completed partial silently hidden or expanded");
  flushSync(()=>catalogButton("查看初始化详情").click());
  assert(document.querySelector(".published-initialization-sites"),"completed details not expandable");
  flushSync(()=>catalogButton("收起初始化详情").click());
  flushSync(()=>catalogButton("查看同步详情").click());
  assert(scopeBar().querySelector("[role=progressbar]"),"scope detail not expandable");
  flushSync(()=>catalogButton("收起同步详情").click());
  assert(bothCompact()&&!document.querySelector(".published-initialization-sites")&&!scopeBar().querySelector("[role=progressbar]")&&catalogInitPosts===0,"collapse changed durable task or left details open");
  const summaryLayout=document.querySelector(".published-sync-layout");
  summaryLayout.style.width="1100px";
  const a=initBar().getBoundingClientRect(),b=scopeBar().getBoundingClientRect();
  assert(Math.abs(a.top-b.top)<2&&Math.max(a.height,b.height)<=54,"compact summaries unnecessarily wrapped or tall: "+JSON.stringify([a,b]));
  summaryLayout.style.width="360px";
  assert(initBar().scrollWidth<=initBar().clientWidth+1&&scopeBar().scrollWidth<=scopeBar().clientWidth+1,"compact summary overflow on narrow screen");
  summaryLayout.style.width="";
  assert(catalogPages.filter(p=>p.count).length===1,"initial completed scope counted twice");
  select("刊登站点和物流模式","MLB:fulfillment");
  await waitFor(()=>catalogPages.some(p=>p.scope==="fulfillment"&&p.count)&&document.querySelector(".product-pagination")?.textContent.includes("共 2 页")&&!document.querySelector(".product-pagination")?.textContent.includes("上次核实"),"settled scope switch did not count once");
  assert(catalogPages.filter(p=>p.count).length===2,"settled scope switch counted twice");
  catalogParentState="running";catalogChildState="running";
  select("刊登店铺",originalCatalogStore);
  await waitFor(()=>initBar().querySelector("[role=progressbar]")&&scopeBar().querySelector("[role=progressbar]"),"running summaries must expand");
  catalogParentState="completed";catalogChildState="completed";
  await new Promise(resolve=>setTimeout(resolve,3100));
  await waitFor(()=>bothCompact()&&catalogButton("查看初始化详情")&&catalogButton("查看同步详情"),"running to completed not auto compact");
  catalogParentState="needs_review";catalogChildState="needs_review";
  select("刊登店铺",originalCatalogStore==="one"?"two":"one");
  await waitFor(()=>!initBar().classList.contains("is-compact")&&!scopeBar().classList.contains("is-compact")&&initBar().textContent.includes("等待人工核实")&&scopeBar().textContent.includes("等待核实"),"review state or actions concealed");
  catalogParentState="failed";catalogChildState="running";
  select("刊登店铺",originalCatalogStore);
  await waitFor(()=>initBar().textContent.includes("初始化有站点失败")&&!initBar().classList.contains("is-compact")&&scopeBar().querySelector("[role=progressbar]"),"failed initialization concealed");
  assert(catalogInitPosts===0,"status observation dispatched an unexpected POST");
  select("刊登站点和物流模式","MLB:fulfillment");
  await waitFor(()=>scopeBar().querySelector("[role=progressbar]"),"new scope active details absent");
  select("刊登站点和物流模式","MLB:remote");
  await waitFor(()=>catalogPages.some(p=>p.state==="running"&&p.count)&&document.querySelector(".product-pagination")?.textContent.includes("上次核实"),"new active scope not stale");
  flushSync(()=>catalogButton("末页").click());
  await waitFor(()=>catalogPages.some(p=>p.offset===20&&p.count)&&document.querySelector(".product-pagination")?.textContent.includes("第 2 页 / 共 2 页"),"last-page jump did not request actual offset/count");
  assert(document.querySelector(".product-pagination")?.textContent.includes("上次核实"),"active sync made the count appear current");
  const beforeTerminal=catalogPages.filter(p=>p.count).length;
  catalogCountFailure=true;
  catalogChildState="failed";
  await new Promise(resolve=>setTimeout(resolve,2050));
  await waitFor(()=>catalogButton("重新读取商品列表")&&!catalogButton("重新读取商品列表").disabled,"failed terminal count did not surface read failure");
  assert(!scopeBar().classList.contains("is-compact")&&scopeBar().textContent.includes("同步失败"),"failed scope concealed");
  assert(catalogPages.filter(p=>p.count).length===beforeTerminal+1&&document.querySelector(".product-pagination")?.textContent.includes("21 项（上次核实）"),
    "failed terminal count must be attempted once and preserve stale total");
  catalogCountFailure=false;
  flushSync(()=>catalogButton("重新读取商品列表").click());
  await waitFor(()=>document.querySelector(".product-pagination")?.textContent.includes("22 项")&&!document.querySelector(".product-pagination")?.textContent.includes("上次核实"),"manual count retry did not establish fresh total");
  assert(catalogPages.filter(p=>p.count).length===beforeTerminal+2,"unexpected additional count");
  flushSync(()=>catalogButton("首页").click());
  await waitFor(()=>document.querySelector(".product-pagination")?.textContent.includes("第 1 页 / 共 2 页"),"return to first page");
  const beforeShrink=catalogPages.filter(p=>p.count).length;
  catalogOverrideTotal=1;catalogFallbackFailure=true;
  flushSync(()=>catalogButton("末页").click());
  await waitFor(()=>catalogButton("重新读取商品列表")&&!catalogButton("重新读取商品列表").disabled,"fallback failure not shown");
  assert(catalogPages.filter(p=>p.count).length===beforeShrink+1&&catalogPages.at(-1).offset===0&&!catalogPages.at(-1).count,
    "out-of-range fallback repeated exact count");
  assert(document.querySelector(".product-pagination")?.textContent.includes("1 项（上次核实）"),"fallback failure discarded count evidence");
  catalogOverrideTotal=null;catalogFallbackFailure=false;
  flushSync(()=>catalogButton("重新读取商品列表").click());
  await waitFor(()=>document.querySelector(".product-pagination")?.textContent.includes("22 项")&&!document.querySelector(".product-pagination")?.textContent.includes("上次核实"),"fallback retry did not restore exact total");
  flushSync(()=>catalogButton("末页").click());
  await waitFor(()=>document.querySelector(".product-pagination")?.textContent.includes("第 2 页")&&!catalogButton("首页").disabled,"restore second page");
  catalogPaginationFixture=false;
  flushSync(()=>catalogButton("首页").click());
  await waitFor(()=>document.querySelector(".product-pagination")?.textContent.includes("总页数待核实"),"omitted old API total fabricated");
  stage("listing-search");
  // Search submits to the selected server scope, not just the loaded gallery.
  const listingSearchInput=()=>document.querySelector('input[aria-label="搜索本站点全部商品"]');
  const searchFor=async q=>{
    const field=listingSearchInput();
    flushSync(()=>{Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,"value").set.call(field,q);field.dispatchEvent(new Event("input",{bubbles:true}));});
    flushSync(()=>catalogButton("搜索").click());
    await waitFor(()=>listingSearchRequests.at(-1)?.q===q&&!catalogButton("搜索").disabled,"search did not dispatch");
  };
  await searchFor("MLB999");
  await waitFor(()=>document.querySelector(".published-gallery-card")?.textContent.includes("Cached remote item")&&document.querySelector(".product-pagination")?.textContent.includes("1 项"),"cached ID beyond original page not found");
  flushSync(()=>catalogButton("按 SKU 查找同名编码").click());
  await waitFor(()=>listingSearchRequests.at(-1)?.q==="sku:MLB999"&&document.querySelector(".published-gallery-card")?.textContent.includes("Same code SKU"),"ID-shaped SKU search lost");
  await searchFor("SKU");
  await waitFor(()=>document.querySelector(".product-pagination")?.textContent.includes("21 项")&&!catalogButton("下一页").disabled,"search matching page count");
  flushSync(()=>catalogButton("下一页").click());
  await waitFor(()=>listingSearchRequests.at(-1)?.q==="SKU"&&listingSearchRequests.at(-1)?.offset===20&&document.querySelector(".published-gallery-card")?.textContent.includes("Fixture SKU 20"),"search pagination lost query");
  await searchFor("no-match");
  await waitFor(()=>document.body.textContent.includes("本站点已保存商品中没有匹配项"),"empty search result not displayed");
  assert(listingSearchInput()&&listingSearchRequests.at(-1)?.offset===0,"new search did not reset page");
  flushSync(()=>catalogButton("清空搜索").click());
  await waitFor(()=>document.querySelector(".published-gallery-card")?.textContent.includes("Fixture listing")&&!listingSearchInput().value&&!document.querySelector(".published-cover-button")?.disabled,"clear did not restore scope page");
  await searchFor("legacy-search");
  await waitFor(()=>catalogButton("重新读取商品列表")&&!catalogButton("重新读取商品列表").disabled,"old API echo not rejected");
  assert(!document.body.textContent.includes("Must not show"),"legacy ignored query was shown as match");
  await searchFor("slow-search");
  await waitFor(()=>pendingListingSearches.length===1,"slow search not dispatched");
  const oldQuery=pendingListingSearches.shift();
  await searchFor("MLB999");
  await waitFor(()=>document.querySelector(".published-gallery-card")?.textContent.includes("Cached remote item")&&oldQuery.signal.aborted,"query change did not cancel stale request");
  oldQuery.resolve(Response.json({items:[{id:"MLBSTALE",title:"Old keyword result"}],search_query:"slow-search",total:1,has_more:false}));
  await new Promise(resolve=>setTimeout(resolve,50));
  assert(!document.body.textContent.includes("Old keyword result"),"late keyword overwrote current search");
  await searchFor("slow-scope");
  await waitFor(()=>pendingListingSearches.length===1,"slow scope search not dispatched");
  const oldScope=pendingListingSearches.shift();
  select("刊登站点和物流模式","MLB:fulfillment");
  await waitFor(()=>oldScope.signal.aborted&&!listingSearchInput().value&&document.querySelector(".published-cover-button:not(:disabled)"),"scope switch did not clear/cancel search");
  oldScope.resolve(Response.json({items:[{id:"MLBSTALE",title:"Old scope result"}],search_query:"slow-scope",total:1,has_more:false}));
  await new Promise(resolve=>setTimeout(resolve,50));
  assert(!document.body.textContent.includes("Old scope result"),"late scope response overwritten");
  catalogPaginationFixture=true;catalogChildState="running";catalogParentState="running";
  select("刊登站点和物流模式","MLB:remote");
  await waitFor(()=>scopeBar().querySelector("[role=progressbar]"),"active sync fixture missing");
  await searchFor("SKU");
  await waitFor(()=>document.querySelector(".product-pagination")?.textContent.includes("21 项")&&!catalogButton("下一页").disabled,"active search not ready");
  const beforeProgress=listingSearchRequests.length;
  catalogChildProcessed++;
  await new Promise(resolve=>setTimeout(resolve,2200));
  assert(listingSearchRequests.length===beforeProgress,"active sync progress repeated expensive search");
  catalogPaginationFixture=false;catalogChildState="failed";catalogParentState="failed";
  flushSync(()=>catalogButton("清空搜索").click());
  await waitFor(()=>document.querySelector(".published-cover-button:not(:disabled)")&&!listingSearchInput().value,"clear pending search");
  assert(catalogInitPosts===0,"search dispatched unexpected sync");
  stage("listing-editor-and-import");
  const chooseView = text => flushSync(() => [...document.querySelectorAll(".published-browser-toolbar label")]
    .find(label => label.textContent.trim() === text).querySelector("input").click());
  chooseView("刊登视图");
  const listingRow = document.querySelector('.published-wall[data-layout="rows"] .published-cover-button');
  assert(["MLB123", "USD 12.00", "库存 10", "在售 · 平台警告"].every(value => listingRow?.textContent.includes(value)), "cached listing row missing");
  chooseView("图片墙");
  assert(document.querySelector('.published-wall[data-layout="grid"] .published-cover-button'), "listing gallery missing");
  chooseView("家族视图");
  // Resume regular legacy fixture for the remaining interaction regressions.

  assert(document.querySelectorAll('select[aria-label="刊登店铺"]').length === 1 &&
    !document.querySelector(".published-top-filters select"), "duplicate published scope");
  flushSync(() => document.querySelector(".published-cover-button").click());
  await waitFor(() => document.querySelector("textarea.published-edit-textarea"), "listing editor not mounted");
  const platformState=()=>document.querySelector(".published-state");
  assert(platformState()?.textContent.includes("在售 · 平台警告") && !platformState().hasAttribute("title") &&
    !document.querySelector(".published-detail-header").textContent.includes("子状态"), "expected localized platform status only");
  const retryDescription=()=>[...document.querySelectorAll("button")].find(b=>b.textContent==="仅重试描述读取");
  await waitFor(()=>retryDescription(),"description read failure not independently retryable");
  assert(platformState()?.textContent.includes("在售"),"description read failure changed platform status");
  flushSync(()=>retryDescription().click());
  await waitFor(()=>lifecycleDescriptionRequests.length===2&&!retryDescription(),"description retry did not resolve");
  assert(platformState()?.textContent.includes("在售")&&lifecycleDescriptionRequests.every(req=>req.method==="GET"&&req.site==="MLB"&&req.logistic==="remote"),"retry was not isolated to exact item read");
  const importButton=()=>[...document.querySelectorAll("button")].find(b=>b.textContent==="导入产品库");
  await waitFor(()=>importButton()&&!importButton().disabled,"import draft action missing");
  flushSync(()=>importButton().click());
  await waitFor(()=>document.body.textContent.includes("不会重复导入"),"uncertain import recovery missing");
  assert(!document.querySelector('[role="alert"]').textContent.includes("。。"),"duplicate punctuation");
  flushSync(()=>importButton().click());
  await waitFor(()=>document.querySelector('[role="alert"]')?.textContent==="来源店铺或站点授权尚未核实。","known authorization error should give exact Chinese guidance");
  flushSync(()=>importButton().click());
  await waitFor(()=>document.body.textContent.includes("已存在草稿，未覆盖人工修改"),"same source import readback missing");
  const readDraft=[...document.querySelectorAll("button")].find(b=>b.textContent==="查看草稿");
  flushSync(()=>readDraft.click());
  assert(openedDraft==="imported-draft"&&importRequests.length===3&&
    importRequests[0].method==="POST"&&importRequests[0].body.site_id==="MLB"&&
    JSON.stringify(importRequests[0])===JSON.stringify(importRequests[1])&&JSON.stringify(importRequests[0])===JSON.stringify(importRequests[2]),"retry did not retain exact source or open prior draft");
  const editor = document.querySelector("textarea.published-edit-textarea");
  flushSync(() => {
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set.call(editor, "Unsaved listing title");
    editor.dispatchEvent(new Event("input", {bubbles: true}));
  });
  let prompts = 0;
  const oldConfirm = window.answerConfirmation;
  window.answerConfirmation = () => { prompts++; return false; };
  const listingStore = document.querySelector('select[aria-label="刊登店铺"]');
  const listingSite = document.querySelector('select[aria-label="刊登站点和物流模式"]');
  for (const control of [listingStore, listingSite]) {
    const style = getComputedStyle(control);
    assert(style.height === "30px" && style.minHeight === "30px" && style.minWidth === "0px" &&
      style.borderTopWidth === "0px" && style.borderTopLeftRadius === "999px" &&
      style.backgroundColor === "rgba(0, 0, 0, 0)",
      "published scope Select must preserve compact dynamic-island geometry");
  }
  const initialStore = listingStore.value, initialSite = listingSite.value;
  select("刊登店铺", initialStore === "one" ? "two" : "one");
  await waitFor(()=>prompts===1&&document.activeElement===listingStore,"store confirmation missing");
  select("刊登站点和物流模式", "MLB:fulfillment");
  await waitFor(()=>prompts===2&&document.activeElement===listingSite,"site confirmation missing");
  assert(prompts === 2 && listingStore.value === initialStore && listingSite.value === initialSite &&
    editor.value === "Unsaved listing title", "cancelled listing change lost scope or draft");
  renderShell("published", false);
  assert(!document.querySelector(".desktop-toolbar-scope select"), "hidden listing leaked scope");
  renderShell("published", true);
  await waitFor(() => document.querySelector('select[aria-label="刊登店铺"]'), "listing scope did not recover");
  assert(document.querySelector('select[aria-label="刊登店铺"]').value === initialStore &&
    document.querySelector("textarea.published-edit-textarea") === editor && editor.value === "Unsaved listing title",
    "listing scope or draft lost after settings");
  // A server snapshot changed by device B must not touch device A's dirty
  // listing on window focus. Only a newly started workspace imports it.
  assert(cloudSiteReads === 1, "site preference should load once after sign-in");
  cloudHiddenSites = [{ store_id: initialStore, site_id: initialSite.split(":")[0] }];
  window.dispatchEvent(new Event("focus"));
  await new Promise(resolve => setTimeout(resolve, 30));
  assert(cloudSiteReads === 1 && document.querySelector("textarea.published-edit-textarea") === editor &&
    editor.value === "Unsaved listing title", "cloud update on focus discarded the active draft");
  window.answerConfirmation = oldConfirm;
  siteSession++;
  cloudSiteUnavailable = true;
  renderShell("published", true);
  await waitFor(() => [...document.querySelectorAll('[role="status"]')].some(el => el.textContent.includes("云端站点设置暂不可用")), "missing explicit cloud fallback");
  const siteRetry = [...document.querySelectorAll("button")].find(btn => btn.textContent === "重试" && btn.closest(".store-note"));
  assert(siteRetry && cloudSiteReads === 2, "new session did not attempt its own cloud read");
  cloudSiteUnavailable = false;
  flushSync(() => siteRetry.click());
  await waitFor(() => {
    const control = document.querySelector('select[aria-label="刊登站点和物流模式"]');
    return control?.options.length > 0 && ![...control.options].some(option => option.value === initialSite);
  }, "restart and explicit retry did not apply the cloud snapshot");
  assert(cloudSiteReads === 3, "startup retry must read the snapshot once");
  stage("store-preferences");
  // All hidden must explain the empty choice without removing history.
  cloudHiddenSites = [...new Set(markets.map(m => m.site_id))].map(site_id => ({ store_id: initialStore, site_id }));
  siteSession++;
  renderShell("orders", true);
  await waitFor(()=>document.querySelector('select[aria-label="订单店铺"]')?.options.length>1,"order stores unavailable");
  select("订单店铺",initialStore);
  await waitFor(() => document.querySelector(".orders-page")?.textContent.includes("仍可查看全部站点的历史订单。"), "all-hidden order scope lacked recovery");
  const hiddenSiteSelect = document.querySelector('select[aria-label="站点和物流模式"]');
  assert(hiddenSiteSelect?.options.length === 1 && hiddenSiteSelect.value === "all" && storeSettingsButton(),
    "all-hidden preference removed the history scope or settings recovery");
  renderShell("stores", true);
  await waitFor(() => document.querySelectorAll(".store-card").length === 2, "store rows missing");
  const [firstStoreRow, secondStoreRow] = document.querySelectorAll(".store-card");
  flushSync(() => { firstStoreRow.open = true; secondStoreRow.open = true; });
  const performanceButton = row => Array.from(row.querySelectorAll("button")).find(b=>b.textContent.includes("同步绩效 / 额度"));
  assert(performanceReads.length===0 && !performanceButton(firstStoreRow).disabled && !performanceButton(secondStoreRow).disabled,"performance should be manual for connected verified stores");
  flushSync(()=>performanceButton(secondStoreRow).click());
  await waitFor(()=>secondStoreRow.textContent.includes("不限额 · 已使用 3"),"manual store performance result missing");
  assert(performanceReads.length===1 && performanceReads[0].pathname==="/api/v1/stores/two/performance" && performanceReads[0].method==="GET" && !firstStoreRow.textContent.includes("不限额 · 已使用 3"),"performance scope crossed stores or repeated GET");
  const toggles=()=>firstStoreRow.querySelectorAll(".store-operation-toggle");
  await waitFor(()=>toggles().length===4&&toggles()[1].getAttribute("aria-pressed")==="true"&&toggles()[2].getAttribute("aria-pressed")==="false"&&toggles()[3].getAttribute("aria-pressed")==="true","operation settings did not read cloud fields");
  flushSync(()=>toggles()[1].click());
  await waitFor(()=>operationWrites.length===1&&toggles()[1].getAttribute("aria-pressed")==="false","message setting not saved");
  assert(toggles()[0].getAttribute("aria-pressed")==="true"&&operationWrites[0].setting==="messages"&&stores[1].messages_enabled,"message switch changed other state");
  const confirmOperation=window.answerConfirmation;window.answerConfirmation=()=>true;
  flushSync(()=>toggles()[0].click());
  await waitFor(()=>operationWrites.length===2&&toggles()[0].getAttribute("aria-pressed")==="false","whole store pause not saved");
  assert(toggles()[1].getAttribute("aria-pressed")==="false"&&stores[1].operations_enabled,"store pause affected other store or message selection");
  assert(performanceButton(firstStoreRow).disabled && !performanceButton(secondStoreRow).disabled && performanceReads.length===1,"paused store must not fetch performance or affect other store");
  flushSync(()=>toggles()[0].click());
  await waitFor(()=>operationWrites.length===3&&toggles()[0].getAttribute("aria-pressed")==="true","store resume not saved");
  assert(toggles()[1].getAttribute("aria-pressed")==="false","resume overwrote stored message preference");
  flushSync(()=>toggles()[1].click());
  await waitFor(()=>operationWrites.length===4&&toggles()[1].getAttribute("aria-pressed")==="true","message resume not saved");
  flushSync(()=>toggles()[2].click());
  await waitFor(()=>operationWrites.length===5&&toggles()[2].getAttribute("aria-pressed")==="true","read-only protection not saved");
  assert(toggles()[3].getAttribute("aria-pressed")==="true"&&stores[1].read_only_protection===false&&operationWrites[4].setting==="read_only","read-only overwrote another setting");
  flushSync(()=>toggles()[3].click());
  await waitFor(()=>operationWrites.length===6&&toggles()[3].getAttribute("aria-pressed")==="false","publication permission not saved");
  assert(toggles()[2].getAttribute("aria-pressed")==="true"&&stores[1].publication_enabled,"publication switch changed other protection");
  flushSync(()=>toggles()[2].click());
  await waitFor(()=>operationWrites.length===7&&toggles()[2].getAttribute("aria-pressed")==="false","read-only protection not cleared");
  assert(toggles()[3].getAttribute("aria-pressed")==="false","clearing read-only must not enable publication");
  flushSync(()=>toggles()[3].click());
  await waitFor(()=>operationWrites.length===8&&toggles()[3].getAttribute("aria-pressed")==="true","publication permission not restored");
  window.answerConfirmation=confirmOperation;
  const siteButton = row => row.querySelector(".store-site-chip");
  holdSiteWrite = true;
  flushSync(() => siteButton(firstStoreRow).click());
  await waitFor(() => pendingSiteFailure, "first store write did not dispatch");
  const responseWhenBusy = await sitePrefs.setVisible("two", "MLM", false);
  assert(responseWhenBusy === "busy" && cloudSiteWrites.length === 1, "busy write was sent or reported as unknown");
  holdSiteWrite = false;
  pendingSiteFailure(new TypeError("synthetic transport failure"));
  await waitFor(() => firstStoreRow.textContent.includes("未能确认云端保存") && !siteButton(secondStoreRow).disabled,
    "uncertain write did not isolate its recovery to the failed store");
  assert(siteButton(firstStoreRow).disabled, "uncertain store allowed another write before readback");
  flushSync(() => siteButton(secondStoreRow).click());
  await waitFor(() => cloudSiteWrites.length === 2 && !siteButton(secondStoreRow).disabled, "the other store could not save");
  assert(firstStoreRow.textContent.includes("未能确认云端保存"), "saving the other store cleared the first store's warning");
  const previousSiteState = siteButton(secondStoreRow).getAttribute("aria-pressed");
  denySiteWrite = true;
  flushSync(() => siteButton(secondStoreRow).click());
  await waitFor(() => secondStoreRow.textContent.includes("登录已过期，本次未保存") && !siteButton(secondStoreRow).disabled,
    "two definitive 401 responses were treated as an unknown save");
  assert(cloudSiteWrites.length === 4 && window.fixtureSessionRejections === 1 &&
    siteButton(secondStoreRow).getAttribute("aria-pressed") === previousSiteState &&
    siteButton(firstStoreRow).disabled && firstStoreRow.textContent.includes("未能确认云端保存"),
    "expired session changed preferences, retried too many times, or cleared an independent uncertain write");
  denySiteWrite = false;
  // The real listing renderer must not confuse cloud store pause with an updater.
  cloudHiddenSites=[];siteSession++;
  stores[0].operations_enabled=false;
  stores[0].status="connected";
  renderShell("published",true);
  await listStores(true);
  await waitFor(()=>document.querySelector('select[aria-label="刊登店铺"]'),"listing shop selector missing");
  if(document.querySelector('select[aria-label="刊登店铺"]').value!==stores[0].id) select("刊登店铺",stores[0].id);
  await waitFor(()=>document.querySelector(".published-page")?.textContent.includes("店铺已停用")&&document.querySelector('select[aria-label="刊登站点和物流模式"]')?.value,"paused listing scoped status missing");
  assert(!document.body.textContent.includes("正在启动更新安装"),"paused store incorrectly reported updater");
  stores[0].operations_enabled=true;
  await listStores(true);
  renderShell("published", true);
  // Empty states must provide a direct action without restoring the global shortcut.
  for (const item of stores) item.status="disconnected";
  await listStores(true);
  await waitFor(()=>document.querySelector(".published-empty")?.textContent.includes("暂无已连接店铺")&&storeSettingsButton(),"published empty recovery missing");
  flushSync(()=>storeSettingsButton().click());
  assert(storeSettingsNav===4,"published empty action did not navigate");
  stores[0].status="connected"; stores[0].marketplaces_status="unverified";
  await listStores(true);
  await waitFor(()=>document.querySelector(".published-empty")?.textContent.includes("尚无已验证的站点")&&storeSettingsButton(),"published no-site recovery missing");
  flushSync(()=>storeSettingsButton().click());
  assert(storeSettingsNav===5,"published no-site action did not navigate");
  renderShell("orders",true);
  await waitFor(()=>document.querySelector(".orders-empty")&&storeSettingsButton(),"order empty recovery missing");
  flushSync(()=>storeSettingsButton().click());
  assert(storeSettingsNav===6,"order empty action did not navigate");
  stage("listing-binding-restore");
  stores[0].marketplaces_status="verified";
  await listStores(true);
  cloudHiddenSites=[];
  siteSession++;
  catalogPaginationFixture=true;catalogParentState="running";catalogChildState="running";
  renderShell("published", true);
  await waitFor(()=>document.querySelector('select[aria-label="刊登店铺"]')?.value&&
    document.querySelector(".published-cover-button:not(:disabled)")&&scopeBar()?.querySelector("[role=progressbar]"),
    "original binding fixture did not load");
  const remappedStore=stores.find(item=>item.id===document.querySelector('select[aria-label="刊登店铺"]').value);
  const oldMarkets=remappedStore.marketplaces;
  const beforeRemap=document.querySelector(".published-cover-button");
  remappedStore.marketplaces=oldMarkets.map(market=>({...market,user_id:"987654321"}));
  catalogParentState="running";catalogScopesChanged=true;
  await listStores(true);
  await waitFor(()=>catalogButton("按新站点继续同步")&&!catalogButton("按新站点继续同步").disabled,
    "archived running task disabled current-site recovery");
  await waitFor(()=>document.querySelector(".published-cover-button")&&document.querySelector(".published-cover-button")!==beforeRemap,
    "old marketplace seller's loaded view remained mounted");
  flushSync(()=>catalogButton("按新站点继续同步").click());
  await waitFor(()=>catalogInitPosts===1&&catalogButton("初始化中")?.disabled,"remapped initialization did not resume exactly once");
  root.unmount();
  } else {
  document.documentElement.classList.add("una-desktop-toolbar-document");
  window.scrollTo(0,0);
  stage("monitor-and-ding");
  // Actual Monitor + existing renderer + toolbar in a separate authenticated
  // workspace. Only network replies and poll scheduling are controlled.
  const monitorRoot=createRoot(document.querySelector("main"));
  const monitorRequests=[], pollTimers=new Map();
  const oldFetch=window.fetch,oldSetTimeout=window.setTimeout,oldClearTimeout=window.clearTimeout;
  let timerId=1000000;
  window.setTimeout=(fn,delay,...args)=>{
    if(fn?.name==="poll"&&(delay===2000||delay===5000)){const id=++timerId;pollTimers.set(id,fn);return id;}
    return oldSetTimeout(fn,delay,...args);
  };
  window.clearTimeout=id=>pollTimers.delete(id)||oldClearTimeout(id);
  window.fetch=(path,options)=>{
    if(new URL(path,location.href).pathname!=="/api/v1/stores/listing-sync-tasks")return oldFetch(path,options);
    return new Promise((resolve,reject)=>monitorRequests.push({resolve,reject,signal:options.signal}));
  };
  const makeTask=(id,over={})=>({id,run_id:"parent",run_total_scopes:2,store_id:"store",store_nickname:"监控测试店铺",site_id:id,
    logistic_type:"remote",state:"running",total:100,discovered:100,scan_complete:true,processed:24,saved:20,partial:2,skipped:2,error_code:"",updated_at:"2026-12-07T00:00:00Z",...over});
  const monitorStores=new Map();
  function MonitorWorkspace({account}) {
    const [store]=React.useState(createBackgroundTaskStore);
    const [fb]=React.useState(()=>createFeedback(renderOperationFeedback));
    const [opened,setOpened]=React.useState(false);
    monitorStores.set(account,store);
    React.useLayoutEffect(()=>()=>fb.clear(),[fb]);
    return React.createElement(OperationFeedbackContext.Provider,{value:fb},
      React.createElement("div",{className:"app-shell desktop-shell","data-sidebar-collapsed":true,"data-window-narrow":true},
        React.createElement("aside",{className:"desktop-sidebar"}),
        React.createElement("div",{className:"desktop-content"},
          React.createElement(OperationFeedbackToaster,{position:opened?"bottom-center":"top-center"}),
          React.createElement(ListingSyncMonitor,{accountId:account,taskStore:store}),
          React.createElement(DesktopToolbar,{pageLabel:"测试",task:React.createElement(BackgroundTaskIsland,{store,onOpenListings(){},onOpenChange:setOpened})},
            React.createElement("main",{className:"main-content"},React.createElement("button",{id:"monitor-outside"},"其他操作"))))));
  }
  const mountMonitor=account=>flushSync(()=>monitorRoot.render(React.createElement(MonitorWorkspace,{key:account,account})));
  const nextPoll=async()=>{
    await waitFor(()=>pollTimers.size===1,"single monitor timer missing");
    const [id,fn]=pollTimers.entries().next().value;pollTimers.delete(id);fn();
    await waitFor(()=>monitorRequests.length>0,"monitor request missing");
    return monitorRequests.shift();
  };
  const answer=(request,items)=>request.resolve(Response.json({items}));
  const dingActive=()=>toast.getState().toasts.find(t=>t.phase==="open"||t.phase==="enter");
  try {
    stores.push({id:"store",nickname:"监控测试店铺",seller_id:"123",status:"connected",marketplaces_status:"verified",marketplaces:markets});
    await listStores(true);
    mountMonitor("account-a");
    await waitFor(()=>monitorRequests.length===1,"monitor did not poll");
    answer(monitorRequests.shift(),[makeTask("MLB"),makeTask("MLM",{state:"retry_wait"})]);
    const storeA=monitorStores.get("account-a");
    await waitFor(()=>storeA.getSnapshot().tasks.length===1&&dingActive()?.title==="商品后台同步已开始","real monitor start/Ding missing");
    await waitFor(()=>document.querySelector(".una-feedback-layer .tst[data-phase=open]"),"mounted Ding did not open");
    const monitorHeader=document.querySelector(".desktop-toolbar");
    const dingRect=()=>document.querySelector(".una-feedback-layer .tst[data-phase=open]")?.getBoundingClientRect();
    const dingViewport=document.querySelector(".una-feedback-layer .tst-viewport");
    const viewportRect=dingViewport.getBoundingClientRect(), headerRect=monitorHeader.getBoundingClientRect();
    assert(viewportRect.top>=headerRect.bottom-1&&getComputedStyle(dingViewport).overflowY==="hidden",
      "Ding clipping boundary covers toolbar: viewport="+viewportRect.top+" header="+headerRect.bottom);
    const triggerRect=document.querySelector(".background-task-trigger").getBoundingClientRect();
    const hit=document.elementFromPoint(triggerRect.left+triggerRect.width/2,triggerRect.top+triggerRect.height/2);
    assert(hit?.closest(".background-task-trigger"),"Ding intercepts toolbar hit target");
    await waitFor(()=>dingRect()&&dingRect().top>=headerRect.bottom-1,
      "Ding did not settle below toolbar: toast="+dingRect()?.top+" header="+headerRect.bottom);
    assert(document.querySelector(".background-task-island").dataset.compact==="true","real Ding did not collapse capsule");
    flushSync(()=>document.querySelector(".background-task-trigger").click());
    await waitFor(()=>document.querySelector(".tst-viewport[data-position=bottom-center]"),"Ding did not yield panel space");
    const panel=document.querySelector(".background-task-popover");
    assert(panel.textContent.includes("部分响应 4")&&panel.textContent.includes("跳过 4")&&panel.textContent.includes("等待重试"),"actual detail counts/retry lost");
    await waitFor(()=>dingRect()&&dingRect().top>=panel.getBoundingClientRect().bottom-1,"Ding overlaps opened panel");
    flushSync(()=>document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true})));
    assert(!document.querySelector(".background-task-popover"),"monitor Escape");
    const startId=dingActive()?.id;
    const pendingRename=await nextPoll();
    const beforeRename=storeA.getSnapshot();
    const evidenceBeforeRename=localStorage.getItem("una-seller:listing-sync:evidence-v2:account-a");
    const originalDingId=dingActive()?.id;
    await updateStoreDisplayName("store","自定义同步店");
    await waitFor(()=>storeA.getSnapshot().tasks[0]?.title.includes("自定义同步店"),"rename did not immediately update the running task");
    await waitFor(()=>dingActive()?.description?.includes("自定义同步店"),"live Ding notice did not immediately update its store label");
    const renamed=storeA.getSnapshot();
    assert(renamed.freshness===beforeRename.freshness&&renamed.tasks[0].progress===beforeRename.tasks[0].progress&&renamed.tasks[0].scopes.every(s=>s.label.startsWith("自定义同步店")),"rename lost confirmed task evidence or scope labels");
    assert(!pendingRename.signal.aborted&&monitorRequests.length===0&&pollTimers.size===0,"rename restarted the in-flight poll");
    assert(localStorage.getItem("una-seller:listing-sync:evidence-v2:account-a")===evidenceBeforeRename,"rename changed run evidence");
    assert(dingActive()?.id===originalDingId&&originalDingId===startId,"rename replaced the existing Ding notice instead of relabeling it");
    answer(pendingRename,[makeTask("MLB",{processed:30}),makeTask("MLM",{state:"retry_wait"})]);
    await waitFor(()=>storeA.getSnapshot().tasks[0]?.progress===.635,"real poll progress not updated");
    assert(dingActive()?.id===startId||!dingActive(),"ordinary poll replaced Ding");
    answer(await nextPoll(),[makeTask("MLB",{state:"completed",processed:100}),makeTask("NEW",{run_id:undefined,run_total_scopes:undefined})]);
    await waitFor(()=>storeA.getSnapshot().tasks.length===2,"partial membership not retained");
    assert(storeA.getSnapshot().tasks.find(t=>t.id==="parent").stale===true&&storeA.getSnapshot().tasks.find(t=>t.id==="task:NEW").progress===.62,"healthy run masked by incomplete group");
    const staleBeforeReset=storeA.getSnapshot().tasks.find(t=>t.id==="parent");
    const timerBeforeReset=[...pollTimers.keys()][0];
    await updateStoreDisplayName("store","");
    await waitFor(()=>storeA.getSnapshot().tasks.find(t=>t.id==="parent")?.title.startsWith("监控测试店铺"),"reset did not relabel the retained stale snapshot");
    const staleAfterReset=storeA.getSnapshot().tasks.find(t=>t.id==="parent");
    assert(staleAfterReset.stale===true&&staleAfterReset.progress===staleBeforeReset.progress&&staleAfterReset.scopes.length===2&&staleAfterReset.scopes.every(s=>s.label.startsWith("监控测试店铺")),"reset changed incomplete evidence");
    assert(pollTimers.size===1&&pollTimers.has(timerBeforeReset)&&monitorRequests.length===0,"reset changed scheduled poll");
    const stored=JSON.parse(localStorage.getItem("una-seller:listing-sync:evidence-v2:account-a"));
    assert(stored.members.some(([id,ids])=>id==="parent"&&ids.length===2),"membership not persisted");
    const malformed=await nextPoll();malformed.resolve(Response.json({items:[{id:"broken"}]}));
    await waitFor(()=>storeA.getSnapshot().freshness==="stale","malformed response treated as idle");
    const rejected=await nextPoll();rejected.reject(new DOMException("timeout","TimeoutError"));
    await waitFor(()=>pollTimers.size===1&&storeA.getSnapshot().freshness==="stale","request timeout not rescheduled");
    const pending=await nextPoll();
    mountMonitor("account-b");
    await waitFor(()=>monitorRequests.length===1,"new account did not poll");
    assert(pending.signal.aborted,"old monitor request not aborted");
    pending.resolve(Response.json({items:[makeTask("MLB"),makeTask("MLM")]}));
    answer(monitorRequests.shift(),[]);
    const storeB=monitorStores.get("account-b");
    await waitFor(()=>storeB.getSnapshot().freshness==="fresh","new account snapshot absent");
    assert(storeB.getSnapshot().tasks.length===0&&storeA.getSnapshot().tasks.length===0,"old account leaked");
    assert(!toast.getState().status.includes("监控测试店铺")&&!toast.getState().alert.includes("监控测试店铺"),"old live-region content leaked");
    assert(pollTimers.size===1,"duplicate poll after account switch");
  } finally {
    monitorRoot.unmount();window.fetch=oldFetch;window.setTimeout=oldSetTimeout;window.clearTimeout=oldClearTimeout;
  }
  }
  stage("managed-image-wall");
  // Use the actual managed image wall, real File bytes and request adapter.
  {
    const host=document.createElement("div");document.body.append(host);
    const imageRoot=createRoot(host), originalFetch=window.fetch;
    const ids=["11111111-1111-1111-1111-111111111111","22222222-2222-2222-2222-222222222222","33333333-3333-3333-3333-333333333333","44444444-4444-4444-4444-444444444444"];
    let state={revision:1,slots:[],source_review:[],review_confirmed:true,local_ready:false,publication_blocked:true,reasons:["images_not_ready"]};
    let product={id:"fixture-copy",revision:1,listing_fields:{variants:[]}};
    let mode="hit",disabled=false,unknown=false;
    const intake=[],edits=[];
    let holdRead=false,releaseRead,holdEdit=false,releaseEdit,rejectEdit=false;
    window.fetch=async (path,options)=>{
      const {pathname,searchParams}=new URL(path,location.href);
      if(pathname.endsWith("/copy-images/upload")){
        const kind=options.headers["Content-Type"];
        intake.push({kind,body:options.body,hash:searchParams.get("sha256")});
        if(kind==="application/json"){
          assert(/^[0-9a-f]{64}$/.test(JSON.parse(options.body).sha256),"missing digest");
          if(mode==="hit")return Response.json({asset_id:ids[0]});
          if(mode==="unknown")return Response.json({asset_id:ids[2]});
          if(mode==="extra")return Response.json({asset_id:ids[3]});
          if(mode==="denied")return Response.json({error:"copied product not found"},{status:404});
          return Response.json({error:"media asset not found"},{status:404});
        }
        assert(options.body instanceof File&&options.body.size>0&&/^[0-9a-f]{64}$/.test(searchParams.get("sha256")),"miss did not upload real bytes with declared hash");
        return Response.json({asset_id:ids[1]},{status:201});
      }
      if(pathname.endsWith("/copy-images")){
        if(holdRead)await new Promise(resolve=>{releaseRead=resolve;});
        return Response.json(state);
      }
      if(pathname.endsWith("/thumbnail"))return Response.json({data_url:canvas.toDataURL()});
      throw new Error("unexpected picture fixture request");
    };
    const render=()=>flushSync(()=>imageRoot.render(React.createElement(CopyImageWall,{product,active:true,disabled,busy:false,onEdit:async edit=>{
      edits.push(edit);
      assert(edit.expected_revision===state.revision&&edit.action==="set_group","attachment was not revision fenced");
      if(holdEdit)await new Promise(resolve=>{releaseEdit=resolve;});
      if(rejectEdit)throw new Error("图片引用 CAS 冲突，请重新读取商品.");
      if(unknown){disabled=true;render();throw new Error("图片编辑结果待核实，请重新加载商品后继续。");}
      const added=edit.slots.at(-1).asset_id;
      assert(ids.includes(added),"unconfirmed original attached");
      state={...state,revision:state.revision+1,slots:[...state.slots,{variant_key:"",position:state.slots.length,state:"ready",asset_id:added,error_code:"",attempts:0,can_retry:false}]};
      product={...product,revision:state.revision};render();return state;
    }})));
    const canvas=document.createElement("canvas");canvas.width=2;canvas.height=2;
    canvas.getContext("2d").fillRect(0,0,2,2);
    const blob=await new Promise(resolve=>canvas.toBlob(resolve,"image/png"));
    const pick=async ()=>{
      await waitFor(()=>host.querySelector('input[type="file"]')&&!host.querySelector('input[type="file"]').disabled,"image upload control unavailable");
      const transfer=new DataTransfer();transfer.items.add(new File([blob],"fixture.png",{type:"image/png"}));
      const input=host.querySelector('input[type="file"]');input.files=transfer.files;
      flushSync(()=>input.dispatchEvent(new Event("change",{bubbles:true})));
    };
    try{
      render();await pick();
      await waitFor(()=>edits.length===1&&host.textContent.includes("图片已保存到商品"),"hit did not attach via CAS");
      assert(intake.length===1&&typeof intake[0].body==="string","digest hit sent original bytes");
      await pick();
      await waitFor(()=>host.textContent.includes("该图片已在当前图片组中"),"same group duplicate not suppressed");
      assert(edits.length===1&&intake.length===2,"duplicate replay attached or uploaded");
      mode="miss";await pick();
      await waitFor(()=>edits.length===2&&host.textContent.includes("图片已保存到商品"),"miss not attached after confirmation");
      assert(intake.length===4&&intake[3].body instanceof File,"miss did not send original exactly once");
      mode="denied";await pick();
      await waitFor(()=>host.textContent.includes("商品或图片权限已变化"),"wrong 404 did not fail closed");
      assert(intake.length===5&&edits.length===2,"authorization miss replayed original");
      // An editor candidate is local work. Closing it requires a saved (or already present) image.
      const button=(scope,label)=>[...scope.querySelectorAll("button")].find(b=>b.textContent.trim()===label);
      const oldAnswer=window.answerConfirmation;
      window.answerConfirmation=undefined;
      try{
        flushSync(()=>button(host,"本地图片编辑").click());
        const dialog=host.querySelector("dialog[open]"), input=dialog.querySelector('input[type="file"]');
        const data=new DataTransfer();data.items.add(new File([blob],"editor.png",{type:"image/png"}));
        input.files=data.files;flushSync(()=>input.dispatchEvent(new Event("change",{bubbles:true})));
        await waitFor(()=>button(dialog,"生成 PNG 副本")&&!button(dialog,"生成 PNG 副本").disabled,"editor source not ready");
        flushSync(()=>button(dialog,"生成 PNG 副本").click());
        await waitFor(()=>button(dialog,"添加到商品"),"editor candidate not ready");
        const href=dialog.querySelector("a[download]").href;
        const request=async()=>{
          flushSync(()=>button(dialog,"添加到商品").click());
          await waitFor(()=>document.querySelector("dialog[open] .una-confirm-actions"),"gallery confirmation absent");
          return document.querySelector("dialog[open] .una-confirm-actions button:last-child");
        };
        const accept=await request();
        holdRead=true;flushSync(()=>button(host,"刷新图片").click());
        await waitFor(()=>releaseRead,"refresh not pending");
        flushSync(()=>accept.click());
        await waitFor(()=>!document.querySelector("dialog[open] .una-confirm-actions"),"confirmation did not close");
        await new Promise(resolve=>setTimeout(resolve,0));
        assert(dialog.open&&dialog.querySelector("a[download]")?.href===href&&intake.length===5&&edits.length===2,"stale gallery confirmation closed editor or sent a request");
        holdRead=false;releaseRead();
        await waitFor(()=>button(dialog,"添加到商品"),"gallery did not recover");
        const denied=await request();flushSync(()=>denied.click());
        await waitFor(()=>intake.length===6&&host.textContent.includes("商品或图片权限已变化")&&button(dialog,"添加到商品"),"rejected attachment lost editor");
        assert(dialog.open&&dialog.querySelector("a[download]")?.href===href&&edits.length===2,"rejected attachment discarded candidate");
        // Hold the real attachment callback, not just the preceding intake request.
        mode="unknown";holdEdit=true;rejectEdit=true;releaseEdit=undefined;
        const conflict=await request();flushSync(()=>conflict.click());
        await waitFor(()=>releaseEdit,"attachment CAS not reached");
        const checkFrozen=(editor,href)=>{
          const fieldset=editor.querySelector("fieldset");
          assert(fieldset.disabled&&button(editor,"关闭").disabled,"saving did not lock edit and close controls");
          editor.dispatchEvent(new Event("cancel",{cancelable:true}));
          editor.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",bubbles:true}));
          button(editor,"关闭").click();
          const select=fieldset.querySelector("select");
          select.value=Array.from(select.options).find(option=>option.value!==select.value).value;
          select.dispatchEvent(new Event("change",{bubbles:true}));
          fieldset.dispatchEvent(new KeyboardEvent("keydown",{key:"z",ctrlKey:true,bubbles:true}));
          assert(editor.open&&!button(editor,"放弃并关闭")&&editor.querySelector("a[download]")?.href===href,"saving allowed edits or close/discard");
        };
        checkFrozen(dialog,href);
        // The product snapshot may be replaced while its attachment is awaiting a result.
        const previous=product;product={...product,revision:product.revision+1};render();
        assert(dialog.isConnected&&dialog.open&&dialog.querySelector("a[download]")?.href===href,"revision drift destroyed the active editor");
        product=previous;render();holdEdit=false;releaseEdit();
        await waitFor(()=>host.textContent.includes("图片引用 CAS 冲突")&&button(dialog,"添加到商品"),"CAS refusal did not unlock local editor");
        assert(dialog.open&&dialog.querySelector("a[download]")?.href===href&&edits.length===3&&intake.length===7,"CAS refusal lost candidate or duplicated attachment");
        rejectEdit=false;mode="unknown";holdEdit=true;releaseEdit=undefined;
        const accepted=await request();flushSync(()=>accepted.click());
        await waitFor(()=>releaseEdit,"successful attachment CAS not reached");
        checkFrozen(dialog,href);
        holdEdit=false;releaseEdit();
        await waitFor(()=>!dialog.isConnected&&host.textContent.includes("图片已保存到商品"),"confirmed save did not close editor");
        assert(intake.length===8&&edits.length===4&&state.revision===4,"confirmed save duplicated an edit");
        assert(document.activeElement===button(host,"本地图片编辑"),"confirmed save lost the editor return-focus target");

        // The pure-color editor uses the same result contract and must retain its
        // generated file when a real attachment callback reports unknown.
        flushSync(()=>button(host,"本地背景去除").click());
        const background=host.querySelector("dialog[open]");
        const pixels=document.createElement("canvas");pixels.width=3;pixels.height=3;
        const ctx=pixels.getContext("2d");ctx.fillStyle="#fff";ctx.fillRect(0,0,3,3);
        ctx.fillStyle="#000";ctx.fillRect(1,1,1,1);
        const image=await new Promise(resolve=>pixels.toBlob(resolve,"image/png"));
        const files=new DataTransfer();files.items.add(new File([image],"background.png",{type:"image/png"}));
        const source=background.querySelector('input[type="file"]');source.files=files.files;
        flushSync(()=>source.dispatchEvent(new Event("change",{bubbles:true})));
        await waitFor(()=>button(background,"分析背景")&&!button(background,"分析背景").disabled,"background editor source not ready");
        flushSync(()=>button(background,"分析背景").click());
        await waitFor(()=>button(background,"生成 PNG 副本")&&!button(background,"生成 PNG 副本").disabled,"background selection not ready");
        flushSync(()=>button(background,"生成 PNG 副本").click());
        await waitFor(()=>button(background,"添加到商品"),"background candidate not ready");
        const candidate=background.querySelector("a[download]").href;
        unknown=true;mode="extra";holdEdit=true;releaseEdit=undefined;
        flushSync(()=>button(background,"添加到商品").click());
        await waitFor(()=>document.querySelector("dialog[open] .una-confirm-actions"),"background confirmation absent");
        flushSync(()=>document.querySelector("dialog[open] .una-confirm-actions button:last-child").click());
        await waitFor(()=>releaseEdit,"background CAS not reached");
        checkFrozen(background,candidate);
        holdEdit=false;releaseEdit();
        await waitFor(()=>host.textContent.includes("图片编辑结果待核实")&&!button(background,"关闭").disabled,"unknown CAS did not unlock editor");
        assert(background.open&&background.querySelector("a[download]")?.href===candidate&&!button(background,"添加到商品")&&intake.length===9&&edits.length===5,"unknown attachment lost candidate or enabled unsafe resend");
        flushSync(()=>button(background,"关闭").click());
        flushSync(()=>button(background,"放弃并关闭").click());
        await waitFor(()=>!background.isConnected,"manual close after unknown did not work");
        // Simulate the operator reloading verified state before the pre-existing direct-upload check.
        disabled=false;unknown=false;render();
      }finally{holdRead=false;releaseRead?.();holdEdit=false;releaseEdit?.();window.answerConfirmation=oldAnswer;}
      unknown=true;mode="extra";await pick();
      await waitFor(()=>host.textContent.includes("图片编辑结果待核实"),"unknown CAS not shown");
      assert(edits.length===6&&host.querySelector('input[type="file"]').disabled,"unknown CAS allowed automatic replay");
    }finally{imageRoot.unmount();host.remove();window.fetch=originalFetch;}
  }
  stage("complete");
  document.body.dataset.result = "pass";
} catch (error) {
  document.body.dataset.result = "fail"; document.body.dataset.error = error.message;
  document.body.append(error.message);
}
`;

// This is a test-only process observer: a Chrome child that dies by signal
// has a null exitCode. Register before any asynchronous CDP discovery.
function observeChrome(browser) {
  let launchError=null,exit=null,stdout="",stderr="";
  const exited=new Promise(resolve=>browser.once("exit",(code,signal)=>{
    exit={code,signal};resolve();
  }));
  browser.on("error",error=>{launchError={name:error.name,code:error.code??null};});
  browser.stdout.on("data",chunk=>{stdout=(stdout+chunk).slice(-6000);});
  browser.stderr.on("data",chunk=>{stderr=(stderr+chunk).slice(-6000);});
  const finished=()=>exit!==null||browser.exitCode!==null||browser.signalCode!==null||(!browser.pid&&launchError!==null);
  // Profile is fresh and the fixture is loopback-only; never print DevTools
  // URLs, full launch arguments, environment or port-file contents.
  const safeOutput=value=>value
    .replace(/(?:https?|wss?|file):\/\/[^\s"'<>]+/gi,"[url]")
    .replace(/(?:authorization|token|api[_-]?key|password|secret)\s*[:=][^\r\n]*/gi,"[redacted]");
  const snapshot=()=>({
    pid:browser.pid??null,launchError,exit:exit??{code:browser.exitCode,signal:browser.signalCode},
    stdout:safeOutput(stdout),stderr:safeOutput(stderr),
  });
  return {exited,finished,snapshot,failed:()=>launchError!==null||finished()};
}

function parseDevToolsPort(contents) {
  // Do not dispatch to a truncated first line, zero, invalid or out-of-range
  // port. Poll only the same fresh profile within the original 10s budget.
  const lf=contents.indexOf("\n");
  if(lf<0)return {port:null,status:"incomplete_first_line"};
  const first=contents.slice(0,lf).trim();
  if(!/^\d{1,5}$/.test(first)||Number(first)<1||Number(first)>65535)return {port:null,status:"invalid_port"};
  return {port:Number(first),status:"valid_port"};
}

test("Chrome startup diagnostics observe signal exit and validate a complete port line", {timeout:5000}, async()=>{
  assert.deepEqual(parseDevToolsPort("12345"),{port:null,status:"incomplete_first_line"});
  assert.deepEqual(parseDevToolsPort("0\n"),{port:null,status:"invalid_port"});
  assert.deepEqual(parseDevToolsPort("65536\n"),{port:null,status:"invalid_port"});
  assert.deepEqual(parseDevToolsPort("12345\n/devtools/browser/example"),{port:12345,status:"valid_port"});
  const absent=await mkdtemp(join(tmpdir(),"una-missing-chrome-"));
  try{
    const missing=spawn(join(absent,"not-a-browser"),[],{stdio:["ignore","pipe","pipe"]});
    const observer=observeChrome(missing);
    await new Promise(resolve=>missing.once("error",resolve));
    assert.equal(observer.failed(),true);
    assert.equal(observer.finished(),true);
    assert.equal(observer.snapshot().launchError.code,"ENOENT");
  }finally{await rm(absent,{recursive:true,force:true});}
  const child=spawn(process.execPath,["-e","process.stdout.write('ws://127.0.0.1:1234/private token=example');process.stderr.write('startup');setInterval(()=>{},1000)"],{stdio:["ignore","pipe","pipe"]});
  const observer=observeChrome(child);
  try{
    await new Promise((resolve,reject)=>{
      child.once("error",reject);
      child.stdout.once("data",resolve);
      child.once("exit",()=>reject(new Error("startup self-test child exited before output")));
    });
    child.kill("SIGTERM");
    await observer.exited;
    assert.equal(observer.finished(),true);
    assert.equal(observer.failed(),true);
    if(process.platform!=="win32"){
      assert.equal(observer.snapshot().exit.signal,"SIGTERM");
      assert.equal(observer.snapshot().exit.code,null);
    }else{
      assert.ok(observer.snapshot().exit.signal||observer.snapshot().exit.code!==null);
    }
    assert.match(observer.snapshot().stdout,/\[url\]/);
    assert.match(observer.snapshot().stdout,/\[redacted\]/);
    assert.doesNotMatch(observer.snapshot().stdout,/private|example/);
  }finally{
    if(!observer.finished())child.kill("SIGKILL");
  }
});

test("scope changes discard delayed order results and a purchase conflict requires rereading", { timeout: 150_000 }, async () => {
  const profile = await mkdtemp(join(tmpdir(), "una-order-scope-"));
  const server = await createServer({
    server: { port: 0, strictPort: false },
    optimizeDeps: { include: ["react", "react-dom", "react-dom/client", "react/jsx-runtime", "@yusufceng1z/ding-react"] },
    plugins: [{
      name: "orders-scope-fixture",
      enforce: "pre",
      resolveId(id) {
        if (id === "./auth") return "\0orders-test-auth";
        if (id === "/orders-scope-fixture.js") return "\0orders-scope-fixture.js";
      },
      load(id) {
        if (id === "\0orders-scope-fixture.js") return fixture;
        if (id === "\0orders-test-auth") return `
          const signal = new AbortController().signal;
          export const authLifetime = () => signal;
          export const getAccessToken = async () => "fixture";
          export const rejectSession = () => { window.fixtureSessionRejections = (window.fixtureSessionRejections ?? 0) + 1; };
        `;
      },
      configureServer(server) {
        server.middlewares.use(async (req, res, next) => {
          if (req.url === "/orders-scope-fixture" || req.url === "/monitor-scope-fixture") {
            res.setHeader("Content-Type", "text/html; charset=utf-8");
            res.end(await server.transformIndexHtml(req.url,
              '<!doctype html><html><head></head><body><main></main><script type="module" src="/orders-scope-fixture.js"></script></body></html>'));
          } else next();
        });
      },
    }],
  });
  try {
    await server.listen();
    const { port } = server.httpServer.address();
    const chrome = process.env.CHROME_BIN ?? (process.platform === "win32"
      ? "C:/Program Files/Google/Chrome/Application/chrome.exe" : "google-chrome");
    const runFixture=async (path,browserProfile,viewport,fixtureBudget,processBudget)=>{
      const started=Date.now();
      const browser=spawn(chrome,["--headless","--no-sandbox","--no-first-run","--no-default-browser-check","--disable-background-networking",
        "--disable-background-timer-throttling","--disable-renderer-backgrounding",
        ...viewport,"--remote-debugging-port=0",`--user-data-dir=${browserProfile}`,"about:blank"],{stdio:["ignore","pipe","pipe"]});
      const process=observeChrome(browser);
      let diagnostics="",socket,portRead={status:"not_read"},startupStage="waiting_for_port";
      const browserDiagnostic=()=>JSON.stringify({fixture:path,executable:basename(chrome),
        stage:startupStage,portFile:portRead,...process.snapshot()})+"\n"+diagnostics;
      // The orders watchdog covers Chrome startup, CDP and the entire suite;
      // reaching it never converts an incomplete fixture into a pass.
      const processTimer=processBudget===undefined?undefined:setTimeout(()=>{
        diagnostics=(diagnostics+"\n"+path+" exceeded browser process budget").slice(-6000);
        if(!process.finished())browser.kill();
      },processBudget);
      const until=async(fn,limit,message)=>{
        const end=Date.now()+limit;
        while(Date.now()<end){
          if(process.failed())throw new Error("Chrome process failed: "+browserDiagnostic());
          const value=await fn();
          if(process.failed())throw new Error("Chrome process failed: "+browserDiagnostic());
          if(value&&Date.now()<=end)return value;
          await sleep(50);
        }
        throw new Error(message+"\n"+browserDiagnostic());
      };
      try{
        const debugPort=await until(async()=>{
          try{
            portRead=parseDevToolsPort(await readFile(join(browserProfile,"DevToolsActivePort"),"utf8"));
            return portRead.port;
          }catch(error){portRead={status:"read_error",code:error.code??null};return null;}
        },25_000,"Chrome CDP endpoint missing");
        console.info(path+" Chrome CDP ready in "+(Date.now()-started)+"ms");
        startupStage="waiting_for_target";
        const target=await until(async()=>{
          try{return (await (await fetch("http://127.0.0.1:"+debugPort+"/json/list")).json()).find(item=>item.type==="page");}
          catch{return null;}
        },5000,"Chrome page target missing");
        startupStage="connecting_cdp";
        socket=new WebSocket(target.webSocketDebuggerUrl);
        await new Promise((resolve,reject)=>{
          socket.addEventListener("open",resolve,{once:true});
          socket.addEventListener("error",()=>reject(new Error("Chrome CDP socket failed: "+browserDiagnostic())),{once:true});
          socket.addEventListener("close",()=>reject(new Error("Chrome CDP socket closed before open: "+browserDiagnostic())),{once:true});
        });
        let seq=0;const pending=new Map();
        socket.addEventListener("close",()=>{
          for(const {reject} of pending.values())reject(new Error("Chrome CDP socket closed: "+browserDiagnostic()));
          pending.clear();
        },{once:true});
        socket.addEventListener("message",event=>{
          const msg=JSON.parse(String(event.data));
          if(msg.id&&pending.has(msg.id)){
            const {resolve,reject}=pending.get(msg.id);pending.delete(msg.id);
            if(msg.error)reject(new Error(JSON.stringify(msg.error)));else resolve(msg.result);
          }else if(msg.method==="Runtime.exceptionThrown"){
            diagnostics=(diagnostics+"\n"+JSON.stringify(msg.params.exceptionDetails)).slice(-6000);
          }
        });
        const call=(method,params={})=>new Promise((resolve,reject)=>{
          const id=++seq;pending.set(id,{resolve,reject});socket.send(JSON.stringify({id,method,params}));
        });
        await call("Runtime.enable");await call("Page.enable");
        if(path==="orders-scope-fixture"){
          // Headless CDP can report activeElement without a focused document,
          // suppressing native focusin. Activate this isolated target and have
          // Chrome emulate a focused/active page before the fixture executes.
          // Keep the real DOM focus event and geometry assertions below.
          await call("Page.bringToFront");
          await call("Emulation.setFocusEmulationEnabled",{enabled:true});
        }
        startupStage="fixture_running";
        await call("Page.navigate",{url:`http://127.0.0.1:${port}/${path}`});
        let lastState;
        const result=await until(async()=>{
          // Poll only actual terminal page state. A partial DOM, elapsed
          // budget or browser exit is never evidence of a pass.
          const response=await call("Runtime.evaluate",{expression:`(() => {
            const status=document.body?.dataset.result;
            return {status,error:document.body?.dataset.error??"",
              text:status==="pass"||status==="fail"?document.body.innerText.slice(-1600):"",
              copy:window.fixtureOriginalCopyDiagnostic?.()??null,
              focus:window.fixtureToolbarFocusDiagnostic?.()??null,
              progress:window.fixtureProgressDiagnostic?.()??null};
          })()`,returnByValue:true});
          lastState=response.result?.value;
          return lastState?.status==="pass"||lastState?.status==="fail"?lastState:null;
        },fixtureBudget,path+" did not complete").catch(error=>{
          throw new Error(error.message+"\nLast fixture state:\n"+JSON.stringify(lastState));
        });
        assert.equal(result.status,"pass",path+": "+result.error+"\n"+result.text+
          "\nOriginal-copy diagnostics:\n"+JSON.stringify(result.copy)+"\nToolbar-focus diagnostics:\n"+JSON.stringify(result.focus)+
          "\nFixture progress:\n"+JSON.stringify(result.progress)+"\nChrome diagnostics:\n"+browserDiagnostic());
      }finally{
        clearTimeout(processTimer);
        socket?.close();
        if(!process.finished()){
          browser.kill();
          await Promise.race([process.exited,sleep(3000)]);
          if(!process.finished())browser.kill("SIGKILL");
        }
      }
    };
    // The old 15s virtual-time budget is not a real-wall-clock suite limit.
    // Orders alone have 8.1s of explicit fixed sleeps, plus native image,
    // React, debounce and polling work; keep each 100×10ms wait unchanged.
    // Give the entire orders suite 40s real time and Chrome 50s including
    // startup/CDP. Overall 150s = 50s orders + 10s monitor port + 5s monitor
    // target + 65s monitor fixture + 6s browser shutdown + 14s setup/cleanup.
    // Both fixtures retain independent profiles and all business assertions.
    const orderProfile=await mkdtemp(join(tmpdir(),"una-order-legacy-"));
    try{
      await runFixture("orders-scope-fixture",orderProfile,["--enable-logging=stderr"],40_000,50_000);
    }finally{await rm(orderProfile,{recursive:true,force:true,maxRetries:5,retryDelay:200});}
    // Monitor + Ding retain their original real compositor viewport/budget.
    await runFixture("monitor-scope-fixture",profile,["--window-size=1440,900"],65_000);
  } finally {
    await server.close();
    await rm(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
  }
});
