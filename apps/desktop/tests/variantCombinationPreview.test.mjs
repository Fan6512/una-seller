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

test("preview summary separates valid, duplicate and incomplete rows and keeps official-value guidance", () => {
  const editor = readFileSync(new URL("../src/ListingFieldsEditor.tsx", import.meta.url), "utf8");
  assert.match(editor, /有效 \\{combinationValidCount\\} · 重复 \\{combinationDuplicateCount\\} · 待补全 \\{combinationIncompleteCount\\}/);
  assert.match(editor, /与 SKU \\{row\\.duplicateOf\\} 相同/);
  assert.match(editor, /中文仅辅助阅读；提交以官方英文值或属性 ID 为准/);
  assert.match(editor, /focusVariant\\(index\\)/);
});
