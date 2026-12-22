# WH-PERF V1.3.1 · B1B 单一 PR 证据表

2026-12-20 · B1B-01～03 候选交付（隔离候选，统一 PR #301 保持 Draft）

- 固定 main：`475e8bb7807d999c72af81b2bc72cf738fd92c14`（#300）。
- 目标分支基线：`bc81a8da78c734998f9e4ebf8bd2bc6da0a2f9cb`（PR #301 HEAD）。
- 候选实现提交：`234c2966083b83c00d4bf6c0365b786abbb11dec`（fast-forward，保留既有提交与首切片）。
- 正式范围及门禁见 [开发计划](WH-PERF-V131-DEVELOPMENT-PLAN.md)；不另建架构版本。

## 交付范围与隔离边界

- 新增 `backend/internal/notifications/b1b_ledger.go`：B1B-01 全局/桶容量账本、版本与调整 CAS；B1B-02 Admit/Claim/Retry/Finish/Expire/Repair/Prune/Recover 隔离候选与对账；B1B-03 持久操作/恢复凭据、Proof 预算与 UNKNOWN 核验。
- `b1b_ledger_test.go` 保留首切片 `TestWHPerfB1BReceiptJobConservation`，并追加 B1B-01～03 的隔离集成测试。
- 候选 DDL 仅由测试调用 `b1bApplyCandidate` 在隔离库创建，不登记正式迁移号（#283 的 0048 冲突保持）、不改 `migrations.go`、不接生产 Receiver/Worker/Replay/Discovery/Compensation、不改生产配置/角色/发送槽/冷却/授权锁。
- 未新建 PR、未恢复 #287/#288/#292、未改 #290 只读范围、未修改公共 CI。
- 候选 DDL 对新增表启用 RLS 并撤销 PUBLIC 权限；真实生产受限角色、策略、授权撤销与迁移回填仍属 B1B-04/06，保持 HOLD。

## 实现摘要

### B1B-01 完整容量账本

- `app.wh_b1b_global` 持久化 official/compensation/job 三类全局额度（各 20000，`allocated + unallocated = limit`，收据两类合计 ≤20000）；全局行以 `FOR UPDATE` 加锁并按实际影响行更新，延迟约束触发器校验桶分配合计等于全局已分配。
- `app.wh_b1b_bucket` 绑定 store/owner（复合外键 RESTRICT）与 application，分开记录 `official_used`、`compensation_used`、`active_used`、`dead_used`，`active + dead <= envelope`、`active <= active_limit` 等由 CHECK 与条件 UPDATE 双重约束；A 与 A+D 不重复计量，无跨桶借用。
- `app.wh_b1b_bucket_version` 保存不可变历史版本；Adjust 必须携带 CAS 版本与桶锁、禁止调到低于现有合法占用；Retire 仅在零占用且无历史行引用时释放原桶额度；桶身份/epoch/权属列不可改、桶与历史不可删除/复用；退休后同 scope 新桶获得新 UUID/epoch。
- 收据 `source` 合法值沿用 0020 已冻结检查（`webhook/compensation/missed_feed`）；same-class official/missed_feed 去重一致，compensation 与长期收据双向跨保留期碰撞均拒绝。
- 所有账本增减按实际 INSERT/UPDATE/DELETE 影响行数同事务执行；满额/证明不足/业务失败整笔回滚，仓位不漂移。

### B1B-02 完整生命周期与事务一致性

- 候选操作：`B1BAdmit`、`B1BClaim`、`B1BRetry`（含 24h deferred 终止、refund、cooldown、非终态重排）、`B1BFinish`、`B1BExpireExhaustedLeases`（多行按桶聚合）、`B1BRepair`、`B1BPrune`、`B1BRecoverOperation` 与 `B1BReconcile`。
- 终检覆盖 store/owner/application、桶 ID/epoch、generation、lease token/DB clock 到期、授权 revision（Claim 强制 `ExpectedAuthRevision > 0`，Finish/Retry 终检）、冷区/订单读取协调（定向与非定向认领在持锁后均复核）。
- 锁序遵循矩阵：writer(0) → operation(1) → store/scope(2) → job/receipt/resource(3) → bucket/ledger(5c)；Recovery 已修正为先锁 store/job 再取 bucket；Prune/Repair 先选候选/锁对象再按桶实际 delta。
- 业务写入通过 `B1BFinish(... Apply func(ctx, pgx.Tx) error)` 与账本/proof 同事务提交；注入业务错误或提交前失败时整笔回滚。
- 对账在 RepeatableRead 一致快照 + 桶行共享锁下比较实际行与账本，覆盖多计、少计/非法释放、错桶归属、孤立记录、证明 scope/历史版本归属、全局分配；发现差异拒绝相关安全操作，不自动覆盖账本。
- 跨连接验证使用隔离 PG 独立连接池与独立连接，真实 TCP 代理在服务端 COMMIT 完成前/后切断 socket，验证 `COMMITTED`、`CONFIRMED_ROLLBACK`、`COMMIT_UNKNOWN` 区分；UNKNOWN 原结果保持 Unknown，须经 writer 排他 fence 核验后才允许重试/恢复。

### B1B-03 持久恢复凭据与 F-05

- `app.wh_b1b_proof` 每条持久操作结果计 1 单位；绑定 operation_id、original_operation_id（恢复）、完整 scope、bucket、job incarnation、generation、token、result、DB 记录时间与最长 30 天保留窗；已在业务/账本/删除同事务写入。
- 预算不变量由表 CHECK `proof_used + proof_normal_reserved + proof_recovery_reserved <= proof_limit` 与所有条件 UPDATE 保证。普通新认领/新建活动任务/修复预留均保留至少 1 单位 `C_min` 恢复余量；恢复未决操作用尽该余量后暂停新认领，但已认领任务仍可 Finish 安全退出（新测试覆盖）。
- `C_min = 1` 来自真实实现最坏合法恢复路径：有原 claim 证明的 Repaired/Requeue/Terminal 恢复由 claim 预留的结果单位支付（`normal_reserved→used`）；仅“原写者已 fence 且无已提交证明”的 UNKNOWN 恢复需要额外写 1 条 recovery 结果行，故额外最坏写入为 1 行（不是 #287 fixture 的 2）。
- V1.3.1 保留的 7d/2h/30d、45s lease、8 attempts 与 24h deferred 语义保持。未决 proof 不可删除；Prune 仅删除已决且过期 proof 并按实际删除数扣减；过期/清理后缺失证明不再判定 `not_committed`，操作开始时间超出保留窗返回 `expired/UNKNOWN`。
- 核验命令 `B1BVerifyOperation` / `B1BVerifyAdmission` 需排他 writer fence 成功才允许断定缺失（否则 `writer_active/UNKNOWN`），已过期证明返回 `expired`，不将清理后缺失误判为回滚。

## 本地专项验证（PG18.6 替身；PG17 本地未执行）

- 环境：Windows x64，Go `go1.27.4 windows/amd64`；本地隔离库 `una_seller_test @127.0.0.1:5432`，服务端 `PostgreSQL 18.6`（`max_connections=100`、`superuser_reserved_connections=3`，测试连接使用本地 loopback `postgres`）。**本机没有 PG17 二进制，本地 PG17 运行 NOT_RUN；PG17 证据由精确 HEAD CI 的 PG17 Core lane 补充。**
- `gofmt -l backend/internal/notifications/b1b_ledger.go backend/internal/notifications/b1b_ledger_test.go`：空（已格式化）。
- `go vet ./internal/notifications`：PASS（无输出）。
- `TEST_DATABASE_URL=postgresql://postgres:postgres@127.0.0.1:5432/una_seller_test?sslmode=disable go test -v -p 1 -count=1 -run 'TestWHPerfB1B' ./internal/notifications`：**PASS（15/15 测试，27.709s）**
  - `TestWHPerfB1B01AllocationAndAdmission`
  - `TestWHPerfB1B01AllocationCASHistoryAndGlobalLimit`
  - `TestWHPerfB1B01AdjustmentOwnershipAndHistory`
  - `TestWHPerfB1B02LifecycleAndFinalChecks`
  - `TestWHPerfB1B02MultiRowExpirePruneRepairAndReconcile`
  - `TestWHPerfB1B02CrossConnectionUnknownAndRestart`
  - `TestWHPerfB1B02ReconcileDetectsHistoryAttributionDrift`
  - `TestWHPerfB1B02NewEpisodeWithDeadHistory`
  - `TestWHPerfB1B02RetryCooldownRefundAndReceiptRepair`
  - `TestWHPerfB1B03ProofBudgetAndF05`
  - `TestWHPerfB1B03ClaimedExitAtZeroHeadroom`
  - `TestWHPerfB1B03ConcurrentBudgetAndRecoveryTerminal`
  - `TestWHPerfB1B03VerifyWriterActiveUnknown`
  - `TestWHPerfB1B03RecoveryLiveLeaseAndSuperseded`
  - `TestWHPerfB1BReceiptJobConservation`（保留的首切片历史测试）
- `TEST_DATABASE_URL=... go test -p 1 -count=1 -timeout 600s ./internal/notifications`：**PASS（72.372s，全包回归；在同一 PG18.6 隔离库）**。
- `go test -race ...`：**NOT_RUN**（本机 `CGO_ENABLED` 不可用且无 gcc；由 CI PG17 lane 的 race 覆盖既有目标，本批新增测试的 race 未在本机执行）。

## 开发过程失败与修复记录

- 候选开发期间 `B1BVerifyOperation/B1BVerifyAdmission` 曾在状态赋值后被 `b1bRun` 覆盖导致错误丢失；已改为在事务结果返回后根据状态设置 `COMMIT_UNKNOWN` 与错误，并由 `TestWHPerfB1B03VerifyWriterActiveUnknown` 覆盖。
- `B1BRecoverOperation` 初版在读取原 proof 前先锁 bucket、再锁 store/job，逆锁序；已重排为 store(2)→job(3)→bucket(5c)，并以无证明/有证明两条路径重跑全部恢复测试。
- 独立复审指出的“缺失 proof 可能只是已清理”问题：已在 `B1BVerifyOperation`/`B1BVerifyAdmission` 引入 operation 开始时间保留窗，过期返回 `expired/UNKNOWN`；`B1BRecoverOperation` 对无原 proof 且超出 30d 保留窗直接 `ErrB1BProofExpired` 回滚，不写 `not_committed`。
- 独立复审指出的“writer 共享锁无法排除尚未取 op 锁的写者”问题：核验改为 try-exclusive writer fence，持有任意 writer SHARE 时返回 `writer_active/UNKNOWN`，并加 `writer SHARE only` 负控。
- `B1BClaim` 定向/非定向路径补齐冷却与订单读取协调锁内复核，并强制 `ExpectedAuthRevision > 0`；`B1BAdjust` 使用净增量校验全局额度；`B1BRetry` 保留 24h deferred 终止；均新增对应测试。
- 全局篡改测试改为真正触发延迟约束触发器（构造 `unallocated>=1` 的平衡篡改，Exec 成功、Commit 失败）。

## 未执行/限制项

- 本地 PG17：NOT_RUN（仅有 PG18.6）。
- 新增测试的 `-race`：本地 NOT_RUN（无 CGO/gcc）；CI Core 不使用 `-race` 运行全包，现有 lock/并发语义由并发集成测试覆盖。
- 真实 PostgreSQL 进程/服务重启：未在本机执行；`restart` 用同一隔离库上的新 `pgxpool`（新连接）验证持久化与恢复，不等价于真实服务进程重启。
- 生产受限角色/RLS 策略、迁移回填与生产接线：未执行（B1B-04/B1B-06 范围，保持 HOLD）。
- 真实平台/生产写入、部署、OTA：未执行，禁止执行。

## B1B-01～06 状态与后续阻断

| 项目 | 状态 | 依据/剩余阻断 |
|---|---|---|
| B1B-01 | PASS（隔离候选；PG17 CI Core 通过） | 全局/桶/历史/CAS/退休/守恒/对账与跨保留期碰撞测试通过；正式迁移号与生产角色未接入。 |
| B1B-02 | PASS（隔离候选；PG17 CI Core 通过） | Admit/Claim/Retry/Finish/Expire/Repair/Prune/Recover、终检、跨连接 UNKNOWN/重启/对账全部覆盖；真实 PG 进程重启与生产接线未做。 |
| B1B-03 | PASS（隔离候选；PG17 CI Core 通过） | Proof 身份/预算/C_min/F-05/UNKNOWN 过期与 writer fence/未决不可删/幂等/并发预留通过；race 与生产角色未做。 |
| 04 | HOLD | 受限生产 DB 角色、RLS policy/GRANT、全部 writer 接线、alias 全局唯一/S-01、授权版本维护仍未实现；候选 DDL 的 RLS/撤权不代表生产权限已限制。 |
| 05 | HOLD | 生产项目级配额、全调用者峰值、后台资格与清理/恢复空间签核未完成；不因本地测试通过而退出阶段2。 |
| 06 | HOLD | 空库/旧数据迁移回填、激活开关、停写/排空演练、与 #283 的迁移号协调未完成；本批未登记正式迁移。 |

## 精确 HEAD CI（候选实现 `234c2966083b83c00d4bf6c0365b786abbb11dec`）

- **CI run [50568879805](https://github.com/Fan6512/una-seller/actions/runs/50568879805)：SUCCESS（checkout 核验 HEAD = `234c2966...`）**
  - `CI lane · Core`（PG17 service，`go vet ./...`、`go test -p 1 -count=1 ./...`、`go build ./...`）：success；`internal/notifications` 全包在 PG17 上通过，覆盖本批新增 15 个 `TestWHPerfB1B*` 测试（本轮本地 PG18 验证后由该精确 HEAD CI 补足 PG17）。
  - `CI lane · WH and CS-05`、`CI lane · Meli Race`、`CI lane · Media Race and S3`、`CI lane · PG17 restart`、`CI lane · PG17 migration finance and guards`、`Desktop Frontend`、`Documentation consistency`、`Changed Files`、`Go Backend`：success；`WB06*`/`Desktop unit tests`/`Desktop browser and build`：skipped（按 workflow 变更范围跳过，保持既有规则）。
- **Windows Desktop Build run [50568879842](https://github.com/Fan6512/una-seller/actions/runs/50568879842)：SUCCESS**（PR 上实际 Windows 构建按 workflow 规则 skipped；仅 scope/previous-validation success）。
- **WH-PERF-01A isolated baseline run [50568879799](https://github.com/Fan6512/una-seller/actions/runs/50568879799)：FAIL（保留原始失败，未改动门禁或重跑取绿）**
  - 失败位置：既有 `TestNotificationPostgresPerformanceCommercial/near_full_100`（round 1，30s 级冻结基线），`uncertain_receipt ... request_index=1670 status=503 stage=commit error_class=deadline ... receipt_sql=2.407ms;commit=397.31853ms readback=present_without_ack`，以及后续 round 2 `hot80_worker`/`hot80_no_worker` 超时；`cumulative_failure=1`。
  - 根因定位：本批改动只新增隔离候选文件与测试文件，未改 Receiver/Worker/Replay/Discovery/Compensation/生产可执行 SQL；失败发生在既有准入路径 COMMIT 阶段 397.3ms 超过既定 400ms 截止产生 `present_without_ack`（与文档记录的历史慢 COMMIT 同类），不是 B1B-01～03 行为断言失败。未通过延长超时/降门禁/重复运行来掩盖。
  - 该失败保留为精确 HEAD 的 CI 记录，是否影响负责人对整体阶段的裁决不由本候选自行决定；B1B-01～03 的专项与 PG17 Core 证据为 PASS。

## 独立增量复审

- 另一模型只读复审（不修改文件）检查了容量守恒、锁序、Proof/UNKNOWN、对账与测试真实性，提出问题并逐项处置：
  - P1 已修：Recovery 锁序逆序（改为 store→job→bucket）；UNKNOWN 缺失证明在清理/过期窗口后误判 `not_committed`（增加 operation 开始时间保留窗、proof 过期检查与 `expired/UNKNOWN`；核验改为 try-exclusive writer fence 排除 pre-op-lock 窗口）；Claim 强制授权 revision 并补齐锁内冷却/订单读取协调复核；Adjust 按净增量校验全局额度；新增恢复凭据 `original_operation_id` 绑定与冲突拒绝；`b1bCheckBudget` 空断言修复。
  - P2 已处置：Retry 保留 24h deferred 终止语义；新增非终态 refund/cooldown、24h deferred、receipt Repair、Recovery live-lease/superseded 分支测试；代理断链匹配改为跨分包滚动缓冲；全局篡改测试改为真实触发延迟约束。
  - 保留限制/残余风险：真实 PG 进程重启未做（新连接池模拟进程/连接状态）；新增测试 `-race` 本地未跑；候选 DDL 非生产角色/迁移；生产接线/资源签核留 B1B-04～06。独立复审未发现容量超配、回滚漂移或跨连接可见性绕过。

## 裁决

**B1B-01-03_PASS / B1B_EXIT_HOLD**

- B1B-01/02/03 隔离候选实现、专项测试与 PG17 CI Core 证据通过；三项交付以本证据记录的实现/测试/CI/独立复审为准。
- PR #301 保持 Draft；不合并、不部署、不迁移生产、不启用 Worker、不进入阶段3。
- B1B-04（真实角色/RLS/接线）、B1B-05（生产资源签核）、B1B-06（迁移/回填/激活/停写）继续 HOLD；须在后续 B1B-04～06 集中完成后做整个阶段最终验收。CI 记录中 WH-PERF-01A 的既有性能门禁失败按上文原样保留，等待负责人裁决，不自行降低门禁。


## B1B-04 初次增量与 B1B-05 资源基线（待实际 CI）

- 在隔离候选保护触发器补齐 original_operation_id、parent_seller_id、notification_user_id、topic、resource_id、lease_until 的不可变校验；允许的 resolved 更新仍是单向。Allocate 先锁定并验证店铺父行，再获取全局额度锁，避免 Rank5c→Rank2 反序。
- 新增 TestWHPerfB1B04ProofIdentityAndCandidatePermissions：真实候选 proof 篡改 23514、正常 resolution 正控、四张候选表的非特权角色直接 SELECT/DELETE 42501、临时 SELECT grant 后 RLS 仍隐藏实际 bucket。角色、临时 grant 和 proof 均在隔离回滚事务内。此用例不是新版 EXECUTE 入口、全部 writer 接线或真实生产角色切换验收。
- B1B-05 项目级取证 [#301 补充回执](https://github.com/Fan6512/una-seller/pull/301#issuecomment-7877777001)：负责人截图 Nano/Free，Pool Size 15 每 user+db，Max Client Connections 200；管理接口 PG17.11.0.019，pg_settings 60/3/0，普通理论上界57。单实例 API 3 + migrate 3 + replay 3 + billing 两探针6 + CBT probe2=17，若同一 Session Pooler 且同时启动则需求超过15，另有直连备份1。平台6为快照，非峰值。候选方案是共享主池保持3、维护互斥、实例数/滚动重启及人工入口受控；目前无强制执行及签核，不得认为已落实。
- 旧精确 HEAD 7e4c07db：常规 CI 50570033934 SUCCESS、Windows 50570033976 SUCCESS（scope），WH-PERF-01A 50570033938 FAILURE（U4.4 open_r100_d50 A/B step；R1-R8、U4.5 step success），保留此前 50568879799 FAILURE。不得推断根因已知，不重跑取绿。
- 本增量由连接器提交；git TLS 默认校验失败，使用环境提供 CA 后缺少 git 登录，未关闭校验。当前环境无 Go 编译器或 PG17，gofmt/本地测试/新增 Race NOT_RUN，待实际 CI。B1B-04/05/06 和 B1B_EXIT 保持 HOLD；没有正式迁移、生产改动或发布授权。


## B1B-06 隔离回填候选（待 CI）

- 旧数据先于候选 DDL 注入，使用实际通知表与已批准的固定 scope bucket；兼容 DDL 重入，空库保持全局未分配而非自动造桶。
- b1bBackfillCandidateTx 先 try-exclusive writer fence，再维护专用 NOWAIT 表锁，拒绝尚未退出的旧事务（包括不遵守新 advisory fence 的旧写者）；该表锁仅覆盖本事务，不能代替实际生产角色撤权及持续停写。入口未接生产，未登记正式迁移。
- 只对实际新绑定的 NULL attribution 记录按 R_o/R_c/A/D 计量，旧任务 generation/attempts/时间等业务属性保持不变，新增 active 仅预留恢复单元。不创建历史 Proof、不推断 UNKNOWN 已提交、不自动增加容量。跨已退休 scope 的归属歧义、未排空的旧 lease（含已过期 lease）、旧执行未决、无批准 bucket、资源不足或对账差异都整笔回滚；保留原历史。
- 新增 TestWHPerfB1B06LegacyBackfill 和 TestWHPerfB1B06EmptyBackfill，预期覆盖空库、真实旧收据和 active/dead job、缺桶拒绝、F-05 余量不足、旧 lease、独立旧事务 NOWAIT 排空负控、中断前回滚再运行、重复回填、全局分配、历史 proof 不造假和差异不自动覆写。本地 Go/PG17/gofmt 未执行，等待精确 HEAD CI，不标为 PASS。
- 仍缺真实角色和持续停写/激活合同、实际旧二进制拒写、历史无法归属的业务裁决、正式迁移协调及生产资源强制点。保持 B1B-04/05/06 HOLD、B1B_EXIT_HOLD。未登记 0048 或改变生产运行链路。


## B1B-04/05 增量候选（待 CI）

- 修复候选 Claim 重放：先比较原 operation 的应用、topic、scope、job、bucket，再按 store→job→bucket 顺序复验未决且未过期的 proof、当前授权 revision、真实 token/gen/epoch/lease 截止及冷却/读取协调状态；拒绝时不返回凭据。历史 Finish/Retry 重放校验原 scope/bucket/epoch 与 proof 保留期，Recovery 重放复验 epoch；历史 outcome 不重新授权 GET。新增 TestWHPerfB1B04ClaimReplayRequiresLiveIdentity，验证错误身份、授权变更、过期 lease、冷却、后续世代、已解决凭据拒绝及合法重放守恒。未接生产执行链；全局 alias/真实角色及 writer 撤权仍未关闭。
- 新增 b1bValidateConnectionBudget 与 TestWHPerfB1B05SessionPoolBudget；按不同 user+database 的 Session Pooler 客户端峰值 1:1 保守计入服务器端，同时核对池上限、项目 Max Clients、PG 普通槽位（总数扣保留）、直连、平台峰值与额外故障储备。未知或重复 pool、缺失峰值、零额外储备和超限均 fail-closed；池内和额外储备必须由实际资源合同独立列项，不重复计量。测试的 Nano 15/200/60/3 是已知规格，需求数字为合成夹具，非实际峰值或签核。完整调用者清单、全实例/CLI/DBA 强制点与现场批准未取得，此 helper 非实际运行时限流器。
- 旧 HEAD dad6c3f 常规 CI 50580998448、WH-PERF-01A 50580998490 SUCCESS，原始失败证据仍保留。当前基线 7dae4903 的 50588018438、50588018495 尚在运行；新候选不抢占执行中的 CI。无本地 Go 编译器/PG17，新增用例与格式检查未执行；不得判 PASS。持续停写、旧角色撤销、正式激活/迁移合同和阶段退出全部 HOLD。


## B1B-04/06 切换前置增量（2026-12-20，待新 CI）

- 精确 HEAD `d19033deff4715bc030f1fb4ecdaada6564baad9`：[CI 50590058525](https://github.com/Fan6512/una-seller/actions/runs/50590058525) SUCCESS（10 success / 5 skipped，Core format/vet/test/build 实际执行）；[WH-PERF 50590058628](https://github.com/Fan6512/una-seller/actions/runs/50590058628) SUCCESS（R1–R8/U4.4/U4.5 实际步骤通过）；[Windows 50590058522](https://github.com/Fan6512/una-seller/actions/runs/50590058522) SUCCESS（仅范围与历史验证，实际构建跳过）。前一候选 7dae4903 三套 CI 同样 SUCCESS，保留全部历史失败。全包绿灯不替代新增用例逐项日志、Race 或真实重启。
- 04：新增 b1bCheckLegacyRole，在真实候选关系以及原通知/授权/冷却/发现表上，拒绝未知角色、直接/列级表写权、拥有者、NOINHERIT 可达角色及超级用户/BYPASSRLS/CREATEROLE/REPLICATION/app CREATE 权限。TestWHPerfB1B04LegacyRolePreflight 在回滚事务里用真实对象正反例覆盖继承组/SET ROLE、列级 UPDATE、TRUNCATE、BYPASSRLS 和撤权后的 42501。只是直接及成员关系权限预检，不证明 SECURITY DEFINER、旧二进制、生产动态 SQL/业务投影/全量角色及排空；没有生产接线，未执行角色撤销。
- 06：回填末端按 official/compensation/job 各自守恒而非合计，缺失零额度全局行也拒绝；新增真实候选表隔离负控。保持空库/旧数据、重入、差异不覆写、旧事务 NOWAIT 合同。不登记迁移号，不启用持续停写/激活开关。
- 05：真实签核仍需实际 API 主机与数据库运维记录，逐项提供最大同时运行实例数（包括滚动重启）、共享/独立池及维护互斥的强制位置、直接/平台峰值与额外故障储备，以及后台资格/清理恢复空间。不得把 10 条客户端快照、平台 6 条快照、Nano 15/200 或合成夹具当作全量需求。现有生产 postgres/BYPASSRLS 角色不可作为切换后受限角色。只允许脱敏统计，不需要 DSN/密码/Token。
- 当前阶段 2 未退出；阶段 3 才接入实际写入链和旧程序负控，阶段 6 完整切换演练，阶段 7 单独授权生产变更。新增候选无可用 Go/gofmt/PG17 本地工具链，未执行本地测试，等待精确 HEAD CI；未改生产、CI workflow、其他 PR、迁移登记或功能台账。


## B1B-04～06 集中候选及 U4.4 CI 取证修正（2026-12-20）

### 已完成的最终增量和历史结果

- 精确 PR HEAD `42a91233f9e44ed33caa51c0312c9324eae78b6b`：[CI 50608047469](https://github.com/Fan6512/una-seller/actions/runs/50608047469) SUCCESS（Core format/vet/test/build 实际执行，10 success / 5 scoped skips）；[Windows 50608047512](https://github.com/Fan6512/una-seller/actions/runs/50608047512) SUCCESS（scope，实际构建跳过）；[WH-PERF 50608047555](https://github.com/Fan6512/una-seller/actions/runs/50608047555) FAILURE（仅 U4.4）。不得改写既有运行结论。
- [原始 U4.4 artifact 17359385880](https://github.com/Fan6512/una-seller/actions/runs/50608047555/artifacts/17359385880)：实际 checkout `1000291e887f67c5ea02e8e7c885cb6cfba44a4f`，PG17.12，Go1.26.12，原日志 SHA256 `cde7ab157ca7f5ef5229e24cd5d65ee4cbf12cf6bd6b1e2e6a0faa146c0429da`。Go 12/12 子用例 PASS，2400 请求：2387 ACK / 13 pre_enqueue_503 / 0 UNKNOWN / 0 transport_unresolved / 0 client_drop。B warm round3 为 187 ACK，105 seed + 187 = 292 已发起/已提交/已记证的操作；其他五组各 305，共 1817，原固定 grep >=1830 失败。
- 负责人批准一次公共 CI 最小修正：仅在 WH-PERF-01A U4.4 step 中替换固定条数检查，按 12 个 cell 的请求索引、实际 503 且无 enqueue phase 的明确提前拒绝、B 实际 issued/唯一终态及 105 seed + 实际 ACK 的已提交凭据数验证。允许真实事务 retry 增加凭据，不能以其覆盖其他 cell 缺口。原 2400 请求、12/12、零跳过、Go 凭据分类和安全断言、原 R1–R8/U4.5、8 槽/400ms/负载/阈值均不改。U4.4 的固定条数不再被误用成独立拒绝率指标；各组拒绝仍单列，不能据此宣称吞吐/公平份额达标。
- 对已有绿灯 [artifact 17351557972](https://github.com/Fan6512/una-seller/actions/runs/50590058628/artifacts/17351557972) 与上述红灯 artifact 离线核对，2/2 守恒检查 PASS；人工篡改 5 种（删除/重复凭据、删除请求、提前拒绝状态不符、issued 不符）均拒绝；YAML 与内嵌 Python 语法 PASS。未重跑旧提交，未调整其他 PR 或 main。该验证不是新提交的 CI 证据。
- 06 新增隔离最终归属步骤 b1bSealBackfilledCandidateTx：完整预算输入及非空旧角色清单预检 → 真实对象旧角色写权预检 → 排他栅栏、NOWAIT 排空、实际增量回填和守恒 → 同事务将 inbox/job bucket attribution 改为 NOT NULL。新增一个集中 PG17 专项候选，覆盖未知预算、缺角色、仍可写身份拒绝，正常重入、无标签 UPDATE 23502 与整体回滚。此函数无生产调用者，不登记迁移，NOT NULL 仅是补充保护而非撤权/持续停写/激活权威。真实执行方须先撤掉全部间接写入、确保排空及资源签核。新增 Go 本地工具链与 PG17 不可用，专项待新精确 CI；不声称真实生产退出。

### 统一切换合同与剩余取证（不提前进入阶段3）

| 步骤 | 权威和拒绝条件 | 责任/证据 |
|---|---|---|
| 固定预算与身份 | 完整全调用者峰值、签核及受限角色；未知不取零 | B1B-05 现场回执；04 实际角色与继承/函数/外部入口目录 |
| 兼容扩展 | 仅增加候选列/账本/Proof，不占正式迁移号，不启动新写者 | 01～03 隔离；登记时确认 #283 0048 及最新 main |
| 停写及排空 | 禁止新旧写者，撤旧直接/继承/间接 DML，排空旧事务并保持 writer 排他；任何未识别身份或在途事务阻断 | 04 旧角色预检、06 NOWAIT；实际旧程序拒写和真实联合写者在阶段3，完整演练阶段6 |
| 回填与封口 | 空库、旧数据、真实受影响行增量、保留历史，拒绝未决 lease/归属歧义/额度不足/漂移；同事务核对每类账本并归属 NOT NULL | 06 隔离回填及封口；失败整笔回滚保持停写 |
| 激活 | 已完成对账、实际角色/写入入口、资源合同及版本化 writer epoch 均满足；任何缺口不放行 | 阶段3 联合真实入口、阶段6 完整演练，阶段7 负责人批准；本阶段候选无启动接线 |
| 恢复/删除 | 已确认 ACK 不可倒退；UNKNOWN 不盲重发；解锁前核验持久凭据；删除按原归属计量，保留历史，无逆迁移保证不得回滚至旧版本 | B1B-01～03 隔离候选；阶段3～6 联合故障注入；不以旧备份覆盖新 ACK |

B1B-05 当前现场已知：Nano/Free 15/user+db、200 客户端，PG17.11 60 总/3 保留/0 普通额外保留，普通理论上界 57。代码已知 API 共享池3；迁移3、回放3、两 billing probe 各3、CBT probe 2，直连备份1 为旧取证；同一池并发 17 > 15。建议运维合同为平时单 API、滚动最多两实例（6）及维护最多一个独立 CLI（<=3），则该组合峰值 9，余 6 并不是已签核或可自动借用的资源；须先证明进程数和相互排斥实际强制点，并单列人工/平台峰值与故障储备，不得与池峰值重复计量。前台保护、后台资格/轮转、保留与清理速率及恢复余量也须真实约束。没有现场证据不得以该建议值或瞬时 10 条连接替代真实上界。

**退出裁决仍 HOLD**：新增提交待 CI；隔离候选是研发交付，不等于真实运行签核。当前真实 API 主机、全量 CLI/人工/平台并发上界、受控身份/间接函数清单、实际强制点与负责人资源批准未取得。需由能访问现场的执行方一次性回填脱敏回执（不含 DSN/password/token）；之后对最终提交做一次独立复审。未完成项不得虚构 PASS，不擅自增加池、修改生产、合并或开工阶段3。


## 独立复审 P1 最小整改（2026-12-20）

- 固定审查基线 `1821b6619ba7d9a76fb420407272df4ae87a2322`，独立只读复审及现场回执 [#301](https://github.com/Fan6512/una-seller/pull/301#issuecomment-7888186786)：P0=0，代码 P1=1，B1B-04/05/06 硬阻断与 P2 保留。基线 [CI 50630589297](https://github.com/Fan6512/una-seller/actions/runs/50630589297)、[WH-PERF 50630589278](https://github.com/Fan6512/una-seller/actions/runs/50630589278)、[Windows 50630589262](https://github.com/Fan6512/una-seller/actions/runs/50630589262) SUCCESS；不重复旧 CI。
- 最小整改：b1bBackfillCandidateTx 的 ACCESS EXCLUSIVE NOWAIT 集合补齐 meli_notification_cooldowns 与 meli_order_discovery，现与 b1bCheckLegacyRole 九张保护关系一致。既有 TestWHPerfB1B06LegacyBackfill 中加入两个独立旧连接的零行 DELETE 负控（真实 ROW EXCLUSIVE，无父行/job row lock），分别要求 55P03 和确认回滚，复用后续正常排空/回填/重入/守恒正控。仅隔离候选，不能证明所有生产间接 writer 已被撤权，不能用它代替实际停写。未改公共 CI、生产 DDL、运行链、迁移号、其他 PR。新增负控待新精确 HEAD PG17 CI；不能沿用旧 HEAD 的绿灯签新增量。
- 现场只读回执确认单审计主机单 API、现行 stop→start、Session Pooler、API 3、备份直连1；真实角色 postgres owner+BYPASSRLS，人工 psql 未受控；平台6为快照，跨主机/实例上界、维护并发、平台峰值、额外故障储备仍缺证。保留阶段2硬门禁。建议优先冻结单实例 stop→start、维护统一互斥、分别建立池化与直连预算及受限角色/间接入口合同，并请负责人批准明确数值和强制实施范围。无生产改动授权，未知不能填0。阶段3联合实现、阶段6实际隔离演练、阶段7单独生产切换不得提前。
- 当前 `B1B_EXIT_HOLD`：只关闭候选 P1 代码遗漏，P2 与实际权限、预算、迁移激活未宣称完成；新 CI 通过后只需针对本 P1 增量复审。合并前等待完整硬门禁证据和负责人批准。


## B1B-04～06 简化管控集中整改（2026-12-21）

负责人批准单 API、stop→start、维护统一互斥、受限身份和独立资源预算的候选方案；未批准生产安装、撤权、迁移或启用。上一精确 HEAD `e11e4b971125a89e8e6f519f36ac2ce5a747a508` 的 [CI 50637655801](https://github.com/Fan6512/una-seller/actions/runs/50637655801)、[WH-PERF 50637655835](https://github.com/Fan6512/una-seller/actions/runs/50637655835)、[Windows 50637655766](https://github.com/Fan6512/una-seller/actions/runs/50637655766) 全部 SUCCESS。P1 的两个补锁负控包含于先前 Core 全包验证范围；不把 workflow 成功冒充逐用例日志或真实 Windows 构建。

### 候选执行边界

- 04：封口要求独立 LOGIN runtime，不能为当前迁移身份或其可达成员；复用九表直接/列级写权、owner、继承和特权拒绝预检。停写期间旧身份和 runtime 均不得经可调用的非系统 SECURITY DEFINER 函数/过程间接写入，不为未审核函数设置例外。真实数据库测试构造旧角色可执行的 definer 写入口、撤权前实际调用以及撤权后封口正控；非 LOGIN runtime 拒绝。该检查为保守拒绝，不是完整间接写入证明：普通函数的调用链、其他表/触发器、级联、平台管理员和外部身份仍须随真实写入矩阵处理。阶段3仅接入明确授权的实际 writer；本候选不授予新 runtime 写权，不把 fixture 角色用于生产。
- 05：独立核算每 user+db 的客户端峰值与可能留存的服务端连接；两独立业务身份的候选保守上界为客户端 3+3=6，服务端按完整 pool size 15+15=30（不能仅以 6 代替），备份直连至少 1。其他池必须逐一列入并去重，平台未重复计入的 backend 峰值、其他直连、额外故障储备均不能缺失。若只存在这两个池、直连仅备份1，普通 PG 57 槽给平台和储备合计最多 26，储备必须大于0；其他池、直连增加则进一步扣减。200 是客户端上限而非业务需求；平台快照6不是峰值。测试中的需求均为合成数据，不是负责人最终签核。
- 05/06：新增 Linux 候选 `scripts/ops/wh-b1b-host-gate.sh`，以两个本地 flock 文件实现单 API、维护/备份互斥、迁移同时占用两个锁；竞争返回75，不等待、不绕开。迁移获取顺序 API→maintenance；任何前台命令退出即由 OS 释放其锁（继承锁的在途子进程退出后才释放）。缺失锁目录和符号链接拒绝。离线脚本使用真实 flock 和合成命令验证 API 重复、维护与备份冲突、迁移双向排斥、退出释放、缺少初始化拒绝；本轮实际 PASS。不是 DB 限流器或跨主机分布式锁。

### 安装及未来切换合同（仅候选，未执行）

1. 确认唯一 API 主机；在受控的本地文件系统上由 root 预置固定目录（例如 /run/una-seller-b1b）及 api.lock、maintenance.lock，目录不得由运行账号修改，文件由 root 管理、仅授权组可访问；不能在活跃服务期间删除/替换/重建锁文件。重启由 root 先初始化。真实 ExecStart 和所有受控 CLI、备份使用同一路径、同一 gate、前台命令，以服务 cgroup 终止子进程；停用不受控 cron/直接入口，限制并撤掉旧共享连接凭据。管理员可绕过主机锁，跨主机亦不受此锁保护，必须独立控制凭据和入口；未确认时继续 HOLD。
2. API 固定池上限3，维护/CLI 最多一个且连接上限3，备份与维护共用锁；直连备份最低计1。所有额外平台/人工入口必须纳入显式预算；禁止额外独立 API 或滚动双实例，不自动借用余量。以上是安装前须验证的合同，脚本本身不改变或检查进程的数据库连接配置。
3. 分配受限运行身份，迁移/备份及 DBA 权限与运行账号分离；密钥不入仓库、不入日志。停止 API/维护、由 migration gate 持有双锁；撤旧入口、排空并执行已有 PG 排他 writer fence、九表 NOWAIT、回填/逐类对账/NOT NULL 封口。异常整事务回滚，保持停写。
4. 封口成功不自动恢复 API。确认完整资源预算、凭据、实际旧程序拒写、所有间接入口、已登记迁移和新 writer 版本后才由后续阶段的批准切换机制恢复；事故时保留 ACK/UNKNOWN 凭据，不退回可绕过账本的旧写者。完整隔离演练及生产切换分别遵循阶段6/7。

本轮环境：bash/flock 隔离自测 PASS；无 Go 编译器/gofmt 或 PG17，本地 Go 测试、Race 和真实 PG 重启 NOT_RUN，新增 Go/PG17 验收等待本提交自动 CI。不改公共 CI，不登记迁移，不改现役配置/权限/Worker。独立复审须在本提交实际 CI 后进行。B1B-04/05/06 和 B1B_EXIT 仍 HOLD：需要现场落实角色及运维强制、全量平台峰值及额外储备签核、停写/激活证据，未取得前禁止合并及进入阶段3。历史候选 PASS 与原始 CI 失败保留。


## B1B-04～06 现场激活前的旧池切换阻断（2026-12-21）

- 复用现场回执 [#301](https://github.com/Fan6512/una-seller/pull/301#issuecomment-7897029962) 与负责人预算批准[记录](https://github.com/Fan6512/una-seller/pull/301#issuecomment-7898386868)。现役 API 的 gate drop-in 已安装但未在维护窗口 stop/start；旧 postgres 仍为 owner/BYPASSRLS，新 runtime/maintenance 两独立 LOGIN 的连接上限3已现场实测，尚无业务授权。前一精确 HEAD d8f4fba1 的三套 CI 均绿；不重跑旧提交。
- 候选封口新增实际 current_database 下 runtime/maintenance/每个声明的 legacy writer pool 入参绑定；两个新池须各按3客户端和完整 Pool Size后端计，实际两个 LOGIN 的连接上限须在1～3，不可与迁移身份重合。旧池须逐一显式列入，即便客户端为0，只要未完成独立排空/no-reconnect 证明就预留完整 pool；不接受随意假设部分池后端。显式0不能与当前数据库仍可见的该旧角色 client backend 矛盾。该检查只排除已知反例，零快照不证明永久排空/全量清单，外部强制和签核仍必须完成。不执行 pg_terminate_backend，不修改生产连接配置。
- 批准目标 15+15+1+18+8=57；若旧 postgres pool 仍可能保留15，则总计72>57，即使旧客户端全部断开也拒绝。新增单一预算回归覆盖漏列、零客户端/全保留、批准目标下零旧池以及部分池假设；既有封口PG17回归扩展缺失旧池、无界维护角色反例；修复两新池可变数字指针共享。数字18是预算约束而非平台历史峰值，8为批准储备。新代码待精确HEAD CI，本机无 Go/gofmt/PG17 工具链，不宣称新增验证已通过。
- 实际运维顺序：在明确定义的维护窗口只激活已安装 gate（保持现役凭据），健康/回退；完成受限身份最小权限和真实 writer 接线的隔离验证（阶段3联合写入须按基线退出批准），旧凭据停用、排空、验证 pool 不再重建，平台可信上界和全量入口签核后才进入正式切换。禁止单独提前撤现役 postgres 权限、直接授予新受限角色广泛写权、或执行生产迁移。若不能证明旧池排空、平台峰值或安全回退则继续 HOLD。
- 本增量仅隔离候选，不新增正式迁移/生产 caller，不改公共 CI、其他 PR、main、生产配置或 Worker。B1B_EXIT_HOLD。
