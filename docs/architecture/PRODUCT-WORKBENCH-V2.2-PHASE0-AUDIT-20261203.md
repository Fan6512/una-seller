# UNA Seller 商品工作台 V2.2 · 阶段 0 只读审计

> 审计日期：2026-12-03（北京时间）
> 审计基线：main @ 9a90c5a57e643fe2841fc34775421fe6b6288aaa
> 审计方式：当前 HEAD 静态代码、迁移、前端组件及官方开发文档核对
> 状态：静态审计完成；真实账号/API 运行验证部分待补
> 边界：本报告不授权生产迁移、生产部署、图片上传或真实商品刊登

## 1. 结论摘要

V2.2 不需要推倒现有商品数据模型重建。当前仓库已经有三层商品数据、工作稿 CAS 保存、独立 OwnProduct 转库、基础采购价/SKU 成本/目标净回款字段、SKU 稳定 ID、同步 AI 文案服务和单站点 Standard UP 刊登核心。

但 V2.2 的关键业务闭环尚未形成：

1. 没有账户级商品定价设置、阶梯利润率、自动/手动汇率及目标净回款自动/手动状态。
2. 没有 SKU 成本/目标净回款继承计算，也没有转入产品箱时的定价快照。
3. 没有同款整理组模型及组成员生命周期。
4. 当前 AI 英文详情 Prompt 仍输出 selling_points；当前 AI 输入不包含来源商品详情；候选结果没有组级持久化。
5. 浏览器插件没有阻止重复采集；后端当前对重复来源执行原地更新。
6. 当前刊登防重按商品+店铺，不是商品+店铺+站点；当前实现只覆盖一个站点的创建/回读。
7. 平台初始创建的 global_net_proceeds 映射可以从代码和官方文档确认；但买家看到的当地货币最终售价不能从当前刊登回读模型中可靠获得。

**建议继续复用现有模型和 API，不新增 Worker、不建设通用 Agent/任务编排、不建立来源历史版本系统。**

## 2. 现有数据模型与数据生命周期

### 2.1 SourceProduct / WorkingDraft / OwnProduct

- SourceProduct 唯一键为 owner_user_id + source_platform + source_site + normalized_url。Source Store.Save 会锁定并更新已存在记录；重复采集不是新建历史版本，而是更新原来源记录。来源数据没有完整历史版本表。
- CollectionWorkingDraft 以 source_product_id 为主键，并通过 ON DELETE CASCADE 关联来源；删除来源会级联删除尚未转库的工作稿。
- OwnProduct 的 source_product_id 为 UNIQUE 且 ON DELETE SET NULL。来源删除后，已转库商品仍可保留，来源关联变空。
- Promote 使用事务、来源行锁、revision 校验；已有 OwnProduct 会返回既有记录，不会再次覆盖，具备幂等转库基础。
- Promote 当前把工作稿 listing_fields 原样复制到 OwnProduct，没有生成或保存 V2.2 要求的 pricing snapshot。

证据：
- [source_products 唯一约束](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/migrations/0001_source_collections.sql#L11-L28)
- [Source Store.Save 原地更新](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/collections/store.go#L40-L106)
- [工作稿级联删除](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/migrations/0007_collection_working_drafts.sql#L2-L17)
- [OwnProduct 来源外键](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/migrations/0008_own_products.sql#L3-L26)
- [Promote 与 OwnProduct 更新](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/collections/own_products.go#L100-L310)
- [WorkingDraft revision/CAS 保存](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/collections/working_draft.go#L85-L199)

### 2.2 ListingFields 已有字段

现有 ListingFields JSON 已包含：
- 商品基础 purchase_price、purchase_currency、target_net_proceeds_usd；
- SKU purchase_cost_cny、target_net_proceeds_usd；
- 多语言标题/详情、包装重量尺寸、图片、CBT 类目属性、SKU 变体等。

当前字段没有 target_net_proceeds_mode、自动计算输入快照、利润率档位、打包费快照、汇率快照或计算时间。商品与 SKU 的目标净回款目前是可选字段，前端主要提供手工输入。

SKU 的独立采购成本为空时，当前没有按商品基础采购价格自动计算/继承的定价逻辑。刊登准备阶段对每个变体要求存在目标净回款；缺少时返回未就绪，不会回退到商品基础目标净回款。

证据：
- [ListingFields 与 ListingVariant](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/collections/listing_fields.go#L45-L150)
- [字段验证与每商品 100 SKU 上限](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/collections/listing_fields.go#L390-L485)
- [刊登准备阶段的目标净回款非空/格式校验](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/publication/prepare.go#L160-L175)
- [makeVariant 对 SKU 目标净回款的映射](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/meli/product_publication.go#L424-L470)

## 3. 商品定价与汇率

### 3.1 当前缺口

在当前 HEAD 中，没有找到账户级商品定价设置/API、全局打包费字段、无限档阶梯利润率配置或商品目标净回款自动/手动状态。

现有每日 USD/CNY 汇率能力属于订单财务核算：
- 以订单创建日北京时间日期为键；
- 使用上一已公布交易日的 ECB 参考价；
- 首次接受后不可覆盖；
- 锁定汇率按一位小数截取；
- 服务用于历史订单利润，不是一个带账户手动覆盖的商品定价设置。

因此可以复用现有固定数据源/抓取能力，但不能把订单历史汇率的锁定语义直接当作商品定价规则；商品定价必须明确当前使用的汇率、来源、观测日期和手动覆盖值。

证据：
- [0023 汇率表](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/migrations/0023_daily_usd_cny_rates.sql)
- [daily_fx.go](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/meli/daily_fx.go)
- [FIN-02A 汇率语义](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/docs/architecture/FIN-02A-EXPECTED-PROFIT.md)

### 3.2 目标净回款 API 映射

代码当前的 Standard UP 创建请求：
- 每个 UP 使用 currency_id = USD；
- 将对应 SKU 的目标净回款写入 global_net_proceeds；
- 变体数组按 Price per Variation 模型转换为多个独立 UP，而不是向平台发送传统 variations 数组。

这与 Mercado Libre 官方 User Products / Price per Variation 文档中的初始创建字段一致。代码映射位置为 [publication/prepare.go#L90-L99](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/publication/prepare.go#L90-L99)。

官方多站点模型进一步明确：
- 一个 UP Siteless 表示商品本身；
- 每个目标站点有自己的 item 和销售条件；
- 新增站点可对既有 siteless_user_product_id 调用 POST /global/user-products/{siteless_user_product_id}，在 sites_to_sell 中传入目标站点及 net_proceeds；
- 更新某站点销售条件使用 PUT /global/user-products/{siteless_user_product_id}，通过 listing_sites 指定 listing_id 和 net_proceeds。

当前 UNA Seller 只实现单站点创建路径，没有实现对既有 Siteless UP 增加新站点的流程，也没有实现官方 Family 批量创建接口。

**官方批量创建与更新约束（影响阶段 4）：**
- 初始创建一组变体可调用 `POST /global/user-products/families`，请求体为数组；数组中每个元素创建一个独立 UP Siteless。相同 `family_name` 的元素会归入同一个产品 Family，并在一次 HTTP 请求中提交，不需要按 100 个 SKU 拆成 100 次创建请求。
- 向既有 Family 追加变体是另一条路径：`POST /global/user-products/families/{siteless_family_id}`。不能把“首次批量创建”与“既有 Family 追加变体”混为一谈。
- 官方文档没有在本次核查中明确该数组的最大元素数，因此一次请求可批量提交不等于已证明 100 个 SKU 一定被平台接受；本地 100 SKU 上限保留，真实 100 SKU Family 仍需 TEST seller 验证。
- 创建响应必须逐站点读取 `site_items[]`。自 2026-10-16 起，HTTP 200 仅表示请求已处理，不代表所有目标站点均创建成功；`site_items[]` 中无 error 才表示该站点成功。部分成功时保留成功站点 ID，仅分析失败站点原因后再对失败部分处理，不能整组盲目重试。
- Family 更新中，`variants.global_net_proceeds` 优先于 `variants.listing_sites.net_proceeds`。若后续要使用站点级净回款，不能同时发送一个与站点值冲突的 `variants.global_net_proceeds` 并期待 `listing_sites.net_proceeds` 覆盖它；需要在请求映射层明确唯一价格来源及优先级。

官方依据：
- [User Products CBT：模型、站点销售条件和新增站点说明](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/user-products-cbt)
- [Price per Variation CBT：global_net_proceeds、sites_to_sell、listing_sites 与 Family 更新优先级](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt)
- [Price per Variation：一次请求批量创建多个 UP Siteless](https://global-selling.mercadolibre.com/devsite/en_us/pricing-reference/price-per-variation-cbt)
- [User Products 创建响应：逐站点检查 site_items，HTTP 200 不代表每站点成功（2026-10-16 起）](https://global-selling.mercadolibre.com/devsite/en_us/api-docs/user-products-with-a-size-chart)

### 3.3 平台最终当地货币售价

当前创建回读链路存在以下事实：
- listingDetail 结构可以接收 price、currency_id 原始 JSON；
- VerifiedListing / MatchedVariant 没有规范化保存价格和币种；
- PublicationResult 不返回当地货币售价或刊登 URL；
- 当前回读匹配只核对身份、SKU、UP/Item ID 和 Family 信息。

官方 /marketplace/items 的示例价格为 USD。官方 Pricing Reference 端点 /marketplace/benchmarks/items/{item_id}/details 能返回 currency_id、current_price.amount（当地货币）和 current_price.usd_amount；但该接口只对有价格参考的商品可用，文档明确列出无价格参考时可能返回 404。因此它不能被当成每个新刊登都必然可用的最终价格来源。

结论：
1. 目标净回款的初始创建字段映射已确认。
2. 站点级新增/更新字段和路径已从官方文档确认，但仍需测试卖家验证权限、响应结构及具体站点币种。
3. 当地货币 current_price 可作为有返回时的官方读回证据；无价格参考时必须显示待核实/暂无数据，不能按汇率自行换算后冒充平台最终售价。
4. 必须记录价格来源、currency_id 和平台 last_updated/核实时间；不能把建议价、参考价或估算价显示成平台已确认售价。

官方依据：
- [Pricing Reference：current_price 本地货币与 USD 对照、无参考价错误](https://global-selling.mercadolibre.com/devsite/en_us/receive-notifications/pricing-reference)

## 4. SKU 与包装

### 4.1 SKU

当前三处均设置 100 个变体上限：ListingFields 后端验证、桌面编辑器添加按钮、publication.Prepare。

现有 variant_id 为服务端生成的 32 位十六进制稳定 ID；保存时会保护既有 SKU 的采购成本、目标净回款和 CBT 属性，防止旧客户端无身份信息时误删/重建。

但当前编辑器是逐行添加变体，没有 V2.2 要求的属性维度笛卡尔积预览、新增/移除差异、确认后只追加、重命名映射和数据撤销流程；后端也没有用规范化属性文本组合键替代稳定 ID 做完整组合映射。

官方文档说明 Price per Variation 下每个变体成为独立 UP；每个 UP 最多支持 30 个 sales conditions。这个 30 是每个 UP 的站点销售条件上限，不等同于一个本地商品最多 30 个 SKU。当前官方文档没有在本次静态核查中给出一个 Family 可包含 100 个变体的明确上限，因此：
- 保留用户确认的本地 100 SKU 上限；
- 不把它宣称为官方平台上限；
- 真实 100 SKU Family 的 API 支持仍需 TEST seller 验证。

官方依据：[Price per Variation CBT](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt)

代码证据：
- [variant_identity.go](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/collections/variant_identity.go)
- [ListingFieldsEditor SKU 行与 100 上限](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/apps/desktop/src/ListingFieldsEditor.tsx#L450-L631)
- [publication.Prepare 的 100 上限与 UP 数组构建](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/publication/prepare.go#L1-L220)

### 4.2 包装数据唯一入口

当前 ListingFieldsEditor 有独立 weight_g / length_cm / width_cm / height_cm 输入，同时也有 CBT category_attributes 编辑。当前工作稿刊登准备会读取 category_attributes；没有在该工作稿编辑器中核实到将四个包装字段自动映射到 PACKAGE_WEIGHT / PACKAGE_LENGTH / PACKAGE_WIDTH / PACKAGE_HEIGHT 的统一接线。

已刊登商品编辑器存在自己的 metricNumber / unitField 映射逻辑，但不能据此推断采集箱工作稿和产品箱编辑器已经复用同一套映射。

因此阶段 1 必须统一一个包装输入源，并由后端映射到官方属性；不能让用户在包装区和 CBT 官方属性区分别填写同一数据。

代码参考：
- [ListingFieldsEditor](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/apps/desktop/src/ListingFieldsEditor.tsx)
- [PublishedListingEditor 的既有单位处理](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/apps/desktop/src/PublishedListingEditor.tsx)
- [prepareProductPublication](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/meli/product_publication.go)

## 5. AI 与同款组

### 5.1 可以复用的同步 AI 能力

现有 AICopyService 支持同步 titles、english、translate 操作，使用现有账号 AI 服务商配置、超时、并发限制和每用户节流；不需要增加 Worker。

- titles 已支持 en/es/pt 三语言标题。
- english 当前返回 description、selling_points、missing_facts；Prompt 明确要求 1～8 条 selling_points，不符合本次“不生成五点”的新规则。
- translate 从已保存的英文商品详情生成 ES/PT，并返回 source_digest。
- 当前商品 AI 输入由 savedAICopyProduct.facts 组装，包含标题、属性、Bullet Points、SKU 等，但没有把 SourceProduct.description 加入事实结构。
- AICopyPanel 的生成候选主要在 React 组件状态中；当前没有同款组 candidates JSONB 或逐步骤后端持久化机制。

因此：
1. 保留现有通用 AI-02 行为，不能未经调用点审计就全局删除 selling_points。
2. 为商品工作台新增专用 no-selling-points 输出契约/Prompt。
3. 同款组输入必须显式读取信息 A、每个来源标题、Bullet Points、Description 和有效成员集合。
4. 每一步成功后立即保存候选和状态；部分失败不清除已成功结果。
5. 英文详情翻译复用 AICopy translate，不复用面向中文订单标题/类目翻译的 TranslationService。

证据：
- [AICopy Prompt 与输出结构](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/httpapi/ai_copy.go#L100-L145)
- [AICopy 同步请求和操作分发](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/httpapi/ai_copy.go#L470-L562)
- [savedAICopyProduct / aiCopyFacts](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/httpapi/ai_copy_product.go)
- [AICopyPanel](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/apps/desktop/src/AICopyPanel.tsx)
- [TranslationService 的 zh-Hans 目标](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/httpapi/translation.go#L19-L30)

### 5.2 同款组模型

当前 HEAD 未发现 product_groups / product_group_members 组级数据模型或同款组 API。

按 V2.2 最小方案新增两张表即可：
- product_groups：owner、采购原文/确认事实、包装默认值、采购成本默认值、facts_version、candidates JSONB、revision。
- product_group_members：group_id、source_product_id（来源删除时 SET NULL）、工作稿关联、标题/主图最小展示快照、成员状态。

不新增来源历史版本表，不把同款组变成商品合并表，不把候选拆成通用任务系统。input_digest 仅判断候选是否仍匹配当前事实/成员/来源内容，不作为来源去重键。

## 6. 浏览器采集去重

当前 source_products 唯一键是 owner + platform + site + normalized_url。Source Store.Save 对相同键执行原地更新；浏览器扩展当前没有在提交前拒绝已有商品的流程。因此当前行为与 V2.2“插件拒绝重复采集”不一致。

实施时应：
- 先确认 Amazon ASIN / 平台商品 ID 的规范化身份规则；
- 由服务端按 owner、platform、site、稳定商品身份提供可靠重复检查；
- 插件收到 duplicate 时停止提交并提示已存在；
- 不使用 SHA-256 作为采集主键；
- SHA-256 只用于同款 AI 候选 input_digest。

## 7. 刊登记录与站点扩展

当前表：
- cbt_publication_inputs 已按 owner + product + store + revision + site 保存获批输入。
- cbt_publication_attempts 的活动唯一索引是 owner + own_product + store，没有 site_id；同一商品同一店铺不能拥有多个独立活动站点尝试。
- cbt_publication_identities 按 request_id + variant_key 保存一份站点身份；当前注释明确此切片只支持一个站点。
- 状态只有 submitting、pending_verify、success。提交后无论收到何种 HTTP 状态都先进入 pending_verify；未知结果不会被冒充明确失败。
- 释放旧尝试需要数据库恢复函数和明确证据，不允许超时后盲目重试。
- VerifiedListing / PublicationResult 不包含最终价格、币种和平台链接。

这是一个安全的单站点创建基础，但不是 V2.2 要求的商品 × 店铺 × 站点独立刊登记录。

V2.2 需要把“Siteless UP 身份”和“站点 Item 身份”分层：
1. 每个商品/店铺/SKU 保留 Siteless UP ID。
2. 初次创建一组 SKU 时，优先评估 `POST /global/user-products/families` 数组批量创建；相同 `family_name` 的元素归入同一 Family。不得把“单次请求可提交数组”误写成“官方已承诺支持 100 个元素”；100 SKU 上限仍需 TEST seller 验证。
3. 每个商品/店铺/站点保存独立刊登记录和当前状态。
4. 每次站点创建/新增/更新形成独立 attempt history。
5. 按 `site_items[]` 逐站点判定结果；HTTP 200 不能单独标记整组成功。保存成功站点 ID 和失败站点错误证据；只处理失败站点，避免重复创建已成功站点。
6. 成功站点不重复创建；其他站点失败只重试对应站点。
7. 超时/断连保持待核实，先通过已知 UP ID、站点 Item ID 或官方查询接口核实。
8. 新站点通过官方 User Products add marketplace 流程挂接既有 Siteless UP，不重复创建整个商品。
9. Family 更新时 `variants.global_net_proceeds` 优先于 `variants.listing_sites.net_proceeds`；实现站点级价格前，必须明确是否省略全局值及每站点净回款的权威来源。
10. 平台当地货币售价只有在官方接口返回可核实 current_price.amount 时保存；缺失时保留空值/待核实。

证据：
- [0021 刊登输入与尝试表](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/migrations/0021_cbt_publication.sql)
- [0022 活动尝试唯一索引和恢复函数](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/migrations/0022_cbt_publication_recovery.sql)
- [product_publication.go](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/meli/product_publication.go)
- [UP create response hints](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/publication/create_response.go)
- [VerifiedListing 当前字段](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/publication/readback.go)
- [listingDetail price/currency 原始字段](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/backend/internal/meli/listings.go)
- [官方 Family 批量创建与同 family_name 分组](https://global-selling.mercadolibre.com/devsite/en_us/pricing-reference/price-per-variation-cbt)
- [官方逐站点创建结果与 2026-10-16 起的 site_items 判定规则](https://global-selling.mercadolibre.com/devsite/en_us/api-docs/user-products-with-a-size-chart)
- [官方 Family 更新中 global_net_proceeds 的优先级](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt)

## 8. 当前工作台 UI

- 采集箱 App 的 selectedId 初始为 null；产品箱 OwnProductsPage 在列表加载后会自动选中第一件商品，与 V2.2 两个图片墙都默认不选中的要求不一致。
- 当前工作区是固定两列布局；没有 30:70 / 50:50 / 70:30 磁吸拖动，也没有采集箱/产品箱独立保存比例。
- 当前 dirty guard 使用 window.confirm 两选项；没有统一保存/放弃/取消三选一，也未找到 Tauri onCloseRequested 未保存拦截。
- ListingFieldsEditor 是长表单分区，不是 V2.2 的三个 Tab。
- 图片当前以 HTTPS URL 为主，支持链接添加、手动设主图、前移/后移/选择顺序；没有本地多文件选择和拖动排序。
- SKU 是逐行手工增加；没有属性维度自动组合、差异预览和确认生成。
- 当前 workbench image 字段保存 URL；正式 UP 刊登准备要求已验证 Picture ID。官方 User Products 图片只接受 ID，真实上传仍受 IMG-01 / CBT-02 门禁约束。

证据：
- [OwnProductsPage 自动选中首件](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/apps/desktop/src/OwnProductsPage.tsx#L1-L70)
- [WorkingDraftEditor](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/apps/desktop/src/WorkingDraftEditor.tsx)
- [ListingFieldsEditor 图片与 SKU 编辑](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/apps/desktop/src/ListingFieldsEditor.tsx#L400-L631)
- [desktopShell.css](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/apps/desktop/src/desktopShell.css)
- [publishedDraftGuard.ts](https://github.com/Fan6512/una-seller/blob/9a90c5a57e643fe2841fc34775421fe6b6288aaa/apps/desktop/src/publishedDraftGuard.ts)

## 9. 阶段 0 门禁结论

| 核查项 | 结论 | 说明 |
|---|---|---|
| 三层商品模型与来源删除语义 | PASS | 可复用；来源重采集会原地更新，工作稿级联删除，OwnProduct 保留 |
| 工作稿/产品箱 revision 与转库幂等 | PASS | 有 CAS、事务、行锁和幂等 Promote |
| 商品定价设置/计算/快照 | NOT IMPLEMENTED | 新增账户设置、计算服务、模式字段和转库快照 |
| SKU 100 本地上限 | PASS | 前后端及刊登准备均限制 100 |
| 官方 Family 100 SKU 上限 | NOT VERIFIED | 官方文档未找到明确 Family 100 上限；TEST seller 验证待做 |
| 初始 UP global_net_proceeds 字段 | PASS（文档+代码） | USD 输入字段映射已确认；代码位置 prepare.go#L90-L99 |
| Family 批量创建端点 | PASS（文档级） | POST /global/user-products/families 接受数组；每元素创建独立 UP，相同 family_name 归组；100 元素是否可用仍需 TEST seller |
| 创建响应逐站点结果 | PASS（文档级） | HTTP 200 不等于所有站点成功；必须逐项检查 site_items[] 并保存成功 ID / 失败原因 |
| Family 净回款字段优先级 | PASS（文档级） | variants.global_net_proceeds 优先于 variants.listing_sites.net_proceeds；站点级价格映射须避免冲突 |
| 多站点新增/更新官方路径 | PASS（文档级） | 官方端点已找到；当前代码未实现，真实账号权限/响应待测 |
| 平台当地货币最终售价 | PARTIAL | Pricing Reference 可返回本地 current_price，但不是所有 item 都有；需测试卖家读回 |
| 同款组模型/候选持久化 | NOT IMPLEMENTED | 按两表最小模型新增 |
| 同款 AI 无五点/多源详情输入 | NOT IMPLEMENTED | 专用 Prompt 和组级 API；不能全局破坏现有 AI-02 |
| 浏览器插件重复采集拦截 | NOT IMPLEMENTED | 当前服务端重复键为 normalized_url，但重复提交会更新 |
| 逐站点刊登记录与重试 | NOT IMPLEMENTED | 现有尝试唯一范围为 product+store |
| 工作台新 UI | PARTIAL | 现有图片墙/编辑器基础可复用，但产品箱自动选首项、无磁吸分栏、无三选一 dirty guard、无 SKU 组合预览 |
| 生产/真实刊登验证 | BLOCKED BY APPROVAL | 不属于本次批准范围 |

## 10. 按 V2.2 继续执行

### 阶段 1：工作台与定价

1. 复用 ListingFields / WorkingDraft / OwnProduct，不建平行商品模型。
2. 增加账户级商品定价设置：打包费、无限档连续利润率、自动/手动汇率。
3. 后端统一计算目标净回款，采用精确十进制/有理数计算，不在 React 中另写一套金融公式。
4. 商品基础目标净回款支持自动/手动；SKU 有独立采购成本时独立计算，无独立成本时继承商品基础目标净回款；SKU 手动覆盖独立存在。
5. 全局设置变更只刷新采集箱的自动值；手动值保留。转入 OwnProduct 时冻结目标净回款、模式、成本、档位、打包费、汇率及时间快照；产品箱/已刊登不跟随全局设置变化。
6. 完成三 Tab、默认不选中、可拖动磁吸分栏、三选一 dirty guard、Tauri 窗口关闭保护、图片本地多选/拖动及包装属性唯一映射。
7. 单独验证现有 Windows GUI；不因普通前端改动重复构建 Windows 安装包。

### 阶段 2：同款组

- 新增 product_groups 与 product_group_members 两张表。
- 支持用户显式创建 3～5 个来源成员；不自动分组。
- 采购信息 A 保存原文、确认事实、包装参数和组级采购成本。
- 成员状态 active / transferred / removed / source_unavailable。
- 对来源内容、采购事实、成员集合计算 input_digest；变化时让依赖候选过期。
- 组关系不合并商品；每个来源仍有自己的工作稿和 OwnProduct。

### 阶段 3：同款 AI

- 复用现有 AICopyService，同步调用、前端顺序执行，不新增 Worker。
- 每个成员单独生成 EN / ES-MX / PT-BR 标题。
- 全组只生成一套英文详情，再翻译一套 ES、一套 PT。
- 不生成 selling_points；保留现有人工 Bullet Points 数据，不做全局破坏性删除。
- 每一步成功即写回 candidates JSONB；独立保存状态、输入 digest、revision 和失败原因。
- 部分成功可采纳；失败单独重试；过期候选不能采纳；AI 不直接覆盖工作稿。

### 阶段 4：产品箱与逐站点刊登

- 每个来源独立转成 OwnProduct；同款组成员转库后不再作为默认回填目标。
- 每个 OwnProduct × store_id × site_id 有独立刊登记录和 attempt history。
- 初次创建一组 SKU 时，评估使用 `POST /global/user-products/families` 数组批量创建；相同 `family_name` 的元素归入同一 Family。不得把数组批量请求误认为已验证平台接受 100 个元素；100 SKU 实测仍需 TEST seller。
- 向已有 Family 追加变体使用 `POST /global/user-products/families/{siteless_family_id}`；与首次批量创建区分。
- 每个 SKU 保存 Siteless UP ID；站点创建结果逐项解析 `site_items[]`。HTTP 200 不能单独作为全站点成功依据；保存成功站点 ID 和失败原因，只对失败站点做受控处理。
- 每个商品/店铺/站点保存独立刊登记录和当前状态；成功、明确失败、校验失败、提交中、待核实状态分离。
- 超时/断连先读回；待核实不能直接当失败重试。成功站点排除在重试之外；重试追加新 attempt，不覆盖历史证据。
- Family 更新时 `variants.global_net_proceeds` 优先于 `variants.listing_sites.net_proceeds`；实现站点级价格前，必须明确唯一价格来源和请求字段映射，避免冲突值。
- 价格/币种只显示官方 API 可验证返回值；无本地价格返回时保持空值/待核实。
- 图片 Picture ID 上传与真实刊登仍遵守 IMG-01 / CBT-02 的单独授权。

## 11. 本轮跳过清单

| 项目 | 跳过原因 | 恢复条件 |
|---|---|---|
| Go/PG17/React 本地开发与测试 | 当前可用连接只有 GitHub 仓库 API；已发现可连接的 Codex workspace 属于 UnaAPI，不是 UNA Seller。当前容器没有 UNA Seller 工作树，无法安全执行本地 Go/PG17 集成测试和前端构建 | 连接 UNA Seller 正确 Codex workspace，或提供可执行的 UNA Seller 本地工作区 |
| TEST seller 的 100 SKU Family 验证 | 需要启用 User Products 的 TEST seller 和授权 token | 获得 TEST seller 和只读/测试授权 |
| 当地货币最终售价读回 | Pricing Reference 并非所有 item 都可用；需要实际 item 逐站点验证 | 有可读测试刊登和店铺 token；只读验证 |
| 图片上传/真实商品创建 | 本次需求文档未授权真实平台写入，且 CBT-02/IMG-01 仍有门禁 | 负责人分别批准图片上传和真实刊登 |
| 生产数据库迁移/部署 | 本次只授权按 V2.2 推进开发，没有生产迁移/部署授权 | 另行锁定候选、备份并审批 |
| Windows 安装包构建 | 当前尚无已完成的桌面代码变更；常规改动不运行 Windows 构建 | 仅关键 GUI/签名/安装升级验收时执行 |

## 12. 当前仓库状态

- main 审计基线：9a90c5a57e643fe2841fc34775421fe6b6288aaa。
- 当前 main 的 GitHub Actions CI：Run 47090631098，SUCCESS。
- 在本审计 PR 创建前，仓库已有开放 PR #156（桌面版本准备/Tag 自动化，与本次商品工作台无关）；本次新增文档审计 PR #158。
- 本报告及台账登记为文档变更；未修改业务代码、数据库或生产环境。
