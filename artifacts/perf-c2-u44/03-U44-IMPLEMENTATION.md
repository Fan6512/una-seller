# U4.4-A 组合原型与 U4.4-B 实验实现说明（仅隔离测试）

本轮变更范围（均非生产运行时）：

- `backend/internal/notifications/perf_c2_u44_test.go`（新增，test-only）：U4.4-A 组合原型与 6 组子用例。
- `backend/internal/notifications/perf_c2_u44_ab_test.go`（新增，test-only）：U4.4-B `open_r100_d50` A/B 实验。
- `backend/internal/notifications/perf_c2_db_revision_fence_test.go`（+1 行）：在既有 `TestPERFC2DBRevisionFence` Race 入口注册 `u44_combined` 子用例。
- `.github/workflows/wh-perf-01a.yml`（+32 行）：在既有隔离 PG17 workflow 内新增 U4.4 A/B 步骤、证据断言与原始日志 artifact 上传；未改公共 `ci.yml`、未放宽任何既有门禁。
- `artifacts/perf-c2-u44/`（新增）：本轮证据目录。

未修改：生产 `receiver.go` / `postgres.go` / `worker.go` 等运行时逻辑、数据库迁移、`go.mod`/`go.sum`、400ms ACK 超时、8 个接收槽、连接池参数、并发配置、历史文档与历史证据。

## U4.4-A 组合原型

`perfC2U44CombinedSink` 在原有隔离实验代码上组合：

1. **U4.2 有界等待与预提交预算**：`Enqueue` 以原接收端 400ms deadline 计算 `cutoff = deadline - 100ms`（实验值 `perfC2CommitReserve`）；等待发生在单进程本地 gate（容量 1，位于池 `Acquire` 之前），等待者不占用数据库连接；gate 等待/退避/重试均受 `prep` deadline 约束；每次 COMMIT 前重新核对剩余预算 ≥ 100ms；COMMIT 始终使用原始 `ctx`，不新建超时。
2. **U4.3 服务端终止**：拿到 admission 锁后以事务级 `statement_timeout = 剩余至 cutoff - 50ms`、`lock_timeout = min(剩余, 150ms)` 执行真实 `webhookReceiptSQL`；仅当收到 SQLSTATE `57014`/`55P03`、原请求 `ctx` 仍存活、且显式 `ROLLBACK` 成功时才分类为 `precommit_budget`（503 明确拒绝）；COMMIT 前清除事务级 timeout 并重新核对 100ms 预留。
3. **独立 attempt 凭据**：每次事务 attempt 分配唯一 `attempt_id`，先取 Rank1 `pg_advisory_xact_lock(131001, attempt_id)` 再取原有全局 admission 锁（`pg_try_advisory_xact_lock(queueAdmissionLock)`，语义与生产一致，只是非阻塞 + 有界重试）；在**同一事务**内于 receipt SQL 成功后写入 `public.perf_c2_u44_attempt`，以 `WHERE EXISTS` 绑定完整 receipt 身份（store/owner/parent/app/user/topic/resource/event_key）+ attempt + fixture epoch(1) + outcome；行数不等于 1 即回滚报错。任何回滚（busy/预算/服务端终止/COMMIT 前预算不足）都不会残留凭据。
4. **独立核验**：`perfC2U44Verifier` 使用独立连接（非测量池）与独立事务，先 `pg_try_advisory_xact_lock(131001, attempt)` 排除在途原事务，再按 attempt+完整 scope+epoch 读取凭据；缺失返回 `absent_unknown`（不推断回滚），在途返回 `inflight_unknown`。核验结果只作证据，不回写原始 HTTP 分类。
5. **分类保留**：COMMIT 返回任何错误均保留 `persistence_unresolved`（503 UNKNOWN）；事后即使凭据/receipt 可回查到也不改判为 ACK。若预算在预写语句（BEGIN / attempt guard / try-lock）执行中到期且 `ROLLBACK` 无法确认，同样保留 UNKNOWN（不重分类为确定拒绝），账本记录 `rollback_unconfirmed_unknown` 并由独立核验确认无凭据残留。

`u44_combined` 子用例（`TestPERFC2DBRevisionFence/u44_combined`，CI 中以 `-race` 执行）：

| 子用例 | 验证点 |
|---|---|
| `external_guard/short_80ms`、`deadline_600ms` | 外部真实持全局 admission 锁：短持锁 busy probe 全部显式回滚后恢复并提交，凭据 `accepted_new`；长持锁耗尽预算、0 COMMIT、0 receipt/job/凭据残留；busy 回滚数 == busy probe 数；峰值 active ≤ 1、峰值 waiting ≤ 8、gate 释放归零 |
| `receipt_delay/short_80ms`、`statement_timeout_350ms` | 真实 receipt INSERT 触发器 `pg_sleep`：80ms 提交且 0 服务端终止；350ms 由服务端 `statement_timeout`(57014) 终止，原 ctx 存活（`client_deadline_sql=0`），显式 ROLLBACK 确认后才 `precommit_budget`，0 COMMIT/0 残留，凭据回读仍为 `absent_unknown` |
| `lock_timeout` | 触发器内等待外部持有的另一 advisory 锁：`lock_timeout`(55P03) 服务端终止 + 显式 ROLLBACK，`precommit_budget`，0 残留 |
| `commit_gate/short_80ms`、`deadline_600ms` | 真实 deferred constraint trigger 阻塞 COMMIT：80ms 提交且凭据 `accepted_new`；600ms 越过原始 400ms deadline → 原始结果保持 503/`persistence_unresolved`/stage=commit；凭据存在性与 receipt 严格原子一致；显式独立 redelivery 使用新 attempt，generation=1，原 attempt 凭据不被改写；跨 owner/epoch/attempt 读取均 `absent_unknown`；复用已提交 attempt_id 触发 23505 且不改写证据 |
| `commit_deadline_followers` | 首个请求真实 COMMIT 阻塞 600ms（越过 deadline），7 个跨店 follower 在预算内全部 `precommit_budget`（0 ACK、0 UNKNOWN 新增、0 落库/凭据），首笔保持原 UNKNOWN，峰值等待 7、峰值 active 1，验证原 admission lock 语义与连接/准入资源释放 |
| `scope_and_epoch` | scope 不匹配 fail-closed（403，无 receipt/凭据）；正确 scope 提交 1 条凭据；跨 scope/epoch/attempt 读取负控 |

## U4.4-B `open_r100_d50` A/B 实验

- 精确复现 `TestNotificationPostgresPerformanceTraffic` 的 `open_r100_d50`：7 个合成店铺 / 35 个 marketplace user / 3 个 topic（orders、shipments、claims）、105 条预置重复身份（35×3，经真实 receiver 写入，排除在测量窗口外）、200 个请求、100 rps 均匀投递、32 客户端并发槽、50% 重复目标（`i%100<50` 命中 `resource=999,event=perf-retry`）。
- A 组：原基线 `PostgresInbox.Enqueue`（仅以 test-only sink 包装采集阶段耗时，不改变行为）；B 组：U4.4 组合候选（`serverTimeout=true`，fixture epoch=1）。
- 同一进程、同一 PG17 实例、同一数据库、同一 receiver 实例参数（8 槽/400ms）、同一 traced 连接池配置（`MaxConns` 与测试库默认一致，两臂相同）；同一请求身份序列。
- 3 轮 × 两臂 × 冷/热缓存 = 12 次运行；每轮两臂顺序交替（round1 A→B，round2 B→A，round3 A→B）；冷缓存 = 新建 traced 连接池（新连接、空 pgx 语句缓存）并重置队列后首次运行，热缓存 = 复用同一连接池/连接立即再跑一轮。
- 每次运行记录：HEAD/runner/Go/PostgreSQL 版本/池参数/种子/轮次/顺序/缓存态、请求数/发送数/ACK/明确拒绝/UNKNOWN/客户端丢弃/拒绝原因、ACK 与全部响应 P50/P95/P99/max、连接池 `AcquireCount`/`AcquireDuration`/`EmptyAcquireCount` 增量、连接获取 P50/P95、gate 等待 P50/P95、admission 等待 P50/P95、receipt SQL P50/P95、凭据写入 P50、COMMIT P50/P95、服务端终止数、确认回滚数、独立凭据核验结果、候选峰值 active/峰值 waiting、采样到的数据库 advisory 等待者峰值与池 acquired 峰值。
- 逐请求原始行（`PERF-C2 U44 ab_request`，2400 行）与逐 attempt 凭据行（`PERF-C2 U44 ab_attempt`，B 组 ≥1830 行）全部写入 CI 原始日志，并作为 workflow artifact `wh-perf-u44-ab-<sha>` 上传；不预先假设 B 优于 A，不因 A/B 存在 UNKNOWN 而失败，仅对守恒/证据不一致硬失败。
- 每次运行的数据守恒断言：ACK 必须带 `committed` 证据；`precommit_budget` 拒绝不得落库；UNKNOWN 只回读不改判；fenced readback 集合与期望集合严格一致；receipt 唯一且无重复身份；receipt 计数 = 行数；job generation 与 receipt 分组计数严格相等；scope 一致性 SQL 为 0；B 组额外核验全部 attempt 凭据（committed 必须匹配、确认回滚必须 `absent_unknown`、commit_unknown 允许存在或缺失且与 receipt 原子一致）、commit 计数 = 种子 + ACK、凭据写入计数 = commitOK + commitErrors、跨 owner/epoch/attempt 负控。

## 已知限制（不宣称超出证据的结论）

- 候选为单进程 test-only 原型：本地 gate 容量 1 串行化 attempt；未证明多实例公平性、跨进程故障恢复、真实网络丢包或生产接线安全。
- 100ms COMMIT 预留、10ms 退避、150ms lock_timeout、50ms 服务端余量均为隔离实验变量，不是生产参数批准。
- 凭据表与 epoch 为测试夹具（`public.perf_c2_u44_attempt`，epoch=1），不是迁移，也不代表生产 proof 域/保留/清理/计量设计。
- 本轮 A/B 负载为合成 100 rps / 32 并发 / 50% 重复，不等于生产配额、持续 7 天吞吐或真实平台故障门禁。
- 本地 Windows PG17.6 预检中 `time.Since` 对极短阶段（begin/commit/无争用 gate）出现 0s 粒度；最终性能数值以 Linux CI PG17.12 日志为准。
