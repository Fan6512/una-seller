# CBT-PUBLISH-001 · C0 契约确认单

**审批状态** · 公共 API 文档于 2026-11-23 核对。当前主账号、获批测试账号及账号专属字段均为 `UNVERIFIED` / `MANUAL_PENDING(CBT_TEST_ACCOUNT)`。真实发布、图片上传和 Windows GUI 验收分别等待 `MANUAL_PENDING(CBT_PUBLISH_AUTHORIZATION)`、`MANUAL_PENDING(CBT_IMAGE_UPLOAD_AUTHORIZATION)` 和 `MANUAL_PENDING(WINDOWS_GUI)`。

| 核对项 | 官方公开契约 | 实际账号待确认 |
| --- | --- | --- |
| 主账号、标签与子卖家 | `GET /users/me` 读取 CBT 主账号及全局 `status.sell.allow`，`GET /users/{merchant_id}` 查 `tags[]`。`GET /marketplace/users/{merchant_id}` 读取子卖家的 `user_id`、`site_id`、`logistic_type`，响应也可包含 `business_model`、`pricing_model`、`user_product`。子卖家映射提供配置线索，站点刊登权限须单独核实。 [用户映射] [User Products] [全托管] [卖家权限] | `UNVERIFIED` · 发布模型、启用标签、站点销售权限、Seller ID、物流及业务模式。 |
| Standard UP 创建 | 确认 `user_product_seller` 已启用且账号适用 Standard UP 后，单个 Siteless UP 用 `POST /global/items`，新 Family 批量用 `POST /global/user-products/families`。每个变体是独立 UP，同 Family 共享 Family ID。发送官方 `pictures[].id`，请求省略传统 `variations[]` 和 `title`。已有 UP 增加站点时复用其 ID，公开路径为 `POST /global/user-products/{siteless_id}`。 [User Products] [变体与家族] | `UNVERIFIED` · 账号适用性、变体和增站权限。 |
| Legacy 创建 | 仅在确认账号仍有 Legacy 资格时使用。初次创建用 `POST /global/items`，添加站点用 `POST /global/items/{CBT_ITEM_ID}`。官方正逐步停用 Legacy，缺少 UP 标签时仍须确认旧模型资格。 [Legacy] | `UNVERIFIED` · 旧模型资格及创建权限。 |
| Fully Managed 创建 | 任一子卖家返回 `business_model = "CBT CN Fulfillment Managed"` 是官方全托管线索；UNA Seller 店铺级模式判定见下节，须全部映射子站点一致，混合时保持 `undetermined`，按站点核实后再选路。`user_product_seller`、`warehouse_management` 可辅助判断。指南以 `POST /global/items` 创建 Siteless UP，发送 `family_name`、CBT 类目、官方图片 ID、必需属性及根级 `global_net_proceeds`。平台分配站点、曝光、买家价格、币种和库存。请求省略 `sites_to_sell`、`price`、`listing_type_id`、`currency_id`、`available_quantity`。 [全托管] [卖家权限] | `UNVERIFIED` · 当前账号是否全托管、平台实际分配的站点及可用的 Family 创建方式。 |
| 商品成色 | Standard UP 以 `attributes[].id = ITEM_CONDITION` 表达成色。当前概览只列 `New`，`values[].id` 为 `2230284`。Legacy 指南也以该属性替代根级 `condition`。全托管指南同时要求根级 `condition` 和 `ITEM_CONDITION`，列出的根级值为 `new`、`used`，可核对的属性示例是 `New`。 [User Products] [Legacy] [全托管] | `UNVERIFIED` · 实际账号及类目的允许值，尤其全托管 `used` 是否受支持及所需属性值。 |
| 回读与结果 | UP 用 `GET /user-products/{siteless_id}`、`GET /marketplace/user-products/{siteless_id}/mapping`、`GET /sites/{site_id}/user-products-families/{family_id}` 和 `GET /marketplace/items/{item_id}`。Legacy 可用 `GET /items/{CBT_ITEM_ID}/marketplace_items`。按实际子卖家、站点和物流核对各结果。全托管创建示例仅返回主体和 Family ID，站点结果需回读。 [变体与家族] [全托管] [刊登查询] | `UNVERIFIED` · 现有测试商品的回读权限、无返回 ID 时的稳定关联及可见延迟。 |
| 标题与描述 | Standard UP 以根级 `family_name` 为家族名称，由平台生成站点标题。创建示例以根级 `description.plain_text` 提交纯文本描述。同 Family 使用同一基础名称，已产生销售时受改名限制。概览描述了 `sites_to_sell` 创建时的站点覆盖能力，更新示例使用 `listing_sites[].listing_id` 定位目标，并展示站点级 `family_name`、`description.plain_text`。Legacy 指南使用英文 `title` 和纯文本描述。全托管指南明确列出根级 `family_name` 及 Family 更新的 `common_data.description`。C 只读取产品箱已采纳保存的三语 `listing_fields.titles` 与 `listing_fields.descriptions`（正式待刊登素材）；顶层旧版 `description` 只能在用户明确审核同意后作为后备，不静默覆盖正式译文。卖点 `listing_fields.bullet_points` 保持独立，不自动拼入描述。并读取官方类目 ID、官方属性、图片、变体与站点销售条件。中文类目名仅供阅读，提交使用官方 ID 与官方属性。 [User Products] [变体与家族] [Legacy] [全托管] | `UNVERIFIED` · 当前账号新增时可接受的站点覆盖字段、标题与描述语言及长度、全托管创建描述支持。 |
| 价格、目标站点、销售条件 | Standard UP 创建以 `sites_to_sell[]` 指定 `site_id` 和 `logistic_type`。指南按计价模型使用 `price` 或 `global_net_proceeds`，创建示例展示根级 `global_net_proceeds`，站点更新示例展示 `listing_sites[].net_proceeds`。Legacy 指南列出 USD 的根级及站点 `price`，启用净回款时用 `sites_to_sell[].net_proceeds`。Fully Managed 创建用根级 `global_net_proceeds`，站点价格、币种和库存由平台决定。UP 库存归 Siteless 主体，站点回读独立记录。 [User Products] [变体与家族] [Legacy] [全托管] | `UNVERIFIED` · 实际账号创建时可写字段的层级、各站点币种及精度、库存权限及同站同物流的独立销售条件数量。 |
| 图片 | 官方上传是 `POST /pictures/items/upload`，用 multipart 字段 `file` 取得官方图片 ID。UP 创建用 `pictures[].id`。格式与大小按官方规则及目标类目确认。 [图片] [User Products] | `UNVERIFIED` · 获批账号上传权限、处理状态、图片 ID 的复用范围。 |
| 预检与错误 | `GET /categories/{id}`、`GET /categories/{id}/attributes`、`GET /marketplace/users/cap` 可检查类目、属性和站点额度。全托管文档把 `POST /global/items/validate` 标为仅 staging。发布验证错误含 `error`、`status`、`cause[]`，各 cause 可带 `cause_id/type/code/references/message`。公开示例显示顶层 200 可同时含成功和失败的 `site_items[]`。 [验证] [Legacy] [全托管] [站点结果] | `UNVERIFIED` · 获批测试环境中可用的无创建副作用预检端点、匹配当前账号的错误样本。 |

## 店铺经营模式与商品刊登模式独立合同（AUTH-02 / STORE-MODE-01 候选）

- 原 C0 的 routing `business_model` / `ClassifyPublicationEvidence` 和 CLI 保持 main 原合同。独立 `official_business_model` 只保留七项允许枚举，缺失为 unverified，未识别为 unknown；不记录原始未知字符串。
- 私有 PG17 `app.meli_store_mode_checks` 独立保存经营证据、版本、完整 owner/store/seller/site/logistics/child identity 指纹、核实时间、尝试 lease 与失败退避。候选迁移 0047 只在隔离 CI 验证；生产迁移、部署另待审批。
- 新授权复用既有三次 C0 GET；同身份及映射下已经有效的经营证据独立保留，旧刊登证据仍按原授权安全合同失效及重取。历史店铺由店铺管理页面调用 `POST /api/v1/stores/{id}/operating-mode/ensure`，仅使用已有效的 access token，绝不触发 OAuth refresh 或平台 POST，不修改原刊登证据。普通列表 GET 不触发任何平台读写。
- 共享 C0 准入表 `app.meli_cbt_read_leases` 串行化历史 ensure、授权后 C0、原手动刊登探针；自动 30 秒租约 / 8 秒调用，原手动 60 秒租约 / 40 秒调用，旧手动 10 秒冷却保留。租约忙不消耗经营尝试预算；授权本身的身份/映射 GET 不属于 C0 准入范围。回写 CAS 匹配当前授权密文、映射、owner、seller、版本、lease；网络调用期间不占用数据库事务/连接。经营模式失败按 5/15/30/60 分钟退避，第五次暂停；同 scope 的崩溃/过期尝试也消耗预算，成功或重新授权/身份映射/版本变化恢复。持久化有效证据再次打开页面不请求平台。历史自动检查每进程最多四个，页面逐店串行，不新增后台 Worker。
- `operation_mode` 与 `listing_mode` 独立显示。CN/US Drop Shipping 且 remote 统一为 self_shipping；中国 IDS/FTI 细分仍 UNKNOWN，不使用入驻渠道字段。CN Fulfillment 为中国仓，半托仍待权威证据。全托/本地仓/美国仓/中转只按对应官方枚举识别。不同已知组为 mixed，未知不默认自发货。显式 user_product=true 为 UP，false 为 Legacy 候选，缺失待核。字段未知或缺失是实际观察时保持未知，不反复自动猜测；身份、映射、证据版本改变或证据无效时补核。所有展示模式不代表任何刊登写入权限。
- UI 显示待核实/核实中/失败退避/已暂停/已取证，经营模式无需手动按钮；仅在原刊登证据缺失或路由未知时保留高级诊断的「核实刊登模式」入口。原刊登证据与经营证据独立持久化。此次仍为 Draft/HOLD；真实平台、联合 CI、PG17 反例、实际 UI 独立验收尚待完成。

## C0 模式识别与店铺映射边界（2026-11-24）

探针现会在脱敏 JSON 中输出 `publication_mode` 与 `mode_evidence_level`，供后续 UNA Seller 店铺模式配置使用：

- `fully_managed`：**全部**已核实子站点一致返回 `business_model = "CBT CN Fulfillment Managed"`，且主账号允许销售；混合、缺失或未知值保持 `undetermined`，并保留逐站点脱敏证据。
- `standard_up`：主账号允许销售、UP 标签 present、warehouse_management absent，全部已核实子站点均为 remote 且明确启用 UP，无明确全托管业务枚举。缺失和未知的 business_model 使用同一门槛，不因字段缺失降低要求。这是只读路由候选，不是最终商业模式或写权限证明。
- `legacy_candidate`：账号没有 UP 标签，也未返回已启用的子站点 UP；**仅是待确认的旧版候选，不能据此使用 Legacy POST**。
- `undetermined`：标签缺失、业务模式未知且不满足上述独立证据组合、站点矛盾、账号销售状态不明等；必须人工确认，不能按默认模型发布。

`mode_evidence_level = c0_read_only_not_publish_approved` 始终表明只是发布模型只读识别，**不等于具备创建或图片上传权限**。模式名称只用于 UNA Seller 内部适配，绝不修改 Mercado Libre 官方账号类别。没有真实账号脱敏输出前，不得将当前已连接店铺设成任何确定模式。

实际执行必须在持有有效授权、可安全刷新 OAuth Token 的受控环境中进行；不得读取 Supabase 存放的加密 Token 并尝试绕过 Go 解密，也不得把 Token 发到 GitHub Issues、聊天或日志。完成真实三次 GET 后，以官方证据将店铺按 `publication_mode` 分类，并额外核对官方可写接口权限；已合并 PR #85 已包含只读探针、独立私有证据表、店铺模式显示及基于授权记录中全局唯一 Seller ID 的单进程 10 秒触发冷却（HTTP 429 返回 `Retry-After: 10`）；生产迁移与 Go API 部署已获批准并完成；真实 C0 已成功返回并持久化一份脱敏证据，旧分类器因非全托管业务枚举被归为 `other` 而显示 `undetermined`。修订分类器后必须在获批的新服务版本上重新触发真实 C0，不能直接改数据库模式。C1 发布前仍必须逐站点核对创建/图片上传权限，不能把店铺级模式当作站点级写入授权。断开连接可保留历史证据，但任何消费者读取当前证据必须同时按 owner、store 关联连接记录并要求 `status = 'connected'`。

### 2026-11-24 实际只读证据与规则依据（1 个账号）

生产 C0 时间：2026-11-24T05:48:14Z（UTC）。旧分类器输出 undetermined。主账号 sell_allowed=enabled、user_product_seller=present、warehouse_management=absent；映射已验证。以下为已保存的脱敏证据，不含任何用户 ID、令牌或原始响应：

| site_id | logistic_type | business_model（脱敏） | pricing_model | user_product |
|---|---|---|---|---|
| MLB | remote | other | net_proceeds | enabled |
| MLM | remote | other | net_proceeds | enabled |
| MLC | remote | other | net_proceeds | enabled |
| MCO | remote | other | net_proceeds | enabled |
| MLA | remote | other | net_proceeds | enabled |

官方 [全托管](https://global-selling.mercadolibre.com/devsite/zh_cn/quan-tuo-guan) 和 [全托管产品发布](https://global-selling.mercadolibre.com/devsite/zh_cn/quan-tuo-guan-chan-pin-fa-bu)（2026-11-24 核对）：全托管的主识别依据是任一子站点明确的 CBT CN Fulfillment Managed；全托管物流为 fulfillment，标准 CBT 为 remote；仓储与 UP 标签均非全托管独有，标签缺失本身不能证明非全托管。UNA Seller 对混合站点保持未确认，不把部分全托管证据提升为整个账号的统一刊登权限。

**待独立核实**：原始 business_model 已被既有生产探针归为 other，无法由持久化证据还原，不能断言其原始值一定是非全托管枚举，也未独立核验该账号卖家后台的 UP/全托管状态。只观察到一个真实账号，标准 UP 规则是基于一致证据的保守本地识别候选。后续在受控授权环境中核对原始业务枚举（仅记录已审查、无敏感内容的枚举），并与卖家后台或官方资料交叉确认；不向日志、公开仓库输出未知原始值或响应。C1 实际写入前必须完成此独立核验和逐站点能力验收，不能仅凭本地分类器输出选路。修订后的 #87 已于 2026-11-24 部署生产并完成现有账号真实 C0 复验；见 [生产升级与真实 C0 验收摘要](GO-API-PR87-DEPLOY-REPORT-20261124.md)。原始枚举及独立后台核实仍未执行，禁止由 C0 自动推导写权限。

新授权或重新授权成功提交后，由 Go 服务基于该次授权的凭据和已验证映射自动尝试一次 C0（额外最多 8 秒；映射未核实或同店 C0 准入忙则不发起请求；可经原刊登诊断恢复）。失败不回滚已成功授权。原刊登证据的普通 Token 续签、打开或刷新店铺列表不重复取证；独立经营模式自动补核另见 AUTH-02 合同，不写入原刊登证据。回写锁定连接记录并匹配授权密文及映射快照，拒绝断开、授权替换、映射变化及过时并发取证。旧版店铺卡片曾使用 UP、传统、全托、待检测四种兼容标签；AUTH-02 候选改为独立经营与刊登双维度。legacy_candidate 始终是待确认候选，不能据此使用 Legacy 写接口。undetermined 与无证据均显示待检测，由悬停说明及最近取证时间区分，C0 仍不代表写入授权。

## 负责人只读验证

在获批的 CBT 测试账号环境运行。PowerShell 7，从仓库根目录构建到本地临时目录，使用 Go 1.26。

```powershell
$probe = Join-Path ([IO.Path]::GetTempPath()) ('una-cbt-probe-' + [guid]::NewGuid() + '.exe')
Push-Location backend
try {
    go build -o $probe ./cmd/cbt-publish-probe
    if ($LASTEXITCODE -ne 0) { throw 'probe build failed' }
    $env:MELI_CBT_PROBE_TOKEN = Read-Host -MaskInput 'Approved CBT test access token'
    & $probe
    if ($LASTEXITCODE -ne 0) { throw 'probe failed' }
} finally {
    Remove-Item Env:MELI_CBT_PROBE_TOKEN -ErrorAction SilentlyContinue
    if (Test-Path -LiteralPath $probe) { Remove-Item -LiteralPath $probe }
    Pop-Location
}
```

探针只对固定的官方 HTTPS 主机依次执行三次 GET。`GET /users/me` 核对 CBT 身份及全局销售状态。`GET /users/{merchant_id}` 读取 `user_product_seller`、`global_seller`、`warehouse_management` 标签。`GET /marketplace/users/{merchant_id}` 读取子卖家映射，输出按次运行匿名的 Seller ID、站点和已识别的配置值。`UNVERIFIED` 表示字段缺失或尚未核实，`unrecognized:<value>` 表示字段存在、未识别但符合安全枚举字符白名单（小写字母、数字、下划线，且长度受限）的配置值；无法安全显示时仅输出 `unrecognized`，`absent` 表示已返回的标签数组不包含该标签。探针结果仅用于确认身份、标签和子卖家映射，刊登权限、图片能力、预检、创建字段和商品读回需另行核实。计价枚举值如 `listing_price`、`net_proceeds` 保持原义，刊登字段映射仍需核实。 [计价枚举]

负责人在获批的 CBT 测试账号下确认主账号身份、实际发布模型及各目标子卖家，复核脱敏后提交证据。可用已有测试商品对照表中回读、SKU 查询、金额及文案字段，记录测试日期、端点、HTTP 状态、站点匹配关系和脱敏字段形状。当前仓库 Fixture 均为合成；单个实际账号的 C0 只读路由分类已经通过生产复验，原始业务枚举、后台独立模式确认、图片上传与创建能力仍为 `UNVERIFIED`。

## 数据库迁移草案 · 待审批

两张私有 `app` 表沿用 [Go 服务的 RLS 约定](../../backend/README.md)。两表均启用 RLS，只通过 Go 服务访问。`anon`、`authenticated` 角色无授权，表不暴露给 Data API。当前 Go 数据库角色作为表所有者可绕过 RLS，所有读写、回读和审计查询必须按服务端已认证的 `owner_user_id` 隔离。提交事务须核对 `app.own_products` 和 `app.meli_store_connections` 同属该 owner，并确认当前店铺连接及目标站点映射。子身份及尝试都通过已核对归属的父身份关联。`requested_by` 来自服务端已认证用户。

| 草案表 | 最小字段及约束 |
| --- | --- |
| `cbt_publication_identities` | `id, owner_user_id, own_product_id, store_id, parent_id, scope, publication_model, variant_key, site_id, logistic_type, platform_id, platform_seller_id, creation_id, state, active_request_id, active_request_deadline, created_at, updated_at, last_verified_at`。站点行保存实际金额字段、币种、支持的库存和销售条件及平台状态。主体行保存共享库存或净回款。金额用 PostgreSQL `numeric`，平台 ID 以字符串存储。 |
| `cbt_publication_attempts` | `request_id, identity_id, requested_by, payload_sha256, submitted_at, completed_at, platform_http_status, platform_id, error_code, error_detail_redacted, outcome`。主键 `(request_id, identity_id)`。同一远端调用的多主体和站点行共享 `request_id`、执行人和精确请求体的 SHA-256。以 32 字节摘要和脱敏错误保留审计证据。 |

- **唯一约束** · 主键 `id`，服务端在首次创建意图时生成随机 UUID `creation_id`，客户端不得指定；按 `(owner_user_id, creation_id)` 唯一，安全重试沿用原值。该 ID 仅用于本地关联，不代表平台支持服务端幂等。按 `scope` 建部分唯一索引，Family 键为 `(owner_user_id, own_product_id, store_id)`，Siteless 或 Legacy 主体键为同一组字段加稳定 `variant_key`。无变体使用固定键，现有变体的键来源待审批。站点键为 `(parent_id, site_id, logistic_type)`，若确认同站同物流需要多个独立销售条件，再加对应身份维度。已关联的 `platform_id` 以 `(store_id, scope, platform_id)` 局部唯一。尝试表对 `outcome = 'submitting'` 的 `identity_id` 局部唯一。模型切换前须核对旧主体和新主体的归属关系。
- **时间戳与查询索引** · 所有时间用 `timestamptz`。`created_at` 和 `submitted_at` 由写入事务记录，`updated_at` 随状态或条件更新，`completed_at` 记录尝试结果，`last_verified_at` 记录匹配回读。按 `(identity_id, submitted_at DESC)` 查尝试历史，按 `(owner_user_id, active_request_deadline)` 对 `submitting` 行建部分索引供恢复查询。按 owner、产品、店铺读取 Family 或主体时复用相应作用域唯一索引的前缀，站点按 `parent_id` 查。
- **提交和回读** · 在短事务按唯一键建立初始 `not_attempted` 身份，按固定顺序锁定受影响的 Family、主体和站点，拒绝同一身份并发或待核实的再次提交。写入 `submitting`、请求标识、截止时间和尝试行，提交事务后才调用远端。回写或恢复时以当前状态和 `active_request_id` 为条件，保证过期回包无法覆盖更新结果。平台确认 ID 与匹配结果后进入 `success`，明确拒绝记 `failed`。超时、502、断线、截止仍无结果或缺少可信结果记 `pending_verify`，先按已知 ID 回读。官方搜索提供 `seller_sku`，须验证实际模型能保存并完整查回稳定 SKU。匹配有歧义、空结果或未核实归属时保持 `pending_verify`。确认原请求未创建目标后，可将待核实状态更新为 `failed` 并记录核实依据，之后才接受用户明确重试。站点重试按模型复用已关联的 Siteless UP 或 Legacy CBT 主体及经批准的增站入口。 [SKU 查询]
- **范围和审批** · C1 包括创建、结果回读及安全重试。已刊登商品的暂停和关闭在 C1 范围之外。账号模型、变体键、同站同物流销售条件基数、全托管站点来源、金额精度和 SKU 回读均为 `UNVERIFIED`。收到脱敏账号证据并获负责人批准后才确定正式 DDL 和迁移编号。`0010` 由未合并的 #66 预留，`0011` 已由 #77 使用，已合并 #85 新增 `0012`（仅 C0 脱敏证据表，2026-11-24 已执行生产迁移；#87 未新增迁移）。C1 正式迁移编号另行审批。

### 多站点结果预览 · 合成数据

示例为标准 UP 的假设响应。一次提交共用已确认主体 `U1000`，三个目标分别展示结果。

| 范围 | 证据 | 显示结果 |
| --- | --- | --- |
| Siteless UP | 可信响应返回 `U1000` | `success` |
| MLM / remote | 返回匹配子卖家和刊登 ID `MLM1001` | `success` |
| MLB / remote | 站点返回明确拒绝及 `item.max_limit_publish` | `failed` |
| MCO / remote | 响应缺少该目标结果 | `pending_verify` |

[用户映射]: https://global-selling.mercadolibre.com/devsite/en_us/support-for-integrators/items-and-searches-global-selling
[User Products]: https://global-selling.mercadolibre.com/devsite/user-products-cbt
[变体与家族]: https://global-selling.mercadolibre.com/devsite/en_us/pricing-reference/price-per-variation-cbt
[全托管]: https://global-selling.mercadolibre.com/devsite/fully-managed-product-publishing
[Legacy]: https://global-selling.mercadolibre.com/devsite/global-listing
[刊登查询]: https://global-selling.mercadolibre.com/devsite/items-and-searches-global-selling
[图片]: https://global-selling.mercadolibre.com/devsite/manage-sales-global-selling/pictures
[验证]: https://global-selling.mercadolibre.com/devsite/validations-cbt
[站点结果]: https://global-selling.mercadolibre.com/devsite/en_us/user-products-cbt/create-an-item-with-size-chart
[SKU 查询]: https://global-selling.mercadolibre.com/devsite/en_us/validations-cbt/items-and-searches-global-selling
[计价枚举]: https://global-selling.mercadolibre.com/devsite/en_us/size-chart-validation/manage-promotions-gs
[卖家权限]: https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt/fully-managed
