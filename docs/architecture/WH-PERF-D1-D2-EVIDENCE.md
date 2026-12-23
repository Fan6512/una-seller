# WH-PERF V1.3.1 · 阶段 3 D1/D2 隔离联合研发

2026-12-21（北京时间）· 开工基线 `c81442a096a0b976e6b28b551b82e8b41f226f21`。

## 负责人授权与不可越界项

负责人单独批准阶段 3 D1/D2 的隔离联合研发范围。正式生产迁移、权限切换、旧池排空及 Worker 启用仍维持强制 HOLD。本授权仅允许执行隔离研发，不将 B1B-05 缺口改为通过，不改 [V1.3.1 开发计划](WH-PERF-V131-DEVELOPMENT-PLAN.md) 的原退出门槛，不自动授权阶段 4–7 或本 PR 合并。

- [#301](https://github.com/Fan6512/una-seller/pull/301) 已合并 `87f7340b`；[合并 CI 50718571553](https://github.com/Fan6512/una-seller/actions/runs/50718571553) SUCCESS（13 success / 2 scope skip）；[台账提交 CI 50719614869](https://github.com/Fan6512/una-seller/actions/runs/50719614869) SUCCESS。
- B1B-05 RESOURCE_HOLD：57 普通连接槽；两候选池30、直连1、批准的平台预算约束18、故障储备8；18 非历史实测峰值。旧 postgres 池未排空，完整15保留时总72>57。历史 Supavisor 15/user+db 与 200 client 未现场复读。所有生产强制门禁仍 HOLD。
- #283 开放，候选 0048/0049、migration registry 和 API 装配改动由该 PR 管理。阶段3仅以隔离 PG17、合成数据和模拟平台执行；正式迁移号、登记、共享 API 装配、公共 CI 发生重叠时暂停并协调。不改 #283/#288/#290/#287 等原分支，不恢复冻结性能实验。
- 复用 main 的 B1B 原语、[共同 writer 矩阵](WH-PERF-C2-V131-WRITER-MATRIX.md)、既有授权与业务接口。只在实际必要处拆小函数；不引入第二套账本、通用框架、额外消息系统或独立限流权威。

## 联合交付清单（开工，未实现/验收）

| 工作包 | 实现与必须验证的合同 | 状态 |
|---|---|---|
| D1 公共事务及 writer fence | Webhook、回放、发现、补偿使用同一物理键与完整最强锁声明，级内排序/碰撞合并；认领/恢复/清理操作锁先行；锁集合变化、部分取锁失败全回滚；F-03/F-04、物流反序锁反例 | PASS（隔离） |
| D1 授权与页原子性 | 全局店铺歧义拒绝，绑定授权世代及凭据；实际回放页（含空页、全重复页）复验；解绑、跨店、同店重绑拒绝且游标不推进；S-01/S-02 | PASS（隔离） |
| D2 容量及后台意图 | B1B 真实行数记账，App32 按活动任务净增量验证22+10/重复/部分合并/并发完成；版本、到期、单次消费与账本等待后终检；F-01 慢提交、崩溃、回收 | PASS（隔离） |
| D2 最小消费生命周期 | 隔离 Worker harness 预留退出空间、lease/实例/世代/授权 CAS；真实业务写入、账本、Proof 同事务，旧任务不可覆盖新工作；绝不启用现役 Worker | PASS（隔离） |
| D1/D2 联合故障验收 | 在真实迁移后的隔离 PG17 中复用 R02/R06/C2；真实旧二进制和 CLI 拒写、断链提交前后、未确认回滚、清理中断；S-03 按 attempt 独立核验 | PASS（隔离） |

> 状态更新（2026-12-21，隔离实现完成，未合并/未生产）：上表 PASS 仅指隔离 PG17 上新增候选入口与测试通过，不是生产迁移、角色切换、旧池排空、Worker 启用或阶段 3 整体退出批准。所有新入口仍只存在于 `d1_*_candidate.go` / `d1_contract.go` 及隔离测试中，未接入 API 启动、正式迁移或现役 Worker。

## 阶段 3 隔离实现增量（2026-12-21）

- 公共锁计划与授权世代：`d1_contract.go` 提供单一物理键计划（rank 0–5，级内全序、碰撞合并取最强模式、失败整笔回滚）、别名/店铺共享与排他锁、资源/冷却锁、授权世代触发器与 `d1AdvanceAuthRevision`、App32 后台意图状态机（PENDING/EXECUTING/DONE/DEFER/EXPIRED，数据库时钟到期、单次消费、配置版本校验、账本等待后终检）。
- 写入口统一：`b1bAdmitInTxMode` 作为 Webhook、回放、发现、补偿共用的收据/任务/账本/Proof 原子写入；`d1_receiver_candidate.go` 绑定全局店铺歧义、授权世代与每次尝试独立凭据；`d1_background_candidate.go` 实现隔离 `D1ReplayMissedFeedPage`、`D1DiscoverySweep`、`D1CompensationSweep`，回放取页前绑定凭据店铺/授权世代/offset/revision，页内（含空页、全重复页）在 rank 2 复验，App32 以 pre-page A + 原始页长 ≤32 判定并整页提交；未覆盖且受阻时发现/补偿不越过游标、不伪造收据。
- 最小 Worker：`d1_worker_candidate.go` 复用 B1BClaim/B1BFinish/B1BRetry 的 operation/lease/generation/auth CAS 与 Proof 预留，`B1BFinish` 的 Apply 在最终事务内执行真实业务写入；UNKNOWN 不盲目重试；旧世代完成只释放旧租约并记录 superseded，不覆盖新世代工作。
- 验证用例（本地隔离 PG17，`TEST_DATABASE_URL` 指向本机测试实例）：
  - `TestWHPerfD1D2IsolatedReceiverLedgerLifecycle`（接收→收据/任务→认领→业务 Apply→账本/Proof→对账）
  - `TestWHPerfD1D2ReplayPageAtomicApp32AndReconnect`、`TestWHPerfD1D2ReplayApp32Water`（22+10、全重复页、空页、同店重连拒绝且游标不推进、超 32 整页回滚）
  - `TestWHPerfD1D2IntentStateMachine`（版本失效、到期、单次消费、账本后终检、回收）
  - `TestWHPerfD1D2DiscoveryAndCompensationWriters`（覆盖/抑制、合法无伪收据、游标原子性）
  - `TestWHPerfD1D2AttemptVerifyIndependentOfLaterSuccess`（断链回滚 + 后续成功不追认首次尝试，S-03）
  - `TestWHPerfD1D2OldGenerationCannotOverwriteNewWork`（旧世代 superseded 不覆盖新工作）
  - `TestWHPerfD1D2IsolatedWorkerRealOrderWriter`（meli 包内真实通知 handler + 真实订单投影 writer + 账本/Proof 同事务）
  - 既有 `TestWHPerfB1B*`（R02/R06/C2 联合、受限角色正反例、旧角色拒写、跨连接 UNKNOWN/重启）回归通过。

先贯通一条实际完整的接收→持久收据/任务→认领→业务写入/完成→清理用例，再扩展其余写入口与故障边界。隔离迁移应用不占正式编号；隔离数据与角色使用测试专属凭据，禁止触及生产。

## 退出门禁与证据

沿用开发计划阶段3验收：已确认事件零丢失，零错误成功响应、跨店写入、旧授权写入、超额、账本漂移、资源泄漏；正常负载零 UNKNOWN。故障 UNKNOWN 保留原 HTTP 结果，按本次尝试独立核验，禁止盲目重试。测试按增量必要范围运行，保留原失败证据；完成联合实现后执行一次精确 HEAD CI 及独立复审，等待负责人合并批准。不因隔离测试成功绕过 B1B-05、真实角色/旧池、生产激活或阶段4开工审批。

当前裁决：`D1_D2_EXIT_HOLD / B1B-05_RESOURCE_HOLD / PRODUCTION_HOLD`。历史隔离实现和测试证据保留；以下增量修正须重新核验精确 HEAD，不构成阶段退出批准。

## 独立复审 7903628744 整改候选

- Worker：新增返回 seller 的最终全局 scope 校验，缩窄 Apply writer，返回 claim/finish/retry 操作身份及开始时间；未确认 claim 单列 UNKNOWN。
- Discovery：取页前绑定授权世代，持久 pending 页绑定世代，旧页/空页/rewind 终检；为有效候选桶初始化缺失检查点，并在未覆盖准入时复验冷却及读取协调。
- 批量准入：先统一资源物理锁计划，再准备收据/任务，再取 App32 排他栅栏并更新单桶账本及对账；过期租约 A/D 变化补共享栅栏。补偿抑制先消费 intent 再 finalize，恢复现行 SLA 查询。
- 接收 attempt 身份由请求 context 绑定，移除无界历史 map；Proof 旧候选表补 ALTER 升级语句。
- 本增量未在本地运行 Go/PG17（工具链不可用）；原 S-03 用例已调整为明确请求身份。仍须验证完整 HTTP 身份接线、读取协调并发栅栏、Repair/Recover/Prune 的全部等价锁序，以及各 P1 专项反例、DDL 重入与新库初始化。不得将此候选当成已通过复审。

## R3/R5 集中增量候选（2026-12-21）

- 上一精确 HEAD `a1107934`：CI 50747095792 SUCCESS（Core PG17、Meli Race、WH/CS-05 等）；Windows 50747095807 SUCCESS；WH-PERF-01A 50747095794 **FAIL**，job 156595401570，step 7（A2/A3 isolated baseline rounds）exit 1。step 6 三轮 baseline PASS，step 8 R1–R8 closure 未执行，step 11 U4.5 PASS。原运行保留，不重跑覆盖。日志接口 Transport closed，页面仅显示 exit 1；具体失败 case、round、断言与根因均 **UNVERIFIED**，不得认定抖动或本候选回归。A2/A3 已有 workflow/生产性能路径未改。
- R3：Webhook/Compensation tentative scope 不取行锁，完整 alias/store 物理计划后全局复验并锁 store；Webhook 走已锁资源的共同准备/记账。Prune 根据实际删除 D 行的 app 构造完整共享物理计划，Repair dead-job 先取共享栅栏，已有 Expire/Recover 共享栅栏保留。Discovery/Compensation 在最终未覆盖或抑制判断前使用 rank4 SHARE NOWAIT 表锁，覆盖现有行及缺失 coordination 行上的 DML。此为隔离保守栅栏，可能跨 app 互相阻塞，生产需独立设计并验证窄权限与共同 per-app writer 合同；候选 Claim 现存读取协调复核仍需审阅，不宣称全入口物理锁合同已闭合。
- R5：隔离 HTTP wrapper 在请求 context 和响应 header 绑定内部 UUID，不接受客户头；真实 HTTP 503/200 分别核验证明，增加并发两请求与响应关联的反例，不保留 map。此前 Worker claim/finish/retry 操作 ID 与开始时间继续保留。
- 新增 Prune/Repair intent 拒绝（含回滚后 D 行存在）、Discovery search 期间跨连接持有 coordination 写锁，以及 HTTP S-03 断链与并发身份专项。尚未在本环境执行 Go/gofmt/PG17（工具链不可用），必须以精确 HEAD CI 为准，不得把本候选当成审查 PASS。
- `D1_D2_EXIT_HOLD / B1B-05_RESOURCE_HOLD / PRODUCTION_HOLD`，不合并或部署、不改现役 Receiver/Worker/正式迁移/生产权限。

## R3/R5 最终整改候选（2026-12-21，本地 PG17 定向验证）

- 历史失败保留：上一精确 HEAD `a1107934` 的 WH-PERF-01A run `50747095794`（step 7 A2/A3 exit 1，具体 case 仍 UNVERIFIED）与 `0ba50d7c` 的 CI run `50750728658` / WH-PERF-01A `50750728818`（`b1b_ledger_test.go:839` 重复声明 `blocked :=` 导致测试编译失败）均保留，不改写为成功；后者在本候选修复为 `blockedAdmit`（该失败不是业务断言失败，但原 run 仍按失败记录）。
- F-03 锁序：`B1BExpireExhaustedLeases` 与 `B1BPrune` 先无锁发现候选并一次性声明全部被引用 operation（rank 1，含删除 proof 的 operation_id/original_operation_id 及待删 dead job 的 proof 引用），再锁/删 job(rank 3)、proof、app 栅栏(5a)、桶账本(5c)；DELETE RETURNING 与声明集合不一致时整笔回滚（`ErrB1BReconcileRequired`），不在持有低阶锁后回取 rank 1。`B1BRecoverOperation` 将新操作与原操作放入同一排序物理键计划（原操作为 try-exclusive 非阻塞栅栏，失败返回 `ErrB1BRecoveryFenceBusy`），不再在后续单独取第二个 rank 1。`B1BRepair` 保持先声明单 operation 再锁 job、guard、桶。
- 读取协调：`B1BClaim` 在新认领与幂等重放两条路径上均在 job 行锁(rank 3)之后、桶锁(5c)之前取 `d1LockReadCoordination`（表 SHARE NOWAIT，冲突 55P03→`ErrCapacity`），并在该栅栏下复核 coordination/cooldown；表 SHARE 保守栅栏跨 app 互斥的生产窄化合同仍未批准。
- R3 App 栅栏：Expire/Recover 终态/Prune dead job/Repair dead job/Finish/Retry terminal/Admit 新任务的 A/D 变更均取 app shared try-S 并前后双检 intent（既有保持），本轮补 Expire/Recover 的跨连接 intent 拒绝反例。
- R5 HTTP attempt：`newD1Receiver` 为每个请求生成 UUID，同时绑定请求 context 的 ID 与固定上限 64 段的请求内阶段标记（进入取连接、事务已开始、尝试各 rank 的 advisory lock、执行到 proof 阶段、commit/rollback 返回）。这些标记不量化等待时长，也不独立证明某把锁已取得或 proof 已提交；proof 行在业务同事务内以 `operation_id=attemptID` 写入并绑定 store/owner/parent/child/app/topic/resource/event_key/source/result（new/merged/duplicate），每 attempt 消耗 1 单位 proof 预算且随 30 天过期由 Prune 释放，无全局 map；`d1WebhookSink.Enqueue` 对缺失/非法请求凭据 fail-closed，不再自造脱离响应的 UUID。UNKNOWN（含超时、writer_active、窗口外缺失）保持原 HTTP 结果，不盲目重发、不被后续成功追认。
- 本地 PostgreSQL 17.2（EDB/zonky 二进制，127.0.0.1:55432，仅隔离测试库）定向执行并通过：
  - `TestWHPerfD1D2*`（含既有 11 项及新增 `TestWHPerfD1D2AttemptStageTraceAndRequestBinding`、`AttemptAdvisoryTimeoutUnknown`、`AttemptMissingCredential`、`ConcurrentAttemptIdentityBoundToEvent`、`MaintenanceDeclaresOperations`、`RecoverFenceBeforeTargetLock`、`ExpireRecoverAppFence`、`ClaimReadCoordinationFence`），全部非跳过；
  - `TestWHPerfB1B*` 全量既有淘汰/维修/恢复/跨连接 UNKNOWN 回归通过；
  - `internal/meli TestWHPerfD1D2IsolatedWorkerRealOrderWriter` 通过。
  - 未在本地重复运行整包全部测试、性能门禁与 A2/A3 基准；不计入 CI 替代。该轮精确 HEAD `c2574ed8`：[常规 CI](https://github.com/Fan6512/una-seller/actions/runs/50764711513)、[WH-PERF](https://github.com/Fan6512/una-seller/actions/runs/50764711529)（A2/A3 步骤成功）与 [Windows 工作流](https://github.com/Fan6512/una-seller/actions/runs/50764711511)成功；不适用于后续增量，不是生产或原生验收。
- 遗留限制：读取协调栅栏为隔离保守表锁；清理类维护路径不授予读取租约，租约资格仍由 Claim 在 rank-4 栅栏下终检；生产迁移/角色/旧池排空/Worker 启用仍未授权。
- `D1_D2_EXIT_HOLD / B1B-05_RESOURCE_HOLD / PRODUCTION_HOLD`，不合并、不部署、不做生产迁移、不切换权限、不排空旧池、不启用 Worker，等待负责人批准。

## Recover 物理键冲突复审整改

- Recover 在读取新操作或原操作的凭据前，仅按一份物理排序计划取得 rank-1 锁。异键仍保留新操作阻塞排他、原操作非阻塞排他；同键（不同 UUID 在相同 rank 哈希碰撞）只取一次非阻塞排他，不降级成阻塞等待。冲突时整笔回滚并返回 `ErrB1BRecoveryFenceBusy`；原操作锁被占用期间，已完成恢复的重放也可能暂时返回该状态，释放后仍按原凭据幂等重放。
- 定向 PG17 反例 `TestWHPerfD1D2RecoverPhysicalKeyCollision`：两条不同 UUID 固定碰撞，另一连接持有原操作锁时返回 busy，不写凭据、不变账本；释放后同请求成功，重放不重复消耗额度。
- R5 只保留现有请求内阶段诊断，不扩展监控或采集等待时长；对账以绑定本次尝试的持久凭据为准。
- [A2/A3 历史失败 50747095794](https://github.com/Fan6512/una-seller/actions/runs/50747095794) 原样保留；具体失败断言和根因仍未确认。后续同阶段成功不冲抵历史失败。
- 本增量只用于隔离验收；仍需本次精确 HEAD CI 与独立增量复审。生产权限、迁移、Worker、合并及阶段退出均未获授权。
