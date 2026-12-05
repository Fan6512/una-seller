import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

const page = readFileSync(new URL("../src/ProductPricingSettingsPage.tsx", import.meta.url), "utf8");
const workbench = readFileSync(new URL("../src/ListingFieldsEditor.tsx", import.meta.url), "utf8");

test("pricing settings describe the active per-package pricing engine", () => {
  assert.match(page, /默认单包裹费（CNY）/);
  assert.match(page, /按采购价匹配/);
  assert.match(page, /已转入产品箱的商品保留原有价格快照/);
  assert.doesNotMatch(page, /计费单位尚待确认/);
  assert.doesNotMatch(page, /自动目标净回款计算将在打包费计费单位确认后接入/);
});

test("pricing settings do not expose internal revision or redundant tier-limit copy", () => {
  assert.doesNotMatch(page, /product-pricing-revision|版本 \{settings\?\.revision/);
  assert.doesNotMatch(page, /档位数量不设固定上限/);
  assert.match(page, /保存设置/);
});

test("pricing basis does not expose internal settings or algorithm versions", () => {
  assert.match(workbench, /查看定价依据/);
  assert.match(workbench, /计算时间 \\{value\\.pricing\\.basis\\.calculated_at\\}/);
  assert.doesNotMatch(workbench, /设置版本|算法版本|settings_revision|algorithm_version/);
});
