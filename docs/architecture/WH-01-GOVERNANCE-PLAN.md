# WH-01 Webhook 治理 · A 阶段收尾与后续门禁

> 2026-12-16 · [Issue #281](https://github.com/Fan6512/una-seller/issues/281) · P1 治理专项（不是新增固定功能 ID）。复用 OPS-01、WH-03/04/05/06 和 OPS-03；REL-04、WB-06E/E1 独立门禁不变。

## 1. 当前状态与证据

WH-01A **AUDIT_COMPLETE / MEDIUM-HIGH**，报告级限定范围复审通过，不等于业务验收 PASS。依据[现场脱敏回执](https://github.com/Fan6512/una-seller/issues/281#issuecomment-7763406075)、提交给复审的完整报告及固定 main 源码。详细生产统计、配置、标识、原始证据仅保存受控位置，不纳入公开仓库。未独立重跑现场审计。

现有接收器支持持久化后 ACK、去重、任务合并、租约恢复、容量保护和订单/物流补偿；当前快照无积压。历史投递证据表明官方投递范围与本地解析/启用范围不一致，另有核心事件未匹配收据及回调超时样本，涉及资源均可关联业务投影，最终状态完整性未证明。索赔缺少同级补偿。当前完整订阅及暂停状态未知。

## 2. R1–R6 报告口径收尾

| ID | 修订口径 | 剩余验证 |
|---|---|---|
| R1 | 不承诺拒绝量降低 >99%，降幅为待测目标 | 订阅前后同口径观察 |
| R2 | missed_feeds 是有界历史投递样本，不是当前完整订阅/激活清单 | B1 DevCenter 只读证据 |
| R3 | 成功响应与新收据差值仅为重复接收估算 | B3 事务确认后的新收据/重复指标 |
| R4 | 样本 event_key 未匹配不等同于业务更新丢失；资源存在不证明最终完整 | C/D 事件级与资源级核验 |
| R5 | 499/408 未关联 Topic，不认定全部为核心通知或 Nginx 根因 | C 分层时序与隔离故障验证 |
| R6 | 0046 定义索赔操作回执；不以该表缺失证明 0038–0045 状态。固定 main 的 [Go Apply](../../backend/migrations/migrations.go) 顺序重放注册 SQL 至 0046（0037 缺号），会话 advisory lock，无逐版本账本写入；不排除外部记录 | REL-04 逐版本结构、部分应用、历史回执及重放门禁，不在 WH-01 迁移 |

报告修订不新增现场证据，实际订阅、超时根因与业务完整性仍待验证。

## 3. B1/B2 初步 Topic 策略（设计候选，非执行授权）

以下本地解析/启用依据现场回执与固定源码 [receiver.go](../../backend/internal/notifications/receiver.go)。正式策略必须以完整 DevCenter 清单、官方合同和业务用途核对为准。

| Topic | 解析 / 启用（审计基线） | 初步方向 / 门禁 |
|---|---|---|
| marketplace_orders | 支持 / 启用 | 保留；核心时效、补偿与 ACK 验证 |
| marketplace_shipments | 支持 / 启用 | 保留；同上 |
| marketplace_claims | 支持 / 启用 | 保留；D 独立验证发现与补偿 |
| marketplace_questions | 支持 / 禁用 | 保留候选；WH-04/CS-01 真实业务及权限验证 |
| marketplace_messages | 支持 / 禁用 | 保留候选；WH-04/CS-02 普通未读会话、免已读及权限验证 |
| marketplace_items | 支持非 CBT ID / 禁用 | 评估 Listing 增量和状态同步；不可直接启用或退订 |
| items | 不支持 / 禁用 | 核实 CBT/UP Family 身份及 PUB/WB-06 依赖；不可直接映射 |
| marketplace_item_competition | 不支持 / 禁用 | 优先评估退订，须证明无业务依赖 |
| marketplace_cbt_item_uptin | 不支持 / 禁用 | UP 迁移通知；优先评估 CBT 身份与 Family 变更，官方回调合同已见样例 |
| marketplace_price_suggestion | 页面历史名称；回调待映射 / 禁用 | 官方 JSON 示例为 price_suggestion；核对定价功能需求 |
| marketplace_orders_on_site | 不支持 / 禁用 | 订单站点主题候选；核对资源与身份合同，不直接映射到 marketplace_orders |
| fbm_stock_operations | 页面历史名称；回调待映射 / 禁用 | 官方履约库存示例为 marketplace_fbm_stock；按履约模式核对 |
| public_offers | 不支持 / 禁用 | 促销报价事件；业务依赖待核 |
| public_candidates | 不支持 / 禁用 | 促销候选事件；业务依赖待核 |
| user_products | 不支持 / 禁用 | UP 商品事件候选；核实 Global Selling 适用范围及真实合同 |
| user_products_families | 不支持 / 禁用 | Family 事件候选；核实 Global Selling 适用范围及真实合同 |
| other | 脱敏桶，非已识别 Topic | 先核实完整订阅；不得把桶当作实际主题或静默 ACK |

### B1 历史证据补充（2026-12-16）

恢复 2026-12-03 项目历史会话中的 DevCenter 核对摘要：记录列出上述 16 个一级主题（不含 other），但本轮未重新读取原始截图，历史逐项勾选/暂停及当前子主题状态未独立确认。作为历史候选基线，不是当前完整订阅证明。WH-01A 已证实其中 8 个主题存在历史投递；新增 8 个候选是否属于 other、各自流量及现行状态均 UNKNOWN。不得把日志桶按候选数量平均分摊。

[Global Selling 官方通知文档](https://global-selling.mercadolibre.com/devsite/receive-notifications?nocache=true) 给出 marketplace_cbt_item_uptin、price_suggestion、marketplace_fbm_stock 的 JSON 回调示例；页面显示标签与回调值须分列核实。官方文档证明合同样例，不证明本应用已订阅。完整现行页面、子主题/暂停及账户范围仍为 B1 门禁。

B1 取证：由已有权限的应用属主在 DevCenter 只读核对主题、激活/暂停状态及适用范围；仅保留脱敏证据，不保存凭据，不修改设置。没有权限或页面证据即 BLOCKED/PARTIAL。B2 对照实际订阅、官方路径/身份/资源约束、现有处理器、功能依赖、补偿及回滚；未知保留 UNKNOWN，不靠猜测别名或额外无界 GET。源端治理优先，不能把拒绝改 200；200 仅在现行安全合同满足后返回。B4 制定逐主题变更顺序、预检、核心保护、观察及恢复清单，B5 实际变更另批。

## 4. 调整后的路线与授权

| 阶段 | 内容 | 门禁 / 状态 |
|---|---|---|
| A | 只读审计及报告修订 | AUDIT_COMPLETE；本文与台账等待文档 PR 复审 |
| B1 | DevCenter 实际订阅只读核对 | 历史候选基线已恢复（PARTIAL）；当前页面证据待取得；不得修改 |
| B2 | Topic 策略设计 | 初步候选；完整清单及官方合同待核实，不是批准实施 |
| B3 | 最小可观测性补丁 | HOLD；事务成功后区分 accepted_new / accepted_duplicate；固定低基数 topic/reason，不记录原始 ID/payload，不改变 ACK |
| B4 | 逐主题订阅治理实施及回滚方案 | HOLD；方案独立评审 |
| B5 | 实际订阅调整 | HOLD；逐主题另批，不与 REL-04 同窗 |
| C | ACK/超时可靠性 | HOLD；隔离 PG17、断连、commit 结果未知、重投幂等、峰值与端到端时序；不盲调限流/超时 |
| D | 索赔补偿及漏通知核验 | HOLD；有界发现、只读官方查询及本地投影设计；禁止自动资金/纠纷操作，真实读写单独授权 |
| E | 日志聚合与监控 | HOLD；固定低基数聚合、保留故障证据，核对统计守恒与隐私 |
| F | 综合验收及独立生产发布 | HOLD；精确 HEAD CI、PG17 故障回归、回滚、真实观察及负责人审批分别完成 |

客户端健康展示后置。REL-04 继续遵守既有发布门禁；升级后补充核心自然通知、收据、投影、499/408、admission deadline、积压观察，不用 healthz 代替业务验收。

## 5. 停止边界

仅文档草案及 Issue 脱敏状态登记。无生产/平台变更、代码开发、迁移、重启、重放、Worker 启用、清理、合并或 OTA。完整订阅清单及后续实施待负责人明确批准与证据闭环。
