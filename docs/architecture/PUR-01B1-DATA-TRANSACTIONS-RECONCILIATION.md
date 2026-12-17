# PUR-01B1 · 采购履约数据、事务、费用对账与迁移合同 V0.1

状态：DESIGN_FIRST_SLICE / HOLD；待 B1 独立复审，不是数据库迁移或代码实现。
上游冻结范围：[PUR-01B V1.2](https://github.com/Fan6512/una-seller/blob/860d951e7b8850847d77f0bc38151c7a1e571c61/docs/architecture/PUR-01B-PROCUREMENT-FULFILLMENT-ARCHITECTURE.md)，[B0 最终设计裁决](https://github.com/Fan6512/una-seller/blob/816287c3af5c4f1a65eb779e9d086b4c4c275a6f/docs/architecture/PUR-01B-V1.2-FINAL-DESIGN-REVIEW.md)。
源码基线 main 9b210fe4503b77f77fbce005a3e0aea240b896d5。所有物理命名为待评审提案；没有执行 DDL、真实外部请求或写入。B1 首片固定键、状态与事务约束；实际迁移编号、最终字段长度/数据留存、完整写入口审计、可运行 SQL/fixture 与资源实测留给后续审查，不冒充 B1 已验收。

## 1. 现行合同与冲突边界

| 实际证据 | 保留/新增约束 |
|---|---|
| [0002](../../backend/migrations/0002_meli_store_connections.sql)：parent seller_id 全局 UNIQUE，marketplaces JSON child mapping | 现有 store UUID 与当前 verified child scope 用于授权；稳定外部执行身份与 store UUID 分离；不依赖未合并的 alias revision |
| [0004](../../backend/migrations/0004_meli_orders.sql)：订单 PK(store_id,site_id,logistic_type,seller_id,order_id)，store FK CASCADE；[0005](../../backend/migrations/0005_meli_order_purchases.sql)：同 PK、FK CASCADE、manual/extension、numeric(14,2)、updated_at | 旧表不修改；新执行阻断账本不继承这些 CASCADE；删除/重连后仍保留防重记录；当前授权须重新验证 |
| [0011](../../backend/migrations/0011_user_service_credentials.sql)：kind 仅 ai/translation、PK owner/kind | 复用服务端加密基础设施，不扩大旧凭据表枚举或将多账号货代塞入单槽位 |
| [0025](../../backend/migrations/0025_order_billing_estimates.sql)、[0026](../../backend/migrations/0026_order_profit.sql)：packing_cost_cny 可空、>=0、两位小数、<1e12；实际净额确认独立 | M0/M1 绝不修改 packing_cost_cny/利润确认/日汇率 |
| [order_purchase.go](../../backend/internal/meli/order_purchase.go) 100–135：授权 share、订单 no-key-update、updated_at CAS | 兼容入口沿用锁顺序；新事务不得逆序获得 Core 锁 |
| [orders.go](../../backend/internal/meli/orders.go) 471–475、951–962；[order_search.go](../../backend/internal/meli/order_search.go) | 列表、详情、筛选均完整 scope；不可因 N:M JOIN 复制销售行/改变分页 |
| [order_expected_profit_runtime.go](../../backend/internal/meli/order_expected_profit_runtime.go) 17–64、246–301；[order_actual_profit.go](../../backend/internal/meli/order_actual_profit.go) 18–38、154–176 | 预计 revision 与实际 revision 不同；未来独立评审将有效成本版本加入相关并发门禁，净额证据/hash 不因采购候选变化被擦除 |
| [operations_sales.go](../../backend/internal/meli/operations_sales.go) 99–101 | 现有预计利润 fields/joins 同一投影；详情与汇总始终一致 |
| [order_purchase HTTP](../../backend/internal/httpapi/order_purchase.go)、[OrdersPage](../../apps/desktop/src/OrdersPage.tsx)、[orderPurchases](../../apps/desktop/src/orderPurchases.ts)、[orders.ts](../../apps/desktop/src/orders.ts) | 已定位候选兼容调用方，B1 后续逐 handler/TS/SQL 与测试枚举；不宣称全 caller 清单完成 |

migrations.go 当前最后登记0046（0037 空号不得回填）。不占用下一迁移号。现有开放 #287–#290、#293、#283、#278/#279 等基础设施/发布窗口，B1 仅新增设计文档；后续实现前核实 main/所有开放变更，尤其 OAuth writer/alias guard、任务生命周期、CI 与迁移。生产 Schema 不由 main 推断。

## 2. 逻辑物理模型候选

约定：私有 app Schema，名称前缀 procurement_（下表省略）。UUID 内部键、TEXT 外部 ID（非空/限长、适配器无损规范化）、bigint revision>0、timestamptz UTC 时间；业务日期单列。金额使用无损 decimal，原始观察允许未知；只有确认单位为 CNY、范围和两位小数约束满足时才投影到 Core 现有 cost 字段。数量为正整数，未知不是0；外部单位未知不能分配。每个新业务表有 owner scope 或经受控父键继承，所有可读写业务 SQL 必须校验当前 owner+连接+完整订单 scope；不能仅凭 UUID。跨父记录采用组合 UNIQUE/FK（至少 owner,parent_id），禁止跨 owner 关联。RLS 开启、无公开角色授权、无 SECURITY DEFINER 旁路；运行时仍需 Go 授权。

| 表族（提议） | PK/唯一约束 | 字段与必要关系 |
|---|---|---|
| account | id UUID；canonical provider identity 全局唯一登记，所有者绑定唯一 | provider, canonical tenant, verified account/customer 或 buyer identity, status, auth_revision；别名/不明身份 HOLD；不得从 AppKey 派生 |
| account_credential | (account_id,credential_version) | 密文/key_id/生命周期，当前指针 CAS；轮换不改 canonical account；不落日志 |
| shop_binding | id；active scoped binding 唯一 | account+platform+shop external ID+site+logistic、Core parent/child/store/owner、verified evidence/version；多义阻断 |
| warehouse / service_catalog | (account_id,warehouse_external_id) / (account_id,service_kind,service_external_id,version) | 目录与服务当前版本、状态、币种/单位未知、适用仓库证据；普通/1688分开；历史服务不等于当前目录 |
| order_anchor / line_anchor | order anchor UUID；当前 Core scope 唯一绑定；line(anchor_id,line_id) | 保存 verified parent/child/site/logistic/order、pack/shipment、source revision；历史 scope 不覆盖；ElementID 可空，ItemID/VariationID 可能不唯一，缺可靠行映射则人工核对 |
| purchase_order / purchase_line | (buyer canonical account,external_order_id) 唯一；采购行按 verified source line identity | 人工未知 buyer 仅内部 ID，不能与官方单自动合并；币种、付款/退款观察、数量/版本 |
| domestic_package / package_line | package UUID；已验证 provider package ID 按账号唯一；line(package_id,line_id) | carrier+tracking 为证据非全局主键；人工运单不虚构采购行；商品数量与来源 |
| allocation | id；唯一 current edge(销售行,采购行/手工来源,包裹行) | quantity、状态、revision、金额分摊引用；已提交历史不可删除；FK 同 owner；缺采购行允许手工来源但不得伪造成本 |
| execution / execution_claim | execution UUID；canonical conflict key UNIQUE | 见 §3；owner 与当前业务 scope 只用于访问控制，不因重绑重新建执行权；独立于 Core cascade |
| plan / approval | (execution_id,revision)；approval id | 目标货代、仓库、商品/数量/运单、服务报价/来源、授权快照与时限；历史不可变；当前指针 CAS |
| attempt / request_dedup | attempt UUID；(execution_id,attempt_seq) unique；(owner,action,request_id) unique | payload hash、approval、permit、lease epoch、回执、状态；相同请求查原结果，不再创建；非终态持久化 |
| remote_binding / observation | (canonical account,remote_order_id) 对已证实单一归属唯一；observation UUID | 远端包裹/行、范围、时效、完整性、归因；未核实关联候选不占用已确认绑定、不自动发 |
| fee_snapshot / fee_observation | snapshot UUID；(account,window,source_version,generation) unique；(snapshot_id,ordinal) PK | 窗口边界、页覆盖、数量/一致性、raw decimal/type/scope、balance、候选关联、重复 multiplicity；ordinal 非交易身份 |
| fee_candidate / effective_cost_version | (scope anchor,component,snapshot_id,revision)；effective(scope anchor,version) | pack/pack_added 独立观察及整体版本；仅 M0/M1 候选，无自动有效版本；后续确认绑定人工版本/归属/覆盖/冲正证据 |

该表族是逻辑评审单元，并非要求一次性创建所有表。D1 目录只读可独立，不提前建设 1688/OAuth 自动化、批量 Worker、库存或通用事件表。后续按验收切片确定最少 DDL，字段 CHECK、FK、索引、迁移顺序逐条评审。

## 3. 稳定执行身份、scope 及删除栅栏

P0 只允许可证实唯一官方履约单元：当前已验证 parent/child/site/logistic、销售订单及官方 Shipment/成员证据、货代 package/item 关联；缺/共享/变化未确认则 HOLD。旧 scope/store_id 仅为授权绑定，不参与稳定执行主键。不能把不同 child 下同号订单机械合并。B1 候选冲突键至少包括稳定官方账户内 ORDER(parent,child,site,logistic,order_id)、SHIPMENT(parent,shipment_id) 的保守占位（Shipment 命名空间待证，跨站/child 不明时保守相交拒绝），及经证实的物理单元键；编码使用结构化列或版本化无歧义规范编码，不字符串拼接。已知别名登记进同一 execution，不删除旧 key。若不同 execution 声明相交，不自动合并或跨主显示内容，冻结新发送待核实；确证不同对象才允许独立。canonical identity 全局冲突检查必须在服务端安全边界内完成，不向其他 owner 返回对方数据。

claim 记录不引用会 CASCADE 删除的 Core order/store；以独立安全账本保留最低必要外部身份、状态、历史 attempt 及审计。正常业务关联可通过不级联历史的锚点连接当前 Core 行；删除/解绑只使授权失效并撤销未消费许可，不能释放 UNKNOWN/已提交声明。账户删除与隐私清理必须经批准的安全与合规流程，必要的不可逆去标识冲突键仍防重，不能伪造可重新发货；密钥删除不删除安全历史。外部身份规范不明、重连映射漂移/冲突、旧 owner 不可访问时 HOLD，而非用新 UUID 绕过。

## 4. 事务、锁及状态表

统一顺序：Core 当前授权 store 行 FOR SHARE（排序 store UUID，核对 parent、唯一 child、site/logistic、connected、verified）→ 已有关联订单行 FOR NO KEY UPDATE（完整复合键排序）→ 新身份/冲突 key 的持久 guard 行（先排序去重、INSERT ON CONFLICT 再锁已有行，首写竞争由唯一约束序列化）→ 采购/销售/国内包裹容量（固定类别+ID 排序）→ allocation/execution/plan/approval/attempt 或费用投影行（按固定类及 ID 排序）。凡需多 scope 必须一次按全序取得，不后追加逆序锁；跨域冲突/旧 writer 清单审计后才冻结最终锁顺序。所有事务有 deadline、有限重试仅限纯本地且确定未提交的事务；commit 未知通过持久 request/permit/snapshot 读回，不重放远端。网络读取/写入在独立阶段，不占 SQL 连接等待。

T-ALLOC：授权及所有容量锁 → 读取版本与实际占用 → 校验新 reserved+committed 不超 sales/purchase（存在时）/package 容量 → CAS 写关系/占用/分摊 → commit。draft 不占用；reserved/committed 均占用；UNKNOWN 维持占用；只有安全未发才能 released。退款/少发使容量低于历史占用则冻结新增、差异/冲正另记，不能篡改已提交。

T-PLAN：核对当前订单/映射/身份/冲突声明与用户确认 → 唯一 execution + claim + plan revision + approval + request_dedup 同一事务；重复相同 request_id 先重新授权再返回原记录，异 payload 冲突；不重新生成发送许可。approval 绑定全部实质字段、价格上限/期限及自动补运单来源。T-RESERVE：短事务领取 bounded lease，递增 epoch，permit 保持 unused。T-PREFLIGHT：事务外精确查询货代/官方事实，保存 observation version；分页/状态不完整、已有外部处理、共享/多义一律禁止新发。

T-PERMIT：同一事务锁当前身份/授权、相关 plan+approval+attempt，校验 lease epoch、revision、有效期、撤销、订单取消与 observation freshness；CAS unused→consumed、dispatching，保存最终字节指纹。只有原 CAS 确认提交者可以调用一次禁重试 HTTP。commit ack 丢失即便事后读到 consumed，也只回查。T-CANCEL 与 T-PERMIT 互斥：unused 可原子作废；consumed 只能标待核实并尽力取消本地 I/O，不能保证未发。T-RESULT：保存回执/错误/fencing，success→acknowledged_pending_verify，网络/不明错误→outcome_unknown；过期 Worker 仅 append 观察。T-VERIFY：有界只读回查；匹配事实与本次归因分离；远端已存在阻断新写。UNKNOWN 新许可仅满足 V1.2 F2 全部权威条件，人工重新授权不是豁免。

| 状态 | permit | 可恢复动作 |
|---|---|---|
| draft/ready/reserved | unused | 核对、取消或回收租约 |
| dispatching/acknowledged_pending_verify/outcome_unknown | consumed | 只读回查；不重发 |
| verified_submitted/external_already_submitted | 保留历史 | 禁止第二次 submit |
| rejected_confirmed | 保留历史 | 权威无副作用+收敛+完整回查+新授权才评估新 attempt |
| cancelled_before_dispatch | void | 核实从未消费、新批准后才可新 plan |

## 5. 费用快照对账的精确候选合同

R2 实测103行，93 pack/10 pack_added、三次单行 MATCH_YUAN；未取得货代交易唯一 ID 或一致快照证明。两类费用仅按当前账户已观察的 CNY 元候选解析，不全局硬编码；当前目录为空、历史 B 有1服务项，不自动激活历史服务。

F-READ：以 canonical account+explicit date range+source version 为任务键，单活 lease/generation；逐页在网络阶段读，校验 page/total、范围、类型、账户，Decimal 解析并记录原值。页数据暂存，(snapshot,ordinal) 保存 multiplicity；重复页/移页/未知 scope 或单位导致不完整，不用哈希替代流水 ID。F-PUBLISH：短事务 CAS 当前 generation，将完成行数/页数/观察摘要与完整性分别记录，发布“候选”版本；103/103 仅 count coverage，不提升为一致快照。失败保留旧候选/有效值和原因。

F-GROUP：依据已确认 canonical account+customer/warehouse+remote orderId→当前 Core 完整 scope 归属，分 pack/pack_added 精确汇总。重复同步不累加；不同窗口不直接相加；同金额不同真实记录不得集合去重。窗口不全、冲正未知、未知类型或归属多义，合计只能待核。历史服务 fee/订单明细/流水是证据渠道，不同源不重复加；缺 pack_added 行不是零。候选可显示观察原币/单位、日期与风险。

F-EFFECTIVE（M2/M3 后、单独授权）：稳定流水唯一键或权威全量费用快照合同+币种/单位/完整范围/冲正/归属门禁均 PASS；在同一事务读取人工成本版本、候选版本及两组件，确保人工覆盖不被自动替换、完整范围一致、更新有效版本指针。实际费用合计 pack + pack_added；其他费用单列不计入该字段。人工确认完整总额为单一 override，不与自动候选相加。无稳定键且无法取得权威完整快照，永久保留候选+人工确认路径，不为自动入账绕过。重复/失败/空读不清零。FIN-02A/02B 不修改净额确认语义，OPS 统一读取；最终精确 revision 和兼容入口另批评审。

测试合成：pack 2、pack_added 0.50 合计2.50（仅当两项均完整核实）；重复读取仍2.50；两个完全相同合法增值记录不能随意去重；人工完整成本2优先、候选2.50仅差异；冲正未核实保持旧有效值和待核；缺增值行不推导0；页总量相同但内容漂移仍待核；两组件不能半更新；不同账号同 bizRelatedId 不关联。精确金额不可经 float；超 Core 精度/范围不静默舍入。

## 6. 兼容迁移及回退阶段

M0 旧表/旧 UI 与现行利润唯一有效。M1 独立新增私有表/索引、旧行只读 shadow，以完整 scope+旧 updated_at 版本为迁移标记；无法确定真实 buyer/行/仓库记录 legacy_unresolved，不自动建计划。新表功能禁用，不更改旧 API、packing_cost_cny、人工采购成本或财务 hash。M2 单独批准统一协调入口，锁顺序/旧新 CAS，旧 API 转接；旧格式不能表达 N:M 时读摘要、拒绝破坏性写，禁止拼接采购号。M3 对账+用户明确确认后单一有效成本投影；M4 旧接口兼容转接，无第二写入真相。逐 scope 切换，不能同时两个权威写方；失败关闭新能力，保留安全 claim、候选及历史，不 rollback 到可重发旧代码。存在新复杂关系时旧客户端不可写，禁止删表降级。

所有迁移号与 embed/registry 在实现前按最终 main 分配；只新增，不修改历史迁移、旧表约束或生产数据。隔离 PG17 首次/重复迁移、已有真实结构的合成 legacy fixtures、旧客户端回归、并发写、权限、CAS、快照恢复及回退演练，运行时启用前单独批准。无生产查询/迁移。本次只定位已知读写路径，后续必须完成全部实际 writer（含 OAuth/断开/清理/管理员路径）、数据权限和 #289 等冲突审计，才能冻结物理 DDL。

## 7. 资源预算、证据与测试门禁

D1 首次隔离建议读并发1/账号、写0、页<=100、费用每轮最多3页/账号、禁止无界 goroutine；仅为测试初始参数，不是生产容量。B1 后续根据现有连接池/Worker 与基线声明总预算、队列/每账号积压、数据库 acquire/tx/commit deadline、HTTP 请求 deadline 和 UNKNOWN 回查保留额度；不采用按凭据倍增的配额，不让网络等待占连接。真实写与常规 Worker 默认关闭。RLS、无公开授权、密文及最小字段日志；证据保留方案待 B1 确认：禁止原始 payload 默认保存，候选暂存有界清理，已提交/UNKNOWN claim 和未结清财务证据不能由普通 TTL 删除；保留期限与删除/去标识政策及容量必须先获批，不提前设置生产 TTL。

| 门禁 | 最低隔离验证 |
|---|---|
| G1 身份/权限 | 跨 owner/store/site/logistic/child、canonical 账号别名/轮换、重连、同号、共享 Shipment、旧 scope 删除后仍阻断 |
| G2 执行 | 重复 request、并发 claim、改仓/计划、permit CAS 竞争、COMMIT ack lost、暂停旧 Worker、取消/撤权、真实模拟 HTTP 调用计数 |
| G3 数量 | 共享采购/包裹、最后库存竞争、确定性锁序、首写、退款少发、UNKNOWN 占用、金额分摊尾差 |
| G4 费用 | §5 快照全矩阵、不同 scope、金额单位、人工覆盖、缺失/冲正、原子版本、详情/OPS 一致 |
| G5 迁移 | 旧表/旧 API 行为保持、两次迁移、重启、未知/零、回退、凭据与历史 claim 保留 |
| G6 资源 | 慢 provider/429/大队列/UNKNOWN、同时核心 webhook/订单/复制，现有门禁不降低，实际耗时/连接池/请求计数 |
| G7 外部试点 | A4 待提交身份、面单、只读与写入独立权限、单笔试点另批；服务目录非空与增值写入独立门禁 |

## 8. 首片退出裁决

B1 DESIGN_FIRST_SLICE / HOLD：已提交候选实体、复合键/归属、稳定执行声明、事务及费用快照、M0–M4 兼容合同；尚未冻结精确物理列级 DDL、最终锁图/全部 writer、留存参数、资源预算及验收 fixture。当前不批准实现、实际迁移、真实代打包、自动入账、回调或生产启用。下一轮 B1 复审优先验证：级联删除保留、global identity 锁键与 Core alias、无真实采购号的 P0、旧财务 revision/CAS、费用快照一致性边界、迁移与开放 PR 冲突。随后按实际主线收敛精确 DDL/测试设计，再批准 D1 只读适配器研发。A4 自然样本仍独立补证，不重复 SVC/R2。
