# PUR-01B · 采购履约联合架构设计 V1.5.1（业务架构冻结版）

修订日期：2026-12-18  
状态：B0 FROZEN_FOR_B1_DESIGN / IMPLEMENTATION_HOLD；负责人批准完成 FINAL-R1 后冻结 V1.5/B1 V0.4 业务架构。最终联合复审基线 25ad3e245b3af5bdda516c74cce0d33195920140；库存取证归档 498a76d53550528032e52a49f00a59b523368d6c。冻结只限业务范围、逻辑模型及安全合同，B1 列级 DDL、writer/锁图、预算与 fixture 仍待分片批准；不批准实现、真实写入或生产接线。
基线：main `9b210fe4503b77f77fbce005a3e0aea240b896d5`。  
范围：ORD-02/05/06、FIN-02A 成本事实、ARCH-OPT-07；不是实现、迁移、上线或外部写入授权。现有 WB-06、WH-PERF 与发布门禁不受本设计改变。

当前合同见 §9 与 [B1 V0.5 §5](PUR-01B1-DATA-TRANSACTIONS-RECONCILIATION.md#5-轻量打包费用同步与成本确认)。V1.5 冻结记录保留为历史基线。本次仅修订兼容规则，未解除实施门禁。

## 1. 证据与裁决

- [A2 公开脱敏报告](https://github.com/Fan6512/una-seller/blob/8dc2e8d833c8971d38c9f07495c946b8c57b984d/docs/reference/procurement/tms/2026-12-17/PUR-01A2-HXY-REPORT.public.json)：11/11 HTTP 200、业务 success，9 PASS/2 PARTIAL（无样本）。整体 PARTIAL。
- [A3 公开脱敏报告](https://github.com/Fan6512/una-seller/blob/0fb0864b6cb3ebfc83593e63080a5471bce09257/docs/reference/procurement/tms/2026-12-17/PUR-01A3-HXY-REPORT.public.json)：10/10 HTTP 200、业务 success；指定 BR 订单 B 在 wait_process 精确命中一条，用户确认来自妙手，店铺与国内运单本地比对 MATCH，采购号 NO_VALUE，Shipment 未提供，isAlibbServiceOrder=0，面单字段未返回；费用流水9条，关联0。待提交样本未提供。整体 PARTIAL。
- [原合同归档](https://github.com/Fan6512/una-seller/tree/29f3a5459ca04479a36b6a9bae49223015e5f707/docs/reference/procurement/tms/2026-12-17)；原始报告留在私有环境，公开副本剔除租户域名、精确时间、请求追踪 ID；不得提交凭据、买家信息、真实订单号、面单 URL 或原始响应。
- A2 待提交4行有前置 ID 和 trackingNo 字段，但未进行精确身份/运单层级比对；A3 六个 tab 实测外层均 data.orderList，空列表不等于错误。
- [A4-SVC 公开脱敏报告](https://github.com/Fan6512/una-seller/blob/dba7b44cf111c1506696e7f5a657b6b1abe60cc6/docs/reference/procurement/tms/2026-12-17/PUR-01A4-SVC-HXY-REPORT.public.json)：4/4 成功，目录两类空列表；9条 pack，指定历史订单候选匹配1条，均为整数，币种与独立流水 ID 未见。PARTIAL。
- [A4-SVC-R2 公开脱敏报告](https://github.com/Fan6512/una-seller/blob/b471ac42145423aa16d708ef3476cb07775e2f8e/docs/reference/procurement/tms/2026-12-17/PUR-01A4-SVC-R2-HXY-REPORT.public.json)：6/6 成功，两笔历史订单与店铺精确匹配；103行（93 pack、10 pack_added），三个单行金额对照 MATCH_YUAN，所有扣费余额算术相符；历史 B 有一项服务，当前目录仍空。行数覆盖完整不等于一致快照；费用归属/单位/交易唯一性最终标记仍 false。PARTIAL。
- [A4-INV/INV-R2 取证收口记录](https://github.com/Fan6512/una-seller/blob/498a76d53550528032e52a49f00a59b523368d6c/docs/reference/procurement/tms/2026-12-17/README.md)：CLOSED / PASS_WITH_LIMITATIONS；两轮14/14 真实读取成功，0写入；父货品关联、分类、范围及数量关系12/12，仓+SKU精确查询单样本通过，90天单仓流水8/8范围与算术通过（2条OuterId为空）。原始两报告 PARTIAL 保留，不再开展 INV-R3。实际货品响应未见可识别嵌套 SKU 目录，库存接口为仓库 SKU 身份候选来源，非完整货品 SKU 目录；未备货/缺失不得推零。具体限制见 §16.1 与 B1 §11。
- 六轮累计45次真实只读请求成功（既往31次+库存14次），不构成写入验收、1688权限、妙手原始请求、物流事件语义或跨租户合同。A3 单样本支持优先国内运单模式，不证明所有订单都只传运单。
- [现有 1688 路线](1688-PURCHASE-INTEGRATION.md)、[Module V2](MODULE-ARCHITECTURE-V2.md)、[ARCH-OPT-01](../audit/ARCH-OPT-01-DATA-OWNERSHIP-AND-DEPENDENCY-AUDIT.md)、[FIN-02A](FIN-02A-EXPECTED-PROFIT.md)、[FEATURE-STATUS](../product/FEATURE-STATUS.md)、[现有实现](../../backend/internal/meli/order_purchase.go)。现行台账仍为 ORD-02 已合并待验收、ORD-05/06 暂缓；本设计不提前改台账状态。

## 2. 业务目标与范围

卖家在1688人工下单和付款；允许单笔采购、多笔采购、合并采购和供应商分批发货。UNA Seller 从现有订单工作台提供“提交代打包”：选择已授权仓库、输入采购订单号或国内运单；持久化计划；有权取得物流后按经确认的规则自动提交，持续查询货代状态，显示与官方 Shipment 独立的履约事实。

P0 可用闭环：单一销售订单/商品、唯一已授权目标仓库、已同步货代订单；人工选择正常采购（国内快递公司及运单）或已匹配且可用量充足的仓库库存，确认后提交并回查。两种发货方式独立验收，库存读取/提醒亦可先独立启用，见 §16。无需1688授权即可研发隔离实现；生产写入必须单独批准。库存模式 P0 仅整单单商品、1:1 单位、单仓；正常采购的多商品同一包裹仅在商品映射及完整性可证并独立验收后支持，不能据此扩大库存模式。合单、拆单、共享国内包裹模型先覆盖，自动写入默认关闭至专项验收。后续 P1 1688买家查询/成本/分批物流，P2 自动跟踪/回调/费用对账。暂不建设采购一级菜单、采购付款、供应商自动下单、自动确认收货、自动备货/补货、库存调拨、入出库管理、自动创建货品、自动选择库存发货、手工单自动创建、通用集成平台或新微服务；ORD-07 仍暂停。

## 3. 逻辑模块与数据所有权

保留单 Go 后端、PG17、Tauri/React/MV3。采购履约扩展拥有采购单/采购行、国内包裹、分配、货代账户与仓库目录、仓库 SKU 映射及库存读取缓存、履约关联、执行任务及自身证据；Core 仍拥有授权、官方订单/Pack/Shipment、人工成本和财务确认。由装配层/用例协调，Provider DTO 不进入 Core 或 TS。可在后续评审确定最小 Go 包位置（候选 internal/procurement）；不机械移动 meli 既有代码。

- Core -> 窄读取/投影：完整订单 scope、授权版本、商品行、官方物流 ID/状态、已确认成本。
- Procurement -> Core：仅通过明确的成本/履约证据契约提供来源、时间、完整性；禁止直接写官方订单状态、财务确认或利润。
- HXY Adapter：签名、只读目录/订单、经门禁的提交/更新、状态及账单查询；业务层不直接依赖厂商 DTO。
- 1688 Adapter：独立买家授权、采购订单/物流只读；未授权时仅人工录入。不存在隐式账号切换、Cookie/密码采集、模拟浏览器购买。
- UI：现有订单工作台，服务端授权与业务验证，不在桌面端保存 AppSecret 或直接调用供应商 API。
- 既有后台任务机制复用生命周期、租约、调度原则，不将采购任务混入 WB-06 或 ML webhook 队列，也不引入 Redis、独立服务或通用状态机。

## 4. 身份与数据模型（逻辑提案，非 DDL）

所有核心订单关联使用 owner + store + site + logistic_type + seller + order_id；owner/seller 由服务器现有验证路径解析，不相信客户端传入。外部账号作用域：owner + provider + integration_account_id + verified external customer/account + tenant origin。1688 buyer account 与 HXY customer 和 ML shop 各自独立。任何裸订单号、运单号、SKU、金额均不能作为跨作用域主键。

| 候选逻辑实体 | 主身份/关联 | 责任与约束 |
|---|---|---|
| procurement_accounts | id；经核实 provider + tenant + external account 唯一登记 | owner、显示名、正式 origin、加密凭据与 key_id、credential_revision、auth_revision、连接状态；单表多账号，见 F7 |
| integration_shop_binding | account + platform + platformShopId + site + Core store/seller/logistic | 真实身份核实、授权版本；多义或未验证禁止执行 |
| warehouse_directory | account + warehouseId | 地址/联系人快照、观察时间、可用状态；旧人工地址不是仓库 ID |
| purchase_order / purchase_line | owner + buyer_account + provider purchase ID / line ID | 原始实际金额/币种/退款及证据；人工采购可独立存在，未知不编造 |
| domestic_package / package_line | buyer account + provider package ID，或内部 ID + carrier/tracking evidence | 多采购行与多个国内包裹；运单可重复或共享，不作全局唯一键 |
| order_purchase_allocation | scoped ML order/item + purchase line | N:M；quantity、分摊金额/币种、分摊规则版本及确认；完整性未知保留待分配 |
| fulfillment_plan / fulfillment_item | scoped official order/pack/shipment + HXY account + logical package + revision | 计划、货源模式、目标仓库、提交前平台订单/包裹/商品 ID、国内或库存来源；执行权独立于计划版本、货代、仓库及凭据，见 §13 F1 |
| fulfillment_source_allocation | execution + plan item + 经核实来源（国内包裹/采购行或仓库 SKU） | 数量分配、交接/库存预留；库存分支不造采购行或国内包裹，持久化物理库存键、数量及占用状态；安全记录不随映射/缓存/店铺/凭据删除，见 §16 |
| fulfillment_remote_binding | execution + canonical account + remote order/orderItem ID | 提交后身份及证据；已提交/UNKNOWN 所需绑定独立保存，不随 Core 订单/店铺级联删除 |
| fulfillment_execution / claim / attempt | 稳定外部履约身份 + 唯一冲突声明；attempt ID | 独立持久化最小发送许可、请求指纹、状态、远端关联与回查证据；不继承 Core/账户级联删除，不保存密钥 |
| warehouse_sku_mapping / warehouse_stock_cache | 经核实销售 SKU scope → canonical HXY account + goodsSkuId/OuterId；库存按 account+warehouse+SKU | 人工确认映射、规格及单位比例、可用/总量/预占/在途和观察时间；仓库库存权威仍在 HXY，复用 execution 分配/预留，见 §16 |
| order_packing_cost_candidate | canonical HXY account + 已核实 remote orderId | 基础/增值候选金额、覆盖范围、同步状态、revision、观察时间与最小摘要；合计计算，不建流水镜像或独立财务账本 |

物理表/列/索引名称和迁移序号留给 B1：先盘点最新迁移及 SQL；禁止现在抢占迁移编号。所有外部 ID 以 TEXT/Go string/TS string 传递，JSON number 以 UseNumber 或等价无损解析，拒绝小数/指数/失精 ID；不得把19位 ID 经过 float64 或 JS Number。金额使用 PostgreSQL NUMERIC/明确单位的精确十进制，原始未知金额保留 NULL，不把货代整数直接视为元或分。

数量分配：使用采购行/销售行可核实单位；一笔采购可覆盖多销售订单，一销售行可关联多个采购行和国内包裹。只有证据充分且总量守恒时自动分配；余量留未分配，不强制全部采购用于当前订单。禁止整单成本重复写入每个销售单；按显式确认的商品金额/数量分摊，折扣、国内运费、退款单独来源；舍入尾差确定性分配并保留分摊版本。共享快递关联不意味着仓库能识别每件数量；外部语义未确认前不能自动提交合单/拆单。

## 5. 旧数据兼容及迁移路线

当前 app.meli_order_purchases 为完整订单 scope 一行，SaveOrderPurchaseWithShipping 使用订单/授权锁及 updated_at CAS，保存采购号、CNY 成本、地址、运单；当前接口不发货。当前成本与 FIN-02A 读路径保持不变。
B1 获批后先建立加法式结构与兼容读取：旧行仍由原入口维护；仅在可证身份/分配时建立新关联，无法识别买家账号、仓库 ID、商品行则标 legacy_unresolved，不自动合并/生成执行任务。不得从订单级采购成本伪造采购行金额。新模型先 shadow/read-only，后续经批准接入既有成本确认入口；避免双写造成两个真相。切换设计须列举旧 API/UI、查询、财务/运营所有读取方、回滚和并发 CAS；旧数据不删，不降级人工成本，不把空置零。迁移在隔离 PG17 测试，RLS/权限基线与 Go owner 谓词都核对（不能以 RLS 替代授权），生产迁移另批。现有 store→orders→purchase 的 ON DELETE CASCADE 保持不变；新执行声明、必要 attempt/remote binding 独立于这些父行。解绑只撤权；物理删除后不承诺恢复旧人工采购数据，重新授权先核实稳定身份再恢复可证关联，不释放 UNKNOWN/已提交声明。

## 6. 货小易真实合同与请求边界

已验证正式租户 origin + /api/open/developer_platform；仅 HTTPS 精确 origin，禁止重定向及任意 URL、私网/本地地址注入，控制出站及 DNS/代理策略；变更 origin 重新验证账户。AppKey/Secret 服务端加密保管、日志/CI/前端不输出；轮换不覆盖正在使用的第三方授权。签名 MD5(MD5(UTF8 body bytes)+Unix 秒 timestamp+Secret)，签名与发送同一字节，三头完整；文档限制300/min、pageSize<=100，实际预算保守、按账号/租户隔离。

只读白名单：get_customer_info、get_warehouse_list、get_account_platform_list、get_platform_and_site_info_list_map、search_order_page、consume_detail_list、get_pack_added_service_list（SVC 已真实读取空目录）、search_goods_list、search_goods_sku_warehouse_list，以及条件启用的 search_goods_sku_warehouse_log_list（仅精确销售出库证据回查；三个库存读接口已通过 A4-INV 限定样本读取；精确订单出库过滤/归因未证，不启用自动结算）。get_logistics_list 未真实验证；不得将其直接当国内快递字典。业务结果 result=success 与 HTTP 同时检查；fail/reason、429、认证失败、解析错误、超时分别处理。真实 data.orderList、data.list、data.consumeDetailList；total int/string，ID int/string，null/空数组/缺字段区分，保留 env/version/requestLogId 私有证据。限制响应体、页数、时间窗，不因缺少字段丢掉旧可信事实。

平台 mercadolibre；站点实测 CBT/USD、MX/MXN、BR/BRL、CL/CLP、CO/COP、AR/ARS、PE/PEN 等。目录19唯一 site（重复条目需去重；币种冲突阻断），不代表店铺授权。MLM->MX、MLB->BR 等仅映射候选，先核对订单 scope 及 shop binding。isCb=1 作为已验证跨境筛选，不把 CBT 目录值当所有订单 site。

提交前：search_order_page 的 wait_submit 精确匹配当前平台号、店铺、站点、跨境类型、包裹、商品及仓库。A2 见前置 platformOrderId/platformOrderPackageId/platformOrderItemId，A4 需核对与官方 Shipment/商品行关系；不可把官方 ID 直接填入货小易内部 ID。检查全部状态防止已由妙手处理；部分提交/分页不完整/多义/订单取消/授权漂移一律 HOLD。外部变更竞态无法靠本地锁消除：按指定店铺/订单明确唯一执行方，不在妙手并行提交同一笔。

提交 P0 候选 POST /customer/order/operate/submit_platform_order_package：warehouseId, platformOrderId, isSubmitAlibbServiceOrder=0, packages[].platformOrderPackageId, items[].platformOrderItemId, items[].headPackages[].trackingNo/logisticsCompany。ID 使用文档要求字符串。正常采购模式仅发送国内运单，不传采购单号/库存字段；库存模式仅发送 items[].goodsSkuList（goodsSkuOuterId string、quantity integer），不传 headPackages/purchaseOrderList。P0 不混合货源，不拆分部分库存；库存真实写入须 A4-INV/D2 独立门禁。普通增值服务按包裹显式选定，经 SVC/D2 门禁后可随 P0 提交；无选择时省略该字段，不推断免费。客户备注显式可选；不传 Shopee 字段或未经确认字段。提交响应仅 result/code/message/openapiReqId，不提供 orderId；必须回查。采购单号模式 purchaseOrderList 与 isSubmitAlibbServiceOrder=1 作为独立待验证能力，不能自动选择。国际面单不由 UNA 自动上传：提交 API 未定义面单字段，已同步平台订单的面单是否自动复用须 A4/D2 验证。manual_save_platform_order 有 waybillFilePath 但默认禁用，不能作为未找到订单的兜底写入。

提交后：A3 已提交记录含 orderId、orderItemId、platformPackageId、platformShopId、shopId、warehouseId、platformOrderSn；platformOrderId/platformOrderItemId 为 null。以提交前快照 + 已证实映射 + 商品/SKU/数量/国内包裹一致性建立 remote binding，不能仅靠订单号或金额。若无法唯一证明，needs_review。A3 国内物流路径 data.orderList[].items[].headPackages[]，顶层 trackingNo 单独作为货代返回的订单级运单（语义待证）；不推断仓库签收、国际已发或买家签收。

update_package_info：仅已提交未打包，使用 orderId/orderItemId，与提交 DTO 不同；追加/覆盖、部分签收及并发语义未知。P0 禁用自动修改，后续先读再 diff/人工确认/回查；禁止因第二包裹自动创建第二次代打包。close_order、restore_closed、reset_has_problem 仅人工经批准且逐订单结果回查；隔离不代表拦截或取消采购。真实取消优先阻止未发送计划，已发送/UNKNOWN 转人工，不自动撤销平台发货。

## 7. 自动化任务、外部不确定性与事务

采购同步与提交分开。候选状态机：

draft -> waiting_purchase_logistics（可选） -> ready_for_review -> ready -> dispatch_reserved -> dispatching -> acknowledged_pending_verify -> verified_submitted

旁路：blocked_identity / blocked_authorization / cancelled_before_dispatch / external_already_submitted / rejected_confirmed / outcome_unknown / needs_review。warehouse processStatus 与 ML orderStatus 为独立事实，不复用执行状态。手工模式用户确认前不自动发；1688自动模式须显式授权执行计划及范围，实际物流齐备、映射新鲜、未取消后才 ready。

- T1 短事务校验 owner、当前授权版本、计划 revision、活动 attempt 及取消状态；持久化唯一逻辑包裹 claim + 请求规范化指纹 + attempt intent；commit 确认后才可能出站。租约 token 单调 fencing，失效 worker 不得更新新结果。
- 出站前再次核对授权、平台状态、仓库和外部状态；若有冲突 HOLD。以 CAS 将 attempt 标 dispatching 并确认本地 commit；网络请求不占数据库连接或事务锁。进程在 dispatching 后任何崩溃都按未知处理，即使可能尚未发送。不能用租约到期自动再发。
- T2 短事务保存 HTTP/业务结果、回执与观察；响应 success 仅 acknowledged_pending_verify。网络/超时/异常/含糊失败/本地 commit 不确定 -> outcome_unknown；已知 commit 结果回查本地持久化凭据，不能重放远端写入。
- T3 有界只读回查所有适用 tab，核实目标订单、商品、仓库及所选来源（国内包裹或库存 SKU/数量）；匹配成功才 verified_submitted。外部已存在但无法证实由本次产生，单独标 external_already_submitted，禁止重复提交。空列表不是未写入证明，可能延迟、分页、状态变化或权限不足。无外部幂等合同前，未知结果禁止再次发送；人工核实或重新授权本身不足以解除阻断。仅满足 §13 F2 的发送者收敛、无副作用证明、完整回查及新授权条件才可创建新 attempt。
- 防重不能保证跨系统 exactly-once；使用 DB 唯一活动计划/attempt、scope/包裹唯一性、request_id replay（相同请求返回原结果，异 payload 冲突）、外部前置查验和回查。竞争 UI、重复点击、双 worker、崩溃、取消、授权撤销、妙手同时提交均纳入测试。未知状态不因时间过长自动清除。

## 8. 调度及与 WH-PERF 的资源隔离

同一进程共享可取消生命周期；采购 worker 启用默认 false。读取与写入分别限额、账号公平调度、有界队列，低并发优先；生产参数由隔离压力测试决定，不固定照搬 A2/A3 测试参数。账号级/租户级合并限流低于300/min，未知共享配额按更保守值，429 遵循 Retry-After/冷却；读失败可有界退避，写未知只回查。后台优先级低于官方履约/关键订单入口。
不在数据库事务内访问外部 API，不在等待全局锁时长期占用连接，不复用 webhook admission guard/slot。预算覆盖 SQL 并发、事务时间、连接池占用、HTTP 并发、每轮工作量；以实际主线 WH-PERF/WB-06 调度与资源合同为准，接线前复核开放 PR 和主线。启停/重启恢复、排队公平、provider 慢/429/断网不能阻塞官方订单、售后、webhook、复制。监控只用 bounded label：provider、operation、result class、stage、queue age、lease recovery、unknown；订单号等不作指标 label。

Webhook：回调合同尚未完整，先 polling；后续签名/来源/重放窗口/ACK/retry/事件唯一标识取证后再启用单独路由与接收策略。先持久化可验证收据后 ACK；回调仅提示回查，旧事件不能覆盖新观察，不直接写官方状态或成本。用户现有订阅 URL 暂不修改；单地址与妙手兼容性单独验收。

## 9. 财务及状态投影

### V1.5.1 成本来源与确认边界

商品报价继续按单包裹使用 app.user_product_pricing_settings.package_fee_cny。该设置只用于定价估算，调整设置不回写订单或已保存的报价快照。订单缺少打包成本时保持未知，预计与实际利润均不得自动套用定价参数。

采购履约负责提供可核实的候选费用。FIN 与 OPS 共用订单有效成本。货代基础费 2.50 元、增值费 1.00 元且满足确认条件时，用户可确认总额 3.50 元。即使定价设置为 3.00 元，订单也只计 3.50 元一次。已有人工或历史金额含零时须另行明确替换。后续同步仅更新候选，差异提示复核。

B1 V0.5 §5 统一规定精度、并发、库存成本和旧客户端兼容，优先适用于 F6 及 §15 的人工确认。B1A 先落实账户身份保留与只读映射，D1 仅按只读范围评审。B1B DDL、费用写入、库存成本接线与 D2 继续 HOLD，四项 P1 需专项复审，自动写入仍受 F6 独立约束。


1688采购金额、国内运费、退款按实际需要记录来源；货代费用只保存订单级两项候选与最小证据摘要，不逐笔持久化；订单上的 currency BRL 是销售币种，不证明货代账单币种。A3 tailPackageCostFeeDetail 六字段为整数，9条消费流水无候选匹配；后续 SVC/R2 已取得两类扣费与 orderId 匹配候选、三次人民币元比对及历史服务小数类型证据（§15）。正式单位/币种合同、费用包含关系、流水唯一 ID、冲正/共享归属仍未全部确认。先只读显示候选，不自动计入利润；对照已完成订单和货代账单确认 bizRelatedId 的 ID 维度、单位、币种、实际扣款及稳定去重键。余额算术相符并不证明这些语义。
FIN-02A/FIN-02B/OPS 继续读取现有 meli_order_purchases.cost_cny 与 meli_orders.packing_cost_cny，沿用现有利润算术、订单日汇率及净额确认。货代费用只保存两项候选，核实后走既有成本确认语义；人工值（含明确0）优先。首次仅人工确认，自动生效另批。不得新增利润扣减项目、替换财务确认 Hash 或另建有效成本账本。未知不是0，失败不清空。见 F6/F12/§15。

UI 独立显示：采购（待关联/待发货/物流已知）、货代提交（未提交/待核实/已提交/异常）、仓库（有证据才显示签收/打包/交运）、ML 官方物流（现有 ORD-04）。仅用真实事件，不把 wait_process 当已打包。失败/缺失显示上次可信值+时间/原因。订单详情保留手工关联；订单行在已确认匹配时显示仓库可用量/更新时间及不足/未知提示；提交弹窗显示仓库、商品、正常采购或库存发货来源，按选择显示国内运单或仓库 SKU 与调用数量，确认后异步显示结果；不把 HTTP 接受当已履约。不新增一级菜单。批量入口在单件闭环验收后评估，不提前启用。

## 10. 研发阶段与门禁

| 阶段 | 交付 | 退出条件 / 阻断 |
|---|---|---|
| A4 | 自然新订单，提交前只读取证；B完成后账单补证；A4-SVC 独立查询增值服务与历史扣费 | 完整店铺/站点/Shipment/商品/包裹匹配；无样本 NOT RUN；不取消旧订单造样本 |
| A4-INV | CLOSED / PASS_WITH_LIMITATIONS，货品、仓库 SKU/库存及一般出入库流水只读取证收口 | 14/14成功、0写入；原报告 PARTIAL；不再 INV-R3，未证订单出库归因、非零锁定/在途及远端原子占用留 D2 独立门禁 |
| B0 | V1.5.1 业务架构冻结 | FINAL-R1 证据口径同步，负责人批准；仅逻辑设计，不含实现 |
| B1 | V0.5 逻辑合同冻结；分片收敛物理 schema/事务/授权 | B1A 最小只读数据合同先行；B1B 履约执行及成本兼容另审；实际 writer/锁图、迁移、资源预算、fixture 单独批准 |
| D1 | HXY 最小只读 adapter + 合成 fixture | 签名向量、URL/重定向/秘密安全、真实类型合同、分页/错误、scope、增值服务目录、货品与库存读取、按需销售出库证据；精确 HEAD CI；默认未接生产 |
| D2 | 国内运单及库存模式独立任务/提交/回查，先模拟 | 并发/崩溃/UNKNOWN、外部已存在、跨店、取消、状态漂移；A4身份门禁及真实写入授权前不能试点 |
| C1/C2 | 1688合法买家授权和单笔真实采购只读、后续物流同步 | 正式 method/权限/token/金额/物流/退款实证；不阻断 D1；未授权不自动查询 |
| E | 有界任务与自动提交策略 | 1688/货代证据、单一执行方、恢复和资源隔离门禁 |
| F | 订单工作台接线 | 模拟工作流、错误/未知、类型与桌面构建；关键发布原生验证 |
| G | 费用对账、单笔真实试点、发布 | 单独生产写入批准、限定一订单一店一站点、实际仓库交运/面单证据、费用单位/去重、回退方案；不上线自动批量 |

设计可在 A4 等待期间继续；D1 可在 B1 审核后先只读研发，C 独立取证，但避免同一迁移、Worker、CI 文件并行写入。D2 先隔离不连生产；真实代打包权限尚未通过。真实试点不是当前批准范围。若任何共享包裹、面单、费用或未知结果门禁失败，维持对应能力关闭；不以一次绿 CI 消除缺失证据。

## 11. 验收矩阵与安全回退

Go 单元：签名 UTF8/空体/序列化一致性，19位 ID、null/缺字段、int/string total、状态/字段路径、未知分类、金额精度。合成 HTTP：成功/业务失败/401/403/429/超时/响应丢失/重定向/异常 JSON/分页、已存在远端订单、异租户、外部状态竞态。PG17 集成：完整 owner/store/site/logistic/seller、外部账号绑定、共享采购/包裹数量守恒、CAS/并发/唯一键、租约 fencing、崩溃与提交不确定性、迁移重跑、旧成本/未知值保留、退款与分摊、读模型无越权。负向证明：未启用/无授权/身份不唯一/未知写入时真实写入调用为0；不记录密钥、原始订单/面单。隔离压力测试：复核现行官方 webhook/单件复制等门禁与连接池，记录基线及差异，不降低既有门禁；实际执行与跳过项、精确 HEAD、独立复审都入证据。React/TS/Vite 及实际关键发布 Windows 原生验收按现有标准。
停用时关闭新任务认领/外部写入，保留 UNKNOWN 和既有历史，只读与官方订单/财务继续；等待在途有界结束，不盲重试。回退代码不删除新证据或恢复旧自动发送；Schema 向后兼容、生产回滚/迁移独立批准。

## 12. 开放决策及负责人审批

P0：A4 待提交前置 ID 与官方 Shipment/商品唯一对应；同一货代订单的面单实际复用；提交结果与回查、远端重复/部分提交/修改合同；当前账号真实写入权限；与妙手互斥执行；新模型兼容旧采购/财务。P1：1688官方服务模式、采购金额/退款、共享包裹分配、回调、费用关联/单位/流水 ID。库存查询、匹配、提醒与人工库存发货列为 P0 独立子门禁；P2：自动备货、调拨、自动库存发货、混合货源、批量执行及其他 Provider。
本版裁决：FINAL-R1 已同步实际库存合同，负责人批准冻结 V1.5/B1 V0.4 业务架构，本次兼容修订保持原范围。先完成 B1A 最小只读物理合同，再单独批准 D1；F1 商品映射/提醒可先于 B1B/D2。A4 待提交订单身份独立补证，A4-INV 已收口不重复。历史 V1.2 复审记录保留；未执行实现 CI、迁移、真实写入或部署。

## 13. F1–F12 规范性合同（V1.5 修订）

本节为强制合同，优先于前文简写或候选表达。B1 将其转成精确 SQL、锁顺序、状态表及测试，不在 B0 分配迁移序号或实施代码。所有例子为合成，非实际账户数据。

### F1 稳定履约身份与跨计划防重（P1）

身份分层：Core 业务订单 scope；经验证的官方物理履约单元（Shipment/官方包裹及其完整成员）；稳定 execution_id；可变 plan/revision；API request_id；单次 attempt_id；货代 remote binding。execution_id 由稳定官方身份登记产生，不能由仓库、provider、凭据、集成记录、计划版本、国内运单或用户输入生成新身份。官方 Shipment 成员未验证、单元多义或 ID 变化时，保留原订单/Shipment 声明并阻断新执行，不以新 ID 绕过历史。P0 仅支持官方关系与货代商品关系均唯一的单订单单履约单元；共享/不完整关联 fail closed。

逻辑 claim 为独立持久化记录：唯一约束以 canonical scope + verified fulfillment unit 为锚，另保留官方订单/Shipment 冲突声明，不能只依赖某个 plan 的 active partial index。所有同单元或相交的未解析身份必须同事务冲突检查；B1 冻结 canonical key、冲突索引、别名合并及一致锁序。已提交、UNKNOWN、外部已有、正在发送等记录均保留阻断权；换仓、换货代、重绑账号、关闭功能、删除草稿、重建 Worker、重新授权均不释放。已核实外部履约成功为永久历史事实，后续修改/取消用独立动作合同而非第二次 submit。只有未取得不可逆发送许可且确知无在途请求，或 F2 全部解除条件成立，才能改变执行归属；保留审计链。跨 owner 不泄露对方信息，重复外部账号依据 F7 拒绝或人工处理。P0 不与妙手同时执行同一对象。

验收：同一单元并发建计划、改仓、改版本、换账号、换货代、Shipment 漂移、共享关系、历史成功或 UNKNOWN 均不能产生第二发送许可；合法不同已证实单元可独立执行。

### F2 一次性发送权与恢复（P1）

dispatch_reserved 可回收的只是调度租约；尚无外部发送权。T1 持久化意图、请求指纹、执行 claim 后，单独短事务 CAS(当前租约、授权/计划/证据版本、未撤销) 将不可逆 send_permit 从 unused 原子变为 consumed 并写 dispatching；仅该次 CAS commit 已确认的原 worker 可进行至多一次 HTTP 调用。commit 结果未知，即使事后发现 dispatching 也不从恢复进程重建发送权；只读核实。禁止 HTTP client/SDK/proxy 自动重放写请求、重定向、认证刷新后自动重发。发送者请求有硬 deadline、可取消；持有许可并不证明 HTTP 已发出或远端停止。原 worker 返回结果以 fencing/CAS 记录；过期回执可作为独立不可变观察，不能覆盖当前状态或释放 claim。

| 状态 | 恢复动作 | 新提交许可 |
|---|---|---|
| draft/ready | 正常核对 | 仅合法首个 claim |
| reserved、permit unused | CAS 回收并重新核对 | 原 claim 内单次 CAS |
| dispatching、permit consumed | 仅回查，原发送者可能在途 | 禁止 |
| acknowledged_pending_verify / outcome_unknown | 只读核对，保留 claim | 禁止 |
| external_already_submitted / verified_submitted | 保留历史与关联 | 禁止 |
| rejected_confirmed | 保存权威无副作用证据 | 仅满足全部解除条件 |
| cancelled_before_dispatch | 原子确认 permit 未消费且作废 | 新计划需重新授权 |

UNKNOWN 解锁需要同时满足：原发送者已终止或被可验证地永久剥夺发送能力、无仍可能在途的请求或延迟副作用（仅本地 timeout/进程退出不是远端证明）、货代权威证据确认该 attempt 无副作用或已确定合法撤销且允许重新提交、完整身份/状态回查、新的显式授权与审计。无法取得任一证明则保持 UNKNOWN，人工点击也不豁免。没有供应商幂等/权威查询合同，不能保证 exactly-once；不以等待固定时间或空列表解锁。取消/撤权/停用在 permit 消费前与 CAS 互斥；之后只能停止新发送、尝试取消本地 I/O 并标为待核实，不能承诺远端未执行。

验收：CAS 前后崩溃、commit ack 丢失、旧 worker 暂停后恢复、接管、关闭、网络断开、响应丢失、重复点击、HTTP 重试路径、人工解锁缺任一证据；实际模拟服务写调用计数与持久化状态一致。不能通过假定进程停止而销掉未知请求。

### F3 提交授权快照与自动补运单（P1）

用户确认生成不可变 approval，绑定 owner、当前 Core 授权与店铺映射版本、execution_id、官方订单/Shipment及商品数量、明确货源模式及采购来源或已确认库存 SKU/数量/映射版本与分配版本、目标货代/仓库、所选普通服务及报价快照、自动化模式与明确允许的补充规则、到期时间/撤销标记。保存 request_id 与规范化 payload hash；相同 request_id 同 scope 同意图返回原执行记录，异 payload 冲突，不绕过授权重查。授权不因采购同步自动续期。

等待发货模式可补充来自已授权买家账号、既定采购行及分配范围内的新运单/物流公司；不得改商品、数量、采购来源、目标仓库、服务/报价上限。手工录入或修订运单需显式核对；不明身份、供应商少发、追加采购、拆合包裹或服务价格/状态变化均暂停并重新确认。默认服务只是 UI 建议，不构成授权。无批准有效期或价格上限合同则不自动发。D2 手工模式必须冻结实际 payload；E 自动模式在发送前物化最终不可变快照并验证落在原 approval 允许范围内。

最终远端读在事务外，持久化 observation revision/时间，发送许可 CAS 时复核本地授权、订单取消、计划及观察版本与新鲜度；外部变化在最后检查后仍可能发生，不能声称消除竞态。外部存在不确定时 HOLD；过期、撤权、改仓、改服务、取消等用例必须验证零写入或已消费许可后的 UNKNOWN 处理。

### F4 数量守恒及并发分配（P1）

为销售行、采购行、国内包裹商品行分别建立已验证数量容量；分配关系引用三者，不以运单号替代商品身份。单位无法换算则未分配。状态区分 draft（不占用）、reserved（占用）、committed（已发生履约，持续占用）、released（仅未执行的安全释放）；UNKNOWN 按 reserved/committed 风险占用，不因租约回收而释放。B1 冻结锁层级：按已存在 Core 授权/订单锁约定，再按固定实体类别与 canonical ID 排序锁容量行，再锁 allocation/claim/plan；所有涉及多实体的写入口遵循同一全序；跨模块锁顺序冲突先审计，不直接加锁。缺容量行的首写通过唯一键/父行锁序列化。

同一事务内读当前版本与占用、验证 sum(reserved+committed) 不超各容量、更新分配及容量记账并 CAS；不使用无锁预读合计。金额分摊同事务/版本关联，余量与尾差有确定性规则。供应商少发、退款、后续修订导致容量小于既有占用时，保存差异与冻结新增，不能删除 committed 或静默回写历史；纠偏以版本化冲正/补偿表达。P0 无复杂共享/拆包自动执行。

验收：两事务争用最后数量、跨订单共享采购、同运单多商品、逆序锁请求、事务回滚、取消与提交争用、退款/少发、UNKNOWN 保留、金额尾差守恒；不能超分配或重复扣成本。

### F5 旧数据单一写入责任及可回退（P1）

M0 现状：旧采购 API/旧成本为唯一生效来源。M1 shadow：新表只存独立候选证据/关联快照，不替换旧读模型；迁移以旧完整 scope+版本幂等，旧行无法确定 buyer/行/仓库则 legacy_unresolved。旧行变更使候选过期，不自动生成执行计划。M2 兼容：经单独批准后统一用例协调器成为唯一写入口，旧 API 转接；在同一事务内校验旧 updated_at 与新 revision，保留旧人工成本，旧格式不能表达 N:M 时只读摘要或明确拒绝写入，不拼接伪采购号。M3 经人工确认后，新采购关系由统一入口维护，FIN 仍读取现有采购成本与打包成本字段；M4 旧 API 只兼容转接，不能独立双写。每个阶段记录生效范围/版本，切换与 rollback 单独审批，不混跑同 scope 两个权威写入方。

B1 列举当前 Get/SaveOrderPurchaseWithShipping、订单列表筛选、订单详情、成本/利润与 OPS 查询及现有完整身份锁/CAS 保护；保留原人工仓库地址、运单、金额、空值及来源。回退前校验兼容性；新模型已出现旧接口无法表示的关系时，禁写旧入口、保留读取快照与证据，不以回滚删除新事实。PG17 验收含迁移重复/并发旧写、冲突、旧客户端、未知/显式零、完整 scope、回滚不丢数据；生产迁移不在本版。

### F6 两项打包费用与现有成本入口（P1）

打包费 = pack + pack_added。报价、订单费用明细、消费流水是同一费用的不同来源，不累加。按账户有界读取流水，在内存按已核实远端订单和类型重算两个候选金额；一行候选保存最近一次可信范围、状态、revision、时间和最小证据摘要。无流水 ID 不虚构交易身份，不按相同金额/时间去重，不按滚动窗口累加；不建流水镜像、经济事项表、多层快照、独立有效成本版本表或通用冲正账本。重复同步覆盖候选（非累加），两项与证据原子更新；不完整/冲正不明/归属不明保留旧可信候选和有效成本，转人工。无记录不等于0。

M0/M1 不写现有成本。后续用户确认候选时，重新校验当前 owner/完整 scope、候选 revision、现有人工金额及对应写入 revision，在同一短事务通过既有成本入口更新 meli_orders.packing_cost_cny；采购成本仍走 meli_order_purchases.cost_cny。已有人工值不被后台覆盖；人工明确接受候选才允许替换。两类来源不叠加，净额确认及日汇率不变。当前预计利润 revision 与实际利润 revision 不同，保留各自合同；只在后续接线实测发现覆盖不足时补强成本相关 CAS（如采购 updated_at/成本版本），不改净额证据 Hash、不重写利润算法。未验证自动成本来源识别前，任何非 NULL 旧值均按受保护人工值处理；不通过猜测金额判断来源。

自动写入仍独立 HOLD：稳定流水身份或权威订单全量费用合同、完整归属、单位/币种、冲正、无重复及人工保护都需验证并单独批准。无法取得则只读候选+人工确认足够交付，不因此阻断履约。验收：重复同步、相同合法扣费、跨窗重叠/缺页、无增值记录、人工并发修改、金额精度、详情/OPS 一致；现有财务确认不被擦除。

### F7 外部账号规范化（P2）

集成记录与真实外部身份分离。新 app.procurement_accounts 单表管理 1688/HXY 多账号，含 id、owner_user_id、provider、account_name、canonical_tenant、external_account_id、base_url、encrypted_credentials、key_id、credential_revision、auth_revision、status、updated_at。复用现有服务端加密基础设施（适配 owner/account/provider 绑定、密文版本及轮换），不修改 user_service_credentials，不另建凭据历史表。HXY 外部身份须以已验证租户与稳定 customer/account 身份为证，1688 以合法买家身份；未知/冲突禁止启用。相同 provider+canonical tenant+external account 唯一登记，跨 owner 拒绝且不泄露。凭据轮换只原子替换密文与版本，不改变稳定账户身份；授权/绑定变更递增独立 auth_revision，不把 updated_at 当授权版本。断开清除凭据并撤权，保留必要执行声明；重绑/换域须证明身份连续。

### F8 回查完整性及状态观察（P2）

按准确平台号、canonical shop/site/crossborder 过滤所有可能 tab，覆盖所有页到可验证终点（total/pageSize 类型与稳定性、返回条数、分页缺口）；有页数/时间预算，超预算明确 INCOMPLETE。按已验证 remote ID 去重，不能把不同订单/包裹合并；同 remote ID 多 tab 或前后状态变化记录为竞态，重新有界核对；无快照 token 不宣称原子全局视图。完整性还需身份与成员数量匹配；没有可靠官方/货代关联证据不能自动建立绑定。正向匹配分履约结果 verified_submitted 与提交归因（本次回执证明/外部已有/归因未知）；匹配的外部结果即阻止再次提交，不能伪造本次成功。空、部分、权限错误、状态迁移、同号不同店、缺字段均不是未提交证明。保存范围/页数/时间/结果摘要及观察版本。测试并发移页、重复条目、total 漂移、外部已有、部分提交及错误。A4 必须用自然样本完成前置身份证据。

### F9 有界容量和资源隔离（P2）

B1/D1 实施前声明每账号/全局 HTTP 读写并发、总队列/每账号积压、重查页数与时窗、事务 deadline/连接预算及公平策略；数值由当前核心配置和隔离基准实测冻结，未配置完整不启用。共享总额度不得按凭据倍增；优先按 canonical 账号批量查询待处理订单/费用窗口，精确回查仅对必要对象；去重复活跃轮询，不逐订单无界循环。固定 worker/有界队列，数据库等待不占网络并发、网络等待不持事务/连接；排队满则有界延后或拒绝新任务并保留持久记录。官方关键路径保留容量，采购读/写/回查分预算且 UNKNOWN 回查有保留额度；429 冷却避免放大。

验收：固定 PG17 与现行核心基线，分别 idle/采购满载/慢 provider/429/大量 UNKNOWN/重启、与 webhook/单件复制/订单及售后同时跑；记录 pool acquire/tx/commit、队列深度/年龄、goroutine、请求量、P95/P99、拒绝/unknown，现行核心门禁全部仍通过且采购无无界增长。阈值、样本、压力配置与精确 HEAD 写入后续验收，不声称当前容量已验证。

### F10 敏感证据生命周期（P2）

分类：凭据单独加密、最小权限、密钥轮换；订单/地址/面单/采购身份为私有业务数据；公开仓库仅结构脱敏；日志和指标不输出凭据、签名、原始 payload、买家地址、完整运单/面单 URL、金额明细或真实订单号。运行证据仅持久化核实所必需的 scope、指纹、回执 ID、状态和最小加密字段；访问按完整 scope，导出审计，备份同级保护。普通原始响应默认不保留；调试取证仅独立批准、短期加密并有删除审计。B1 按数据分类明确保留期和适用义务，不允许未配置的无限期原始记录。UNKNOWN/已提交防重 claim、未结清财务/审计的最低必要证据受保护，普通清理、解绑或用户删除草稿不得移除其执行阻断；到期可去标识化但保留安全必要索引，经授权的删除/纠纷处理另行设计。验收越权读取、日志检查、清理、轮换、恢复及 UNKNOWN 保护。

### F11 独立启用及依赖门禁（P2）

| 能力 | 启用前置 | 失败降级 |
|---|---|---|
| HXY 目录（含服务）只读 | D1、账户授权/真实读取合同 | 人工仓库/采购保留 |
| HXY 订单只读同步 | D1、scope/身份/分页门禁 | 上次可信值+时效 |
| 库存查询/匹配/提醒 | A4-INV+D1/F 读取与 SKU 匹配门禁 | 库存未知或陈旧；保留正常采购 |
| 人工库存代打包 | B1+D2/F、A4身份、面单、A4-INV、库存预留/锁定/回查与独立单笔真实试点 | 禁止新库存发送，保留回查 |
| 人工代打包 | B1+D2/F、A4身份、面单、单笔真实试点单独批准 | 禁止新发送，保留回查 |
| 1688 买家只读同步 | C1/C2 权限与真实合同 | 人工运单/采购仍可用 |
| 自动代打包 | 上述提交及1688同步、E approval/恢复/资源门禁 | 回到人工确认 |
| 费用候选同步 | SVC、D1、可读费用合同 | 人工费用保留 |
| 自动打包成本写入 | G、完整单位/归属/唯一性或权威总额/冲正、FIN兼容与人工值保护、显式批准 | 人工有效值/未知 |
| HXY 回调 | 独立鉴权、重放、ACK、订阅兼容验收 | polling |

均默认关闭；授权撤销/停用不删除 claim，恢复只读核实可独立运行。D1 不依赖1688；费用自动写入未通过不阻断已验收人工代打包；但未经确认的服务价格/可用性不得自动选择。B0 冻结->B1->D1/C1 独立取证->D2/F 单件模拟->独立真实试点->E/G 条件启用。A4/SVC 独立只读，不因缺自然新订单阻断目录取证。新能力不能因其他功能开关开启而隐式启用。

### F12 基础打包与普通增值服务联合合同（业务负责人确认）

负责人已明确：UNA Seller 打包成本包含两项：`pack`（打包扣费）与 `pack_added`（增值扣费）；非这两类不自动计入该字段。物流扣费、仓储、退件、手工扣款等保持独立待核费用，不据金额推断归类。两项分别跟踪预计、实际、冲正及未知状态，只有已验证范围完整才能形成合计；缺任一项不能默认为0。若明确无增值服务且有无收费证据，可为0；人工填写的完整打包成本仍按旧合同生效。

文档证据（原合同归档 tms-api.md 中“获取增值服务”“提交代打包”“消费明细”）：POST /customer/pack_added_service/fetch/get_pack_added_service_list，body {}，data.packAddedServiceList / alibbPackAddedServiceList，packAddedServiceId、serviceName、serviceFee、status；普通与1688官方服务分开。SVC/R2 两次真实调用均成功、两个列表均为空；当前服务目录不具备非空样本。目录没有明确 warehouseId 请求字段，不得断言各仓价格相同或所有服务适用每仓；服务适用性、报价币种/单位、计费粒度/数量及基础打包价来源待验证。目录 serviceFee 文档 string，非空目录真实类型待测；历史订单 serviceFee 已见 JSON 小数（Decimal），服务 ID 为 int，见 §15；基础 pack 不能从目录推断；可用人工核实仓库收费规则作为预计来源。serviceFee 不是实际扣费。

D1 增加该只读白名单与服务目录快照（canonical account、服务类别、ID、名称、状态、金额原值/单位、观察时点、适用仓库证据）；ID 内部仍 string，提交 DTO 的 packages[].packAddedServiceIds 明确为 integer[]，仅在严格十进制整数且符合已核实接口范围时无损编码，禁止 JS Number 中转、禁止臆造 quantity 字段或用重复 ID 表示数量。P0 普通服务去重集合，1688官方服务模式仍 HOLD；不假设服务按件/包裹/订单计费。默认仓库/默认服务按已授权账号及店铺/仓库范围配置，不能默认执行。用户可在订单弹窗勾选，显示基础报价、服务报价、合计或未知；F3 快照绑定服务 ID、版本、适用范围、报价和授权上限；禁用/变价/过期/适用性不明暂停，重新确认。未验证服务真实提交前 D2 仅模拟；无服务的独立单件路径可按其门禁验收。

三阶段费用：目录/已核实费率用于预计显示，订单明细用于对照，消费流水用于实际费用候选。三者不相加；历史字段金额等价关系未证。pack 与 pack_added 仅汇总至既有 packing_cost_cny，F6/§15 的人工确认与自动生效独立门禁不变；其他费种不计入。

A4-SVC：不等待新订单，单独只读目录及最近30天消费（必要时最多90天、3页、pageSize<=100）；核对普通/官方列表、真实类型/服务状态与价格、pack/pack_added 行数、币种/单位、唯一流水候选及 bizRelatedId 与已处理订单匹配；仅使用用户有权历史样本，报告不公开具体报价/金额/真实 ID。可由用户对照货代页面确认费率与实际扣款，但未取得对照不能标 PASS。未找到历史费用保留 NOT RUN/PARTIAL。不得提交/修改代打包、选择服务或改仓。真实目录可单独验收；费用单位、身份、真实服务写入各自为独立门禁。

## 14. 复审整改追踪与阶段裁决

| 发现 | 设计位置 | 当前状态 |
|---|---|---|
| F1 | §13 F1 执行身份与声明 | 限定设计 PASS；实现门禁保留 |
| F2 | §13 F2 许可与恢复表 | 限定设计 PASS；实现门禁保留 |
| F3 | §13 F3 approval | 限定设计 PASS；实现门禁保留 |
| F4 | §13 F4 事务守恒 | 限定设计 PASS；实现门禁保留 |
| F5 | §13 F5 M0–M4 | 限定设计 PASS；实现门禁保留 |
| F6 | §13 F6、§15 两项候选及现有成本入口 | 限定设计 PASS；实现门禁保留 |
| F7 | §13 F7 单表账户与身份 | 限定设计 PASS；实现门禁保留 |
| F8 | §13 F8 完整性 | 限定设计 PASS；实现门禁保留 |
| F9 | §13 F9 资源与负载门禁 | 限定设计 PASS；实现门禁保留 |
| F10 | §13 F10 生命周期 | 限定设计 PASS；实现门禁保留 |
| F11 | §13 F11 能力门禁 | 限定设计 PASS；实现门禁保留 |
| F12 | §13 F12、§15 pack + pack_added | 限定设计 PASS；SVC/R2 PARTIAL，费用自动生效 HOLD |

B0 V1.5 FROZEN_FOR_B1_DESIGN / IMPLEMENTATION_HOLD。限定设计复审通过及负责人批准冻结；历史 V1.2 记录保留。A4 身份、真实代打包/面单、1688授权、服务写入、库存发货、费用自动生效及回调仍未验收。不得据此启动代码、迁移或生产操作。

## 15. 真实费用证据与轻量同步

### 15.1 可冻结的读取合同与证据边界

R2 窗口 2026-10-01 至 2026-12-18，100+3 行，两个 total=103，count coverage=true，snapshot_consistency=false。93条 pack 为 int，10条 pack_added 为9 Decimal+1 int；全部103行 beforeBalance-afterBalance=amount，未观察币种或独立流水 ID。两笔 has_process 历史订单各1个精确平台号/店铺候选，pack 各1行，B 的 pack_added 1行；这些行 bizRelatedId 匹配各自 orderId，且本地对照无 scope 排除。三次非零单行对照均 MATCH_YUAN，支持当前租户/账户/接口版本的 CNY 元候选，不证明所有账号、所有费种、所有字段单位一致。A 的 pack_added 无行，报告 NO_ROWS_NOT_PROOF_ZERO，不认定实际0。费用归属、单位、交易唯一性最终标志仍 false。

历史 B 的 data.orderList[].packAddedServiceList 有1项，packAddedServiceId=int、serviceName=str、serviceFee=Decimal（有小数）；tailPackageForwarderPackAddedServiceFee=Decimal。不能据此证明历史服务费、订单费用明细、扣费流水三者金额相等；历史服务状态未知，不可当作当前可用目录。当前两类服务目录均为空，正常无服务提交路径独立于有服务路径；禁止自动恢复历史服务选择或推断无服务免费。基础费率不得由单一历史收费硬编码。精确金额解析支持 int、JSON decimal、文档 decimal string；拒绝 NaN、无效/溢出/未经确认超精度金额；保留原始十进制及单位证据，禁止 float 中间转换。币种和单位配置须按 canonical account、接口/字段、费种及合同版本绑定，变更则重新核实，不能覆盖原观察。

### 15.2 账户级读取、订单级候选（轻量化）

每账户单活有界同步，分页及日期窗口完整性核对，在内存暂存本轮数据并按已证实 account/customer/warehouse + remote orderId + type 归集两项精确金额；内存/页数/时长超限即停止，不留永久流水副本。P0 只处理能证明一个货代订单对应一个销售订单且无其他相关货代订单的单一归属；共享、拆包、多货代订单、跨账号/跨仓不明转人工，不自动覆盖完整订单成本。窗口、分页覆盖、归属、余额方向、单位及完整性为候选证据摘要，行数相同不证明一致性。重叠窗口不累加、不用金额哈希当流水 ID；部分页、空结果、旧任务返回、迟到/冲正不明不能覆盖已核实成本。两项候选原子 CAS 更新，按相同覆盖口径重新计算；覆盖范围变化无法比较时标待核。原值未知为 NULL；若没有权威无收费证据，不把缺项置0。UI 显示基础费、增值费、可核合计、同步时间、状态、差异/待核原因。

保留一行候选及必要摘要，不持久化每页、逐流水、费用快照历史、费用经济事项或独立有效成本账本。原始流水只在本轮有界内存中处理；需要追查时按批准范围重查货代。不自动拼接跨90天历史，不设计通用退款/冲正状态机，异常人工核实。现有人工确认入口及权限仍是有效成本唯一写入来源；直接采用候选须两项金额、归属和币种/单位经核实、候选状态允许确认；不完整候选只供查看，用户可独立填写核实后的完整人工总额，不能一键采用不完整候选。自动写入须 F6 独立验收。未证币种/单位的原始金额仅作标注候选，不进入利润。

### 15.3 F1–F12 最终收尾约束

F1/F7：Core store_id 可能因重连重建，需将稳定已验证官方卖家/站点/履约身份与旧本地 scope 建别名/冲突声明；同一外部实际身份不能因重新登记或 owner 变更自动取得新执行权。身份不可证即暂停，不绕过租户授权、不泄露跨主事实。B1 审计实际 Core 约束后冻结索引和锁序。

F2/F3：permit 与真正出站之间不存在原子跨系统事务。消费许可后即使撤权/停用，只能阻止新许可并尽力取消原请求；发送方无法证明无在途风险则保持 UNKNOWN。所有普通手工模式及自动模式均不得绕过同一许可，授权重放须先验证当前读取权限。

F4：P0 手工运单模式不依赖已授权1688 buyer 或已验证采购单 ID；允许使用人工确认的国内包裹/商品分配及唯一销售履约单元作为执行证据，不生成虚假采购行或供应商容量，未知采购成本不参与财务。采购行存在时才校验其容量，手工包裹仍需经确认商品数量、包裹关系和同一执行对象防重；不明共享/拆分阻断自动或真实写入。

F5/F6：B1 保留 Core 两个成本字段、人工写入口与利润确认，不建设新的财务投影体系。需要适配 N:M 采购时另审最小兼容写入；任何未确认费用仅候选。

F8/F9/F10：数量覆盖与一致性分别记录；缺证据保持 UNKNOWN。外部读取与数据库预算分段；费用只保留当前候选和最小摘要，不持久化原始流水。安全 claim 与必要履约证据不因普通清理、账号/店铺删除丢失。

F11/F12：单笔真实试点是独立限域、限次、显式授权的执行门禁，不要求先开启常规生产 Worker；试点通过后才评估常规人工提交启用。无服务模式不依赖非空目录；有服务模式需非空现行可用服务证据、明确价格/适用性、独立真实提交/回查试点。费用候选读取可独立于自动入账，后者仍 HOLD。A4 新订单身份/面单与1688授权继续独立补证。

### 15.4 当前门禁

费用及前序四轮31次只读请求成功，库存两轮14次成功，均0写入；六份原报告 PARTIAL 保持。V1.5/B1 V0.4 业务架构冻结，A4-INV 子阶段 CLOSED / PASS_WITH_LIMITATIONS。真实提交、自动费用生效、回调、生产迁移及正式编码仍 HOLD。

## 16. 仓库库存调用（负责人批准 P0 独立能力）

### 16.1 接口及权威边界

原始归档合同（[TMS API 文档](https://github.com/Fan6512/una-seller/blob/29f3a5459ca04479a36b6a9bae49223015e5f707/docs/reference/procurement/tms/2026-12-17/tms-api.md)）与[实际取证收口](https://github.com/Fan6512/una-seller/blob/498a76d53550528032e52a49f00a59b523368d6c/docs/reference/procurement/tms/2026-12-17/README.md) 分开解释。POST /customer/goods/fetch/search_goods_list：文档定义 goodsSkuOuterId/goodsSkuOuterIds、goodsClass=1、page/pageSize 及 skuList[]，实际样本未见可识别嵌套 SKU 目录，D1 不依赖 skuList。货品接口只作父货品基础资料来源。POST /customer/goods_sku_warehouse/fetch/search_goods_sku_warehouse_list：库存实际响应提供 goodsId、goodsSkuId、goodsSkuOuterId、仓库及数量；按 canonical account/customer 范围内 goodsId 唯一匹配父货品（12/12），物理键 canonical account+warehouseId+goodsSkuId；OuterId 仅请求/核验辅助，不声明全局唯一。仓+SKU精确过滤单样本通过；ID 无损兼容 JSON 整数/字符串并保存 TEXT，数量实际为整数样本，兼容文档字符串、严格非负整数，缺值/无行/未备货不得推零。availableStockNum 用于可用量；非零锁定/在途未获样本，分页计数完整不代表跨请求一致快照，仓库列表无 total。库存接口不是完整 SKU 目录。

第三个只读接口 POST /customer/goods_sku_warehouse/fetch/search_goods_sku_warehouse_log_list：90天单仓流水8/8范围及算术通过，2条OuterId为空；指定订单 bizNo/bizRelatedId 归因、业务过滤、锁定/出库与库存观察因果未证，仅在经独立合同验证后按需查询已证订单，不用一般流水自动释放预留。A4-INV 已 CLOSED，不开启 R3；未证事项在 D2 独立发货验收或相关实现 fixture 中保留。不得创建货品、调用库存写接口、调整刊登库存或全量同步日志；货小易为实际库存权威。实际样本覆盖范围内的读取合同优先于未验证的文档字段假设。

### 16.2 匹配、提醒及人工选择

复用现有商品库/同款组与刊登身份作候选；按已证官方 seller/site/logistic/item ID/variation 或可靠单规格身份关联具体销售 SKU，再映射库存接口已证 canonical HXY account + goodsSkuId，按账号/客户范围内 goodsId 唯一关联父货品，并核验请求用 OuterId、goodsClass=1、规格、单位/包装数量。实际 UNA Seller 商品绑定仍 NOT RUN；缺库存记录不是完整 SKU 目录或零库存证明。标题/图片/同款组只提供推荐，首次人工确认；跨店跨站同货品可共享已确认映射，但不能按 SKU 文本碰巧相等自动绑定。P0 仅 1:1 单位、整单单商品来源；多义、组合装、变化/失效映射暂停调用。订单行显示可用量、仓库、更新时间；不足、在途、预占、未知和过期分别提示，无匹配不冒充零库存。每仓单独展示，不将不同仓库的数量合为可选单仓数量。

按账号有界集中同步最新库存，订单列表只读取缓存；打开弹窗/确认库存发货前精确刷新目标仓 SKU。库存充足也不自动发货或采购；用户主动选择正常采购或仓库库存，后者明确仓库、SKU、数量及本次来源；普通采购不占仓库库存，保留现有路径。已有关联实际采购/在途/已代打包的订单不得直接切换来源，先人工确认供应链状态，已消费发送许可按 F2 处理。库存不足不自动补购，库存查询失败不影响独立正常采购。首版不做部分库存+部分采购混合发货。

### 16.3 提交防重及库存占用

库存模式与正常采购共用稳定 execution/claim、request、approval、attempt 与 F2 一次性发送权，来源切换不能生成第二执行身份。授权快照绑定已核实 SKU/仓/数量、映射 revision 及初始库存观察证据；库存观察独立于用户授权版本，正常刷新且实质条件不变、数量充足、审批仍有效时无需重新点击确认；映射、规格、仓、数量、货源或其他实质条件变化、库存不足则停止，重新确认后才能恢复。许可前仅在无副作用证据时可作废并释放；UNKNOWN 或已发送不得直接切换正常采购再发。提交 payload 复用 submit_platform_order_package，items[].goodsSkuList=[{goodsSkuOuterId,quantity}]，仅库存字段，不传采购/运单；保留原官方身份/面单/增值服务门禁。库存不代表已发货，仍需回查货代订单的 SKU、数量、仓库、状态及可验证锁定/扣减证据。

同一 canonical account+warehouse+goodsSkuId 的本地预留事务串行；在最终发送许可事务内重新取得库存容量及映射锁，使用最后一次成功、未过期且当前有效的精确库存观察，重新核算所有尚未反映在此观察中的本地占用。当前待发送任务的预留必须有效、未反映、数量等于批准数量 q；令 U_other 为其他未反映占用，则 availableStockNum >= U_other + q 才可消费 permit，不能再次扣本单 q，也不能只检查预留存在。数量不足、观察过期/失败/多义、映射失效一律零发送；刷新与提交版本竞争时有界重新核对，不绕过事务。所有未决占用通过独立 execution/allocation 持久记录，保存物理库存键、数量、状态及最小证据，不依赖可删缓存/映射/店铺/凭据 FK 或 TTL；重新授权、重建缓存时仍能查到并阻断超额调用。

本地预留不是远端锁定。未消费许可且确知未发可原子释放；发送中/UNKNOWN 保留执行防重和占用；已核实成功后，只有已证实特定订单/SKU/仓/数量的锁定或出库已反映到当前库存观察才可取消额外扣减，保留履约历史。按需查询 order_out_storage 是候选证据路径：先确认 bizNo 过滤及 bizRelatedId 的权威订单关联、完整页范围、数量方向、事件完成及观察因果顺序，再结合最新可用库存确认；仅总量变化、相同金额/数量、时间戳相近、订单已提交、日志为空均不够。出库事件不能单独证明先前锁定，也不保证库存接口已更新。后续若观察回退/因果不明，冻结相关 SKU 并保守恢复额外占用或人工核实，不让旧证明覆盖新风险；不得以库存反映证明解除 F2 未知提交防重。远端原子锁定/不足拒绝必须独立真实验证；本地锁无法排除妙手/仓库外部并发。缺权威证明仅保留读取/提醒，或阻断相关 SKU 新调用，不承诺自动释放。

映射确认、修改、失效、重新绑定与发送许可共用一致锁序及 revision CAS；保留旧映射身份或独立安全记录供已发送回查，不删除未决占用。最终同时验证 canonical account、仓库、goodsSkuId 与提交使用的 OuterId 唯一对应、商品类型、规格、单位、数量；不信任客户端覆盖 ID。修改发生在许可消费后不能宣称已阻止在途请求，按 F2 待核实，不再发送。

### 16.4 成本与验收

库存发货不是采购成本0。实际主线 0005_meli_order_purchases.sql 的 purchase_order_id NOT NULL 且 ^[0-9]{8,40}$，现有 API/校验也需兼容评审。B1 最小候选：在原订单级采购成本行明确区分采购关联与无采购号的已核实库存来源，仅对库存成本分支放宽采购号约束，仍由 Core 现有成本字段与统一入口维护；正常采购仍要求真实采购号，旧 API/客户端读写语义、expected/actual revision、迁移与回退须另审。未验收前只展示人工单位成本×已核数量候选或保留原人工成本/未知，绝不造采购号；无需新增库存会计或财务账本，不改变 FIN 算术、净额确认 Hash。打包费仍为 pack+pack_added。

A4-INV/INV-R2 已完成限定范围只读取证（§1/16.1），不再 R3；D1 读取、F 映射/提醒可独立验收。D2 先 mock/PG17 验证库存不足、最终刷新降至零、当前预留不重复扣、正常刷新不强制重批、两个订单抢最后一件、跨店共享、陈旧/缺失/错规格、映射并发失效、删除缓存/映射/店铺/凭据后 UNKNOWN 占用仍在、重复点击、取消/切换来源、出库事件与观察顺序、错误/空/多义日志、其他 ERP 竞争。真实库存发货单笔试点另批，核实货代原子锁定/拒绝、回查 SKU/数量、精确出库归因及扣减证据；无样本不阻断普通采购。不得为验证而重复开展 A4-INV。当前冻结仅设计，未执行真实写入。

## 17. INV-R1～R6 最终收尾追踪

| 发现 | 修订位置 | 当前裁决 |
|---|---|---|
| INV-R1 | §16.3 最终许可重新算量、刷新不改变实质授权 | 限定设计 PASS |
| INV-R2 | §4、§16.3 独立持久占用及删除保护 | 限定设计 PASS |
| INV-R3 | §6、§16.1/3 按需销售出库证据与因果门禁 | 限定设计 PASS；一般流水已取证，精确归因/因果 HOLD |
| INV-R4 | §16.3 映射 writer/permit 同锁同版本 | 限定设计 PASS |
| INV-R5 | §16.4 原采购成本行最小兼容候选 | 限定设计 PASS；列级/API 合同待 B1 审核 |
| INV-R6 / FINAL-R1 | §1/6/10/16 与 B1 §11 真实库存口径同步 | 限定设计 PASS；FINAL-R1 收口 |

V1.5 业务架构冻结；B1 V0.4 逻辑合同冻结，物理合同与实现门禁未通过。后续只收敛 B1A/B1B 必要物理细节，不重启 A4-INV、账单设计或未受影响模块；冻结记录见 PUR-01B-V1.5-FINAL-FREEZE.md。未批准真实提交、生产迁移、自动成本、回调或正式编码。
