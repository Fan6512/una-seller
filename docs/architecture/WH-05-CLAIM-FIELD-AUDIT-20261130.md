# WH-05 Mercado Libre Claims 字段核对（2026-11-30）

## 1. 当前已证实

### 官方 API 字段合同

官方 Global Selling Manage Claims 文档（最后更新 2026-11-05）列出两组互补的只读字段：

1. Claim resource：`GET /marketplace/v2/claims/{claim_id}` / claims search 返回：
   - claim：`id`、`status`（opened/closed）、`stage`、`type`、`resource`、`resource_id`、`reason_id`、`resolution`、`site_id`、`last_updated`
   - `players[]`：`role`、`type`、`user_id`、`available_actions[]`
   - `available_actions[]`：`action`、`mandatory`、`due_date`
   - 官方定义：`mandatory=true` 表示该动作必须在给定期限内完成；流程中通常只有一个 player 拥有 mandatory action。
2. Claim detail：`GET /marketplace/v2/claims/{claim_id}/detail` 返回：
   - `due_date`：当前解决期限
   - `action_responsible`：当前动作责任方，官方列举 `seller` / `buyer` / `mediator`
   - `title`、`description`、`problem`：文本描述字段，本项目不需要保存或输出。

官方来源：[Manage Claims](https://global-selling.mercadolibre.com/devsite/api-docs/manage-claims)，页面标注最后更新 2026-11-05。相关字段见 Claims resource、Response fields、Claims details 小节。

### 当前代码行为

- `backend/internal/meli/status_notifications.go` 只 GET `/marketplace/v2/claims/{id}`。
- 通过已验证 marketplace 映射识别 seller player；不假定 seller 永远是 respondent，shipment claim 的 sender/receiver 角色已由 #103 修复覆盖。
- 仅对 seller player 的 `available_actions[].mandatory=true` 且 `due_date` 可解析时填充 `due_at`；动作名保存至 `allowed_actions`。
- 未调用 `/detail`，没有保存 `action_responsible`。
- `operations_messages.go` 当前仅把 `status='opened' AND due_at IS NOT NULL` 计入已知待处理索赔；opened 但无期限的记录进入 uncertain，不显示为 0。

### 当前生产数据边界

- 2026-11-30 部署前只读取证：店铺 A 的 MLB `claims/search?user_id=...` 返回 `paging.total=15`；当时只抽样 10 条，状态包含 opened/closed，阶段包含 claim/dispute/none。原始回执没有记录完整 15 条 claim IDs，也没有逐条保留 seller player 的 action 数组。
- 其余 3 个站点作用域搜索 total=0。
- 生产 Supabase `app.meli_claim_notifications` 当前行数 0；claim webhook 主题未启用，故不能从本地投影还原那 15 条 search 结果。
- 因此，之前“无顶层 due_at”不能推出“没有 seller deadline”：deadline 可能在嵌套 `players[].available_actions[].due_date`，且 detail endpoint 还有另一组当前责任方/期限字段。

## 2. 下一轮真实只读取证（必须在生产主机执行）

目标：对 MLB 搜索结果的全部 15 条逐条核对 claim resource 与 detail，不改变任何业务状态。

### A. 重新取全量 search 清单

1. 使用生产已有的 UNA Seller 授权解密/请求路径；Token 只在进程内使用，禁止打印、写入报告、shell history 或临时文件。
2. 从当前已验证 store/marketplace 映射读取真实 MLB child seller ID；不要硬编码旧 V0.7 样本的 child ID。
3. 请求 `GET /marketplace/v2/claims/search?user_id={verified_child_id}&limit=100&offset=0`，确认 HTTP 200、paging.total、paging.limit、paging.offset。
4. 如 total 超过本页，按 offset 分页直至覆盖 total；本轮预期核对全部 15 条，不只抽样10条。
5. 保存内部只读证据时只保留 claim ID、状态、阶段、资源类型、站点、更新时间及玩家动作字段；不要保留买家姓名、买家 user_id、正文或无关个人数据。

### B. 每条 claim 对照两个 GET 资源

对 search 返回的每个 claim ID：
- `GET /marketplace/v2/claims/{claim_id}`（如 search 已含完整 claim object，可复用其字段，但记录来源）。
- `GET /marketplace/v2/claims/{claim_id}/detail`。
- 只记录 detail 的 HTTP 状态、`due_date` 是否存在/可解析、`action_responsible`；不要输出或持久化 `title`、`description`、`problem`。
- 在 claim players 中，按 `user_id` 与当前已验证 MLB child seller 映射识别 seller；不能仅凭 respondent/complainant 角色或 sender/receiver 类型推断 seller。
- 只记录 seller player 的 `available_actions`：action 名、mandatory 布尔值、due_date 是否存在/可解析。其他 player 的 user_id 与动作不输出。

### C. 结果分类（不得把未知算作0）

对每条 claim 生成一条脱敏结果：
- `closed`：不计待处理；保留字段供核对。
- `opened + seller mandatory=true + valid due_date`：明确 seller mandatory deadline。
- `opened + detail.action_responsible=seller + valid due_date`：明确 detail 当前责任方/期限；与 seller player action 对照。
- `opened + action_responsible=buyer|mediator`：不是 seller 当前待办。
- `opened + action_responsible=seller + no due_date`：seller 当前负责但无可用期限，单独列为“待办/无期限候选”，不得伪造 SLA。
- `mandatory=true` 但 due_date 缺失/非法：记录数据异常；不把它静默当成无待办。
- 两来源责任方/期限冲突、字段缺失、HTTP 403/404/5xx、seller 映射不唯一：标记 uncertain/NOT_RUN，不计为全量清零。
- 不要因为 `status=opened` 单独计入 seller 待办；opened 不等于 seller 当前负责。

### D. 安全边界

- 全部请求为 GET；不得调用 actions、messages、returns、refund、dispute、reply 或任何 POST/PUT/PATCH/DELETE。
- 不改官方订阅，不启用 `marketplace_claims`，不触发 webhook，不做历史回放。
- 不标记已读，不发送消息，不执行退款、退货、索赔动作。
- 遇到 401/403/429/异常响应立即停止该 scope；不得换 token、刷新 token或尝试绕过权限。
- 不输出 Bearer Token、refresh token、buyer IDs、文本描述或完整原始 payload。

## 3. 代码/产品决策门禁

真实 15 条 detail 对照完成前：
- 不开代码 PR，不改 migration，不改生产配置。
- OPS-02 claims 维持 null/uncertain 语义，不把 opened 数量冒充待处理。
- 不启用官方 claims 主题。

证据回来后再决定：
1. 现有 seller mandatory action + due_date 是否已覆盖全部卖家待办。
2. detail 的 action_responsible 是否提供额外、稳定的 seller responsibility 证据。
3. 对 seller responsible 但无 due_date 的记录，产品是否需要独立“待处理（无期限）”状态；SLA due_at 仍保持空。
4. 是否需要增加 `action_responsible` / `seller_action_required` 投影字段及迁移，或仅保留现有 due_at。
5. 只有证据证明两种来源一致且字段覆盖足够，才将该口径接入 OPS-02。

## 4. 当前结论

- 官方字段合同：已确认。
- 现有 parser 对 seller mandatory action 的解析：代码存在，夹具测试通过。
- 官方 detail endpoint 访问权限：文档确认存在，生产实测 NOT_RUN。
- 15 条 claims 的完整嵌套动作与 detail 逐条对照：NOT_RUN，需生产主机使用现有授权执行。
- 订阅启用、Webhook、历史回放、任何官方写动作：未批准且未执行。
