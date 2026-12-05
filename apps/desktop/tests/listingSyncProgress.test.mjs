import assert from "node:assert/strict";
import test from "node:test";
import { listingSyncAggregateProgress, listingSyncProgress } from "../src/listingSyncProgress.ts";

test("listing sync progress is accurate and bounded", () => {
  assert.deepEqual(listingSyncProgress(25, 100), { current: 25, total: 100, percent: 25 });
  assert.deepEqual(listingSyncProgress(120, 100), { current: 100, total: 100, percent: 99 });
  assert.deepEqual(listingSyncProgress(100, 100, true), { current: 100, total: 100, percent: 100 });
  assert.deepEqual(listingSyncProgress(-5, 100), { current: 0, total: 100, percent: 0 });
});

test("unknown or invalid totals do not invent a percentage", () => {
  assert.equal(listingSyncProgress(12, null), null);
  assert.equal(listingSyncProgress(12, 0), null);
  assert.equal(listingSyncProgress(12, undefined), null);
  assert.equal(listingSyncProgress(Number.NaN, 50), null);
});

test("an unfinished scan or processing task never reports completion", () => {
  assert.equal(listingSyncProgress(100, 100)?.percent, 99);
  assert.equal(listingSyncProgress(100, 100, false)?.percent, 99);
  assert.equal(listingSyncProgress(100, 100, true)?.percent, 100);
});

test("multi-site progress uses one phase across scanning and processing scopes", () => {
  const progress = listingSyncAggregateProgress([
    { scan_complete: true, discovered: 100, processed: 1, total: 100 },
    { scan_complete: false, discovered: 80, processed: 0, total: 100 },
  ]);
  assert.deepEqual(progress, { scanning: true, current: 180, total: 200, ratio: 0.9 });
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

test("aggregate switches to processed counts only after every site scan completes", () => {
  const progress = listingSyncAggregateProgress([
    { scan_complete: true, discovered: 100, processed: 35, total: 100 },
    { scan_complete: true, discovered: 80, processed: 20, total: 80 },
  ]);
  assert.equal(progress.scanning, false);
  assert.equal(progress.current, 55);
  assert.equal(progress.total, 180);
  assert.equal(progress.ratio, 55 / 180);
});

test("mixed-phase aggregate progress stays below 100 percent until the run completes", () => {
  const progress = listingSyncAggregateProgress([
    { scan_complete: true, discovered: 100, processed: 100, total: 100 },
    { scan_complete: false, discovered: 100, processed: 0, total: 100 },
  ]);
  assert.equal(progress.scanning, true);
  assert.equal(progress.current, 200);
  assert.equal(progress.ratio, 0.99);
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
