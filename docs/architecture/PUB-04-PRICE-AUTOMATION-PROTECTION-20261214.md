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

- 查询中、状态未知、存在自动化记录或正向标签：同步锁定已刊登编辑器中的价格草稿字段。结果绑定当前刊登快照和查询代次；切换、刷新取消旧请求。
- **负向证据有效期固定为 60 秒，过期必须手动重新核验。** 这是本 PR 已确认的产品规则：不因用户正在编辑、同步仍在进行或定时器延迟而延长有效期。有效期从查询开始计算，保存绝对 wall-clock 与 monotonic 双截止时间；在 render、价格修改事件、focus/visibility 恢复时同步核验，定时器仅用于刷新 UI。任一截止时间到期即锁价，价格修改事件本身也会重新判定，不依赖定时器及时触发。重新核验完成前，价格字段保持锁定。
- 编辑器组件以所选刊登 ID 与站点作为 React key；仅同步进度变化不会因此重挂载编辑器。但刊登列表可能在同步任务的 `status.processed` 变化或同步完成时重建对象，而自动化查询代次绑定当前 listing 对象快照。**因此同步进行期间，列表对象更新可能触发额外一次只读 GET 和短暂重新锁价**；这是有意的 fail-closed 行为，不代表价格草稿被清除或提交。同步空闲且所选刊登不变时，不会因无关渲染反复核验。
- 精确确认 `automation_not_found`：允许编辑本地价格草稿。
- 明确 `not_applicable` 且没有正向标签：允许编辑本地价格草稿。
- 库存和其他只读/本地草稿字段不受本次价格保护影响。
- UI 明示当前编辑器只保存本机草稿，不会修改 Mercado Libre 线上商品。

## 4. 服务端安全边界

- 价格状态查询必须先验证当前 owner、store、site、logistic、seller 映射及本地已同步刊登归属；不允许用调用者任意提交的 listing ID 直接请求平台。
- 只使用 GET；不创建、修改或删除平台自动化。
- 同 owner/store/site/logistic/listing/seller 及完整读授权快照（merchant、连接状态、市场状态、市场 JSON、Access Token 密文摘要、Token 到期时间）的重叠查询共享一次 GET；无已完成结果缓存。每位等待者返回前复核归属；快照变化不归类为商品缺失，独立授权快照不得复用旧 flight。
- **价格自动化查询使用独立的 `priceAutomationGate`，不与后台 Listing Worker 的 `listingWorkerRequests` 共用队列或全局并发计数。** 该门禁自身最多允许 2 个平台请求并发、每 1 秒启动一个新请求，并最多保留 8 个待处理唯一查询；因此价格自动化 GET 可以与后台 Listing Worker 的 GET 同时在飞。这是有意的隔离与交互优先设计，不能将“每个门禁内部限流”误读为“整个进程所有平台 GET 全局最多一个”或“两个门禁之间互斥”。
- 429 遵循现有 Retry-After 有界冷却，不自动重试。最后一个等待者退出时取消对应平台请求；若取消已发起但底层请求尚未返回，同 key 的新请求不会加入已放弃的 flight，而会得到 429，客户端保持 unknown 并锁价，用户可在冷却/取消收敛后手动重新核验。
- 响应仅投影商品 ID、状态、规则 ID/名称、价格上下限和核验时间；不透传 status_detail 或描述。
- 当前仓库没有已刊登商品的远程价格 PUT 更新接口。因此本 PR 不虚构或新增远程商品更新能力。
- 后续 PUB-04 实现官方更新时，必须在服务端实际发送价格更新前重新核验自动化状态；不得把客户端的上次查询或数据库旧快照当作写入授权。

## 5. 已确认的交互与并发取舍

- 2026-12-14 已确认保留“负向核验最多有效 60 秒；过期后锁价，必须由用户手动重新核验”的规则。该规则优先保证平台状态证据时效，不因长时间编辑而自动延长。
- 同步进行期间，listing 对象快照更新可能使自动化查询重新执行；额外 GET 和短暂锁价是预期的 fail-closed 行为。
- `priceAutomationGate` 与 `listingWorkerRequests` 是两个独立门禁，各自维护并发/启动节奏；不承诺跨门禁全局串行或全局并发上限。将来如需全局 provider quota，应另行设计共享限额器，不应通过把两个门禁意外串行化来改变当前交互语义。

## 6. 验收范围

- Go：详情标签持久化、partial merge 保留/显式清空、自动化 GET 的 ACTIVE/INACTIVE 记录保护、两个精确 404 分类、未知 404 fail-closed、owner/store/site/listing 归属校验。
- HTTP：只允许 GET，owner-scoped，no-store，未知平台错误不返回 inactive。
- Desktop：inactive 可编辑；PAUSED/ACTIVE 仍锁定；请求失败或 tag/API 冲突锁定；库存字段不受影响。
- R1/R2 回归：可控 wall-clock 跳变、价格事件和 focus/visibility 恢复；PG17 模拟 GET 阻塞期间只修改 Token 到期时间，第二次查询必须单独发 GET，旧查询不得返回结果；完整授权 key 字段逐项隔离。
- 不新增数据库迁移，不改变生产配置，不部署生产，不发起平台写入。

## 7. 官方依据

- [Manage Automations — Global Selling API](https://global-selling.mercadolibre.com/devsite/api-docs/manage-automations)：说明外部价格变更会停用自动化；列出读取已配置自动化的 GET 路径、响应字段及 `automation_not_found` / `item_not_found` 两类 404。
- [Sync and modify listings — Global Selling API](https://global-selling.mercadolibre.com/devsite/sync-and-modify-listings-gs)：Global Selling 商品读取与修改契约；2026-12-24 起自动化商品的价格更新限制。
- [Price automations — Mercado Livre Developers](https://developers.mercadolivre.com.br/pt_br/relatorios-de-faturamento/automatizacoes-de-precos)：`dynamic_standard_price` 标记的官方说明。
