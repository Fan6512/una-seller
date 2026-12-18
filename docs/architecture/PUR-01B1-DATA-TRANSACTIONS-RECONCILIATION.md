# PUR-01B1 · 采购履约数据、事务、费用对账与迁移合同 V0.5（逻辑合同冻结版）

状态：LOGICAL_CONTRACT_FROZEN / PHYSICAL_CONTRACT_HOLD / IMPLEMENTATION_HOLD。负责人批准 FINAL-R1 收尾并冻结 V1.5/B1 V0.4 的业务范围、逻辑数据与安全合同；物理列、约束、实际 writer/锁图、资源预算、fixture 与研发实施仍须分片复审批准。
当前上游为 [V1.5.1 §9](PUR-01B-PROCUREMENT-FULFILLMENT-ARCHITECTURE.md#9-财务及状态投影)。2026-12-18 修订以 5b2b5f56 独立审核为依据，§5 为现行兼容合同，§8 及后续冻结记录保留历史结论。物理实现仍 HOLD。

历史上游：[PUR-01B V1.5 冻结版](https://github.com/Fan6512/una-seller/blob/18bcc96fd3c1999e9bb576a05416c451ba3c64f7/docs/architecture/PUR-01B-PROCUREMENT-FULFILLMENT-ARCHITECTURE.md)；[V1.2 历史限定复审](PUR-01B-V1.2-FINAL-DESIGN-REVIEW.md) 保留；最终联合复审基线 25ad3e245b3af5bdda516c74cce0d33195920140，冻结记录见 PUR-01B-V1.5-FINAL-FREEZE.md。
源码基线 main 9b210fe4503b77f77fbce005a3e0aea240b896d5。本轮审查基线 V1.4/B1 V0.3 HEAD 5eb3a2df743203eca7db7af3a55a08ad2c1ea822。只解决独立履约记录、单表采购账户、现有财务兼容及两项打包费用候选；保留其余安全合同，增加库存查询、SKU匹配、订单提示和人工库存发货；不建设 WMS。物理命名/类型为候选，不分配迁移号，不执行 DDL。

## 1. 现行合同与冲突边界

| 实际证据 | 保留/新增约束 |
|---|---|
| [0002](../../backend/migrations/0002_meli_store_connections.sql)：parent seller_id 全局 UNIQUE，marketplaces JSON child mapping | 现有 store UUID 与当前 verified child scope 用于授权；稳定外部执行身份与 store UUID 分离；不依赖未合并的 alias revision |
| [0004](../../backend/migrations/0004_meli_orders.sql)：订单 PK(store_id,site_id,logistic_type,seller_id,order_id)，store FK CASCADE；[0005](../../backend/migrations/0005_meli_order_purchases.sql)：同 PK、FK CASCADE、manual/extension、numeric(14,2)、updated_at | 旧表不修改；新执行阻断账本不继承这些 CASCADE；删除/重连后仍保留防重记录；当前授权须重新验证 |
| [0011](../../backend/migrations/0011_user_service_credentials.sql)：kind 仅 ai/translation、PK owner/kind | 旧表不动；单张采购账户表存密文、凭据版本及稳定身份；复用服务端加密能力 |
| [0025](../../backend/migrations/0025_order_billing_estimates.sql)、[0026](../../backend/migrations/0026_order_profit.sql)：packing_cost_cny 可空、>=0、两位小数、<1e12；实际净额确认独立 | M0/M1 绝不修改 packing_cost_cny/利润确认/日汇率 |
| [order_purchase.go](../../backend/internal/meli/order_purchase.go) 100–135：授权 share、订单 no-key-update、updated_at CAS | 兼容入口沿用锁顺序；新事务不得逆序获得 Core 锁 |
| [orders.go](../../backend/internal/meli/orders.go) 471–475、951–962；[order_search.go](../../backend/internal/meli/order_search.go) | 列表、详情、筛选均完整 scope；不可因 N:M JOIN 复制销售行/改变分页 |
| [order_expected_profit_runtime.go](../../backend/internal/meli/order_expected_profit_runtime.go) 17–64、246–301；[order_actual_profit.go](../../backend/internal/meli/order_actual_profit.go) 18–38、154–176 | 两套 revision 保留；候选读取不改变财务字段或 Hash；人工确认重校成本及候选版本，接线若发现缺口才最小补强成本 CAS |
| [operations_sales.go](../../backend/internal/meli/operations_sales.go) 99–101 | 现有预计利润 fields/joins 同一投影；详情与汇总始终一致 |
| [order_purchase HTTP](../../backend/internal/httpapi/order_purchase.go)、[OrdersPage](../../apps/desktop/src/OrdersPage.tsx)、[orderPurchases](../../apps/desktop/src/orderPurchases.ts)、[orders.ts](../../apps/desktop/src/orders.ts) | 已定位候选兼容调用方，B1 后续逐 handler/TS/SQL 与测试枚举；不宣称全 caller 清单完成 |

migrations.go 当前最后登记0046（0037 空号不得回填）。不占用下一迁移号。现有开放 #287–#290、#293、#283、#278/#279 等基础设施/发布窗口，B1 仅新增设计文档；后续实现前核实 main/所有开放变更，尤其 OAuth writer/alias guard、任务生命周期、CI 与迁移。生产 Schema 不由 main 推断。

## 2. 逻辑物理模型候选

约定：私有 app Schema，名称前缀 procurement_（下表除已明确全名外省略）。UUID 内部键、TEXT 外部 ID（非空/限长、适配器无损规范化）、bigint revision>0、timestamptz UTC 时间；业务日期单列。金额使用无损 decimal，原始观察允许未知；只有确认单位为 CNY、范围和两位小数约束满足时才投影到 Core 现有 cost 字段。数量为正整数，未知不是0；外部单位未知不能分配。每个新业务表有 owner scope 或经受控父键继承，所有可读写业务 SQL 必须校验当前 owner+连接+完整订单 scope；不能仅凭 UUID。跨父记录采用组合 UNIQUE/FK（至少 owner,parent_id），禁止跨 owner 关联。RLS 开启、无公开角色授权、无 SECURITY DEFINER 旁路；运行时仍需 Go 授权。

| 表族（提议） | PK/唯一约束 | 字段与必要关系 |
|---|---|---|
| procurement_accounts（单表） | id UUID；已核实 (provider,canonical_tenant,external_account_id) 唯一 | owner_user_id, provider, account_name, canonical_tenant, external_account_id, base_url, encrypted_credentials, key_id, credential_revision, auth_revision, status, updated_at；未证身份不可启用；密文版本 CAS，轮换不改身份 |
| shop_binding | id；active scoped binding 唯一 | account+platform+shop external ID+site+logistic、Core parent/child/store/owner、verified evidence/version；多义阻断 |
| warehouse / service_catalog | (account_id,warehouse_external_id) / (account_id,service_kind,service_external_id,version) | 目录与服务当前版本、状态、币种/单位未知、适用仓库证据；普通/1688分开；历史服务不等于当前目录 |
| order_anchor / line_anchor | order anchor UUID；当前 Core scope 唯一绑定；line(anchor_id,line_id) | 保存 verified parent/child/site/logistic/order、pack/shipment、source revision；历史 scope 不覆盖；ElementID 可空，ItemID/VariationID 可能不唯一，缺可靠行映射则人工核对 |
| purchase_order / purchase_line | (buyer canonical account,external_order_id) 唯一；采购行按 verified source line identity | 人工未知 buyer 仅内部 ID，不能与官方单自动合并；币种、付款/退款观察、数量/版本 |
| domestic_package / package_line | package UUID；已验证 provider package ID 按账号唯一；line(package_id,line_id) | carrier+tracking 为证据非全局主键；人工运单不虚构采购行；商品数量与来源 |
| allocation | id；执行/销售行+明确来源分支的幂等边唯一 | domestic_tracking 为采购行/国内包裹；warehouse_stock 为独立 execution + 物理库存键 + 数量，保存 reserved/未反映占用及结算证据；库存不造采购行或包裹，不依赖可删除缓存/映射/店铺/账号 FK；历史防重不级联删除 |
| execution / execution_claim | execution UUID；canonical conflict key UNIQUE | 独立稳定身份、必要 owner scope/状态；不级联依赖 Core 或可删除采购账户；见 §3 |
| plan / approval | (execution_id,revision)；approval id | 目标货代、仓库、商品/数量/运单、服务报价/来源、授权快照与时限；历史不可变；当前指针 CAS |
| attempt / request_dedup | attempt UUID；(execution_id,attempt_seq) unique；(owner,action,request_id) unique | payload hash、approval、permit、lease epoch、回执、状态；安全历史随独立 execution 保存，不依赖易删除订单/凭据 |
| remote_binding / observation | (canonical account,remote_order_id) 对已证实单一归属唯一；observation UUID | 远端包裹/行、范围、时效、归因；安全所需关联不因店铺或凭据删除丢失；未核实关联不自动发 |
| warehouse_sku_mapping | id；完整销售 SKU scope + canonical HXY account 的已确认映射唯一 | 官方 item/variation 或可靠单规格身份、goodsSkuId/OuterId、规格、单位比例（P0 1:1）、可选人工单位成本、revision、确认状态；同款组仅推荐 |
| warehouse_stock_cache | (canonical HXY account,warehouseId,goodsSkuId) unique | goodsSkuOuterId、goodsSkuWarehouseId（如有）、总量/可用/锁定/在途、观察时间/版本、状态；只存最新可信观察；库存占用复用 execution allocation，见 §9 |
| order_packing_cost_candidate（单表） | (canonical HXY account,remote_order_id) unique，已证单一完整 Core 归属 | pack_amount、pack_added_amount（可空、原始精确金额）、币种/单位候选、覆盖范围、状态/原因、checked_at、last_attempt_at、revision、最小摘要；合计计算，现有成本字段仍为唯一有效值 |

上述采购账户物理表名提议为 app.procurement_accounts，费用表名提议为 app.procurement_order_packing_cost_candidate。采购账号密文、key_id 与 credential_revision 原子更新；auth_revision 独立反映授权/绑定变化，不能用 updated_at 替代。唯一登记需使用已证 canonical tenant/外部身份，不能只用 AppKey 或用户输入；未验证账号只允许隔离鉴权，禁止进入业务执行。跨 owner 重复绑定拒绝且不泄露，断开清除凭据、保留身份和必要执行记录；不建设凭据历史表。复用加密基础设施并验证 account/provider/owner 绑定与轮换，所有秘密只在服务端使用。

该表族是逻辑评审单元，并非要求一次性创建所有表。D1 目录只读可独立，不提前建设 1688/OAuth 自动化、批量 Worker、入出库/补货/调拨系统或通用事件表；库存只增必要 SKU 映射与缓存，目录可复用缓存/只读查询。后续按验收切片确定最少 DDL，字段 CHECK、FK、索引、迁移顺序逐条评审。

## 3. 稳定执行身份、scope 及删除栅栏

P0 只允许可证实唯一官方履约单元：当前已验证 parent/child/site/logistic、销售订单及官方 Shipment/成员证据、货代 package/item 关联；缺/共享/变化未确认则 HOLD。旧 scope/store_id 仅为授权绑定，不参与稳定执行主键。不能把不同 child 下同号订单机械合并。B1 候选冲突键至少包括稳定官方账户内 ORDER(parent,child,site,logistic,order_id)、SHIPMENT(parent,shipment_id) 的保守占位（Shipment 命名空间待证，跨站/child 不明时保守相交拒绝），及经证实的物理单元键；编码使用结构化列或版本化无歧义规范编码，不字符串拼接。已知别名登记进同一 execution，不删除旧 key。若不同 execution 声明相交，不自动合并或跨主显示内容，冻结新发送待核实；确证不同对象才允许独立。canonical identity 全局冲突检查必须在服务端安全边界内完成，不向其他 owner 返回对方数据。

claim、必要 attempt、请求许可和远端绑定不引用会 CASCADE 删除的 Core order/store 或可删除的采购账号；可用独立安全记录、稳定身份及不级联历史的当前 scope 关联。现有 0004/0005 及 store 删除机制不修改。断开授权暂停新任务；物理删除后旧订单/人工采购仍可能按旧关系删除，本修订不承诺恢复它们，但已提交/UNKNOWN/在途风险的最小执行记录必须保留。重新授权先核实官方 parent/child/site/logistic、订单/Shipment 和外部账号，再关联已存在 execution；无证据则 HOLD，不用新 UUID 取得第二执行权。旧 owner 不可访问时不泄露内容。密钥清除不删除安全记录；隐私清理需经批准，保留必要防重索引且不允许普通 TTL 清除。后续测试实际 store/order/账号删除及重连，不只测试软断开。

## 4. 事务、锁及状态表

统一顺序：Core 当前授权 store 行 FOR SHARE（排序 store UUID，核对 parent、唯一 child、site/logistic、connected、verified）→ 已有关联订单行 FOR NO KEY UPDATE（完整复合键排序）→ 采购账户及绑定授权行（确定性排序，核对独立 auth_revision；撤权/凭据变更与发送许可 CAS 互斥）→ 新身份/冲突 key 的持久 guard 行（先排序去重、INSERT ON CONFLICT 再锁已有行，首写竞争由唯一约束序列化）→ 商品映射行及采购/销售/国内包裹或仓库 SKU 容量（固定类别+ID 排序）→ allocation/execution/plan/approval/attempt 或费用候选行（按固定类及 ID 排序）。凡需多 scope 必须一次按全序取得，不后追加逆序锁；跨域冲突/旧 writer 清单审计后才冻结最终锁顺序。所有事务有 deadline、有限重试仅限纯本地且确定未提交的事务；commit 未知通过持久 request/permit/候选 revision 读回，不重放远端。网络读取/写入在独立阶段，不占 SQL 连接等待。

T-ALLOC：授权及所有容量锁 → 读取版本与实际占用 → 按来源分支核算 → CAS 写关系/占用/分摊 → commit。国内运单分支检验 reserved+committed 不超销售/采购（存在时）/包裹容量；库存分支检验销售行数量、最新 available 与同物理库存键全部未反映占用，遵守 §9.3 T-STOCK-RESERVE/PERMIT。库存源不要求采购行或国内包裹。draft 不占用；UNKNOWN 保留占用；未消费许可且确知未发才能安全释放；已核实成功的库存分配保留历史，额外占用只在权威反映证据成立时结算，不能与历史 committed 数量混为一谈。

T-PLAN：核对当前订单/映射/身份/冲突声明与用户确认 → 唯一 execution + claim + plan revision + approval + request_dedup 同一事务；重复相同 request_id 先重新授权再返回原记录，异 payload 冲突；不重新生成发送许可。approval 绑定全部实质字段、价格上限/期限及自动补运单来源。T-RESERVE：短事务领取 bounded lease，递增 epoch，permit 保持 unused。T-PREFLIGHT：事务外精确查询货代/官方事实，保存 observation version；分页/状态不完整、已有外部处理、共享/多义一律禁止新发。

T-PERMIT：同一事务锁当前身份/授权、相关 plan+approval+attempt，校验 lease epoch、revision、有效期、撤销、订单取消与 observation freshness；CAS unused→consumed、dispatching，保存最终字节指纹。只有原 CAS 确认提交者可以调用一次禁重试 HTTP。commit ack 丢失即便事后读到 consumed，也只回查。T-CANCEL 与 T-PERMIT 互斥：unused 可原子作废；consumed 只能标待核实并尽力取消本地 I/O，不能保证未发。T-RESULT：保存回执/错误/fencing，success→acknowledged_pending_verify，网络/不明错误→outcome_unknown；过期 Worker 仅 append 观察。T-VERIFY：有界只读回查；匹配事实与本次归因分离；远端已存在阻断新写。UNKNOWN 新许可仅满足 V1.5 F2 全部权威条件，人工重新授权不是豁免。

| 状态 | permit | 可恢复动作 |
|---|---|---|
| draft/ready/reserved | unused | 核对、取消或回收租约 |
| dispatching/acknowledged_pending_verify/outcome_unknown | consumed | 只读回查；不重发 |
| verified_submitted/external_already_submitted | 保留历史 | 禁止第二次 submit |
| rejected_confirmed | 保留历史 | 权威无副作用+收敛+完整回查+新授权才评估新 attempt |
| cancelled_before_dispatch | void | 核实从未消费、新批准后才可新 plan |

## 5. 轻量打包费用同步与成本确认

R2 实测103行（93 pack/10 pack_added）、三次 MATCH_YUAN；当前账户支持 CNY 元候选，未确认正式币种/单位及流水唯一性。当前服务目录为空，历史 B 有一项服务，不能将历史服务当现行可用。原报告 PARTIAL 保持。

**只存订单级候选，不建设账单系统。** 一张候选表保存已核实 canonical HXY account 与 remote_order_id、当前完整订单归属、pack_amount、pack_added_amount（两者可空）、币种/单位候选、日期覆盖、checked_at、last_attempt_at、sync_status、reason、revision 及最小证据摘要；金额原值精确 decimal，未核单位不标为 CNY 实际值。合计实时计算，缺项则未知（明确无收费证据才置0）；不新增合计列、费用流水镜像、逐页/逐流水表、版本化费用快照、经济事项账本、有效成本版本表或冲正引擎。报价/订单明细仅供对照，不参与重复累加。

F-READ：按 canonical account 集中有界查询日期窗、串行分页，复用有界任务/租约而非新增财务 Worker 平台；在有限内存暂存本轮记录、校验页/total、范围、账户、金额、方向与归属。超页/行/内存/时间上限、重复页、冲正不明或移页疑虑则待核；数目覆盖不等于一致性。使用 account/customer/warehouse + remote orderId 的已证单一绑定匹配，按 pack/pack_added 分类重算。不得按金额/时间/哈希伪造交易 ID 或合并两笔相同合法记录，不跨重叠窗口累加，不自动拼接跨90天窗口；P0 仅自动形成可证明一个远端货代订单对应一个销售订单且无其他相关货代订单的候选；共享、拆包、多货代订单、多义或超预算人工核实，不将单个包裹费用当完整订单成本。

F-SAVE：短事务核对当前账号授权/绑定与同步 lease/generation、候选 revision，原子覆盖同一已核范围的两个金额及摘要；旧 worker 不覆盖新数据。首次未知用 NULL；若查询失败、不完整、范围不可比较或返回空，不以空或0覆盖上次可信金额，仅更新状态、原因及最近尝试时间（金额观察时间与尝试时间分开）。已提交成本不因候选变化而变动。只保留当前一行候选和必要摘要，原始流水不落库；本地 commit 未知先回查，重复计算不是追加扣费。

F-CONFIRM：第一阶段只展示候选，两项金额、单位/币种及完整订单归属均已核实、候选状态允许确认时，经用户明确确认后才通过现有成本入口保存。不完整候选仅供查看，用户仍可独立录入自行核实的完整人工金额；禁止一键采用待核实或过期候选。请求包含 candidate revision 与现有财务/采购 revision；服务端按当前 owner/store/site/logistic/seller/order 校验授权，锁现有订单/采购及候选，核对版本与现有金额，拒绝陈旧确认。打包总额只写 meli_orders.packing_cost_cny；采购成本仍写 meli_order_purchases.cost_cny。人工已填成本（含0）保留，只有明确确认替换才改。两个 revision 按下文扩展。净额确认 Hash、日汇率与利润公式保持不变。现有非 NULL 金额无可靠来源区分时一律保护，不能把自动候选当人工值。M0/M1 不写财务字段。

自动生效另批：需核实实际币种/单位、稳定流水键或权威订单全量费用合同、完整归属、无重复和冲正语义，且具备明确自动来源及人工覆盖保护。无这些证明则保持候选+人工确认，不为自动化降低门禁。不阻断 D1 只读或经其他门禁验收的代打包。FIN-02A/02B 与 OPS 继续从原有成本字段读取，不新增独立财务投影。

最小测试：重复读取金额不增加；同额合法记录不被随意去重；两类金额精确相加（仅完整核实）；缺项/空读/错误/不同窗口/旧 worker 不清零；异账户同 ID/冲正待核；人工金额并发修改、候选变更、旧客户端写入必须拒绝陈旧确认；旧净额确认、利润与 OPS 汇总保持兼容。

### F-CONFIRM 修订与验收条件（V0.5）

**P1-1 金额投影**。候选两项原值按精确 decimal 保存，验证完整归属、CNY 单位、去重和冲正后先求和，再校验现有列与 Go 输入范围。合计可无损表示为分才允许采用。1.005 + 0.005 可写 1.01，1.005 + 0 禁止采用，转独立人工核实录入。不得逐项舍入、截断或使用浮点数。缺项无确证时保持未知。商品报价 package_fee_cny 不参与任何订单计算。

**P1-2 并发确认**。meli_orders 仅增可空 packing_cost_source，允许 manual、warehouse_confirmed 或 NULL。来源非空要求金额非空，历史 NULL 不回填。expectedProfitRevision 与 orderProfitRevision 均纳入来源和采购行存在标记、采购号、成本、cost_source、updated_at，保留原输入及实际利润汇率条件。expectedProfitEvidence 不变。

预计与实际入口均须提交候选版本、对应财务版本和采购版本（含无行标记）。所有相关写入口先锁同 scope 订单作为共同串行点，依次锁采购行和候选，在同一事务重读并核对授权、有效期、版本、金额及来源。采购新增也须先锁订单，不能依赖锁不存在的行。任一变化返回 conflict，回滚并要求刷新。确认只替换一次打包总额与来源，不改采购金额。验收覆盖无行转有行、并发改采购、候选过期和同金额换来源。实际锁图待 B1B 核验。

**P1-3 库存成本**。重建 0005 的组合约束，manual/extension 必须有 8–40 位数字采购号，仅 inventory 允许且要求 NULL 采购号，须关联已核实的库存履约。未知成本不创建零值行。GetOrderPurchase 返回带来源及可空采购号的库存成本。linked 仅匹配真实采购号，unlinked 仅匹配无采购关联且无库存履约的订单，库存履约单独筛选，成本未确认也归库存。旧人工采购入口遇非 manual 行或库存履约一律 conflict，匹配 updated_at 也不得覆盖。旧客户端无法表示时只读。验证库存有价、未知、普通采购及旧写入冲突，禁止伪造采购号。

**P1-4 历史与旧客户端**。ConfirmExpectedOrderProfit、SetExpectedProfitPackingCost、SaveOrderProfit 共用写入判定。仅明确编辑完整金额才标 manual，仅服务端验证并确认候选才标 warehouse_confirmed。历史非空值含零及旧确认 JSON 独有金额均受保护。预计利润优先读列，列空才沿用原 JSON 回退，实际利润只读列。不得相加或从 JSON 静默回填。仅确认净回款时保留原金额、来源与必要的 JSON 回退值。旧 extra_cny 或预填同额不能证明编辑意图。无法区分意图时保留原值，若请求会改变受保护成本则拒绝并提示刷新。明确替换须展示旧值与新值并再次确认。验证仅 JSON、列与 JSON 并存、旧页保存、零值与净额单改。

### 配套约束与退出条件

- P2-1　B1A 的 procurement_accounts.owner_user_id 保存 UUID，不随用户级联删除。断开清密文并保留外部身份唯一登记，禁止跨 owner 自动重绑。
- P2-2　修改 expectedProfitFields 时同步 scanArgs() 和 operations_sales.go，测试列序、NULL、零值及 OPS 与预计利润详情一致性。
- P2-3　库存两份原报告未随 498a76d 入库，独立复审仅核对摘要。12/12、8/8 保留原取证口径，不能视为本次重验。
- P2-4　consume_detail_list 的 bizRelatedId 仅供候选匹配，不能单独确认订单归属。
- P2-5　实施前核对最新 main、开放 PR 与迁移登记，不预占编号或回填历史空号。

B1A/D1 只读范围可独立推进评审。B1B DDL 前须逐项复审上述四项 P1 的物理约束、读写入口、锁图及测试方案。费用写入、库存成本接线及 D2 继续 HOLD，开放前须有对应隔离回归证据和阶段批准。本节用例均为待验证条件。

## 6. 兼容迁移及回退阶段

M0 旧表/旧 UI 与现行利润唯一有效。M1 独立新增必要私有表，旧行只读 shadow，费用只保存候选，不修改旧 API、packing_cost_cny、人工采购成本或财务 Hash。旧行缺 buyer/行/仓库则 legacy_unresolved，不自动建计划。M2 仅在新采购关系实际接线时经批准统一协调入口，保持旧新 CAS；旧格式不能表示 N:M 时读摘要、拒绝破坏性写。M3 经人工确认使用现有成本字段；M4 旧接口兼容转接，无第二写入真相。不建设独立成本投影；自动成本写入不在首批。按 scope 启用/回退，不能让旧客户端破坏复杂关系。失败关闭新能力并保留安全 claim 与当前候选、现有人工成本；不回滚到可重发状态。

所有迁移号与 embed/registry 在实现前按最终 main 分配；默认加法迁移，不改历史迁移文件或现有数据。唯一预留的受控兼容例外是 §9.4 库存成本分支：后续经独立批准的新迁移可最小调整现有 purchase_order_id 非空约束及来源条件；正常采购仍要求真实采购号，旧客户端兼容与回退须先验收。本次不批准该 DDL，不调整其他旧表约束。隔离 PG17 首次/重复迁移、已有真实结构的合成 legacy fixtures、旧客户端回归、并发写、权限、CAS、候选同步及回退演练，运行时启用前单独批准。无生产查询/迁移。本次只定位已知读写路径，后续必须完成全部实际 writer（含 OAuth/断开/清理/管理员路径）、数据权限和 #289 等冲突审计，才能冻结物理 DDL。

## 7. 资源预算、证据与测试门禁

D1 首次隔离建议读并发1/账号、写0、页<=100、费用每轮最多3页/账号、禁止无界 goroutine；仅为测试初始参数，不是生产容量。B1 后续根据现有连接池/Worker 与基线声明总预算、队列/每账号积压、数据库 acquire/tx/commit deadline、HTTP 请求 deadline 和 UNKNOWN 回查保留额度；不采用按凭据倍增的配额，不让网络等待占连接。真实写与常规 Worker 默认关闭。RLS、无公开授权、密文及最小字段日志；证据保留方案待 B1 确认：禁止原始 payload 默认保存，费用原始行仅有界内存暂存、当前候选最小留存，已提交/UNKNOWN claim 和未结清财务证据不能由普通 TTL 删除；保留期限与删除/去标识政策及容量必须先获批，不提前设置生产 TTL。

| 门禁 | 最低隔离验证 |
|---|---|
| G1 身份/权限 | 跨 owner/store/site/logistic/child、canonical 账号别名/轮换、重连、同号、共享 Shipment、旧 scope 删除后仍阻断 |
| G2 执行 | 重复 request、并发 claim、改仓/计划、permit CAS 竞争、COMMIT ack lost、暂停旧 Worker、取消/撤权、真实模拟 HTTP 调用计数 |
| G3 数量 | 共享采购/包裹、最后库存竞争、确定性锁序、首写、退款少发、UNKNOWN 占用、金额分摊尾差 |
| G4 费用 | §5 两项候选重算、重复/缺项/异常、金额单位、scope、人工覆盖/版本竞争、现有利润及 OPS 回归 |
| G5 迁移 | 旧表/旧 API 行为保持、两次迁移、重启、未知/零、回退、凭据与历史 claim 保留 |
| G6 资源 | 慢 provider/429/大队列/UNKNOWN、同时核心 webhook/订单/复制，现有门禁不降低，实际耗时/连接池/请求计数 |
| G8 库存调用 | §9/10：最终库存降至零、当前预留不重复扣减、正常刷新不要求重批、跨店最后一件、删除/重连保留未知占用、映射 writer/permit 竞争、按需出库证据及观察回退、正常采购/库存互斥、旧成本兼容 |
| G7 外部试点 | A4 待提交身份、面单、只读与写入独立权限、单笔试点另批；服务目录非空与增值写入独立门禁 |

## 8. 本次轻量修订裁决

B1 V0.4 LOGICAL_CONTRACT_FROZEN / PHYSICAL_CONTRACT_HOLD：INV-R1～R6 与 FINAL-R1 限定设计复审通过、负责人批准冻结。独立履约记录、账号单表、两项费用候选、现有成本确认、SKU 映射/最新库存观察及来源互斥保持；不增加库存账本或财务模块。下一步 B1A 先完成只读账户/授权、仓库、映射及库存缓存的必要物理字段、约束、索引、writer/锁图、预算和 fixture；D1 实现须单独批准。B1B 履约执行、预留及库存成本兼容另审，真实写入、自动入账、回调、迁移及生产启用仍 HOLD。

## 9. 库存查询、SKU 映射、订单提醒与人工调用合同

### 9.1 最小数据与身份

不建独立库存账本、入出库流水、采购补货或仓库调拨。复用 procurement_accounts、warehouse、execution/claim、plan/approval、attempt 与 allocation。仅增加仓库 SKU 映射和库存最新观察两个逻辑实体，具体 DDL 随 B1 后续列级审查。

mapping 的销售侧使用当前授权的完整店铺/站点/物流/child seller/item/variation 或经核实的单规格身份；现有订单商品缺 ElementID 或 variation 多义时只允许人工核对，禁止把 title/SKU 文本/同款组当唯一身份。货代侧以库存接口返回的 goodsSkuId 为 SKU 身份候选，按 canonical account/customer + goodsId 唯一关联父货品基础资料，核实 OuterId（请求/核验辅助，非全局唯一）、goodsClass=1 与规格。D1 不依赖货品响应 skuList；库存接口非完整 SKU 目录，缺货品记录不能推断零库存。映射有 revision、确认人/时间、失效状态；P0 仅 1:1 单位，一个销售 SKU 在同一货代账号内至多一个启用映射；跨站点/店铺可分别映射到同一物理 SKU，不复制库存。单位采购成本可选、人工确认，未填 NULL。仓库库存按 canonical account+warehouse+goodsSkuId 唯一，保留 OuterId 及最小证据，数量解析严格非负整数（缺值 NULL），区分 stock/available/locked/onWay；只依据 available 做调用候选，不把在途或锁定计入可用，也不再次减去远端已锁数量。实际 JSON 整数类型及本轮数量关系已获样本证据，兼容与未证实语义见 §11。

### 9.2 读取与 UI

D1 新增三个只读白名单：POST /customer/goods/fetch/search_goods_list，POST /customer/goods_sku_warehouse/fetch/search_goods_sku_warehouse_list，及按需 POST /customer/goods_sku_warehouse/fetch/search_goods_sku_warehouse_log_list（销售出库证据，独立验证后启用）。前两者集中同步复用账号级预算、单活租约；页/条数/内存/时间有界，部分/失败不清零；只保留最新可信数量与时间/状态。订单列表不逐单外部请求。弹窗与最终发送前精确读取目标仓/SKU，验证账号/客户/仓/SKU，外部请求不占 SQL 事务。出入库查询只针对必要订单，按已证 warehouseId、OuterId、bizCode=order_out_storage、bizNo、有界日期及分页；一般仓库范围和算术已获样本证据；订单精确过滤、归因及时序语义仍待独立验证，见 §11；不长期同步或保存流水。前台显示按仓可用量、更新时间、规格、不足/未知/待匹配；无映射不等于零库存。使用现有商品库/订单工作台/代打包弹窗，不加一级菜单。

### 9.3 同一执行身份、数量预留与远端回查

plan/approval 增 source_mode（domestic_tracking 或 warehouse_stock）、目标账号/仓、映射 revision、SKU ID/OuterId、调用数量及初始库存观察证据。用户批准的是实质货源/商品/数量等条件，正常库存刷新不修改批准内容；独立记录最后校验 observation revision 及 payload 指纹。两种模式互斥并共用同一稳定 execution/claim；P0 单商品、单仓、1:1、全量单一来源。已有实际采购/在途先人工核实；已消费 permit、UNKNOWN 或已提交不能切换来源再发；普通采购不占用库存。

T-STOCK-RESERVE：按 §4 顺序取得当前 Core 授权/订单、账号绑定、执行冲突键、映射与物理库存容量锁（canonical account+warehouse+goodsSkuId，不按店铺隔离），校验当前映射 revision、观察版本/新鲜度与 source_mode。令 q 为批准数量，U_other 为同物理键其他未被当前可信观察反映的本地占用，要求 available>=U_other+q；在同一事务写/更新本单幂等 reserved，原预留不得重复计入。首写由唯一键+持久 guard 序列化；不存在缓存时禁止新发，不意味着既有占用为零。两个订单争最后一件只能一个取得预留。库存刷新按同物理键容量锁/CAS 发布观察；请求代次需 fencing，旧回包不得覆盖更新观察。

T-PERMIT（库存分支）：事务外最后精确刷新与远端订单状态核对；若读取失败/缺字段/多义/过期则禁止发送，不能退回旧缓存当本次新鲜证据。许可事务按 §4 再取得映射及容量锁，复核当前授权、未过期 approval、映射 revision、当前有效观察 revision、真实 SKU/OuterId/仓/数量及本单有效未反映预留 q。重新读取全部其他未反映占用 U_other，要求 available>=U_other+q；不只检查预留存在，不将本单重复扣减。观察版本竞争则在有界范围重新精确读/核对；正常成功刷新、数量仍足且实质条件不变不要求用户重新点击；实质条件变更/不足停止并重新确认后才恢复。只有上述检查与原 permit CAS 同事务提交确认者可一次发送。payload 仅 items[].goodsSkuList=[{goodsSkuOuterId:string,quantity:integer}]，不传 headPackages/purchaseOrderList。

T-VERIFY/SETTLE：核实远端订单 goodsSkuList、仓库、SKU、数量及状态，提交事实和库存反映事实分开。仅在能证实特定执行的锁定/出库及其已被当前可用库存观察反映时，原子标记该占用 reflected（保留数量与执行历史），不再额外扣减。可选按需 order_out_storage 回查：必须确认 bizNo 过滤/bizRelatedId 对应的远端订单、完整页范围、账号/仓/SKU、数量方向与单位、事件完成与最新库存观察的因果顺序；空/重复/多义日志、总量变化或时间接近均不是证明。出库日志不能单独证明预占或库存已刷新。新观察回退/无法维持反映证明时保守重新计入或冻结该 SKU，禁止旧证据静默释放。不能因库存已反映解除 F2 的 UNKNOWN 执行防重。未消费许可且确知未发才可原子释放；发送中/UNKNOWN 保留占用，除非按 F2 证明无副作用或已核实提交且权威反映成立。其他 ERP/仓库并发不受本地锁控制，必须独立验证远端原子占用/不足拒绝；否则仅查询提醒或相关 SKU HOLD。

### 9.4 成本与独立验收

库存单位参考成本×已核调用数量形成候选，人工确认；现有 0005_meli_order_purchases.sql 的 purchase_order_id NOT NULL 且 8–40 位数字。最小候选为原订单级采购成本行增加明确来源区分：正常采购仍要求真实合法 purchase_order_id；仅经核实库存发货分支允许 NULL，保留原 cost_cny 和人工来源/版本保护。不得使用空字符串、假数字或伪造1688单号。旧 API/TS/查询/过滤、expected/actual revision、旧客户端读写拒绝策略及加法迁移/不可安全回退时的保护，需在 B1 列级合同中审定；若原 cost_source 与来源语义冲突另设最小来源判别，不重构财务。未验收前只显示候选/保留原人工成本或未知。pack+pack_added 继续 §5；FIN/OPS 算术和净额确认 Hash 不变，不建库存成本账本。

A4-INV/INV-R2 已 CLOSED / PASS_WITH_LIMITATIONS，原报告 PARTIAL 保留，不再开启 R3 或重复取证。§11 的真实样本合同为 D1/F 输入，精确订单出库归因、远端锁定/不足拒绝及扣减因果仍在 D2 独立试点门禁中，不因只读成功解除。D1/F 查询、人工映射和提醒可先独立验收；D2 真实库存发货另批单笔试点。无库存写入样本不阻断普通采购模式。本分支未实施迁移、业务代码、运行时接线或真实写入。

## 10. INV-R1～R6 收尾合同与最小复审门禁

- R1：许可事务复算公式与原预留自排除见 §9.3。测试初始2、预留1、最终0必须零发送；available=1、仅本单预留1可发送；两个不同订单争1仅一方取得；正常观察版本推进无需重批，实质变化/不足/读取失败必须阻断。每例核对 permit 及模拟 HTTP 写次数。
- R2：库存占用沿独立 execution/allocation 保存稳定物理库存键、批准数量、attempt/状态及必要反映证据。FK 不允许从 Core order/store、映射、库存缓存或可删除账号级联消除；映射解绑、账号断开、物理删除、缓存重建/清理、重启后重新聚合全部未决占用。去标识或清理不释放未知防重与数量；不可恢复身份则冻结物理键/账户。已消费许可历史不因撤权删除。测试实际删除路径，不仅软断开。
- R3：按需日志只读，关联与因果未证不自动释放。测试精确匹配、错误订单/仓/SKU、部分或重复页、出库晚于库存观察、日志空、观察回退、未出库但已锁定；仅权威证明可结算额外占用，UNKNOWN 不得因此解锁执行身份。若无法取得证明，保留人工核实与相关 SKU 暂停，普通采购不受影响（同执行 UNKNOWN 除外）。不新建出入库镜像。
- R4：所有 mapping writer（确认/改绑/失效/删除）、目录身份失效与 T-PERMIT 采用一致锁序及 CAS；映射旧版保持可审计或最小安全身份独立保存。最终校验 ID/OuterId 唯一对应、goodsClass、规格、单位、账号与仓。许可前改绑使旧任务零写；许可后不能保证原 HTTP 未发，依 F2 回查且不重发。测试并发改色/改 SKU/删除/重绑与发送、旧回包。
- R5：§9.4 为最小兼容候选，不批准 DDL。列级审查必须验证现有保存接口与前端校验、空采购号的订单筛选/显示/导出、expected/actual revision、人工成本 CAS、旧客户端拒绝破坏库存分支、迁移/回退与未知/显式0。先保留候选，成本兼容未验收不阻断库存只读/提醒。
- R6：B0 V1.5 §2/4/6/7/10/16 与 B1 §2/4/9 对齐：三个只读库存接口、库存单商品单仓/正常采购多商品独立、来源分配明确互斥、同一执行身份、保留未知及成本边界。无新业务能力或数据表扩张。

INV-R1～R6 已完成限定设计复审，FINAL-R1 与 V1.5 真实合同同步。A4-INV 已收口；仅收敛 B1A/B1B 必要物理合同及 writer/锁图、预算、fixture，不再扩大逻辑架构。设计冻结不等于运行验收。


## 11. PUR-01A4-INV / R2 最终证据回填（2026-12-18）

负责人批准收口现有取证阶段：**CLOSED / PASS_WITH_LIMITATIONS**；不再开展 INV-R3。详见[只读取证收口记录（固定提交）](https://github.com/Fan6512/una-seller/blob/498a76d53550528032e52a49f00a59b523368d6c/docs/reference/procurement/tms/2026-12-17/README.md#pur-01a4-inv--inv-r2--只读取证收口2026-12-18-北京时间)。原始报告 PARTIAL 保留；两轮 14/14 请求成功，0 写入。

- D1/F 读取合同输入：父货品查询不提供可识别的嵌套 SKU 目录；以库存接口实际返回的 SKU 身份为候选，按账号/客户范围内 goodsId 关联唯一父货品（12/12）；分类一致、范围一致、数量合法及数量关系通过样本检查。指定仓+SKU 单样本精确读取通过。适配器兼容 JSON 整数/字符串，无损保存外部 ID；数量严格非负整数，未知不清零。
- 库存接口不等同完整 SKU 目录，未备货 SKU 不得推定为零库存；外部 SKU 编码不声明全局唯一。分页计数完整不等于跨请求快照一致。非零预占/在途样本未取得。用户侧映射仍需独立人工确认与隔离验收。
- 90 天单仓流水 8/8 范围及算术检查通过，外部 SKU 编码可空；尚未证明指定订单出库归因、业务过滤与库存反映因果关系，不能用于自动释放占用；§9.3/§10 全部门禁保持。
- 本节只记录 A4-INV 证据及限制，取证收口本身不批准 DDL、实现、生产接线或写入试点。后续 FINAL-R1 与负责人批准使 V0.4 逻辑合同冻结（见 §8），不提升任何未验证的外部事实；实际 writer/锁图、物理约束、资源预算及 fixture 等门禁继续 HOLD。
