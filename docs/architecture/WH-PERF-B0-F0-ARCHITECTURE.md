# WH-PERF-B0 / PERF-F0 联合架构设计 V1.2

> 状态：DRAFT。第一批隔离研究设计有条件通过（CONDITIONAL_PASS），完整运行时契约暂缓冻结（HOLD）。§14.2 列出入场条件及各阶段必须验证的事项。
> 日期：2026-12-17。源码审查锚点：bfc2ccac43090e4f653d286fed880469593d64dd（V1.0）；V1.1 同步 main a24f620089a47111b2fc96089a5590b643258e81。本轮复审基于 [V1.1 2f6dbf31](https://github.com/Fan6512/una-seller/blob/2f6dbf31411ef7042edca76310f1da0133c4d703/docs/architecture/WH-PERF-B0-F0-ARCHITECTURE.md)。
> 关联：#281、#284、#285；REL-04、WB-06E、E1 和其他发布门禁独立保持。  
> 本 PR 仅新增本文。禁止运行时代码、迁移、CI 配置、生产数据、配置、真实平台调用及订阅修改。PERF-A 已合并；实施仍须合并后完整验证证据、本设计独立复审及负责人批准。

## 1. 摘要与证据边界

目标是保留 Go + PostgreSQL 17 集成式后端，以数据库事务为唯一持久事实源，解决长期容量、全局串行化、消费积压及多租户公平性。不引入 Redis/Kafka，不拆微服务，不以服务器升配代替结构设计。四个逻辑层：授权及有界入口、原子收据/容量/任务、共享公平调度、官方读取与本地事务投影。

基线 [#285](https://github.com/Fan6512/una-seller/pull/285) 已 Squash Merge `d79aae115efd2fea5ba116520837f17e4ed3ba05`，台账及[最终基线](https://github.com/Fan6512/una-seller/blob/a24f620089a47111b2fc96089a5590b643258e81/docs/architecture/WH-PERF-01A-BASELINE.md) 已补录于 `a24f620089a47111b2fc96089a5590b643258e81`。最终验收 HEAD 4561c7586bbabf64357da943d0c9f50efe1612a2、checkout 7abcb9ad68cb9856ead89d2f1aa6b13fe3109d0b 文件差异0；[专项49958347885](https://github.com/Fan6512/una-seller/actions/runs/49958347885/job/153987097251) 144/144、0 SKIP/FAIL，[常规49958347958](https://github.com/Fan6512/una-seller/actions/runs/49958347958) 5/5，[Windows49958347890](https://github.com/Fan6512/una-seller/actions/runs/49958347890) scope PASS/实际构建跳过。PG17.12、Go1.26.11、pool=4、同步提交。合并后完整 [main CI 49962534785](https://github.com/Fan6512/una-seller/actions/runs/49962534785) 已取消，仍须补齐；不得用纯文档 CI 替代。旧测试树7d5b10a7/49954431617 也是独立有效历史快照，不混用。

| 诊断证据 | 最终轮数值 / 限定 |
|---|---|
| 合成商用 | 100 owner / 500 store / 2500 mapping；100 请求/s、30秒、四场景各三轮 |
| 最新商用结果 | 36,000 scheduled/sent / 31,200 confirmed new / 3,000 capacity / 1,800 topic / 0 slot / 0 unknown / 0 drop |
| 成功 ACK P99 三轮中位数 | uniform 4.793ms / near-full 5.835ms / hot+worker 6.243ms / hot no-worker 5.642ms |
| 容量 | near-full 每轮20,000 retained，20 owner 零 ACK受固定输入顺序影响，不是针对特定用户的算法证明 |
| 消费 | hot+worker finishes 30/29/29，active jobs 573/574/574；投影资源29/28/28；无 worker 601 jobs；不是实际平台吞吐 |
| 突发 | 16/32/64 并发原8/8/8，wait32_50ms 16/22/23，64档20/23/23，max success 74.517ms；旧轮16/32/32并非最终轮 |
| 历史异常 | 0fbb72de 420 slot_exhausted；aca5d112 一次约396ms COMMIT 后8次未知，原始状态/根因 UNKNOWN |
| 存储估算 | 649.68 B/receipt（表+索引）、1597.25 B/new receipt 集群 WAL，历史合成近似 |

当前方案不得将短时间 PASS、最新低延迟、零 slot 拒绝或未复现未知提交解释成运行时已经优化。500/5000 店是合成设计/远期研究目标，非实际规模。当前生产配置、磁盘余量、完整共享 API 配额、全模块调用拓扑与长期到期清理能力尚无新的生产取证，本阶段不做新的真实调用。已验证的 144 项不等于真实网络故障通过。上轮失败样本继续保留。

### 1.1 已读源码（固定 SHA，供审查者交叉验证）

- [postgres.go](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/internal/notifications/postgres.go)：scopeCandidatesSQL、Enqueue、enqueueInTx、receiptSQL、prune、stats。
- [worker.go](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/internal/notifications/worker.go)：Run、claim、runOnce、finish、retry；45s lease、35s runOnce、30s work budget、8 attempts。
- [receiver.go](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/internal/notifications/receiver.go)：8 slots / 400ms budget / 16KiB / allowlist / private ingress / committed ACK。
- [0014 migration](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/migrations/0014_meli_notification_inbox.sql)、[0018](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/migrations/0018_meli_compensation_source.sql)、[0020](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/migrations/0020_meli_missed_feed_replay.sql)：现有表、唯一键、来源与索引；正式实现前复核全部后续迁移与真实约束，不以初始迁移代替最终 schema。
- [replay.go](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/internal/notifications/replay.go)：page checkpoint offset/revision、整页事务、active+page<=32。
- [compensation.go](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/internal/notifications/compensation.go)、[discovery.go](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/internal/notifications/discovery.go)：补偿抑制、发现覆盖/游标、身份校验、共享冷却。
- [order_coordination.go](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/internal/meli/order_coordination.go)、[orders.go](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/internal/meli/orders.go)：前后台 gate、应用级事务 advisory lock 覆盖一次有界外部 GET（含可能的 pacing），100ms 普通读取/650ms search 是代码现行策略，不是已核实的现行官方额度。
- [main.go](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/cmd/api/main.go)、[activation.go](https://github.com/Fan6512/una-seller/blob/bfc2ccac43090e4f653d286fed880469593d64dd/backend/internal/notifications/activation.go)：启动 preflight、精确主题激活、共享 DB pool。生产 pool 大小不得由专项 pool=4 推断。

## 2. 联合目标与不可变约束

```mermaid
flowchart TD
  A[Webhook / Replay / Compensation / Discovery] --> B[授权 / 有界入口]
  B --> C[PG17 原子准入]
  C --> R[去重收据]
  C --> Q[活动任务与 Generation]
  C --> K[分域容量账本]
  C --> ACK[确认提交才 ACK]
  Q --> S[业务类 / Owner / Store 公平调度]
  S --> W[有界 Worker 池]
  W --> P[共享 API 准入]
  P --> G[目标：事务外官方 GET]
  G --> F[授权重验 / 租约 fence / 本地 Apply]
  F --> Q
  F --> K
  K --> M[有界维护 / 对账 / 告警]
```

1. 未确认持久化不得 HTTP200；错误授权、未知/歧义身份、禁用主题、错误资源契约 fail closed。已确认事件不因容量重新分配而丢失；允许平台合法重投。
2. 完整收据身份与活动任务身份保持现行语义；新收据 + generation + 容量变更同事务。重复只确认现有收据，不新增 job、不加 generation、不消耗新额度。
3. 业务投影（包括新旧版本保护）、租约校验和完成/重新排队/死信转移及容量释放与必要持久结果证明同事务；不能仅凭资源存在视为最新 generation 完成。通知只是 hint，使用当前 OAuth 读取官方资源，最终重验授权。
4. Webhook 与 replay 的未知提交必须可回查（分别用完整收据键、checkpoint revision/offset + receipts）；回查不能把原始 503 变成 ACK，不盲目创建新身份或推进 cursor；Complete 缺行不构成成功证明（§10）。
5. RLS、店铺/owner/application 作用域、allowlist、无 raw payload/token/买家内容日志等原有安全边界不退化；可观测标签 bounded，不按任意用户 ID 扩展指标基数。
6. 保留同步提交与保留期限：官方 webhook/missed_feed 7d、compensation 2h、dead 30d；不得为了容量提早删尚有效的历史收据或强制删除未完成任务。现有补偿抑制/重试语义先保持。
7. 两条线的原语可并行研究；正式接线须同一事务契约和同一版本写入者，禁止旧/new writer 未证明兼容时混跑。

## 3. B0-01：生命周期、终止容量与跨版本失败保护

保留现有 inbox/jobs/cooldowns；普通表优先。账本区分官方收据 R_o（7d）、补偿/发现收据 R_c（2h）、活动 A（ready/leased/cooling/retry）、死信 D（30d）、必要的持久结果证明 O（独立容量/保留期限，§10）。冷却、租约不是额外活动行。首期选择简化 A：每个 active 都具备终止位置，**不再存 E 计数**。每 bucket 以及适用的 owner/class guard 强制 A<=active_limit、A+D<=terminal_envelope。死信率只用于 sizing，不能替代最坏情况保证；拒绝仅对核心任务预留而未定义其他任务满载终止的方案。terminal_blocked 暂缓：若 envelope 压力证实不经济，再独立设计其不可认领、计数、回滚兼容，不混入首期。

| 路径 | R_o / R_c | A | D | A+D |
|---|---:|---:|---:|---:|
| 新收据+新活动资源 | +1 对应来源 | +1 | 0 | +1 |
| 新收据+已活动资源 | +1 | 0 | 0 | 0 |
| 完整重复收据 | 0 | 0 | 0 | 0 |
| 死信资源新合法事件 | +1 | +1 | 0 | +1 |
| claim/retry/cooldown/旧 generation 完成 | 0 | 0 | 0 | 0 |
| 最新 generation 完成删除 | 0 | -1 | 0 | -1 |
| terminal / exhausted lease | 0 | -1 | +1 | 0 |
| 到期 receipt / dead prune | -n 实际来源 | 0 | -m | -m |
| 显式删除/修复 | 实际 -n | 实际 -a | 实际 -d | -(a+d) |

所有 delta 同业务事务，回滚归零；新任务需同时具备收据、active、terminal 及必要结果证明预算；既有任务不能因新结果记录空间不足而永久不能完成，O 的上界/必要预留与回收由 B1A 验证。terminal 转换不再申请新 D 空间，不能早删死信或已 ACK 事件。容量估算 terminal_envelope >= active_peak + 30d*日均终止数 + 故障裕量；仅 sizing 假设，不是硬保证；完整 retention/极端故障测试验证。死信持续占满时拒绝新增、告警并优先保障核心预留，仍允许已存在 job 安全终止。

**R02 · 结果证明容量。** 按操作预留，不能假设每个 active 一生只产生一条凭据。每个适用预算满足 `O_used + O_reserved <= O_limit`。能唯一证明本次操作的 Job、Dead 或业务版本优先复用（§10.1）。否则在准入时保障必要的终止/恢复空间，认领前按本轮最坏分支核验并随 claim 原子预留增量。完成、退避释放、终止和过期回收不得临时争抢余量。写入凭据时将对应预留转为 used，释放未使用部分，仍在活动的任务保留必要恢复保障。同一份预留只计一次，事务回滚不留增量。

若 Retry 产生独立凭据，下一轮重新核验增量。空间不足时暂停相应新准入或认领、告警并保留未认领任务，不能挪用既有恢复保障。凭据到期且实际安全删除后才扣减 used，禁止为腾空间提前删除未决证据。B1A 验证多轮 Retry、并发耗尽、失联回收、清理后恢复和满载终止，证明已认领任务能退出、未认领任务不会因循环预留永久阻塞。

### 3.1 跨 generation 失败与年龄（第三份 P0-03）

现行 postgres.go:240–245 合并会重置 attempts/pending_since/last_failure，worker.go:372–382 使用它们终止。本设计规定 first_pending_at（当前未解 episode，不随新 gen 重置）、generation_pending_at、generation_attempts、consecutive_failures、last_success_at、resource backoff/next_eligible_at 分开。新通知更新 generation/child，不解除共享 cooldown 或资源失败退避、不清零 episode 年龄/连续失败。保留每 gen 8 attempts 和现有 24h deferred 终止语义作对照，资源级连续失败/年龄上限需按错误分类定标；真正失败、可恢复授权/关联等待、429/本地无配额分别计数，禁止把健康平台限流直接记成不可恢复业务失败。旧 gen 的失败不得直接终止尚未尝试的新 gen；到 episode 上限时进入受控 terminal/复核策略，记录最后未处理 gen 与原因，后续合法新事件可启动新 episode，持续失败资源仍受冷却及新 episode 速率限制；禁止无限立即复活，也不永久封禁资源。仅确认成功投影才按语义重置失败 episode；旧 gen 成功但最新仍 pending 时保留未解决年龄。PG17 虚拟时钟/受控时间推进24h高频新 gen、间歇成功、429、授权恢复、终止后重投；断言 age、backoff、capacity、最新 gen 和死信守恒。

**R03 · 持续更新时的退出路径。** 达到资源级保护阈值后，在当前 job 锁下重读最新 G。若始终 G>g，进入有界保护，沿用 active/cooling，仍计 A，持久保存首次保护时间、截止时间、探测余量及最新未处理版本。新收据可合并，不延长截止时间、不补充探测次数。冷却后只允许有界探测；确认最新版本成功则正常完成。旧版本成功只能更新相应证据，不能无限重启保护窗口。

截止或探测耗尽且问题仍未解决时，由维护事务锁定并重验当前版本，按资源级复核原因转入现有 Dead，原子执行 A−1、D+1，记录最后尝试与最新未处理版本，未尝试版本不标为执行失败或成功。该决定依据整个受保护周期，单次旧版本失败无权直接终止新版本。单纯无配额或 429 不计业务探测失败。重启和新建 job 按同一授权范围及资源身份继承仍有效的冷却，禁止立即反复复活。B1B 验证通知间隔短于处理耗时、每次 G>g、重启及终止后重投。

## 4. B0-02/03：硬容量、热域隔离与 Application 水位

### 4.1 精确硬约束与软观测

L0 全局持久容量（分资源单位），L1 核心类保留，L2 owner 保障，L3 store/owner 并发保障。硬配额必须事务条件更新或受控额度转移，软水位/统计从有界采样、异步聚合获取；异步对账只核验，不掩盖硬计数漂移。禁止全局 COUNT/OFFSET 与单个全局账本行作为每事件热路径。重复不消耗新额度；合并仅 R+1。owner hash 16/32/64 为静态反例对照，而不是承诺热 owner 的固定速率；份额是库存容量，不是请求/s。单热 owner 80%/95% 可能耗尽一个域，其他域大量闲置。

目标为保障 floor + 共享未分配余量；初期固定额度、核心 floor、按 owner 的必要硬保障 + soft cap；高活跃 owner 显式 override 到独立域/预分配子桶，禁止自动在线迁移。比较按 (owner,bucket) 稳定资源键子桶以分散热 owner 行锁；每行持久 ledger_bucket、budget_epoch、immutable attribution；receipt 与 job 分别按完整 identity 稳定映射，同一 job 不因 child/source 改变迁移。owner 硬上界由其已分配子额度之和保证，不每次更新 owner 总行。若固定分配在空闲容量下拒绝超过候选公平/利用率目标，低频控制面原子调拨未用额度（或共享 escrow pool）才进入目标接线；不在每请求访问共享池，不自动 reshuffle。override/调拨采用持久映射、排序锁、epoch fence，禁止回收已使用额度；历史行保留归属，转移已用归属须专门停写/对账。未证明迁移安全时仅预分配新 owner 或停写转换。新租户 floor 总和不得超过可分配资源；不承诺无限未来租户。

```text
0 <= used[b,k] <= allocated[b,k]
sum allocated[b,k] + unallocated[k] = global_hard[k]
A[b] <= active_limit[b]; A[b]+D[b] <= terminal_envelope[b]
used = actual rows at same fenced snapshot; no double accounting
```

条件扣减/UPDATE RETURNING 与实际实体 delta 同事务；硬计数不可异步修补。若 mismatch 暂停受影响域，保留数据、栅栏重建。低频额度调拨只锁相关预算（供受桶 canonical order），版本更新与分配一致；所有热路径检查当前 epoch。不得以每次全局 sum 实现上限。测固定 vs override/子桶 vs 低频弹性，报告全局/最热桶利用率、空闲下拒绝、零服务 owner、锁等待 P99、长 COMMIT 扩散、分配浪费、调拨频度。初期能以简单配置达到目标就不开发自动借用。

**R06 · 可调拨余量。** 每种资源单独核算。供方最多转出 `max(0, allocated − used − outstanding_reservations − protected_unused_floor)`，预留和核心/owner 未用保障按互不重叠的净额计算。调拨不能破坏 A+D、O 及任一子预算。历史归属与当前配置版本分离：旧行继续按原桶释放，事务在当前预算版本下锁定并重验该桶，不能因行的历史 epoch 较旧拒绝完成或重复扣减。归属仍有余额时不得退役对应账本。B1A 对照并发调拨与旧行完成、回滚、重放，首期不开发自动调拨控制器。

### 4.2 Application 32：设计冻结必须保留的既有契约（第三份 P0-01）

32 是 **按 application 对全体 active 的后台准入水位**，不是所有实时 Webhook 的硬上限。Replay 保留 active + len(page)<=32（含重复的保守页长度）；compensation 既有资源/收据/冷却或 active>=32 suppress；Discovery 已覆盖可成功返回，未覆盖且水位/冷却受阻须 backpressure，不能推进覆盖游标。实时 Webhook 不受32拒绝，但其 active delta 必须进入同一 application 事实。当前全局 admission lock 保留直至替换验收。D1 候选每 app 精确 active counter/短 guard（只在真实 active delta 或后台 check 时访问，普通重复/纯 generation merge 不更新计数）；所有增减、terminal、delete/cascade、恢复及 prune 相关路径参与，不能让后台先 COUNT 再无锁写。该 app guard 可能成为单 app 热点，明确为待测代价；不得以分桶近似读弱化32。§6 统一顺序避免 app guard 覆盖 Apply。保留 guard 期间，两个不同 checkpoint 22+10 并发必须串行重验：不得双页各自依据22提交到42；交错实时 Webhook 可以合法超过32，后台拒绝与 cursor 语义仍正确。替代32为按来源/域的弹性水位属于 D2 独立决策，需先证明等价核心保护、500店发现/补偿进展与资源预算；不在 B0 自行调大。

## 5. B0-04/05：身份、保留期限与清理

原始 0014 唯一约束（最终 schema/PK/FK 实施前复核）：

```text
receipt: store_id, owner_user_id, application_id, notification_user_id, topic, resource_id, event_key
active job: store_id, owner_user_id, parent_seller_id, application_id, topic, resource_id WHERE dead_at IS NULL
```

收据不含 parent/source/time，活动 job 不含 child；禁止为分区便利改变身份。已查 receiver.go:178–185 / replay.go:67 / compensation.go:99 / discovery.go:108：Webhook hash 输入 id: 或 received:；Missed Feed id:；补偿 compensation:；发现 discovery:。后两者 key 命名空间与 official 分离，Discovery 当前存 source=compensation（postgres.go:131），首期明确沿用其2h策略；逻辑来源可在有界观测区分，不改身份。故不默认增加 expires_at 或 source 升级。必须盘点历史/全部 writer、确认哈希输入隔离及 official 跨 source 相同 ID 去重；如发现真实 legacy/异常同键跨 retention 冲突，拒绝确认不安全的短期限重复（503、隔离告警），经独立兼容决策才启用 expires_at=max(旧期限,新来源期限)、source/容量原子转移；不把该复杂机制预设为正常热路径。7d/2h/30d 保持现行 enqueued_at/死信时钟，跨日、过期边界、并发 prune/replay 及 unknown 回查均测试。

| 方案 | 裁决 |
|---|---|
| 普通表 + 完整唯一索引 + 有界清理 | 首选 |
| Hash partition by 唯一键组成字段 | 对照，须查 id PK/FK |
| 时间分区 + 独立全局去重登记 | 仅实测证明需要才设计 |
| 直接按时间加进唯一键 | 拒绝，跨日重复风险 |

PG17 [分区唯一约束限制](https://www.postgresql.org/docs/17/ddl-partitioning.html#DDL-PARTITIONING-DECLARATIVE-LIMITATIONS)。清理按实际 DELETE RETURNING 回收对应账本，短事务、自适应频率、DB压力回退、索引/heap/TOAST/WAL/autovacuum/backup 观测。清理不得早于 retention，不用定时全表 count；stats() 与 operations_summary 的 count/JSONB 子查询纳入 C1 维护/运营读取成本验收（按调用拓扑保留准确语义，指标允许有界快照并标注时间）。单维护协调器，不能每 worker 重复全扫。

### 5.1 长期容量与清理（假设独立有效新收据）

| 规模/每店每日新事件 | 日新增 | 7日 rows | 表+索引 GB | 日 WAL GB |
|---|---:|---:|---:|---:|
| 500/100 | 50,000 | 350,000 | 0.23 | 0.08 |
| 500/1,000 | 500,000 | 3,500,000 | 2.27 | 0.80 |
| 500/10,000 | 5,000,000 | 35,000,000 | 22.74 | 7.99 |
| 5,000/10,000 | 50,000,000 | 350,000,000 | 227.39 | 79.86 |

历史649.68B/row、1597.25B WAL/new，非磁盘 sizing。500条/min配置理论8.33/s、720k/day，实际待测；每日5m到期时若清理满额仍净积压4.28m/day。L1/L2/L3 是**持续新收据/s**研究（不是 offered 或真实平台速率）：

| 等级 | 日新收据 | 七日 rows | 清理相对旧理论 | 候选清理能力1.5× |
|---|---:|---:|---:|---:|
| L1 10/s | 864k | 6.048m | 1.2× | 15/s |
| L2 100/s | 8.64m | 60.48m | 12× | 150/s |
| L3 1000/s | 86.4m | 604.8m | 120× | 1500/s |

active 规划使用实际净新增不同资源率 λ_job、完成/终止速率与 outage window；dead 规划 λ_terminal×30d+裕量，不能从收据率直接推出。持久 proof O 预算按需要证明的操作率×恢复期限估算。先验证500店真实假设的合成稳态，不把L3设为首期交付要求。

## 6. B0-06：身份、事务及锁顺序（D 前置）

### 6.1 Alias guard / writer 清单

C2 规范化 app/owner/store/parent/child/site/logistic 映射与 B-Tree；现 resolveScope 的实际搜索范围为 seller alias（不能先按 owner 筛选；app 是否属于实际查询键须以源码验证，不能提前缩窄歧义范围）。按实际查询 identity 全局 alias guard，旧/新 alias 全集排序，在 scope 写入前取锁，含不存在 alias 的 guard，禁止 phantom。恰一 store、connected/verified 才通过，同店 parent/child 重合按 store 去重；跨店歧义 fail closed、无映射/版本漂移不选第一条。unknown/ambiguous 与已知不可用保持原响应语义。mapping derived from store authority，auth_revision 与映射更新/撤销同事务。列全 OAuth connect/reconnect、disconnect、refresh/授权状态、admin delete、后台同步与 SQL/cascade；禁止无证 fallback。新表 RLS/GRANT、启动预算/epoch 检查及受控角色；全部 writer 盘点为 C2/D 接线硬前置，而不是本文已验证清单。

### 6.2 锁顺序修订：不让账本覆盖慢 Apply

V1.0 rank3账本→job→Apply 会长持热计数锁。首选原型**资源先锁、账本最后短更新**，并非已证明无死锁。rank0 writer version fence；rank1 checkpoint/operation guard；rank2 alias/scope（稳定排序）；rank3 预声明 receipt identity / resource guard / job/lease（含不存在行的互斥键，统一全序）；rank4 本地 projection/业务行/必要 cooldown（所有前后台 Apply writer 同序，审计隐式 FK/unique）；rank5 app active guard、分域/子桶硬账本、结果证明预算（固定全序）。最后只修改已拥有的行/预声明唯一键并提交；任何新增 FK、索引冲突、proof insert、账本写入后才出现的低 rank 锁必须审计并重新排序/预锁，不能凭本文矩阵声称安全。外部 GET/等待额度/睡眠不在队列事务中；当前独立 order coordinator 兼容例外保留至 F3B 验收。数据库事务不能跨网络，最终替换门禁禁止持 DB tx/connection 调 HTTP。

**R01 · 锁模式与隐式依赖。** 各路径首次锁定对象时即使用本事务所需的最强模式。授权读取及写入带外键的 cooldown、proof、业务投影等须先按 rank2 取得所需 alias/scope 和父行锁，覆盖 store、owner 等实际依赖。授权变更、解绑与删除先排他锁定旧新 alias 全集及必要父行。不得先锁 job 再由 FK 回头等待店铺。所有路径按同一 rank5 顺序取锁：application → class/保障 → 硬账本 → proof 预算；各组按同一稳定复合键排序，覆盖多桶 Replay、清理、维护和调拨。可能触发隐式锁的 DML 先执行或预锁全部依赖，进入 rank5 后禁止低阶锁升级或补锁，发现遗漏则整笔回滚。D1 以删除与 retry 写 cooldown、锁升级、多桶调拨交错验证。

| 路径 | 候选锁/事务边界 |
|---|---|
| webhook/new/duplicate | version→scope→receipt/job guards→实际 delta→app/ledger 最后校验与提交；容量不足全 rollback，重复无 delta |
| replay | checkpoint→全页 scope/guards 按全序→准备完整页变化→app guard 检查 pre-page active+len(page)<=32→ledger→checkpoint/已预锁行提交；全页 rollback |
| compensation/discovery | 同事务涉及 operation/coverage 时 rank1 先锁，再 scope/guards→covered/suppression 重验→app guard+必要 ledger；保留已持久或已覆盖前缀，未覆盖且受阻的 ID 不得越过 |
| claim | 无锁选候选→按统一顺序 guard/scope→job recheck SKIP LOCKED→inflight 账本最后 reserve；不提前领超过空闲槽；exhausted 转 dead 迁到 maintenance |
| finish | scope→job/token/gen→短本地 Apply/业务新旧 fence→app/ledger delta+proof→提交；不持账本跨 Apply；最新完成才减 A |
| retry/expired/terminal（含 maintenance） | 先锁授权及 FK 所需父行→job→必要 cooldown→app/ledger/proof；旧 token 不得写，terminal A−1/D+1 |
| prune/repair | 选候选→预锁必要父行及 receipt/dead 行→重验 retention→DELETE RETURNING→按实际 delta 更新账本→提交 |
| store delete/mapping | 旧新 alias→scope→按批预锁受影响子资源与业务行→显式有序 DML→app/ledger→提交；分阶段与最终删除见 §13 |
| quota | 单独短事务，绝不与业务锁交织 |

后置预算意味着未准入事务可做少量最终回滚的本地工作，需测浪费、lock wait、400ms预算。用稳定资源 guard 和唯一索引保障不存在行；禁止锁账本后回头申请 job/业务锁。Replay 必须预声明全页所有 key、重新验证 app 计数及可见性（独立语句 snapshot），如发现新低 rank key 整页 rollback 并有界重试。app guard 只覆盖核验与实际 delta 最后提交，不覆盖 Apply/网络；在当前全局锁仍存在的过渡期不得混用反向锁序。若真实 SQL 隐式锁或前台 writer 无法遵守该候选顺序，D1 HOLD，比较持久 reservation/credit 原语后再裁决；不能通过非原子释放规避。PG17 屏障慢 Apply、慢 COMMIT、同域不同资源、同资源 late gen、replay 多域、OAuth alias phantom、store delete/FK 与前台交错，验证无死锁/错误ACK，量化实际锁持有时间和扩散；[PG锁说明](https://www.postgresql.org/docs/17/explicit-locking.html#LOCKING-DEADLOCKS)。 Discovery 当前认领、保存页面、逐项入队和推进覆盖分属不同事务；保存/推进先检查映射再更新进度。逐事务核对新锁序，不假设已有全程 coverage 锁。B1A 对比满载时后置拒绝的 WAL、死元组与预检成本，预检不得误拒可确认的重复或代替事务内硬校验。

## 7. F0-01/02：并行 Worker、版本 fence 与投影一致性

F1 首先保留现行 API coordinator，复用 SKIP LOCKED、lease token、generation、45s lease/35s runOnce/30s work/8 attempts 基准。在隔离原语比较1/2/4/8/16/32执行槽、逐槽唤醒或有界小批 claim；批量上限 min(空闲槽、可执行额度、batch_max)，按资源锁全序，小批分组事务，不提前领取等待执行任务。批量不是唯一手段，去除1秒固定单条硬顶即可；测实际收益。exhausted lease 独立有界 maintenance，单实例/跨实例协调；claim 与持久 in-flight 同事务（本地 semaphore 不能保证跨进程）。未知 claim 用客户端预生成 operation/token 回查，不确认不 GET。关闭时停止新 claim、有限 drain、未完成租约恢复。网络请求及本地 Apply 分配独立 deadline，剩余 lease 预算不足不发新 GET；DB clock 检查 lease，不依赖应用时钟；单次 HTTP/整任务/最终提交留有余量，超时和取消不得延长 lease 直到证明安全。

### 7.1 完成和重试 CAS

在 scope recheck + job FOR UPDATE 下读取当前 generation G 与 token、lease、auth_revision，比较 claimed g。若 G=g：Apply通过业务版本规则后，以 id+token+generation=g+lease_until>DB clock 条件 delete，准确1行；业务、proof、容量同事务，否则全部rollback。若 G>g：不得用 g 的 CAS 删除；可按原语义做经版本保护的旧 Apply 或记 stale/no-op，然后按 id+token+generation=G+有效lease 条件释放旧 token，保持最新 child/G/新版本等待与 §3.1 资源 cooldown/失败状态，不覆盖新退避；0行 rollback。G<g/identity漂移/授权失效拒绝。retry 同样读取当前 G，旧失败仅按 episode 策略记录，不覆盖最新 gen 或直接将新 gen 标 dead；终止须符合当前版本/episode policy。CAS 不是单独 SQL 足够；最终业务写入、lease再检与证据同事务，过期或被替代的 token 不得通过最终 CAS。跨资源批次若不能保持逐项边界则退回小事务。

**R07 · 租约判定点。** 在同一事务持有 job 排他锁，完成所有可能等待的 guard/账本获取后，以 DB 时钟和当前 token、G 做最后一次受保护的条件变更。此步骤只操作已锁定且已排除隐式逆序的对象，校验失败回滚全部变更。锁保持至事务结束，禁止替代 token 建立后旧写生效。分别记录最终 CAS 到 COMMIT 的耗时、回包延迟和跨过租约截止的情况，不能用语句内时钟证明 WAL 提交时刻。F1 分别注入 CAS 前过期、CAS 后慢提交及 token 替换。

### 7.2 业务投影新旧顺序（第三份 P0-04）

队列 generation 仅在同一 job incarnation 有意义，不能比较不同 topic/前台/重建 job，也不能当官方版本。F1 正式接线前按订单/物流/索赔/客服/商品列全部写入者和各字段版本依据：可信官方更新时间/版本时采用条件 upsert（相等冲突明确策略），保留合法状态回退，不按状态枚举大小比较；不可比时使用同 canonical 资源的跨 writer 读取协调/持久 fencing（短事务预留观察序号、网络外部执行、最终重验；序号只代表受控读取顺序，不能证明上游数据真实新鲜，无法比较则串行读取-Apply或重新读取/拒绝覆盖），不持 PG 事务跨 HTTP。同步路径、Worker、补偿使用同一规则，必要时复用已有业务契约；禁止仅靠 applied_generation 防跨 writer 旧覆盖。可用 applied_generation + job incarnation 作同队列幂等证据，但不得替代业务版本。无法证明的 topic 不启用并行接线。T1 worker旧待发货/T2前台新已发货/T3前台提交/T4 worker旧Apply，跨topic/补偿/合法状态回退、同资源重建、租约过期以及慢Apply，验证不会回写过期数据。

## 8. F0-03：基础公平调度优先

首期 **简单业务类 WRR + owner 轮转 + store in-flight 上限 + 最老 eligible job + Aging**，DRR 延后。业务类：订单/物流/索赔核心，客服高，商品普通，后台扫描低；source 与类分开，不自动启用新主题。核心最低保留，其他类有正权重与最低进展；空闲份额可借用，不能永久占用。实验60/25/15及替代权重，aging 提升有上界且不突破核心保留、quota、授权和 cooldown。定义 eligible 为可认领且相关预算可得；仅在持续可执行期间计算最大等待/零服务，另记录 cooldown/不可用年龄。每一轮为有资格 owner 保留服务机会；只在 free slot 时认领，不因固定 LIMIT 热 owner 永久垄断。多实例先单逻辑调度器/有界恢复或分域轮转对照；硬 in-flight 持久，不能以多个独立内存轮转承诺全局公平。若简单 WRR 在不同任务 GET 成本、冷热轮换、80%/95% hot 下仍有持续饥饿或前台退化，才比较 bounded DRR、cost-aware deficit 持久状态，避免全局调度单行锁。公平性测试轮换输入顺序、owner→domain 映射及随机种子，区分容量耗尽、slot reject、额度不足、调度饥饿。候选门禁：在声明的持续可执行窗口（实验先60s/300s）内零服务 owner=0，按业务类定最大年龄及最低份额；参数非生产承诺。 分开统计业务就绪、授权或外部冷却阻塞、内部预算阻塞及实际获服务的租户数与等待年龄，不能靠排除预算受限租户掩盖饥饿。

## 9. F0-04：共享 API 配额、唯一权威与故障窗口

F3A 提前只读审计 caller/endpoint/credential、请求次数、P95、前后台 gate、DB占用和 quota scope，与 B1A/F1/C2 原语同期开展。F1 使用现行 order_coordination 应用级 advisory tx lock/next_request_at/retry_until、100ms普通/650ms search 本地 pacing，保持前台优先；这是明确兼容例外，不得为了并行直接删锁。目标 F3B 才替换为短事务 permit，任何外部 HTTP 不占 DB tx/connection；未通过替代验收不切换。每 app/endpoint 只有一套请求预算权威，且 endpoint 子预算不绕过 app 全局约束。读写分离；退款、刊登等外部写入状态机不迁入本通知 GET worker。全部 caller（订单前台、同步、售后、WB-06、商品同步/刊登、财务、补偿、发现）必须确认实际 scope；真实官方额度 UNKNOWN，不提高现行频率。

### 9.1 Permit 生命周期与调度顺序

候选顺序：无锁选 eligible candidate → 按预计下一 API call 获取短期 permit（不持 job lease 等待配额）→ claim 精确 job/token/版本并复验 eligibility → start permit → 有界 GET → 短事务 Apply/finish → permit finish/reconcile。多 GET 任务按每次调用独立 permit，不预留无限额度；中途无额度时有界 defer/释放 lease，不能等在 DB 事务中。claim 输掉则只取消确认未 start 的 permit；不保持 quota lock 跨 claim/Apply。worker capacity 与请求 token/inflight 分开。F1 未替换 coordinator 时采用现有 defer 语义并测其成本。

| 状态 | 持久证据与规则 |
|---|---|
| reserved | 客户端生成唯一 permit_id、scope/epoch/expiry、DB clock；确认提交后才可进入 start；未确认不得发送 |
| started | 短事务一次性 CAS + epoch/cooldown/expiry 检查；明确保守扣 token；未知 start 不发送且按可能已消费处理 |
| finished | 幂等按 permit_id 记录结果/释放 in-flight；已 start token 不盲退 |
| expired/cancelled | 仅证明未 start 的 reservation 可释放；started/unknown 只能在可证明请求已终止或经保守窗口回收 in-flight |
| unknown | 按 permit_id+epoch 回查；没有证明则保守扣减、不重复发送、不盲目归还 |

429 Retry-After/旧 cooldown 单调 greatest、跨实例持久化；禁止承诺 start 检查与 HTTP 发出之间零竞态。A paused after reserve、B 429、A resumes：未 start 要复查；已 start 到 send 的竞态受短 start-to-send deadline、总 in-flight/reservations 上限约束，过期不发；正在途不能撤销。DB 不可用/冷却写入未知时本地熔断对应 app，并使各实例每次 start 必须实时访问权威；其他实例若 DB 可用但未得知 B 的429，不能声称即时全局暂停，必须量化在途/未发送上界并设计持久 uncertain barrier 或单逻辑发送权威，故障窗口不可接受则保留旧 coordinator。恢复需确认 cooldown/permit 状态，不能仅因 TTL 解禁。PG17 隔离模拟 A 暂停/崩溃、B 429、持久化失败/未知、DB不可达/部分实例可达、旧新实例并存；记录 post-429 overshoot 上界、额度守恒、前台优先及保守恢复。每(app,endpoint) 切换停旧 writer/调用者、drain在途、移交 next_at/retry_until/epoch，证明所有请求走唯一权威；未证明禁止双轨。

**R07 · 不确定冷却窗口。** 从收到 429 到全体相关发送者停止新增发送，累计额外发送上界按“窗口开始时已获发送权且仍可能发出的请求数 + 检测与阻断窗口内可新增的发送次数”核算，包含所有实例、突发额度和补充速率。并发上限不能单独限制累计次数。F3B 须证明窗口有限、上界可接受，实测部分实例失联时其余实例持续尝试 start 的情况。无法证明则保留旧 coordinator，禁止切换。

### 9.2 吞吐推导与数据库资源

可持续 completion/s <= min(并发/平均任务时长, 扣除其他业务后的可用 API rate/平均实际 calls, 本地 projection throughput)，另计重试/冷却/合并。示例32槽、0.5s/job、10 GET/s可用、3 GET/job，理论 <=3.33 jobs/s，不是平台配额。F3A 输出订单/物流/索赔/商品/客服逐路径 GET数(P50/P95)/调用耗时/共享scope/复用机会/前台占用；未知标UNKNOWN。DB ingress/foreground/worker/background 先 semaphore/资源预算对照，必要时独立 pool；所有实例连接总数有上界与前台保留。不能凭专项 pool=4推生产值。

## 10. 共享接口、Unknown 持久证明与可观测性

Queue domain 唯一维护 receipt/job/账本；mapping domain 权威授权；quota domain 唯一 permit/cooldown，事务独立。内部接口 Admit、AdmitBatchInTx(page,checkpoint,scope_proof)、Claim(policy,free_slot,operation_id)、Complete(lease,projection,operation_id)、Reschedule、RecoverExpired、Prune、Reconcile、Acquire/Start/FinishPermit；typed new/duplicate/reject/unknown、lease_lost/pending_new_generation/completed_latest，不直接暴露任意计数修改。

### 10.1 未知提交与持久结果证明（第三份 P0-02）

| 操作 | 回查证据（完整身份、事务 fence、有效保留窗口） |
|---|---|
| Admit | 完整 receipt key + fresh scope；原HTTP 503保持 |
| Replay | checkpoint id/revision/offset + page identity/digest + receipts；不能仅靠推进后的 offset 证明本页 |
| Claim | pre-generated operation_id/token + job incarnation/gen + durable lease proof；未确认不GET |
| Complete/Retry/terminal | 同事务完成凭据或可严格证明本次 operation 的业务版本；job不存在不是成功 |
| Permit | 持久 permit_id/epoch/state |

仅无法用现有持久证据证明时新增轻量 operation outcome（不存原始payload/买家/Token），绑定 operation_id、完整 scope、job incarnation、claimed/current gen、token hash/版本、结果、DB 记录时间（不冒充实际提交时刻）与保留窗；在业务/账本/删除同事务，独立有界预算，保证已认领任务的必要结果证明可写；删除与保留期覆盖最长 recovery/replay，若结果已清理或证据不唯一仍 UNKNOWN，禁止猜成功。对账在 fresh bounded tx + writer fence 下进行，未完成的原事务必须先排除；absence 只有在 fence 证明原写已终止且证据仍应存在时才有意义。不能把其他消费者完成/级联删除/重建同资源视为本次成功。Webhook 未确认返回非200（保持当前503）；上游重投策略取决于平台，不承诺必然重投；自有调用方用退避/同 operation identity 幂等重试、先回查，不改写原响应。PG COMMIT前中断、成功后回包丢失、重启、delete/recreate/cascade、proof到期均验收；对真实网络故障使用隔离注入，不以模拟 sink 代替。

### 10.2 核心观测及告警

| 指标族 | 最小指标 |
|---|---|
| 生命周期 | oldest accepted unresolved age / first_pending_age、latest gen age、receipt→durable Apply P50/P95/P99、eligible age、连续失败与dead；不称已ACK事件为unacked |
| 容量/公平 | R_o/R_c/A/D/O 各水位、最热桶、全局剩余、拒绝分类(topic/scope/slot/capacity/unknown)、eligible零服务、份额/空闲下拒绝 |
| 事务 | acquire/begin/guard/job/Apply/ledger/commit耗时、锁等待/连接池等待、长COMMIT和unknown计数，未进入阶段N/A |
| 清理 | 各 retention 类实际删除行/秒、expired backlog、最老已到期未删年龄、WAL/死元组/vacuum |
| 调度/配额 | claim/finish/净减少、inflight、per-endpoint call cost/429/cooldown、quota unknown、前台延迟/错误 |
| 对账 | 同一栅栏 snapshot 偏差、proof容量、epoch不一致、writer拒绝 |

有界 label：source/topic/class/shard/阶段/固定原因，owner/store 诊断仅受控查询或有界聚合，不以任意 ID 作为 metric label；日志不记录凭证/raw event、敏感业务内容。异步统计明确 freshness，硬计数精确；告警阈值由实验定标（错误ACK/跨租户/账本偏差立即阻断）。

## 11. 性能目标与验收（待评审数值）

硬门禁：0 wrong ACK / cross-tenant write / lost confirmed receipt within retention / wrong duplicate generation / cap exceed / counter leak / expired/superseded token passing final CAS / unknown blind retry / unauthorized cursor advance。故障实验允许 unknown response，要求持久状态可核验、原响应不改写、正确恢复。任何 quota 超发、旧版本覆盖新数据、未经授权的真实平台调用、缩短 retention 或放松 durability 均阻断。

| 指标 | 当前诊断 | 候选研究/商用门禁 |
|---|---|---|
| 接收稳态 | 30s/100s⁻¹ synthetic | L1 10/s，L2 100/s，L3 1000/s 研究；区分 offered/new/duplicate/intentional reject/overload/unknown |
| ACK P99 | 数 ms 常见，历史 400ms 尾部 | L1/L2 <=50ms，L3 <=100ms 候选；成功与拒绝分位分开，全请求预算不变 |
| 64并发 | fail-fast 8/64 | 先研究 >=95% eligible success（>=61/64）；最终原型23/64，非既定可达。slots/等待区/等待时限为实验变量，等待、body、DB及响应共用400ms预算；不含故意禁用/容量耗尽 |
| Worker | 约1/s mock | 10/30/100 completions/s 分级 mock；真实平台另以证明 quota 推导 |
| 端到端 | 未完成完整验证 | 每业务类从 receipt 确认到 latest generation durable Apply，记录 P50/95/99、首条等待与最新版本等待 |
| 积压 | hot 场景573/574/574 active | 声明可持续负载下 backlog slope 不持续为正、突发后可恢复；排除明确 dead/blocked 后仍须统计原因 |
| 公平 | near-full 顺序耗尽 | 保障条件下 eligible owner/store 不长期无服务；定义窗口/最低份额与最大年龄 |
| 清理 | 500 rows/min 配置 | 预装 retention scale + sustained expiration；候选清理 >=1.5×持续到期速率，不挤占核心资源 |
| 资源 | 短时隔离 pool=4 | DB CPU/IO/WAL/pool/lock/heap/index/bloat/vacuum/backup，候选前台P95退化≤10%、P99/错误率单独门禁，无安全退化 |

候选门禁数值由 B0 评审批准、后续实验定标；L3 是研究，不是交付承诺。每阶段沿用 #285 真实用例与失败证据，新增对应对照，固定硬件/版本/durability/seed、fresh fixture、重复三轮；报告全区间及中位数，不挑最好样本。区分诊断 CI PASS 与性能目标/SLA PASS。增加 30–60s、长时间稳态（1h/6h/24h分级、按资源/成本批准）、近满容量、80%/95%热 owner、轮换输入顺序、独立前台/其他业务 pool pressure、混合 topic、coalescing ratios、真实 fault injection（PG crash/restart、network COMMIT loss、lease expiry、quota crash/cooldown、迁移回滚）；在隔离环境先做，不使用生产数据。未达到研究目标如实记录，实施/发布硬门禁须明确裁决，不能靠调低负载或放宽安全门禁。

补充恢复门禁：outage T 时 backlog≈λ_job*T；恢复净消化率 μ-λ_job>0 才能收敛，恢复时长 backlog/(μ-λ_job)。示例20/s×600s=12,000，恢复30/s则约20min，非已达SLA。验证停止Worker10min且继续有效入队、恢复后持续正常流量；区分投影、完成事务、净减少、合并及terminal，记录 oldest age，不因拒绝全部新流量伪造收敛。阶段性能优先级：消费/API成本、长期清理、故障恢复优先；再解决OFFSET/全局锁、租户隔离；接收 P99和复杂调度/分区按证据升级。

## 12. 实施依赖与优先级（全部待批准）

| 阶段 | 允许范围及退出证据 |
|---|---|
| B0/F0 | V1.2 仅冻结第一批隔离研究边界（有条件通过）；完整运行时契约 HOLD。#285 合并后完整 CI 补证与负责人批准仍为开工条件 |
| B1A | 默认关闭隔离容量原语：A+D envelope、receipt/proof预算、固定/override/子桶+必要弹性对照、exact counts、rollback |
| F1 | 默认关闭 Worker 并发、小批/逐槽、现 coordinator 下收益、lease/未知证明/业务版本门禁；与B1A解耦，不独立接线 |
| F3A | 提前只读 caller topology/成本/配额证据；与B1A/F1并行，不提高真实流量 |
| C2 | 提前身份映射/alias guard原型、writer/RLS/FK清单；不独立切换授权 |
| B1B | 生命周期 delta、连续失败、proof、所有 writer/删除与迁移契约 |
| B2/C1 | 长期清理/存储成本、去OFFSET、stats/operations_summary开销；先普通表 |
| D1/D2 | 新锁序和application32、全部入口与checkpoint/恢复；所有 writer兼容且验证后才替换全局锁 |
| F2 | WRR/轮转/Aging、跨实例预算；按证据升级DRR |
| F3B | 唯一权威 permit 原语与故障验证；保留旧coordinator直到替代通过 |
| F4 | B/D/F集成、业务投影、积压/真实故障对照 |
| E | D后入口slots/wait/400ms预算优化，可与F集成研究并行 |
| G | 500店长期综合验收、故障/回滚、前台资源保护；5000店远期研究；发布另批 |

第一批仅 B1A/F1/F3A/C2 解耦研究，须负责人批准设计或明确批准原型范围；不接线、不提交生产参数。第二批治理实际瓶颈；第三批仅证据驱动动态调拨、DRR、物理分区、独立pool。单一领域契约责任线，不允许两条线各改同一 writer/状态机。精确HEAD CI、实际日志、独立复审、所需PG17零跳过。Windows 按scope。不把研究目标当发布通过。

## 13. 迁移、版本栅栏、删除与回滚

首选短维护窗（当前历史诊断20k规模，不代表真实生产表规模），停旧 admission/claim/replay/compensation/discovery/prune/OAuth/delete/admin writers，drain/核验 leases、cursor、inflight；数据库强制拒绝旧 writer（角色权限/受保护写入入口或经过验证的 DB trigger/version fence，旧二进制不读 epoch，不能仅靠新代码开关），逐个识别后台与 CLI 连接/角色。若不能真实阻止旧 writer，则 HOLD；不假设“进程都停了”即可证明。兼容扩展→停写→有界事务backfill/校验→激活新 epoch→确认旧 writer失败→新 writer接线→旧结构退役另批。数据规模/维护窗不可接受才设计在线增量回填或双写，先证明 exact snapshot+delta 和写入栅栏。迁移禁止早删/降durability/覆盖已ACK数据。

**R04 · 店铺停用与删除。** 现有 store FK ON DELETE CASCADE 可能引入隐式逆序。目标优先 RESTRICT 和队列域有序显式处理。停用或解除授权不授予删除权限。按独立批准的删除策略分阶段执行：

1. 锁定旧新 alias 和 scope，停用店铺并递增 auth_revision，拒绝新准入和认领。核对在途任务、租约与凭据，阻止撤销后的旧 Apply。
2. 在允许清理的范围内按 §6 有界分批处理，实际行变更、账本增减与可重入进度同事务。批间释放锁，重启按持久进度重验。仍在保留期、未完成或归属不明的数据继续保留，不自动重绑。
3. 核验全部业务 FK、RLS、账本和剩余引用。仅在保留义务解除、无阻塞引用且有明确授权时删除父行。否则维持停用，禁止级联绕过。B1B/D1 验证大店批间中断与重复恢复、并发解绑、删除与 retry 交错。

**R05 · 持久状态归属。** 以下为逻辑清单，不要求每项新建表。启用前逐项核对容量、权限、历史初始化、回收条件及恢复责任。

| 状态及责任域 | 容量、保留和回收 |
|---|---|
| 队列 receipt、job、dead、proof | 按 §3、§10.1 分域限额与到期回收，保留未决操作所需证据 |
| 队列资源失败、退避和保护期限 | 优先复用 job/dead，按资源限制状态数量，覆盖重建后的有效冷却，失效且无未决引用才清理 |
| 配额 permit、cooldown | 按 scope 限制预留、在途及历史结果，核实终止与恢复窗口后清理，不能仅靠 TTL 解禁 |
| 业务观察版本 | 优先复用业务版本，仅不可比资源按需保留 fence，旧读取不再可能生效后才回收 |
| 映射 alias、授权 revision 与资源互斥键 | 映射域维护授权，队列域维护资源互斥。按实际映射与活动资源约束，未知身份或被拒请求不得无限创建持久 guard，优先事务级互斥 |
| 队列 app guard、桶分配、used 与 epoch | 按有效应用和受控配置限制，余额、预留、在途操作和历史引用清零后退役 |

回填清单包含 app active、各桶分配及 used、alias/auth_revision、资源失败状态和已有恢复证据。新状态无历史依据时记录未知及保守处理策略，不能伪造历史成功。按域在同一写入栅栏下核对后才能激活。

| 阶段 | 旧二进制 | 回滚边界 |
|---|---|---|
| expand only、未切换 | 经证明可用 | 停候选、保留兼容schema |
| backfill/fence中 | 禁止旧写 | 回滚同事务或重做对账；不得解除 fence 后保留半成品账本 |
| 新epoch已接线 | 旧写必须DB拒绝 | 停准入/claim，drain/reconcile receipt/job/lease/checkpoint/proof/permit；证明确切逆迁移兼容才回旧，否则forward fix |
| 新状态/配额模型 | 旧代码可能误认领/不识别证明或忽略epoch | 不允许混跑；如未来terminal_blocked，先证明旧版绝不可认领 |

短时503需单独批准并明确上游不保证重投；不能恢复旧备份覆盖切换后ACK。所有生产迁移、部署、订阅、真实平台请求、Worker/API quota/OTA另行授权，REL-04/WB-06E/E1不变。

## 14. 独立评审任务清单（请直接提出反例）

请审查者以固定源码 SHA、实际 #285 日志、当前 Draft 文档为依据，不把候选当成实现。请按 P0/P1/P2、文档章节/代码证据、反例/可复现测试、建议修正、是否阻断给出结论。至少覆盖：

- RQ1（容量）静态域预算与 owner/core 保留如何防止闲置/热域饥饿？动态借用何时必要？硬总量证明和 escrow 代价是否合理？D 满、leased→dead、cascade、prune、重复、commit unknown 是否守恒？
- RQ2（锁）全路径 rank 是否有遗漏或逆序？Replay 多域、FK implicit locks、OAuth alias 新插入/歧义、Worker Apply 与前台同步是否有死锁或授权竞态？如何给出确定性 PG17 实验？
- RQ3（身份/存储）完整 unique keys、source collision、7d/2h/30d、PK/FK、跨日 partition、时间窗口 prune vs re-delivery、授权版本是否保持？普通表是否先足够？
- RQ4（消费）claim、latest generation、租约到期、未知 claim/finish、terminal escrow、同资源/不同 child 并发、跨进程 inflight 是否成立？DRR 是否过度设计或有饥饿？
- RQ5（配额）现行应用级锁与 foreground gate 的替代能否保持跨进程限流？permit/crash/429 persistence、已发 HTTP 与 reservation expiry、未知配额及其他业务是否存在漏网？
- RQ6（迁移）所有 writer 清单与版本栅栏是否可执行？旧/new 混跑、backfill/cascade、故障回滚与避免丢 ACK 是否明确？
- RQ7（性能）实验模型、长期容量估计、候选 SLO、资源预算、其他业务压力、公平及 tail/fault gates 是否有误读或缺项？是否将目标误作已证实能力？
- RQ8（拆分）B1A/F1 并行边界是否正确？有无需要提前解决的接口/依赖，能否更简单？避免机械增加 PR、模块或中间件。

### 14.1 三份评审归并与 Decision Log / Sign-off Matrix

审查输入：第一份8项优化及Decision Log建议（负责人转交），第二份6 P1及P2（负责人转交），[第三份完整评论](https://github.com/Fan6512/una-seller/pull/286#issuecomment-7793485832) 5 P0、5 P1。原始等级保留，不把重叠问题重复统计。以下为设计提议，不是负责人签核或通过PG17实测；V1.1 第二轮复审后的裁决与验证归属见 §14.2。

| ID / 评审来源 | V1.2 裁决与备选 | 责任线 / 退出证据 |
|---|---|---|
| D01 热账本/静态倾斜（1-1/2；2-P1-1/2；3-P1-2） | 固定反例；硬额度+core/owner floor；override/预分配子桶；必要时低频弹性；软统计异步，保障与历史释放见 R06 | B1A；hot80/95、慢COMMIT、空闲拒绝、epoch守恒 |
| D02 终止容量（1-3；2-P2；3-P1-1） | 简化A：A+D envelope，无E；部分预留/terminal_blocked延后 | B1A/B1B；满载终止、回滚、dead30d、O预算 |
| D03 app32（2-P1-6；3-P0-01） | 现行后台水位保留；app精确guard短事务；替换另批 | D1/D2；22+10+10反例、实时交错、cursor |
| D04 锁序/删除（2-P1-2/3；1-1/5） | 资源/Apply先、账本最后；锁模式及全序见 R01，分批删除见 R04；隐式锁审计；不通过则保留旧锁 | B1B/D；慢Apply、replay、FK/cascade、跨writer死锁 |
| D05 来源/身份（2-P1-4；3-P1-4/5） | 前缀空间明确；默认不改expires_at；异常冲突拒绝/独立迁移；alias guard覆盖实际scope | C2/B2；全writer、跨日/phantom/撤销 |
| D06 完成/未知（1-4/7；3-P0-02） | token+current gen CAS，proof或可验证版本；缺行非成功，见 R02/R07 | F1/B1B；commit loss、delete/recreate、原503 |
| D07 连续失败（3-P0-03） | episode age/连续失败与gen尝试分离；退避不被新事件重置，保护到期按 R03 退出 | B1B/F1；24h虚拟时钟、恢复与终止 |
| D08 投影顺序（2-P2；3-P0-04） | 官方版本或同资源跨writer协调；applied_generation非跨topic版本 | F1；前台/worker交错、合法回退 |
| D09 quota（1-5；2-P1-5；3-P0-05） | F3A提前，F1保留旧coordinator；唯一权威+permit状态机，按 R07 证明累计上界后才可切换 | F3A/B；429/崩溃/旧新dual、额度/前台 |
| D10 公平（1-6；2-P2；3-P1-3） | WRR/owner轮转/老化优先，DRR证据驱动 | F2；轮换输入、eligible age/份额 |
| D11 清理/观测（1-8；2-P2；3§5/6/8） | 普通表、自适应清理、指标/成本/积压恢复；分区仅对照 | B2/C1/F3A/G；长期到期×1.5候选、前台/资源 |
| D12 栅栏与发布（2-P1-3；3§7） | DB强制旧writer fence、短维护窗、回滚矩阵、R04/R05 状态清单 | B1B/D/G；旧二进制拒写、迁移/恢复 |
| D13 验收与拆分（三份） | 500店优先、F3A/C2提前、E后置；400ms总预算、L3远期 | B0/G；最终#285主线补证、独立复审、owner批准 |

### 14.2 V1.2 第二轮复审裁决与退出条件

**第一批隔离设计有条件通过，完整运行时契约 HOLD。** 认可 B1A 容量、F1 Worker、F3A 只读调用审计、C2 身份映射的研究范围。启动前仍按 §12 补齐 #285 合并后完整 CI 并取得负责人批准。四条线分别隔离、默认关闭、不接线、不提交生产参数、不增加真实平台请求。F1 继续使用现 coordinator。不得各自建立重复账本或状态机。

| 修订 | 关联决策 | 最迟验证节点及退出证据 |
|---|---|---|
| R01 | D03/D04 | D1 接线前证明锁模式、FK、rank5 全序和维护路径一致，无逆序 |
| R02 | D02/D06 | B1A 退出前验证多轮重试和耗尽时已认领任务仍可退出，恢复额度守恒 |
| R03 | D07 | B1B 冻结前验证持续 G>g 时有限退出、未处理版本可追溯、跨 job 冷却有效 |
| R04 | D04/D12 | B1B/D1 接线前验证停用隔离、分批恢复、保留义务与最终对账 |
| R05 | D05/D06/D09/D12 | 各状态接线前确认容量、归属、回填、清理、权限及恢复边界 |
| R06 | D01 | B1A 退出前验证保障不可调拨，旧 epoch 行按原归属正常释放 |
| R07 | D06/D09 | F1 接线前验证最终 CAS 与慢提交；F3B 切换前验证 429 累计额外发送上界 |

上述条目是后续验证要求，未声明 PG17 原型或真实故障验收已通过。仅对未满足的条目和受影响契约定向复核。后续接线、迁移、合并和发布分别审批，§13 约束不变。
