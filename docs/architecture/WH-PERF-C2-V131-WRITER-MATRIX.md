# WH-PERF · #289 阶段 1 联合写入与锁矩阵

[统一设计 V1.3.1](https://github.com/Fan6512/una-seller/blob/c397dc8c593b0703764fc65fedc55d6775ca8ee0/docs/architecture/WH-PERF-B0-F0-ARCHITECTURE-V1.3.1.md) · [阶段0签核及交付清单](https://github.com/Fan6512/una-seller/pull/294) · 固定源码 9b210fe4503b77f77fbce005a3e0aea240b896d5。阶段1首批，退出 HOLD。以下入口和锁为目标约束。仅测试夹具可运行，现有全局锁、业务 SQL、权限和表结构均未切换。

## 1. 店铺授权与凭证

[原分支 Go Backend 实测日志](https://github.com/Fan6512/una-seller/actions/runs/50009881847/job/154156614345) 检出七处静态写入，已对照 backend/internal/meli 源码。计数范围只含 internal 下非测试 Go SQL 字面量，不证明动态 SQL、CLI、运维及数据库侧写入完整。

| app.meli_store_connections 路径 | 现状与目标事务 | 必验反例 |
|---|---|---|
| oauth.go:320 Complete | seller_id 唯一键 upsert，含 owner、marketplaces、状态、密文及 lease 复位。预读旧映射，0→2 锁旧新全体 alias、父行、scope、凭证，重验全集，重连即推进授权世代 | 跨 owner 冲突、同值重连也须换代，旧 lease 不能回写 |
| oauth.go:419 Disconnect | 状态和凭证一起撤销，0→2 X，阻止新读，保留歧义判定所需映射 | 解绑和取页交错 |
| refresh.go:196/212 | 现有 FOR UPDATE 后可能标记 refresh_unknown。目标在修改前声明失效分支的全集与 X 锁 | 未知结果禁止盲重发 |
| refresh.go:235 | claim 短事务只写 refresh_lock/lease，scope S 后凭证 X。若须改变授权且锁不足，先回滚重取全集 | 并发轮换只允许一个有效持有者 |
| refresh.go:317 | HTTP 后新事务，owner/store、世代、lease、connected 同时匹配。仅换密文不换世代 | 影响行为权限则走全量 X |
| refresh.go:341 | 失败状态变更走全集 X，旧 lease CAS 零行即拒绝 | 旧失败不得覆盖新连接 |
| store_display_name.go:25 | 限定 owner/store 和展示列，父行按实际 UPDATE 模式预锁 | updated_at 不作授权版本 |

规范 alias 以现行 parent seller_id 与 marketplaces user_id 的文本投影为准；同店去重，跨店保留，数字 123 和字符串 "123" 同键，不自行吞前导零。site/logistic 用于最终权限校验，不能提前缩小全局候选。旧新集合不一致、畸形或未定义表示先拒绝。以不可复用世代分离 scope 与凭证，重建不得从旧值重新计数。旧触发器样例只监听部分字段，不覆盖同值重连。

候选角色分离为迁移 owner、无登录受限函数 owner、仅 EXECUTE 的新版调用角色、旧角色与脱敏诊断角色。新旧调用角色均无目标表直接 DML、继承 owner 或 BYPASSRLS 权限。版本化入口固定可信 search_path、全限定名、撤销 PUBLIC EXECUTE、校验真实调用身份与 epoch。全局解析仅允许受控函数读取跨租户最小映射，返回已获授权的唯一 scope 或统一拒绝，禁用通用查询。目标权限待真实 GRANT、继承链、RLS、触发器与旧客户端负控证明。

## 2. 同一事务的声明顺序

每次先无锁发现候选，完整声明键集合和最强模式。取锁后独立 READ COMMITTED 语句复验。0 为 writer epoch S，切换 X；1 为 operation/checkpoint；2 内依次为 alias、owner/store 父行、scope/世代、凭证；3 为 receipt/resource 不存在保护、job/incarnation；4 为业务、cooldown、proof 依赖；5a 为 app，5b 为 intent 行，5c 为配置及账本；6 只对已锁对象终检和同步提交。所有下列路径均受 0 和 6 约束。新增隐式唯一键、外键或触发器等待未声明时整笔回滚。

| Writer / 源码锚点 | 必需依赖与保护 | 退出证据 |
|---|---|---|
| Webhook postgres.go:68–294 | attempt 需独立证明则先1，再2→3→4，实际 A 变化才取5a S并前后双检意图，其他计量仍走5c | 重复事件不推进 generation，S-03 |
| Replay replay.go:91–149 | 1 页操作与 checkpoint，2 凭证来源与全页，3/4 全集，5a try-X 后新语句 pre-A+原始页长≤32，再5b/5c | 空页、重复页、重连、两 checkpoint |
| Discovery / Compensation | 1 覆盖前缀、页版本或操作，2/3/4 真实资源与冷却，未覆盖且需水位时走 X | 不跨缺口，抑制无伪收据 |
| Claim / expired / Finish / Retry / Terminal | 1 operation→2→3 job→4 依赖→5，最终核对 token/gen/世代/lease。Claim 未确认禁 GET | F-03、F-05，旧 incarnation 失效 |
| Recovery / Prune / Repair | 1 原操作及清理操作→2/3/4→原桶5c，删除前重验保留期、证明依赖、实际 DELETE RETURNING | 在途写入未排除则 UNKNOWN，有效证据禁止早删 |
| 业务投影、FK、删除与迁移 | 2 父行先于3/4 子行，跨域入口共用版本检查。删除先停用再逐项释放，目标 RESTRICT | 现存 CASCADE、旧写入及全量业务表映射未关闭 |

### F-01 至 F-05

1. 5b 锁定匹配的 ticket、epoch、owner、page 与 pending 状态，5c 完成潜在阻塞后，6 在锁内以 clock_timestamp() 严格早于 deadline 作条件更新，恰好一行才允许提交。失败整笔回滚。过期不释放 X；CAS 成功后慢提交维持锁至事务结束。仅控制行的注册/回收事务不得反取低阶锁。测试注入过期、旧 epoch、错票及重复消费。真实 5b 前、5b 到 5c、终检前、终检后慢提交、崩溃和回收竞争均需独立取证。
2. 双进程持续投递无 A 变化的重复/合并流，分别压连接、同 alias 和同 resource，另设无争用页对照。固定原预算，按页保留首次合法时间，争用失败不清零，失去业务资格另计。记录每轮连接等待、阻塞层级、X 尝试、最长合法等待、实时 P99 与拒绝。即使 X 空闲，合法页超过预登记窗口仍 FAIL。沿用 §11 两 seed 和48合法页，另列源码3连接，不以4连接代替。窗口和份额未批准前禁止判 PASS。
3. Claim 预生成唯一 operation，恢复复用原键。过期维护和 Prune 同时声明被引用的 operation。均先取 Rank1 再取 job；SKIP LOCKED 后候选漂移或新增依赖则释放整笔，禁止回取 Rank1。未知恢复先排除原 writer 再开新快照。
4. 测试采用两 int32 物理键，第一项 131000+rank，第二项有符号 ID。按实际整数对全序，重复和碰撞先归并 X>S，禁止升级。逻辑对象仍逐个复验。旧 perfC2GuardSet 字符串排序仅历史对照，禁止混用。生产编码、命名空间冲突盘点与全部 writer 共用映射待验。
5. B1B 按每个可独立耗尽的 Proof 域验证 O_recovery>0 ⇒ O_recovery+C_min≤O_limit，并扣除其他不可释放占用，保证至少一个合法任务可认领。按实际最坏分支定单位，禁止直接套用2。准入、调拨、清理、重建及持续新流量均需复核。该项阻断阶段2退出。

## 3. 补充复审的负控

- S-01 同 alias 跨 owner，一家停用。先按全局 store 去重计数，恰好一家才检查可用性和请求权限。分别用两个受限角色验证均拒绝；单租户可见一行不等于全球唯一。
- S-02 fetch 前从同一授权快照绑定来源 store、auth_revision、app、topic、offset、revision，取页后附 digest。即使空页也须在 Rank2 复验来源；同店重连必须回滚且游标不变。
- S-03 T1 失联实际回滚、T2 重投成功。以 attempt_id 独立凭据绑定事件、原 scope、epoch 和结果。只找到事件时保留 T1 UNKNOWN，不能追改 HTTP。Proof 保留与计量交阶段2，断链实测交阶段3。

## 4. 退出边界

本批 Race 入口 TestPERFC2DBRevisionFence 下 physical_protocol 和 intent_protocol。须核对精确 HEAD 的原始日志与无跳过结果。锁 ID 为注入值，未执行真实 Claim、账本、跨进程故障或迁移。尚缺动态 SQL、运维与 CLI、全部投影及隐式锁、角色实物、连接调用者预算和 S-01～03 完整负控。保留 #290 只读、#287/#292 合成冻结。禁止把本批作为阶段1退出或联合实现批准。
