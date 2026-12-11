# ARCH-OPT-01 · 数据归属、读写权限与依赖审计

> 状态：只读取证完成；本报告不代表已实施边界重构、生产迁移或运行时安全改造。  
> 审计日期：2026-12-11（UTC）  
> 代码基线：`main` / `d89171616c13c487dd676fbd82c81457e4e92600`（#225 D3.5A 合并后；本轮已同步）  
> 生产数据库：Supabase project ref `rwktwfxzfkzglxwaulcm`，PostgreSQL 17.11。报告不包含账号 ID、店铺 ID、订单明细或密钥。

## 1. 结论摘要

**当前架构可以继续保持单 Go 后端、单 PostgreSQL、集成式 ERP Core；不需要为了模块化全面拆包。** Go 包导入图没有观察到循环依赖，认证入口和主要数据路径存在 owner/store 范围检查。生产关联数据已在 2026-12-11 重新执行一套可复现的 21 项只读检查，21 项 mismatch 均为 0；原始临时 SQL 未留存，故本报告不把新检查冒充成对旧查询的逐字节重放，详见[生产证据附录](ARCH-OPT-01-PRODUCTION-EVIDENCE-20261211.md)。

但目前“逻辑模块边界”尚未完全落实为数据写入边界。最明确的缺口集中在商品复制与图片资产：

1. `meli` 复制流程直接插入 `media_refs`；
2. `collections/copy_images.go` 直接更新 `media_refs`，也直接更新 `meli_copy_tasks`；
3. `media` 图片 Worker 和刊登流程读取 `meli_copy_tasks`；
4. `collections` 读取复制任务表以构建商品编辑状态。

这些读取大多有明确业务理由，但跨模块写入绕过了数据所有者入口，与 V2 §3 的写入契约不完全一致。**这是 ARCH-OPT-01 最值得后续收口的代码边界，不建议现在做机械拆包。**

另一个重要事实：生产数据库当前只有 39 张 `app` 表；当前 main 的迁移定义包含 46 张表。生产缺少媒体资产及复制任务/批次表，并缺少店铺 `display_name` 列。没有执行任何迁移。

### 结论分级

| 项目 | 结论 | 级别 |
|---|---|---|
| Go 包导入方向 | 无循环依赖；组合根装配 | PASS |
| API 身份验证 | 由 Supabase Auth 验证并产生 owner ID | PASS |
| 生产表 RLS / Schema 权限 | 私有 Schema；非后端角色无访问权 | PASS（按现有私有后端模型） |
| owner/store 数据关联 | 本轮重建的 21 项可复现检查均无错配 | PASS（抽样，不是全量证明；原始临时 SQL 未留存） |
| 跨模块 SQL 读写所有权 | 复制/媒体存在直接跨域写入 | P2 |
| 旧表 owner 组合外键 | 多处只有独立 FK，缺少 owner 与 parent 的组合约束 | P2 |
| main 与生产 Schema | 7 张表及 1 个字段缺失 | P1 发布门禁 |
| HTTP handler 直接持有 SQL | 2 个持久化入口 | P3 |
| 数据库性能 | 未发现足以支持立即重构的证据；有 Worker 轮询观察项 | 观察 |

## 2. 审计范围与方法

### 2.1 代码与迁移

- 检查 main 的架构规范、Foundation、后端设计、迁移注册与业务代码。
- 按最新 main `d8917161` 重新统计：`backend/internal` 有 9 个一级目录、10 个 Go package、271 个 Go 源码/测试文件；其中 `meli` 118 个文件（60 个非测试文件）。`collectors` 下的 `fx` 与 `billing` 是两个独立 package。
- 检查当前 main 的 42 个 SQL 迁移文件（编号至 0043；0037 为保留缺号）。
- 对 `app.*` SQL 引用、Go 内部包导入和关键写入事务做静态核对。
- 检查前端的职责边界：桌面端通过后端 HTTP API 访问业务数据，不持有 PostgreSQL 连接。

### 2.2 生产数据库

只读查询：
- `pg_catalog`、`information_schema`、`pg_roles`、`pg_policies`、`pg_stat_user_tables`、`pg_stat_statements`。
- Supabase 项目元数据与 Issues/Advisor 检查。
- owner/store、owner/product、source-product、seller/site/logistic 关联检查。

本轮用于固化的 SQL 均在显式 `BEGIN READ ONLY` / `COMMIT` 事务内执行；原始 SQL、脱敏聚合结果和查询时间见[生产证据附录](ARCH-OPT-01-PRODUCTION-EVIDENCE-20261211.md)。

**本次没有执行 INSERT、UPDATE、DELETE、DDL、迁移、重启、配置修改或生产发布。**

限制：SQL 证据来自 Supabase 项目管理只读连接，数据库角色为 `postgres`；`pg_stat_activity` 未出现可明确归属为 UNA Seller Go API 的 `application_name`，因此没有把管理会话冒充成线上 Go 进程会话。线上 Go API 实际连接角色仍需在受控只读运维检查中确认。

## 3. 数据库访问权限与租户隔离

### 3.1 生产数据库实际状态

| 检查 | 实际结果 |
|---|---|
| PostgreSQL | 17.11 |
| `app` Schema 业务表 | 39 |
| RLS enabled | 39/39 |
| `FORCE ROW LEVEL SECURITY` | 0 张启用 |
| `app` Schema policies | 0 |
| 表 owner | 39 张均为 `postgres` |
| anon / authenticated / service_role 的 app Schema USAGE | 均无 |
| anon / authenticated / service_role 的业务表 SELECT | 均无 |

仓库 `backend/README.md:48` 明确说明：`app` 是私有 Schema，无 anon/authenticated grants 或 policies；Go 后端必须使用 schema/table-owning PostgreSQL role，默认绕过 RLS；不得把 Schema 暴露到 Supabase Data API。

因此当前模型是：

1. Supabase Auth 验证 Bearer token，服务端取得经过验证的 user ID；
2. HTTP handler 的 `owner()` 通过验证器取得 owner；仅显式 allowlist 的只读路由可使用 VerifyFast；
3. Go 后端以私有数据库连接访问 `app`；
4. 用户级查询通过 `owner_user_id`，或先校验 owner 所属的 store，再按 store/site/logistic/seller/order 查询。

关键代码：
- [Supabase Auth Verify](../../backend/internal/httpapi/auth.go#L60-L100)
- [HTTP owner 解析](../../backend/internal/httpapi/collections.go#L239-L265)
- [订单写入要求调用方先锁定已验证店铺](../../backend/internal/meli/order_write.go#L10-L35)
- [订单刷新重新校验 owner、seller、marketplaces](../../backend/internal/meli/order_refresh.go#L47-L80)
- [后端私有 Schema 约束](../../backend/README.md#L48)

**判断：** 私有 Schema 和无 Data API 授权是有效的外围隔离；但 RLS 没有 policy，且未 FORCE，不能把 RLS 当成 Go 后端的行级授权层。若后端连接角色是表 owner，行隔离完全依赖 Go 认证、SQL owner/store 谓词、事务锁与业务校验。不能直接添加 `auth.uid()` policy 或 FORCE RLS：当前 Go 连接没有证据表明会话内存在 Supabase JWT claim，且连接池/后台 Worker 不是逐请求 Supabase Data API 会话。

### 3.2 owner/store 一致性检查

原始审计所称的 21 项检查 SQL 未保存在 PR、仓库或已检索到的历史取证文件中，因此无法逐字节重放原始查询。本轮没有沿用旧结论充当新证据，而是根据当前生产 Schema 重建并执行了一个**明确编号、SQL 完整留存的 21 项检查集**，查询在显式只读事务中完成。

覆盖范围：
- 12 项 owner ↔ store 归属；
- 1 项 CBT publication own-product ↔ owner（同时覆盖 inputs / attempts 两表）；
- 3 项 source-product ↔ owner；
- 1 项 product-group ↔ owner；
- 1 项 working-draft ↔ owner；
- 3 项订单/刊登/通知的 store + site + logistic/seller marketplace 作用域。

**本次快照：21/21 项 mismatch = 0；按检查项累加 `rows_checked=21,184`；其中 9 项关联表当时为 0 行。** `rows_checked` 是每项关系的检查行数之和，不是去重后的全库唯一记录数；同一底层行可在 owner/store 检查和 marketplace 检查中重复计入。空表检查只证明当前无记录可错配，不代表该关系已有非空样本覆盖。

这说明本次明确覆盖的生产关系中未发现错配；仍不能证明所有历史路径、所有 SQL 分支或未来写入永远正确。完整 SQL、逐项行数和结果见[生产证据附录 §4](ARCH-OPT-01-PRODUCTION-EVIDENCE-20261211.md#4-可复现的-21-项-ownerstore-与-marketplace-检查)。

### 3.3 数据库级组合约束的不足

若干旧表将 `owner_user_id` 与 parent ID 分别设为 FK，但没有把两者作为一个组合关系约束。典型对象包括：

- `meli_store_connections` 与带 `owner_user_id + store_id` 的通知、发现、刊登任务、CBT 证据/发布输入/发布尝试表；
- `collection_working_drafts` 的 `source_product_id + owner_user_id`；
- `own_products.source_product_id + owner_user_id`；
- `product_group_members.source_product_id + owner_user_id`。

当前应用层有显式 owner/store 检查，且本次数据检查无错配；但数据库约束本身不能在所有这些关系上阻止“owner A + owner B 的 parent ID”被写入。

**store 父表的组合键前置条件：** 生产 `meli_store_connections` 目前只有 `PRIMARY KEY(id)`、`UNIQUE(seller_id)` 和 `owner_user_id → users(id)` 独立 FK；没有 `UNIQUE(id, owner_user_id)`。因此未来若要给子表增加 `(store_id, owner_user_id) → meli_store_connections(id, owner_user_id)` 组合 FK，必须先在父表增加并验证匹配的组合唯一键。#220/0042 仅增加 `display_name`；当前 0043 的组合约束围绕 batch/group/task owner 关系，不引入该 store 组合 FK，故这是后续 A03 的前置设计，不是现有迁移冲突。生产约束快照见证据附录 §8。

**建议：** 后续仅对真实 owner-parent 关系补齐可验证的组合唯一键/组合 FK，采用现有数据先检查、必要时 NOT VALID 再验证的受控迁移方式。不要一次性给所有表加重复约束，也不要把本次审计变成生产 Schema 改造。

值得复用的新模式：
- `meli_import_identities` 对 `own_products(id, owner_user_id)` 的组合 FK；
- `media_refs` 对 `own_products(id, owner_user_id)` 和 `media_assets(id, owner_user_id)` 的组合 FK；
- `meli_copy_tasks` 对 `own_products(id, owner_user_id)` 的组合 FK；
- 0043 批次、组、选择和证据表的 owner + batch/group 组合 FK。

这些组合约束体现 WB-06 的目标模式，但生产状态需区分：`meli_import_identities`（0034）已在生产；`media_refs`（0038）、`meli_copy_tasks`（0039）及四张批次表（0043）尚未在生产。不能将所有 WB-06 约束表笼统描述为生产缺失。

## 4. 生产表归属与读写矩阵

下表是**逻辑数据所有权**，不是要求每个表拆成独立 Go package。标为“继承”的表必须沿 parent/store 查询并验证 owner，不能把缺少 owner 字段理解成公开数据。

### 4.1 ERP Core：身份、采集与标准产品库（10 张）

| 表 | 逻辑所有者 / 唯一写入责任 | 授权范围 / 主要读取方 | 说明 |
|---|---|---|---|
| `users` | Core 身份映射；认证后按需建立 | 主键为经验证的 Auth user ID | 四处幂等 bootstrap `INSERT ... ON CONFLICT DO NOTHING`：`collections/store.go`、`httpapi/account_services.go`、`httpapi/product_pricing.go`、`meli/oauth.go`；不是四套身份系统或角色写入入口 |
| `source_products` | Core 采集箱；collections | `owner_user_id`；产品工作台、商品组、入库转换 | 来源商品快照 |
| `source_product_variants` | Core 采集箱；collections | 通过 source product 继承 owner | 子表无独立 owner |
| `source_product_images` | Core 采集箱；collections | 通过 source product 继承 owner | 子表无独立 owner |
| `collection_working_drafts` | Core 工作稿；collections | owner + source product | source FK 与 owner FK 分离 |
| `own_products` | Core 标准商品库；collections 入库契约 | `owner_user_id`；编辑、定价、刊登、复制和媒体 | WB-06 必须通过标准入库入口 |
| `product_groups` | Core 同款组；collections | `owner_user_id`；商品工作台 | 当前同时保存采购/包装事实，见 §7 |
| `product_group_members` | Core 同款组成员；collections | owner + group；source/draft 关联 | group 有组合 owner FK；source owner 主要由应用检查 |
| `user_product_pricing_settings` | Core 定价设置；当前由 HTTP handler 直接持久化 | `owner_user_id`；collections 定价逻辑 | 有 revision CAS |
| `user_service_credentials` | 账号服务配置基础能力；AccountServices | owner + kind；AI/翻译配置读取 | AES-GCM 加密，owner/kind 作为 AAD |

### 4.2 ERP Core：店铺、刊登与发布（12 张）

| 表 | 逻辑所有者 / 唯一写入责任 | 授权范围 / 主要读取方 | 说明 |
|---|---|---|---|
| `meli_oauth_states` | Core 店铺 OAuth；meli | owner | 一次性授权状态 |
| `meli_store_connections` | Core 店铺身份与授权；meli | owner + store；订单、刊登、通知等授权读取 | Token ciphertext、seller、marketplaces；seller_id 全局唯一 |
| `meli_cbt_c0_evidence` | Core 店铺资格证据；meli | owner + store | owner/store 分别 FK |
| `meli_published_listings` | Core 已刊登快照；meli | store + site + logistic + listing；owner 从 store 继承 | 不应被来源产品覆盖 |
| `meli_listing_syncs` | Core 刊登同步游标；meli | store + site + logistic；owner 从 store 继承 | 同步状态 |
| `meli_listing_tasks` | Core 刊登同步任务；meli | owner + store + site + logistic + seller | Worker 事务内重新锁定店铺授权 |
| `meli_listing_task_items` | Core 刊登任务子项；meli | task_id 继承 owner/store | 子表 |
| `meli_listing_sync_runs` | Core 多站点同步运行；meli | owner + store | run 状态 |
| `meli_listing_sync_run_tasks` | Core run 子项；meli | run/task 继承范围 | 子表 |
| `cbt_publication_inputs` | Core 发布预检/批准证据；meli | owner + own product + store + site + revision | 应用层 join 校验 owner/store/product |
| `cbt_publication_attempts` | Core 发布提交/恢复状态；meli | owner + own product + store | 持久化未知结果 |
| `cbt_publication_identities` | Core 发布身份子记录；meli | request_id/store 继承 attempt owner | 子表 |

### 4.3 ERP Core：订单、官方物流与财务（7 张）

| 表 | 逻辑所有者 / 唯一写入责任 | 授权范围 / 主要读取方 | 说明 |
|---|---|---|---|
| `meli_orders` | Core 官方订单与财务证据；meli | store + site + logistic + seller + order；owner 经 store 验证 | 表中同时含订单快照、预计/实际财务证据 |
| `meli_order_syncs` | Core 订单同步游标；meli | store + site + logistic；owner 经 store 验证 | 同步状态 |
| `meli_order_skips` | Core 订单同步人工跳过记录；meli | store + 订单范围 | owner 经 store 验证 |
| `meli_order_resets` | Core 订单同步重置审计；meli | store + 订单范围 | owner 经 store 验证 |
| `meli_order_purchases` | 当前 Core 人工采购成本事实；meli | 完整订单复合键 | 未来供应商/采购单/WMS/货代归采购物流；现有手工金额与成本不可被覆盖 |
| `meli_order_dispatch_sla` | Core 官方发货 SLA 证据；meli | 完整订单复合键 | 不能被外部物流事件替代 |
| `daily_usd_cny_rates` | Core 财务参考数据；实际写入入口为 `meli/daily_fx.go:saveDailyFX` | accounting day，全局共享 | 非用户私有数据；`INSERT ... ON CONFLICT (accounting_day) DO NOTHING` |

### 4.4 售后读模型与通知基础设施（9 张）

| 表 | 逻辑所有者 / 唯一写入责任 | 授权范围 / 主要读取方 | 说明 |
|---|---|---|---|
| `meli_customer_notifications` | 售后/客户消息读模型；meli 消息同步用例 | owner + store + site + seller + resource | 写前重验 store owner/marketplace |
| `meli_claim_notifications` | 售后/索赔责任读模型；meli 状态通知用例 | owner + store + site + seller + claim | mandatory 与证据语义不可被部分回读擦除 |
| `meli_item_notifications` | 商品/刊登状态通知读模型；meli | owner + store + site + seller + item | 运营只读 |
| `meli_notification_inbox` | 通知接收/去重基础设施；notifications | owner + store + application + resource | webhook seller 映射必须唯一，否则 fail-closed |
| `meli_notification_jobs` | 通知持久任务队列；notifications | owner + store + application + topic | meli 处理器消费 |
| `meli_notification_cooldowns` | 通知冷却/节流；notifications | owner + store + application | 共享基础状态 |
| `meli_order_read_coordination` | Core 官方订单 API 共享读协调；唯一生产写入入口为 `meli/order_coordination.go` | `application_id`，全局；notifications 只读用于阻止冲突领取/发现 | 不含 owner 或资源 ID；持久化 next_request_at / next_search_at / retry_until，按 greatest 单调延长；不是用户私有数据 |
| `meli_order_discovery` | 订单发现游标；notifications | owner + store + site + logistic + seller | 后台发现任务 |
| `meli_missed_feed_replay` | webhook 补偿/重放游标；notifications | application + topic + credential scope | 系统级游标，不归某个商品/订单用户字段 |

### 4.5 商品复制与共享媒体（8 张）

| 表 | 逻辑所有者 / 唯一写入责任 | 授权范围 / 主要读取方 | 生产状态 |
|---|---|---|---|
| `meli_import_identities` | WB-06 预留的身份映射表；私有 helper 位于 `meli/import_identity.go` | owner + merchant + identity | **生产存在；2026-12-11 08:25:19 UTC 精确 COUNT(*)=0；当前无 public API / Worker caller，未接入活动复制链路** |
| `media_assets` | 共享媒体资产；media | owner + asset | **生产缺失** |
| `media_refs` | 共享媒体引用与资产状态；media；商品编辑/复制通过契约提出变更 | owner + own product + variant + position | **生产缺失** |
| `meli_copy_tasks` | 商品复制任务/恢复；WB-06 | owner + request/store/merchant/item | **生产缺失** |
| `meli_copy_batches` | 批量复制批次；WB-06 | owner + request | **生产缺失** |
| `meli_copy_batch_groups` | 同批 Family/Legacy 分组；WB-06 | owner + batch + group | **生产缺失** |
| `meli_copy_batch_selections` | 批次选择与状态；WB-06 | owner + batch + ordinal | **生产缺失** |
| `meli_copy_batch_group_evidence` | Family/Legacy 分组证据；WB-06 | owner + batch + group | **生产缺失** |

## 5. 跨模块读写与依赖图

### 5.1 Go 包依赖

当前观察到的主要依赖方向：

```text
cmd/api (composition root; direct imports / wiring)
  ├─ httpapi
  ├─ collections
  ├─ meli
  ├─ media
  ├─ notifications
  ├─ cbtcategory
  └─ migrations

httpapi
  ├─ collections
  ├─ meli
  ├─ media
  ├─ aicore
  └─ cbtcategory

meli
  ├─ collections
  ├─ notifications
  ├─ publication
  ├─ cbtcategory
  ├─ collectors/fx
  └─ collectors/billing

collections
  └─ publication
```

箭头只表示 Go package import / 装配方向，不代表 SQL 访问方向；SQL 跨域读取/写入单独列于 §5.2。

- 没有观察到 Go package import cycle。
- `cmd/api/main.go` 是装配根，直接导入并装配 `httpapi`、`collections`、`meli`、`media`、`notifications`、`cbtcategory` 和 `migrations`；它不是 `httpapi` 的子节点。`httpapi` 再直接依赖 `collections`、`meli`、`media`、`aicore` 和 `cbtcategory`。
- `meli` 目前有 118 个 Go 文件，其中 60 个非测试文件；除原有 `collections` / `notifications` / `publication` 依赖外，生产代码还直接导入 `cbtcategory`（`category_attributes.go`）、`collectors/fx`（`daily_fx.go`）和 `collectors/billing`（`order_billing_collector.go`）。`collectors` 是一个一级目录、两个 Go package。`meli` 是较大的平台集成/业务包，不等于已经实现 V2 的独立扩展边界。
- 不建议按目录数量重构。商品复制仍是 P0；等 WB-06 关键闭环稳定后，再按真实替换/所有权需求提取最小边界。

### 5.2 跨模块 SQL 访问矩阵

| 发起方 | 访问他域数据 | 读/写 | 目的 | 审计判断 |
|---|---|---|---|---|
| `notifications` | `meli_store_connections` | 读 | webhook seller → 唯一 store/owner 解析 | 合理；歧义时 fail-closed |
| `notifications` | `meli_orders`, `meli_order_dispatch_sla`, `meli_store_connections` | 读 | 漏单/物流补偿、Shipment SLA 与已授权店铺 scope 核验 | 合理只读；必须沿 store/owner/site/logistic/seller 范围 |
| `notifications` | `meli_order_read_coordination` | 读 | 共享订单读取冷却/退避 | 全局 application_id 级协调，无 owner；阻塞时不推进发现游标 |
| `meli`（customer notification handler） | `meli_store_connections`, `meli_customer_notifications` | 读/写 | 官方问答/消息读取后复核店铺与站点卖家并幂等写通知 | store + owner + parent seller + site + child seller；checked_at 单调保护 |
| `collections` | `media_assets` | 读 | 图片墙选择外部资产时验证资产归属 | 仅允许同 owner 的 asset_id；不删除资产 |
| `meli`（私有 `commitImportIdentity` helper） | `meli_import_identities`, `own_products` | 读/写代码存在；当前未激活 | Legacy/Family 身份证据归并与预留 OwnProduct ID | **NOT ACTIVE**：当前只有定义与测试引用，无 public API / Worker caller；不能记作活动复制路径 |
| `meli`（CopyTask status API） | `own_products`, `media_refs` | 读 | 复制任务状态回读时计算当前图片状态、失败/缺失计数及缺少主图的 SKU 组 | task owner + product 作用域；completed 不等于图片 ready |
| `meli` | `media_refs` | 写 | 同一复制事务中创建初始图片引用 | **绕过 media 写入入口**；需收口 |
| `collections` | `meli_copy_tasks` | 读/写 | 编辑器读取复制状态、写 `copy_reviewed_revision` | **跨模块写入未通过 owner 契约** |
| `collections` | `media_refs` | 读/写 | 图片墙读取、编辑、重试及 slot 变更 | **直接操作媒体状态/引用表** |
| `media` | `meli_copy_tasks`, `own_products` | 读 | 只领取已完成复制任务的图片引用；完成时锁定商品 | owner + product 精确匹配；仅读取 task.state，按 owner/product 锁定 OwnProduct |
| `media` | `media_refs`, `media_assets` | 读/写 | 领取图片引用、持久化原图、完成/失败状态回写 | owner + product + variant + position + lease token + source_url fencing；Media 独占资产状态写入 |
| `meli`（`product_publication.go` 刊登门禁路径） | `meli_copy_tasks`, `own_products`, `cbt_publication_inputs`, `meli_store_connections` | 读/锁定 | 读取复制门禁、锁定 owner 商品 revision，并校验目标店铺授权与批准证据 | owner + product / owner + store + seller + site + logistic；同一事务按 store → product 锁定 |
| `httpapi` | `user_service_credentials`, `user_product_pricing_settings` | 读/写 | 账号服务配置、商品定价配置 | owner 谓词存在；持久化位置在 HTTP 包内，属于层次耦合 |
| `collections` / `httpapi` / `meli` | `app.users` | 写（幂等 bootstrap） | 认证后按需确保经验证的 owner 主键存在 | 四个实际入口：`collections/store.go`、`httpapi/account_services.go`、`httpapi/product_pricing.go`、`meli/oauth.go`；均 `ON CONFLICT DO NOTHING`，应视为 Core 身份 bootstrap，不是角色授权写入 |
| `meli`（`daily_fx.go`） | `daily_usd_cny_rates` | 写 | 保存按 accounting day 锁定的 USD/CNY 参考汇率 | 全局财务参考数据，无 owner；按 `accounting_day` 冲突忽略 |

关键证据：
- [复制事务调用标准 OwnProduct 入库并直接插入 media_refs](../../backend/internal/meli/import_copy_tasks.go#L183-L258)
- [商品图片编辑器直接写 meli_copy_tasks 与 media_refs](../../backend/internal/collections/copy_images.go#L210-L288)
- [Media Worker 读取 meli_copy_tasks 并更新 media_refs](../../backend/internal/media/copy_worker.go#L56-L110)
- [刊登门禁读取复制状态（实际位于 meli/product_publication.go）](../../backend/internal/meli/product_publication.go#L276-L305)
- [daily FX 写入全局汇率表](../../backend/internal/meli/daily_fx.go#L70-L83)
- [四处 app.users 幂等 bootstrap：collections](../../backend/internal/collections/store.go)、[account services](../../backend/internal/httpapi/account_services.go)、[product pricing](../../backend/internal/httpapi/product_pricing.go)、[OAuth](../../backend/internal/meli/oauth.go)
- [通知 store 映射唯一性检查](../../backend/internal/notifications/postgres.go#L28-L63)
- [售后通知写入前重新验证店铺 owner 与 marketplace](../../backend/internal/meli/customer_notifications.go#L237-L275)

#
### 5.2.1 实际 JOIN、字段、授权范围与时效契约

下列契约按当前 main 生产代码核对。字段清单指 SQL/调用边界实际读取或写入的业务字段，不包含未选择的凭证密文或整行对象。

**A. Notifications → Store / Orders / SLA**

1. **Webhook seller → store scope（只读）**
   - SQL 谓词：`meli_store_connections.seller_id=$1`，或 `EXISTS (SELECT 1 FROM jsonb_array_elements(marketplaces) WHERE value->>'user_id'=$1)`；按 store id 排序，`LIMIT 2 FOR SHARE`。
   - 读取字段：store id、owner_user_id、parent seller_id、由 status/marketplaces_status 派生的 ready 标志；不读取 access/refresh token。
   - 授权规则：必须恰好命中一个 store；0 个或多个命中均为 `ErrScope`；唯一命中但非 connected / verified 为 `ErrScopeUnavailable`。不猜测 CBT 父子账号映射，不用“第一个匹配项”。
   - 来源：[scopeCandidatesSQL / resolveScope](../../backend/internal/notifications/postgres.go#L31-L70)。

2. **Order discovery → Store / marketplace scope（读 store、写 notifications 自有 discovery/checkpoint）**
   - 创建候选时仅从 connected + verified store 的 marketplaces JSON 展开 `site_id`、`logistic_type`、`user_id`；排除 CBT site，并校验 seller/site/logistic 格式。
   - 领取 due scope 时按 `d.store_id = c.id` JOIN，并同时要求 `c.owner_user_id = d.owner_user_id`、`c.seller_id = d.parent_seller_id`、connected、verified，以及 marketplaces 中精确存在 `(site_id, logistic_type, user_id=seller_id)`。
   - `checkDiscoveryMapping` 再次通过 child seller 解析唯一 store，并要求同一 site 的 logistic_type 恰好一个、site 的 child seller 恰好一个、目标三元组精确存在；store 行 `FOR SHARE`。
   - 只读/持久化字段：store/owner/parent seller、site、logistic、child seller、window_from/window_to、next_offset、pending_ids/count/more、revision；不保存 OAuth token 或原始平台搜索 payload。
   - 时效语义：窗口结束保留 2 分钟 indexing lag，使用 30 分钟 overlap；先持久化整页 pending IDs 再逐个入队，每 tick 最多 8 个；页面变化时 rewind，不推进 watermark；不在持有 DB 锁时等待官方网络请求。
   - 来源：[checkDiscoveryMapping](../../backend/internal/notifications/discovery.go#L35-L75)、[reserveDiscovery / cursor reservation](../../backend/internal/notifications/discovery.go#L140-L205)。

3. **Compensation sweep → Orders / Shipment SLA / Store（只读）**
   - JOIN：`meli_orders o JOIN meli_store_connections c ON c.id=o.store_id`；SLA 用完整复合键 `(store_id, site_id, logistic_type, seller_id, order_id)` 左连接。
   - marketplace 谓词：必须在 c.marketplaces 中精确匹配 `user_id=o.seller_id AND site_id=o.site_id AND logistic_type=o.logistic_type`；store 必须 connected + verified。
   - 读取字段：order_id、shipment_id、updated_at、shipment_snapshot、status、logistic_type；SLA 只读取 checked_at / sla_status，且仅在 shipment_id 一致时使用。
   - 资格/时效：订单状态限制为 paid / payment_required / payment_in_process / confirmed；订单补偿 30 分钟 cadence，Shipment 60 分钟；每轮最多 8 个候选。按 store + owner + parent seller + application + topic + resource 检查 inbox/jobs/cooldowns，并检查全局 application_id 的 order_read_coordination 与队列容量。
   - 未知语义：shipment_snapshot 与当前 shipment_id 不一致或状态缺失时，不推断已发货/已签收；未知 checked 时间按待核实处理，不伪造 SLA 结论。
   - 来源：[CompensationSweep](../../backend/internal/notifications/compensation.go)。

4. **Customer question/message → Store recheck / customer notification upsert**
   - 官方 GET 前要求 `RequireStoreConnection(job.OwnerID, job.StoreID)` 和 `notificationStoreMatches`；401/403 被记为可恢复 Deferred，不伪装成永久身份冲突。
   - 写入事务内再次读取 store，谓词为 `id + owner_user_id + parent seller_id + status='connected' + marketplaces_status='verified'`，`FOR SHARE`；解析 marketplaces 后由 customerSeller 验证 notification user、source seller、site 与最终 child seller 一致。
   - 写入字段：store_id、owner_user_id、parent_seller_id、seller_id、site_id、topic、resource_id、related_id、status、body/translated_body/answer/direction、created_at、checked_at。
   - 幂等键：`(store_id, site_id, seller_id, topic, resource_id)`；冲突更新还要求 owner 与 parent seller 不变、旧 checked_at 不晚于新 checked_at，避免旧响应覆盖新状态。
   - 来源：[prepareCustomerNotification / recheckNotificationSiteSeller / writeCustomerNotice](../../backend/internal/meli/customer_notifications.go#L190-L275)。

**B. Copy / Collections / Media / Publication**

5. **meli private identity writer → meli_import_identities / own_products（未接入的代码路径）**
   - `commitImportIdentity` 当前只有私有方法定义与集成测试引用；对 main 的符号引用检索没有发现 public API / Worker caller。WB-06 当前活动单件复制链路不调用它，因此不得将此路径描述为已运行的身份归并/入库能力。
   - 若未来被调用，未解决 Legacy roots 按 owner_user_id + merchant_id 读取；身份 claims 按 owner + merchant + identity_kind + identity_value 查询与冲突检查；写入 claims 的唯一冲突键为 (owner_user_id, merchant_id, identity_kind, identity_value)。
   - 该 helper 锁店铺后生成随机产品 UUID并做全局 collision guard，再按 own_products.id + owner_user_id FOR KEY SHARE 锁定产品；传入的 create callback 必须插入这个预留 ID。当前 collections.InsertIndependentCopy 明确拒绝预先设置的 p.ID，因此不能直接作为该 callback；如要重新启用，必须先设计并测试兼容的事务内标准入库入口。
   - 生产 meli_import_identities 表存在但当前统计为 0 行；该 helper 与身份表应保持“预留/未激活”标注，不能算作现有批量复制闭环或活动跨模块路径。
   - 来源：[commitImportIdentity / identity claims](../../backend/internal/meli/import_identity.go#L250-L535)、[当前单件复制链路](../../backend/internal/meli/import_copy_tasks.go#L175-L270)、[标准入库对预设 ID 的拒绝规则](../../backend/internal/collections/independent_copy.go)、[WB-06 依赖审计记录 no public API / Worker caller](../architecture/WB-06-INDEPENDENT-PRODUCT-COPY.md)。

6. **meli copy use case → collections.InsertIndependentCopy（事务内调用）**
   - 进入入库前要求 candidate source owner = task owner、candidate merchant = task merchant、token snapshot seller = task merchant；锁 store 时按 id + owner + seller + connected + verified，并比较 access-token ciphertext、marketplaces JSON、expiry 快照，确保授权未在读取期间变化；随后锁 copy lease。
   - InsertIndependentCopy(ctx, tx, owner, product) 只创建独立 OwnProduct：写 source_platform/site/url/title、title、description、category、bullet_points、variants、listing_fields；拒绝外部 product ID、source_product_id、远端价格/币种、平台变体 ID、图片 URL/远端库存等不属于标准副本身份的字段；本地库存默认 99。方法接受调用方事务，不单独提交。
   - 来源：[copy task store/lease/complete path](../../backend/internal/meli/import_copy_tasks.go#L175-L270)、[InsertIndependentCopy](../../backend/internal/collections/independent_copy.go)。

7. **meli copy completion → media_refs（当前直接跨域写）**
   - 在与 OwnProduct 入库和 copy task 完成相同的事务中，按 JSON recordset 批量插入 `media_refs`，字段仅为 owner_user_id、own_product_id、variant_key、position、source_url、state、copy_error_code。
   - 非空且通过 URL 校验的 source_url → pending；空 URL → failed + source_missing。任务完成时按 `id + owner_user_id + task_kind='single_copy' + lease_token + lease_until>clock_timestamp()` fencing，写 product_id、image_plan、review、publication_blocked=true，并清空 lease/error。
   - 该写入保留跨域原子性，但绕过 Media owner 的写入入口；后续应由接受既有事务的窄 Media 方法承接，不能拆成跨服务 HTTP。
   - 来源：[completeCopyTask](../../backend/internal/meli/import_copy_tasks.go#L175-L270)。

8. **collections editor → meli_copy_tasks（跨域读写）**
   - 读取时 JOIN：`own_products p JOIN meli_copy_tasks t ON t.owner_user_id=p.owner_user_id AND t.product_id=p.id`；过滤请求 owner/product 且 `t.state='completed'`，`FOR UPDATE OF p`。
   - 读取字段：product revision/listing_fields，以及 task review、copy_reviewed_revision、publication_blocked；只允许当前 owner 的已完成复制商品进入图片墙。
   - 写入字段：confirm_review 更新 copy_reviewed_revision；图片编辑先 CAS/锁定 OwnProduct revision，再按 owner + product 更新 task 的 copy_reviewed_revision，避免图片编辑与其他字段 review 冲突。
   - 边界问题：`collections` 仍直接写 Copy owner 的内部状态 copy_reviewed_revision；这是明确的 P2 收口点，不应由通用 Repository 掩盖。
   - 来源：[readCopyImageState / EditCopyImages](../../backend/internal/collections/copy_images.go#L45-L285)。

9. **collections editor → media_refs / media_assets（跨域读写）**
   - 读取 slots 按 `owner_user_id=p.owner_user_id AND own_product_id=p.id`，只聚合 variant_key、position、state、asset_id、copy_error_code、copy_attempts，以及由 failed + source_url 非空推导的 can_retry。
   - retry 只更新匹配 owner + product + variant + position 且 state='failed'、source_url 非空的引用；设 pending、attempts=0、next_due=now，并清除 error/lease。
   - set_group 按 owner + product + variant `FOR UPDATE` 读取旧 slot；外部 asset 选择必须通过 `media_assets.owner_user_id=owner AND id=asset_id` 验证；只删除/重建受影响 media_refs 坐标，不删除 media_assets 原图。
   - 来源：[readCopyImageState / retry / setCopyImageGroup](../../backend/internal/collections/copy_images.go)。

10. **Media Worker → meli_copy_tasks / own_products / media_refs**
   - 领取查询 JOIN：`media_refs r JOIN meli_copy_tasks t ON t.owner_user_id=r.owner_user_id AND t.product_id=r.own_product_id AND t.state='completed'`；只领取 state=pending、next_due 已到且 lease 为空/过期的 slot，`FOR UPDATE OF r SKIP LOCKED`。
   - claim 仅返回 owner/product/variant/position/source_url/lease token/attempts/state；Media 不读取 copy task 的其他业务资料，也不更新 meli_copy_tasks。
   - 原图保存以 owner 为作用域；finish 先按 `own_products.id + owner_user_id` 锁商品，再按 owner/product/variant/position/lease token/lease 未过期/state pending/source_url 原值更新对应 media_refs。
   - 时效/未知语义：lease 120 秒；attempts 达上限后 failed/retry_exhausted；失去 lease 或 source_url 被编辑替换时旧 Worker 不能覆盖新 slot。
   - 来源：[CopyImageWorker readiness / claim / finish](../../backend/internal/media/copy_worker.go#L45-L115)。

11. **meli publication gate → own_products / meli_copy_tasks / store / publication input**
    - 同一事务先按 store id + owner + parent seller + connected + verified + token ciphertext + marketplaces snapshot + token expiry 锁店铺，再按 own_products.id + owner_user_id FOR UPDATE 锁商品并比较 revision；不一致时返回 conflict。
    - 复制门禁读取 meli_copy_tasks 中 owner_user_id + product_id 对应的 publication_blocked；true 时返回 ErrPublicationNotReady。
    - 后续 target approval JOIN：cbt_publication_inputs i JOIN meli_store_connections c ON c.id=i.store_id AND c.owner_user_id=i.owner_user_id；核验 store owner、seller、connected、verified、token ciphertext 与 marketplaces 快照未变；核验 own_product_id、product_revision、site_id、parent_seller_id、site_seller_id、listing_type_id、pictures_by_variant、approved_until，并 FOR UPDATE OF i。只有全部匹配才创建 publication attempt。
    - 未知/过期语义：approval 到期、revision 变化、授权快照变化或图片映射不匹配均 fail closed；不重复创建 active attempt。
    - 来源：[publication readiness gate / approved target](../../backend/internal/meli/product_publication.go#L245-L315)。

**C. Core / HTTP / Finance**

12. **httpapi → user_service_credentials / user_product_pricing_settings（handler 直接持久化）**
    - credentials 以 `(owner_user_id, kind)` 定位；写 provider/base_url/model/region/app_id/key_id/encrypted_data，revision 自增；删除也按 owner + kind；日志只记非密钥操作元数据。读取按 owner + kind。
    - pricing 以 owner_user_id 定位，字段为 package_fee_cny、fx_mode、manual_fx_rate、tiers、revision；更新使用 expected revision CAS，冲突返回 409；提交后回读，回读失败明确为“已提交但结果待核实”。
    - 这是层次耦合而非当前 owner 越权证据；后续若抽离，应保留 owner 谓词、revision 与未知提交结果语义。
    - 来源：[AccountServices save/lookup](../../backend/internal/httpapi/account_services.go)、[product pricing handler](../../backend/internal/httpapi/product_pricing.go)。

13. **Core app.users bootstrap（四个幂等入口）**
    - `collections/store.go`、`httpapi/account_services.go`、`httpapi/product_pricing.go`、`meli/oauth.go` 均只执行 `INSERT INTO app.users(id) ... ON CONFLICT DO NOTHING`，owner 来自已验证 Auth identity / 服务端 OAuth state，不接收客户端自选角色。
    - 不写 role、权限或 profile；它是 Core 身份外键按需建立，不代表四个模块分别拥有 users。
    - 来源：[collections](../../backend/internal/collections/store.go)、[account services](../../backend/internal/httpapi/account_services.go)、[product pricing](../../backend/internal/httpapi/product_pricing.go)、[OAuth](../../backend/internal/meli/oauth.go)。

14. **meli CopyTask status API → own_products / media_refs（只读状态投影）**
    - 主任务必须匹配 id + owner_user_id + task_kind='single_copy'；所有 media_refs 子查询均按 owner_user_id=t.owner_user_id AND own_product_id=t.product_id 过滤。
    - 读取 task 的 state、product_id、error_code、publication_blocked、review 数量、updated_at / finished_at；聚合 media_refs 的总数、pending、ready、failed（排除 source_missing）和 source_missing 数量。
    - own_products 子查询按 p.owner_user_id=t.owner_user_id AND p.id=t.product_id 读取 listing_fields，计算 gallery + SKU groups 中缺少 position 0 主图的组数；商品已删除时 MissingImageGroups 为 nil。
    - 语义：completed 只表示标准商品、初始图片引用和任务结果已原子提交，不表示图片 ready、local_ready 或可刊登；source_missing 与下载失败分开统计。
    - 来源：[GetCopyTask](../../backend/internal/meli/import_copy_api.go#L95-L140)。
15. **meli daily FX → daily_usd_cny_rates（全局表写入）**
    - 写入 accounting_day、observation_day、raw_rate、locked_rate、source；冲突键为 accounting_day，ON CONFLICT DO NOTHING。
    - 表无 owner_user_id；同一 accounting day 首次锁定后不由后续刷新覆盖。
    - 来源：[saveDailyFX](../../backend/internal/meli/daily_fx.go#L76-L83)。

以上访问契约说明当前确有少量直接跨域 SQL 写入（meli → media_refs、collections → meli_copy_tasks/media_refs），但没有证据支持机械拆包。后续只在这些已证实的写入点增加接受现有事务的窄 owner 方法，并保留上述 owner、store、site、logistic、seller、revision、lease 与时间边界。

## 5.3 最小收口建议

不创建通用 Repository、Factory、事件总线或空接口。后续只在真实跨模块写入点提供窄的 owner 入口，并允许调用方传入既有事务，以保留跨域原子性：

1. **Media owner**：提供事务内创建/替换/重试媒体引用的窄操作；Media Worker 独占资产状态、租约、重试和错误状态写入。
2. **Copy owner**：明确 `meli_copy_tasks` 的状态字段写入责任。特别处理目前由 `collections` 写入的 `copy_reviewed_revision`；不要让商品编辑器直接修改复制任务内部状态。
3. **只读契约**：固定 `collections`、`media`、publication 允许读取的复制完成状态/图片就绪字段及其 owner/store/product 作用域。
4. **事务协调**：WB-06 的事务可以继续由用例协调；调用 Media/Copy owner 的窄写入方法，不要求内部 HTTP/RPC。

这项收口应与 WB-06 图片闭环及后续获批切片协调，不应在本只读审计中改代码。

## 6. 现有 Core 字段与未来采购物流边界

目前采购相关事实分布在 Core：

- `meli_order_purchases` 保存订单级人工采购成本/采购关联字段；
- `meli_orders` 保存打包成本和财务证据；
- `product_groups` 保存 `procurement_raw_text`、`procurement_confirmed_facts`、包装重量/尺寸和采购成本。

这是当前产品工作台与财务合同的一部分，不代表采购物流扩展已实现独立数据所有权。

建议保持以下过渡规则：

- 现有人工采购/打包成本和财务确认数据继续由当前合同保护，不迁移、不自动覆盖。
- 未来采购物流扩展拥有新增的供应商、外部采购单、国内仓、货代和外部运单记录。
- 外部采购成本/履约事实通过明确入口提供给 Core；Core 保留官方订单/Shipment/财务计算口径。
- 在真实外部系统接入前，不新增通用 Provider 平台，不把现有字段强行迁到新模块。

## 7. Schema parity：当前 main 与生产库不一致

### 7.1 当前 main 的迁移定义

当前 main 的迁移定义包含 46 张业务表。生产 `app` Schema 实际只有 39 张。

生产缺少以下 7 张 main 已定义的表：

| 迁移 | 缺失对象 |
|---|---|
| 0038 | `media_assets` |
| 0038 | `media_refs` |
| 0039 | `meli_copy_tasks` |
| 0043 | `meli_copy_batches` |
| 0043 | `meli_copy_batch_groups` |
| 0043 | `meli_copy_batch_selections` |
| 0043 | `meli_copy_batch_group_evidence` |

另外：
- 0042 的 `meli_store_connections.display_name` 生产缺失。
- 0040/0041 依赖 `media_refs` 的 Worker/编辑字段与约束，因此当前生产也不具备这些结构。
- 0035 的 `scroll_id_updated_at`、`cursor_expiry_restarts` 在生产表中存在。
- 0034 的 `meli_import_identities` 在生产中存在。
- 0036 是财务证据数据重绑定迁移，不新增表/列，不能仅靠表清单确认是否完整执行。
- 0037 是保留缺号，不是生产缺失迁移。

### 7.2 迁移追踪限制

- `backend/migrations.Apply` 仅由显式 `api migrate` 子命令执行（`backend/cmd/api/main.go:47-62`）；普通服务启动不会执行迁移。
- 该 Go runner 没有记录每条业务迁移的独立版本账本。
- Supabase `list_migrations` 返回的是 Supabase CLI migration ledger，不等同于 Go `migrations.Apply` 中的业务迁移状态。

因此，应以生产 `pg_catalog` 的表、列、约束和索引指纹判断 Schema parity，不以 Supabase CLI migration 列表或某个版本号单独推断。

**发布门禁：** 在生产启用商品复制图片 Worker、批量复制 Worker/API 或依赖 `display_name` 的新后端代码前，必须核对部署二进制、实际 `DATABASE_URL` 指向的项目、迁移执行回执、完整约束/索引及专项 preflight。服务重启不会自动补迁移；不得把“新二进制已启动”当作 Schema parity。

A01 的操作顺序与停写、备份、显式迁移、迁移后验证及回滚边界，沿用[统一后端发布准备与安全验收](../architecture/UNIFIED-BACKEND-DEPLOY-PREP-20261206.md)的 DEPLOY-01–05 / §4–6。该文件中的 2026-12-06 生产身份、候选制品及门禁状态均为历史快照，不得当作当前生产状态；执行时必须重新核实。下列三方绑定是对既有发布门禁的补充，仍由发布负责人人工执行，不是自动化门禁：
1. **制品身份：** 固定候选二进制 SHA256、`go version -m` 中的 VCS revision，并确认 `vcs.modified=false`；记录实际执行 `api migrate` 的二进制 SHA。
2. **目标数据库身份：** 在生产主机从服务受保护的同一环境读取 `DATABASE_URL`，只在内存中解析 Supabase project ref；仅接受可明确验证的直连主机 `db.<project-ref>.supabase.co`，或 Supabase pooler 主机配合用户名 `postgres.<project-ref>` 的标准格式。自定义主机/用户名、格式不匹配或无法唯一解析时 fail closed，不猜测、不回退到本地推断。禁止输出完整 DSN、用户名密码或 token。通过该 DSN 建立 `BEGIN READ ONLY` 会话，记录 `current_database()`、`current_user`、`version()` 与 project ref，确认它们指向获批项目。
3. **迁移回执：** 在停写、备份与维护窗口门禁完成后，使用上述固定二进制和同一受保护环境显式执行 `api migrate`；当前 runner 会顺序重放嵌入式迁移链（main 0001–0043，0037 保留缺号），没有逐版本业务 migration ledger，且 `main.go` 给整个调用 15 秒 Context。不得假定它只执行“缺失迁移”；必须先在最新备份恢复出的 PG17 隔离库验证完整迁移链两次均稳定在 15 秒内，超时/部分失败即 BLOCKED，先独立修复迁移 runner 再申请发布。记录开始/结束时间、退出码、制品 SHA、VCS revision、目标 project ref，以及迁移前后 catalog 表/列/约束/索引指纹。迁移后再以同一目标库执行只读复核。
4. **禁止泄露：** 回执仅保存 project ref、DB identity、制品哈希、时间、退出码与脱敏 catalog 摘要；不得保存完整 DSN 或凭据。
5. **证据一致性：** 制品 SHA/VCS、目标 project ref/DB identity、迁移回执三者任一不一致或缺失均为 BLOCKED。该检查由发布负责人按清单执行，不得写成“自动验证”。

当前审计没有执行迁移；不得把本报告当成生产已具备 WB-06D 批量 Schema 的证明。

## 8. 性能基线（只作观察，不作优化承诺）

### 8.1 数据规模快照

| 表 | 近似行数 | 总大小 |
|---|---:|---:|
| `meli_published_listings` | 18,869 | 约 40.1 MiB |
| `meli_notification_inbox` | 1,841 | 约 13.0 MiB |
| `meli_listing_task_items` | 18,611 | 约 4.1 MiB |
| `meli_orders` | 339 | 约 1.3 MiB |
| `meli_order_dispatch_sla` | 112 | 约 80 KiB |
| `meli_listing_tasks` | 10 | 约 96 KiB |

以上 `n_live_tup` 为 `pg_stat_user_tables` 估算行数，不是 `COUNT(*)` 精确行数；大小为 `pg_total_relation_size`，包含表、索引与 TOAST。全 39 张表的行估计/死元组/大小见证据附录 §5。

### 8.2 pg_stat_statements 观察

统计重置时间：2026-11-16 05:56:56.468278 UTC。统计包含后台 Worker、运维 COPY/备份及历史请求；不能直接当作某个用户请求的 p95。

排除 COPY/导出语句后，观察到的高频应用 SQL 平均执行时间大致为：
- store seller 映射：约 0.426 ms（queryid `2393794063548838323`）；
- 订单 upsert：约 0.778 ms（queryid `6078907016020712735`）；
- notification admission：约 2.470 ms（queryid `-4646313938504551592`）；
- listing task status 汇总：约 2.565 ms（queryid `8544861452540762037`）；
- order/dispatch 汇总：约 7.370 ms（queryid `8902363205517336578`）；
- notification receipt 清理/补偿查询：约 8.104 ms（queryid `-4248858456371297444`）。

这些是当前 `pg_stat_statements` 聚合均值，不是请求 p95；对应 calls、max 和统计重置时间见证据附录 §6。

部分最大执行时间达到约 0.5–1.3 秒，需结合具体调用窗口、锁等待和应用端耗时进一步定位。高频扫描主要出现在小型任务/协调表（例如 notification jobs、listing tasks），在当前行数和均值下不足以证明索引缺失或需要重构。

`meli_notification_inbox` 在 2026-12-11 05:38:14 UTC 快照：heap 568 kB、索引 12 MB、总大小 13 MB；估算 1,841 live rows、331 dead tuples。最近一次 autovacuum 为 04:56:37 UTC（累计 288 次），最近 autoanalyze 为 05:33:37 UTC。该表持续有写入，dead tuple 估算会随时间波动；建议继续观察，不据此立即重建索引。查询与结果见证据附录 §9。

**性能结论：** 当前数据规模没有证据支持“为了模块化而优化 100 倍”或大规模 SQL 改写。保留现有索引与 Worker 状态机；后续只对可复现的慢查询、轮询频率或锁竞争建立 AB 对照。

## 9. Supabase Advisor 安全观察

当前 Supabase Issues/Advisor 快照返回 **6 条 warning、0 条 critical**；另有三类 informational 结果：RLS enabled/no policy 39 项、unindexed foreign keys 16 项、unused indexes 7 项。安全/性能/健康三类检查均返回 complete。

1. 5 个 product-group trigger function 被标记为 mutable search_path：
   - `bump_product_group_source_content`
   - `bump_product_group_source_facts`
   - `invalidate_product_group_member_inputs`
   - `invalidate_product_group_owned_inputs`
   - `mark_product_group_source_unavailable`
2. Supabase Auth 的 Leaked Password Protection 当前未启用。

对 5 个函数进一步核对：
- 均为 SECURITY INVOKER，不是 SECURITY DEFINER；
- 函数体中的业务表引用使用 `app.*` 完整限定；
- anon/authenticated/service_role 没有 `app` Schema USAGE；
- 函数默认 EXECUTE 权限存在，但私有 Schema 不可见。

因此 search_path 项是低优先级纵深加固，不是本次发现的可直接利用跨租户入口。可在独立迁移中固定 `search_path = pg_catalog` 并显式收紧 PUBLIC EXECUTE；不得与本审计混合实施。Leaked Password Protection 是独立 Auth 配置事项，也没有在本次更改。RLS no-policy、未索引 FK 和未使用索引均按 informational 记录；其中 app schema 私有、无 Data API 授权的设计边界仍需保留，不能把 Advisor informational 自动转成无差别 DDL。完整结果见证据附录 §7。

## 10. 发现与后续优先级

| ID | 发现 | 级别 | 建议处置 |
|---|---|---|---|
| A01 | 生产 Schema 比 main 少 7 张表及 `display_name` 列 | P1 发布门禁 | 生产部署前完成制品 SHA/VCS ↔ 目标 project ref/DB identity ↔ 显式 `api migrate` 回执三方人工核验；重启不触发迁移；本次不执行 |
| A02 | `collections` 与 `meli` 直接跨域写 `media_refs` / `meli_copy_tasks` | P2 | WB-06 图片闭环中按 owner 入口收口，保留事务原子性 |
| A03 | 旧表 owner 与 parent/store 关系多为分离 FK | P2 | 按真实关系逐表评估组合 FK；`meli_store_connections` 父表需先具备 `UNIQUE(id, owner_user_id)`；先核对现存数据，禁止大范围机械迁移 |
| A04 | DB pool 通过 `collections.Store.DB` 暴露给多个包 | P2 | 保留单 pool；新代码通过数据所有者的窄方法访问，不再扩散裸 SQL |
| A05 | `httpapi/account_services.go`、`httpapi/product_pricing.go` 直接持久化 | P3 | 后续将保存/读取移动到各自数据所有者服务；不新建空 Repository |
| A06 | `meli` 包同时承载 Core 与复制/售后/财务逻辑 | P3 结构观察 | 不立即拆包；WB-06 P0 闭环后按真实替换边界渐进处理 |
| A07 | `product_groups` 和 `meli_order_purchases` 含当前采购/包装事实 | P2 过渡边界 | 旧字段保留 Core 契约；未来采购物流只通过事实入口接入，不直接覆盖 |
| A08 | 5 个 trigger function mutable search_path | P3 | 独立安全加固迁移，固定 search_path 并收紧执行权限 |
| A09 | Auth Leaked Password Protection 未启用 | P3 / 独立 | 管理员在 Supabase Auth 配置中评估启用 |
| A10 | Worker 队列表存在高频轮询统计 | 观察 | 先建立周期/负载基线；没有证据不改调度和索引 |

### 推荐执行顺序

1. **继续保障 WB-06 商品批量复制 P0。** 当前审计不改变 D3.5 暂缓决定。
2. 在复制图片/Worker 后续变更中，先落实 A02：Media/Copy 数据写入责任与窄事务入口。
3. 另行安排 A03 的 owner 组合 FK 设计和真实数据预检，不与 WB-06 功能开发混为一个大 PR。
4. A04/A05 只在真实新增跨模块访问或相关文件改动时逐步收口。
5. A01 是生产发布门禁；不要在审计 PR 中执行迁移。
6. A08/A09 作为独立安全配置/迁移任务，不扩大 ARCH-OPT-01 代码范围。

## 11. 本次未做事项

- 未创建/修改/删除任何业务表或数据。
- 未执行生产迁移、重启、配置修改、Worker 启用、OTA。
- 未拆分 Go 包、移动目录、创建 Repository/Interface 框架。
- 未修改商品复制、售后、采购物流或财务业务逻辑。
- 未运行 Go/React/Windows 构建；本工作包是只读审计报告，CI 只验证文档范围。
- 未确认线上 Go API 实际数据库登录角色；需要在服务器上用受控只读方式核实。
- 未执行生产迁移或业务写入；本次生产证据仅来自显式只读事务及 Supabase 元数据/Issues 读取。

**最终结论：** 数据模型和授权路径整体可继续演进；现阶段最需要修正的不是目录结构，而是复制/媒体之间的跨模块写入责任，以及旧表缺少的 owner-parent 组合约束。生产 Schema parity 是独立发布门禁，必须依赖显式 `api migrate` 和可追溯的三方回执，不能依赖服务重启。21 项新建可复现关联检查均为 0 mismatch，但原始临时 SQL 未留存的历史限制已明确记录。保留集成式 Core，不做全仓拆分。
