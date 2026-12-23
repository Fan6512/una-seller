# WH-04 客服通知与售后工作台
 
下文「资源、模块和权限」与「门禁」记录旧版只读接入的设计基线，不代表现行部署状态；当前主线和上线门禁见后文。本次台账更新不调整官方订阅。

## 资源、模块和权限

- `marketplace_questions` → GET `/marketplace/questions/{numericID}`；`marketplace_messages` → GET `/marketplace/messages/{opaqueID}`，只接受严格路径、有限字母数字 ID；不接受任意 URL、查询参数、附件、pack 路径。参见 [官方问答](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling)、[官方消息](https://global-selling.mercadolibre.com/devsite/messaging-after-sale-global-selling)、[官方通知](https://global-selling.mercadolibre.com/devsite/receive-notifications)。
- 0016 扩展现有队列约束，新增私有 RLS 客服投影，不改已有订单/货件、采购/账单、游标。客服投影以 store/child/site/topic/id 唯一；商品或 pack ID 只作关联，不当作订单号。只保留白名单状态、内容、翻译、答复、方向和时间；不保存原始 JSON、买家身份字段、附件或 Token。文本本身可能含个人信息，未来 API 必须严格 owner 校验、no-store、纯文本渲染、脱敏日志与保留策略，不得发送第三方 AI。
- 父级 seller 仅在官方站点和映射能唯一确定子账号时接受；同一子账号的多个物流模式不复制客服记录；不同子卖家不合并。消息要求响应唯一 ID、seller/pack resources 和一方为对应卖家/父账号，其他已知子账号不能冒充买家。提交前再次验证映射和 worker fence。按本地读取开始时间拒绝旧响应，不假定官方有 last_updated；不声称可完全抵御上游自身缓存回退。
- 复用 orderGET 后台优先级、应用级持久化限流、事务互斥、延迟及 429 规则；401/403 进入授权退避，不自动发消息、答复、标记已读、退款、修改商品。Model 6 文档明确限制问答及消息 API，需真实 CBT 权限证据，禁止绕过。
- 仅实现接收/回读/本地投影候选；历史会话读取、未读/已读语义、回复、附件、UI、翻译服务均不在本 PR。官方消息 GET 是否隐式改变已读状态必须取证，不能假设 GET 无副作用；若存在隐式已读且无只读方式，保持该主题不启用并调整合同。

## 门禁

CI 全量 Go/PG，0016 新装/重复/从 0014/0015 升级，接收四主题并拒绝非法路径，重复/乱序/跨租户、歧义映射、授权撤销、消息参与人冲突、状态受限清除正文，429 双向保护，真实 PG 重启。真实 CBT 仅现有授权 GET 证据，需独立审核确认不标记已读；任何官方写入、生产迁移、订阅启用须另批。

后续 WH-05 复用同一队列与协调器，不把客服、纠纷、商品混成一个业务表。OPS-02 暂不暴露客服文本，先按授权范围返回运营摘要；OPS-03/WH-06 补偿与生产接入另行验收。

### #221：本地订单包与官方读取门禁

- 工作台和已同步订单详情均可打开「查看本单消息」。列表 GET 仅读本地投影，分页绑定店、站点、子卖家和订单包；会话打开时先展示本地消息。仅 MELI_AFTER_SALES_CONVERSATION_SYNC_ENABLED=1 才发独立 refresh POST，服务端验证 owner、连接、站点、子卖家和已同步订单或已核实的本地消息关联；成功再读取本地第一页，失败显示未能更新并保留已有内容。这个 POST 只更新 UNA 私有本地消息缓存，不是官方回复接口。
- [Global Selling 待处理消息](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/pending-messages-gs) 明确区分订单包读取与标已读。候选仅使用 GET /messages/packs/{pack_id}/sellers/{seller_id}?tag=post_sale&mark_as_read=false（分页始终带相同参数），不回退到默认会标已读的调用。历史每段最多 5 页、每页最多 30 条；长会话先读取首尾及有界范围，未完成返回与账号/店铺/站点/子卖家/订单包绑定的续页游标，用户可手动补更多。单段内发现总数变化、重复、页形不合或资源身份不合，整段不提交，也不删除旧消息。偏移分页不能保证总数不变时上游没有重排。刷新请求失败和刷新已确认但本地读回失败分开，后者重试只读 GET。
- 后台复用原来通知队列、令牌、限流、事务、租约及重试。已知消息用本地 pack；新通知通常只有消息 ID，先查询同一授权卖家的 unread 包索引，再与已同步订单交集。最多考虑 24 个本地候选、每次最多 3 个。每个候选仍最多 5 页：若按上游实际页容量可读完则连续扫描、按实际行数前进；较长会话优先探首尾，再按重试轮次有限采样中间页，不假定平台固定正序或倒序。只在查到通知的确切 ID 后保存同次已读且同包、同站点、同卖家校验通过的消息，包括平台已存在的卖家回复，不为了入库去补完历史。找不到本地订单关联、已授权页未命中消息、平台读取失败分别记录 message_order_unresolved、message_event_not_found、message_platform_read_failed；原授权/限流分类不变，绝不确认尚未找到的事件，超过重试预算进入原待核实流程。不降级到旧单消息接口。轮询不是全店历史补偿，也不保证覆盖所有遗漏通知；打开时补齐已知订单。
- 只保存原投影白名单，拒绝不属于同一订单/卖家/站点或复用同 ID 至另一订单的结果；不读取附件，不保存平台已读字段或原始 payload，不新增表。不自动开 webhook 主题或回填历史。默认关闭；实际打开前独立验证：一笔已有未读的普通 CBT 订单会话即可（例如十来条消息），先读同一卖家的官方 unread 索引作前置基线，再验证免已读同步和打开时补齐，最后再次读索引，并核对同一批观察到的消息已读时间；不在此验收中部署、改订阅、显式标已读、对买家发消息或主动轮换 Token。并发有新消息或另一设备标读导致基线变化时标记证据不足，不能报 PASS。另核对自动通知天然样本、live 网关 POST 及部署配置。不把隔离 PG/模拟 HTTP 验证当作该证据。
- 索赔对话是独立接口：关闭读取时只显示已有索赔状态、责任与期限。不能用订单会话的免已读参数证明索赔读取无副作用。三类发送默认关闭。


### 关闭与回退

- 关闭会话同步时，消息通知在任何店铺授权读取或平台请求前进入 `message_sync_disabled` 延后状态；不回退到旧单消息 GET，也不写本地投影。沿用既有有界等待：不消耗尝试次数，退避且等待超过 24 小时进入死信；恢复开关不承诺补齐死信。售前问答和索赔不受此开关影响。
- 默认保持关闭；验收前也不改通知订阅。按普通真实未读会话、实际网关、自然通知分别取证。索赔对话与人工回复已接入主线，仍单独验收，不随订单消息开启。

## 三类对话：已合并，未上线（2026-12-13）

- [#241](https://github.com/Fan6512/una-seller/pull/241) 售前问答、[#242](https://github.com/Fan6512/una-seller/pull/242) 订单消息、[#243](https://github.com/Fan6512/una-seller/pull/243) 索赔回复均已合并。#243 合并提交 `35d73ab0` 的 [主线 CI](https://github.com/Fan6512/una-seller/actions/runs/49104190361) 已通过（Go/PG17、桌面测试与构建；MV3 按范围跳过）。这不是部署或真实店铺验收。保留 main 的单页订单包发送/核验门禁、历史补齐与无重发语义；不恢复旧人工 re-arm 或扩展订单包发送范围。问答/订单包的 unknown 仍可仅用 GET 人工核验；不会再次发送。
- 索赔读与发分别默认关闭，发送要求独立回执恢复开关；发送前核对 owner/store/site/seller、索赔角色、唯一调解员、当前阶段与卖家 available_actions，并重新读取历史和校验版本。事务内锁定本地索赔投影，沿用 0045 持久占位及唯一索引；不新增迁移。仅 HTTP 200/201 且精确文本或 JSON 字符串回执确认。仅官方文档列出的特定 401 身份拒绝、403 PolicyAgent 拒绝判定为未发送；处理店铺授权后，重新读取对话并重新确认，同一轮最多手动再试一次。裸状态码、通用 400/422（含重复动作）、429、超时或不明确的成功回执仍记 unknown，不自动重发、不允许工作台解锁。崩溃后的过期占位只在本地转 unknown，不调用索赔 GET。发送预检会重新读取索赔详情及对话（可能改变已读）；发送后及回执恢复不读索赔。未知角色消息仅显示合并提示，不显示正文且不授权发送。禁止自动发送、退款、附件与订阅变更。
- 上线前分别核对：售前授权与可答状态；订单会话双向同步与普通未读样本的已读不变（不要求 150 条，不进行真实发送）；索赔角色、真实发送回执的 HTTP 状态和正文、独立读取的已读影响，以及生产 0045 的 `after_sales_pending_v2` 部分唯一索引是否有效。索赔读取、发送、通知订阅和部署分别验收、分别授权。

### #243 索赔角色与可见性契约补充（2026-12-13）

- [官方索赔消息](https://global-selling.mercadolibre.com/devsite/manage-claims-messages) 列出 GET 的 complainant/respondent 角色和本方 moderated 消息可见规则；[发送动作表](https://global-selling.mercadolibre.com/devsite/en_us/seller-campaign/manage-claims-messages) 与 [争议处理说明](https://global-selling.mercadolibre.com/devsite/api-docs/manage-claim-resolutions) 明确 dispute 只向 mediator 发送。保持本地仅人工答复当前阶段入站消息的策略；不新增主动联系、附件或其他索赔动作。
- 正文及翻译仅在 moderation.status=clean 且 message.status=available，或本方发出的 moderated 时展示；对方 moderated、审核拒绝/待审核、未知状态继续遮蔽。moderated 不是审核通过的充分证据；仍需真实样本验证两字段组合。未知或无法唯一验证的角色若涉及本店，则不显示正文、不授权任何旧 turn；与本店无关的消息继续过滤。较新的已遮蔽消息保留其时间位置，不回退到旧消息授权。
- 新增按官方 GET 角色构造的模拟 dispute 响应、接收方约束、moderated 可见性、未知角色入站/出站阻断、版本失效及防重回归测试；非真实商家样本。不能用这些模拟结果替代真实角色、审核状态、读取副作用或生产启用验收。


## 2026-12-22 · Explicit-open correction (CS-02 / WH-04)

Beta.3 real evidence (redacted): the documented child-scoped path with `mark_as_read=false` returned HTTP 403 for several bound packs using a CBT parent token. A CBT `/marketplace/messages/packs/{pack}` read with the same query returned 200 but decreased one observed unread count from 1 to 0 (overall 40 → 39). Reads stopped immediately; this is a real read-state side effect, not a successful no-read acceptance. The unread index also returned `userId=0`; the API documents a requesting-user ID, and the live placeholder cannot establish identity. No identifiers, tokens or bodies are included here.

The owner approved explicit user-open semantics: notification-driven background work may only collect local-scope-verified unread hints/count, without fetching bodies or intentionally marking read. The conversation list and navigation use local cache. A visibly labeled action may use the documented CBT pack read and may mark platform messages read; never retry after an uncertain result.

First implementation slice: a separate default-OFF `MELI_AFTER_SALES_EXPLICIT_OPEN_ENABLED` and `POST /api/v1/stores/after-sales/open` require explicit confirmation and an exact, unambiguous synchronized order pack. Only one page per action, no automatic provider retries/redirects, no automatic fallback, no reply eligibility. All message identity/resource/site/participant evidence is verified before caching; scope is rechecked in the write transaction. A truncated first page is partial, not complete. Prior legacy message body sync / open-refresh / reply checks are blocked whenever explicit-open mode is selected. The existing old no-read configuration remains OFF in production.

Background implementation: the same default-OFF mode changes message notifications to authenticated unread-index trigger processing only. The request uses the original notification user, applied to verified owner/store/parent and current child/site/order intersection. A numeric zero user ID is only an untrusted pack/count hint, never identity. Any other nonzero mismatch, omitted/null response field, malformed count or duplicate pack fails closed. Trigger receipt processing is explicitly HintOnly: no exact message ID was retrieved, and nothing is written to the body projection. This is implemented only for the existing production inbox Worker; the isolated D1 candidate retains its exact resource-ID requirement and must not be activated together with this mode. Migration 0050 stores only scoped positive unread observations and timestamps (private RLS, no raw payload/body); updates are monotonic and repeatable. The 1,000-pack cap, filtered or incomplete results, and any unknown outcome never delete hints, mark omitted packs as read, or claim a current zero. List shows the latest 50 unhandled local observations, explicitly historical/possibly stale, with a separate link to the local conversation. After successful complete explicit open, a timestamp CAS acknowledges only older local observations; it neither deletes history nor asserts a platform unread count of zero. Partial/uncertain reads preserve hints; newer positive observations reappear. No automated body reads, replies or claims/refunds.

Explicit-open error contract: `after_sales_open_not_dispatched` proves the conversation GET never entered its transport (local confirmation, scope, admission, cooldown, pacing, database/advisory gate). A user may manually retry after addressing the condition. Once the transport was attempted, any failure including HTTP 429/503, broken connection, invalid payload, or failed cache write is `after_sales_open_unknown`: the platform might have marked messages read. There is no automatic retry or safe-retry action for this result. The local list capability verifies current connected/verified child-site mapping and an unambiguous local pack without requesting OAuth credentials or the provider.

**Still HOLD:** exact CI, independent review, isolated behavior acceptance, actual CBT response shape and live notification delivery/identity, migration/role preflight and user-approved production configuration. No further probes on real unread packs without separate approval; no production deployment, migration, subscriptions or feature change by this PR.

Official: [Pending messages](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/pending-messages-gs), [Post-sale messages](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt/messaging-after-sale-global-selling), [Receive notifications](https://global-selling.mercadolibre.com/devsite/receive-notifications?nocache=true).
