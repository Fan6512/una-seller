# WH-01 Webhook 治理 · A 阶段收尾与后续门禁

> 2026-12-16 · [Issue #281](https://github.com/Fan6512/una-seller/issues/281) · P1 治理专项（不是新增固定功能 ID）。复用 OPS-01、WH-03/04/05/06 和 OPS-03；REL-04、WB-06E/E1 独立门禁不变。

## 1. 当前状态与证据

WH-01A **AUDIT_COMPLETE / MEDIUM-HIGH**，报告级限定范围复审通过，不等于业务验收 PASS。依据[现场脱敏回执](https://github.com/Fan6512/una-seller/issues/281#issuecomment-7763406075)、提交给复审的完整报告及固定 main 源码。详细生产统计、配置、标识、原始证据仅保存受控位置，不纳入公开仓库。未独立重跑现场审计。

现有接收器支持持久化后 ACK、去重、任务合并、租约恢复、容量保护和订单/物流补偿；当前快照无积压。历史投递证据表明官方投递范围与本地解析/启用范围不一致，另有核心事件未匹配收据及回调超时样本，涉及资源均可关联业务投影，最终状态完整性未证明。索赔缺少同级补偿。当前页面可见订阅已由 F1 核实；独立投递暂停状态未知。

## 2. R1–R6 报告口径收尾

| ID | 修订口径 | 剩余验证 |
|---|---|---|
| R1 | 不承诺拒绝量降低 >99%，降幅为待测目标 | 订阅前后同口径观察 |
| R2 | missed_feeds 是有界历史投递样本，不是当前完整订阅/激活清单 | F1 页面可见范围已核实；独立投递暂停 UNKNOWN |
| R3 | 成功响应与新收据差值仅为重复接收估算 | B3 事务确认后的新收据/重复指标 |
| R4 | 样本 event_key 未匹配不等同于业务更新丢失；资源存在不证明最终完整 | C/D 事件级与资源级核验 |
| R5 | 499/408 未关联 Topic，不认定全部为核心通知或 Nginx 根因 | C 分层时序与隔离故障验证 |
| R6 | 0046 定义索赔操作回执；不以该表缺失证明 0038–0045 状态。固定 main 的 [Go Apply](../../backend/migrations/migrations.go) 顺序重放注册 SQL 至 0046（0037 缺号），会话 advisory lock，无逐版本账本写入；不排除外部记录 | REL-04 逐版本结构、部分应用、历史回执及重放门禁，不在 WH-01 迁移 |

A 报告修订不新增 A 现场证据；B1 已核实页面订阅，超时根因、实际投递状态与业务完整性仍待验证。

## 3. B1/B2 联合审计（2026-12-16；设计候选，不是实施授权）

裁决：**B1 PASS（页面可见范围） / B2 DESK_REVIEW_COMPLETE / FIELD_REVIEW_COMPLETE_WITH_LIMITATIONS**。据[现场 F1–F3 脱敏回执](https://github.com/Fan6512/una-seller/issues/281#issuecomment-7764854743)及提交复审的完整报告，F1 PASS、F2/F3 PARTIAL；报告级限定复审通过，未独立重跑现场采集。16 个一级主题及展开 25 项现行全部勾选，与历史基线一致；平台独立暂停及精确 grants 未知。逐主题设计可以收口，实际启用/退订所需证据仍按阶段阻断。未新增生产平台 API 请求；B3 研发已单独授权（#284），B3 发布与 B4+ HOLD。

固定源码基线 `79af999286130bf290636a3662a5314b4a1a1610`；文档核查日期同上。官方资料：[通知总合同](https://global-selling.mercadolibre.com/devsite/receive-notifications?nocache=true)、[UPTIN](https://global-selling.mercadolibre.com/devsite/uptin-migration)、[问答](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling)、[免已读消息](https://global-selling.mercadolibre.com/devsite/manage-sales-global-selling/pending-messages-gs)、[索赔](https://global-selling.mercadolibre.com/devsite/manage-claims)、[履约库存](https://global-selling.mercadolibre.com/devsite/manage-sales-global-selling/fulfillment-stock-gs)、[促销](https://global-selling.mercadolibre.com/devsite/manage-promotions-gs)。官方样例是合同证据，不是本应用生产实测；文档自身有不一致/缺字段，不能当作放宽校验依据。

### 3.1 逐主题合同及决策

表中“支持”指现有 parser + handler + DB 允许的资源型；前三项生产启用，其余均禁用。GET 路径中的 ID 为占位符，不能直接跟随任意通知 URL。

| 现行 DevCenter 标签（F1 已勾选） | 官方 JSON topic / 资源（必要时区分 GET） | 现有能力 | 业务归属与建议 |
|---|---|---|---|
| marketplace_orders | marketplace_orders · /marketplace/orders/{id} | 支持 | WH-03/OPS-03；保留 |
| marketplace_shipments | marketplace_shipments · /marketplace/shipments/{id} | 支持 | WH-03/OPS-03；保留 |
| marketplace_claims | marketplace_claims · /marketplace/claims/{id}；现有 GET /marketplace/v2/claims/{id} | 支持 | WH-05/CS-03/05；保留，D 有界发现；Model 6 授权限制 |
| marketplace_questions | marketplace_questions · /marketplace/questions/{id} | 支持、未启用 | WH-04/CS-01；先证授权与自然样本，Model 6 403 不绕过 |
| marketplace_messages | marketplace_messages · /marketplace/messages/{id} | 支持、未启用 | WH-04/CS-02；会话同步独立开关和免已读实证；不开回复 |
| marketplace_items | marketplace_items · /marketplace/items/{siteItem} | 支持非 CBT ID、未启用；仅状态投影 | WH-05/PUB-06B；优先研发增量同步，容量隔离后启用 |
| items | items · /items/{CBT} | 不支持 | PUB-06B/PUB-07/WB-06 来源身份；独立父级验证，不并入站点商品 |
| marketplace_cbt_item_uptin | 通知总文档 marketplace_cbt_item_uptin；UPTIN 专文 up_migration；/marketplace/items/{CBT}/migration_live_listing | 不支持 | WB-06 现有迁移读回可复用；两种别名实测待核，保留价值 |
| user_products | marketplace_user_products · /user-products/{UP}；GET /marketplace/user_products/{UP} | 不支持 | PUB-06B/07、WB-06；created/updated/purged，先核身份与 siteless/站点 ID 差异 |
| user_products_families | marketplace_user_products_families · /sites/{site}/user-products-families/{family}；文档 GET /user-products-families/{family} | 不支持 | PUB-07/WB-06；页面 created/updated/purged/family_tasks/families_members；实际 actions 待核，先核站点及资源归属 |
| marketplace_orders_on_site | marketplace_orders_on_site · /marketplace/orders/{id} | 不支持 | 官方限定 On-Site Integration；确认业务模式不适用后优先退订候选，不自动等价普通订单 |
| marketplace_price_suggestion | price_suggestion · /marketplace/benchmarks/items/{id}/details | 不支持 | PUB-04 定价参考候选，非 automation 状态证据；未立项可退订候选 |
| fbm_stock_operations | marketplace_fbm_stock · /marketplace/stock/fulfillment/operations/{id} | 不支持 | 确认所有授权店铺履约模式；无 FBM 才列退订候选 |
| marketplace_item_competition | marketplace_item_competition（A 实测） · /items/{id}/price_to_win | 不支持 | 官方墨西哥适用；未见已登记竞争处理模块，优先退订候选 |
| public_offers | public_offers · /seller-promotions/promotions/offer/{offer}/{user}；GET /marketplace/seller-promotions/promotions/offer/{offer}/{user} | 不支持 | 促销事件，未见现行处理模块，优先退订候选 |
| public_candidates | public_candidates · /seller-promotions/promotions/candidate/{candidate}/{user}；GET 路径需按促销专文核实 | 不支持 | 同上；官方示例存在拼写差异，不直接解析 |
| other | 日志折叠桶，非 Topic | 不支持 | 不将所有未知事件判无用，不输出原始 payload，不静默 ACK |

### 3.2 源码发现与业务依赖

- [receiver.go](../../backend/internal/notifications/receiver.go) 35–55/93–102/124–180/218–275：只有六主题路径及资源校验；CBT 被排除在 marketplace_items 外；安全日志只识别六主题加 items/competition；仅解析 _id、received 等固定字段，缺 _id 才用 received 的时间哈希；没有 actions、id 或 attempts 的业务解析。应用 ID、用户、路径及时间均需验证。新增白名单用于观测不等于支持接收。
- [activation.go](../../backend/internal/notifications/activation.go) 11–23、[worker.go](../../backend/internal/notifications/worker.go) 96–150、[main.go](../../backend/cmd/api/main.go) 280–324、[order_notifications.go](../../backend/internal/meli/order_notifications.go) 19–29：显式启用与六个注册 handler 一致；Worker 硬编码六主题，单消费者每秒最多认领一次。新增主题不能仅改 env 或 parser。[0017](../../backend/migrations/0017_meli_status_notifications.sql) 在 inbox/jobs 中以 CHECK 限制六主题资源 ID，新增类型需独立评估兼容迁移与旧二进制回滚。
- [postgres.go](../../backend/internal/notifications/postgres.go) 67–94/204–274：scope 唯一、事务锁、收据和任务同事务；SQL 已计算 duplicate，却统一返回 accepted，COMMIT 成功后才记录 committed。B3 应返回有类型的 new/duplicate 结果，在确定提交后计数；未知提交不得报成功；不增加一次查询、不改变 ACK、replay/compensation 语义。B3 先扩固定低基数观测标签（仅已知 Topic 名称及文档别名，actions 延后专项核验），未知仍 other；不接收/持久化新主题，不记录原始 ID、URL、正文或 arbitrary topic。
- [status_notifications.go](../../backend/internal/meli/status_notifications.go) 216–306：claims GET v2 详情与本地索赔投影，items 仅写 meli_item_notifications（状态/价格/数量等），不是 PUB-06B 的 listing 刷新。启用商品主题前须接通增量消费者、删除/关闭状态核验、父子映射和旧快照保护。PUB-06A 初始化与原补偿不移除，见[台账](../product/FEATURE-STATUS.md) PUB-01/06/06A/06B/07。
- [customer_notifications.go](../../backend/internal/meli/customer_notifications.go) 224–274 与 [WH-04 设计](WH-04-CUSTOMER-NOTIFICATIONS.md)：关闭会话同步时先进入 Deferred，不读平台；当前候选包读取始终 mark_as_read=false，需真实普通未读会话验证，不能用索赔读取替代。401/403 分类与权限退避保留；禁止自动回复。
- [compensation.go](../../backend/internal/notifications/compensation.go) 19–118：订单/物流 30/60 分钟补偿，无索赔发现。D 候选使用官方 /marketplace/v2/claims/search 按授权 seller 与状态有界分页，核查角色/期限，复用只读投影；具体权限/分页/窗口待验证，禁用自动调解退款回复。
- [WB-06 合同](WB-06D-3.4A-DATA-MODEL-TRANSACTIONS.md) §2：OwnProduct 为账号级独立副本；通知只触发来源平台事实重新验证，不能回写独立商品、已封存批次、自动刊登或凭事件建立永久身份。UPTIN 必须经实际 migration 状态、activation、成员映射和读取证明。
- [PUB-04 价格保护](PUB-04-PRICE-AUTOMATION-PROTECTION-20261214.md)：价格建议不能替代即时 automation GET，不能驱动自动 PUT。对 price_to_win、seller-promotions、fulfillment stock、On-Site Integration 的仓库定向检索未找到现有专用业务处理器（price_to_win 仅见接收器测试；检索不是绝对不存在证明）；退订须确认跨店铺业务依赖、应用级使用范围。

### 3.3 新发现及硬门禁

1. UPTIN 两份官方文档使用不同 topic，UP/Family 官方示例用 id 而非 _id 且含 actions（实际回调未知）；促销示例有 recieved 拼写，FBM 示例缺 application_id/received，不能因样例不完整放松安全检查。固定白名单识别、现场样本与隔离合同测试后再实现，禁止通用 URL GET 或把站点/父商品/UP/Family 混同。
2. 现有全局 20,000 收据/任务上限、普通收据 7 天保留、单消费者与共享读取限流：高频商品通知可能耗尽核心容量。A 的拒绝计数不是唯一事件数或 GET 数；不能据此声称真实容量不足或足够。任何商品启用前必须隔离核心容量/调度配额（设计比较预留容量、加权公平及资源合并，不预选架构），验证 core P95/P99、500ms ACK、队列年龄、容量/429 与故障恢复，禁止加大容量代替验证。复用 PG，不引入新基础设施。
3. 新旧 event_id、actions、purged/404/206、迁移中/已完成、父子 ID/跨站点/授权漂移、乱序重投、回滚与死信必须有各自测试；未验证的 purged/404 不删除本地商品或覆盖资料。
4. 优先顺序：核心三主题保持；B3 只观测；C/D 核心可靠性与索赔；客服按单主题验收；PUB-06B 接管商品类增量设计与容量隔离；无需求主题由 B4 单独提出退订；B5 按应用级影响与回滚批准执行。E/F 保留独立门禁；无实际订阅修改。不得把启用全部主题或降低 400/503 作为成功目标。

### 3.4 F1–F3 现场复审收尾

- F1 PASS：2026-12-16 页面可见 16 个一级/25 个扁平订阅项全勾选，无主题新增减少，Callback 一致，页面未显示禁用/阻断。On-Site 子选项 mlm/mlc/mlb/mco；UP created/updated/purged；Family created/updated/purged/family_tasks/families_members。页面不证明独立投递暂停、真实 API grants 或应用认证含义；原始 need_authorization 字段语义 UNKNOWN。
- F2 PARTIAL：生产连接及站点映射可核，现行本地业务均 remote、无 fulfillment 投影；不以此否定 On-Site/FBM 平台适用性。Model 6、逐店授权、真实端点权限与外部运营依赖仍未知；竞争、价格建议、促销未见本地业务依赖。
- F3 PARTIAL：复用 A 的 8 主题 missed_feeds 首屏历史样本；字段并集含 _id/actions/application_id/user_id/received/attempts，未出现 id，首条 actions 为空，非空枚举未知。不是逐条字段存在性证明，也非实时 payload；竞争样本路径 /marketplace/resource/items/{siteItem} 与文档示例不同。其余 8 组（9 个候选名称）缺样本，other 分布 UNKNOWN。
- 现场报告级复审认可上述范围；原始材料不公开，未独立重跑。F2/F3 未知按启用/退订对象分别阻断，不要求所有样本齐备才进行纯观测研发。禁止额外平台请求预算自动续期。

### 3.5 最小 B3 研发门禁（#284；发布 HOLD）

B3 仅观测、不扩接收范围：固定 topic 字符串枚举含已知文档别名，未知归 other；不解析任意 actions、不输出原始 ID/资源/正文/凭据；actions 合同留对应功能专项。复用现有 admission SQL 的 duplicate 判定，在成功 COMMIT 后区分新收据和重复收据，事务未确认不得计为成功；保留既有错误分类，不把所有超时或提交错误直接标为 commit_unknown。无额外数据库查询、迁移、外部 API、ACK/授权/去重/重试/Worker 行为变化。固定源码回归覆盖原六主题、未支持/未启用主题、未知及恶意 topic、重复、容量、scope、事务回滚及提交未知；隔离 PG17 验证实际持久化与 HTTP 状态，精确 HEAD CI 与独立复审。负责人已授权 [#284](https://github.com/Fan6512/una-seller/pull/284) 独立研发及 F1–F4 整改，生产观测必须另行发布授权，不混 REL-04。

F2 的 On-Site/FBM 与人工/外部依赖归 B4，实际客服权限及免已读归 WH-04/CS，索赔权限与发现归 D；F3 新商品主题合同归 PUB-06B/WB-06，other 真实分布归 B3 后获批观测。六个退订候选按业务逐项确认，不要求取得无意接入主题的完整解析合同才设计退订；保留核心三主题及商品/客服研发价值，不批准任何实际调整。

### 3.6 B3 F1–F4 整改及统计合同（2026-12-16，候选待 CI）

依据 [#284 复审](https://github.com/Fan6512/una-seller/pull/284#pullrequestreview-6368706609) 及负责人授权，F1–F4 全部在原 Draft 内完成研发候选，不新增业务功能或发布授权。

**F1：成功观测与 ACK 隔离。** [receipt_observations.go](../../backend/internal/notifications/receipt_observations.go) 使用每 live receiver 一套固定原子计数器（六个已支持主题 + other，每项 new/duplicate）；仅在确认 COMMIT 成功后累加。快速成功不输出逐条日志；历史 >=200ms 慢成功诊断保留固定 64 项非阻塞缓冲，满时舍弃该诊断并累计 slow_dropped_total，不影响成功计数。API 入口只启动一个独立周期 reporter（独立 logger mutex），每分钟尝试输出累计快照并处理慢诊断；不在接收槽内等待日志、不逐请求创建 goroutine、不增加 DB 查询或迁移，不改 Worker 调度/启用、状态码、400ms 预算、容量、scope 或 SQL DML。旧有拒绝/失败同步日志路径仍保留；系统级日志阻塞对这些旧路径的治理留 C/E，不能宣称全部日志路径已隔离。Reporter 阻塞不会扩大缓冲或停止成功计数，无法保证立即退出或最终输出，生产 journal 背压实测是独立发布门禁。

**F2：验收证据。** [CI](../../.github/workflows/ci.yml) 专项要求六个指定顶层用例在 Race 下逐项通过、零跳过，包括计数并发/溢出、输出错误、实际 PG17 确定性提交回滚及阻塞 Writer 的真实 HTTP 新/重复/慢成功；既有 ACKAndCapacity 同口径 96+96 请求、并发 6，候选与 PR base 均以 verbose 模式记录 P50/P95/P99/max，要求 max <500ms、原容量/权限/generation 约束成立。候选额外核对新/重复计数与入库及满载拒绝。基线与候选分别使用测试守卫创建的隔离数据库，不使用生产连接。实际精确 HEAD CI、性能值及最小增量复审尚待完成；不以测试定义替代实际执行证据，真实网络断连导致的未知提交仍归 C。

**F3：统计合同。**

| 输出 | 意义及限制 |
|---|---|
| notification committed_receipts schema=wh01b3_v1 | 每分钟尝试输出一行，固定 Topic 字段；epoch_unix_ns 为观测实例启动时间，uptime_ms 单调运行时长，用于同实例窗口分组 |
| {topic}_accepted_new_total / {topic}_accepted_duplicate_total | 从实例启动累计、确认提交的 live 入队尝试分类；不是全局唯一事件数、当前 inbox 行数或平台收到的 HTTP 200；补偿/replay 不计 |
| slow_pending / slow_dropped_total | 固定 64 项慢诊断缓冲的当前长度及累计溢出数；丢慢诊断不丢原子成功计数 |
| output_errors_total | reporter 已知的累计 Writer 返回错误；日志系统下游静默丢失、阻塞或进程异常退出不一定可见 |
| notification admission outcome=committed ... sample=slow | 仅慢成功抽样诊断，非成功计数来源；原失败日志仍按旧分类，不从该行计算成功总量 |

快照各原子字段单独读取，非跨字段瞬时事务；只在同 epoch 内对累计值做差，禁止跨重启直接相减。后续成功快照可覆盖同 epoch 的已知失败输出区间；重启/异常退出前未输出的尾部计数、缓冲中诊断可能丢失。快照缺失或长期不更新标记观测缺口，不按零流量处理；无无损账本承诺。新版本与旧版（成功日志仅 >=200ms 抽样）不可直接同比，按版本与时间窗分段，与 Nginx HTTP 200、499/408 及收据独立对照；不记录原始资源 ID、正文、凭据或任意 Topic。

**F4：固定观测标签证据核对。** 复用 §3.1 官方合同、§3.4 F1 当前页面和 F3 历史字段摘要；未新增生产平台请求。原 8 个标签保留；下列 13 个新增字符串覆盖 8 个一级主题及 5 个候选回调名称，合计 21 个固定标签 + other。名称精确匹配；不自动拼接站点/动作或做别名归一，不扩大 parser/activation。

| 当前 DevCenter 一级标签（F1 已勾选） | 另一个文档回调名称（B2） |
|---|---|
| marketplace_cbt_item_uptin | up_migration（UPTIN 专文；与通知总文档差异） |
| user_products | marketplace_user_products |
| user_products_families | marketplace_user_products_families |
| marketplace_price_suggestion | price_suggestion |
| fbm_stock_operations | marketplace_fbm_stock |
| marketplace_orders_on_site | 同名；4 个站点子选项不是新增已确认 JSON Topic |
| public_offers | 同名候选 |
| public_candidates | 同名候选 |

上述 8 组真实生产回调均无现场样本，继续 UNKNOWN；名称核对不是实时合同验证或接收授权。items 与 marketplace_item_competition 为原有观测标签，并非本次新增；B3 测试共覆盖 15 个仅观测而不允许接收的标签。

## 4. 调整后的路线与授权

| 阶段 | 内容 | 门禁 / 状态 |
|---|---|---|
| A | 只读审计及报告修订 | AUDIT_COMPLETE；#282 已合并，文档 CI PASS |
| B1 | DevCenter 实际订阅只读核对 | PASS（页面可见范围）；独立暂停/grants UNKNOWN |
| B2 | Topic 策略设计 | DESK_REVIEW_COMPLETE / FIELD_REVIEW_COMPLETE_WITH_LIMITATIONS；F2/F3 PARTIAL，分阶段阻断，不批准实施 |
| B3 | 最小可观测性补丁 | #284 Draft，F1–F4 研发候选；待精确 HEAD CI/最小增量复审/合并审批；生产发布 HOLD |
| B4 | 逐主题订阅治理实施及回滚方案 | HOLD；方案独立评审 |
| B5 | 实际订阅调整 | HOLD；逐主题另批，不与 REL-04 同窗 |
| C | ACK/超时可靠性 | HOLD；隔离 PG17、断连、commit 结果未知、重投幂等、峰值与端到端时序；不盲调限流/超时 |
| D | 索赔补偿及漏通知核验 | HOLD；有界发现、只读官方查询及本地投影设计；禁止自动资金/纠纷操作，真实读写单独授权 |
| E | 日志聚合与监控 | HOLD；固定低基数聚合、保留故障证据，核对统计守恒与隐私 |
| F | 综合验收及独立生产发布 | HOLD；精确 HEAD CI、PG17 故障回归、回滚、真实观察及负责人审批分别完成 |

客户端健康展示后置。REL-04 继续遵守既有发布门禁；升级后补充核心自然通知、收据、投影、499/408、admission deadline、积压观察，不用 healthz 代替业务验收。

## 5. 停止边界

A/B1/B2 文档已合并；#284 仅获批 B3 研发及 F1–F4 整改，不授权合并、生产部署、平台变更、迁移、重启、重放、Worker 启用、清理或 OTA。B4+ 研发与各生产操作仍待负责人独立批准与证据闭环。
