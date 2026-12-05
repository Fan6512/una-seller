import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

const page = readFileSync(new URL("../src/OwnProductsPage.tsx", import.meta.url), "utf8");

test("product-box save status does not expose internal revision counters", () => {
  assert.match(page, /有未保存修改/);
  assert.match(page, /dirty\?"有未保存修改":"已保存"/);
  assert.doesNotMatch(page, /修订 \{product\.revision\}/);
});
