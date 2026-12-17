# PUR-01B · 采购履约联合架构设计 V1.0

日期：2026-12-17  
状态：DESIGN / HOLD，待负责人评审冻结。  
基线：main `9b210fe4503b77f77fbce005a3e0aea240b896d5`。  
范围：ORD-02/05/06、FIN-02A 成本事实、ARCH-OPT-07；不是实现、迁移、上线或外部写入授权。现有 WB-06、WH-PERF 与发布门禁不受本设计改变。

## 1. 证据与裁决

- [A2 公开脱敏报告](https://github.com/Fan6512/una-seller/blob/8dc2e8d833c8971d38c9f07495c946b8c57b984d/docs/reference/procurement/tms/2026-12-17/PUR-01A2-HXY-REPORT.public.json)：11/11 HTTP 200、业务 success，9 PASS/2 PARTIAL（无样本）。整体 PARTIAL。
- [A3 公开脱敏报告](https://github.com/Fan6512/una-seller/blob/0fb0864b6cb3ebfc83593e63080a5471bce09257/docs/reference/procurement/tms/2026-12-17/PUR-01A3-HXY-REPORT.public.json)：10/10 HTTP 200、业务 success；指定 BR 订单 B 在 wait_process 精确命中一条，用户确认来自妙手，店铺与国内运单本地比对 MATCH，采购号 NO_VALUE，Shipment 未提供，isAlibbServiceOrder=0，面单字段未返回；费用流水9条，关联0。待提交样本未提供。整体 PARTIAL。
- [原合同归档](https://github.com/Fan6512/una-seller/tree/29f3a5459ca04479a36b6a9bae49223015e5f707/docs/reference/procurement/tms/2026-12-17)；原始报告留在私有环境，公开副本剔除租户域名、精确时间、请求追踪 ID；不得提交凭据、买家信息、真实订单号、面单 URL 或原始响应。
- A2 待提交4行有前置 ID 和 trackingNo 字段，但未进行精确身份/运单层级比对；A3 六个 tab 实测外层均 data.orderList，空列表不等于错误。
- 21次真实只读请求的证据不构成写入验收、1688权限、妙手原始请求、物流事件语义或跨租户合同。A3 单样本支持优先国内运单模式，不证明所有订单都只传运单。
- [现有 1688 路线](1688-PURCHASE-INTEGRATION.md)、[Module V2](MODULE-ARCHITECTURE-V2.md)、[ARCH-OPT-01](../audit/ARCH-OPT-01-DATA-OWNERSHIP-AND-DEPENDENCY-AUDIT.md)、[FIN-02A](FIN-02A-EXPECTED-PROFIT.md)、[FEATURE-STATUS](../product/FEATURE-STATUS.md)、[现有实现](../../backend/internal/meli/order_purchase.go)。现行台账仍为 ORD-02 已合并待验收、ORD-05/06 暂缓；本设计不提前改台账状态。

## 2. 业务目标与范围

卖家在1688人工下单和付款；允许单笔采购、多笔采购、合并采购和供应商分批发货。UNA Seller 从现有订单工作台提供“提交代打包”：选择已授权仓库、输入采购订单号或国内运单；持久化计划；有权取得物流后按经确认的规则自动提交，持续查询货代状态，显示与官方 Shipment 独立的履约事实。

P0 可用闭环：单一销售订单/商品、已知国内快递公司及运单、唯一已授权目标仓库、已同步的货代平台订单、确认后提交、结果回查。无需1688授权即可研发隔离实现；生产写入必须单独批准。多商品同一包裹只在商品映射及完整性可证时支持。合单、拆单、共享国内包裹模型先覆盖，自动写入默认关闭至专项验收。后续 P1 1688买家查询/成本/分批物流，P2 自动跟踪/回调/费用对账。暂不建设采购一级菜单、采购付款、供应商自动下单、自动确认收货、库存备货、手工单自动创建、通用集成平台或新微服务；ORD-07 仍暂停。

## 3. 逻辑模块与数据所有权

保留单 Go 后端、PG17、Tauri/React/MV3。采购履约扩展拥有采购单/采购行、国内包裹、分配、货代账户与仓库目录、履约关联、执行任务及自身证据；Core 仍拥有授权、官方订单/Pack/Shipment、人工成本和财务确认。由装配层/用例协调，Provider DTO 不进入 Core 或 TS。可在后续评审确定最小 Go 包位置（候选 internal/procurement）；不机械移动 meli 既有代码。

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
| integration_account | owner + provider + account_id | 加密凭据引用、正式 origin、外部账号证据、授权版本、连接状态；不同买家/货代独立 |
| integration_shop_binding | account + platform + platformShopId + site + Core store/seller/logistic | 真实身份核实、授权版本；多义或未验证禁止执行 |
| warehouse_directory | account + warehouseId | 地址/联系人快照、观察时间、可用状态；旧人工地址不是仓库 ID |
| purchase_order / purchase_line | owner + buyer_account + provider purchase ID / line ID | 原始实际金额/币种/退款及证据；人工采购可独立存在，未知不编造 |
| domestic_package / package_line | buyer account + provider package ID，或内部 ID + carrier/tracking evidence | 多采购行与多个国内包裹；运单可重复或共享，不作全局唯一键 |
| order_purchase_allocation | scoped ML order/item + purchase line | N:M；quantity、分摊金额/币种、分摊规则版本及确认；完整性未知保留待分配 |
| fulfillment_plan / fulfillment_item | scoped official order/pack/shipment + HXY account + logical package + revision | 计划、目标仓库、提交前平台订单/包裹/商品 ID、国内来源；同一包裹单 active 执行 |
| fulfillment_source_allocation | plan item + domestic package/采购行 | 数量分配、共享包裹、交接证据；禁止重复分配超过已核实数量 |
| fulfillment_remote_binding | plan + remote order/orderItem ID | 提交后身份，前后快照与唯一性；一对多需证据，不猜测 |
| fulfillment_attempt / observation | plan revision + attempt ID；account + observation ID | 请求意图、指纹、租约 fencing、外部回执、回查证据及原因；不保存密钥 |
| cost_evidence / allocation | scope + source account + stable source fact ID + revision | 原币/单位、观察时间、关联置信度、去重及冲正；未验证不参与成本 |

物理表/列/索引名称和迁移序号留给 B1：先盘点最新迁移及 SQL；禁止现在抢占迁移编号。所有外部 ID 以 TEXT/Go string/TS string 传递，JSON number 以 UseNumber 或等价无损解析，拒绝小数/指数/失精 ID；不得把19位 ID 经过 float64 或 JS Number。金额使用 PostgreSQL NUMERIC/明确单位的精确十进制，原始未知金额保留 NULL，不把货代整数直接视为元或分。

数量分配：使用采购行/销售行可核实单位；一笔采购可覆盖多销售订单，一销售行可关联多个采购行和国内包裹。只有证据充分且总量守恒时自动分配；余量留未分配，不强制全部采购用于当前订单。禁止整单成本重复写入每个销售单；按显式确认的商品金额/数量分摊，折扣、国内运费、退款单独来源；舍入尾差确定性分配并保留分摊版本。共享快递关联不意味着仓库能识别每件数量；外部语义未确认前不能自动提交合单/拆单。

## 5. 旧数据兼容及迁移路线

当前 app.meli_order_purchases 为完整订单 scope 一行，SaveOrderPurchaseWithShipping 使用订单/授权锁及 updated_at CAS，保存采购号、CNY 成本、地址、运单；当前接口不发货。当前成本与 FIN-02A 读路径保持不变。
B1 获批后先建立加法式结构与兼容读取：旧行仍由原入口维护；仅在可证身份/分配时建立新关联，无法识别买家账号、仓库 ID、商品行则标 legacy_unresolved，不自动合并/生成执行任务。不得从订单级采购成本伪造采购行金额。新模型先 shadow/read-only，对账后另批切换有效成本来源；避免双写造成两个真相。切换设计须列举旧 API/UI、查询、财务/运营所有读取方、回滚和并发 CAS；旧数据不删，不降级人工成本，不把空置零。迁移在隔离 PG17 测试，RLS/权限基线与 Go owner 谓词都核对（不能以 RLS 替代授权），生产迁移另批。

## 6. 货小易真实合同与请求边界

已验证正式租户 origin + /api/open/developer_platform；仅 HTTPS 精确 origin，禁止重定向及任意 URL、私网/本地地址注入，控制出站及 DNS/代理策略；变更 origin 重新验证账户。AppKey/Secret 服务端加密保管、日志/CI/前端不输出；轮换不覆盖正在使用的第三方授权。签名 MD5(MD5(UTF8 body bytes)+Unix 秒 timestamp+Secret)，签名与发送同一字节，三头完整；文档限制300/min、pageSize<=100，实际预算保守、按账号/租户隔离。

只读白名单：get_customer_info、get_warehouse_list、get_account_platform_list、get_platform_and_site_info_list_map、search_order_page、consume_detail_list。get_logistics_list 未真实验证；不得将其直接当国内快递字典。业务结果 result=success 与 HTTP 同时检查；fail/reason、429、认证失败、解析错误、超时分别处理。真实 data.orderList、data.list、data.consumeDetailList；total int/string，ID int/string，null/空数组/缺字段区分，保留 env/version/requestLogId 私有证据。限制响应体、页数、时间窗，不因缺少字段丢掉旧可信事实。

平台 mercadolibre；站点实测 CBT/USD、MX/MXN、BR/BRL、CL/CLP、CO/COP、AR/ARS、PE/PEN 等。目录19唯一 site（重复条目需去重；币种冲突阻断），不代表店铺授权。MLM->MX、MLB->BR 等仅映射候选，先核对订单 scope 及 shop binding。isCb=1 作为已验证跨境筛选，不把 CBT 目录值当所有订单 site。

提交前：search_order_page 的 wait_submit 精确匹配当前平台号、店铺、站点、跨境类型、包裹、商品及仓库。A2 见前置 platformOrderId/platformOrderPackageId/platformOrderItemId，A4 需核对与官方 Shipment/商品行关系；不可把官方 ID 直接填入货小易内部 ID。检查全部状态防止已由妙手处理；部分提交/分页不完整/多义/订单取消/授权漂移一律 HOLD。外部变更竞态无法靠本地锁消除：按指定店铺/订单明确唯一执行方，不在妙手并行提交同一笔。

提交 P0 候选 POST /customer/order/operate/submit_platform_order_package：warehouseId, platformOrderId, isSubmitAlibbServiceOrder=0, packages[].platformOrderPackageId, items[].platformOrderItemId, items[].headPackages[].trackingNo/logisticsCompany。ID 使用文档要求字符串。无采购号模式/无库存/增值服务默认不提交；客户备注显式可选；不传 Shopee 字段或未经确认字段。提交响应仅 result/code/message/openapiReqId，不提供 orderId；必须回查。采购单号模式 purchaseOrderList 与 isSubmitAlibbServiceOrder=1 作为独立待验证能力，不能自动选择。国际面单不由 UNA 自动上传：提交 API 未定义面单字段，已同步平台订单的面单是否自动复用须 A4/D2 验证。manual_save_platform_order 有 waybillFilePath 但默认禁用，不能作为未找到订单的兜底写入。

提交后：A3 已提交记录含 orderId、orderItemId、platformPackageId、platformShopId、shopId、warehouseId、platformOrderSn；platformOrderId/platformOrderItemId 为 null。以提交前快照 + 已证实映射 + 商品/SKU/数量/国内包裹一致性建立 remote binding，不能仅靠订单号或金额。若无法唯一证明，needs_review。A3 国内物流路径 data.orderList[].items[].headPackages[]，顶层 trackingNo 单独作为货代返回的订单级运单（语义待证）；不推断仓库签收、国际已发或买家签收。

update_package_info：仅已提交未打包，使用 orderId/orderItemId，与提交 DTO 不同；追加/覆盖、部分签收及并发语义未知。P0 禁用自动修改，后续先读再 diff/人工确认/回查；禁止因第二包裹自动创建第二次代打包。close_order、restore_closed、reset_has_problem 仅人工经批准且逐订单结果回查；隔离不代表拦截或取消采购。真实取消优先阻止未发送计划，已发送/UNKNOWN 转人工，不自动撤销平台发货。

## 7. 自动化任务、外部不确定性与事务

采购同步与提交分开。候选状态机：

draft -> waiting_purchase_logistics（可选） -> ready_for_review -> ready -> dispatch_reserved -> dispatching -> acknowledged_pending_verify -> verified_submitted

旁路：blocked_identity / blocked_authorization / cancelled_before_dispatch / external_already_submitted / rejected_confirmed / outcome_unknown / needs_review。warehouse processStatus 与 ML orderStatus 为独立事实，不复用执行状态。手工模式用户确认前不自动发；1688自动模式须显式授权执行计划及范围，实际物流齐备、映射新鲜、未取消后才 ready。

- T1 短事务校验 owner、当前授权版本、计划 revision、活动 attempt 及取消状态；持久化唯一逻辑包裹 claim + 请求规范化指纹 + attempt intent；commit 确认后才可能出站。租约 token 单调 fencing，失效 worker 不得更新新结果。
- 出站前再次核对授权、平台状态、仓库和外部状态；若有冲突 HOLD。以 CAS 将 attempt 标 dispatching 并确认本地 commit；网络请求不占数据库连接或事务锁。进程在 dispatching 后任何崩溃都按未知处理，即使可能尚未发送。不能用租约到期自动再发。
- T2 短事务保存 HTTP/业务结果、回执与观察；响应 success 仅 acknowledged_pending_verify。网络/超时/异常/含糊失败/本地 commit 不确定 -> outcome_unknown；已知 commit 结果回查本地持久化凭据，不能重放远端写入。
- T3 有界只读回查所有适用 tab，核实目标订单、商品、仓库及国内包裹；匹配成功才 verified_submitted。外部已存在但无法证实由本次产生，单独标 external_already_submitted，禁止重复提交。空列表不是未写入证明，可能延迟、分页、状态变化或权限不足。无外部幂等合同前，未知结果不自动重试；需要人工核实及明确重新授权。仅确定请求未出站/明确无副作用拒绝且复查通过时才能按政策创建新 attempt。
- 防重不能保证跨系统 exactly-once；使用 DB 唯一活动计划/attempt、scope/包裹唯一性、request_id replay（相同请求返回原结果，异 payload 冲突）、外部前置查验和回查。竞争 UI、重复点击、双 worker、崩溃、取消、授权撤销、妙手同时提交均纳入测试。未知状态不因时间过长自动清除。

## 8. 调度及与 WH-PERF 的资源隔离

同一进程共享可取消生命周期；采购 worker 启用默认 false。读取与写入分别限额、账号公平调度、有界队列，低并发优先；生产参数由隔离压力测试决定，不固定照搬 A2/A3 测试参数。账号级/租户级合并限流低于300/min，未知共享配额按更保守值，429 遵循 Retry-After/冷却；读失败可有界退避，写未知只回查。后台优先级低于官方履约/关键订单入口。
不在数据库事务内访问外部 API，不在等待全局锁时长期占用连接，不复用 webhook admission guard/slot。预算覆盖 SQL 并发、事务时间、连接池占用、HTTP 并发、每轮工作量；以实际主线 WH-PERF/WB-06 调度与资源合同为准，接线前复核开放 PR 和主线。启停/重启恢复、排队公平、provider 慢/429/断网不能阻塞官方订单、售后、webhook、复制。监控只用 bounded label：provider、operation、result class、stage、queue age、lease recovery、unknown；订单号等不作指标 label。

Webhook：回调合同尚未完整，先 polling；后续签名/来源/重放窗口/ACK/retry/事件唯一标识取证后再启用单独路由与接收策略。先持久化可验证收据后 ACK；回调仅提示回查，旧事件不能覆盖新观察，不直接写官方状态或成本。用户现有订阅 URL 暂不修改；单地址与妙手兼容性单独验收。

## 9. 财务及状态投影

实际1688采购金额、国内运费、退款、货代费用各自持久化来源/原币/原单位/观察时间/版本/归属完整性；订单上的 currency BRL 是销售币种，不证明货代账单币种。A3 tailPackageCostFeeDetail 六字段为整数，9条消费流水无候选匹配，金额单位、费用包含关系、流水唯一 ID、冲正/共享归属未知。先只读显示候选，不自动计入利润；对照已完成订单和货代账单确认 bizRelatedId 的 ID 维度、单位、币种、实际扣款及稳定去重键。余额算术相符并不证明这些语义。
FIN-02A 保持唯一利润入口及订单日锁定汇率，不重复扣净回款已含费用。人工成本优先且不被自动覆盖；独立来源差异显式标记；无确认或分摊不完整则未知，人工确认零才为0。已确认费用和账单流水不能双扣；退款/冲正、分摊变更均生成版本化事实，不伪造已结算或实际到账。FIN-02B/OPS 汇总口径不变。产品组参考采购价不作为实际采购成本。

UI 独立显示：采购（待关联/待发货/物流已知）、货代提交（未提交/待核实/已提交/异常）、仓库（有证据才显示签收/打包/交运）、ML 官方物流（现有 ORD-04）。仅用真实事件，不把 wait_process 当已打包。失败/缺失显示上次可信值+时间/原因。订单详情保留手工关联；提交弹窗显示仓库、商品、采购来源与国内运单，确认后异步显示结果；不把 HTTP 接受当已履约。不新增一级菜单。批量入口在单件闭环验收后评估，不提前启用。

## 10. 研发阶段与门禁

| 阶段 | 交付 | 退出条件 / 阻断 |
|---|---|---|
| A4 | 自然新订单，提交前只读取证；B完成后账单补证 | 完整店铺/站点/Shipment/商品/包裹匹配；无样本 NOT RUN；不取消旧订单造样本 |
| B0 | 本设计 V1.0 | 独立复审 + 负责人冻结；不含实现 |
| B1 | 精确 schema/事务/授权合同、旧数据兼容及冲突清单 | 最新 main、迁移顺序、既有读写路径与成本归属审计；单独批准 |
| D1 | HXY 最小只读 adapter + 合成 fixture | 签名向量、URL/重定向/秘密安全、真实类型合同、分页/错误、scope；精确 HEAD CI；默认未接生产 |
| D2 | 国内运单模式的任务/提交/回查，先模拟 | 并发/崩溃/UNKNOWN、外部已存在、跨店、取消、状态漂移；A4身份门禁及真实写入授权前不能试点 |
| C1/C2 | 1688合法买家授权和单笔真实采购只读、后续物流同步 | 正式 method/权限/token/金额/物流/退款实证；不阻断 D1；未授权不自动查询 |
| E | 有界任务与自动提交策略 | 1688/货代证据、单一执行方、恢复和资源隔离门禁 |
| F | 订单工作台接线 | 模拟工作流、错误/未知、类型与桌面构建；关键发布原生验证 |
| G | 费用对账、单笔真实试点、发布 | 单独生产写入批准、限定一订单一店一站点、实际仓库交运/面单证据、费用单位/去重、回退方案；不上线自动批量 |

设计可在 A4 等待期间继续；D1 可在 B1 审核后先只读研发，C 独立取证，但避免同一迁移、Worker、CI 文件并行写入。D2 先隔离不连生产；真实代打包权限尚未通过。真实试点不是当前批准范围。若任何共享包裹、面单、费用或未知结果门禁失败，维持对应能力关闭；不以一次绿 CI 消除缺失证据。

## 11. 验收矩阵与安全回退

Go 单元：签名 UTF8/空体/序列化一致性，19位 ID、null/缺字段、int/string total、状态/字段路径、未知分类、金额精度。合成 HTTP：成功/业务失败/401/403/429/超时/响应丢失/重定向/异常 JSON/分页、已存在远端订单、异租户、外部状态竞态。PG17 集成：完整 owner/store/site/logistic/seller、外部账号绑定、共享采购/包裹数量守恒、CAS/并发/唯一键、租约 fencing、崩溃与提交不确定性、迁移重跑、旧成本/未知值保留、退款与分摊、读模型无越权。负向证明：未启用/无授权/身份不唯一/未知写入时真实写入调用为0；不记录密钥、原始订单/面单。隔离压力测试：复核现行官方 webhook/单件复制等门禁与连接池，记录基线及差异，不降低既有门禁；实际执行与跳过项、精确 HEAD、独立复审都入证据。React/TS/Vite 及实际关键发布 Windows 原生验收按现有标准。
停用时关闭新任务认领/外部写入，保留 UNKNOWN 和既有历史，只读与官方订单/财务继续；等待在途有界结束，不盲重试。回退代码不删除新证据或恢复旧自动发送；Schema 向后兼容、生产回滚/迁移独立批准。

## 12. 开放决策及负责人审批

P0：A4 待提交前置 ID 与官方 Shipment/商品唯一对应；同一货代订单的面单实际复用；提交结果与回查、远端重复/部分提交/修改合同；当前账号真实写入权限；与妙手互斥执行；新模型兼容旧采购/财务。P1：1688官方服务模式、采购金额/退款、共享包裹分配、回调、费用关联/单位/流水 ID。P2：备货/库存、批量执行及其他 Provider。
本版建议：先冻结 B0，再单独批准 B1/D1；A4 自然样本等待期间不阻断设计。未执行独立复审、CI、数据库迁移、真实写入或生产部署；未改变 FEATURE-STATUS。所有表名、状态、限额与 API 路由设计均为提案，不宣称已运行。
