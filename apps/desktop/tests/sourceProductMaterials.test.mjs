import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const source = readFileSync(new URL("../src/SourceProductMaterials.tsx", import.meta.url), "utf8");
const app = readFileSync(new URL("../src/App.tsx", import.meta.url), "utf8");

test("workbench keeps original title and description collapsed as read-only source material", () => {
  assert.match(source, /<summary>查看原始采集资料（只读）<\/summary>/);
  assert.match(source, /<h3>原始标题<\/h3>/);
  assert.match(source, /<h3>原始描述<\/h3>/);
  assert.match(app, /<SourceProductMaterials[^>]+title=\{product\.title\}[^>]+description=\{product\.description\}/);
  assert.doesNotMatch(app, /<h2>\{product\.title\}<\/h2>/);
});

test("original source bullet points are not rendered a second time", () => {
  assert.doesNotMatch(source, /bullet_points|source-material-points|points\.map/);
  assert.match(app, /<WorkingDraftEditor[^>]+sourceProduct=\{product\}/);
});
