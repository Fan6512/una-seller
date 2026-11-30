import assert from "node:assert/strict";
import test from "node:test";
import { messageCardDisplay } from "../src/operationsMessageDisplay.ts";

test("message cards distinguish zero, absent and partial observations", () => {
  const missing = messageCardDisplay(undefined, 0, false, "待办");
  assert.equal(missing.count, undefined);
  assert.match(missing.title, /暂无可用数据/);
  assert.doesNotMatch(missing.title, /0\/0/);
  const unavailable = messageCardDisplay({ pending: null, observed_scopes: 0 }, 0, false, "待办");
  assert.equal(unavailable.count, null);
  assert.doesNotMatch(unavailable.title, /0\/0/);
  const zero = messageCardDisplay({ pending: 0, observed_scopes: 2 }, 2, false, "待办");
  assert.equal(zero.count, 0);
  assert.equal(zero.note, "");
  const partial = messageCardDisplay({ pending: null, observed_scopes: 1 }, 2, false, "待办");
  assert.equal(partial.count, null);
  assert.equal(partial.note, "部分范围已同步");
  assert.match(partial.title, /1\/2/);
  const unobserved = messageCardDisplay({ pending: null, observed_scopes: 0 }, 2, false, "待办");
  assert.equal(unobserved.note, "尚无已同步范围");
});

test("stale and overlapping claim uncertainty never imply extra excluded claims", () => {
  const card = messageCardDisplay({ pending: 1, observed_scopes: 1, uncertain: 1 }, 1, true, "索赔");
  assert.equal(card.count, 1);
  assert.match(card.note, /上次同步/);
  assert.match(card.note, /有索赔待核实/);
  assert.match(card.title, /显示上次同步结果/);
  assert.match(card.title, /可能包含已计入待办的索赔/);
  const staleNil = messageCardDisplay({ pending: null, observed_scopes: 1 }, 2, true, "待办");
  assert.equal(staleNil.note, "上次同步 · 部分范围已同步");
});
