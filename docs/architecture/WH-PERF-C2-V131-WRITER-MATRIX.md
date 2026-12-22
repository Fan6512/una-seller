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

本批 Race 入口 TestPERFC2DBRevisionFence 下 physical_protocol、intent_protocol、global_candidates、page_revision、attempt_evidence。须核对精确 HEAD 的原始日志与无跳过结果。锁 ID 为注入值，未执行真实 Claim、账本、跨进程故障或迁移。尚缺动态 SQL、运维与 CLI、全部投影及隐式锁、角色实物、连接调用者预算和 S-01～03 完整负控。保留 #290 只读、#287/#292 合成冻结。禁止把本批作为阶段1退出或联合实现批准。

### 补充反例的证据边界

| 用例 | 隔离验证 | 仍须证明 |
|---|---|---|
| global_candidates | 回滚事务内两名非 owner 角色各自只见一条 shared。候选视图在全局判歧义，布尔输出均拒绝；同一 store 重复行仅正确租户通过 | 固定测试视图由建表者持有，仅示范可见性差异。实际受限函数、非特权身份和泄露负控另验 |
| page_revision | 使用现有测试触发器与真实店铺表，在同一事务模拟断开重连，临时游标仅新世代能推进一次 | 旧 GET 与真实跨连接重绑交错、全页锁与回滚 |
| attempt_evidence | savepoint 注入回滚和同事件重投，检查事件存在但原 attempt 未证实 | 两次真实提交、网络断链、过期证据与原 writer fence |

全部新角色、关系及临时变更均限隔离测试，回滚清理。禁止将临时 proof 表的单行结构直接用于多次重复请求的生产凭据。

## 5. 固定源码的隐式依赖证据

backend/internal/notifications 下 worker.go:198–220 在 Claim 内同时包含过期清理与候选 UPDATE；目标先拆开过期维护，独立声明 operation。finish:294–308 先锁 job 再 Apply，需提前盘点每个 LocalWriter 触及的父行、冲突键和业务版本。retry:371/394 涉及 job 和 cooldown。discovery.go:62/149/180–182/204/230/260 涉及店铺读锁、进度创建、认领与更新。compensation.go:102 复用 enqueue。activation.go 的结构检查不作为写路径。postgres.go:330–341 清理三类对象都须复核旧世代和实际删除量。

backend/migrations/0002:52 已启用连接表 RLS，仅凭此不能判断运行身份。以下按固定源码逐行提取 23 处直接外键声明（其中 21 处 CASCADE），包含复合键，可能存在后续替换。legacy_catalog 只读查询迁移后隔离库 pg_constraint，输出实际约束名、定义、校验状态并要求保留 0014 三项历史负控。文本计数不得冒充有效外键数量或生产权限。

| 迁移及行号 | app 子表 | 删除动作 |
|---|---|---|
| 0003:2 | meli_published_listings | CASCADE |
| 0003:11 | meli_listing_syncs | CASCADE |
| 0004:3 | meli_orders | CASCADE |
| 0004:38 | meli_order_syncs | CASCADE |
| 0004:67 | meli_order_skips | CASCADE |
| 0004:83 | meli_order_resets | CASCADE |
| 0012:7 | meli_cbt_c0_evidence | CASCADE |
| 0014:5 | meli_notification_inbox | CASCADE |
| 0014:28 | meli_notification_jobs | CASCADE |
| 0014:67 | meli_notification_cooldowns | CASCADE |
| 0016:21 | meli_customer_notifications | CASCADE |
| 0017:17 | meli_claim_notifications | CASCADE |
| 0017:38 | meli_item_notifications | CASCADE |
| 0019:4 | meli_order_discovery | CASCADE |
| 0021:6 | cbt_publication_inputs | 默认 |
| 0021:23 | cbt_publication_attempts | 默认 |
| 0028:13 | meli_listing_tasks | CASCADE |
| 0029:5 | meli_listing_sync_runs | CASCADE |
| 0044:20 | user_hidden_store_sites | CASCADE |
| 0045:4 | after_sales_replies | CASCADE |
| 0046:8 | meli_claim_actions | CASCADE |
| 0046:41 | meli_claim_actions | CASCADE |
| 0046:102 | meli_claim_action_seals | CASCADE |

删除控制须同时清点间接引用、用户父表、角色成员关系与表外运维入口；不可直接把所有业务级联统一替换。真实改动归后续独立迁移裁决。


## 6. 阶段1增量证据与权限负控（2026-12-18）

- 历史候选 `2e235ff7`：[常规 CI](https://github.com/Fan6512/una-seller/actions/runs/50204744321/job/154834689978) 在 WH-PERF Race 专项通过后取消，TestPERFC2DBRevisionFence 及8个子用例 PASS；迁移后目录直接外键23项（21 CASCADE），不代表已实施删除栅栏。[PG17 baseline](https://github.com/Fan6512/una-seller/actions/runs/50204744260/job/154834464990) open_r100 200 sent / 161 ACK / 37 pre_enqueue_503 / 2 persistence_unresolved；未记录逐请求最终真相，不推断回滚。完整 CI CANCELLED；历史失败保留。
- 后续候选 `70ae1a07`：[PG17 baseline](https://github.com/Fan6512/una-seller/actions/runs/50206096644) SUCCESS，不冲抵上述失败；[Go Backend](https://github.com/Fan6512/una-seller/actions/runs/50206096596/job/154838967183) FAIL，TestPERFC2UnknownFailFastAdmission 重试使用非64字符 event_key，SQLSTATE 23514。修复为既有真实事件身份哈希；补充失败路径回滚、同步提交检查，沿用 ackBudget，非阻塞测试只验证已知未提交的安全分支，不做新的性能实验。
- writer_role_fence：在隔离数据库回滚事务创建非登录候选角色、继承组、非表所有者 SECURITY DEFINER owner、FORCE RLS 和受限版本化函数；旧直接/继承/间接写先做正控，撤权后精确 42501，新角色无直接 DML，旧 epoch 零写、正确 epoch 仅一笔。实际生产角色、跨连接旧事务排空、真实旧二进制、全部 writer/FK/trigger 均未证明。候选角色与表仅 test-only，不是迁移。
- 物流投影隐式锁反例：order notification 先 upsert 一个订单，再由同运单回退路径寻找其他订单，两个事务可能各自持有不同订单后再交叉等待。阶段1要求提前声明真实订单/运单全集、实际物理键最强模式全序，取锁后重新发现及比较全集；变化则整笔回滚，不允许在持有 Rank4 后扩展前序锁集。实际 LocalWriter/手工同步/物流回退路径的双连接验证尚待交付。
- F-02/F-05 保持原责任阶段，真实持久化、连接预算、旧二进制拒写、全部 writer 及隐式锁仍 HOLD。无 R3、无性能调参、无生产接线。

## 7. P1 收口补充矩阵（固定 main b8797dc4，2026-12-19）

状态：源码增量盘点完成于下列范围；阶段1 EXIT HOLD。沿用 V1.3.1，冻结 U4.4/U4.5 性能实验，不引入新生产参数。

| 入口/实际依赖 | 固定源码证据 | 共同合同及缺口 |
|---|---|---|
| API HTTP、账户服务、媒体、Webhook、Worker、补偿 | cmd/api/main.go:248–327 共用 store.DB；collections/store.go Open 固定 MaxConns=3 | 纳入全调用者连接预算；不以实验4连接代替源码3连接；实际部署角色/连接拓扑待只读取证 |
| orderGET 协调器 | meli/order_coordination.go:107–159，Begin 后 app advisory guard，官方 GET 生命周期持有事务，独立2s清理写 cooldown 后提交 | 保留现行权威；计入长连接占用；阶段4混合负载验证，禁止提前拆除 |
| CLI migrate / missed-feeds-replay / billing probes | cmd/api/main.go:48–69 声明入口；migrate 另开 collections.Open/Apply；replay 共享真实 inbox | 迁移 owner 与运行角色分离；replay 进入同一 writer/epoch 合同；探针调用链和运维外部入口未全量验证 |
| CBT scan probe | cmd/cbt-scan-probe/main.go:56–83 独立只读池 MaxConns=2 | 属额外调用者，不计为生产主池容量；真实角色与只读强制待核验 |
| 订单/物流投影 | meli/order_notifications.go:163–173、291–309；updateKnownShipmentOrders 先锁定已有关联订单后逐个 UPDATE；order_shipment.go:233–269 FOR SHARE 父行后更新订单 | 确认现有反序风险；目标先声明全体父行、订单、运单/关联集合，按 Rank2→3→4 全序加锁并复验，发现新增依赖整笔回滚；双连接真实投影负控尚未执行 |
| 采购映射（main 新增 #295） | procurement/repository.go:196–244，beginBounded 后 meli_store_connections FOR UPDATE，再采购账户 FOR UPDATE，再映射 | 不属于新增店铺直接 DML，仍是跨域父行锁调用者；纳入 Rank2 父行优先、采购子对象依赖与共享预算。B1A 隔离库测试不等于生产接线，本 PR 不改采购源码 |
| 运维、动态SQL、数据库角色 | 仓库入口有 scripts/ops/issue57-remote-preflight.sh、deploy/una-seller、迁移目录；实际生产 DBA/外部脚本/GRANT/RLS/触发器执行身份无法由静态树排除 | 未受控调用者计入风险；不宣称完整 writer inventory；仅经授权只读目录证据和真实受限身份负控后关闭 |

隔离 attempt 账本补齐 Acquire失败、Begin不确定、已取得事务句柄的唯一终态；原 HTTP 语义不变，未确认回滚保持UNKNOWN，补充普通SQL异常负控与独立凭据行数核对。最终commit预算在timeout清除及复验之后采样。所有新增代码限_test.go。

阶段1证据分类：P1-01 最新锚点和CI需回填；P1-02 候选已提交待精确CI；P1-03 上述定向盘点及目标合同已记录，完整共同矩阵仍缺动态SQL/外部运维、角色实物、全量投影与双连接反例以及全调用者预算签核。不能将静态源码盘点标为实际安全证明。F02/F05及真实联合写路径保留V1.3.1各自责任阶段。禁止生产接入、提高流量或以合成性能实验替代这些证据。

## 8. P1-01～03 最终增量取证（2026-12-19）

固定绿灯历史 HEAD bbf97915、实际 checkout 77ef8e77（#299 已合并的 c7ae6f3d + PR HEAD），CI 50481685293 / PG17 50481685401 / Windows 50481685296；15/15 常规 job success，两个 SQL 异常负控与 U44/U45 回归通过。最新 main a054e65b 仅在已测合并基线上更新台账，本轮同步并重跑精确候选。保留 ae3f6f6f 的 SQLSTATE 42601 失败证据和更早 UNKNOWN；不扩大性能实验。

### #299 新增锁/删除/权限依赖

| 源码入口 | 实际依赖 | 共同合同 |
|---|---|---|
| meli/store_mode_checks.go claimStoreMode | parent FOR UPDATE → mode evidence UPSERT；scope/cipher/mapping/lease CAS | Rank2 父行和授权世代优先；子证据与独立 scope 绑定，不参与刊登模式权限 |
| 同文件 finishStoreMode（含无 lease 的重绑观察） | parent FOR UPDATE → evidence UPDATE；持久 lease 或旧 checked_at 条件 | 保留旧返回，不将模式证据当作授权世代；旧 lease 和重绑交错须在统一版本化 writer 中复验 |
| meli/cbt_read_lease.go claim/release | claim parent FOR UPDATE → lease UPSERT；release 单表 owner/store/lease DELETE | 单独释放不反取父行；不得持有子行锁后返回 Rank2；生产角色与旧 lease 版本化合同待联合验证 |
| meli/oauth.go Complete | 父行 UPSERT 后保存点内清理旧 mode scope | 旧 scope 清理须有删除/世代合同；同值重绑仍需不可复用授权世代 |
| migrations/0047_store_mode_evidence.sql | 两个复合 FK (store_id,owner_user_id) CASCADE，RLS enabled，PUBLIC revoke | 纳入统一删除与角色矩阵；不得以 CASCADE 作为未来账本释放权威 |

实际 CI 155765043678 已核对迁移后直接引用店铺的 FK 25 项（23 CASCADE、2 默认；旧 23/21 文本盘点不再代表最新目录）。直接店铺 DML 仍为七处；新增子表和父行锁不是直接店铺 DML。

### P1-03 取证候选及保留边界

- 在既有 Race 入口增加真实迁移表权限负控：复合 FK、RLS、PUBLIC、无策略检查，隔离 NOLOGIN 非 owner 角色直接 SELECT/UPDATE 42501，临时 grant 后 RLS 仍零行、管理员正控一行；事务回滚所有角色/授权/数据。
- 在现有 meli 测试中增加两个真实事务控制反向订单锁后调用实际 updateKnownShipmentOrders 的负控：应复现 40P01 且两事务回滚保持原快照。这是旧路径风险证据，不是生产锁序已修复；正式共同合同仍要求 Rank2→3→4 完整集合声明、物理键全序及重验。
- 扩展非测试 backend Go AST 调用点盘点到 cmd/migrations 等；分类 literal/nonliteral/other signature 和 Begin/Acquire/批量入口，仅记录源码位置，不输出 SQL 内容或凭据。非字面调用是待追踪候选，不等同已证明完整动态SQL/外部调用覆盖。
- 上述新增验证均待新精确 CI；生产实际角色继承、外部脚本/DBA、真实部署总预算与旧进程 drain 无法从 GitHub 静态源码证明。生产只读目录取证需确认目标与授权身份：pg_roles/pg_auth_members、pg_class/pg_policy/pg_trigger/pg_proc 权限和依赖目录、实际运行池与调用者清单；不得读取密文/Token/订单数据或执行 DDL/DML。未取证前阶段1 HOLD。

本轮仅 test-only 与矩阵文档，冻结 U44/U45，保持 400ms、8槽、原 CI 门禁及生产运行时不变。不得把隔离角色、受控反例或静态调用点统计宣称为生产切换已完成。
