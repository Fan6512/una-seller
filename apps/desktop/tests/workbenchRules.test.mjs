import assert from "node:assert/strict";
import test from "node:test";
import {
  approvalBlockReason,
  countApprovalOutcomes,
  createLeaveGuard,
  emptyProductPageFallback,
  productSaveNeedsReadback,
} from "../src/workbenchRules.ts";

test("batch approval distinguishes actual transfers, existing products and failures", () => {
  assert.deepEqual(countApprovalOutcomes([
    "created","already_approved","created","failed","already_approved",
  ]), { created:2, alreadyApproved:2, failed:1 });
  assert.deepEqual(countApprovalOutcomes(["already_approved"]),
    { created:0, alreadyApproved:1, failed:0 },
    "retrying a transferred source is not a new success");
});

test("deterministic write rejection does not lock the product editor", () => {
  for (const code of [400,404,409,415,422]) {
    assert.equal(productSaveNeedsReadback(code), false, String(code));
  }
  for (const code of [undefined,202,401,500,504]) {
    assert.equal(productSaveNeedsReadback(code), true, String(code));
  }
});

test("empty last page returns to the previous page without trapping navigation", () => {
  assert.equal(emptyProductPageFallback(48,0,24),24);
  assert.equal(emptyProductPageFallback(24,0,24),0);
  assert.equal(emptyProductPageFallback(0,0,24),null);
  assert.equal(emptyProductPageFallback(48,2,24),null);
});


test("approve button gives actionable feedback without bypassing selection and save", () => {
  assert.match(approvalBlockReason(0,false),/勾选/);
  assert.match(approvalBlockReason(0,true),/勾选/);
  assert.match(approvalBlockReason(1,true),/保存/);
  assert.equal(approvalBlockReason(1,false),null);
  assert.equal(approvalBlockReason(9,false),null);
});

test("100 repeated close requests admit one native destroy", () => {
  const guard = createLeaveGuard();
  let destroys = 0;
  for (let i = 0; i < 100; i++) {
    if (guard.beginClose()) destroys++;
  }
  assert.equal(destroys, 1);
  assert.equal(guard.phase(), "closing");
  assert.equal(guard.cancel(), false);
  guard.closeFailed();
  assert.equal(guard.phase(), "confirming");
  assert.equal(guard.hasPending(), false);
  assert.equal(guard.take(false), null);
  assert.equal(guard.cancel(), true);
  assert.equal(guard.beginClose(), true);
});

test("save in flight preserves the first leave intent and rejects discard", () => {
  const guard = createLeaveGuard();
  const close = {kind:"close", run:()=>{}};
  const navigate = {kind:"navigate", run:()=>{}};
  assert.equal(guard.confirm(close), true);
  assert.equal(guard.beginSave(), true);
  assert.equal(guard.confirm(navigate), false);
  assert.equal(guard.beginSave(), false);
  assert.equal(guard.cancel(), false);
  assert.equal(guard.take(false), null);
  assert.equal(guard.beginClose(), false);
  guard.saveFailed();
  assert.equal(guard.phase(), "confirming");
  assert.equal(guard.beginSave(), true);
  assert.equal(guard.take(true), close);
  assert.equal(guard.take(true), null);
  assert.equal(guard.beginClose(), true);
});

test("blocked approval and cancelled confirmation cannot discard or save edits", () => {
  const guard = createLeaveGuard();
  const navigate = {kind:"navigate", run:()=>{}};
  assert.equal(guard.confirm(null), true);
  assert.equal(guard.beginSave(), false);
  assert.equal(guard.take(false), null);
  assert.equal(guard.cancel(), true);
  assert.equal(guard.confirm(navigate), true);
  assert.equal(guard.cancel(), true);
  assert.equal(guard.take(false), null);
  assert.equal(guard.confirm(navigate), true);
  assert.equal(guard.take(false), navigate);
  assert.equal(guard.take(false), null);
});
