# WB-06 阶段1：只读来源身份与资料读取

## 范围

初始功能代码基线 `39f0446defc54aa8a77ea2a6b1eee03f4f12a937`；本轮同步与复审基线为 main `bd72dc6f9ce3eb0fd710dbec47afc7fb342085f7`（已包含 #182 台账更新）。本阶段先建立内部 GET-only 读取服务，不接 UI、不建立数据库映射、不创建 OwnProduct、不复制图片、不新增 Worker 或生产写入。下阶段必须在同一事务内使用 owner + merchant + model + canonical ID 的唯一身份防重，不能用此次内存对象代替持久化约束。

- 来源范围来自已认证 UNA owner、store connection 和 verified marketplaces；始末核对授权快照。沿用 listingGET，不刷新令牌；HTTP 206、未知身份、超时或冲突拒绝候选。
- Legacy：站点 Item → 可信 CBT parent → 官方 marketplace_items mapping；按 parent ID 聚合。保留父 variations 原始字段，不推断 SKU。
- UP：站点 Item → CBT parent 的 marketplace_items 中 Siteless U ID（亦接受明确 siteless 字段但须互证）→ Siteless UP → CBT Family → 每个成员的 mapping → 站点 Item。一个 Family 一个身份，每个 U ID 一个候选变体；站点记录仅为别名。不同 merchant 不自动合并。
- 读取选择范围内所有已映射站点的原始标题、类目、图片、属性、SKU、价格与币种参考，按站点和物流读取描述。保留实际 permalink，未提供则不伪造。UP 共同数据和站点资料分别保存；价格不作为采购成本，Legacy 原始 variations 可能包含库存证据但后续不得复制为目标库存，不转换本地 listing_fields。所有图片仅是来源元数据。
- Family 成员上限 100（本地产品库限制，并非官方承诺）；超过上限、重复成员或别名拒绝，不截断。阶段1单次总时限90s、最多200次官方GET、进程内请求起始间隔100ms、累计响应16MiB；429读取Retry-After并设置当前后端Service实例的进程内冷却，不在当前读操作内自动重试；不宣称跨多个后端进程共享配额，多实例部署前须增加共享协调。超过200次返回 ErrImportSourceBudgetExceeded，不返回部分候选。500个别名是结构校验上限，不代表预算内必然可读取500个别名；100个Family成员也是数据模型上限，不保证阶段1单次读回一定覆盖100个成员/所有站点。阶段2必须以异步/分批读取和持久化进度支持大Family，预算耗尽不得创建OwnProduct。
- F1/F2：本地 UP 也是歧义线索；父子映射的 user_product_id、parent_id、parent_user_id、parent_user_product_id、seller_id/user_id、Siteless ID（存在时）交叉核验，站点 UP 回读核对卖家及本地 Family，禁止同一站点 UP 或 CBT root 跨 Siteless 归属。保留父商品资料和三种描述原始字段。
- F3：Legacy 候选先查询官方 migration_live_listing。官方文档明确：未启动为 HTTP 200、两个时间字段 null、new_items=[]；400“variations are not migrated yet”表示迁移已启动但尚未完成，必须拒绝候选；404/缺字段/其他错误含义未确认，一律 fail-closed，不解释为未迁移。完成须根迁移/激活时间有效、全部旧变体唯一映射到新 CBT 和 UP；从新父商品已授权站点读取 Family，核验每对新 UP/CBT root，返回同一 UP Family key + 旧 ID/变体迁移证据。官方无已核实反向查询；直接 UP 候选标记 RequiresLegacyReconciliation，阶段2须在创建前核对已存在的 Legacy 身份与本次历史扫描，不允许依据不同 key 直接新建。阶段1不声称 DB 并发防重已实现。
- CBT UP ID 格式依据官方 Price per Variation 响应样例：siteless U{id}、父级 parent_user_product_id 为 CBTU{id}、站点级 user_product_id 为站点代码 + U{id}（如 MLMU{id}）；代码集中通过 expectedCBTParentUPID 校验，不把该样例扩展为未记录的其他格式。
- 当前候选不保证可刊登：缺失 permalink、图片、属性、类目等需在后续转换/完整性门禁处理；无站点映射的 Family 成员拒绝候选。真实站点接口、全托管与迁移混合场景、跨批并发 DB 防重均未验收。

## 测试

fixture 覆盖 Legacy MLM/MLB 双入口同身份，UP Family 跨站点和不同变体入口同身份、SKU 级别别名、站点描述、不同 merchant 作用域、外部卖家/重复成员/未知 UP 证据拒绝；服务层 PG17 授权快照、HTTP 206/401/403/429、响应体与累计大小、deadline；新增200次GET硬预算、100ms节流与Retry-After数字/HTTP日期冷却测试；另覆盖未迁移的精确200/null/null/[]响应、缺失new_items、400/404不得降级为Legacy，以及CBTU父UP ID官方格式。

## 官方依据

- [User Products](https://global-selling.mercadolibre.com/devsite/user-products-cbt)
- [Price per Variation / Mapping](https://global-selling.mercadolibre.com/devsite/en_us/support-for-integrators/price-per-variation-cbt)
- [Items & Searches](https://global-selling.mercadolibre.com/devsite/items-and-searches-global-selling)
- [Item description](https://global-selling.mercadolibre.com/devsite/en_us/validations-cbt/item-description)
- [UPTIN Migration](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt/uptin-migration)
- [Price per Variation（CBTU / MLMU / U 格式样例）](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt)
