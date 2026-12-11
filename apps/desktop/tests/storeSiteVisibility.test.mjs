import assert from "node:assert/strict";
import test from "node:test";
import { isStoreSiteVisible, readHiddenStoreSites, resolvePublishedScope, visibleStoreMarkets, withStoreSiteVisibility } from "../src/storeSiteVisibility.ts";

test("new and newly authorized sites are visible by default", () => {
  assert.equal(isStoreSiteVisible(readHiddenStoreSites([]), "store-A", "MLB"), true);
  assert.throws(() => readHiddenStoreSites("broken"), /响应无效/);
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

test("cloud snapshot and immutable point updates do not erase other sites", () => {
  const recovered = readHiddenStoreSites([{ store_id: "store-B", site_id: "MLA" }]);
  assert.throws(() => readHiddenStoreSites([{ store_id: "store-B" }]), /响应无效/);
  assert.equal(withStoreSiteVisibility(recovered, "store-B", "MLA", false), recovered);
  const extra = withStoreSiteVisibility(recovered, "store-B", "MLC", false);
  const restored = withStoreSiteVisibility(extra, "store-B", "MLA", true);
  assert.equal(restored.size, 1);
  assert.equal(isStoreSiteVisible(restored, "store-B", "MLC"), false);
  assert.equal(isStoreSiteVisible(recovered, "store-B", "MLA"), false);
});

test("a late snapshot does not discard a dirty editor; confirmed edits use the next visible site", () => {
  assert.equal(resolvePublishedScope(["MLM:remote", "MLB:remote"], ["MLB:remote"], "MLM:remote", "MLM:remote"), "MLM:remote");
  assert.equal(resolvePublishedScope(["MLM:remote"], [], "", "MLM:remote"), "MLM:remote");
  assert.equal(resolvePublishedScope(["MLM:remote", "MLB:remote"], ["MLB:remote"], "MLM:remote", ""), "MLB:remote");
  assert.equal(resolvePublishedScope(["MLB:remote"], ["MLB:remote"], "MLM:remote", "MLM:remote"), "MLB:remote");
});
