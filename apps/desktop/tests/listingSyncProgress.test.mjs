import assert from "node:assert/strict";
import test from "node:test";
import { listingSyncProgress } from "../src/listingSyncProgress.ts";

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
