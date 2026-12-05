import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

const page = readFileSync(new URL("../src/ProductGroupsPage.tsx", import.meta.url), "utf8");

test("same-group editor hides internal revision counters", () => {
  assert.match(page, /有未保存修改/);
  assert.doesNotMatch(page, /事实版本 \{group\.facts_version\}|修订 \{group\.revision\}/);
});

test("same-group helper copy is concise and preserves the source lifecycle boundary", () => {
  assert.match(page, /保存原始资料与包装\\/成本字段；缺失参数不自动推断/);
  assert.match(page, /仍在采集箱、未转库且未加入其他同款组的 Amazon 商品/);
  assert.match(page, /删除组会删除组内采购信息与快照，来源商品保留/);
});
