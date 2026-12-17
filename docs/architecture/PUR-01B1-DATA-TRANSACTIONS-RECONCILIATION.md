# PUR-01B1 · 采购履约数据、事务、费用对账与迁移合同 V0.3（轻量化及仓库库存调用）

状态：DESIGN / HOLD；按负责人批准的轻量及库存调用范围修订，待 B0 V1.4/B1 V0.3 增量复审，不是 DDL 或代码实现。
上游：[PUR-01B V1.4](https://github.com/Fan6512/una-seller/blob/ba21715f576b264711188e99056c2cfe48fa1b98/docs/architecture/PUR-01B-PROCUREMENT-FULFILLMENT-ARCHITECTURE.md)；[V1.2 历史限定复审](PUR-01B-V1.2-FINAL-DESIGN-REVIEW.md) 不代替本次增量复审。
源码基线 main 9b210fe4503b77f77fbce005a3e0aea240b896d5。原 V0.1 HEAD 82533fba4564b11ec1499bcffe6d979459459321。只解决独立履约记录、单表采购账户、现有财务兼容及两项打包费用候选；保留其余安全合同，增加库存查询、SKU匹配、订单提示和人工库存发货；不建设 WMS。物理命名/类型为候选，不分配迁移号，不执行 DDL。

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
| allocation | id；唯一 current edge(销售行,采购行/手工来源,包裹行) | quantity、状态、revision、金额分摊引用；已提交历史不可删除；FK 同 owner；缺采购行允许手工来源但不得伪造成本 |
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

统一顺序：Core 当前授权 store 行 FOR SHARE（排序 store UUID，核对 parent、唯一 child、site/logistic、connected、verified）→ 已有关联订单行 FOR NO KEY UPDATE（完整复合键排序）→ 采购账户及绑定授权行（确定性排序，核对独立 auth_revision；撤权/凭据变更与发送许可 CAS 互斥）→ 新身份/冲突 key 的持久 guard 行（先排序去重、INSERT ON CONFLICT 再锁已有行，首写竞争由唯一约束序列化）→ 采购/销售/国内包裹或仓库 SKU 容量（固定类别+ID 排序）→ allocation/execution/plan/approval/attempt 或费用候选行（按固定类及 ID 排序）。凡需多 scope 必须一次按全序取得，不后追加逆序锁；跨域冲突/旧 writer 清单审计后才冻结最终锁顺序。所有事务有 deadline、有限重试仅限纯本地且确定未提交的事务；commit 未知通过持久 request/permit/候选 revision 读回，不重放远端。网络读取/写入在独立阶段，不占 SQL 连接等待。

T-ALLOC：授权及所有容量锁 → 读取版本与实际占用 → 校验新 reserved+committed 不超 sales/purchase（存在时）/package 容量 → CAS 写关系/占用/分摊 → commit。draft 不占用；reserved/committed 均占用；UNKNOWN 维持占用；只有安全未发才能 released。退款/少发使容量低于历史占用则冻结新增、差异/冲正另记，不能篡改已提交。

T-PLAN：核对当前订单/映射/身份/冲突声明与用户确认 → 唯一 execution + claim + plan revision + approval + request_dedup 同一事务；重复相同 request_id 先重新授权再返回原记录，异 payload 冲突；不重新生成发送许可。approval 绑定全部实质字段、价格上限/期限及自动补运单来源。T-RESERVE：短事务领取 bounded lease，递增 epoch，permit 保持 unused。T-PREFLIGHT：事务外精确查询货代/官方事实，保存 observation version；分页/状态不完整、已有外部处理、共享/多义一律禁止新发。

T-PERMIT：同一事务锁当前身份/授权、相关 plan+approval+attempt，校验 lease epoch、revision、有效期、撤销、订单取消与 observation freshness；CAS unused→consumed、dispatching，保存最终字节指纹。只有原 CAS 确认提交者可以调用一次禁重试 HTTP。commit ack 丢失即便事后读到 consumed，也只回查。T-CANCEL 与 T-PERMIT 互斥：unused 可原子作废；consumed 只能标待核实并尽力取消本地 I/O，不能保证未发。T-RESULT：保存回执/错误/fencing，success→acknowledged_pending_verify，网络/不明错误→outcome_unknown；过期 Worker 仅 append 观察。T-VERIFY：有界只读回查；匹配事实与本次归因分离；远端已存在阻断新写。UNKNOWN 新许可仅满足 V1.4 F2 全部权威条件，人工重新授权不是豁免。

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

F-CONFIRM：第一阶段只展示候选，两项金额、单位/币种及完整订单归属均已核实、候选状态允许确认时，经用户明确确认后才通过现有成本入口保存。不完整候选仅供查看，用户仍可独立录入自行核实的完整人工金额；禁止一键采用待核实或过期候选。请求包含 candidate revision 与现有财务/采购 revision；服务端按当前 owner/store/site/logistic/seller/order 校验授权，锁现有订单/采购及候选，核对版本与现有金额，拒绝陈旧确认。打包总额只写 meli_orders.packing_cost_cny；采购成本仍写 meli_order_purchases.cost_cny。人工已填成本（含0）保留，只有明确确认替换才改。旧预计/实际利润各自 revision 及净额确认 Hash、日汇率、计算公式不动；接线时若现有 expected revision 未覆盖采购变化等实际竞争，做最小成本 CAS 补强，不能只凭前端版本。现有非 NULL 金额无可靠来源区分时一律保护，不能把自动候选当人工值。M0/M1 不写财务字段。

自动生效另批：需核实实际币种/单位、稳定流水键或权威订单全量费用合同、完整归属、无重复和冲正语义，且具备明确自动来源及人工覆盖保护。无这些证明则保持候选+人工确认，不为自动化降低门禁。不阻断 D1 只读或经其他门禁验收的代打包。FIN-02A/02B 与 OPS 继续从原有成本字段读取，不新增独立财务投影。

最小测试：重复读取金额不增加；同额合法记录不被随意去重；两类金额精确相加（仅完整核实）；缺项/空读/错误/不同窗口/旧 worker 不清零；异账户同 ID/冲正待核；人工金额并发修改、候选变更、旧客户端写入必须拒绝陈旧确认；旧净额确认、利润与 OPS 汇总保持兼容。

## 6. 兼容迁移及回退阶段

M0 旧表/旧 UI 与现行利润唯一有效。M1 独立新增必要私有表，旧行只读 shadow，费用只保存候选，不修改旧 API、packing_cost_cny、人工采购成本或财务 Hash。旧行缺 buyer/行/仓库则 legacy_unresolved，不自动建计划。M2 仅在新采购关系实际接线时经批准统一协调入口，保持旧新 CAS；旧格式不能表示 N:M 时读摘要、拒绝破坏性写。M3 经人工确认使用现有成本字段；M4 旧接口兼容转接，无第二写入真相。不建设独立成本投影；自动成本写入不在首批。按 scope 启用/回退，不能让旧客户端破坏复杂关系。失败关闭新能力并保留安全 claim 与当前候选、现有人工成本；不回滚到可重发状态。

所有迁移号与 embed/registry 在实现前按最终 main 分配；只新增，不修改历史迁移、旧表约束或生产数据。隔离 PG17 首次/重复迁移、已有真实结构的合成 legacy fixtures、旧客户端回归、并发写、权限、CAS、候选同步及回退演练，运行时启用前单独批准。无生产查询/迁移。本次只定位已知读写路径，后续必须完成全部实际 writer（含 OAuth/断开/清理/管理员路径）、数据权限和 #289 等冲突审计，才能冻结物理 DDL。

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
| G8 库存调用 | §9 映射与权限、库存读/陈旧/不足、跨店最后一件争用、预留与远端锁定证据、正常采购/库存互斥、UNKNOWN 与切换来源、旧财务兼容 |
| G7 外部试点 | A4 待提交身份、面单、只读与写入独立权限、单笔试点另批；服务目录非空与增值写入独立门禁 |

## 8. 本次轻量修订裁决

B1 V0.3 DESIGN/HOLD：三项修补、财务收缩及库存调用已落实到设计，待增量复审。旧级联与 AI/翻译凭据表、利润字段/Hash 维持原样；独立执行安全记录、采购账号单表、两项费用候选与现有成本确认是本版目标。仍需完成列级 DDL、最终锁图/全部 writer、加密及留存参数、资源预算与验收 fixture。未批准业务实现、实际迁移、代打包、自动入账、回调或生产启用；A4 自然样本独立补证，不重复 SVC/R2。

## 9. 库存查询、SKU 映射、订单提醒与人工调用合同

### 9.1 最小数据与身份

不建独立库存账本、入出库流水、采购补货或仓库调拨。复用 procurement_accounts、warehouse、execution/claim、plan/approval、attempt 与 allocation。仅增加仓库 SKU 映射和库存最新观察两个逻辑实体，具体 DDL 随 B1 后续列级审查。

mapping 的销售侧使用当前授权的完整店铺/站点/物流/child seller/item/variation 或经核实的单规格身份；现有订单商品缺 ElementID 或 variation 多义时只允许人工核对，禁止把 title/SKU 文本/同款组当唯一身份。货代侧同时核实 canonical account、goodsSkuId、goodsSkuOuterId、goodsClass=1 与规格。映射有 revision、确认人/时间、失效状态；P0 仅 1:1 单位，一个销售 SKU 在同一货代账号内至多一个启用映射；跨站点/店铺可分别映射到同一物理 SKU，不复制库存。单位采购成本可选、人工确认，未填 NULL。仓库库存按 canonical account+warehouse+goodsSkuId 唯一，保留 OuterId 及最小证据，数量解析严格非负整数（缺值 NULL），区分 stock/available/locked/onWay；只依据 available 做调用候选，不把在途或锁定计入可用，也不再次减去远端已锁数量。实际数量类型与字段含义待 A4-INV。

### 9.2 读取与 UI

D1 新增两个只读白名单 POST /customer/goods/fetch/search_goods_list 和 /customer/goods_sku_warehouse/fetch/search_goods_sku_warehouse_list；文档支持货品 SKU 过滤/批量货品列表、仓库及 SKU 库存过滤，分页与实际类型需要取证。集中同步使用既有账号级预算、单活租约；页/条数/内存/时间有界，部分或失败不清零，已删除/失效商品以明确证据标记。只保留最新可信数量、观察时间、同步状态/最近尝试时间，过期标陈旧；订单列表无逐单外部请求。打开提交弹窗与确认前精确读目标仓/SKU，核验 account/customer/warehouse/sku 归属，不在 SQL 事务内请求。前台显示按仓可用数量、更新时间、规格与不足/未知；无映射提示待匹配而非零库存。映射确认、库存提醒和选择在现有商品库/订单工作台/代打包弹窗内，不加一级菜单。

### 9.3 同一执行身份、数量预留与远端回查

plan/approval 增 source_mode（domestic_tracking 或 warehouse_stock）、warehouse、映射 revision、SKU ID/OuterId、调用数量及库存观察版本；两种模式互斥且共用同一稳定 execution 与 claim，不能由 source_mode 改变执行身份。P0 全量单一来源、整单单商品，混合来源/部分调用/跨仓拆分 HOLD。已有实际采购或在途记录需人工核实后才能改源；已消费 permit、UNKNOWN 或已提交不能切换源发第二次。普通采购不占用仓库库存。

T-STOCK-RESERVE：在 §4 既有锁序下取得当前 Core 授权/订单、货代账号及映射/仓库 SKU 的容量锁（共享物理库存键为 canonical account+warehouse+goodsSkuId，不能按 store 分开），验证 source_mode、mapping revision、已核实 observation revision 及新鲜度，在同一事务按 availableStockNum 减尚未证明被该观察反映的本地占用核算，数量充足才写 allocation/reserved；两个订单抢最后一件只能一个取得本地预留。复用 allocation 的独立来源分支，库存分配不造采购行或国内包裹；P0 全部数量匹配销售行。库存刷新由相同容量锁/CAS 保护，不能用陈旧回包覆盖新版本。若预留或数量变化，重新确认；无库存证明不发。

T-PERMIT：事务外最后精确刷新与远端订单身份/状态核对，许可事务复核当前授权、映射/观察版本、数量预留及当前审批，再消费唯一 permit；原 CAS 确认者才发送一次。使用既有 submit API 的 items[].goodsSkuList=[{goodsSkuOuterId:string,quantity:integer}]，不发送 headPackages/purchaseOrderList；不直接调用出库操作。T-VERIFY：回查货代订单 goodsSkuList、仓库、商品、数量及状态；库存锁定/扣减的因果归属需要权威证据，不能仅以 available 变化推断某次执行成功。

本地预留不是远端锁定。未消费 permit 且确认无副作用可释放；发送中/UNKNOWN 不释放；已核实成功后，仅在有证据其占用已被当前远端库存观察反映时解除本地额外扣减，历史执行/数量关联仍保留。无法证明时保守冻结该 SKU 新调用并人工回查；不以租约到期、刷新次数或 TTL 自动释放。远端其他 ERP/仓库写入无法用本地锁排除；库存模式真实试点必须确认货代原子占用/不足拒绝及回查能力，否则仅提供查询/提醒。库存不足提示用户可正常采购，但仅在未发送且无在途风险时切换；不自动发货/补购。所有网络阶段不占数据库事务。

### 9.4 成本与独立验收

库存单位参考成本×已核调用数量产生候选，人工确认，不使用库存会计、批次 FIFO 或自动成本结转。旧 meli_order_purchases.purchase_order_id 必填并有数字校验，库存模式无真实采购号不能伪造；首版显示候选、保留现有人工成本或未知，后续单独评审最小合法成本入口。pack+pack_added 继续 §5 轻量方案，不修改 FIN/OPS 算法。

A4-INV 先只读取证实际目录、账号、仓库、SKU、数量、精确过滤和分页；空样本为 PARTIAL/NOT RUN，不人为创建货品或库存。D1/F 查询/映射/提醒先独立验收；D2 库存 mock/PG17 与普通采购分开验收且共用防重测试。最低用例：无/错颜色/尺寸/单位映射、跨账号同 SKU、跨店共享库存、在途与预占不可用、陈旧/空/失败不当0、两个订单争最后一件、旧 Worker 刷新、取消/切换来源、UNKNOWN 保留、已反映远端占用不重复扣减、外部 ERP 并发及库存不足拒绝、实际采购成本不默认为0。真实库存发货另批单笔试点，验证面单、货代锁定/扣减及订单回查；无库存或未通过不阻断普通采购模式。当前无实现、迁移、真实读取/写入或启用。
