# WB-06 阶段1：只读来源身份与资料读取

## 范围

初始代码基线 `39f0446defc54aa8a77ea2a6b1eee03f4f12a937`，同步仅文档更新后的 main `06b566220e0270ab31caaa4d1e71bcefbfffb3c5`。本阶段先建立内部 GET-only 读取服务，不接 UI、不建立数据库映射、不创建 OwnProduct、不复制图片、不新增 Worker 或生产写入。下阶段必须在同一事务内使用 owner + merchant + model + canonical ID 的唯一身份防重，不能用此次内存对象代替持久化约束。

- 来源范围来自已认证 UNA owner、store connection 和 verified marketplaces；始末核对授权快照。沿用 listingGET，不刷新令牌；HTTP 206、未知身份、超时或冲突拒绝候选。
- Legacy：站点 Item → 可信 CBT parent → 官方 marketplace_items mapping；按 parent ID 聚合。保留父 variations 原始字段，不推断 SKU。
- UP：站点 Item → CBT parent 的 marketplace_items 中 Siteless U ID（亦接受明确 siteless 字段但须互证）→ Siteless UP → CBT Family → 每个成员的 mapping → 站点 Item。一个 Family 一个身份，每个 U ID 一个候选变体；站点记录仅为别名。不同 merchant 不自动合并。
- 读取选择范围内所有已映射站点的原始标题、类目、图片、属性、SKU、价格与币种参考，按站点和物流读取描述。保留实际 permalink，未提供则不伪造。UP 共同数据和站点资料分别保存；价格不作为采购成本，Legacy 原始 variations 可能包含库存证据但后续不得复制为目标库存，不转换本地 listing_fields。所有图片仅是来源元数据。
- Family 成员上限 100（本地产品库限制，并非官方承诺）；超过上限、重复成员或别名拒绝，不截断。单次 90s、累计响应 16 MiB、最多 500 站点别名；批量调度及持久化防重在下一阶段。
- F1/F2：本地 UP 也是歧义线索；父子映射的 user_product_id、parent_id、parent_user_id、parent_user_product_id、seller_id/user_id、Siteless ID（存在时）交叉核验，站点 UP 回读核对卖家及本地 Family，禁止同一站点 UP 或 CBT root 跨 Siteless 归属。保留父商品资料和三种描述原始字段。
- F3：Legacy 候选先查询官方 migration_live_listing。仅明确未启动可走 Legacy；进行中、缺证、失败、拆分 Family 均不生成旧候选。完成须根迁移/激活时间有效、全部旧变体唯一映射到新 CBT 和 UP；从新父商品已授权站点读取 Family，核验每对新 UP/CBT root，返回同一 UP Family key + 旧 ID/变体迁移证据。官方无已核实反向查询；直接 UP 候选标记 RequiresLegacyReconciliation，阶段2须在创建前核对已存在的 Legacy 身份与本次历史扫描，不允许依据不同 key 直接新建。阶段1不声称 DB 并发防重已实现。
- 当前候选不保证可刊登：缺失 permalink、图片、属性、类目等需在后续转换/完整性门禁处理；无站点映射的 Family 成员拒绝候选。真实站点接口、全托管与迁移混合场景、跨批并发 DB 防重均未验收。

## 测试

fixture 覆盖 Legacy MLM/MLB 双入口同身份，UP Family 跨站点和不同变体入口同身份、SKU 级别别名、站点描述、不同 merchant 作用域、外部卖家/重复成员/未知 UP 证据拒绝。完整 CI 和独立复审待完成。

## 官方依据

- [User Products](https://global-selling.mercadolibre.com/devsite/user-products-cbt)
- [Price per Variation / Mapping](https://global-selling.mercadolibre.com/devsite/en_us/support-for-integrators/price-per-variation-cbt)
- [Items & Searches](https://global-selling.mercadolibre.com/devsite/items-and-searches-global-selling)
- [Item description](https://global-selling.mercadolibre.com/devsite/en_us/validations-cbt/item-description)
- [UPTIN Migration](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt/uptin-migration)
