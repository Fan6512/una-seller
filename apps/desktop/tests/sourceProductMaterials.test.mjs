import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const source = readFileSync(new URL("../src/SourceProductMaterials.tsx", import.meta.url), "utf8");
const app = readFileSync(new URL("../src/App.tsx", import.meta.url), "utf8");

test("collection detail renders one original product link before the draft", () => {
  const detail = app.slice(app.indexOf("function ProductDetail("), app.indexOf("<WorkingDraftEditor"));
  assert.equal(detail.match(/<SourceProductLink\b/g)?.length, 1);
  assert.equal(detail.match(/product\.source_url/g)?.length, 1);
  assert.doesNotMatch(source, /<details|<summary/);
  assert.match(app, /<WorkingDraftEditor[^>]+sourceProduct=\{product\}/);
});
