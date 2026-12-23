# AUTH-02 · 店铺功能设置与完全暂停（需求及实施契约）
> 2026-12-23（北京时间）：负责人确认「接受消息」与「启用／停用整个店铺」为两个独立选项；店铺停用时暂停所有同步及业务操作。研发基线 `4cf8ab035f37bbd9a5211890304b8a1eb18baa1b`（Beta.4，同源候选 `c05dc739`）。本稿为 Draft，已实现部分基础及准入门禁，尚未完成、部署或验收；不是生产停用授权。
>
> 复用现有 AUTH-02、CS-02/WH-04、WB-06 和 DS-06 店铺管理合同，不增加固定功能 ID，不改变 #228 的站点显示偏好、#305 的复制白名单或 #306 的显式读取设计。

> **09:49 范围更新：** 原 #309 只读保护、允许刊登并入本 #308；现行四项开关补充见 [只读保护与刊登许可](AUTH-02-STORE-WRITE-PROTECTION.md)，以两份合同共同约束最终候选。旧两开关阶段证据仅保留历史。

## 1. 面向用户的行为

店铺管理每张卡片增加两个紧凑的开关，使用现有设计系统控件（不新增页面、主题或复杂配置）：

| 选项 | 开启 | 关闭 |
| --- | --- | --- |
| 店铺启用 | 正常执行已授权且已开通的业务 | 暂停全部同步与业务操作；保留历史、授权、站点偏好、名称和任务，不解绑、不删除商品、不改变平台刊登状态 |
| 接收消息 | 未读通知可由后台接收并形成提示；正文只在用户确认点开时读取 | 不从美客多拉取该店消息、不新增未读提示；历史可看，其他同步不受影响 |

店铺停用优先于消息开关；再次启用时恢复此前设置，不强制打开消息。对现有店铺、新绑定和重新授权，迁移默认保持升级前行为（店铺启用、消息接收开启；部署级全局开关仍是上限）。停用的店铺仍在店铺管理显示「已停用」，其他页面保留历史数据的查询范围但不得作为主动业务操作目标；历史指标显示最后同步时间/暂停状态，不把未知当零。开启/停用前提示「停用期间不会同步新订单、物流、索赔或消息，请在美客多后台及时处理；不会在平台关闭店铺」。不将站点隐藏作为业务停用。

按账号和店铺云端持久化，跨设备重开/重新登录读回；当前客户端写回获确认后即更新；旧设备即使仍显示可操作，服务器也必须拒绝，不得等客户端重开才执行授权变化。后台运行以云端当前状态为准；停用不影响其他店铺或其他 owner。

## 2. 数据与接口

- 一处权威店铺级运行设置（建议在 `app.meli_store_connections` 追加 `operations_enabled`、`messages_enabled`，二者 NOT NULL DEFAULT true；具体命名以实施为准）。不能复用 OAuth `status`、`marketplaces_status`、经营模式或站点显示偏好。默认值兼容旧数据，幂等迁移，实际迁移编号须在开工时从最新 main 唯一分配（本基线最新 0050）。授权恢复不得默默重置两项偏好。
- 使用现有店铺列表读模型返回两项设置及有效状态，新增窄的 owner-scoped 单项设置写入（显式设置目标布尔值，不发 toggle、不全表覆盖），复用已有账号鉴权、UUID、CORS、错误分类、读回机制；如涉及 in-flight fence 则使用现有短事务版本/锁机制，不另建通用授权平台。跨 owner/不存在的店铺不可读写，不泄漏他人设置，服务端 SQL 必含 owner+store。
- 写入结果未知只锁该店、读回权威状态再解锁；不自动重放。停用和解绑、改名、站点显示互不替代。启用店铺也不扩大 WB-06 正式 policy v1 白名单，不改变全局消息/回复/退款/刊登/Worker 部署开关。
- OAuth 元数据与本地配置管理允许读取；主动重新授权/解绑仍走独立明示操作。停用期间不因后台业务刷新 Token；重新启用时如果 OAuth 已过期，沿用既有安全刷新或重授权提示，不清除历史，不假定恢复成功。

## 3. 服务器必须执行的暂停边界

**仅前端隐藏或修改 `RequireStoreConnection` 一个入口不足以满足要求**。基线有 128 个 backend/internal 文件引用 `meli_store_connections`（含测试），13 个引用 `RequireSiteConnection`。先绘制实际生产出网/队列入口矩阵，直接 SQL 工作路径、跨进程队列必须逐一覆盖，不以 grep 命中数作为验收证据。优先复用现有装配和授权/执行边界，不增加微服务或平台。

| 路径 | 当前代码起点（非完整名单） | 停用状态要求 |
| --- | --- | --- |
| 店铺授权及公共业务入口 | `backend/internal/meli/refresh.go` 的 RequireStoreConnection/RequireSiteConnection；`backend/internal/httpapi/stores.go` | 主动连接/平台业务执行与本地历史读取必须分开；已禁用新请求明确返回店铺暂停；设置管理仍可访问 |
| 订单、物流、补偿、账单 | `order_notifications.go`、`order_discovery.go`、`orders.go`、`order_refresh.go`、`order_billing_collector.go`、`order_coordination.go` | 自动/手动同步、补偿、账单拉取、图片补齐都停止该店的新平台调用，不推进缺失数据游标或伪造成功 |
| 已刊登/刊登/价格 | `listing_worker.go`、`listing_tasks.go`、`listing_initialization.go`、`listing_scan.go`、`product_publication.go`、`listing_price_automation*.go` | 既有任务可查看；暂停新任务、已排队任务出网及刊登/价格修改；发布未知保持原状态 |
| 商品复制 | `import_copy_api.go`、`copy_worker_dispatch.go`、`copy_worker_send.go`、`copy_worker_access.go`、copy images worker | 保留全局精确 allowlist、epoch/派发/冷却、批次证据及原预算门禁；拒绝暂停店铺新入队/出网（单件、coordinator、child、图片链都需审查），不能把停用误判为永久断授权或封锁商户分区；不重做成功行 |
| 售前、售后、索赔 | `customer_notifications.go`、`after_sales.go`、`after_sales_sync.go`、`after_sales_reply.go`、`status_notifications.go`、索赔 actions | 店铺关闭：全部读取/发送/刷新/回复/退款停止新执行；消息关闭且店铺开启：独立阻断消息接收/未读索引及新正文获取，不阻断订单/索赔或已缓存历史。未读索引使用 #306；平台读取仍须明确点开，不回退旧免已读 GET |
| Webhook inbox、补偿和恢复 | `backend/internal/notifications/worker.go`、`postgres.go`、`d1_worker_candidate.go`（隔离实现不得生产接线）、main 装配 | 官方推送是全应用，不修改平台订阅；可以收到最小本地通知/凭据，但停用店铺不得出网处理或失真标已完成。不要用假成功或快速死信丢消息，不让暂停积压无限占用全局容量；沿用现有可恢复状态和有界补偿，明确超出官方历史范围的缺口，不能承诺无证据补齐。恢复不重复创建或重放未知写入。 |

停用合同：服务器提交关闭后禁止新操作获授权/发送；在途已发送的请求可能完成或处于未知，仍保留结果/证据，禁止自动重发、回滚真实平台状态或标记成功。正在执行的任务在明确安全点停止，不能简单 cancel 所有任务、清空 lease/checkpoint/unknown。必须将关闭动作与发送前授权、旧任务 lease/回执及跨进程竞争对齐；现有执行锁/版本不能被绕过。不要为关闭而在数据库事务中持锁等待外部 HTTP。若状态是暂停中，UI 准确呈现，待在途收口再显示已暂停；若现有执行合同不足，保持功能未开放，缩小实现而不是弱化安全边界。恢复需重验当前授权、站点映射、全局政策和任务状态，只续确定未完成的项；不会自动执行刊登、回复、退款等未知真实写入。人工核验已有未知凭据可在启用后按原合同独立进行。

## 4. 分阶段实现（同一个 Draft，完整后才可合并）

1. 先完成实际调用矩阵和 AUTH-02 数据迁移、owner-scoped 设置 API、原生卡片设计，PG17 定向验证默认、重授权保留、跨 owner、并发单项修改和读回。不要合并仅有 UI 的假暂停。
2. 按现有执行边界接入各业务和后台，收口跨进程暂停/恢复、消息独立开关、旧客户端伪请求与任务状态。沿用 #283/#305 复制安全合同、#306 点开才读和 #260 断点续跑；#304 冻结不重开。不改变性能阈值、平台路由、生产开关或其他 PR。
3. 接线 UI 和其他页目标选择器，先通过现有 Chrome 行为测试再进行适用 Windows 验收；所有真实平台请求另行授权，隔离测试用模拟平台。
4. 固定一次最终 HEAD，独立复审与精确 CI，限定测试覆盖不降低，合并前等待负责人批准；不部署、不迁移生产、不签名、不 OTA。更新 AUTH-02、CS-02 现行台账只记实际证据。

## 5. 验收矩阵（最低门禁）

- A 店停用，B 店及另 owner 店铺正常；跨 owner 写入拒绝；旧客户端直接调用也被阻断；已缓存历史、授权、站点偏好、名称均不丢。
- 单独关闭 A 的消息：订单/物流/索赔仍正常；通知不触发消息 GET、未读提示和自动标已读；重新启用对新通知可处理，历史不伪造补齐。新消息只在正式订阅与全局开关允许时接收。
- A 店完全停用：每个实际出网路径使用可计数模拟平台，关闭后的新 GET/POST/PUT 等为零；覆盖手动、Worker、Webhook、补偿、Collector、复制（单件和批次及图片）、刊登与售后路径。
- 暂停期间已有 queued、in-flight、已成功及 UNKNOWN 任务共存；不丢已有数据、保留回执与取消/恢复边界，B 店不中断；重启及另一进程不能绕过；恢复仅续安全未完成工作，无重复平台写。
- 断网、401、409 或写回失败不让 UI 假称启用/停用；本机确认后刷新、重开同步、跨设备旧操作由服务器拒绝；设计紧凑、明确风险提示、无需新增 UI 页面。
- 无实际生产写入；没有真实平台/Windows验收证据时标 NOT RUN，不以 CI/浏览器模拟冒充通过。

相关：[AUTH-02 / CS-02 功能状态](../product/FEATURE-STATUS.md)、[领域契约](DOMAIN_AND_EXECUTION.md)、[模块架构 V2](MODULE-ARCHITECTURE-V2.md)、[WB-06E 生产发布方案](WB-06E-PRODUCTION-RELEASE-PLAN.md)、[视觉规范](../product/UNA-DESIGN-SYSTEM-V1.0.md)。

## 6. 当前实现进度（Draft / HOLD）

- 0051 与私有 owner/store 设置原语已接入；共享 token snapshot/refresh 领取、售后显式打开与旧刷新/通知入口、账单/物流补偿/订单发现、已刊登任务领取、单件复制领取及发送预留和新单/批次准入中已开始使用暂停状态。历史查询、旧 idempotency receipt 保留；复制正式 allowlist 不变。
- 任务领取层已按暂停状态跳过部分队列，新增双店铺和消息独立开关、复制已入队 replay/新入队拒绝的 PG 用例。**还不是完整暂停**：尚需闭环所有已持有授权的出网发送入口、批次协调器/子任务/图片链及独立回执、所有手动刊登/回复/索赔操作、本地历史和主动执行入口差异、停用期间通知容量/有界补偿、跨进程在途与恢复。尤其不能让暂停积压占满全局通知容量；原有凭据不得伪记成功。未接公開设置 API 或客户端控件，禁止生产使用。
- 本地定向 meli/notifications/migrations 编译及无 PG 单元测试通过（隔离 PG 用例未本地执行）。上一候选 3f0e412b 的 [CI 51202606954](https://github.com/Fan6512/una-seller/actions/runs/51202606954) Core FAIL：旧并发测试 TestWHPerfB1B03ConcurrentBudgetAndRecoveryTerminal 假定 resource 100 必然赢得 2/4 并发 claim，实际 no rows；已在本 Draft 只修该测试选择真实 committed proof，保留所有预算/恢复断言和失败记录。不改变 #304 或 B1B 生产逻辑。

- 2026-12-23 08:30 CST: exact HEAD 97f5aa62 [CI 51204479876](https://github.com/Fan6512/una-seller/actions/runs/51204479876) FAIL. Core and Meli Race both found the same three deterministic failures: two after-sales checks returned StoreNotFound before the existing order-pack scope check; a new copy admission test reused an intentionally expired refresh fixture. Both are corrected in this increment, with zero-provider assertions for paused messaging. WH and CS-05 additionally recorded TestPERFC2DBRevisionFence/bounded_external_guard/600ms: 503 persistence_unresolved, stage=begin, acquire=299.843663ms, begin=233.778us, no receipt SQL or COMMIT. This is the pre-existing timing/transaction-classification boundary, not a reason to weaken the performance gate or reopen #304. Preserve this red evidence; do not assert an environmental root cause or a final PASS. The first B1B proof-selection failure did not repeat.
- Batch coordinator/child candidate selection now excludes any batch with a paused current source store, including the controlled claim recheck under sorted store locks. A mixed batch waits as a unit; other batches remain eligible. Local compile passed; actual PostgreSQL claim, per-send pause/resume and in-flight settlement are not yet accepted. No setting HTTP/UI is exposed.

- 2026-12-23 08:56 CST: [exact CI 51209508868](https://github.com/Fan6512/una-seller/actions/runs/51209508868) for 22599223: former three deterministic failures cleared (Meli Race PASS; WH and CS-05 PASS, WB06/PG17/media/desktop PASS), Core alone failed TestListingWorkerCancellationReleasesLeaseInPostgres: reset fields/error code indicated shutdown, but task was still running with lease. This is consistent with a second slot racing shutdown while claiming a just-released row; not proven root cause. The bounded DB-only claim now returns its lease despite parent cancellation, then performs shutdown cleanup without starting upstream work; existing cancellation regression remains unchanged. New CI required.
- Formal and legacy batch coordinator/child GET reservations now check pause inside the existing store-first transaction before charging/committing a permit. Known paused reservation is not a COMMIT UNKNOWN; the coordinator checkpoints its durable work and a paused child yields its existing checkpoint without charging a failure. Already-committed permits retain their in-flight receipt. Copy-image claim and pre-download permission also use the persisted source-store setting; a denied download releases its exact slot without incrementing attempts. New PG counterexamples cover claim->pause->reservation denial without budget spend, resume, and image lease refund.
- Notification admission now rejects a new paused-store or paused-message delivery with 503 (no false ACK, no job/receipt insertion); existing committed duplicate still ACKs. The prior 20,000 physical safety cap is kept; paused accepted jobs do not consume the 32 active discovery/compensation scheduling limit. A new two-store test covers 32 parked jobs and independent compensation. Existing accepted jobs remain; provider deliveries rejected during pause may expire, so recovery cannot promise gap-free history. The hard global physical queue cap can still cause ordinary 503 if the pre-pause backlog was already near capacity; no unbounded parking, fake acknowledgements or deletion is authorized. This residual saturation behavior must be accounted for before enabling settings.
- Local non-PG package tests passed meli 52.244s, media 1.341s, notifications 0.611s; subsequent narrow compatibility/fixture/lease changes compiled, not actual PG. Other actual business dispatch paths and recovery, settings HTTP/UI and full acceptance remain HOLD.

- 2026-12-23 09:14 CST: [exact e1915411 regular CI 51213224348](https://github.com/Fan6512/una-seller/actions/runs/51213224348) and [WH-PERF 51213224025](https://github.com/Fan6512/una-seller/actions/runs/51213224025) SUCCESS; all applicable backend/desktop lanes passed, Windows scope-only 51213223928 SUCCESS. Prior listing cancellation and WH red records preserved.
- This candidate binds exact owner/store (and message kind where required) to the shared paced GET boundary; C0 reads, category rules/prediction, listing scan/description/price, legacy single copy, order details/discovery/Billing/shipment, missed-feed reads, unread/explicit open/claim readback and related paths consult committed preferences just before actual provider dispatch. Controlled copy uses its earlier persistent permit rather than double-checking after commit. OAuth onboarding is distinct, token rotation already has a fenced admission; existing write reservation transactions for publication/reply/claim actions now require eligible store settings before reserving the permitted send; existing in-flight receipts and local historical readback remain valid. Local purchase/financial and sync initialization/review/reset/continuation operations check settings without blocking historical reads or in-flight persistence. New PG test asserts a reused context/token is denied on the next actual page without sending, messages independently paused, resume and cross-owner rejection.
- Draft HTTP PUT /api/v1/account/store-operation-settings now accepts only owner-scoped store_id, setting (operations or messages), explicit enabled bool; no platform IO; returns both persisted preferences. Store list returns the flags, OAuth reauthorization preserves the setting; CORS/invalid request, PG independent assignment/idempotency and cross-owner tests added. Desktop store card toggles, explicit pause warning, failed-write cloud readback, unknown lock and account lifetime, historical lists retained and active operation filtering added. New Chromium fixture performs four actual mock server PUTs for independent message/store pause/resume and confirms other shop unaffected; global message subscription/worker gates still apply.
- Local non-PG Go meli/httpapi tests passed (54.507s / 19.238s); HTTP route test passed, final package compile passed. TypeScript/Vite build PASS; 50/50 focused UI tests PASS after production build (initial run 49/50 because build artifact prerequisite absent, preserved not a source defect); real Chromium ordersScope local fixture PASS 1/1 including both independent switches. Actual latest PostgreSQL, exact HEAD CI and independent review still required. User can see existing historical records; paused new event admission is explicitly not acknowledged and platform retention may prevent complete catchup. Hard cap remains 20,000 (extreme already-existing backlog still backpressures); assess residual capacity and every external/local business entry in final review. No production change, installation, platform write, signing or OTA.


- 2026-12-23 09:30 CST: fixed candidate 0f5a3e93 [exact CI 51216521045](https://github.com/Fan6512/una-seller/actions/runs/51216521045) and [WH-PERF 51216520931](https://github.com/Fan6512/una-seller/actions/runs/51216520931) SUCCESS; Core PG database supplied, meli/notifications packages PASS; Windows 51216520801 scope/previous-validation only PASS, native NOT RUN. Independent review HOLD: three P2 pause-after-claim boundary findings, no P1 found. This follow-up moves billing sent accounting after the actual GET permit and refunds only provably unsent paused attempts; reply recovery refunds the unspent readback check with the exact lease-expiry CAS even if the count is reused, retaining the original unknown POST and prior evidence; claim supplemental reads denied by a pause return Deferred instead of completing the job with partial evidence. In-flight admitted requests may finish, as the UI now states. The existing notification aging window is wall-clock-based (24h) and remains bounded: a long-paused accepted pending job may later reach the existing dead-letter limit on ordinary deferral after resume, and pre-pause physical backlog can still reach the existing 20,000 cap. No false ACK, deletion, blanket retry, or guarantee of gap-free recovery. These limits are explicit, not claims that external history is preserved indefinitely. Added tests for marker/attempt refunds, stale reply lease rejection and resume, and claim detail pause/resume. Targeted local non-PG tests and TS typecheck PASS; PG cases compile but require exact CI. No production changes. Future read-only protection and publication permission are a separate [Draft #309](https://github.com/Fan6512/una-seller/pull/309), not included in this PR.

- 2026-12-23 09:49 CST: 负责人明确改为同一 #308 集中四项开关；[只读保护与刊登许可补充契约](AUTH-02-STORE-WRITE-PROTECTION.md) 随本 Draft 合入，#309 不再单独交付。最终验收须覆盖四开关真实业务入口，不以此前两开关 CI 代替。

- 2026-12-23 四开关集中实现：9c6d3615 [常规 CI 51220924279](https://github.com/Fan6512/una-seller/actions/runs/51220924279) 和 [WH-PERF 51220924300](https://github.com/Fan6512/una-seller/actions/runs/51220924300) 均 SUCCESS，原暂停恢复整改有独立历史证据；Windows scope-only PASS、native NOT RUN。新四开关把 #309 唯一需求文档迁入原 Draft，复用 0051 幂等新增字段、owner/store 单项更新及动作许可（safe read / side-effect / manual business / publication）；实际刊登、回复和索赔写预留及显式订单/索赔会话副作用读取受保护，现有允许的读取、同步、本地合法复制源与产品草稿、在途核验仍可执行。手工采购及利润编辑受只读保护，账单自动读与历史不受影响。列出真实外部请求边界，OAuth 凭据刷新为认证维护并非平台经营写入。客户端四开关按独立值保存并显示有效状态；禁止刊登/只读归为明确未送达而非未知，未扩大授权或业务开关。新增 PG 反例检查优先级/零实际请求、HTTP 四字段、跨 owner、实际刊登目标/回复/索赔/显式打开、订单采购和利润手工写入；本地受影响 Go 定向非PG（meli 3.131s/httpapi 0.666s）PASS，新增 PG 用例本地仅编译，TS/Vite PASS；实际 Chromium + 售后回归 13/13 PASS（模拟执行八次独立 PUT、两个店铺）。首次 TS 作用域错误已修后验证通过。最终精确 CI 与独立增量复审均待完成；不部署、无真实平台操作、无原生 Windows 实测。


- 2026-12-23 10:10 CST: fixed four-control candidate 0d8ba5da [CI 51223357901](https://github.com/Fan6512/una-seller/actions/runs/51223357901) FAIL, [WH-PERF 51223357974](https://github.com/Fan6512/una-seller/actions/runs/51223357974) SUCCESS, Windows 51223357900 scope-only SUCCESS (native NOT RUN). Independent read-only review HOLD, no P1 or actual disallowed write/side-effect GET bypass found; prior three pause/recovery fixes verified. Core, Meli Race and WH/CS-05 reproduced the same deterministic legacy cross-owner error contract regression (TestClaimActionOtherOwnerCannotAccessOrWritePostgres): the policy check preceded exact local claim scope, returning StoreNotFound instead of SiteNotAuthorized. The fix moves both action options and execute to the shared claim snapshot function, confirms local owner/store/site/seller/claim scope first, then checks the operation policy and uses a side-effect scope at actual GET; existing store-lock write gate remains. Desktop browser/build's old SSR test module did not export the new field registry; fixed only its isolated mock and added a four-toggle-per-card assertion. Desktop unit ordersScope Chrome produced no DOM or business assertion after 30s (last diagnostic Vite connecting); no proven environment root cause, timeout and coverage unchanged. Targeted local SSR 1/1 PASS, existing actual headless Chromium standalone PASS (8.30s, fixture 5.09s), non-PG Go claim and priority PASS (2.157s). No alternate production data or mock path in shipping client. PG migration/restart, WB06/default pacing, Media, docs passed at old SHA; only the above root causes found in raw failing CI. Final exact candidate CI and narrow independent recheck still required. No production operations.
