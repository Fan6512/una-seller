# PUB-04 · Mercado Libre 平台自动调价识别与价格保护

日期：2026-12-14  
范围：只读识别 + 已刊登商品本地价格草稿保护  
状态：[#270 Draft PR](https://github.com/Fan6512/una-seller/pull/270)，未部署、未执行平台写入

## 1. 问题与边界

Mercado Libre 的平台价格自动化（Pricing Automation / Dynamic Pricing）由平台规则控制，与 UNA Seller 根据采购成本、汇率和目标净回款计算的本地自动价格是两种不同机制。

Mercado Libre 文档明确说明：如果刊登价格绕过价格自动化系统被修改，平台会立即停用该自动化，避免规则与价格状态不一致。因此，普通价格编辑不能把平台自动化商品当作普通商品处理。

## 2. 识别契约

1. 已刊登商品详情的字符串 `tags` 持久化；`dynamic_standard_price` 是正向识别信号。缺失、null、异常类型及没有正向信号的混合数组为证据不足，完整和部分同步均保留同 seller 历史标签；明确空数组可清除。混合数组中的正向信号必须保留。辅助字段异常不影响主详情同步。
2. 对当前选中的刊登，后端使用官方只读接口 `GET /marketplace/items/{item_id}/prices/automate` 读取当前自动化配置。
3. 只有平台返回精确错误 `automation_not_found` 才能判定 `inactive`。
4. 平台返回精确错误 `item_not_found` 时判定 `not_applicable`（该资源不适用于此商品），而不是冒充“没有自动化”。
5. 任何其他 4xx/5xx、超时、授权错误、畸形响应、ID 不匹配都为 `unknown`，不得降级成未启用。
6. 只要返回自动化记录，不论其状态是 ACTIVE、INACTIVE 或未来新增状态，都视为受保护；记录存在不等于允许外部覆盖价格。
7. `dynamic_standard_price` 与接口的 inactive / not_applicable 结果冲突时，前端显示 unknown 并锁价。

## 3. 客户端保护

- 查询中、状态未知、存在自动化记录或正向标签：同步锁定已刊登编辑器中的价格草稿字段。结果绑定当前刊登快照和查询代次；切换、刷新取消旧请求。负向结果只在当前编辑器内有效，自查询开始最多 60 秒；保存绝对 wall-clock 与 monotonic 截止时间，在 render、价格修改事件、focus/visibility 恢复时同步核验，定时器仅用于刷新 UI。过期锁定，可显式重新核验。
- 精确确认 `automation_not_found`：允许编辑本地价格草稿。
- 明确 `not_applicable` 且没有正向标签：允许编辑本地价格草稿。
- 库存和其他只读/本地草稿字段不受本次价格保护影响。
- UI 明示当前编辑器只保存本机草稿，不会修改 Mercado Libre 线上商品。

## 4. 服务端安全边界

- 价格状态查询必须先验证当前 owner、store、site、logistic、seller 映射及本地已同步刊登归属；不允许用调用者任意提交的 listing ID 直接请求平台。
- 只使用 GET；不创建、修改或删除平台自动化。
- 同 owner/store/site/logistic/listing/seller 及完整读授权快照（merchant、连接状态、市场状态、市场 JSON、Access Token 密文摘要、Token 到期时间）的重叠查询共享一次 GET；无已完成结果缓存。单进程独立门禁最多 8 个待处理唯一查询、2 个平台请求并发、1 秒启动间隔；429 遵循现有 Retry-After 有界冷却，不自动重试；最后一个等待者退出时取消平台请求。每位等待者返回前复核归属；快照变化不归类为商品缺失，独立授权快照不得复用旧 flight。
- 响应仅投影商品 ID、状态、规则 ID/名称、价格上下限和核验时间；不透传 status_detail 或描述。
- 当前仓库没有已刊登商品的远程价格 PUT 更新接口。因此本 PR 不虚构或新增远程商品更新能力。
- 后续 PUB-04 实现官方更新时，必须在服务端实际发送价格更新前重新核验自动化状态；不得把客户端的上次查询或数据库旧快照当作写入授权。

## 5. 验收范围

- Go：详情标签持久化、partial merge 保留/显式清空、自动化 GET 的 ACTIVE/INACTIVE 记录保护、两个精确 404 分类、未知 404 fail-closed、owner/store/site/listing 归属校验。
- HTTP：只允许 GET，owner-scoped，no-store，未知平台错误不返回 inactive。
- Desktop：inactive 可编辑；PAUSED/ACTIVE 仍锁定；请求失败或 tag/API 冲突锁定；库存字段不受影响。
- R1/R2 回归：可控 wall-clock 跳变、价格事件和 focus/visibility 恢复；PG17 模拟 GET 阻塞期间只修改 Token 到期时间，第二次查询必须单独发 GET，旧查询不得返回结果；完整授权 key 字段逐项隔离。
- 不新增数据库迁移，不改变生产配置，不部署生产，不发起平台写入。

## 6. 官方依据

- [Manage Automations — Global Selling API](https://global-selling.mercadolibre.com/devsite/api-docs/manage-automations)：说明外部价格变更会停用自动化；列出读取已配置自动化的 GET 路径、响应字段及 `automation_not_found` / `item_not_found` 两类 404。
- [Sync and modify listings — Global Selling API](https://global-selling.mercadolibre.com/devsite/sync-and-modify-listings-gs)：Global Selling 商品读取与修改契约；2026-12-24 起自动化商品的价格更新限制。
- [Price automations — Mercado Livre Developers](https://developers.mercadolivre.com.br/pt_br/relatorios-de-faturamento/automatizacoes-de-precos)：`dynamic_standard_price` 标记的官方说明。
