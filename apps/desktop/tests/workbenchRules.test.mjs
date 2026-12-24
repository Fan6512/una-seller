import assert from "node:assert/strict";
import test from "node:test";
import {
  approvalBlockReason,
  closeRequestDecision,
  countApprovalOutcomes,
  createLeaveGuard,
  emptyProductPageFallback,
  saveFailureMessage,
  saveNeedsReadback,
  WINDOW_DESTROY_TIMEOUT_MS,
  WORKBENCH_SAVE_TIMEOUT_MS,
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
    assert.equal(saveNeedsReadback(code), false, String(code));
  }
  for (const code of [undefined,202,401,408,500,504]) {
    assert.equal(saveNeedsReadback(code), true, String(code));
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
  assert.equal(guard.phase(), "idle", "destroy failure must restore an actionable state");
  assert.equal(guard.hasPending(), false);
  assert.equal(guard.take(false), null);
  assert.equal(guard.cancel(), false);
  assert.equal(guard.beginClose(), true, "the user can retry after failure");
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

test("approval close requests do not reserve or poison the leave state machine", () => {
  const guard = createLeaveGuard();
  assert.equal(closeRequestDecision({
    approving:true, phase:guard.phase(), dirty:true, closeFailureAvailable:false,
  }), "blocked-approval");
  assert.equal(guard.phase(), "idle");
  assert.equal(guard.hasPending(), false);
  assert.equal(guard.beginSave(), false);
  assert.equal(guard.beginClose(), true, "navigation and close become available after approval ends");
});

test("close policy provides a native fallback after destroy failure only when clean", () => {
  const common = {approving:false,phase:"idle",closeFailureAvailable:true};
  assert.equal(closeRequestDecision({...common,dirty:false}), "allow-native");
  assert.equal(closeRequestDecision({...common,dirty:true}), "show-close-failure");
  assert.equal(closeRequestDecision({...common,approving:true,dirty:false}), "blocked-approval");
  assert.equal(closeRequestDecision({...common,phase:"closing",dirty:false}), "blocked-transition");
});

test("failed navigation can restore its leave intent without clearing dirty state", () => {
  const guard = createLeaveGuard();
  const navigate = {kind:"navigate",run:()=>false};
  assert.equal(guard.confirm(navigate),true);
  const intent=guard.take(false);
  assert.equal(intent,navigate);
  assert.equal(guard.phase(),"idle");
  assert.equal(guard.restore(intent),true);
  assert.equal(guard.phase(),"confirming");
  assert.equal(guard.hasPending(),true);
  assert.equal(guard.take(false),navigate);
});

test("save deadlines and timeout messages are consistent and localized", () => {
  assert.equal(WORKBENCH_SAVE_TIMEOUT_MS,20_000);
  assert.equal(WINDOW_DESTROY_TIMEOUT_MS,8_000);
  assert.match(saveFailureMessage({name:"TimeoutError"}),/等待超时/);
  assert.match(saveFailureMessage({name:"AbortError"}),/请求中断/);
  assert.equal(saveFailureMessage({name:"TypeError",message:"offline"}),null);
});

import { validProductTotal,lastProductPageOffset,listingTaskRefreshDecision } from "../src/productPaginationRules.ts";
test("product totals distinguish older API, zero, invalid and exact counts",()=>{
  for (const input of [undefined,null,-1,1.2,"5",NaN,Infinity])assert.equal(validProductTotal(input),null);
  assert.equal(validProductTotal(0),0);
  assert.equal(validProductTotal(101),101);
  assert.equal(lastProductPageOffset(0,20),0);
  assert.equal(lastProductPageOffset(20,20),0);
  assert.equal(lastProductPageOffset(21,20),20);
  assert.equal(lastProductPageOffset(101,20),100);
  assert.equal(lastProductPageOffset(9999999,24),99984);
});

test("listing count refreshes once for every genuine terminal transition, not each active poll",()=>{
  const task=(state,processed=2,saved=1,id="one")=>({id,state,processed,saved});
  const active=task("running");
  assert.deepEqual(listingTaskRefreshDecision(null,active),{changed:false,count:false,refresh:false});
  assert.deepEqual(listingTaskRefreshDecision(active,active),{changed:false,count:false,refresh:false});
  assert.deepEqual(listingTaskRefreshDecision(active,task("running",3,2)),{changed:true,count:false,refresh:true});
  for(const state of ["completed","failed","needs_review"]){
    const ended=task(state);
    assert.deepEqual(listingTaskRefreshDecision(null,ended),{changed:false,count:false,refresh:false});
    assert.deepEqual(listingTaskRefreshDecision(active,ended),{changed:true,count:true,refresh:true});
    assert.deepEqual(listingTaskRefreshDecision(ended,ended),{changed:false,count:false,refresh:false});
    assert.equal(listingTaskRefreshDecision(ended,task(state,2,1,"new-run")).count,true);
  }
  assert.equal(listingTaskRefreshDecision(task("needs_review"),task("retry_wait")).count,false);
});
