import assert from "node:assert/strict";
import test from "node:test";
import { storeDisplayName } from "../src/storeDisplayName.ts";
import { storeOperationLabel, storeListingLabel, shouldEnsureStoreMode, storeModeStatusLabel, canRecoverPublicationMode, historicalPublicationEvidence } from "../src/storeModes.ts";

test("custom store display name takes precedence over official nickname", () => {
  assert.equal(storeDisplayName({ display_name: "巴西主店", nickname: "Long CBT Seller Nickname", seller_id: "123" }), "巴西主店");
});

test("custom names are trimmed before display", () => {
  assert.equal(storeDisplayName({ display_name: "  巴西主店  ", nickname: "Official Seller", seller_id: "123" }), "巴西主店");
});

test("official nickname remains the fallback and is not overwritten", () => {
  assert.equal(storeDisplayName({ display_name: "", nickname: "Official Seller", seller_id: "123" }), "Official Seller");
});

test("seller id is the final stable fallback", () => {
  assert.equal(storeDisplayName({ display_name: "", nickname: "", seller_id: "123" }), "123");
});

const remoteSites = ["MCO", "MLA", "MLB", "MLC", "MLM"];
function storeFixture(source, flow) {
  return {
    status: "connected", marketplaces_status: "verified",
    marketplaces: remoteSites.map(site_id => ({ site_id, logistic_type: "remote" })),
    operation_mode: "self_shipping", listing_mode: "up",
    operation_mode_status: "verified", fti_subtype: "unknown",
    publication_mode: "standard_up",
    publication_evidence: { sites: remoteSites.map(site_id => ({
      site_id, logistic_type: "remote", official_business_model: "CBT CN International Drop Shipping",
    })) },
    context: { source, flow },
  };
}

test("both anonymized account fixtures consume the same independent backend product group", () => {
  for (const fixture of [
    storeFixture("mercadolibre-cbt_open", "cbt-open_self_registration"),
    storeFixture("mercadolibre-cross_border_trade", "cbt-merchant_VIP_SELLER"),
  ]) {
    const store = JSON.parse(JSON.stringify(fixture));
    assert.equal(storeOperationLabel(store).short, "自发货");
    assert.match(storeOperationLabel(store).description, /FTI 独立身份仍待核实/);
    assert.equal(storeListingLabel(store).short, "UP");
    assert.equal(store.fti_subtype, "unknown");
    assert.equal(shouldEnsureStoreMode(store), false);
    assert.deepEqual(store, fixture);
  }
});

test("frontend never classifies from old raw C0 fields or registration context", () => {
  const fixture = storeFixture("mercadolibre-cross_border_trade", "cbt-merchant_VIP_SELLER");
  const old = { ...fixture, operation_mode: undefined, operation_mode_status: undefined };
  assert.equal(storeOperationLabel(old).short, "经营待核");
  assert.equal(shouldEnsureStoreMode(old), false, "old API has no automatic endpoint contract");
  const unknown = { ...fixture, operation_mode: "undetermined", operation_mode_status: "verified" };
  assert.equal(storeOperationLabel(unknown).short, "经营待核");
  assert.equal(shouldEnsureStoreMode(unknown), false, "actual unknown enum is not guessed or repeatedly probed");
  assert.equal(storeOperationLabel({ ...fixture, operation_mode: "fully_managed" }).short, "全托");
  assert.equal(storeOperationLabel({ ...fixture, operation_mode: "mixed" }).short, "混合经营");
});

test("automatic verification eligibility honors persisted state and retry deadline", () => {
  const store = storeFixture();
  const now = Date.parse("2026-12-19T06:00:00Z");
  const pending = { ...store, operation_mode: "undetermined", operation_mode_status: "pending" };
  assert.equal(shouldEnsureStoreMode(pending, now), true);
  assert.equal(shouldEnsureStoreMode({ ...pending, status: "token_expired" }, now), false);
  assert.equal(shouldEnsureStoreMode({ ...pending, marketplaces_status: "unverified" }, now), false);
  for (const state of ["verifying", "failed"]) {
    assert.equal(shouldEnsureStoreMode({ ...pending, operation_mode_status: state, operation_mode_retry_at: "2026-12-19T06:01:00Z" }, now), false);
    assert.equal(shouldEnsureStoreMode({ ...pending, operation_mode_status: state, operation_mode_retry_at: "2026-12-19T05:59:00Z" }, now), true);
  }
  assert.match(storeModeStatusLabel(pending, true), /正在核实/);
  assert.match(storeModeStatusLabel({ ...pending, operation_mode_status: "failed" }), /核实失败/);
});

test("paused retries never restart on refresh and publication recovery is independent", () => {
  const store = storeFixture();
  const paused = { ...store, operation_mode_status: "paused", operation_mode_retry_at: "2026-12-19T00:00:00Z" };
  assert.equal(shouldEnsureStoreMode(paused), false);
  assert.match(storeModeStatusLabel(paused), /已暂停/);
  assert.equal(canRecoverPublicationMode({ ...store, publication_mode_checked_at: "2026-12-19T06:00:00Z" }), false);
  assert.equal(canRecoverPublicationMode({ ...store, publication_mode: "undetermined" }), true);
  assert.equal(canRecoverPublicationMode({ ...paused, status: "disconnected" }), false);
});


test("store performance distinguishes unknown, true zero, ratio units and unlimited capacity", async () => {
  const {performanceCount, performanceRate, performancePeriod, performanceCapacity, performanceLevel}=await import("../src/storePerformance.ts");
  assert.equal(performanceCount(null),"待核实");
  assert.equal(performanceCount(0),"0");
  assert.equal(performanceRate(0),"0%");
  assert.equal(performanceRate(0.0166),"1.66%");
  assert.equal(performanceRate(1.1),"待核实");
  assert.equal(performancePeriod("historic"),"历史累计");
  assert.equal(performancePeriod("60 days"),"近 60 天");
  assert.equal(performanceCapacity(null),"待核实");
  assert.equal(performanceCapacity({quota:0,used:3,remaining:null}),"不限额 · 已使用 3");
  assert.equal(performanceCapacity({quota:5,used:5,remaining:0}),"总额度 5 · 已使用 5 · 剩余 0");
  assert.equal(performanceLevel(null,null),"待核实 · 勋章待核实");
});


test("failed operating check does not turn old publication proof into current UP",()=>{
  const store=storeFixture();
  const timestamp="2026-12-19T06:00:00Z";
  const failed={...store,operation_mode_status:"failed",operation_mode:"undetermined",listing_mode:"undetermined",
    publication_mode:"standard_up",publication_mode_checked_at:timestamp,
    publication_evidence:{...store.publication_evidence,publication_mode:"standard_up",
      mode_evidence_level:"c0_read_only_not_publish_approved",checked_at:timestamp}};
  assert.equal(storeListingLabel(failed).short,"刊登待核");
  assert.match(historicalPublicationEvidence(failed),/历史.*UP.*仍需核实/);
  assert.equal(historicalPublicationEvidence({...failed,status:"disconnected"}),"");
  assert.equal(historicalPublicationEvidence({...failed,marketplaces:failed.marketplaces.slice(1)}),"");
  assert.equal(historicalPublicationEvidence(failed,Date.parse("2026-12-18T00:00:00Z")),"");
  assert.equal(storeListingLabel({...failed,listing_mode:undefined}).short,"刊登待核");
});
