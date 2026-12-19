# 本地预检记录（Windows · Go 1.26.11 · PostgreSQL 17.6）

说明：以下为提交前本地隔离预检，**不是**最终验收证据；最终证据必须来自精确 HEAD 的 GitHub Actions（Linux · PG17.12）。本地 PG17.6 与 CI PG17.12 版本不同，且 Windows 计时粒度对极短阶段有影响。

## 工具链与格式

- `gofmt -l internal/notifications/`：无输出（含新增 `perf_c2_u44_test.go`、`perf_c2_u44_ab_test.go` 与修改的 `perf_c2_db_revision_fence_test.go`）。
- `go vet ./...`：通过（无输出）。
- `go test -p 1 -count=1 ./internal/notifications`（含全部非 WH_PERF 用例与 `TestPERFC2DBRevisionFence`）：`ok ... 48.257s`。
- `go test -race`：本地无 C 编译器（gcc）不可用，本地 NOT_RUN；由 CI `WH and CS-05` lane 以 `-race` 执行。

## `TestPERFC2DBRevisionFence`（含 `u44_combined`）本地结果

- 总耗时 25.10s；全部既有子用例与新增 `u44_combined`（7.97s）PASS，无 SKIP。
- 新增子用例关键原始行：
  - `external_short_80ms`: status=200 committed, busy_probes=8, busy_rollbacks=8, commit_started=1, credentials=1, min_budget=286.698ms。
  - `external_deadline_600ms`: status=503 precommit_budget, busy_probes=29, busy_rollbacks=29, commit_started=0, credentials=0。
  - `receipt_short_80ms`: status=200 committed, stmt_term=0, commit_started=1, credentials=1。
  - `receipt_statement_timeout_350ms`: status=503 precommit_budget, stage=receipt_sql, stmt_term=1, server_rollbacks=1, client_deadline_sql=0, commit_started=0, credentials=0。
  - `lock_timeout`: status=503 precommit_budget, stage=receipt_sql, lock_term=1, server_rollbacks=1, commit_started=0, credentials=0。
  - `commit_short_80ms`: status=200 committed, receipt_job=1, credential=accepted_new。
  - `commit_deadline_600ms`: original_http=503 persistence_unresolved, original_credential=absent_unknown, readback_receipt=false, explicit_redelivery_http=200 accepted_new, generation=1, reuse_rejected=true, original_ack_unchanged=true。
  - `commit_deadline_followers`: peak_waiters=7, peak_active=1, commit_started=1, commit_err=1, precommit_reject=7, first credential=absent_unknown/readback_receipt=false。
  - `scope_and_epoch`: 403 不落库/不写凭据；合法请求 credential=accepted_new；跨 scope/epoch/attempt 负控通过。

## `TestPERFC2U44OpenR100D50AB` 本地结果（PG17.6，pool_max=12）

12/12 运行 PASS（总 34.08s）；每次运行 200 sent / 200 ACK / 0 明确拒绝 / 0 UNKNOWN / 0 client_drop；B 组每次 `credential_verified=[committed=305 rollback_absent=0 unknown_present=0 unknown_absent=0]`（105 预置 + 200 测量），守恒断言全部通过。

| arm | cache | round | order | ACK | 拒绝 | UNKNOWN | all P50 / P95 / P99 |
|---|---|---|---:|---:|---:|---:|---|
| A | cold | 1 | 1 | 200 | 0 | 0 | 1.604 / 3.095 / 3.758 ms |
| A | warm | 1 | 1 | 200 | 0 | 0 | 1.779 / 2.818 / 3.486 ms |
| B | cold | 1 | 2 | 200 | 0 | 0 | 2.278 / 3.508 / 4.594 ms |
| B | warm | 1 | 2 | 200 | 0 | 0 | 2.324 / 4.060 / 4.958 ms |
| B | cold | 2 | 1 | 200 | 0 | 0 | 2.382 / 3.971 / 6.121 ms |
| B | warm | 2 | 1 | 200 | 0 | 0 | 2.138 / 3.225 / 3.949 ms |
| A | cold | 2 | 2 | 200 | 0 | 0 | 1.758 / 2.936 / 3.628 ms |
| A | warm | 2 | 2 | 200 | 0 | 0 | 1.598 / 2.895 / 3.996 ms |
| A | cold | 3 | 1 | 200 | 0 | 0 | 1.607 / 2.810 / 3.710 ms |
| A | warm | 3 | 1 | 200 | 0 | 0 | 1.554 / 2.759 / 3.760 ms |
| B | cold | 3 | 2 | 200 | 0 | 0 | 2.365 / 3.704 / 5.063 ms |
| B | warm | 3 | 2 | 200 | 0 | 0 | 2.297 / 3.324 / 4.398 ms |

本地原始日志：`ab_local_run2.log`（704397 bytes，sha256 `2d4ee36f05874ba17b62b62aaa67c5760eb4b4e56639f625a29642cdf0b8f14c`，未入库，位于本轮工作区外临时目录）。

本地预检结论（不预设 A/B 优劣）：在低争用条件下两臂均 0 UNKNOWN，B 因每次 attempt 额外执行 attempt guard、凭据 INSERT 与两次 `set_config` 而 P50 高约 0.5–0.8ms；Windows 本地计时对 begin/commit/无争用 gate 等极短阶段出现 0s 粒度，阶段级数值不用于结论。B 的收益场景（有界等待把准入争用转为确定拒绝、避免 UNKNOWN）需以 CI 真实 PG17.12 负载结果为准。
