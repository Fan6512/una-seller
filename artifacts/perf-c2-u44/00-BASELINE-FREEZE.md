# PR #289 · U4.4 A–D · 阶段 0 基线冻结

- 冻结时间：2026-12-19（UTC+8）
- 仓库：`Fan6512/una-seller`，仅操作原 Draft PR [#289](https://github.com/Fan6512/una-seller/pull/289)，分支 `test/wh-perf-c2-alias`。
- 基线 HEAD：`82861ee88a1c75a19460d350dca720ea2df8d2b0`（`test(webhook): correct remaining gofmt differences`，2026-12-19 11:56:57 +0800）。
- 父提交：`c1d2f71be998d4171a13adf966ff5a3c3be47a04`（Merge main into test/wh-perf-c2-alias）。
- PR 状态：`OPEN` / `Draft` / `MERGEABLE`；base `main` = `5f8635301e0533f7787612e5d9e070632750c261`。
- 相对 main：merge-base = `5f8635301e0533f7787612e5d9e070632750c261`，behind=0，ahead=19。
- 基线核对：`git merge-base --is-ancestor 82861ee8... origin/test/wh-perf-c2-alias` 为真；基线之后 0 个提交；远端分支 tip 与指定基线完全一致，无需 reset 或覆盖任何工作。

## 基线精确 HEAD 的 CI

| Workflow | Run ID | 结论 |
|---|---|---|
| CI | [50440461875](https://github.com/Fan6512/una-seller/actions/runs/50440461875) | success（15 jobs：10 success，5 skipped：CI lane · Desktop browser and build、CI lane · Desktop unit tests、CI lane · WB06 PG17 and D3.3、CI lane · WB06 default pacing、Browser Extension MV3；`Go Backend` 聚合 success） |
| WH-PERF-01A isolated baseline | [50440461857](https://github.com/Fan6512/una-seller/actions/runs/50440461857) | success |
| Windows Desktop Build | [50440461892](https://github.com/Fan6512/una-seller/actions/runs/50440461892) | success |

历史失败候选（`09150473` run 50438292222 / `bec533a7` run 50439270677）保留原样，不重跑覆盖、不销账；本轮从已通过的 `82861ee8` 继续。

## 工作树与本地预检环境

- 本轮使用独立 worktree：`E:/tmp/una-pr289-u44`，detached HEAD = `82861ee8`；未改动主工作区（`codex/sku-matrix-1214`）。
- 本地预检工具链（仅预检，不替代 CI）：
  - Go `go1.26.11 windows/amd64`（`GOTOOLCHAIN=local`，`go.mod` 要求 `go 1.26`）。
  - PostgreSQL `17.6`（隔离数据目录 `E:/tmp/una-pg17-u44/data`，端口 55433，`fsync=on`、`synchronous_commit=on`、`full_page_writes=on`、`max_connections=100`），测试库 `una44_test`（由包内守卫派生 `una44_test_notifications`）。
  - CI 使用 PostgreSQL `17.12`；最终验收证据以精确 HEAD 的 GitHub Actions 日志为准。

## 本轮边界（未突破）

- 仅新增/修改测试文件、隔离实验 workflow 步骤与本证据目录；未修改任何生产运行时代码、迁移、依赖、`go.mod`。
- 不改变 400ms 原始 ACK 超时、8 个接收槽、连接池容量、并发或数据库连接池参数。
- 不部署、不重启生产、不启用 Worker、不执行 OTA、不执行生产写入；不修改其他 PR，不向 main 推送。
- 不删除、覆盖、重分类历史八条 UNKNOWN（见 `01-HISTORICAL-UNKNOWN.md`）。
