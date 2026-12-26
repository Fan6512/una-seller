import assert from "node:assert/strict";
import test from "node:test";
import {readFileSync} from "node:fs";
import { informationAuthorization, informationChannelLabel, informationIsFresh, informationPermission, informationSiteName } from "../src/operationsInformation.ts";

test("information center distinguishes authorization and explicit platform restrictions from unknown", () => {
  assert.equal(informationAuthorization("token_expired"), "访问令牌过期，等待续签或核实");
  assert.equal(informationAuthorization("refresh_unknown"), "续签结果待核实");
  assert.equal(informationPermission(undefined, "listing"), "刊登限制待核实");
  assert.equal(informationPermission(false, "listing"), "平台暂停刊登");
  assert.equal(informationPermission(false, "selling"), "平台限制销售");
  assert.equal(informationPermission(true, "listing"), "平台允许刊登状态");
});

test("old failed channel evidence is never labelled a successful current observation", () => {
  const snapshot = { checked_at: "2026-12-25T07:00:00Z", changes: [], errors: ["notices"] };
  assert.equal(informationIsFresh("2026-12-24T07:00:00Z", snapshot, "notices"), false);
  assert.equal(informationIsFresh("2026-12-25T07:00:00Z", snapshot, "mapping"), true);
  assert.equal(informationIsFresh(null, snapshot, "mapping"), false);
  assert.equal(informationChannelLabel("notices"), "官方公告");
  assert.equal(informationSiteName("MPE"), "秘鲁");
  assert.equal(informationSiteName("future"), "future");
  assert.equal(informationSiteName("constructor"), "constructor");
});

test("operations information uses the existing updater version and one page-owned read model", () => {
  const app=readFileSync(new URL("../src/App.tsx",import.meta.url),"utf8");
  const page=readFileSync(new URL("../src/OperationsPage.tsx",import.meta.url),"utf8");
  const panel=readFileSync(new URL("../src/OperationsInformationPanel.tsx",import.meta.url),"utf8");
  assert.match(app,/availableVersion=\{updates\.update\?\.version \?\? null\}/);
  assert.equal((page.match(/useOperationsInformation\(\)/g)??[]).length,1);
  assert.match(page,/state=\{information\}/);
  assert.match(panel,/availableVersion &&/);
  assert.doesNotMatch(page+panel,/checkForUpdate\(|from ["']@tauri-apps\/plugin-updater/);
});
