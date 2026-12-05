import assert from "node:assert/strict";
import test from "node:test";
import { getBackgroundTasks, publishBackgroundTasks, subscribeBackgroundTasks } from "../src/backgroundTaskStore.ts";

test("background task store publishes only changed snapshots", () => {
  publishBackgroundTasks([]);
  let notifications = 0;
  const unsubscribe = subscribeBackgroundTasks(() => notifications++);
  const tasks = [{ id: "run-1", title: "商品同步", description: "已发现 5/10", progress: 0.25, status: "running" }];
  publishBackgroundTasks(tasks);
  publishBackgroundTasks(tasks);
  assert.equal(notifications, 1);
  assert.deepEqual(getBackgroundTasks(), tasks);
  publishBackgroundTasks([]);
  assert.equal(notifications, 2);
  unsubscribe();
});
