# WH-PERF-B0 / PERF-F0 联合架构设计 V1.0

> 状态：DRAFT / DESIGN_REVIEW_PENDING。本文是待裁决的设计，不是已批准的实现、迁移、生产参数或商用 SLA。  
> 日期：2026-12-17。源码锚点：main bfc2ccac43090e4f653d286fed880469593d64dd。  
> 关联：#281、#284、#285；REL-04、WB-06E、E1 和其他发布门禁独立保持。  
> 本 PR 仅新增本文。禁止运行时代码、迁移、CI 配置、生产数据、配置、真实平台调用及订阅修改。设计可以先行，实施须等待 PERF-A 合并及本设计独立评审/负责人批准。

## 1. 摘要与证据边界

目标是保留 Go + PostgreSQL 17 集成式后端，以数据库事务为唯一持久事实源，解决长期容量、全局串行化、消费积压及多租户公平性。不引入 Redis/Kafka，不拆微服务，不以服务器升配代替结构设计。四个逻辑层：授权及有界入口、原子收据/容量/任务、共享公平调度、官方读取与本地事务投影。

基线 #285 尚为独立 Draft；本分支直接从 main 创建，不把其测试提交混入本 PR。已通过的测试树锚点 7d5b10a7ef38eae2b56c2fc70cc56eed2b5b89f1，merge checkout 95b2ac73c28c2994b898cb458dd617c1e17d3e1c（树差异 0），PG17.12、Go1.26.12、pool=4、fsync/full_page_writes/synchronous_commit=on。专项 [49954431617](https://github.com/Fan6512/una-seller/actions/runs/49954431617/job/153974024854) 144/144 叶用例、零跳过；常规 [49954431676](https://github.com/Fan6512/una-seller/actions/runs/49954431676) 5/5 PASS；归档 HEAD 4561c7586bbabf64357da943d0c9f50efe1612a2 自身 CI 在设计时尚未最终确认。详见 [#285](https://github.com/Fan6512/una-seller/pull/285) 及 [归档文档](https://github.com/Fan6512/una-seller/blob/4561c7586bbabf64357da943d0c9f50efe1612a2/docs/architecture/WH-PERF-01A-BASELINE.md)。

| 诊断证据 | 数值 / 限定 |
|---|---|
| 合成商用 | 100 owner / 500 store / 2500 mapping；100 请求/s，30 秒，四场景各三轮 |
| 最新商用结果 | 36,000 请求 / 31,200 confirmed new / 3,000 capacity / 1,800 topic reject / 0 slot / 0 unknown / 0 client drop |
| 成功 ACK P99 三轮中位数 | uniform 2.604ms / near-full 3.213ms / hot+worker 3.712ms / hot no-worker 2.930ms |
| 容量 | near-full 每轮 20,000 retained，顺序输入使部分用户零 ACK；不是针对特定租户算法的证明 |
| 消费 | hot+worker 29/29/29 finishes，574 pending each；无 worker 601 jobs；mock，不是实际平台吞吐 |
| 突发 | 原 16/32/64 并发中位 ACK 8/8/8；实验 8 active +32 wait/50ms 为 16/32/32；不是生产默认 |
| 历史异常 | 0fbb72de 有 420 slot_exhausted（49952535881）；aca5d112 有一次约396ms COMMIT 后八次未知（49940175053）；根因与历史收据结果 UNKNOWN |
| 存储估算 | 历史约649.68 B/receipt（表+索引）、1597.25 B/new receipt 的集群 WAL 测量；非生产成本承诺 |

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
  P --> G[事务外官方 GET]
  G --> F[授权重验 / 租约 fence / 本地 Apply]
  F --> Q
  F --> K
  K --> M[有界维护 / 对账 / 告警]
```

1. 未确认持久化不得 HTTP200；错误授权、未知/歧义身份、禁用主题、错误资源契约 fail closed。已确认事件不因容量重新分配而丢失；允许平台合法重投。
2. 完整收据身份与活动任务身份保持现行语义；新收据 + generation + 容量变更同事务。重复只确认现有收据，不新增 job、不加 generation、不消耗新额度。
3. 业务投影、租约校验和完成/重新排队/死信转移及容量释放同事务；不能仅凭资源存在视为最新 generation 完成。通知只是 hint，使用当前 OAuth 读取官方资源，最终重验授权。
4. Webhook 与 replay 的未知提交必须可回查（分别用完整收据键、checkpoint revision/offset + receipts）；回查不能把原始 503 变成 ACK，不盲目创建新身份或推进 cursor。
5. RLS、店铺/owner/application 作用域、allowlist、无 raw payload/token/买家内容日志等原有安全边界不退化；可观测标签 bounded，不按任意用户 ID 扩展指标基数。
6. 保留同步提交与保留期限：官方 webhook/missed_feed 7d、compensation 2h、dead 30d；不得为了容量提早删尚有效的历史收据或强制删除未完成任务。现有补偿抑制/重试语义先保持。
7. 两条线的原语可并行研究；正式接线须同一事务契约和同一版本写入者，禁止旧/new writer 未证明兼容时混跑。

## 3. B0-01：生命周期与账本维度

保留现有 inbox/jobs/cooldowns 主表作为首选原型，先逻辑分离容量；死信物理拆表、分区另行取证。独立统计和预算：official retained receipts（webhook+missed_feed）、compensation receipts、active jobs（ready/leased/cooling/retry）、dead jobs、可选 terminal escrow。lease/cool/retry 均是 active 子集，不额外加总。dead 与 active 的容量不可互相隐式抵扣。已完成 job 删除，receipt 继续保留。单独跟踪 first accepted age 与 generation pending age；当前 pending_since 会因新收据更新，不能用其替代端到端最老事件年龄。新增观测字段属于后续实现，不在设计 PR。

### 3.1 状态变化与计数矩阵（候选）

R=official 或 compensation 对应收据计数，A=active，D=dead，E=terminal reservation（若选择方案 A），同一事务回滚则所有 delta=0。

| 路径 | R | A | D | E | 条件 / 原子边界 |
|---|---:|---:|---:|---:|---|
| 新收据 + 新活动资源 | +1 | +1 | 0 | +1 | 授权、容量、receipt、job 同事务 |
| 新收据 + 已活动资源 | +1 | 0 | 0 | 0 | generation+1，更新 child；已 leased 不丢 lease |
| 已有完整收据 | 0 | 0 | 0 | 0 | 授权仍重验；满载可确认重复 |
| 已死信资源的新合法事件 | +1 | +1 | 0 | +1 | 新活动 job；既有死信保留 |
| 认领 / lease renew（若以后采用） | 0 | 0 | 0 | 0 | 不重复计 active |
| retry / defer / cooldown | 0 | 0 | 0 | 0 | 保留原 lease/attempt/generation 语义 |
| 老 generation 完成，新 generation 已到 | 0 | 0 | 0 | 0 | Apply 事务及 release lease 保留最新 job |
| 最新 generation 完成并删除 | 0 | -1 | 0 | -1 | Apply + delete 同事务 |
| terminal retry / exhausted lease → dead | 0 | -1 | +1 | -1 | 终止与预算转换原子 |
| 到期收据清理 | -1/row | 0 | 0 | 0 | 按实际 DELETE RETURNING、原 source 归属 |
| 到期 dead 清理 | 0 | 0 | -1/row | 0 | 30d 之后实际删除 |
| 店铺删除 / 迁移 / 管理修复 | 实际 -n | 实际 -n | 实际 -n | 实际 -n | 审核 FK cascade、权限和所有 writer；不允许绕过账本 |

终止容量策略待审：A（推荐安全原型）每个新 active 同时预留终止位置，保证 D+E<=dead envelope，终止只转换 E→D；代价是较保守，dead/escrow envelope 必须按 active 上界与 dead 留存量规划，不能成为新的无意全局瓶颈。B（对照）独立 dead 上限 + 明确、仍计入 active 的 terminal_blocked 状态，禁止继续 GET/无限重试，保留可恢复证据及告警；待空间可用后原子转移，不提前释放 active。禁止在 D 满时静默丢弃、提前删 dead 或把终止当作完成。最终方案须在 B0 复审裁决；E 不是第五种实际 job 数，不与 A+D 相加计算行数。恢复死信须独立审批，不能用自动重放绕过现有语义。

## 4. B0-02/03：分域容量、租户保障与并发计数

### 4.1 预算层次

L0 系统硬资源预算（磁盘、WAL、连接、总 receipts/active/dead）；L1 业务类保留及来源预算；L2 owner 最低保障/软配额；L3 store 突发、软配额及消费 in-flight。核心：orders/shipments/claims；客服：questions/messages；普通：items；低优先级背景修复/扫描。分类仅决定资源策略，不能新增启用主题。P3 补偿和 replay 的业务优先级/来源限制分开考虑：不可因 source 低优而延误应优先的真实订单。官方收据共享去重语义，不按来源隔离唯一键。

硬上限需要事务级精确保证；磁盘安全水位则是独立观测与止损策略，不把估算 bytes 当精确计数。每种计量单位独立预算。建议固定分域额度 + 本地账本先验证，再考虑动态额度转移。分域候选为 stable hash(owner_user_id) 的固定映射，不随活跃店数变化；同 owner 的所有 app/store 归入同域，防止靠开更多店跨域获得额度。16/32/64 桶作为实验矩阵；单 hot owner 会形成域内热点，是首选方案明确的局限。评估若再按 store/resource 子分域，owner 保障如何精确维护且不引入全局锁。域映射、hash 版本、seed、epoch 固定且持久，禁止进程随机 hash；reshard 须单独迁移/栅栏和对账。数据库键中域/owner/app 的选择必须与实体授权一致，不能以裸 seller_id 为分域身份。

对每类资源 k 和预算 epoch：

```text
0 <= used[d,k] <= allocated[d,k]
sum_d allocated[d,k] <= global_hard[k]
used[d,k] = actual durable rows attributed to d,k
if terminal escrow: dead[d] + reserved_terminal[d] <= terminal_budget[d]
```

初期 static hard partitions 是最简单可证伪方案，但可能有闲置容量/热域拒绝，不宣称天然公平。按域预留核心池及非保留共享池，按 owner 配额进行确定性的准入分配；同时检查域/类/owner/store 约束而不是多次增加同一物理资源计数。每个保障池分配总和必须不超过可用额度；首次/新租户如何获得保障须由配置和受控额度分配处理（不能为任意未来 owner 无限预留）。不承诺每个店或用户均有固定绝对额度。保证仅在授权、主题、有效资源、对应保留额度和系统健康满足时成立。借用的是未用额度，禁止回收已使用额度、驱逐已 ACK 数据；空闲额度转移需明确 recall/最小保留。静态模型若不能达到公平与利用率目标，再比较 escrow/block allocation 或动态调拨：低频控制面锁，原子更新供受域，epoch fencing，不能在每个请求上更新同一全局计数行。借用失败 503/按契约重试，不能偷偷绕过硬上限。

候选账本字段（非 DDL）：budget_epoch, shard_id, resource_kind, allocated, used；业务类/owner/store 子账本与 guard 的具体主键和写入成本由 B1A 原型比较。所有计数变更和实体写同事务，用受约束的条件 UPDATE 与实际 row changes/RETURNING；避免读后写竞争。重复不得预留新容量；job upsert 必须根据真实 insert/update 决定 delta，不能用预查询猜测，不能依赖未承诺稳定的系统列。精确对账以同一快照/写入栅栏读取账本与行；不准后台无锁重写 used，不准以定期校准修正常态漏计。发现 mismatch 冻结受影响准入域、保留数据、受控重建。必须覆盖删除 cascade、prune、lease-exhausted、所有 admin/repair paths；选择事务显式原语或数据库 trigger 前先做全 writer 清单，禁止两者重复计数；如果无法证明 cascade/旧 writer 覆盖，不得启用。计数路径不得因指标采集引入全局串行化。

## 5. B0-04/05：完整身份、去重、保留与存储选择

原始 0014 唯一约束（正式迁移前复核最终 schema）：

```text
receipt key: store_id, owner_user_id, application_id, notification_user_id,
             topic, resource_id, event_key
active job:  store_id, owner_user_id, parent_seller_id, application_id,
             topic, resource_id WHERE dead_at IS NULL
```

收据键不含 parent_seller_id/source/enqueued_at，任务键含 parent_seller_id、不含 child。保留现有 child 更新与 parent/owner scope fencing，禁止为方便分区擅改键。事件哈希优先 opaque provider _id，缺失时按原 received 时间；不改变 hash 语义、来源冲突语义或到期定义。跨 source 同键碰撞与 compensation/official 生命周期冲突是需要设计评审的边界：不能在未证明来源 key 隔离的情况下让先到 compensation 使 official 去重不足七天；若确有碰撞，提出明确、兼容且经过回归的 retention upgrade 方案，不能静默改语义。

| 方案 | 取舍 | 推荐 |
|---|---|---|
| 普通表 + 完整唯一索引 + 有界清理 | 最少变更，跨日天然去重；需要评估 bloat/vacuum | B2 第一选择 |
| Hash partition by 稳定的唯一键组成字段（如 owner） | 唯一键可含分区键；清理仍为行级 | 对照 |
| 时间分区 + 独立全局去重登记 | 可 detach/drop 到期数据；增加写放大与事务耦合 | 仅当证据支持 |
| 直接按 enqueued_at 分区并将时间加进唯一键 | 同一事件跨日落不同分区 | 拒绝 |

PG17 [partitioning limitations](https://www.postgresql.org/docs/17/ddl-partitioning.html#DDL-PARTITIONING-DECLARATIVE-LIMITATIONS)：分区表的唯一约束必须包含分区键；若用 hash(owner) 还要评估现有 id 单列 PK、FK 和所有依赖，不能仅因 receipt UNIQUE 已含 owner 就断言无迁移风险。时间分区若入选，独立去重索引记录与分区 payload/receipt 的生命周期和事务提交必须一致，跨日 replay、保留窗口内重复、清理/重投并发与恢复均通过；分区 drop 不能让账本失真。保持精确旧值、时区、source 分类；过期删除按实际 rows、批量有界，按 source/time 评估索引；清理不得持有长事务或阻塞核心业务。监控 heap/index/TOAST、vacuum lag、WAL、备份与恢复，不仅看 delete SQL 耗时。当前 500/min 只是维护配置上界（约8.33/s），不是持续清理实测。

### 5.1 容量推演（假设独立有效新事件、均匀分布，10x 峰值）

| 500店/每店每日新事件 | 平均/s | 10x/s | 7日 rows | receipt+index GB | 日 WAL GB |
|---:|---:|---:|---:|---:|---:|
| 100 | 0.58 | 5.79 | 350,000 | 0.23 | 0.08 |
| 1,000 | 5.79 | 57.87 | 3,500,000 | 2.27 | 0.80 |
| 10,000 | 57.87 | 578.70 | 35,000,000 | 22.74 | 7.99 |

5,000 店在相同每店假设下放大十倍。按历史 649.68 B/row、1597.25 B/new 的近似线性估算，未含 jobs、bloat、其他模块、备份、WAL 保留/归档；不是生产磁盘 sizing。必须测量完整七日保留所需成本或等价预装数据与长期稳态清理，而非将 30 秒 ACK 测试外推。

## 6. B0-06：授权映射与事务/锁契约（D 前置）

### 6.1 授权与索引

现有 scopeCandidatesSQL 用 seller_id OR JSONB child 反查、LIMIT2、FOR SHARE、恰一且 connected/verified。C2 优先研究 owner/store/parent/child/site/logistic 映射 B-Tree，保持 unknown/ambiguous=403、known unavailable=503。不要创建“first match wins”唯一索引或迁移时覆盖冲突；parent/child alias 相同要按 store 去重而非把同店判为多店，跨店 alias 歧义必须 fail closed。映射是 store connection 授权的派生索引，不是第二个权威；映射写入、解绑/刷新、owner/parent/授权变化与 revision 栅栏同事务；无映射或版本漂移不得 fallback 到不安全的缓存。旧 JSONB 读路径可做影子核验；未证明所有 OAuth/refresh/delete 写路径一致前不切换。单纯 FOR SHARE 已存在行无法保护新 alias 插入造成 phantom ambiguity；拟用稳定 alias guard/明确可证明的隔离级别与冲突策略，覆盖“零候选”及新候选插入。不要用裸 seller_id 绑定业务租户。

### 6.2 全路径锁顺序候选（必须评审，而非已证明）

目标 rank：0=版本/维护写栅栏（常态不可是全局独占行），1=专属 checkpoint/operation guard（仅对应路径），2=授权 alias guards、store scope（同类按稳定 canonical key），3=涉及的 capacity domains/sub-ledgers（按 domain/类/owner/store 的统一顺序），4=receipt identity 与 active job keys/lease rows（子顺序固定），5=业务投影/局部冷却行/游标 update（已持 checkpoint 不重新逆序锁）。API quota/permit 单独短事务，不与上述业务锁交织。PG [explicit locking/deadlock guidance](https://www.postgresql.org/docs/17/explicit-locking.html#LOCKING-DEADLOCKS)。所有路径获取必要子集，禁止获取高 rank 后反向申请低 rank。预读/候选选取不是锁定事实；实际加锁后必须重验。多 key 操作先收集所有 key，排序后一次规划，若发现额外低 rank key 回滚并有界重试或安全拒绝；不延长 400ms ACK 总预算。具体同类 key 排序、FK/cascade 与 business Apply 所涉及的隐式锁需在实现前审计，不能宣称以下矩阵已消除全部死锁。

| 路径 | 候选获取顺序 | 特殊边界 |
|---|---|---|
| Webhook new/duplicate | version→alias/scope→domain→receipt/job | scope 仍需新鲜；重复不改额度；synchronous_commit=on |
| Compensation / Discovery | version→checkpoint(若存在)→scope→domain→receipt/job→coverage/watermark | 保持现有 suppression、discovery covered vs backpressure；游标不能提前推进 |
| Missed Feed 整页 | version→checkpoint→全部 alias/scope 排序→全部 domains 排序→全部 receipt/job 按稳定键→checkpoint update | fetch 事务外；offset/revision 重验；任一不合格整页 rollback；保持 page/active guard，不得逐条独立提交 |
| Claim | version→候选域/必要 scope guard→job row | 先选候选、再按 rank 认领，SKIP LOCKED 与重验；不能先锁 job 再补域；无可用 worker slot 不认领 |
| Finish | version→scope(s)排序→domain→lease/job→Apply | 保留 final identity proof，Apply 不调用外部 API；新 gen 留 pending，完成最新才释放 A/E |
| Retry / expired lease / terminal | version→必要 scope→domain→job→cooldown | 过期/旧 token 无效；terminal 转移同事务；维护限量 |
| Prune | version→domain→receipt/dead row | 只删实际过期；选择候选后重验、DELETE RETURNING 回收额度 |
| OAuth mapping 更新/撤销/删除 | version→alias guard(旧新全集)→scope→domain→cascade/job/receipt→business | 需完整清单和隐式 FK 锁审计；禁止逆序；删除语义另行审批 |
| Quota acquire/finish | 独立 quota scopes canonical order | 不在其他事务持有时调用；数据库连接不覆盖外部 GET |

当前 replay page 最多 active+len(events)<=32 的保守限制，与 compensation/discovery 的 32 水位和 shared cooldown 均需兼容，直至单独验收替换。多分域 replay 可能一次持多把锁，限制 page、并发、等待及失败重读；不为提高 replay throughput 而破坏 checkpoint 原子性。必要时用专属受控低速 replay lane，不扩大实时事务锁影响。未知 commit 不得盲目重新推进 revision；重复请求在完整授权重验后可按同键安全恢复。最终 SQL 要在 READ COMMITTED statement snapshot、冲突/锁等待可见性下验证，不能把旧全局锁下 CTE 的先验假设搬到分域实现。

## 7. F0-01/02：有界 Worker 与租约一致性

不重写任务系统，不每店创建常驻 goroutine。复用现有 FOR UPDATE SKIP LOCKED、lease token、generation、retry/deferral、scope validation 和 Apply；PG17 [SELECT locking clause](https://www.postgresql.org/docs/17/sql-select.html#SQL-FOR-UPDATE-SHARE) 可用于队列类访问，但不保证公平。

- 1/2/4/8/16/32 Worker 数是实验点，不是生产默认；只在执行槽可用时 claim，不预认领一大批等本地排队。调度器 wakeup/短有界 polling + idle backoff，通知信号仅为 hint，PG 仍是事实源；进程重启可重新发现。保持现有时限直至验收变更。
- 现有每秒一次认领、单消费者；Prepare 在短 scope transaction 之后调用官方 API，finish 在授权与租约事务中 Apply。保留旧 gen Apply 的现有语义并确保晚到 gen 持续可见；不擅改为跳过旧 Apply。业务 projection 必须可幂等/防止较旧官方读覆盖更新的已提交状态，核查其他前台同步写路径。
- 跨进程并行不仅是本地 semaphore；必须有持久/有界全局和 owner/store in-flight 预算（候选 lease-derived accounting / transaction counters）。不能依赖单进程内存计数作为全局硬上限。claim 与 in-flight reserve 原子，release/recover 同事务。处理未知 claim/finish commit，按 token + job id + gen 回查；不在未知 claim 时执行 API。
- 不在 DB 事务内等待执行槽/API 配额或外部网络；若已领取但额度不足，按现有 Deferred 语义短期释放/退款，不忙等、不无限重试，保留最终 dead policy。租约与 attempt/超时续期需按故障时钟、跨进程和长任务证明，禁止过期 worker 再提交。优先维持现有 45s lease/35s runOnce/30s work/8 attempts；不能因提高吞吐盲目延长或取消。
- 清理、统计、过期租约回收独立有界 maintenance，按实例或 leader/lease 防止每个 Worker 都全量扫描。维修 worker 失败不阻塞全部消费；上限/批次/轮询根据实测。
- 优雅停机：停止新认领，有限 drain；未完成由租约恢复，取消未知写入须回查。禁止为赶发布强行删除任务或解锁仍在执行的 token。

## 8. F0-03：业务类 / Owner / Store 公平与背压

推荐三级 work-conserving weighted DRR（候选）+ age boost：先业务类（订单/物流/索赔核心；客服高；商品普通；背景修复/扫描低，具体 replay/compensation 优先级按业务和来源规则），再 owner，最后 store/resource。权重不是固定独占槽；核心保留执行槽和配额与权重分开；低优先级有非零服务机会及最大等待目标。调度只能在 eligible（enabled、授权可用、ready、非 cooldown、额度可得）集合中比较，不把冷却或平台拒绝算作算法饥饿；报告不可执行原因与年龄。实际成本使用 API 调用次数/时间等 bounded 估计，防止高成本任务利用“每 job 一票”占用资源。初始实验 60/25/15（核心/客服/商品及后台）及替代权重；不承诺产线比例，核心最低保留独立。比较 DRR 与简单加权轮询/老化，避免实现复杂度超过收益。

多进程下 owner/store 公平状态不能各自独立导致全局失衡：比较单逻辑调度器（有界并行、可恢复）与分域 scheduler/持久 deficit/cursor；禁止新的每次 claim 更新全局单行热点。候选索引从实际 ready set 提供 bounded 候选，不全表扫描、不因为固定 LIMIT 让热 owner 永久排在前面。定义最大 eligible age、每 owner/store 完成/等待分布、核心类保障与最小份额；公平性以可用资源与 API budget 为前提。测试 100 owner/500 store、80% hot、不同 job cost、冷热轮替、冷却恢复、短/长任务、跨进程 crash 与其他业务负载，记录无服务租户数及原因。

## 9. F0-04：共享 API 配额及跨模块资源协调

现有 orderRequestGate 保护前台订单读取（后台不跳过等待的前台；前台间原 busy 语义）、应用级 coordinator 事务锁覆盖一次有界 GET，含 pacing/cooldown 持久化；orders.go 的 100ms/650ms 是本地政策。增加 Worker 不一定突破真实 API 吞吐，且可能占满连接池。保留原 gate 和限流，先做 F3A 只读调用拓扑及 mock 测量，再评估短事务 reservation 替代长事务锁。

配额维度：application 全局，endpoint/method family（搜索/详情/物流/索赔/商品等；读写单独受控且受总预算约束），owner/store 公平/in-flight，foreground/core/background service class。所有已纳入共享平台额度的调用者走统一准入，不将未知 quota 当成无限。真正平台配额 UNKNOWN；不擅自提高现有频率、搜索速度、并发和真实请求量。

候选 Permit 契约：
1. acquire 在独立短事务中按 canonical quota scopes 检查冷却、token/next_at、in-flight、class reservation，并原子预留唯一 permit/epoch/expiry；失败无网络请求，不持 DB 连接等待。
2. consume/start 需有不可复用的一次性 permit 与最新 epoch/冷却校验；跨进程 fencing，若无法确认持久预留不发送；本地 gate 保留前台语义。明确 token 表示允许发起次数，in-flight 表示同时运行，不互相替代。
3. 在 DB 事务外执行有界官方 GET；网络结果 unknown 不立即退回已消费 token。进程崩溃后 in-flight 只能在可证明请求已停止或保守超时窗口后回收；单靠 TTL 不能证明外部请求终止。不得以 lease expiry 取消平台已经收到的请求或承诺零瞬间 429。
4. 429 Retry-After 与原应用/store cooldown 单调持久化（以 greatest 防缩短），有界退避 + jitter，新的 permits 尊重 cooldown；已发出的请求不可撤销。若 cooldown 写入/结果未知，fail closed 暂停对应 domain，回查后恢复；验证多进程已预留未发送 permit、与 cooldown 并发、取消及重启。是否需要发送前最后 fencing/最短 reservation lifetime 须评审；不能声称完全无 race。
5. 返回结果后独立短事务释放 in-flight；quota 消耗不可因盲目 retry 归还。记录 per-endpoint 实际 call cost、成功/429/timeout 和 cooldown；本地 completion/s 不等于 GET/s。GET-only Worker 范围不包含退款、刊登等外部写操作；写操作现有防重、资金安全状态机绝不迁入通用通知 Worker。

资源协调覆盖订单前台/同步、售后、WB-06 批量复制、刊登、已刊登同步、财务、通知、补偿、发现等可能共享 DB/API 的业务。各自队列与状态机独立，统一预算不是合并所有队列；F3A 必须列出完整 caller/endpoint/credential/现有锁/限流器、真实配额证据状态以及兼容边界。现有调用路径未全量审计，本节是待验证接口提案。DB pool 先做 ingress/consumer/foreground/background 并发隔离实验（semaphore 与独立 pool 对照），所有实例池连接总和受数据库预算约束，保留运维和前台连接；不凭 pool=4 推断生产值，不因独立池变相超配。网络请求不能占 PG 事务/连接，除非保留现有 coordinator 兼容路径直至独立替换验收。

## 10. B0/F0 共享接口、所有权及幂等

伪接口（语义契约，非 Go 实现/DDL）：

```text
Admit(event, authorized_scope, source) -> New | Duplicate | Reject | Unknown
AdmitBatchInTx(page, checkpoint, scope_proof) -> commit with checkpoint | rollback | Unknown
Claim(policy, free_slot) -> JobLease{id,scope,child,generation,token,until}
Complete(lease, verified_projection) -> completed_latest | pending_new_generation | lease_lost | Unknown
Reschedule(lease, typed_reason) -> deferred | retry | terminal | lease_lost | Unknown
RecoverExpired(limit) -> actual transitions
Prune(limit, retention_clock) -> actual deletions
Reconcile(snapshot_or_epoch_fence) -> exact difference, no normal-path mutation
AcquirePermit(scopes, class, deadline) / FinishPermit(outcome)
```

Queue domain owns all receipt/job/capacity mutations; Worker owns orchestration, not direct accounting. Mapping domain owns authorized identities; caller-provided scope is hint until transaction verifies. Quota domain owns permits/cooldowns and compatibility with existing coordination; separate DB transactions. No raw SQL access bypasses shared contracts except audited internal implementation/approved maintenance. Scope proof must bind app/store/owner/parent/child, authorization version; SQL transaction revalidates. Replay/discovery checkpoint operations require caller-owned transaction integration; single Admit must not commit a replay page partially. Idempotent operation identity and typed error/outcome classifications explicit; unknown transport/persistence never treated as ordinary rejection. Counter updates use immutable attribution even if mapping changes, unless explicit reassign migration transfers exactly once.

## 11. 性能目标与验收（待评审数值）

硬门禁：0 wrong ACK / cross-tenant write / lost confirmed receipt within retention / wrong duplicate generation / cap exceed / counter leak / expired token commit / unknown blind retry / unauthorized cursor advance。故障实验允许 unknown response，要求持久状态可核验、原响应不改写、正确恢复。任何 quota 超发、未经授权的真实平台调用、缩短 retention 或放松 durability 均阻断。

| 指标 | 当前诊断 | 候选研究/商用门禁 |
|---|---|---|
| 接收稳态 | 30s/100s⁻¹ synthetic | L1 10/s，L2 100/s，L3 1000/s 研究；区分 offered/new/duplicate/intentional reject/overload/unknown |
| ACK P99 | 数 ms 常见，历史 400ms 尾部 | L1/L2 <=50ms，L3 <=100ms 候选；成功与拒绝分位分开，全请求预算不变 |
| 64并发 | fail-fast 8/64 | 先研究 >=95% eligible success（>=61/64）；固定可接受数据安全预算，不含人为禁用/容量耗尽） |
| Worker | 约1/s mock | 10/30/100 completions/s 分级 mock；真实平台另以证明 quota 推导 |
| 端到端 | 未完成完整验证 | 每业务类从 receipt 确认到 latest generation durable Apply，记录 P50/95/99、首条等待与最新版本等待 |
| 积压 | hot 场景约574 pending | 声明可持续负载下 backlog slope 不持续为正、突发后可恢复；排除明确 dead/blocked 后仍须统计原因 |
| 公平 | near-full 顺序耗尽 | 保障条件下 eligible owner/store 不长期无服务；定义窗口/最低份额与最大年龄 |
| 清理 | 500 rows/min 配置 | 预装 retention scale + sustained expiration；清理吞吐覆盖到期速率，不挤占核心资源 |
| 资源 | 短时隔离 pool=4 | DB CPU/IO/WAL/pool/lock/heap/index/bloat/vacuum/backup，前台请求 P95/P99 和错误率不退化 |

候选门禁数值由 B0 评审批准、后续实验定标；L3 是研究，不是交付承诺。每阶段沿用 #285 真实用例与失败证据，新增对应对照，固定硬件/版本/durability/seed、fresh fixture、重复三轮；报告全区间及中位数，不挑最好样本。区分诊断 CI PASS 与性能目标/SLA PASS。增加 30–60s、长时间稳态（建议 30–60min 起步、按资源/成本升级）、近满容量、80%热 owner、独立前台/其他业务 pool pressure、混合 topic、coalescing ratios、真实 fault injection（PG crash/restart、network COMMIT loss、lease expiry、quota crash/cooldown、迁移回滚）；在隔离环境先做，不使用生产数据。未达到研究目标如实记录，实施/发布硬门禁须明确裁决，不能靠调低负载或放宽安全门禁。

## 12. 实施 PR 划分与依赖

| 阶段 | 允许范围 | 依赖 / 退出证据 |
|---|---|---|
| B0/F0 | 本设计 PR，独立审核与决策 | PERF-A 合并后同步 main 并核对锚点；设计冻结后才实施 |
| B1A | 分域预算/账本原语与 PG17 不变量测试；默认不接线 | B0；并发额度/rollback/cascade/escrow 原型 |
| B1B | 生命周期 delta 与所有 writer 契约，兼容迁移 | B1A；逐路径 exact counts，旧版兼容或明确 fence |
| B2 | 索引清理/普通表/hash/time+registry 对照 | B1；跨日 dedupe、retention、bloat/cost |
| C1 | 移除 OFFSET 热路径 | B1；bounded query/plan、容量精确 |
| C2 | 身份规范化映射、兼容双读与迁移 | B0；alias 冲突/撤销/phantom、RLS |
| D1 | 分域事务与锁顺序 | B1/C；跨域并行、同域一致、deadlock/unknown |
| D2 | Replay/Compensation/Discovery 全路径接线 | D1；多域排序、整页 cursor 原子、恢复语义 |
| E | 接收 slots/wait/budget/快速去重 | D；无提前 ACK、等待满载/过期/取消、突发/慢 body |
| F1 | 有界 Worker pool、lease 原语、单消费者兼容，默认关闭 | F0；独立模拟/PG测试可与 B1A 并行，不接违反容量契约的 writer |
| F2 | owner/store/class 公平调度及多实例预算 | F1；冷却/热租户/前台保护 |
| F3A/B | caller topology 审计、permit/共享 quota 原语与受控迁移 | F0 可并行设计，F1/F2 契约及调用清单验证后接线 |
| F4 | 消费/积压集成验收 | B/D/F；真实 projection/generation 与 API 预算 |
| G | 综合商用/真实故障/迁移回滚验收 | 全部；单独发布审批 |

B1A 与 F1 可分别设计及隔离原语测试；不得各自改同一运行时状态机或使用两套账本。公共契约由一个设计/集成责任线维护，避免并发 PR 锁顺序冲突。未验证部分保持编译/配置默认关闭或不接线；每 PR exact HEAD CI、实际日志、独立 review、零跳过所需 PG17 用例，合并授权独立。设计 PR 不触发生产发布。Windows QA 按实际 scope 门禁，不伪造执行。

## 13. 迁移、停用与回滚

Expand → bounded backfill → compare/verify → fence old writers → activate → retire later。上线前做完整 schema/index/FK/权限/RLS/所有 writer 盘点，精确生产 revision 与资源预检单独批准；新字段/表和 backfill 不自动启用。在线回填如有并发写需具备双向准确性或写入 fence；不能简单 snapshot count 后继续旧写。旧 receiver/worker、CLI replay、compensation/discovery、maintenance、后台及 OAuth/delete/cascade writer 全部纳入 version gate。切换前停止旧写/新认领、drain 或回收 leases、校验 checkpoint 和账本；新 epoch 只允许兼容 writer，重复激活 fail closed。若需要短时 503，明确外部重投风险、保留数据、独立审批；不能承诺 provider 永远重投。迁移事务与 locks bounded，不直接 DROP 旧表/数据，不缩短保留。

回滚分两种：未切换可停用候选并保留兼容 schema；切换后若旧版不能理解新增 receipt/counter/lease/checkpoint/permit，禁止直接回旧二进制。先停新准入、保留已 ACK 数据、停止新 claim、drain/reconcile 全部状态与 quota，证明旧版兼容和受控逆迁移后才回滚，否则 forward fix。禁止恢复旧备份覆盖切换后已确认数据。正式切换/迁移/生产 Worker/订阅/API budget/OTA 均需独立授权；REL-04/WB-06E/E1 不因本设计改变。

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

### 决策记录（待负责人裁决）
采纳建议：PG17 集成式架构、逻辑生命周期分离、固定域额度+事务计数首选原型、普通表先验证、有界 worker 与公平调度、统一共享配额。待比较：终止 escrow vs terminal_blocked、稳定分域数量、子账本与计数维护方式、动态借用、Hash/time 分区、alias guard、调度策略与权重、quota permit 安全窗口、池隔离、长期 SLO。拒绝直接扩大生产槽位/池、单全局计数热点、静默丢任务、缩短去重、未验证时间分区、未验证真实平台速率、Redis/Kafka/微服务作为本期前提。

设计退出条件：两线共同审查；阻断反例修订；批准明确的容量不变量、所有 writer/锁清单和边界（实现阶段补实际路径证据）、终止策略、身份与迁移策略、实验门禁与依赖；#285 合并及基线同步。保持 DRAFT，未批准实施前不提交运行时代码。
