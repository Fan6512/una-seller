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

## 5. 2026-11-30 生产全量专项审计（本节替代上文待执行状态）

### 5.1 环境、授权和请求边界

- 取证时间：`2026-11-30T02:07:57.672849+00:00` 至 `2026-11-30T02:08:23.464173+00:00`；北京时间 `2026-11-30T10:07:57.672849+08:00` 至 `2026-11-30T10:08:23.464173+08:00`。
- 仅在 UNA Seller 主机 `152.136.41.105` 执行；hostname `VM-0-13-ubuntu`，`una-seller-api` active；运行二进制 SHA-256 `7be3b78caadda284237bba7bdf9177c4ddeafaf0393cf27008ecd5a5cbb18ea3`，与 `6705d5db` 部署回执一致。
- 从 `/etc/una-seller/api.env` 读取现有配置，在进程内连接指定 Supabase 项目 `rwktwfxzfkzglxwaulcm`；数据库会话 `default_transaction_read_only=on`，仅 SELECT 当前 connected/verified 授权映射及访问令牌密文。沿用 `crypto.go` 的 version=1/AES-GCM/owner+parent+access AAD 路径；两份 Token 均未过期，只在进程内解密使用，未打印、保存或刷新。
- 本节将当前授权行按 ID 排序匿名标为作用域 A/B，不能据此关联旧回执的“店铺 A/B”；旧回执未提供可核验的匿名映射。两个 MLB 子账号均来自当前已验证映射，未硬编码 seller ID。15 笔均唯一匹配卖家参与者，未按 respondent 字面猜测。
- 精确执行任务指定的无额外筛选 URL：两个作用域均 HTTP 400，错误 `bad_request_error` / `atLeastOneFilterProvided: at least one filter parameter must be provided`。诊断时相同请求重复一次、另以 limit=10 查询一次，均400；这些失败不计为零记录。
- 加入相同站点约束 `site_id=MLB` 后，`GET /marketplace/v2/claims/search?site_id=MLB&user_id={当前MLB子账号}&limit=100&offset=0` 均200。随后完整读取全部15笔两个详情接口；对HTTP206首次未纳入字段分析，因此用同一范围再次全量读取以核对206字段，以下表格取最终轮次。两轮数量、状态及响应码分布一致。
- 所有官方请求仅 GET，禁用自动重定向、无重试/刷新机制；401/403/429会停止整个对应店铺作用域，本轮未遇到。未调用任何动作、消息、退款、退货、标记已读、订阅或回放接口。原始响应只在内存解析；持久化证据仅含本任务字段白名单，无买家ID、正文或title/description/problem。

### 5.2 搜索总量与覆盖

| 作用域 | HTTP | paging.total | offset | limit | 本页条数 | 唯一逐笔读取 | 覆盖 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| A / MLB | 200 | 0 | 0 | 100 | 0 | 0 | 空集合已完整核对 |
| B / MLB | 200 | 15 | 0 | 100 | 15 | 15 | 15/15，100% |

合计15笔，opened=1、closed=14；无第二页、无重复ID。逐条核对搜索与resource的ID/status/site_id/resource/stage/type/resolution.reason均一致。全部site_id=MLB；resource为shipment 8、order 7；stage为claim 7、dispute 3、none 5；type为mediations 10、cancel_purchase 5。

### 5.3 逐笔分类与关键字段

所有 resource HTTP=200，卖家role=respondent（由映射确认），并非通用角色假设。下表 seller type 为 sender 或 seller；非开放记录动作数组均为空 `[]`。`—` 表示null，不表示字段缺失。

| claim id | status | stage | type | resource | resolution.reason | seller type | seller actions | detail HTTP | action_responsible 原值 | detail due_date | 分类 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 5540132935 | closed | claim | mediations | shipment | payment_refunded | sender | [] | 200 | — | null（存在、空、无有效日期） | 已关闭 |
| 5584296008 | closed | none | cancel_purchase | shipment | coverage_decision | sender | [] | 206 | — | null（存在、空、无有效日期） | 已关闭 |
| 5595830350 | closed | claim | mediations | order | timeout | seller | [] | 200 | — | null（存在、空、无有效日期） | 已关闭 |
| 5599030269 | closed | claim | mediations | order | timeout | seller | [] | 200 | — | null（存在、空、无有效日期） | 已关闭 |
| 5607479880 | closed | none | cancel_purchase | shipment | coverage_decision | sender | [] | 206 | — | null（存在、空、无有效日期） | 已关闭 |
| 5601145566 | closed | claim | mediations | order | partial_refunded | seller | [] | 200 | — | null（存在、空、无有效日期） | 已关闭 |
| 5538852448 | closed | dispute | mediations | order | no_bpp | seller | [] | 200 | — | null（存在、空、无有效日期） | 已关闭 |
| 5599995333 | closed | claim | mediations | shipment | product_delivered | sender | [] | 200 | — | null（存在、空、无有效日期） | 已关闭 |
| 5612721830 | closed | dispute | mediations | shipment | coverage_decision | sender | [] | 206 | — | null（存在、空、无有效日期） | 已关闭 |
| 5621726078 | opened | claim | mediations | order | — | seller | 见下方3项 | 206 | respondent | null（存在、空、无有效日期） | 卖家强制期限；detail卖家负责但无期限；uncertain |
| 5588954520 | closed | none | cancel_purchase | shipment | coverage_decision | sender | [] | 206 | — | null（存在、空、无有效日期） | 已关闭 |
| 5585389312 | closed | none | cancel_purchase | shipment | coverage_decision | sender | [] | 206 | — | null（存在、空、无有效日期） | 已关闭 |
| 5586322066 | closed | none | cancel_purchase | shipment | coverage_decision | sender | [] | 206 | — | null（存在、空、无有效日期） | 已关闭 |
| 5600660271 | closed | dispute | mediations | order | no_bpp | seller | [] | 200 | — | null（存在、空、无有效日期） | 已关闭 |
| 5598552095 | closed | claim | mediations | order | partial_refunded | seller | [] | 200 | — | null（存在、空、无有效日期） | 已关闭 |

开放索赔 `5621726078` 的已验证 seller player（role=respondent、type=seller）：

| available_actions.action | mandatory | due_date 原值 | 日期有效/为空 | 北京时间 |
| --- | --- | --- | --- | --- |
| send_message_to_complainant | true | 2026-12-02T22:29:00.000-04:00 | 有效/非空 | 2026-12-03T10:29:00+08:00 |
| refund | false | null | 无有效日期/空 | — |
| open_dispute | false | null | 无有效日期/空 | — |

`/detail` 实际返回 `action_responsible=respondent`，超出文档列举的seller/buyer/mediator。因同笔claim的唯一映射卖家role正是respondent，可归一为seller责任；不能把所有respondent全局映射为seller。detail的due_date字段存在但为null，而resource的mandatory期限有效，记为期限证据不一致/不完整1笔（uncertain），不宣称两接口完全一致。HTTP206是否因其他省略内容导致，不在本任务读取或推断。

### 5.4 时间字段（保留原始时区及北京时间）

| claim id | last_updated 原值 | 北京时间 |
| --- | --- | --- |
| 5540132935 | 2026-07-08T10:16:30.000-04:00 | 2026-07-08T22:16:30+08:00 |
| 5584296008 | 2026-09-27T18:20:21.000-04:00 | 2026-09-28T06:20:21+08:00 |
| 5595830350 | 2026-10-21T22:21:46.000-04:00 | 2026-10-22T10:21:46+08:00 |
| 5599030269 | 2026-10-28T23:20:35.000-04:00 | 2026-10-29T11:20:35+08:00 |
| 5607479880 | 2026-11-06T19:48:31.000-04:00 | 2026-11-07T07:48:31+08:00 |
| 5601145566 | 2026-11-25T21:51:21.000-04:00 | 2026-11-26T09:51:21+08:00 |
| 5538852448 | 2026-08-14T03:00:50.000-04:00 | 2026-08-14T15:00:50+08:00 |
| 5599995333 | 2026-10-24T15:38:49.000-04:00 | 2026-10-25T03:38:49+08:00 |
| 5612721830 | 2026-11-20T02:14:12.000-04:00 | 2026-11-20T14:14:12+08:00 |
| 5621726078 | 2026-11-29T13:58:16.000-04:00 | 2026-11-30T01:58:16+08:00 |
| 5588954520 | 2026-10-06T05:21:11.000-04:00 | 2026-10-06T17:21:11+08:00 |
| 5585389312 | 2026-09-29T15:42:15.000-04:00 | 2026-09-30T03:42:15+08:00 |
| 5586322066 | 2026-10-01T08:16:31.000-04:00 | 2026-10-01T20:16:31+08:00 |
| 5600660271 | 2026-11-02T21:11:13.000-04:00 | 2026-11-03T09:11:13+08:00 |
| 5598552095 | 2026-11-21T05:26:30.000-04:00 | 2026-11-21T17:26:30+08:00 |

15笔last_updated均有效且非空；detail due_date 15笔均字段存在、null、为空、无有效日期。唯一seller动作有效期限已单列；其他两个可选动作due_date均null。不得以detail的null清除resource已知强制期限。

### 5.5 统计口径与最终数量

以下为按claim去重计数，分类允许重叠，不能把各行相加：

| 指标 | 数量 | 解释 |
| --- | --- | --- |
| 搜索总数/覆盖 | 15 / 15，100% | 两个当前MLB作用域均完整覆盖 |
| opened / closed | 1 / 14 | closed优先排除待办 |
| seller mandatory=true | 1 | 1笔claim、1个动作 |
| seller有效due_date | 1 | 同时为mandatory=true；其余14笔无动作 |
| detail.action_responsible原值 | respondent=1；null=14；seller/buyer/mediator各0 | 字段均存在 |
| 结合映射归一后detail责任 | seller=1；buyer=0；mediator=0；关闭且责任为空=14 | respondent仅在该笔已验证归属后归一 |
| detail seller负责但无期限 | 1 | detail层面null；整笔resource仍有强制期限 |
| 两接口均无期限的seller负责 | 0 | 不等同上行 |
| mandatory=true但日期为空/无效 | 0 | 本轮未遇到，不证明未来不存在 |
| 跨接口期限不一致/不完整 | 1 | resource有效期限、detail为null；标记uncertain |
| 明确责任方冲突 | 0 | respondent归一后与映射卖家一致 |
| detail HTTP200 / HTTP206 | 8 / 7 | 206单列为部分响应，不当作完整200 |
| detail HTTP失败（非2xx/传输/JSON失败） | 0 | 另有非200的206共7笔 |
| 字段缺失/无法确定卖家/403/404 | 0 | 14笔closed的责任null属于关闭状态，不冒充缺失 |
| resource直接确认的卖家强制待办 | 1 | 有效卖家归属+opened+mandatory=true+有效期限 |
| 双接口责任与期限完整一致确认 | 0 | 唯一开放记录仍有期限uncertain，不计为已完整交叉确认 |
| 需要人工核对的开放uncertain | 1 | 与上述强制待办为同一笔，不额外相加 |

最终可确认：**resource证实卖家强制待办1笔，截止北京时间2026-12-03 10:29:00+08:00；跨接口完整一致确认0笔，开放uncertain1笔。** 不能把这笔因detail无期限记作零待办，也不能把uncertain隐藏。

### 5.6 是否修订现有统计逻辑

- 本轮1笔真实强制待办已能被当前resource parser与消息统计 `opened AND due_at IS NOT NULL` 识别，无证据证明当前计数对这15笔漏计。通知主题未启用，未写入投影，因此此处官方1笔不代表生产OPS-02当前已显示1。
- **需要后续修订责任与冲突表达，不能仅依赖due_at覆盖所有seller待办。** 读取detail时须支持经过同笔已验证玩家映射的role值，不得只接受seller/buyer/mediator；保留HTTP206、字段缺失/null/无效及来源差异。detail seller负责但无期限应独立显示，mandatory=true但无有效日期不得当作无待办。
- OPS-02旧overview/todo仍按opened筛选；它与新的operationsMessages强制期限口径不同。开放数可以作为独立状态统计，不能标成卖家待处理数量。
- 建议后续口径：closed排除；卖家mandatory有效期限作为强制待办证据；detail映射seller负责提供补充证据（无期限单列）；明确buyer/mediator不计卖家当前责任；来源冲突保留uncertain且分别展示已证实义务与交叉核验状态。不得为统一数字覆盖已知期限或把未知清零。
- 本样本没有buyer/mediator负责、mandatory缺日期、seller两来源均无期限、401/403/404/429样本，不能声称这些分支真实验收通过。实现/迁移另行授权；本次未修改Go代码、数据库结构或配置。

### 5.7 验收逐项结果

| 检查 | 结果 | 证据/边界 |
| --- | --- | --- |
| 指定原始search URL返回200 | FAIL | 两作用域均400，要求额外filter；未伪造paging |
| 加入site_id=MLB后全量分页 | PASS | 两作用域total=0/15、offset=0、limit=100，覆盖15/15 |
| 当前授权映射/Token安全 | PASS | 只读SELECT、现有解密格式、未刷新/输出/保存Token |
| 逐笔claim resource | PASS | 15/15 HTTP200、唯一卖家映射、完整字段白名单 |
| 逐笔detail读取及字段记录 | PASS | 15/15已读取；8个200、7个206，字段存在性已核对 |
| detail全部HTTP200 | FAIL | 7笔206；未当作0记录或完整响应 |
| 两接口责任/期限完全一致 | FAIL | 开放1笔resource有期限/detail为null；原责任值respondent需映射 |
| 分类、去重、原时区及北京时间 | PASS | 上述逐笔与汇总表，未知不清零 |
| 官方写操作/消息/已读/退款/退货 | NOT_RUN | 未执行 |
| 通知主题、订阅、回放、迁移、部署 | NOT_RUN | 未执行；marketplace_claims未启用 |
| 401/403/429停止机制真实触发 | NOT_RUN | 请求守卫存在，本轮无这些响应 |
| OPS-02真实主题联调/客户端显示 | NOT_RUN | 未写投影、未启用主题 |

验证方式：脚本断言总量与唯一ID覆盖、HTTP码、逐笔站点及唯一卖家、日期有效性与开放索赔动作；人工核对脱敏字段表、当前统计源码和文档差异。结论置信度B：真实15笔已全读，detail部分响应与期限差异仍明确保留，未验证缺失样本分支。
