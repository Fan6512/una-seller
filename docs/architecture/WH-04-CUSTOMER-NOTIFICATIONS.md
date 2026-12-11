# WH-04 客服通知只读处理（候选）
 
基线：WH-03 #100 已合并。保持 `MELI_WEBHOOK_ENABLED=0`，不得修改官方订阅。候选实现，尚未独立编译或实际联调。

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
- 后台复用原来通知队列、令牌、限流、事务、租约及重试。已知消息用本地 pack；新通知通常只有消息 ID，先查询同一授权卖家的 unread 包索引，再与已同步订单交集。最多考虑 24 个本地候选、每次最多 3 个。每个候选先探首尾，再按重试轮次有限采样中间页；不假定平台固定正序或倒序，不等待历史补齐，只提交已查到的通知 ID。找不到本地订单关联、已授权页未命中消息、平台读取失败分别记录 message_order_unresolved、message_event_not_found、message_platform_read_failed；原授权/限流分类不变，绝不确认尚未找到的事件，超过重试预算进入原待核实流程。不降级到旧单消息接口。轮询不是全店历史补偿，也不保证覆盖所有遗漏通知；打开时补齐已知订单。
- 只保存原投影白名单，拒绝不属于同一订单/卖家/站点或复用同 ID 至另一订单的结果；不读取附件，不保存平台已读字段或原始 payload，不新增表。不自动开 webhook 主题或回填历史。默认关闭；实际打开前独立验证：一笔已有未读且超过 150 条的合法 CBT 样本，先读同一卖家的官方 unread 索引作前置基线，再按免已读路径读首尾与必要续页，最后再次读索引，并核对同一批观察到的消息已读时间；不在此验收中部署、改订阅、显式标已读、对买家发消息或主动轮换 Token。并发有新消息或另一设备标读导致基线变化时标记证据不足，不能报 PASS。另核对自动通知天然样本、live 网关 POST 及部署配置。不把隔离 PG/模拟 HTTP 验证当作该证据。
- 索赔对话是独立接口：当前只显示现有索赔状态、责任与期限，不能用售后的免已读参数作为索赔无副作用的证据。售前答复、售后回复、索赔动作均未开启。
