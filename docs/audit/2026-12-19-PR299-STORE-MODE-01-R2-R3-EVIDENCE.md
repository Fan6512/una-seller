# PR #299 · STORE-MODE-01 · R2 / R3 真实账号只读对照取证

- 证据日期：2026-12-19（UTC 05:23:32，北京时间 13:23:32）
- 关联 PR：#299 `feat(meli): STORE-MODE-01 independent store operating evidence`（Draft / HOLD）
- 目标：在现有授权数据中精确匹配 R2 普通自发货样本 [R2 昵称脱敏] 与 R3 FTI 候选 [R3 昵称脱敏]，核实店铺名称与 Seller ID 对应关系，并对两账号执行相同范围的只读 GET，比较可区分字段。
- 约束：仅只读 GET；未重新授权、未刷新 Token、未执行平台写入、未部署/迁移；Token 仅在受控生产主机内存中用于请求，不落盘、不输出；个人/联系/证件字段脱敏；原始响应体只记录 SHA-256，不保留原文。
- 本地受控证据：`.workbuddy/artifacts/store-mode-01/`（脱敏 JSON、脚本与独立报告；不纳入 Git）。

## 结论摘要

1. 两店铺均在 `app.meli_store_connections` 中以 `(nickname, seller_id)` 精确命中唯一记录，且 `GET /users/me` 返回 `id`、`nickname` 与记录双向一致：[R2 昵称脱敏] ↔ `[R2 Seller ID 脱敏]`，[R3 昵称脱敏] ↔ `[R3 Seller ID 脱敏]`；授权状态均为 `connected`、站点映射 `verified`，各有 5 个站点（MLB/MLM/MLC/MCO/MLA）。
2. 两账号 6 次只读请求全部 HTTP 200；业务/物流字段完全相同：`logistic_type=remote`、`business_model=CBT CN International Drop Shipping`、`pricing_model=net_proceeds`、`user_product=true`。
3. **未发现能可靠区分普通自发货与 FTI 的字段。** 唯一差异 `context.source` / `context.flow` 仅表示注册/入驻渠道，不是官方业务模式或履约判据。
4. 因此：R2 按负责人指定作为普通自发货样本；**R3 的 FTI 判定保持 UNKNOWN**，不将 FTI 写成已验证事实；按 AUTH-02 的保守映射，该官方枚举的普通 IDS/FTI 细分身份待区分，不强行归类。

---

## 报告一 · R2 普通自发货样本 · [R2 昵称脱敏] · 真实只读取证报告

- 报告编号：R2
- 样本角色：负责人指定的普通自发货样本
- 执行时间：2026-12-19T05:23:32Z（北京时间 13:23:32）
- 接口基址：`https://api.mercadolibre.com`
- 约束：仅使用现有授权执行只读 GET；未刷新/重授权；未调用平台写入接口；未记录 Token；原始响应体仅计算 SHA-256，不落盘；个人/联系/证件字段全部脱敏。

## 1. 店铺与 Seller ID 对应核实

| 项目 | 值 |
|---|---|
| 店铺名称（DB `nickname`，精确匹配） | [R2 昵称脱敏] |
| 对应 Seller ID | `[R2 Seller ID 脱敏]` |
| 内部 store_id | `[内部 ID 脱敏]`（脱敏） |
| 授权状态（DB `status`） | `connected` |
| 站点映射状态（DB `marketplaces_status`） | `verified` |
| 现有凭据 | 解密成功；AAD 绑定该 owner 与 Seller ID；请求时未过期，未触发续签 |
| 站点（5 个） | MCO、MLA、MLB、MLC、MLM |

**对应关系核实依据（非模糊匹配）：**

1. 生产库 `app.meli_store_connections` 中 `(nickname, seller_id) = ('[R2 昵称脱敏]', '[R2 Seller ID 脱敏]')` 精确命中唯一行；该行 `status='connected'`、`marketplaces_status='verified'`。
2. 用该行现有密文凭据在内存内解密（AAD 含该行 owner 与 Seller ID），解密成功。
3. `GET /users/me` 返回 `id=[R2 Seller ID 脱敏]`、`nickname="[R2 昵称脱敏]"`、`site_id="CBT"`，与店铺名称和 Seller ID 双向一致。

## 2. 只读请求与响应摘要

| # | 方法 | 请求路径 | HTTP | 响应字节 | 原始响应 SHA-256 |
|---|---|---|---|---|---|
| 1 | GET | `/users/me` | 200 | 2732 | `7aa0113bf303b15853cf1e5c404d44078aaac25bd86916065196a2e3bf3ec69e` |
| 2 | GET | `/users/[R2 Seller ID 脱敏]` | 200 | 2732 | `7aa0113bf303b15853cf1e5c404d44078aaac25bd86916065196a2e3bf3ec69e` |
| 3 | GET | `/marketplace/users/[R2 Seller ID 脱敏]` | 200 | 900 | `a6b5b1eccc9890659225788fc066105a9bf9c6150125060509ccae96c0b109a2` |

请求 1、2 返回完全相同的响应体（字节数与 SHA-256 一致）。

### 账号身份摘要（`GET /users/me`）

| 字段 | 值 |
|---|---|
| id | [R2 Seller ID 脱敏] |
| nickname | [R2 昵称脱敏] |
| site_id | CBT |
| country_id | CN |
| user_type | normal |
| tags | `user_product_seller`、`messages_as_seller`、`normal`（无 `warehouse_management`） |
| status.site_status | active |
| status.sell.allow | true |
| status.buy.allow / list.allow / billing.allow | true / true / true |
| status.confirmed_email | true |
| status.mercadoenvios | not_accepted |
| status.mercadopago_account_type | personal |
| seller_experience | NEWBIE |
| context.source | mercadolibre-cbt_open |
| context.flow | cbt-open_self_registration |

### 站点映射摘要（`GET /marketplace/users/[R2 Seller ID 脱敏]`）

父账号：`user_id=[R2 Seller ID 脱敏]`，`site_id=CBT`。共 5 个子站点，字段完全一致：

| site_id | 子账号 ID（脱敏） | logistic_type | business_model | pricing_model | user_product |
|---|---|---|---|---|---|
| MCO | `[子 ID 脱敏]` | remote | CBT CN International Drop Shipping | net_proceeds | true |
| MLA | `[子 ID 脱敏]` | remote | CBT CN International Drop Shipping | net_proceeds | true |
| MLB | `[子 ID 脱敏]` | remote | CBT CN International Drop Shipping | net_proceeds | true |
| MLC | `[子 ID 脱敏]` | remote | CBT CN International Drop Shipping | net_proceeds | true |
| MLM | `[子 ID 脱敏]` | remote | CBT CN International Drop Shipping | net_proceeds | true |

## 3. 结论（R2）

- 店铺名称与 Seller ID 已通过 DB 精确匹配、凭据 AAD 绑定、`/users/me` 回包三重核实。
- 授权有效、5 个站点映射均为 `verified` 且全部 `remote`；`business_model` 均为 `CBT CN International Drop Shipping`，`pricing_model=net_proceeds`，`user_product=true`。
- 按负责人给定的普通自发货样本身份执行；实际返回与“中国 CBT 远程自发货（remote / UP）”一致，但该 `business_model` 枚举并非普通自发货独有字段（R3 同值），不能单独作为区分 FTI 的依据。
- 未执行任何平台写入、授权刷新、迁移或部署。

---

## 报告二 · R3 FTI 候选样本 · [R3 昵称脱敏] · 真实只读取证报告

- 报告编号：R3
- 样本角色：负责人指定的 FTI 候选（**取证前未将 FTI 视为已验证事实**）
- 执行时间：2026-12-19T05:23:32Z（北京时间 13:23:32）
- 接口基址：`https://api.mercadolibre.com`
- 约束：仅使用现有授权执行只读 GET；未刷新/重授权；未调用平台写入接口；未记录 Token；原始响应体仅计算 SHA-256，不落盘；个人/联系/证件字段全部脱敏。

## 1. 店铺与 Seller ID 对应核实

| 项目 | 值 |
|---|---|
| 店铺名称（DB `nickname`，精确匹配） | [R3 昵称脱敏] |
| 对应 Seller ID | `[R3 Seller ID 脱敏]` |
| 内部 store_id | `[内部 ID 脱敏]`（脱敏） |
| 授权状态（DB `status`） | `connected` |
| 站点映射状态（DB `marketplaces_status`） | `verified` |
| 现有凭据 | 解密成功；AAD 绑定该 owner 与 Seller ID；请求时未过期，未触发续签 |
| 站点（5 个） | MCO、MLA、MLB、MLC、MLM |

**对应关系核实依据（非模糊匹配）：**

1. 生产库 `app.meli_store_connections` 中 `(nickname, seller_id) = ('[R3 昵称脱敏]', '[R3 Seller ID 脱敏]')` 精确命中唯一行；该行 `status='connected'`、`marketplaces_status='verified'`。
2. 用该行现有密文凭据在内存内解密（AAD 含该行 owner 与 Seller ID），解密成功。
3. `GET /users/me` 返回 `id=[R3 Seller ID 脱敏]`、`nickname="[R3 昵称脱敏]"`、`site_id="CBT"`，与店铺名称和 Seller ID 双向一致。

## 2. 只读请求与响应摘要

| # | 方法 | 请求路径 | HTTP | 响应字节 | 原始响应 SHA-256 |
|---|---|---|---|---|---|
| 1 | GET | `/users/me` | 200 | 2577 | `3d8328e6cdda25eafde8e5e32a7379862f1ecc17794b431dd83ae2ab6cf422c5` |
| 2 | GET | `/users/[R3 Seller ID 脱敏]` | 200 | 2577 | `3d8328e6cdda25eafde8e5e32a7379862f1ecc17794b431dd83ae2ab6cf422c5` |
| 3 | GET | `/marketplace/users/[R3 Seller ID 脱敏]` | 200 | 900 | `035e7438a64d9257369491304f24fe2e76dc6456b7077d04b75f098e6f6d4c27` |

请求 1、2 返回完全相同的响应体（字节数与 SHA-256 一致）。

### 账号身份摘要（`GET /users/me`）

| 字段 | 值 |
|---|---|
| id | [R3 Seller ID 脱敏] |
| nickname | [R3 昵称脱敏] |
| site_id | CBT |
| country_id | CN |
| user_type | normal |
| tags | `user_product_seller`、`messages_as_seller`、`normal`（无 `warehouse_management`） |
| status.site_status | active |
| status.sell.allow | true |
| status.buy.allow / list.allow / billing.allow | true / true / true |
| status.confirmed_email | true |
| status.mercadoenvios | not_accepted |
| status.mercadopago_account_type | personal |
| seller_experience | NEWBIE |
| context.source | mercadolibre-cross_border_trade |
| context.flow | cbt-merchant_VIP_SELLER |

### 站点映射摘要（`GET /marketplace/users/[R3 Seller ID 脱敏]`）

父账号：`user_id=[R3 Seller ID 脱敏]`，`site_id=CBT`。共 5 个子站点，字段完全一致：

| site_id | 子账号 ID（脱敏） | logistic_type | business_model | pricing_model | user_product |
|---|---|---|---|---|---|
| MCO | `[子 ID 脱敏]` | remote | CBT CN International Drop Shipping | net_proceeds | true |
| MLA | `[子 ID 脱敏]` | remote | CBT CN International Drop Shipping | net_proceeds | true |
| MLB | `[子 ID 脱敏]` | remote | CBT CN International Drop Shipping | net_proceeds | true |
| MLC | `[子 ID 脱敏]` | remote | CBT CN International Drop Shipping | net_proceeds | true |
| MLM | `[子 ID 脱敏]` | remote | CBT CN International Drop Shipping | net_proceeds | true |

## 3. 结论（R3）

- 店铺名称与 Seller ID 已通过 DB 精确匹配、凭据 AAD 绑定、`/users/me` 回包三重核实。
- 实际返回与 R2 在业务/物流字段上完全一致：5 个站点全部 `logistic_type=remote`、`business_model=CBT CN International Drop Shipping`、`pricing_model=net_proceeds`、`user_product=true`；`tags`、销售状态、站点状态亦一致。
- 仅 `context.source`（`mercadolibre-cross_border_trade`）与 `context.flow`（`cbt-merchant_VIP_SELLER`）不同。这两个字段只反映注册/入驻渠道上下文，不是官方发布的履约或发货模式字段，不能证明 FTI。
- **FTI 判定：UNKNOWN（未证实）。** 本次实际返回不能证明该账号为 FTI，按要求保留 `UNKNOWN`，不将 FTI 写成已验证事实；按 AUTH-02 的保守映射，该官方枚举的普通 IDS/FTI 细分身份待区分，不归类为 FTI，也不推断为已验证的普通自发货。

---

## 字段差异对照表

- 执行时间：2026-12-19T05:23:32Z
- 样本：R2 = [R2 昵称脱敏]（Seller ID `[R2 Seller ID 脱敏]`）；R3 = [R3 昵称脱敏]（Seller ID `[R3 Seller ID 脱敏]`）
- 请求范围相同：`GET /users/me`、`GET /users/{seller_id}`、`GET /marketplace/users/{seller_id}`；6 次请求全部 HTTP 200。

## 字段对照

| 字段 | R2 · [R2 昵称脱敏] | R3 · [R3 昵称脱敏] | 是否可区分普通自发货与 FTI |
|---|---|---|---|
| Seller ID（`/users/me.id`） | [R2 Seller ID 脱敏] | [R3 Seller ID 脱敏] | 否（账号身份差异） |
| `nickname` | [R2 昵称脱敏] | [R3 昵称脱敏] | 否（店铺名差异） |
| `site_id` | CBT | CBT | 否 |
| `country_id` | CN | CN | 否 |
| `user_type` | normal | normal | 否 |
| `tags` | user_product_seller, messages_as_seller, normal | user_product_seller, messages_as_seller, normal | 否 |
| `warehouse_management` 标签 | 无（absent） | 无（absent） | 否 |
| `status.site_status` | active | active | 否 |
| `status.sell.allow` | true | true | 否 |
| `status.buy/list/billing.allow` | true / true / true | true / true / true | 否 |
| `seller_experience` | NEWBIE | NEWBIE | 否 |
| 站点数量 / 集合 | 5：MCO, MLA, MLB, MLC, MLM | 5：MCO, MLA, MLB, MLC, MLM | 否 |
| 每站点 `logistic_type` | remote（5/5） | remote（5/5） | 否 |
| 每站点 `business_model` | CBT CN International Drop Shipping（5/5） | CBT CN International Drop Shipping（5/5） | 否（两者同值） |
| 每站点 `pricing_model` | net_proceeds（5/5） | net_proceeds（5/5） | 否 |
| 每站点 `user_product` | true（5/5） | true（5/5） | 否 |
| `context.source` | mercadolibre-cbt_open | mercadolibre-cross_border_trade | **否（非官方业务模式字段，仅注册/会话上下文）** |
| `context.flow` | cbt-open_self_registration | cbt-merchant_VIP_SELLER | **否（非官方业务模式字段，仅注册/入驻渠道）** |
| 原始响应大小（`/users/me`） | 2732 B | 2577 B | 否（资料字段长度差异，已脱敏） |
| 原始响应 SHA-256（`/users/me`） | `7aa0113b...69e` | `3d8328e6...2c5` | 否（含脱敏个人字段，本身不用于分类） |
| 原始响应 SHA-256（`/marketplace/users/{id}`） | `a6b5b1ec...09a2` | `035e7438...4c27` | 否 |

## 结论

1. **在这三个只读端点内，未发现能够可靠区分普通自发货与 FTI 的字段。** 两账号的 `business_model`、`logistic_type`、`pricing_model`、`user_product`、标签和账号状态完全相同，均为官方枚举 `CBT CN International Drop Shipping` + `remote`。
2. 唯一差异是 `context.source` / `context.flow`（注册或入驻渠道上下文），只能作为线索，**不得**作为 FTI 归类证据。
3. 因此：R2 按负责人指定作为普通自发货样本；R3 的 FTI 判定保持 **UNKNOWN**，不强行归类为 FTI，也不将普通自发货写成已证实（官方枚举归入 `self_shipping` 产品分组，细分待区分）。
4. 如需证实 FTI，需要平台侧独立权威依据（例如卖家后台模式页/官方书面确认/后续出现差异化官方枚举），本次只读 API 响应不足以证明。


## 负责人后续裁决及联合候选（P1-01–P1-04）

以上 R2/R3 保留原始取证时点和历史判断。负责人后续批准的产品分组：CN/US Drop Shipping + remote 统一为 `self_shipping`，两个样本显示「自发货」；不证明其中任何特定账号的 FTI 细分身份，`fti_subtype=unknown`，半托仍无真实权威证据。

本联合候选复用 #298 唯一后端分类器、独立官方枚举证据、PG17 lease / 退避和作用域验证。移除 #299 的重复前端分类器，保留原始刊登路由合同。#299 组合树包含 #298 整改候选及本 PR 的原有 C0 取证测试；负责人已批准 #298 归档关闭，#299 为唯一交付 PR。候选阶段不执行生产迁移、真实平台写入或部署；历史 6/6 GET 不等于此次候选的真实账号复验。


当前版本进一步脱敏商业标识；保留 R2/R3 的历史请求状态、摘要及 SHA-256。Git 历史和既有评论并未重写，历史明文不得据此认为已从仓库历史删除。