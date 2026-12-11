import assert from "node:assert/strict";
import test from "node:test";
import { operationsDeadlineLabel } from "../src/operationsWorkRowDisplay.ts";

test("printed label cutoff is hidden from activity and named as dispatch deadline in todos", () => {
  const overduePrinted = { kind: "order", status: "label_printed", due_at: "2026-12-10T05:00:00Z" };
  assert.equal(operationsDeadlineLabel(overduePrinted, "activity"), null);
  assert.equal(operationsDeadlineLabel(overduePrinted, "todo"), "交运期限：");
  assert.equal(operationsDeadlineLabel({ kind: "order", status: "label_printed" }, "todo"), null);
});

test("other actionable deadlines keep their explicit labels", () => {
  assert.equal(operationsDeadlineLabel({
    kind: "order", status: "awaiting_dispatch", due_at: "2026-12-10T05:00:00Z",
  }, "todo"), "预计交运期限：");
  assert.equal(operationsDeadlineLabel({
    kind: "claim", status: "opened", due_at: "2026-12-10T05:00:00Z",
  }, "todo"), "处理期限：");
});
