import assert from "node:assert/strict";
import test from "node:test";
import { storeDisplayName } from "../src/storeDisplayName.ts";
import { storeOperatingModeDescription, storeOperatingModeLabel } from "../src/storeOperatingMode.ts";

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
const model = "CBT CN International Drop Shipping";
function storeFixture(source, flow) {
  return {
    status: "connected",
    marketplaces_status: "verified",
    marketplaces: remoteSites.map(site_id => ({ site_id, logistic_type: "remote" })),
    publication_mode: "standard_up",
    publication_evidence: {
      sites: remoteSites.map(site_id => ({ site_id, logistic_type: "remote", official_business_model: model })),
    },
    context: { source, flow },
  };
}

test("both anonymized store samples show the same operating mode after a store-list round trip", () => {
  const fixtures = [
    storeFixture("mercadolibre-cbt_open", "cbt-open_self_registration"),
    storeFixture("mercadolibre-cross_border_trade", "cbt-merchant_VIP_SELLER"),
  ];
  for (const original of fixtures) {
    const store = JSON.parse(JSON.stringify(original));
    assert.equal(storeOperatingModeLabel(store), "自发货");
    assert.match(storeOperatingModeDescription("自发货"), /产品分组/);
    assert.match(storeOperatingModeDescription("自发货"), /FTI 独立身份仍待核实/);
    assert.equal(store.publication_mode, "standard_up");
    assert.deepEqual(store, original);
  }
});

test("missing, unknown, conflicting or stale store evidence stays unconfirmed", () => {
  const mutations = [
    store => { delete store.publication_evidence; },
    store => { delete store.publication_evidence.sites[0].official_business_model; },
    store => { store.publication_evidence.sites[0].official_business_model = "unknown"; },
    store => { store.publication_evidence.sites[0].official_business_model = "CBT CN Fulfillment Managed"; },
    store => { store.publication_evidence.sites[0].logistic_type = "fulfillment"; },
    store => { store.publication_evidence.sites[0].site_id = "MLU"; },
    store => { store.publication_evidence.sites[0].site_id = store.publication_evidence.sites[1].site_id; },
    store => { store.publication_evidence.sites.pop(); },
    store => { store.marketplaces_status = "unverified"; },
    store => { store.status = "disconnected"; },
    store => { store.status = "token_expired"; },
  ];
  for (const mutate of mutations) {
    const store = storeFixture();
    mutate(store);
    assert.equal(storeOperatingModeLabel(store), "待确认", mutate.toString());
  }
});

test("unconfirmed operating mode has no misleading self-shipping assertion", () => {
  assert.match(storeOperatingModeDescription("待确认"), /尚无完整/);
});
