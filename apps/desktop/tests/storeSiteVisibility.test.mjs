import assert from "node:assert/strict";
import test from "node:test";
import { isStoreSiteVisible, readHiddenStoreSites, storeSitePreferenceKey, visibleStoreMarkets, withStoreSiteVisibility } from "../src/storeSiteVisibility.ts";

test("new and newly authorized sites are visible by default", () => {
  assert.equal(isStoreSiteVisible(readHiddenStoreSites(null), "store-A", "MLB"), true);
  assert.equal(isStoreSiteVisible(readHiddenStoreSites("broken"), "store-A", "MLM"), true);
});

test("hiding a site affects both logistics modes in that store, not another store or the backing list", () => {
  const markets = [
    { site_id: "MLB", logistic_type: "remote" }, { site_id: "MLB", logistic_type: "fulfillment" }, { site_id: "MLM", logistic_type: "remote" },
  ];
  const hidden = withStoreSiteVisibility(new Set(), "store-A", "MLB", false);
  assert.deepEqual(visibleStoreMarkets(hidden, "store-A", markets), [markets[2]]);
  assert.deepEqual(visibleStoreMarkets(hidden, "store-B", markets), markets);
  assert.equal(markets.length, 3);
});

test("per-account storage is independent; repeated setting and malformed entries are safe", () => {
  assert.notEqual(storeSitePreferenceKey("account/A"), storeSitePreferenceKey("account-B"));
  const hidden = withStoreSiteVisibility(new Set(), "store-B", "MLA", false);
  const recovered = readHiddenStoreSites(JSON.stringify([...hidden, "invalid", 18]));
  assert.deepEqual(recovered, hidden);
  assert.equal(withStoreSiteVisibility(recovered, "store-B", "MLA", false), recovered);
  const restored = withStoreSiteVisibility(recovered, "store-B", "MLA", true);
  assert.equal(restored.size, 0);
  assert.equal(isStoreSiteVisible(recovered, "store-B", "MLA"), false);
});
