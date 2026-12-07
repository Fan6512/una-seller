import assert from "node:assert/strict";
import test from "node:test";
import { listingSyncAggregateProgress, listingSyncTaskPercent, listingSyncActivePhaseTitle, listingSyncCountLabel, listingSyncScopeCounts, listingSyncGroupTitle } from "../src/listingSyncProgress.ts";

test("scope counts clamp independently without mutating server data", () => {
  const a = {state:"running", scan_complete:true, discovered:120, processed:130, total:100};
  const b = {state:"queued", scan_complete:false, discovered:20, processed:0, total:100};
  assert.deepEqual(listingSyncScopeCounts(a), {total:100, discovered:100, processed:100});
  const result = listingSyncAggregateProgress([a,b]);
  assert.equal(listingSyncCountLabel(result), "发现 120/200 · 处理 100/200");
  assert.equal(result.ratio, .55);
  assert.equal(a.discovered, 120);
  assert.deepEqual(listingSyncScopeCounts({...a, total:null, scan_complete:false}), {total:null, discovered:120, processed:130});
  assert.deepEqual(listingSyncScopeCounts({...a, total:-1}), {total:null, discovered:120, processed:130});
  assert.deepEqual(listingSyncScopeCounts({...a, discovered:-5, processed:NaN}), {total:100, discovered:0, processed:0});
});
test("actual group scheduling state distinguishes queued, running, retry and review", () => {
  const row = (state, extra={}) => ({state, scan_complete:false, discovered:0, processed:0, total:100,...extra});
  assert.equal(listingSyncGroupTitle([row("queued")]), "商品同步任务排队中");
  assert.equal(listingSyncGroupTitle([row("failed"),row("queued")]), "部分站点失败，其余等待执行");
  assert.equal(listingSyncGroupTitle([row("failed"),row("running")]), "部分站点失败，其他站点继续同步");
  assert.equal(listingSyncGroupTitle([row("failed")]), "商品后台同步失败");
  assert.equal(listingSyncGroupTitle([row("retry_wait",{error_code:"listing_rate_limited"})]), "商品同步遇到限流，稍后自动继续");
  assert.equal(listingSyncGroupTitle([row("needs_review")]), "部分站点等待人工核实");
  assert.equal(listingSyncGroupTitle([row("needs_review"),row("queued")]), "部分站点待核实，其余等待执行");
  assert.equal(listingSyncGroupTitle([row("queued"),row("running",{scan_complete:true})]), "正在处理商品详情");
});
test("multi-site progress accumulates scan and detail work", () => {
  const progress = listingSyncAggregateProgress([
    { scan_complete: true, discovered: 100, processed: 1, total: 100 },
    { scan_complete: false, discovered: 80, processed: 0, total: 100 },
  ]);
  assert.equal(progress.scanning, true);
  assert.equal(progress.processing, true);
  assert.ok(Math.abs(progress.ratio - 0.4525) < 1e-10);
  assert.equal(listingSyncCountLabel(progress), "发现 180/200 · 处理 1/200");
});

test("aggregate progress waits for every unfinished scope to report a total", () => {
  const progress = listingSyncAggregateProgress([
    { scan_complete: true, discovered: 100, processed: 50, total: 100 },
    { scan_complete: false, discovered: 20, processed: 0, total: null },
  ]);
  assert.equal(progress.scanning, true);
  assert.equal(progress.current, 120);
  assert.equal(progress.total, null);
  assert.equal(progress.ratio, undefined);
});

test("aggregate retains discovery contribution after all scans complete", () => {
  const progress = listingSyncAggregateProgress([
    { scan_complete: true, discovered: 100, processed: 35, total: 100 },
    { scan_complete: true, discovered: 80, processed: 20, total: 80 },
  ]);
  assert.equal(progress.scanning, false);
  assert.equal(progress.current, 55);
  assert.equal(progress.total, 180);
  assert.ok(Math.abs(progress.ratio - 117.5 / 180) < 1e-10);
});

test("mixed-phase aggregate progress stays below 100 percent until the run completes", () => {
  const progress = listingSyncAggregateProgress([
    { scan_complete: true, discovered: 100, processed: 100, total: 100 },
    { scan_complete: false, discovered: 100, processed: 0, total: 100 },
  ]);
  assert.equal(progress.scanning, true);
  assert.equal(progress.current, 200);
  assert.equal(progress.ratio, 0.75);
});

test("regression: aggregate progress must not fall when the last scan finishes", () => {
  const a = { state: "running", scan_complete: true, discovered: 100, processed: 1, total: 100 };
  const before = listingSyncAggregateProgress([a, { state: "running", scan_complete: false, discovered: 80, processed: 0, total: 100 }]);
  const after = listingSyncAggregateProgress([a, { state: "running", scan_complete: true, discovered: 100, processed: 0, total: 100 }]);
  assert.ok(after.ratio >= before.ratio, "phase transition must not reset overall progress");
});

test("regression: a failed incomplete scan is not an executing scan", () => {
  const progress = listingSyncAggregateProgress([
    { state: "running", scan_complete: true, discovered: 100, processed: 50, total: 100 },
    { state: "failed", scan_complete: false, discovered: 60, processed: 0, total: 100 },
  ]);
  assert.equal(progress.scanning, false);
});

test("single scope transition preserves progress and only completion reaches 100", () => {
  const item = { state: "running", scan_complete: false, discovered: 100, processed: 0, total: 100 };
  assert.equal(listingSyncTaskPercent(item), 50);
  assert.equal(listingSyncTaskPercent({ ...item, scan_complete: true }), 50);
  assert.equal(listingSyncTaskPercent({ ...item, scan_complete: true, processed: 100 }), 99);
  assert.equal(listingSyncTaskPercent({ ...item, state: "completed", scan_complete: true, processed: 100 }), 100);
  assert.equal(listingSyncTaskPercent({ ...item, total: null }), null);
});

test("failed scope remains in denominator and does not set active phase", () => {
  const progress = listingSyncAggregateProgress([
    { state: "running", scan_complete: true, discovered: 100, processed: 50, total: 100 },
    { state: "failed", scan_complete: false, discovered: 60, processed: 0, total: 100 },
  ]);
  assert.equal(progress.total, 200);
  assert.equal(progress.processing, true);
  assert.equal(progress.scanning, false);
  assert.ok(Math.abs(progress.ratio - 0.525) < 1e-10);
  assert.equal(listingSyncActivePhaseTitle(progress, true), "部分站点失败，其他站点继续同步");
});

test("review and completed scopes do not keep scanning active", () => {
  const progress = listingSyncAggregateProgress([
    { state: "needs_review", scan_complete: false, discovered: 60, processed: 0, total: 100 },
    { state: "completed", scan_complete: true, discovered: 100, processed: 100, total: 100 },
  ]);
  assert.equal(progress.scanning, false);
  assert.equal(progress.processing, false);
  assert.ok(progress.ratio < 1);
});

test("empty task groups never invent an aggregate percentage", () => {
  const progress = listingSyncAggregateProgress([]);
  assert.equal(progress.total, null);
  assert.equal(progress.ratio, undefined);
  assert.equal(progress.scanning, false);
  assert.equal(progress.processing, false);
});

import { createBackgroundTaskStore, createRunNoticeTracker } from "../src/backgroundTaskStore.ts";
test("task store is session-local, stable and stale-aware",()=>{
  const a=createBackgroundTaskStore(), b=createBackgroundTaskStore();
  let n=0;const stop=a.subscribe(()=>n++);
  const tasks=[{id:"r",title:"同步",description:"发现 1/10",progress:.05,status:"running",scopes:[]}];
  a.publish(tasks);const first=a.getSnapshot();a.publish(tasks);
  assert.equal(a.getSnapshot(),first);assert.equal(n,1);assert.equal(b.getSnapshot().tasks.length,0);
  tasks[0].title="changed";assert.equal(a.getSnapshot().tasks[0].title,"同步");
  a.markStale();a.markStale();assert.equal(n,2);assert.equal(a.getSnapshot().freshness,"stale");
  a.clear();assert.equal(a.getSnapshot().tasks.length,0);stop();a.publish([]);assert.equal(n,3);
});
test("run notices are finite transitions including restart, attention and terminal",()=>{
  const tracker=createRunNoticeTracker();
  const run={id:"r",members:["a","b"],active:true,attention:false,label:"店铺",terminal:{kind:"success",title:"完成"}};
  assert.equal(tracker.reconcile([run])[0].kind,"info");
  assert.deepEqual(tracker.reconcile([run]),[]);
  assert.equal(tracker.reconcile([{...run,attention:true}])[0].kind,"warning");
  assert.deepEqual(tracker.reconcile([{...run,attention:true}]),[]);
  const resumed=createRunNoticeTracker(tracker.keys());
  assert.deepEqual(resumed.reconcile([{...run,attention:true}]),[]);
  assert.equal(resumed.reconcile([{...run,active:false}])[0].kind,"success");
  assert.deepEqual(resumed.reconcile([{...run,active:false}]),[]);
  assert.deepEqual(createRunNoticeTracker().reconcile([{...run,active:false}]),[]);
});
test("missing child membership is not a terminal result, and missing runs warn only once",()=>{
  const tracker=createRunNoticeTracker();
  const run={id:"r",members:["a","b"],active:true,attention:false,label:"店铺",terminal:{kind:"error",title:"失败"}};
  tracker.reconcile([run]);
  const incomplete={...run,active:false,members:["a"]};
  assert.equal(tracker.reconcile([incomplete])[0].title,"商品同步状态暂时不可用");
  assert.deepEqual(tracker.reconcile([incomplete]),[]);
  assert.equal(tracker.reconcile([{...run,active:false}])[0].kind,"error");
  const another={...run,id:"s"};tracker.reconcile([another]);
  assert.equal(tracker.reconcile([])[0].kind,"warning");assert.deepEqual(tracker.reconcile([]),[]);
  assert.deepEqual(tracker.reconcile([another]),[]);
});

test("partial active membership never creates repeated warnings or a higher live percentage",()=>{
  const tracker=createRunNoticeTracker(), store=createBackgroundTaskStore();
  const run={id:"r",members:["a","b"],active:true,attention:false,label:"店铺",terminal:{kind:"success",title:"完成"}};
  const task={id:"r",title:"同步",description:"真实完整范围",progress:.25,status:"running",scopes:[]};
  tracker.reconcile([run]);store.publish([task]);
  const subset={...run,members:["a"]};
  assert.equal(tracker.reconcile([subset])[0].kind,"warning");
  assert.deepEqual(tracker.reconcile([subset]),[]);
  assert.deepEqual(tracker.incompleteIds(),["r"]);
  store.publish([{...task,progress:.9}],tracker.incompleteIds());
  assert.equal(store.getSnapshot().freshness,"stale");
  assert.equal(store.getSnapshot().tasks[0].progress,.25);
  assert.deepEqual(tracker.reconcile([{...subset,active:false}]),[]);
  assert.deepEqual(tracker.reconcile([run]),[]);
  store.publish([{...task,progress:.3}],tracker.incompleteIds());
  assert.equal(store.getSnapshot().freshness,"fresh");
  assert.equal(store.getSnapshot().tasks[0].progress,.3);
  assert.equal(tracker.reconcile([{...run,active:false}])[0].kind,"success");
  store.publish([],tracker.incompleteIds());
  assert.equal(store.getSnapshot().tasks.length,0);
});
