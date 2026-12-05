import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

const page = readFileSync(new URL("../src/ProductGroupsPage.tsx", import.meta.url), "utf8");

test("same-group editor hides internal revision counters", () => {
  assert.match(page, /有未保存修改/);
  assert.doesNotMatch(page, /事实版本 \{group\.facts_version\}|修订 \{group\.revision\}/);
});

test("same-group helper copy is concise and preserves the source lifecycle boundary", () => {
  assert.match(page, /保存原始资料与包装\/成本字段；缺失参数不自动推断/);
  assert.match(page, /仍在采集箱、未转库且未加入其他同款组的 Amazon 商品/);
  assert.match(page, /删除组会删除组内采购信息与快照，来源商品保留/);
});

const api = readFileSync(new URL("../src/collections.ts", import.meta.url), "utf8");
const backend = readFileSync(new URL("../../../backend/internal/httpapi/product_group_ai_copy.go", import.meta.url), "utf8");
const store = readFileSync(new URL("../../../backend/internal/collections/product_group_ai.go", import.meta.url), "utf8");

test("AI-03 generates and persists independent group copy steps without selling points", () => {
  assert.match(page, /generateGroupAI\("group_english"\)/);
  assert.match(page, /generateGroupAI\("group_translations"\)/);
  assert.match(page, /generateGroupAI\("member_titles", member\.id\)/);
  assert.match(api, /\/api\/v1\/product-groups\//);
  assert.match(backend, /ProductGroupAIStepMemberTitles/);
  assert.match(backend, /ProductGroupAIStepGroupEnglish/);
  assert.match(backend, /ProductGroupAIStepGroupTranslations/);
  assert.match(backend, /Return exactly \{\\"description\\":\\"\\"\}/);
  assert.doesNotMatch(backend, /selling_points/);
  assert.match(store, /SaveProductGroupAICandidate/);
  assert.match(store, /expectedInputDigest/);
  assert.match(store, /expectedFactsVersion/);
});

test("AI-03 candidate adoption is explicit and writes only the working draft", () => {
  assert.match(page, /采纳到该来源工作稿/);
  assert.match(page, /saveWorkingDraft\(sourceID/);
  assert.match(page, /expected_revision: draft\?\.revision \?\? 0/);
  assert.match(page, /采集来源快照与产品箱商品未被修改/);
  assert.match(page, /description_translation = undefined/);
});
