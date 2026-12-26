# WH-PERF V1.3.1 · 阶段 3 收口与阶段 4 联合候选

状态：**DRAFT / STAGE3_EXIT_HOLD / STAGE4_EXIT_HOLD / PRODUCTION_HOLD**。基线 main `514838b1e3ef99119e4ad0a420b824873fb10bf9`（#303）；[主线 CI 50819806433](https://github.com/Fan6512/una-seller/actions/runs/50819806433) success。V1.3.1 及开发计划的退出门槛不变。未接入现役 Receiver/Worker，未注册生产迁移，未部署、撤权、排空、启用 Worker 或调用真实平台。

## 五项交付状态

| 交付 | 本次证据 | 退出判定 |
|---|---|---|
| 1. 后台公平调度 | 隔离候选持久化等待年龄、稳定 owner/operation 排序、过期删除、单活动意图及消费后重新排队；真实回放/发现/补偿候选入口复用同一注册 | PARTIAL：两个独立池测试通过，未证明双进程持续合法页的有限进展。主动观察续期、发现候选扫描与补偿枚举、回放响应变化仍需联合验收 |
| 2. B1B-05 | 2026-12-21 只读项目 PG17.11 查询：max_connections=60、superuser_reserved=3、reserved=0；观察到10条客户端后端（其中3条旧 postgres 后端，不含诊断本身） | HOLD：现场旧池尚存，未证明禁止重连；管理 API 未返回 Pool Size / Max Client Connections；未取得完整调用者峰值和真实平台上界，不签核 |
| 3. 旧写入口 | 扩充受限角色检查与 NOWAIT 排他封口，包含 missed-feed 游标、读取协调表、配置/意图/等待年龄表；在隔离 PG17 上新增授权反例 | PARTIAL：实际旧二进制和运维 CLI 的拒写回执未取得；既有模拟角色测试不替代真实程序，生产权限/在途验证未执行 |
| 4. Receiver 调度 | 候选在 8 生命周期槽内按本地域提示取得执行资格，再取连接；同域等待不占连接、冷域可越过阻塞热域；物理碰撞非阻塞，确认回滚并释放所有资源后至多重路由一次；外层400ms期限和晚成功拒绝 | PARTIAL：实际候选入口定向通过；未证明全负载、真实长 HTTP 或全部事务终止边缘满足原阶段4门禁 |
| 5. 同环境性能对照 | 源码池3、历史池4的小样本诊断，分冷热域报告；每次200核实对应操作凭据，两个桶账本核对一致 | HOLD：候选热点拒绝显著增加，不能称性能改善；原 §11 的场景、种子、48合法页、分桶拒绝率/P99、Worker/维护/ERP/旧协调器长事务与零 UNKNOWN 联合验收未完成 |

### 资源合同

沿用 #301 已记录的历史参数 15/user+db、200 客户端，不将其当成本次复读。候选预算 15+15+1+18+8=57，其中 18 为约束而非实测峰值；保留旧池15则 72>57。瞬时空闲数不代表可批准额度。任何新运行池、角色切换、旧池排空及真实生产协调栅栏需单独审批；本次仅 `BEGIN READ ONLY` 查询，未改变配置。

### 持久等待合同与边界

候选结构每应用最多4096条轻量观察记录，30秒续期，仅隔离参数、非生产预算或 SLA。不保存业务 payload；同页重试保持 DB 时间年龄，页或配置变化重新计龄；活跃 operation 不重复预约。按 DB 年龄和 C 排序的稳定 owner/operation 顺序授予唯一意图，真实页事务仍做原授权、容量、App32、冷却、token/epoch 校验。非持续观察者到期退出。上述机制不能单独证明扫描器没有饿死未被观察候选；需要原合法页与双进程实验，不能用扩大上限解决。

### 调度合同与小样本证据

候选不更改生产 factory。提示只来自应用与别名，数据库权威解析真实物理键。重路由事件只有真实事务确认回滚后才产生；UNKNOWN 不重试。重试仍受同一截止时间约束。原 R5 trace 只标记执行阶段，不用于计时、证明锁取得或证明提交。HTTP writer 设置读取、写入期限（支持该能力时），晚确认不得返回200。

PG17.2 本地隔离，Go 1.26.0；一次集中定向执行：
```sh
go test ./internal/notifications -p 1 -count=1 -v -run '^(TestWHPerfD1Stage4|TestWHPerfD1D2IntentStateMachine|TestWHPerfB1B04LegacyRolePreflight|TestWHPerfB1B06.*Backfill)'
```
9 个顶层测试、4 个对照子项实际 PASS，无 SKIP；2.982s（测试包执行时间，不含编译）。此前独立进程启动的 PG 连接拒绝为环境失败，修复测试启动方式后运行；不是业务断言通过。早期未提供隔离 DSN 的 SKIP 不计入通过。

小样本为同 fixture、同一60ms热物理锁，4热请求、2冷请求，前台模拟真实表读取。对照 #303 隔离路径与 stage4 候选（不是生产端的完整基线）；分桶如下，max 为客户端测量而不是 trace 或 P99：

| 池 | 路径 | 热 200/503 | 热 max | 冷 200/503 | 冷 max | 前台读取 |
|---|---|---:|---:|---:|---:|---:|
| 3 | 基线 | 4/0 | 111.46ms | 2/0 | 98.87ms | 4.76ms |
| 3 | 候选 | 1/3 | 93.19ms | 2/0 | 59.26ms | 10.58ms |
| 4 | 基线 | 4/0 | 124.50ms | 2/0 | 44.70ms | 4.37ms |
| 4 | 候选 | 0/4 | 45.86ms | 2/0 | 120.89ms | 6.63ms |

诊断记录不覆盖完整实验，不能宣称性能通过。热点提前拒绝明确保留；不能把低延迟但更高拒绝率当优化。下一步在此 PR 内集中修正候选的热点释放/等待决策；沿用 V1.3.1 原阈值，用原场景分桶、原 seed 验收，不整套重复执行。保留 [A2/A3 历史失败 50747095794](https://github.com/Fan6512/una-seller/actions/runs/50747095794)，具体断言及根因未确认；[#303 冻结提交专项 50775968242](https://github.com/Fan6512/una-seller/actions/runs/50775968242) A2/A3 通过不关闭该风险。出现再次失败或正常负载 UNKNOWN 时保全原证据，仅复现失败场景。

### 热点修正与定向复验

确认回滚后先释放事务、连接和执行资格，再等待同一请求剩余期限的三分之一（最多 100ms），按已解析的物理域最多重试一次。保留 8 槽、400ms 截止、UNKNOWN 不重试。短期锁等待不再被固定 5ms 重试放大为提前拒绝；这不承诺跨进程长锁都能在到期前成功。

隔离 PG17.2、相同 60ms 锁持有与 4 热/2 冷请求，只做原诊断的复验。将测试保留、仅把调度器换回未修版本的反例中，池 3、池 4 的热点均为 0/4，冷域均为 2/2。修正版本热点均为 4/4，冷域均为 2/2；各项提交凭据和两个容量桶核对通过。下列 max 为客户端耗时，不是 P99：

| 池 | 同轮基线热/冷 max | 修正后热/冷 max |
|---|---:|---:|
| 3 | 90.22 / 80.51ms | 133.34 / 18.83ms |
| 4 | 93.14 / 73.15ms | 134.83 / 22.71ms |

新的双进程定向用例让两个真实 Go 进程在同一活跃意图后先后排队，两个进程均调用实际回放入口并使用独立连接池。子进程复核本地连接、派生库名与测试归属后才写；旧等待者在另一进程首次完成前已提交，两侧各 12 条凭据、游标版本各 12、两桶对账一致。该用例通过（0.680s）；只证明本次受控跨进程顺序，不替代连续混合角色调度或 48 个合法页。

旧版隔离取证：从历史源码 `f0b67f4f60c0a197073cebc5d689bd9dc29d5736` 重建调用原 `PostgresInbox.Enqueue` 的外部进程，用隔离授权角色作正对照，确认能提交；使用已剥离写权限的非所有者角色再次执行，返回 PostgreSQL `42501`，收据/任务计数保持 1/1。原样旧版 `cmd/api migrate` 另返回 `42501`、非零退出。未启动旧 API 服务或 Worker，未使用真实部署二进制；生产旧池排空、重连围栏与其余运维入口均未验证。

**阶段 3/4 仍 HOLD。** W1 仍缺当前 Supavisor 配置、全入口并发上界和旧池围栏证明；沿用上方只读快照和估算，不签核。原 §11 的同环境混合负载门禁、失败场景归因及零 UNKNOWN 未证实；不以定向结果冲销 A2/A3 历史失败，不修改阈值。增量独立复审已复核本轮隔离修复及测试路径，不等同阶段退出复审。

## 合并和生产退出

当前不是最终可合并候选。后续只在本统一 PR 完成缺口，源码不扩大至阶段5；最终候选再做精确 HEAD CI 与独立复审，合并待负责人批准。生产继续 HOLD，须取得资源签核、实际角色及全写入口证明、旧凭据与池排空/禁止重连、读取协调栅栏及迁移/对账/恢复演练。所有既有门禁保持。

### 常规 CI 失败留档：双进程测试游标跨用例残留

[原始失败 50826405038 / Core](https://github.com/Fan6512/una-seller/actions/runs/50826405038/job/156862423771) 在 `07da89dc` 执行整个通知测试包时，双进程回放用例读取游标版本 16，期望 12；同次 [WH-PERF 基线 50826404583](https://github.com/Fan6512/una-seller/actions/runs/50826404583) 通过。前序两个回放测试共推进同一测试应用/主题/店铺游标四次；游标表没有店铺级联删除，清理测试店铺并不清除此游标。孤立运行没有这四次历史，因而单跑未暴露问题。

只修测试夹具：独立应用标识贯穿载荷、容量桶、意图和查询；用例开始验证游标不存在，结束只清理自身两条游标；先到者凭据按应用、主题、店铺和准确商品验证。每进程仍要求 12 条收据、游标版本 12 及账本一致。不动业务代码、调度时限或性能门槛，不覆盖原始红灯，也不据此关闭 A2/A3 或阶段退出门禁。

PG17.2 定向负对照只依次运行上述三例：原夹具复现 16/12，修正后 3/3、零跳过（0.818s）。额外在同进程 `-count=2` 诊断中，新双进程用例两次均过，但第 2 轮旧 App32 用例从其共享历史偏移 8 起步；未恢复或修改旧测试的同进程重跑语义。常规 CI 使用 `-count=1`，其整体结果单独核对。

### 50831365335 · COMMIT 超时留档及候选安全收紧

精确 HEAD `bc7533f9`，[Core/常规 CI](https://github.com/Fan6512/una-seller/actions/runs/50831365600) 成功，专项实际 checkout `57389004714a11fa627262e8e9a0235ca86c9492`。R1–R8 第1轮 `TestNotificationPostgresPerformanceCommercial/hot80_no_worker` 失败；原始 [request 1069](https://github.com/Fan6512/una-seller/actions/runs/50831365335/job/156879169041#step:8:2464) 的 COMMIT 阶段 398.103277ms，HTTP503、deadline、回读 present_without_ack；3000发出、2585 ACK、415拒绝、1 persistence_unresolved。保留原断言及红灯，不归因为 A2/A3 或数据库抖动。原商业基线走旧 Receiver/Enqueue，不是隔离候选。此前[同子场景定向复测](https://github.com/Fan6512/una-seller/pull/304#issuecomment-7917443242) 在本地 PG17.2、池4 中零 UNKNOWN、对账通过；与 CI PG17.12/负载不同，不消除原风险。

本轮只修隔离候选 `b1bRun` 的明确合同缺口：回调结束后若原期限已经耗尽，直接走已有独立有界回滚，不发 COMMIT；只有明确回滚结果或已知事务中止的服务器 ERROR 才判定已回滚，连接异常、40003/08007、FATAL、未知错误和回滚未确认（包括仅有 ErrTxClosed）均保持 UNKNOWN。无新等待/重试、无延长 deadline、无关闭同步提交；不改旧 Receiver/Enqueue。此修复不是原始 398ms 的根因证明，不能把候选错误分类改进当成商业基线性能通过。

定向无数据库单元测试 `TestWHPerfB1BCommitOutcomeClassification`、`TestWHPerfB1BExpiredBeforeCommit`：2个顶层用例、12个子项 PASS，包执行0.007s；覆盖明确结果、未知状态、期限已取消、回滚未确认。真实数据库故障场景仍以既有 PG17 自动门禁为准，未手动重跑完整专项。R1–R8 新增仅失败时上传已有原始日志的 artifact（30天，与现有专项一致），不新增任何测试轮次、不改变判断。YAML 解析及条件/路径检查通过。

阶段3/4和生产继续 HOLD；精确候选自动 CI 与独立增量复审仍待完成。

### 阶段收口 · 事务结果跨后台入口传播

截至 2026-12-22，精确 HEAD `d5be9882` 的[常规 CI](https://github.com/Fan6512/una-seller/actions/runs/50837849021) 13成功/2范围跳过、[WH-PERF 专项](https://github.com/Fan6512/una-seller/actions/runs/50837849067) A2/A3、R1–R8、U4.5 R500均通过，[Windows](https://github.com/Fan6512/una-seller/actions/runs/50837849078) 范围检查成功/原生构建未执行。历史失败原样保留。

收口源码检查发现：`b1bRun` 的未确认回滚可同时包含业务拒绝和回滚错误；此前 D1 后台入口直接返回联合错误，补偿可能按容量/授权拒绝吞掉 UNKNOWN，意图注册也可能暴露可重试 busy。回放、发现、补偿此前对任意错误均尝试 abort。现在统一按事务 State 传播；未确认结果只返回 `ErrD1OutcomeUnknown`（不向 errors.Is 暴露业务拒绝），不主动 abort、不推进游标、不继续该轮补偿。仅确认回滚才能尝试释放旧意图，释放未确认同样保留 UNKNOWN。控制事务在未确认时不返回暂态游标或授权版本。原 token/epoch/数据库到期围栏不变；没有接入现役入口。

本地仅执行 `TestWHPerfD1UnknownNeverBecomesRetryable`、`TestWHPerfB1BCommitOutcomeClassification`、`TestWHPerfB1BExpiredBeforeCommit`，3项通过、包执行0.014s；新用例覆盖7种业务原因与回滚未确认组合，以及提交成功、确认回滚后释放、释放未确认三种边界。此为就地单元反例，真实数据库联合验收依靠现有自动 CI，未手动重跑完整专项，也未变更性能阈值。

**研发裁决**：即便本次自动 CI 全绿，仍仅可评价隔离源码交付；不等同 §11 实际候选同环境混合负载、48合法页/冷热分桶/持续公平验收，更不等同 B1B-05资源签核或真实旧程序及 CLI 全入口拒写。剩余证据集中核对，非阻断历史诊断不额外轮跑；正式阶段退出及生产保持 HOLD，合并前等待负责人批准。


### 50931184553 · 旧 Receiver 定向整改（负责人授权范围扩展）

精确 HEAD `b64c15dc`，[常规 CI](https://github.com/Fan6512/una-seller/actions/runs/50931184850) 成功，[WH-PERF](https://github.com/Fan6512/una-seller/actions/runs/50931184553) R1–R8 失败，A2/A3、R500 通过；[定位回执](https://github.com/Fan6512/una-seller/pull/304#issuecomment-7931619055)。原始 artifact 17493732413，24 份日志中 23 份 PASS。第2轮 near_full_100：8 UNKNOWN（7 admission absent_at_fence、1 commit present_without_ack）；hot80_worker：5 UNKNOWN（3 admission absent_at_fence、2 commit present_without_ack）。原失败仍有效；未证明 PostgreSQL/宿主机底层延迟原因。

2026-12-22 负责人明确批准扩展至旧 Receiver 定向修复。旧 live Enqueue 原来用同一个 400ms 期限等待连接、全局锁、SQL 和 COMMIT，可能在临近期限时才提交。现在在原期限内为同步 COMMIT 保留至少 100ms（检查时），准备阶段 SQL 使用动态 transaction-local statement_timeout，额外留 50ms 以接收服务器错误；保持更严的已有数据库超时，提交前恢复原设置。未获取连接或明确回滚才可返回 precommit_budget；回滚未确认、COMMIT 错误仍 UNKNOWN，不延长 ACK 期限、不重试、不把 readback 变成 ACK。原全局锁、同步提交、收据/任务原子性、去重、授权、容量及后台入口不变。预留只能避免准备阶段挤占提交时间，不能保证实际磁盘/网络 COMMIT 延迟小于期限。

测试只调整旧路径三种受控阻塞的预期（验证明确回滚和原有不存在、重放、generation 合同），新增回滚未确认单元反例和实际延迟 COMMIT 的 UNKNOWN/重放反例。商业负载独立报告 precommit_budget 拒绝，现有零 UNKNOWN、容量、严格对账及场景/种子保持；不把提前拒绝计为 ACK 或 slot 拒绝。U4.4/U4.5 A 臂读取当前旧链路，历史未修基线仅以冻结 SHA 和旧证据比较。实际拒绝率、P99、阶段4混合负载门禁仍须独立核对。

当前编辑环境缺少 Go 工具链和隔离 PG17，未声称本地执行成功；仅作 diff 静态校验，依赖原 PR 的自动 CI，不手动重跑整套。研发和生产保持 HOLD，待精确 HEAD CI 及独立复审，合并另行审批。不部署、不迁移生产、不启用 Worker。


### e1234f8d · 实际故障注入证据与断言同步

[WH-PERF 50941841459](https://github.com/Fan6512/una-seller/actions/runs/50941841459) 全绿（A2/A3、R1–R8 三轮、U4.4、U4.5 R500）。[常规 CI 50941841552](https://github.com/Fan6512/una-seller/actions/runs/50941841552) 的 [WH/CS-05](https://github.com/Fan6512/una-seller/actions/runs/50941841552/job/157259717697) 与 [Core](https://github.com/Fan6512/una-seller/actions/runs/50941841552/job/157259717813) 均仅报同一断言：`TestPERFC2DBRevisionFence/unknown_commit_contention/blocking_deadline` 的 unexpected other rejection: 7。真实故障注入结果两次一致：首请求 HTTP503、COMMIT、persistence_unresolved（约401ms）；7 个后继均 HTTP503、precommit_budget、COMMIT=N/A（约251–253ms），首请求仍按 UNKNOWN 回读，未发现凭据；短阻塞对照 8/8 ACK。旧测试仅允许隔离 bounded 模式使用新拒绝分类，未同步本次已批准的 legacy 合同。

仅同步该故障注入断言：legacy 长阻塞必须恰有 1 UNKNOWN、7 个确定性准备阶段拒绝、0 ACK；预算拒绝必须是后继且未进入 COMMIT。保留首请求原始 UNKNOWN 门禁、短阻塞 8/8、完整收据集合及 generation 对账；不改变业务代码、测试场景、容量、时限或实际性能阈值。现有工作环境无 Go/PG17，未手动重跑；提交后核对自动 CI，不能以历史绿灯替代当前 HEAD。

### 2026-12-22 · 截止时间边界与两项定向复验

- 原失败保持不变：[adfd54e6 专项 50945204853](https://github.com/Fan6512/una-seller/actions/runs/50945204853/job/157270856808) 的满容量重复投递 91/96（5 次准备阶段 503）；R500 B 第 1 轮 warm 1 次 COMMIT UNKNOWN（COMMIT 369.32 ms，总计 400.91 ms）。凭据回读没有改写原 ACK。证据不足以归因到 fsync、共享 runner 或调度。
- 回归反例在旧代码实际失败：真实 PG17 驱动在 BEGIN 等到准备期限时，HTTP 503 被标作 `persistence_unresolved`，无后续业务 SQL；真实 HTTP 连接即时 flush 时，超时及迟到成功均收到 EOF 而非 503。修复后同例通过：失败 BEGIN 是确认无业务写入的 `precommit_budget`，无收据及任务；两种场景客户端均收到 503。只为状态写回留 50 ms，处理/读入/成功判定仍为 400 ms。原真实 COMMIT 超时用例仍判未知。
- Go 1.26.0、隔离 PG17.2、连接池 4、同步提交开启：定向重复投递为 96/96 HTTP 200、0 新记录、96 重复，精确集合对账通过；保留逐条取连接、等锁、COMMIT、HTTP 结果。R500 只运行 B 第 1 轮（cold 为同池预热前置，warm 为复验目标）：warm 1000/1000 发出、987 ACK、13 明确拒绝、0 UNKNOWN、0 传输未决/客户端丢失；取连接/准入/COMMIT P95 分别约 1.16/134.82/105.51 µs，端到端 P99 26.41 ms。原门槛未改。
- 本地通过未证明历史长尾消失，亦非阶段退出、生产资源预算或实际 Worker 验收。最终候选仅运行一次精确 CI 和增量独立复审；失败则保留并停止，不用重复运行覆盖。阶段 3/4 与生产仍 HOLD。

### 2026-12-22 · 最终候选范围收窄（隔离研发，不是生产启用）

- 依据负责人确认，从 #304 移出旧 Receiver 的准备截止时间、预留 COMMIT 时间及其专属错误分类。标准入口的 `receiver.go`、`postgres.go` 与 `ack_trace.go` 字节等于本轮 main `514838b1`。保留隔离 D1/D2/B1B 编排、事务结果分类、调度和仅 D1 的响应写回余量；未改程序启动、注册迁移、环境开关或生产配置。
- 上述旧 Receiver 试验与对应边界证据固定在历史提交 [10736168](https://github.com/Fan6512/una-seller/commit/10736168a38db159418eeacad3e7fc38389feba1)。本候选继承 main 的旧入口测试和判定（去掉仅对应已移出实现的测试预期），保留真实 COMMIT 超时不得记作 ACK 及独立 D1 的 HTTP 回执检查。没有放宽 400 ms、零 UNKNOWN、对账或原 R1–R8/U4.4/U4.5 的 workflow 判定；新增的失败日志归档继续保留。
- [原始红灯 50950091856](https://github.com/Fan6512/una-seller/actions/runs/50950091856/job/157287044990)：旧 Receiver 的 hot80_no_worker 前两轮各 1 条，第三轮 uniform_100 和 hot80_worker 各 1 条；共 4 条 COMMIT UNKNOWN，原始 HTTP503，事后找到收据不改变 ACK。COMMIT 阶段约 214–396 ms，未证实 fsync 或 runner 是根因。
- [独立诊断分支 50955493141](https://github.com/Fan6512/una-seller/actions/runs/50955493141)：同一 GitHub runner，PG17.12、池 4、同步提交启用，main / `10736168` 的 hot80_no_worker 各发出 3000，2700 ACK、300 已知拒绝、零 UNKNOWN、零传输未决。只证明该次未复现，不能覆盖旧红灯及整组基线。
- 本次仅进行一次精确候选 CI 和独立复审，待负责人审批才可合并；若原专项仍失败，冻结本 PR，不用反复跑绿灯掩盖失败。阶段 3/4 以及 B1B-05 / 生产迁移、部署、权限切换和 Worker 仍 HOLD。
