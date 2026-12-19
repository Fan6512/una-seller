# 历史 UNKNOWN 证据冻结与分类核验

本轮不删除、不覆盖、不重分类任何历史 UNKNOWN；事后回查只作为事件证据，不把 UNKNOWN 改算为当时成功 ACK。

## 1. 历史八条 UNKNOWN（#285 基线候选，保留原样）

- 来源 PR：`Fan6512/una-seller` PR #285（分支 `test/wh-perf-01a-baseline`），不是 #289。
- 精确 HEAD：`aca5d11268259b263c0101cec1a27cfa3e68382b`；CI merge checkout：`874f5b038d9db901b98a2d2f891d23bb6d6bbebe`（见日志 `WH-PERF-01A round=2 checkout=...`）。
- 运行：[WH-PERF-01A isolated baseline 49940175053](https://github.com/Fan6512/una-seller/actions/runs/49940175053)，job `PG17 Webhook admission baseline` `153925866107`，conclusion `failure`，created 2026-12-17T00:19:20Z。
- 位置：`TestNotificationPostgresPerformanceCommercial` 第 2 轮 `hot80_worker` 子用例（30.33s），时间戳 `2026-12-17T00:25:00.7915146Z`，原日志第 6388 行。
- 原始日志（`gh run view 49940175053 --repo Fan6512/una-seller --log`，完整下载 sha256 `8f9bef39dec87035e33ef56e2606343a08cfc1afe260c44b87d97696f91c9600`，摘录见 `01-aca5d112-49940175053-unknown-excerpt.txt`）：

```
WH-PERF-01A commercial_accounting case=hot80_worker scheduled=3000 sent=3000 new=2663 duplicate=0 rejected=337 client_drop=0 unresolved=8 reasons=map[persistence_unresolved:8 pre_enqueue_400:148 pre_enqueue_503:181]
WH-PERF-01A commercial_latency case=hot80_worker new=(n=2663 p50=3.818268ms p95=4.339288ms p99=7.364649ms max=73.731097ms) duplicate=(n=0) rejected=(n=337 p50=353.782µs p95=551.891µs p99=400.96614ms max=401.513484ms) launch_lag=(n=3000 p50=641.69µs p95=1.070547ms p99=1.137743ms max=...)
performance_commercial_test.go:386: unresolved or invalid load accounting
--- FAIL: TestNotificationPostgresPerformanceCommercial/hot80_worker (30.33s)
```

- 历史分类（八条）：
  - 全部八条为 `503` + `persistence_unresolved`（`reasons=map[persistence_unresolved:8 ...]`），在原始运行中被计为 `rejected=337` 的一部分，**不是** ACK，也**不是**确定回滚。
  - 该轮 `new=2663`（成功 ACK）、`rejected=337` = `pre_enqueue_400:148` + `pre_enqueue_503:181` + `persistence_unresolved:8`，`client_drop=0`，合计 3000 = `scheduled=3000`。
  - 该历史版本的测试代码尚未记录逐请求身份/阶段字段（`uncertain_receipt` 行是后续候选才加入的），因此八条 UNKNOWN 的逐请求 `event_key`/resource/owner 身份在原始证据中**不存在**，本轮不推测、不补造；可核验的身份为 run/job/HEAD/checkout/轮次/用例/行号/时间戳/聚合分类。
- 文档基线：`docs/architecture/WH-PERF-01A-BASELINE.md` 中关于 `aca5d112` 的八条 unknown 记录（第 109、135、168、185 行附近）保持原样，本轮未修改该文档。

## 2. 其他需保留的 UNKNOWN 历史（不冲抵）

- #289 历史失败候选 `2e235ff7ef630a062e9209f71945be52233bc960`：[PG17 50204744260](https://github.com/Fan6512/una-seller/actions/runs/50204744260) `open_r100` 200 sent / 161 ACK / 37 `pre_enqueue_503` / 2 `persistence_unresolved`（原日志 sha256 `aff0dfb98f17dce8290eb2c3d34288d810cb7f4068cbffd50a72fb029779fa52`）。该失败保留，不因后续候选通过而销账。
- #289 历史失败候选 `09150473`（run 50438292173 / 50438292222）与 `bec533a7`（run 50439270675 / 50439270677）：构建/格式失败保留。

## 3. 本轮核验方式

- 本轮仅新增测试文件、workflow 步骤与 `artifacts/perf-c2-u44/`；`git diff` 不触及 `docs/architecture/WH-PERF-01A-BASELINE.md`、历史 CI 日志或任何历史证据文件。
- 最终精确 HEAD CI 日志中复核上述历史记录仍存在且未被改写（见 PR #289 正文的最终证据段）。
