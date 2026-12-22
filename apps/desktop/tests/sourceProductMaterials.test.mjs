import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const source = readFileSync(new URL("../src/SourceProductMaterials.tsx", import.meta.url), "utf8");
const app = readFileSync(new URL("../src/App.tsx", import.meta.url), "utf8");

test("workbench keeps original title and description collapsed as read-only source material", () => {
  assert.match(source, /<summary>查看原始采集资料（只读）<\/summary>/);
  assert.match(source, /<h3>原始标题<\/h3>/);
  assert.match(source, /<h3>原始描述<\/h3>/);
  assert.match(source, /<h3>原始亚马逊要点<\/h3>/);
  assert.match(app, /<SourceProductMaterials[^>]+title=\{product\.title\}[^>]+description=\{product\.description\}[^>]+points=\{product\.bullet_points\}/);
  assert.match(app, /<SourceProductHeading title=\{product\.title\} converted=\{Boolean\(product\.own_product_id\)\}/);
  assert.match(app, /<SourceProductMaterials[^>]+showTitle=\{!product\.own_product_id\}/);
  assert.match(source, /<h2 className=\{converted \? undefined : "una-visually-hidden"\}>\{title\}<\/h2>/);
});

test("original Amazon bullet points remain available in the collapsed read-only source disclosure", () => {
  assert.match(source, /points\.some\(text=>text\.trim\(\)\)/);
  assert.match(source, /<ol className="source-material-points">\{points\.map/);
  assert.match(source, /<summary>查看原始采集资料（只读）<\/summary>/);
  assert.match(app, /<WorkingDraftEditor[^>]+sourceProduct=\{product\}/);
});
