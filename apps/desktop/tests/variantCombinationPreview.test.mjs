import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { buildVariantCombinationPreview } from "../src/variantCombinationPreview.ts";

test("duplicate complete combinations are marked on every matching SKU", () => {
  const rows = buildVariantCombinationPreview([
    { sku: "RED-S", combination: "Red / S", key: "[\"COLOR\",\"id:1\"]", complete: true },
    { sku: "RED-S-2", combination: "Red / S", key: "[\"COLOR\",\"id:1\"]", complete: true },
    { sku: "BLUE-M", combination: "Blue / M", key: "[\"COLOR\",\"id:2\"]", complete: true },
  ]);
  assert.deepEqual(rows.map(row => row.status), ["duplicate", "duplicate", "complete"]);
  assert.deepEqual(rows.slice(0, 2).map(row => row.duplicateOf), ["RED-S-2", "RED-S"]);
  assert.equal(rows.filter(row => row.status === "complete").length, 1,
    "duplicate combinations must not count as valid unique combinations");
});

test("incomplete variants are never treated as duplicates", () => {
  const rows = buildVariantCombinationPreview([
    { sku: "A", combination: "待补全", key: "", complete: false },
    { sku: "B", combination: "待补全", key: "", complete: false },
    { sku: "C", combination: "Black / M", key: "[\"COLOR\",\"id:3\"]", complete: true },
  ]);
  assert.deepEqual(rows.map(row => row.status), ["incomplete", "incomplete", "complete"]);
});

test("SKU rows keep combination checks and remove options above the list", () => {
  const editor = readFileSync(new URL("../src/ListingFieldsEditor.tsx", import.meta.url), "utf8");
  const panel = editor.slice(editor.indexOf('id="listing-variants-panel"'));
  assert.doesNotMatch(editor, /规格组合预览|来源价格|删除此 SKU|点击规格组合可修改属性/);
  assert.doesNotMatch(panel, /①|②|values.size\).join/);
  assert.match(panel, /净回款（\$）/);
  assert.match(panel, /removeSpec\(rule,key\)/);
  assert.match(editor, /combinationRows\[i\]\?\.status==="duplicate"/);
  assert.match(editor, /!completeKeys\[i\]/);
});
