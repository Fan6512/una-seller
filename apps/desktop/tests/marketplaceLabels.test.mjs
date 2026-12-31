import assert from "node:assert/strict";
import test from "node:test";
import { marketplaceScopeLabel, marketplaceSiteLabel, logisticLabel, siteName, sourceSiteLabel } from "../src/marketplaceLabels.ts";

test("published and order scopes use the same localized site and logistics labels", () => {
  assert.equal(marketplaceScopeLabel("MLB", "remote"), "巴西 · 自发货");
  assert.equal(marketplaceScopeLabel("MLM", "fulfillment"), "墨西哥 · 海外仓");
  assert.equal(marketplaceScopeLabel("MLA", "fulfilment"), "阿根廷 · 海外仓");
});

test("unknown logistics values remain visible rather than being guessed", () => {
  assert.equal(logisticLabel("future_mode"), "future_mode");
  assert.equal(marketplaceScopeLabel("MCO", "future_mode"), "哥伦比亚 · future_mode");
  assert.equal(marketplaceScopeLabel("XYZ", ""), "XYZ · —");
  assert.equal(marketplaceScopeLabel("constructor", "remote"), "constructor · 自发货");
});

test("source site labels derive from the same regional names without inventing sales sites", () => {
  for (const [site, name] of [["MLB","巴西"],["MLM","墨西哥"],["MLA","阿根廷"],["MLC","智利"],["MCO","哥伦比亚"],["MPE","秘鲁"]]) {
    assert.equal(sourceSiteLabel(site), name + "站");
    assert.equal(marketplaceSiteLabel(site), name);
    assert.equal(marketplaceScopeLabel(site,"remote"), name + " · 自发货");
  }
  assert.equal(sourceSiteLabel("US"), "美国站");
  assert.equal(sourceSiteLabel("XYZ"), "XYZ");
});

test("standalone marketplace label used by after-sales preserves unknown site identities", () => {
  assert.equal(marketplaceSiteLabel("MPE"), "秘鲁");
  assert.equal(marketplaceSiteLabel("XYZ"), "XYZ");
  assert.equal(marketplaceSiteLabel("constructor"), "constructor");
  assert.equal(marketplaceSiteLabel(""), "");
  assert.equal(marketplaceScopeLabel("", "remote"), "站点未确认 · 自发货");
});

test("collection and product editors share the original marketplace label", () => {
  assert.equal(siteName("amazon", "US"), "Amazon · 美国站");
  assert.equal(siteName("mercadolibre", "MLB"), "Mercado Libre · 巴西站");
  assert.equal(siteName("other", "XYZ"), "other · XYZ");
});
