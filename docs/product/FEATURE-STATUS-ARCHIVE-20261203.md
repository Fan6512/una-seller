# UNA Seller · 功能状态总台账历史归档快照

> **归档日期：2026-12-03 18:36（北京时间）**
>
> **归档基线：** main `97320afe04f6e2f22c0e494f3b06ad5c6b0924bb`，原文件 Blob `4fb5dc548aa8c21a69d8fd7e22f0609009a10d55`。
>
> 本文件逐字保留本次当前状态重整前的完整台账，包含过时的生产状态、历史排查步骤和变更记录。归档只用于追溯，不作为当前执行依据；当前功能状态、生产基线、执行顺序以 [FEATURE-STATUS.md](FEATURE-STATUS.md) 为准。

---

# UNA Seller · 功能状态总台账

> **当前唯一状态入口** · 更新日期：2026-12-03（北京时间）
>
> 产品范围：Mercado Libre CBT 跨境运营 ERP。核心链路：商品采集 → 工作稿/产品箱 → AI 整理 → CBT 刊登 → 已刊登管理 → 订单、物流、售后与财务。Amazon 等平台主要作为采集来源。
>
> **状态统计：81 个固定功能 ID。** 本台账只维护当前状态和下一步；详细历史、旧流程图、旧验收快照见 [历史归档](FEATURE-STATUS-ARCHIVE-20261130.md)。

## 0. 项目当前快照

| 项目 | 当前已核实状态 |
|---|---|
| 仓库 | [Fan6512/una-seller](https://github.com/Fan6512/una-seller) |
| 仓库可见性 | Public |
| 软件许可 | Proprietary Software，完全闭源专有许可；不授予一般开源使用权 |
| 版权权利人 | 范宾朋（FAN BINPENG） |
| 组织迁移 / Blacksmith | 负责人已决定暂不迁移，暂不接入 Blacksmith；继续使用个人仓库与现有 GitHub Actions |
| main | PR #155 已 Squash Merge（`84e74bc0ef4d63e550ffaa94287f26dbe1a0c79c`）；#157 已 Squash Merge `949ea1b8`，其诊断日志候选 e3f2c038 已独立部署并接替 729072e3，Collector 关闭，Webhook 400/503 已定因 |
| 最近 Main CI | [46918699312](https://github.com/Fan6512/una-seller/actions/runs/46918699312) SUCCESS（#155 合并 SHA，Go/PG17 及停库重启通过；无部署 Artifact） |
| WH-03/WH-06 Hotfix Linux CI | [Run 46806370917](https://github.com/Fan6512/una-seller/actions/runs/46806370917) SUCCESS；固定源码 fdc32671，Artifact 15568793531，二进制 SHA 与本次 FIN-02A 部署前运行文件一致；当前生产身份见下行 |
| 生产后端 | 独立源码 e3f2c038a52dfaf51b723a34b8f4631fe9754c7d（基于 729072e3），2026-12-03 14:05 北京时间部署；固定 Artifact 15690258567，运行 SHA256 20226458886848e7be8c8fa4b7fe96f84ec84db23286f5a3cee1e31b98dc6a49；无迁移，配置/unit 未变，Collector=0。T+120 完成：400 全为 unsupported_topic、503 全为 topic_disabled，capacity 拒绝 0，未回滚；[部署回执](../architecture/WH-157-WEBHOOK-REASON-DIAGNOSTICS-DEPLOY-20261203.md) · [前一版回执](../architecture/FIN-02A-V3-PRODUCTION-DEPLOY-20261203.md) |
| 桌面客户端 | V0.8.0 签名测试版已发布；V0.9.0 版本文件已合并，但签名构建、Tag、Release/OTA 按负责人决定暂缓 |
| 店铺与账号 | 2026-12-03 生产只读盘点：2 个 UNA Seller 内部 owner、4 条 connected/verified CBT 店铺连接，每条 5 个站点映射；其中 3 家纳入本轮官方授权 scopes 核验，另 1 家仅确认连接状态；不据此推断全部为 UP 店 |
| 近期 PR | #151、#152、#153、#154、#155 均已于 2026-12-02 Squash Merge；#157 已 Squash Merge `949ea1b8`，其诊断日志候选已部署并完成 T+120；#155 经独立候选部署，Collector 关闭，T+30 核心检查通过、Webhook 保留 WARN；#154 合并提交 `49585b18`，生产只读 Pack/Shipment 诊断限定范围 PASS，完整费用归属仍 BLOCKED；#141/#149/#150 亦已合并；PUB-06A 仍未部署、0028/0029 未应用、Worker 未启用 |
| CI 门禁 | #144、#147 均已合并；#147 修复 classifier stdin 传递，补齐失败显式兜底、27 条双调用形式测试及自动计数。Issue #145 跟进上一正式版本 schema 升级演练；#146 跟进 Windows scope 成本优化；#148 跟进候选 self-test 与可信门禁的执行隔离（尚未建立强隔离） |

**生产部署边界：** 当前运行独立候选 e3f2c038a52dfaf51b723a34b8f4631fe9754c7d，基于 729072e3，仅移植已审查的 #157 脱敏日志补丁（2 文件，仅日志，无行为变更），不等同于全量 main。无迁移，配置与 unit 逐字未变，Collector 保持 0。PUB-06A、0028/0029、商品同步 Worker 和 V0.9.0 客户端发布均未执行。

## 1. 状态定义与维护规则

| 状态 | 判定标准 |
|---|---|
| 开发中 | 已有实施分支或 Draft PR，代码仍在开发/复审/验证中 |
| 待实测 / 待联调 | 代码已合并或已部署，但真实账号、自然样本、GUI、设备、权限或端到端验证未完成 |
| 已完成（限定范围） | 约定的最小范围已合并，并有明确真实业务/操作验收 PASS；必须写清完成边界 |
| 阶段已结项 | 阶段性试验或评估已结束，但结果可能未达到门槛；不等于产品交付 PASS |
| 待开发 | 尚缺实现；有明确前置条件时先完成依赖 |
| 暂缓 / 依赖阻塞 | 负责人明确暂停，或依赖真实商品、权限、数据源；未获恢复批准不启动 |
| 候选 | 方向登记，尚未立项，不承诺当前版本交付 |

维护约定：

- **固定 ID**：一个独立功能只保留一个 ID；新需求新增 ID，既有需求更新原行，不重复建任务书或 Issue。
- **CI 不等于交付**：CI、合并、生产部署、签名 Release、Windows GUI、真实 CBT 业务验收分别记录；不能互相替代。
- **不提前写平台**：Mercado Libre 官方刊登、图片上传、客服回复、纠纷操作、订阅变更、生产迁移和服务启用，均需按原门禁单独授权。
- **普通台账维护直接提交 main**：功能登记、状态、PR/Issue 关联、验收结果、流程与历史摘要更新不单独开 PR。
- **重要变更仍走 PR**：业务代码、业务规则、架构/API 合同、数据模型/迁移、安全权限、部署配置、CI、仓库治理及许可证变更必须走 PR。
- **完成标准**：只关闭已验收的最小范围；未验证的扩展能力继续留在对应 ID，不因同一模块其他部分完成而自动 PASS。
- **证据优先**：状态冲突时先核对当前 main、开放 PR、部署回执和真实验收；旧记录保留在归档，不覆盖为当前事实。
- **时间统一**：面向业务的时间使用北京时间。

## 2. 当前执行顺序

### P0 · FIN-02A + FIN-02B + OPS-05 财务联合验收

目标：以真实订单完成 Seller Center 净回款、1688 采购成本、打包成本、订单日固定汇率、订单利润及运营中心每日销售额的一致性核对。**账单估算不能冒充实际回款；Pack/共享 Shipment 费用没有可靠官方归属证据时，不得自行分摊到单笔订单。**

- **FIN-02A 关键前置：** PR [#154](https://github.com/Fan6512/una-seller/pull/154) 已于 2026-12-02 Squash Merge（`49585b18`），只读 Pack/Shipment 费用归属诊断开发完成、尚未部署，列入「已合并、待生产验收」。原生产只读诊断覆盖 129 单、126 个 Pack、126 个 Shipment；发现两组多订单 Pack（分别 2 单、3 单），其中只有一组含两笔 paid。三个代表 Shipment 的完整成员接口均返回 401；paid 组 USD 57.95 CCSI 关联多单，只保留一次；取消组 Billing 被现有解析合同拒绝。**完整订单级费用归属链仍 BLOCKED**；#154 不新增净额来源或分摊算法，跨 Pack operation 证据不足时保持 `unknown_scope`，不得自动分摊。
- **FIN-02A #155：** 已合并 `84e74bc0`；2026-12-03 获明确授权，以独立候选 `729072e3`、[CI 46922567553](https://github.com/Fan6512/una-seller/actions/runs/46922567553)、固定 Artifact 15629715556 部署。0030 已清除 115 笔旧采集状态、96 笔旧估算；137 单其余字段、人工/实际确认、采购/打包成本和 49 条固定汇率保留。Collector=0，未重建；预计净回款为空属预期。T+30 核心检查通过，但既存 Webhook 400/503 未定位，自然物流有样本、自然订单样本缺失，完整验收保留 WARN。准备阶段固定 Artifact 真实只读探针得到带 shipment_membership_unknown 的 USD7.90 预计值，不等于生产自动生成或实际结算。[部署回执](../architecture/FIN-02A-V3-PRODUCTION-DEPLOY-20261203.md)。
- **FIN-02A Collector 首轮生产验收（2026-12-03 17:31 北京时间）**：现场回执确认 17:29:38 启用、17:30:05 首轮结束，现行生产 `e3f2c038` 不变，仅 Collector=1 后重启，内外健康 200、匿名 401、NRestarts=0。Supabase 只读交叉核验：138 单；V3 attempt 10（MLB done 9、review 1，deferred 0），estimate 9；9/9 净额、物流净成本、费用归属、Pack/本地 Shipment、MLB 税费门禁复算一致，9/9 保留 shipment_membership_unknown；摘要存在且 evidence 标识一致，未重算 Go 摘要或重新调用官方接口。1 笔 estimate_gate_rejected 未生成估算，具体子门禁未核实。旧算法 0，人工/实际确认各 0、采购/打包各 1、固定汇率 50 行与启用前计数一致；指定验收订单采购/打包/固定汇率保持原值，尚未采集；9 笔估算均缺完整成本，完整利润覆盖 0。启用及首轮重建限定范围 PASS，全部重建、指定订单自动净额/利润和 FIN-02B/OPS-05 联合验收仍未完成。Collector 保持开启，每 2 小时、单 scope 最多 10 单、现有门禁与重试策略不变；启用前 92 笔分属 8 scopes，静态无重试模拟 12 轮首次覆盖、指定订单第 7 轮，仅作参考。禁止加速、插队、手工写净额或恢复旧估算；不迁移、不重复 CI/PG17/Windows 构建。
- **FIN-02B：** 后端已于 2026-11-29 部署，迁移 0026 已应用；实际结算仍需用真实净额与成本完成订单级利润、带 Bearer API 和客户端 GUI 核验。
- **OPS-05：** 销售额与利润后端接线已部署；待有新订单的自然日样本，核对北京时间、店铺/站点范围和覆盖率。无订单显示“—”，不回填历史；趋势图后置。
- **联合验收完成条件：** 同一批真实订单的净额、成本、固定汇率、利润公式和首页日汇总能互相对账；共享费用归属未证实的订单明确标记风险，不强行计算。

### P1 · ORD-03 订单状态与发货 SLA 专项验收

- #137 已部署；生产七态统计及两笔待发货订单 SLA 落库已有 PASS。
- 继续验证真实 404/非法响应退避、异常隔离，以及带有效会话的筛选 API/HTTP/Windows GUI；不能以七态统计通过代替全部 SLA 场景验收。

### P2 · PUB-06A 全店全站点商品初始化同步生产验收

目标：新绑定店铺只需点击一次「全店全站点初始化同步」；服务端创建父任务，并为全部已验证站点/物流范围建立独立子任务；关闭客户端后服务器继续，重新打开后恢复父/子任务进度。

- Issue：[ #140](https://github.com/Fan6512/una-seller/issues/140)；PR：[ #141](https://github.com/Fan6512/una-seller/pull/141)。
- PR #141 于 2026-12-01 Squash Merge（2efbf986f197b2b3bfc3d2030a05420632749b57）；#149、#150、#152 均已合并，#152（f69f9c86）补齐父任务 → 多站点子任务 → Scan → 详情保存 → ListPublished 读回的 PG17 集成测试，包含空站点。
- Linux/PG17 集成、1025 ID 场景和真实只读扫描已有证据；ZYC 5/5 范围、285 个唯一 ID、13 页、0 重复，两次结果一致。
- **生产仍未迁移/部署/启用：** 0028/0029 尚未应用，四张任务表不存在，Worker 未启用。后端候选需再次锁定 SHA，并在隔离 PG17 验证生产基线升级、重复迁移及业务数据保留；确认备份后分别批准迁移、API 发布及 Worker 启用。
- V0.8.0 不兼容新服务端同步流程；旧客户端商品同步已退役，不保留旧执行引擎。客户端暂不构建；首次全量初始化必须由负责人显式点击触发。不得因后台任务能力而自动启动全量同步。

### 并行只读排查 · WH-03 / WH-06 残余异常

- 本次容量 Hotfix 已通过限定范围生产验收；容量恢复不再阻塞财务联合验收。
- HTTP 400/503/499 保留独立归因：此前最终一致性复核累计 400=1,195、503=291、499=113；明确应用层 capacity 拒绝为 0。FIN-02A V3 部署窗口专用五字段日志：部署前 30 分钟 400=213、503=22、200=3、499=1；部署后 T+0—T+30 为 400=164、503=25、200=1、499=2。400 数量下降、503 小幅上升，但样本不足且未按 upstream_status 分组，不能推断根因或部署回归。
- 代码只读审计（生产候选 729072e3 与 main 的 receiver.go、ack_trace.go Blob 完全一致）：HTTP 400 可能来自 Nginx 请求拒绝，或 Go parse 对 JSON / application_id / user_id / topic / resource / received 的严格校验；Go 当前只返回通用 400，不记录拒绝类别。HTTP 503 可能来自 Nginx limit_req_status 503、Go 8 槽并发上限、禁用主题、请求体 deadline，或 Postgres 连接/准入锁/事务/授权可用性/容量错误；现有 notification admission outcome 日志只覆盖进入 PostgresInbox 的错误及慢请求，不覆盖 Nginx 限流、槽位耗尽、禁用主题和解析超时。五字段日志必须先按 HTTP status + upstream_status 拆分；upstream 空值与 upstream 503 不能混为一谈。
- 生产 DB 补充只读证据（约 2026-12-03 10:08 北京时间）：截至 2026-12-03 10:53:33 北京时间，自 FIN-02A 部署后有 3 条 marketplace_orders + 10 条 marketplace_shipments 自然收据，13/13 均对应订单行在收据后更新；其中09:40:03北京物流通知已确认HTTP200 + admission committed；收件箱741/20000（3.705%），活动任务/死信/冷却均0。过去 24h 另有 7 条 marketplace_claims webhook 收据，最近一条在部署前 09:15；12-02 进程环境审计确认 claims 已启用，12-03 部署保持该配置，部署后暂无新的 claims 自然样本。DB 收据证明持久化/资源更新，不替代 HTTP ACK 日志关联。
- Supabase unified logs 只读复核：24h 查询有 PostgreSQL 607 条 LOG/00000、1 条 LOG/08006 connection reset（12-03 03:23 北京时间，实际在 09:19 部署前约5小时56分）；部署后 01:19:15—03:09:30 UTC 新查 44 条 PostgreSQL 日志全部 LOG/00000、无 ERROR/FATAL/PANIC。Supavisor 唯一 level=error 为部署前约6.5秒的 state=busy；部署后至03:09:30 UTC 无 error 级记录。约11:09北京时间 PG max_connections=60、会话10、active1、idle8、idle-in-transaction0、lock waiters0；当前快照未显示连接耗尽/锁等待，但不能还原历史 pgxpool Acquire 峰值。
- Supabase 日志来源不含 UNA Seller API / Nginx 主机日志；故 HTTP 状态与 upstream_status、Nginx error log、Go early-return / ack_trace 的最终归因仍需生产主机只读日志。首轮完整证据：[WH-03/WH-06 400/503 只读取证报告](../architecture/WH-03-WH-06-WEBHOOK-400-503-TRIAGE-20261203.md)。
- 主题配置已由 2026-12-02 生产进程只读审计确认：MELI_WEBHOOK_ENABLED=1，MELI_WEBHOOK_TOPICS=marketplace_orders,marketplace_shipments,marketplace_claims，MELI_COMPENSATION_ENABLED=1，MELI_MISSED_FEEDS_REPLAY_ENABLED=0；questions/messages/items 不在启用清单。FIN-02A V3 部署回执确认仅 Collector 开关变化，其余配置不变。
- PR #157 已于 2026-12-03 获负责人批准并 Squash Merge `949ea1b8f117958080dc9636254fff81612b6c8b`。最终同步 main 的 HEAD `a40b961015d4d65dd9f87e2a843002351c33e39e`，CI [47044035347](https://github.com/Fan6512/una-seller/actions/runs/47044035347) Go/PG17 全过，合并前直接复用已通过的同一 HEAD 验证，未手工重复运行测试。仅 receiver 固定脱敏拒绝原因日志，不改 HTTP 状态、校验、限流、并发、事务或 ACK，无新增迁移。独立候选 `e3f2c038a52dfaf51b723a34b8f4631fe9754c7d` 基于生产 `729072e3`，仅两个文件 Blob 与已合并 #157 完全一致，无迁移差异。精简 Linux 构建 [47045622879](https://github.com/Fan6512/una-seller/actions/runs/47045622879) SUCCESS，Go 1.26.11/Linux amd64，vcs.modified=false；Artifact `15690258567`，构建日志二进制 SHA256 `20226458886848e7be8c8fa4b7fe96f84ec84db23286f5a3cee1e31b98dc6a49`。未重复全量测试或 Windows 构建；待独立部署审批，下载产物哈希须复核；Collector、topic、Nginx、回放保持原配置。
- 12-03 主机两轮只读取证（现场报告）：24h 400=22815（Go 22798、边缘17），503=3199（Go 3178、Nginx 限流21，与 error log 秒级吻合）；具体 Go reason-code 仍待 #157 部署观察。23 次历史 receipt_sql capacity 全部发生在 12-02 11:56—12:51，早于当日容量 Hotfix，第二轮快照全局 inbox 749/20000、jobs=0。生产启用 orders/shipments/claims 三主题，官方订阅差异仍待只读核实。
- **官方应用权限增量只读复核（2026-12-03 17:15 北京时间，DevCenter 修改后）**：沿用生产进程内既有 Access Token（未刷新、未重新授权、未改订阅、未改配置、未部署；MainPID 835166 前后一致）。`GET /applications/6889275269791642` **仍为 HTTP 403**，脱敏错误码 `caller_not_user`，未重试。该错误表示调用者不是应用所有者（token 属卖家账号），与 DevCenter 权限勾选无关，故新增权限不会改变此端点的结果。
- **三层必须分开记录**：
  - *DevCenter 页面配置*：负责人可视勾选项（权限类别、一级主题复选框、callback、PKCE）。最近一次页面观测为 2026-12-03 17:01 北京时间，显示 16 个一级主题；本轮未重新读取页面，且修改时点未知，故不能据此断言"修改后仍为 16 项"。
  - *现有卖家授权 scopes*：`GET /users/{用户}/applications` 对三家已绑定店铺 2935040175、3272120221、3692430462 均返回 HTTP 200，各 20 项且三店完全一致；对照 12-03 16:57 基线**新增 0 项、删除 0 项**，即既有授权未取得新增权限，需重新授权才会生效（本轮未执行）。
  - *API 实际访问能力*：应用级 `/applications/{id}` 403，应用自身 scopes、`notifications_topics`、`active/blocked/disabled`、`callback_url` 机器不可读；卖家级 `/users/{id}/applications` 可读。二者不可互相替代。
- 官方主题数量仍 NOT_VERIFIED：现有 token 无法读取应用级主题，需应用所有者身份的独立凭据，或由负责人人工在 DevCenter 页面核对；不得据页面快照推断 API 字段。
- 下一步只读定位：在生产主机按部署前、部署后及最近 24 小时分别统计 (status, upstream_status)、每分钟/每 5 分钟峰值；对照 journalctl 中脱敏 notification admission outcome 阶段分类，并检查 Nginx error log 的 limiting requests / upstream 相关原因。核实有效 Nginx limit_req 区域/速率/突发、实际主题配置、Go 进程与连接池状态。不得读取/输出 token、OAuth 凭据、原始 Webhook body、IP、买家信息或完整带敏感头的 nginx -T。
- 处理原则：先分类，再决定修复。未知 topic、未启用主题、身份/资源校验失败不得改为 HTTP 200；不得直接提高限流阈值或 ACK 预算掩盖问题。若证据不足，先增加固定枚举的脱敏 reason-code 日志（不记录 payload/ID），经独立复审、隔离 PG17 与 CI 后再部署。
- 14:34:20 曾出现 1 次 order discovery sweep unavailable，原因 NOT_VERIFIABLE；后续 20 个范围均有完成记录、无 active window 和 pending IDs，但单次失败根因仍待查。
- 该排查采用只读日志/聚合；不发送合成通知、不主动调用官方 API、不启用 missed-feed replay。

### 图片专项（#149 启动门禁已解除，进入后续排期）

- PR #149（PUB-06A 一次性只读 CBT 扫描探针）已于 2026-12-01 完成并合并，图片专项的等待门禁已解除。DESK-03A 可进入后续排期；这不替代 Windows GUI 验收、PUB-06A 生产启用、客户端发布及官方写入的独立门禁。
- **图片专项首项：DESK-03A → DESK-03 公共显示能力。** 先解决已刊登商品图片模糊、采集箱清晰问题；测实际图片 URL、响应尺寸、naturalWidth/naturalHeight 与 Windows DPI，独立客户端修复，不等待 COS、不要求全量重同步或 Go 图片代理。真实 Windows GUI 验收另记，V0.9.0 发布暂停不变。
- **图片专项后续：DESK-03 磁盘缓存 → IMG-01A/B/C/D → IMG-01E → IMG-005/IMG-02/IMG-004。** 资产基础内部按 A→B→C→D 顺序推进；本地缓存与云持久化解耦。IMG-01 官方上传及 Picture ID 仍随 CBT-02 恢复，真实上传另行授权。

### 后续顺序

1. **WH-04 / OPS-02：** 继续真实售前/售后消息与运营待办验收；没有样本时保持 null，不伪造为 0，不调用会自动标记已读的端点。
2. **WH-05：** #151 已合并；生产 0027 schema、真实样本与主题启用仍单独核验/授权，不执行官方纠纷动作。
3. **WH-06 遗漏事件回放：** 保持关闭；先完成回放范围、幂等、限流、审计和回滚评审，另行审批后才可执行。
4. **PUB-04：** PUB-06A 生产初始化验收后，核对 Product↔Listing 关联，再推进指定刊登二次编辑；账户级同步产品库开关默认关闭，真实官方写入另行授权。
5. **PUB-06B / PUB-06：** 在 PUB-06A 稳定后推进商品增量刷新及刊登生命周期事件驱动；只处理变化商品，不高频轮询全店，不自动启动全量扫描。
6. **TR-02F：** 等待官方 dump 有实际变化后重新执行只读 plan；非空增量的 build、审核、dry-run、apply、rollback 分别过门禁；timer 保持关闭。
7. **CBT-02：** 等待负责人准备真实可销售商品并明确恢复；之后才联合 CBT-03、IMG-01、PUB-03 做单店单站点真实刊登。
8. **DESK-01：** V0.9.0 客户端发布继续暂缓；不得自行创建 Tag、签名构建或发布 OTA。
## 3. 功能状态总表

### 3.1 已合并、待生产验收（1）

| ID | 功能范围 | 当前状态与下一步 | 关联 |
|---|---|---|---|
| PUB-06A | 一次点击启动全店全站点初始化；父子任务、断点续传与 Ding 进度 | #141/#149/#150 已合并；ZYC 真实只读扫描 5/5 范围、285 ID、13 页、0 重复；1025 ID 发现测试通过；#152 已合并并补齐父任务→多站点 Worker→详情入库→列表读回的 PG17 集成测试（含空站点）。未部署、未迁移、Worker 未启用；正式生产入库和中断恢复待真实验收。 | [Issue #140](https://github.com/Fan6512/una-seller/issues/140) · [PR #152](https://github.com/Fan6512/una-seller/pull/152) |

### 3.2 待实测 / 待联调 / 自然样本观察（35）

| ID | 功能范围 | 当前状态与下一步 | 关联 |
|---|---|---|---|
| FIN-02B | 订单级利润：Seller Center USD 净额 × 订单日固定汇率 − 采购成本 − 打包成本 | 后端已于 2026-11-29 部署，0026 已应用，`order-profit` 路由已存在。生产当前 132 单、132/132 有订单日汇率；92 笔 Billing 估算、FIN-02A/FIN-02B 净额确认各 0；采购成本与打包成本各 1 笔。指定订单 `2000019697477114` 的 USD 7.90 Seller Center 总净收益、采购 ¥16.80、打包 ¥2.00、汇率 6.6 已由用户多次提供，且已明确授权分别确认 FIN-02A/FIN-02B；条件利润 ¥33.34。生产确认仍为空，因先前执行环境无真实用户会话，两项正式 API 写入均 NOT_RUN，不能据此声称写入成功。**V0.8.0 `OrderProfitCard.tsx` 只有 `ExpectedProfitPanel`，没有 `OrderActualProfitPanel`；main 0.9.0 源码已有实际利润面板，但尚未签名/发布。**客户端升级解决完整面板缺失；用户无需重给订单金额/截图，当前后续门槛是有效会话与客户端发布审批。 | [PR #134](https://github.com/Fan6512/una-seller/pull/134) · [部署回执](../architecture/FIN-02B-PRODUCTION-DEPLOY-20261129.md) · [V0.8.0](https://github.com/Fan6512/una-seller/releases/tag/desktop-test-v0.8.0) |
| TR-02F | Managed CBT 词典受保护增量维护 | 已部署并完成首次只读 plan；官方 dump 11,668 条 unchanged，no_op=true，预计翻译 0。等待官方 dump 变化；非空增量与 rollback 未验收，旧 updater 不得放开，timer 关闭。 | [PR #133](https://github.com/Fan6512/una-seller/pull/133) · [Issue #132](https://github.com/Fan6512/una-seller/issues/132) |
| PUB-07 | 已刊登商品家族视图、规格展开、图片墙与右侧详情 | V0.8.0 测试版已交付；Windows GUI 仍待核对 3/5/10 规格、展开/收起、窗口重排、详情切换、店铺/站点隔离及未保存编辑保护。 | [PR #114](https://github.com/Fan6512/una-seller/pull/114) |
| TR-03 | 火山引擎通用机器翻译 | 已接入并随现有版本部署；真实接口曾返回账号状态未同步错误。先解决服务账号状态，再验证配置、保存、错误提示和真实调用；不重复无效请求。 | [PR #120](https://github.com/Fan6512/una-seller/pull/120) |
| PUB-05A | 单店单站点 UP 多变体 Family 刊登核心 | 代码已合并，0021/0022 已部署；真实图片上传与官方创建未执行。等待 CBT-02 恢复，不得提前真实刊登。 | [PR #115](https://github.com/Fan6512/una-seller/pull/115) |
| OPS-05 | 运营中心每日销售额与利润总览 | 后端销售额和利润接线已部署。2026-12-02 17:23 北京时间生产只读复核仍有当日新建订单 3 笔且均为 paid；尚未取得带 Bearer 的 `operations-summary` HTTP 响应或客户端首页截图读回，金额、店铺/站点范围、销售纳入数及利润覆盖仍 NOT_RUN。继续与 FIN-02A/FIN-02B 联合验收；未知利润不得按 0 展示，无订单日显示“—”，趋势图后置。 | [PR #116](https://github.com/Fan6512/una-seller/pull/116) · [PR #118](https://github.com/Fan6512/una-seller/pull/118) |
| FIN-02A | 预计净回款、采购/打包成本、订单日固定汇率 | V3 独立候选 729072e3 已部署，0030 清除 115 笔旧状态/96 笔旧估算；137 单、采购 1、打包 1、固定汇率 49 条保留，人工/实际确认仍各 0。T+30 核心检查通过、Webhook 保留 WARN；Collector 已于 2026-12-03 17:29:38 北京时间启用；首轮 10 笔 V3 attempt、9 笔 estimate、1 笔 review，SQL 复算 9/9 一致，旧算法 0。首轮限定范围 PASS；全量自然重建、指定订单及联合利润验收待完成，Collector 保持开启，客户端由负责人自行人工验证。[部署回执](../architecture/FIN-02A-V3-PRODUCTION-DEPLOY-20261203.md)。PR [#154](https://github.com/Fan6512/una-seller/pull/154) 已 Squash Merge `49585b18`，Go/PG17 CI PASS。生产只读 Pack/Shipment 诊断限定范围 PASS；132 单、129 个 Pack/Shipment 组，多订单 Pack/Shipment 各 2 组，跨 Pack Shipment 0，缺失 ID 0；完整群组费用归属仍 BLOCKED。**指定订单 `2000019697477114` 的净额证据已由用户多次提供，不是待补资料：Seller Center「收款详情→总计」USD 7.90，明细商品 +11.28、买家重量运费 +7.72、卖家物流费 −11.10（物流净成本 −3.38）；Pack `2000016187328071`，北京订单日 2026-11-22；1688 采购单 `5127617306351014126`，采购 ¥16.80、打包 ¥2.00、固定汇率 6.6。用户已明确授权 FIN-02A 与 FIN-02B 分别按 USD 7.90 确认。条件利润为 ¥33.34。两项生产 API 写入仍 NOT_RUN，唯一已记录阻塞是执行环境没有可用的真实用户会话；不是金额、截图或授权缺失。不得再要求用户重复提供截图/金额；不得用管理员 SQL 绕过正式 API。共享费用证据不足的其他订单仍不分摊。 | [诊断报告](../audit/2026-12-02-CBT-PACK-SHIPMENT-ALLOCATION-DIAGNOSTIC.md) · [预计利润专项](../architecture/FIN-02A-EXPECTED-PROFIT.md) · [PR #154](https://github.com/Fan6512/una-seller/pull/154) |
| WH-06 | Webhook 真实联调、ACK、去重、漏单与故障恢复 | #117 ACK 修复、#153 回执保留期 Hotfix、#157 脱敏 reason-code 日志均已合并并部署。**400/503 根因已实测定因**：T+0—T+120 窗口 400=891 全为 `unsupported_topic`（`other` 684、`marketplace_item_competition` 193、`items` 14），503=78 全为 `topic_disabled`（全部 `marketplace_items`）；`slot_exhausted`、`invalid_json`、`invalid_resource_path`、`invalid_resource_id` 均为 0，capacity 拒绝 0。自然 Webhook 提交 4 次（物流 15:18:25、订单 15:21:29 落库，另 2 次为重投去重），补偿按 30/60 分钟节律无死信。未解：`other` 桶主题名受脱敏白名单限制不可见；missed-feed replay 保持关闭。 | [PR #117](https://github.com/Fan6512/una-seller/pull/117) · [PR #153](https://github.com/Fan6512/una-seller/pull/153) · [PR #157](https://github.com/Fan6512/una-seller/pull/157) · [部署回执](../architecture/WH-157-WEBHOOK-REASON-DIAGNOSTICS-DEPLOY-20261203.md) · [ACK 验收](../architecture/WH-06-ACK-LATENCY.md) |
| OPS-02 | 运营通知中心、待办统计与最新动态 | #138 已部署；两账号各五个授权站点范围。当前无观测时 pending=null，不伪造为 0。待带有效会话 API、真实问答/消息/索赔样本和 Windows GUI；WH-05 责任映射仍需修订。 | [PR #105](https://github.com/Fan6512/una-seller/pull/105) · [PR #138](https://github.com/Fan6512/una-seller/pull/138) |
| DESK-05 | 桌面统一状态动效与交互反馈 | 已随 V0.7.0 签名测试版交付；最后一轮专项复验按负责人决定豁免，日常使用发现实际问题再定点修复。 | [PR #114](https://github.com/Fan6512/una-seller/pull/114) |
| DESK-06 | Ding 全局操作反馈、Batch & Counter、Task 生命周期 | 已随 V0.7.0 签名测试版交付；PUB-06A 复用现有 task 能力，不另建通知组件。日常观察，有实际缺陷再定点修复。 | [PR #114](https://github.com/Fan6512/una-seller/pull/114) |
| DESK-07 | 桌面主导航与运营中心入口 | 已随 V0.7.0 签名测试版交付；日常观察，有实际缺陷再定点修复。 | [PR #114](https://github.com/Fan6512/una-seller/pull/114) |
| COL-02 | 高清图片、去重、视频过滤、部分成功原因与复杂变体完整性 | 单商品采集闭环已完成；复杂商品仍需真实样本核对高清图、重复图、变体归属和部分失败提示。 | [Issue #6](https://github.com/Fan6512/una-seller/issues/6) |
| WB-01 | 采集箱整理工作稿编辑、保存、并发冲突与重启恢复 | 旧版核心流程已有 PASS；新版编辑界面需重新核对保存、重启读回和并发冲突，不重复旧版已通过项。 | [Issue #75](https://github.com/Fan6512/una-seller/issues/75) · [PR #76](https://github.com/Fan6512/una-seller/pull/76) |
| WB-02 | 独立工作台产品库、勾选转库、来源追溯与再次编辑 | 产品库是用户制作并维护的主数据，包含已刊登和未刊登产品；不从 Mercado Libre 自动同步，也不因平台下架/删除/不可见而自动覆盖或删除。旧版转库、编辑、重启读回已有 PASS；新版界面需核对真实商品转库、再次编辑和重启读回。Product 与多个店铺/站点 Listing 的关联规则随 PUB-04 核对。 | [Issue #75](https://github.com/Fan6512/una-seller/issues/75) · [PR #76](https://github.com/Fan6512/una-seller/pull/76) |
| WB-03 | 多语言编辑、图片墙、变体 SKU/成本/收益、副图复用 | 待真实多规格商品核对主副图、变体图片复用、独立 SKU、成本和目标收益；不允许中文 SKU/颜色值提交。 | [PR #76](https://github.com/Fan6512/una-seller/pull/76) |
| CAT-01 | 官方 CBT 类目预测、必填属性、枚举与单位 | 待用真实商品核对至少两种官方类目、枚举/单位和切换类目后的历史字段保留；真实写入属于 CBT-02。 | [PR #68](https://github.com/Fan6512/una-seller/pull/68) |
| ACC-01 | 账号设置、修改密码、必要再验证与账户级商品编辑偏好 | #78 已合并；真实 Supabase 改密、再认证和 Windows GUI 尚无 PASS。新增账户级选项「编辑刊登时同步修改产品库」（默认关闭）随 PUB-04 实施并持久化；开启后仅同步本次成功修改的对应站点/语言字段。 | [PR #78](https://github.com/Fan6512/una-seller/pull/78) |
| CRED-01 | 用户自有 AI/翻译 Key 绑定、替换、删除与显式测试 | #77/#78 已合并，0011 已部署；待验证用户 Key 的服务端保存、隔离、替换/删除和小样本调用。 | [PR #77](https://github.com/Fan6512/una-seller/pull/77) · [PR #78](https://github.com/Fan6512/una-seller/pull/78) |
| TR-01 | 商品标题、类目、属性和枚举中文阅读翻译 | 默认 Provider 已切百度；待登录实机核对 EN/ES/PT 中文阅读、缓存、失败提示和人工文案不被覆盖。 | [PR #120](https://github.com/Fan6512/una-seller/pull/120) |
| TR-02 | CBT 中文离线词典、人工覆盖与受保护更新总项 | TR-02E 已发布，TR-02F 已部署只读 plan；active 保持 b3b9f46d…，普通 updater 必须在联网前拒绝，不得覆盖正式译文。后续仅在官方 dump 变化时 plan。 | [TR-02E 验收](../architecture/TR-02E-FINAL-PRODUCTION-ACCEPTANCE-20261128.md) · [TR-02F 设计](../architecture/TR-02-INCREMENTAL-MAINTENANCE-DESIGN-20261128.md) |
| TR-02A | 公共词典机器翻译额度保护 | 90 万字符硬上限已设置，API/CLI 共用计数；本地 192,758 与控制台 191,828 差 930，保留较高值。最终运行核对待办；火山额度尚未建设。 | [PR #125](https://github.com/Fan6512/una-seller/pull/125) |
| AI-01 | 根据商品事实生成 EN/MX/BR 三语 SEO 标题 | 代码已合并；待真实商品调用、人工采纳及字符数/真实性核对。MX/BR 标题优先不超过 60 字符，不编造属性。 | [PR #71](https://github.com/Fan6512/una-seller/pull/71) |
| AI-02 | 英文卖点与详情独立采纳、按母版翻译 ES/PT、译文过期提醒 | 代码已合并；待真实描述生成/翻译、数字单位核对、手动修改后的过期提示及重启读回。 | [PR #71](https://github.com/Fan6512/una-seller/pull/71) |
| PUB-01 | 已刊登商品读取、站点/SKU 展示与本地刊登快照 | 两账号读取已有核心实测；仍需验证全量覆盖、详情/描述/规格完整性和性能。PUB-06A 负责后台全量初始化。平台变化只更新 Listing，不自动导入、覆盖或删除工作台产品库；本地刊登记录也不因平台不可见而自动删除。 | [Issue #26](https://github.com/Fan6512/una-seller/issues/26) · [PR #27](https://github.com/Fan6512/una-seller/pull/27) |
| PUB-02 | 已刊登商品同步偶发 504 与首屏慢请求 | 不预先重构；只有真实复现时，采集同一请求的 Go、代理、客户端分段证据后定点修复。 | [Issue #38](https://github.com/Fan6512/una-seller/issues/38) · [Issue #41](https://github.com/Fan6512/una-seller/issues/41) |
| ORD-01 | 订单只读同步、列表详情、跨店铺/站点搜索 | 双账号订单读取和隔离已通过；新版金额、编号、图片、筛选及新增订单详情仍需 Windows GUI 核对。 | [PR #90](https://github.com/Fan6512/una-seller/pull/90) |
| ORD-02 | 1688 采购订单号、CNY 成本、国内运单手工关联 | 当前是人工关联，不是自动读取 1688；待核对订单保存、跨店隔离和真实成本读回。 | [PR #46](https://github.com/Fan6512/una-seller/pull/46) · [PR #54](https://github.com/Fan6512/una-seller/pull/54) |
| ORD-03 | 官方订单状态、七态履约筛选与发货 SLA | #137 已部署；生产七态统计与两笔待发货订单 SLA 落库通过。仍待真实 404/非法响应退避样本、异常隔离和带会话筛选 HTTP/GUI 验收。 | [PR #137](https://github.com/Fan6512/una-seller/pull/137) |
| ORD-04 | 官方 Shipment 发货/运输/签收、运单与时间轴 | 后端与生产物流缓存已有 PASS；新版官方查询入口、签收时间、北京时间和单笔刷新仍需 Windows GUI 复验。 | [PR #66](https://github.com/Fan6512/una-seller/pull/66) · [PR #95](https://github.com/Fan6512/una-seller/pull/95) |
| FIN-01 | 官方 CBT 账单只读、费用/冲正明细与快照 | 持久化、单笔缓存及重启读回 PASS；剩余账单字段、退款/共享货件费用对账和真实 429 来源验证。 | [PR #49](https://github.com/Fan6512/una-seller/pull/49) · [PR #97](https://github.com/Fan6512/una-seller/pull/97) |
| WH-03 | 订单与物流 Webhook 处理器 | #153 容量 Hotfix 与 #157 日志补丁已部署；本次 T+120 窗口自然样本为物流 1 条、订单 1 条新回执（均 HTTP 200 且 admission committed），另 2 次为重投去重。既有订单/物流 30/60 分钟补偿 432/91 条有处理证据、无死信。订单与物流主题的 400/503 均为 0，说明已启用主题的处理器路径未产生拒绝；共享限流真实 429、其他主题及全部异常场景未因此自动验收。ACK/去重及遗漏回放归 WH-06。 | [PR #100](https://github.com/Fan6512/una-seller/pull/100) · [PR #153](https://github.com/Fan6512/una-seller/pull/153) · [PR #157](https://github.com/Fan6512/una-seller/pull/157) |
| WH-04 | 售前问答与售后消息只读后端 | 后端已部署，主题未启用；四个站点 questions/search 返回 200、total=0，暂无消息样本。继续寻找不产生已读副作用的读取路径；不得调用会自动标记已读的端点。 | [PR #101](https://github.com/Fan6512/una-seller/pull/101) · [专项验收](../architecture/WH-04-05-OPS-02-LIVE-ACCEPTANCE.md) |
| WH-05 | 投诉纠纷及商品状态通知只读后端 | #139 责任与期限映射已合并；#151 已 Squash Merge（`3f27befc`）：mandatory 必须为明确 JSON boolean，缺失/null/非法值保持证据 incomplete；畸形 due_date 不覆盖已确认义务；仅当 action 标志和 mandatory 日期均完整时才可将期限不匹配判为 conflict。WH-05 契约文档已同步。生产 0027 schema、真实样本及主题启用仍待单独核验/授权；不执行官方动作。 | [PR #139](https://github.com/Fan6512/una-seller/pull/139) · [PR #151](https://github.com/Fan6512/una-seller/pull/151) · [完整审计](../architecture/WH-05-CLAIM-FIELD-AUDIT-20261130.md) |
| DESK-02 | macOS arm64/x64 原生登录、业务 UI 与 OTA 验收 | 待真实 macOS 设备和获批构建；Windows 结果不能代替 macOS PASS。 | [跨平台规范](../architecture/CROSS_PLATFORM.md) |

### 3.3 已完成（限定范围，9）

| ID | 已完成范围 | 保留边界 |
|---|---|---|
| BASE-01 | Go + PostgreSQL 基础采集 API、去重、入库读回及按范围 CI | 不代表所有业务模块完成 |
| AUTH-01 | Windows 登录/退出、重开恢复、双账号切换及核心数据隔离 | API 主动越权、长期 Token 续签、公开注册策略专项验证仍待安全核对 |
| AUTH-02 | 生产只读盘点：4 条 connected/verified CBT 店铺连接，分属 2 个内部 owner，每条 5 个站点映射；本轮三店卖家授权 scopes 核验通过 | 第四条连接未纳入本轮官方授权核验；新店铺重授权、Token 自动续签未专项验收 |
| COL-01 | Amazon 单商品点击采集 → Go 入库 → Windows 采集箱读回 | 复杂变体与图片质量由 COL-02 跟踪 |
| CBT-01 | C0 官方发布模型、真实只读探针和五站点授权模式识别 | 不包含图片上传、商品创建或官方写权限 |
| OPS-01 | Webhook 统一入口、持久队列、Worker 基础设施及 0014–0020 | 基础设施范围完成；#153 将 compensation 回执保留期调整为 2 小时、其他 source 默认 7 天，已部署并完成容量恢复验收。主题启用、ACK、自然样本及遗漏回放仍由 WH-03/WH-06 按范围跟踪 |
| OPS-03 | D2 订单/物流 30/60 分钟自动补偿生产启用与五站点节律复核 | 本次 Hotfix 观察中订单/物流补偿 398/88 条均匹配既有 30/60 分钟周期桶，并有后续关联资源更新；最终无活跃/死信任务。仅验证本次观测范围，不代表所有漏单、429 或其他主题场景均已覆盖；后续异常观察归 WH-06 |
| TR-02B | 百度通用翻译接入、缓存/批处理、额度保护及五批受限试译 | 不代表所有语种、所有文本质量和全量词典已通过 |
| TR-02E | CBT 词典完整路径构建、独立质量复验和受保护正式发布 | 10,928/10,954 中文译名；26 条英文延期；增量维护归 TR-02F |

### 3.4 阶段已结项（2；不代表质量门禁通过）

| ID | 阶段结果 | 后续承接 |
|---|---|---|
| TR-02C | 200 条语境/术语样本准确率 89.0%，低于 95% 门槛；未执行全量 | 质量校正转由 TR-02D / TR-02E 承接 |
| TR-02D | 两轮受限试译完成；独立 200 条样本 190/200（95.0%），仍有 10 条叶子级语义错误；候选 400 条未直接发布 | 最终纠错、全量构建和正式发布由 TR-02E 承接 |

### 3.5 待开发（22）

| ID | 功能范围 | 前置与下一步 |
|---|---|---|
| DESK-04 | 冷启动重新登录与缓存隔离 | 已后置；保留设置/图片缓存，ERP 会话不跨冷启动持久化；待排期 |
| DESK-03A | 已刊登商品高清显示修复 | 图片专项 P0，待 #149 完成后启动；承接 [Issue #83](https://github.com/Fan6512/una-seller/issues/83)；实测官方 CDN 图片真实尺寸，修复封面无条件优先 secure_thumbnail；卡片/SKU 优先适合尺寸的高清候选（如已验证的 -O），详情优先较高清版本，点击大图取最高可用版本（如已验证的 -F），失败回退官方原始 URL；不得盲改任意域名或假定所有图片都有高清版本。验收卡片、展开、详情、大图和 Windows 100%/125%/150%/200% 缩放；不改数据库、不全量同步、不等待对象存储。 |
| DESK-03 | 统一商品图片组件、高清预览、懒加载与本地磁盘缓存 | [Issue #83](https://github.com/Fan6512/una-seller/issues/83) 已立项；DESK-03A 先修清晰度，随后统一采集箱、产品箱、已刊登及订单图片组件，按显示尺寸/DPI 选择图片，列表建议 240–500px、详情 500–800px、点击大图/编辑取最高可用分辨率；小缩略图限小图场景。有限并发/预加载、失败回退；Tauri 按账号隔离 2GB LRU 磁盘缓存（建议默认），资产 ID+版本+尺寸或规范来源标识为稳定键，不以短期签名 URL 为键；支持清理、账号切换隔离和源变化失效。缓存非持久化素材库，不新增 Go 看图代理。 |
| ORD-05 | 1688 授权、采购订单自动同步和厂家国内物流 | 先核实合法可靠授权及官方接口；P2 后置 |
| ORD-06 | 货代仓库签收/转运与官方物流的双物流关联 | 依赖可用货代/国内物流数据源 |
| CS-01 | 售前问答客户端 | 依赖 WH-04 真实问答数据；回复属于官方写入，需单独批准 |
| CS-02 | 售后消息客户端 | 依赖 WH-04 真实消息读取路径；发送消息需单独批准 |
| CS-03 | 投诉纠纷管理客户端 | 依赖 WH-05 责任/期限字段收口；官方动作需单独批准 |
| PUB-06B | 商品增量同步：只刷新发生变化的商品，不扫描整个店铺 | 依赖 PUB-06A 的服务端任务与商品处理流程。以经核实可用的官方商品 Webhook 为主，事件只提交商品 ID 到持久化去重队列；复用统一详情 GET、身份/站点/物流校验、部分响应合并、upsert、限流退避与 Ding。再评估官方漏通知补偿能力及低频、有限范围的补偿；手动触发只查询选中商品。禁止对数千商品做高频逐条轮询，禁止因增量事件触发全店扫描。现有 `marketplace_items` Webhook 目前只维护状态投影，需评估接入完整商品详情刷新。 |
| PUB-04 | 已刊登商品二次编辑与官方更新 | 已明确为必需能力；先核对 Product↔Listing 关联及各刊登状态/字段限制，再实现指定刊登的编辑、差异预览、官方 PUT、结果回读。账户级同步产品库开关由 ACC-01 提供，默认关闭；开启后仅在平台更新成功后同步本次修改字段至关联产品的对应站点/语言字段，不联动修改其他刊登。平台写入失败不改产品库；产品库同步失败需显示部分成功并可重试。真实官方写入另行授权。 |
| PUB-06 | 平台刊登生命周期与状态管理 | 依赖 PUB-06B、PUB-01；按官方原始状态/子状态/标签识别正常、暂停、审核中、待修改、已关闭、平台移除及待核实。Webhook 为主，选中商品手动刷新，漏通知/长期未核实记录有限补偿；不高频轮询全店。扫描缺失或单次 404 先待核实；平台状态变化只标记 Listing，不删除本地刊登记录或工作台产品库。 |
| IMG-01A | Go 图片资产模型、不可变版本、用户隔离与引用管理 | 待开发；现有 Go 模块化单体 + PostgreSQL，拟建 media_assets/media_refs，记录用户、SHA-256、存储配置标识/对象键、原图和缩略图元数据、来源及版本关系、实体/图片角色/排序引用；同一用户内去重，不跨租户，不覆盖原图。具体 DDL/API 另走 PR。 |
| IMG-01B | S3 适配器及 COS 私有桶预签名直传直读 | 依赖 IMG-01A；优先同地域腾讯云 COS，aws-sdk-go-v2，Go 鉴权签发短期且限定对象/操作的链接，浏览器插件/Tauri 直接传输，服务器不代理日常看图；服务端刊登时内网读取。预留 R2/OSS/MinIO/S3 适配，兼容性逐家验证；不预建 Workers 或 CF 优选。 |
| IMG-01C | 用户内 SHA-256 秒传、上传确认与本地缩略图 | 依赖 A/B；客户端本地哈希及约 240px WebP 缩略图，服务端按用户查已验证资产；未命中上传临时对象，验证实际字节哈希、大小、格式、尺寸后确认不可变正式对象；防重放覆盖、并发重复及未验证素材进入正式库。保留原图，预览按需生成；刊登格式按官方要求。 |
| IMG-01D | 采集箱/产品箱异步图片持久化 | 依赖 A/B/C；采集插件优先获取来源高清图片并直传，不依赖 Tauri 在线；失败保留 URL/待补传状态，可重试，单图失败不阻塞采集。产品库必要原图和确认编辑成品持久化；已刊登/订单默认用官方 CDN + 本地缓存，按需导入编辑素材；PUB-06A/B 同步只保存官方图片元数据，不全量下载或自动导入产品库。 |
| IMG-01E | 无引用资产与异常上传清理 | 依赖 A–D；以实际引用关系为删除依据，建议无引用保留 30 天后清理，事务/并发保护及失败重试；区分临时未确认对象与正式资产，防误删被其他商品/SKU/版本引用的文件。首版不做复杂回收站 UI/配额系统，删除及生产清理启用须另行批准。 |
| IMG-02 | 商品背景处理、抠图、白底/透明背景合成 | 本地开源模型优先，第三方 API 可选；先验证 Windows ONNX 模型的边缘质量、速度和内存 |
| AI-CORE | 统一 AI 能力与模型/服务商插件基础设施 | 本地优先，云端可选；业务能力插件与模型/服务商插件分离；可能产生费用的调用或自动切换需明确授权 |
| MOD-01 | 模块 ID、数据归属、内部接口和内置插件边界 | 轻量、随主程序构建；不做第三方动态插件市场、微服务或大规模重构 |
| IMG-004 | Mercado Libre 官方主图诊断 | 使用官方 POST /moderations/pictures/diagnostic；检测尺寸、文字/Logo、水印；不包含白底检测 |
| IMG-005 | 工作台主图/副图右键图片编辑器 | 单画布编辑；取消/关闭不保存；保存新版本并保留原图；背景处理复用 IMG-02 |
| DOC-01 | 早期文档与当前产品状态对齐 | 根 README 已在 PR #143 重整；本轮同步文档索引，剩余早期架构/M0 文档需逐份标注历史或现行，不大规模改写技术合同 |

### 3.6 暂缓 / 依赖阻塞（7）

| ID | 功能范围 | 暂缓原因与恢复条件 |
|---|---|---|
| DESK-01 | 桌面版本交付、正式版/可选测试版 OTA | V0.8.0 测试版已发布；V0.9.0 版本同步已合并，但负责人明确暂缓签名构建、Tag、Release/OTA；恢复需另行批准 |
| CBT-02 | C1 首次真实刊登：标准 UP + Net Proceeds + Remote | 当前无真实可销售商品；待负责人准备商品并明确恢复，真实图片上传和官方创建分别授权 |
| CBT-03 | 站点售价/币种、库存、销售条件和店铺模板 | 最小单站点能力已在 PUB-05A 实现；剩余站点模板和映射随 CBT-02 恢复 |
| IMG-01 | 合法素材向 Mercado Libre 官方上传及 Picture ID 管理 | 随 CBT-02 暂缓；独立资产保存由 IMG-01A–E 承接，不另建重复 IMG-01F。当前 PUB-05A 仅消费已验证 picture_id；未来 Go 从 COS 读取图片并 multipart file 调用 POST /pictures/items/upload，核对处理状态、ID 归属/复用范围及产品 revision 后交给刊登流程；真实上传权限、图片使用权和真实商品待验证，不默认让平台抓取 COS URL，不预建海外中转桶。 |
| PUB-03 | 刊登记录、逐站点错误定位、安全重试与防重 | 持久化尝试/防重核心已在 #115 实现；真实逐目标错误和重试验收随 CBT-02 恢复 |
| PUB-05B | 多店多站点批量刊登 | 明确后置；先完成单店单站点真实闭环 |
| ORD-07 | Track718 / 17TRACK 第三方物流 API | 负责人已明确暂缓；保留官方查询和网页入口，不开发第三方 API 适配器 |

### 3.7 候选（5；未立项）

| ID | 候选方向 | 启动条件 |
|---|---|---|
| OPS-04 | 高级运营分析、商品监控、调价策略和报表 | 真实业务数据与人工流程稳定；自动官方写入另行批准 |
| IMG-03 | AI 商品图与广告视频生成 | IMG-02 先行；核实素材权利、模型许可与真实服务能力 |
| FIN-03 | 高级财务统计与利润分析 | FIN-01/02 的净回款、退款、汇率和成本口径先收口 |
| CS-04 | AI 客服辅助、翻译与回复候选 | 仅人工采纳；自动回复不纳入当前范围 |
| MOD-02 | 内置应用目录/模块启用管理 | MOD-01 稳定后再设计；不预设收费、订阅、支付或第三方动态插件 |

## 4. 模块职责与边界

| 模块 | 对应 ID | 责任边界 |
|---|---|---|
| 核心平台与身份 | BASE、AUTH、DESK-01/02/04 | 统一身份、店铺 OAuth、站点映射、客户端更新与缓存隔离 |
| 商品采集 | COL、浏览器扩展 | 来源采集与来源快照；不负责官方刊登写入 |
| 工作稿与产品 | WB、CAT | 商品事实、整理工作稿、工作台产品库与类目属性；产品库是用户主数据，包含已刊登/未刊登商品，不从平台自动同步、不因平台状态变化而自动覆盖或删除；来源快照不被 AI 覆盖 |
| AI 文案与翻译 | AI-01/02、TR、AI-CORE | 生成候选、翻译与质量门禁；人工采纳后由商品模块保存 |
| 图片与媒体 | IMG、DESK-03/03A | Go 资产/引用/权限、COS 私有存储适配、客户端直传和本地缓存、原图/不可变版本、预览、基础编辑、背景处理和官方图片诊断；图片持久化、官方上传与商品同步/刊登保持独立 |
| 刊登与商品运营 | CBT、PUB | 官方发布、站点映射、发布防重、结果回读、平台 Listing 状态/生命周期、Webhook 增量刷新与二次编辑；一个 Product 可关联多个店铺/站点 Listing，平台事件默认只更新 Listing。编辑时是否将本次成功修改的对应字段同步回 Product，由 ACC-01 账户级开关控制 |
| 订单与官方物流 | ORD-01/03/04、WH-03 | 交易、Pack、Shipment、SLA 和官方履约状态 |
| 采购与国内物流 | ORD-02/05/06 | 采购关联、成本来源和国内/货代物流；不冒充官方物流 |
| 财务 | FIN | 账单、净回款、退款、汇率和利润；缺失数据不得填零或伪造 |
| 售前问答 | WH-04、CS-01 | 问题读取与人工答复 |
| 售后消息 | WH-04、CS-02 | 会话读取、双语阅读与人工回复 |
| 投诉纠纷 | WH-05、CS-03 | 责任、期限、允许操作；官方动作需独立授权 |
| 通知与后台同步 | OPS-01/03、WH-06 | Webhook、队列、Worker、限流与补偿；不复制业务模块数据 |
| 运营中心 | OPS-02/04 | 聚合真实待办、统计和动态；不替代业务源状态 |
| 桌面公共交互 | DESK-05/06/07 | 共用交互与 Ding 反馈；Ding 不拥有业务状态 |
| 内置模块与 AI 服务商 | MOD、AI-CORE | 构建时内置模块；本地优先、云端可选；不建设动态插件市场 |

**插件化原则：** 先明确模块边界，不先建设复杂插件运行时。第一阶段使用随主程序构建的内置功能模块；AI 业务能力插件与模型/服务商插件分离。图片处理采用本地开源模型优先、第三方 API 可选的混合路线。暂不区分哪些模块免费/付费。

**图片专项决策（2026-12-01，待实施）：** 参考 [CF-ImgHub](https://github.com/TG-Twilight/CF-ImgHub) 的客户端压缩、缩略图及对象存储分离思路；其 AGPL-3.0-or-later 代码不直接移植。采用 COS 国内优先、标准 S3 适配、原图保留、用户内 SHA-256 去重、客户端本地处理及按需缓存；不建设 Workers 网关、CFTransport、优选 IP/CNAME、智能 DNS 或海外中转桶，R2 等仅保留未来适配方向。现状静态证据：[采集箱 App.tsx](../../apps/desktop/src/App.tsx) 的 Amazon 同图高清优先逻辑、[已刊登 PublishedListingView.tsx](../../apps/desktop/src/PublishedListingView.tsx) 的 thumb() 优先 secure_thumbnail、[后端 listings.go](../../backend/internal/meli/listings.go) 的官方图片快照、[刊登 prepare.go](../../backend/internal/publication/prepare.go) 的 Picture ID 输入。当前数据库主要存 URL/元数据，客户端直接通过 WebView 加载，尚无独立磁盘 LRU；真实图片分辨率、COS 网络/签名兼容性及官方图片上传权限仍需验收，不能标记 PASS。

## 5. 部署、发布与安全门禁

- **生产 API：** 当前业务源码基线 fdc3267195adc0b5a3ea370903060fbc7566028b，2026-12-02 13:38 北京时间部署；运行二进制 SHA-256 6821ce3ec1825dfe02c65ae4e8c2c18c375e572b59c3075dec31c363780c4442，PID 4072475、NRestarts 0，本机/公网 healthz 均 200。api.env 与 systemd unit 哈希未变；未执行迁移、修改配置或开关。独立回滚副本保留于 /var/backups/una-seller/rollback/20261202T044122439417Z/。
- **数据库：** #153 Hotfix 无新增迁移；FIN-02B 的 0026 已于 2026-11-29 应用。PUB-06A 的 0028/0029 尚未应用生产，四张任务表仍不存在；#155 的 0030 尚未应用。main 的显式 migrate 将依次重放已嵌入 SQL，故独立候选必须核对实际迁移集合及依赖，不得擅自应用其他未批准迁移；任何生产迁移及 Worker 启用均需独立审批。
- **桌面：** V0.8.0 为现有签名测试版；V0.9.0 不得自行打 Tag、签名构建或发布。
- **PUB-06A：** PR #141 已 Squash Merge（`2efbf98`），#149/#150/#152 已合并；#152 补齐 PG17 父子任务至商品读回集成测试。0028/0029 尚未应用生产，Worker 未启用；真实 CBT `paging.total`/终页契约验收、生产迁移备份及旧客户端/新 API 协调发布仍是生产启用前置条件。
- **词典：** managed 标记保护正式 active；普通 updater 联网前拒绝；增量 timer 关闭。
- **官方写入：** CBT 商品创建、图片上传、客服回复、纠纷动作和订阅修改均不因代码合并或本台账记录而获得执行授权。
- **仓库许可：** Public + Proprietary；公开不等于开源。许可正文见 [LICENSE](../../LICENSE)，版权权利人为范宾朋（FAN BINPENG）。

## 6. 最近变更记录

| 日期（北京时间） | 变更 |
|---|---|
| 2026-12-03 | 官方应用权限修改后增量只读复核：沿用既有 Access Token，`GET /applications/6889275269791642` 仍 403 `caller_not_user`（身份型拒绝，与权限勾选无关），未重试；三店 `GET /users/{id}/applications` 均 200、各 20 项、三店一致，较基线新增/删除均为 0（既有授权未获新增权限，等待负责人决定是否重新授权）；应用级 scopes/主题/回调/状态仍不可读，官方主题是否仍为 16 项 NOT_VERIFIED（最近页面快照 17:01 为 16 项，非本轮读取）。无刷新、无重新授权、无订阅/配置变更、无部署。 |
| 2026-12-03 | 官方应用配置审计（只读）：应用级 `/applications/{id}` 与 `/grants` 均 403 `caller_not_user`；三店卖家级授权各 20 项 scopes 一致；DevCenter 页面显示 16 个一级主题（10 项无后端处理器、3 项受支持但生产未启用），修改前状态，不等同 API 字段。 |
| 2026-12-03 | WH-157 Webhook 拒绝原因观测独立部署：固定候选 `e3f2c038`（基于生产 729072e3，仅 `receiver.go` 日志与 reason-code 分类 + 测试，2 文件），[CI 47045622879](https://github.com/Fan6512/una-seller/actions/runs/47045622879)、Artifact `15690258567`、二进制 SHA256 `2022645888…`。14:05:11 停旧、14:05:12 启动，无迁移、配置/unit 未变、Collector 保持 0。T+120：NRestarts=0，healthz 本机/公网全程 200，匿名 401。400=891 全为 `unsupported_topic`（`other` 684、`marketplace_item_competition` 193、`items` 14）；503=78 全为 `topic_disabled` 且全部 `marketplace_items`；`slot_exhausted`/`invalid_json`/`invalid_resource_path`/`invalid_resource_id` 均 0，capacity 拒绝 0；应用与 Nginx 969:969 逐类相等，journal 丢弃 0。自然通知订单/物流各 1 条落库，补偿 432/91 条无死信。未回滚；`other` 桶主题名受脱敏白名单限制不可见。[回执](../architecture/WH-157-WEBHOOK-REASON-DIAGNOSTICS-DEPLOY-20261203.md) |
| 2026-12-02 | #155 FIN-02A V3 clean break 于 23:46 北京时间 Squash Merge `84e74bc0ef4d63e550ffaa94287f26dbe1a0c79c`，最终代码复审 Approve，合并后 Main CI [46918699312](https://github.com/Fan6512/una-seller/actions/runs/46918699312) PASS；无可部署 Artifact。旧派生估算/attempt 一次性清理并重新采集；保留人工财务数据与实际结算。该记录为 12-02 当时状态；后续于 2026-12-03 完成独立候选部署，详见下一条。 | |
| 2026-12-03 | FIN-02A V3 独立候选 `729072e3` 正式部署；Artifact `15629715556`，运行二进制 SHA256 与固定产物一致。0030 清理 115 笔旧状态/96 笔旧估算，137 单主数据及受保护财务字段保留；迁移范围仅 0001—0027 + 0030，0028/0029 四表未创建。T+30 核心检查 PASS，Webhook 既存 400/503 未定位且自然订单样本缺失，整体保留 WARN；Collector=0，未回滚、未重建估算。客户端由负责人自行人工验证；后续 Collector 启用需单独审批。[部署回执](../architecture/FIN-02A-V3-PRODUCTION-DEPLOY-20261203.md)。 |
| 2026-12-03 | WH-03/WH-06 Webhook 400/503 开始分层诊断：部署前/后 30m 五字段日志分别为 400/503=213/22、164/25；代码审计确认 400 可能为 Nginx 拒绝或 Go 严格 payload 校验，503 可能为 Nginx limit_req、Go 并发槽/禁用主题/读取 deadline 或 Postgres 入队失败。当前缺少 status+upstream_status 分组，尚未确认根因。先由本地 AI 只读统计并对照脱敏 ack_trace/error log；禁止改 200 ACK、放宽校验/限流、启用其他主题或主动造通知。 |
| 2026-12-03 | FIN-02A V3 部署后自然 Webhook 补充只读复核（约 10:08 北京时间）：自 09:19 部署后收到 2 条 marketplace_orders、1 条 marketplace_shipments 自然收据，均有对应本地订单行在收据后更新；当前活动作业 0、死信 0、冷却 0。最近 1 小时收据 262 条（订单补偿 213、物流补偿 46、自然 Webhook 3），队列已清空。仅证明 DB 收据与资源更新，不等于 HTTP ACK 已核实；仍需与五字段 Nginx 日志按时间窗关联。 |
| 2026-12-02 | WH-03/WH-06 容量 Hotfix：PR #153 Squash Merge `e18bc65d`；固定源码 `fdc3267195adc0b5a3ea370903060fbc7566028b` 经 Linux/PG17 专项 CI [Run 46806370917](https://github.com/Fan6512/una-seller/actions/runs/46806370917) 与 Artifact `15568793531` 验证后，于 13:38 北京时间部署。T+120 完成：最终回执 639/20,000（3.195%），114 个分钟采样持续低于 80%，明确 capacity 拒绝 0；自然订单/物流 Webhook 4/2 条，订单/物流补偿 398/88 条有后续处理证据。Hotfix 限定范围 PASS；HTTP 400/503/499、单次 discovery sweep unavailable 及遗漏回放仍独立跟踪。无迁移、配置/开关变更、手工清理或客户端构建；首次部署误回滚及第二次成功部署均保留在本地详细报告第 25/28 节。 |
| 2026-12-02 | #154 FIN-02A Pack/Shipment 只读诊断 Squash Merge `49585b18`；main HEAD 已核实一致。诊断开发完成、Go/PG17 CI PASS，**生产未部署**，列入已合并待生产验收。财务生产只读续核：132 单、122 paid、92 笔 Billing 估算、人工预计净额/FIN-02B 净额确认均为 0；132/132 有订单日汇率；当日出现 3 笔新建 paid 订单，OPS-05 授权首页读回待验。总体财务联合验收仍 BLOCKED。 |
| 2026-12-02 | #151（WH-05）Squash Merge `3f27befc`；#152（PUB-06A）PG17 父子任务/多站点 Worker/详情入库集成测试 Squash Merge `f69f9c86`。两项仅代码/测试合并，未随本次 Hotfix 部署；PUB-06A 0028/0029 仍未应用，Worker 未启用。 |
| 2026-12-01 | 图片专项登记：DESK-03A 清晰度修复优先，DESK-03 统一显示及磁盘缓存，IMG-01A–E 资产/COS/去重/持久化/清理；IMG-01 保留官方上传授权门禁。不采用 CF Workers/优选网络；仅登记待开发，PUB-06A 当前主线不变。 |
| 2026-12-01 | PUB-06A 复审收口并合并：空扫描页完整性、有限重扫/needs_review、最终 0028/0029 结构、父 run scopes_changed、子任务 404 慢轮询；最终 P3 补齐父任务结构化错误码、缺失子任务统一 404、skip_invalid 错误映射并删除旧站点级启动死代码。PR #141 Squash Merge `2efbf98`，main CI #46593157769 四项 PASS；生产启用前仍须用真实 CBT 样本验证 `paging.total` 与唯一发现数一致及终页契约。 |
| 2026-12-01 | 明确商品数据边界：工作台产品库是用户主数据，不从 Mercado Libre 自动同步或自动删除；已刊登商品是独立 Listing 记录，平台删除/下架/不可见只更新状态并保留本地记录。一个 Product 可关联多个店铺/站点 Listing。 |
| 2026-12-01 | 明确二次编辑规则：已刊登商品必须支持编辑；账户级「编辑刊登时同步修改产品库」默认关闭，开启后仅在平台更新成功后同步本次修改的对应站点/语言字段，不影响其他刊登。 |
| 2026-12-01 | 商品状态同步采用事件驱动：Webhook + 持久化去重队列为主，手动刷新只查选中商品，补偿只处理漏通知/长期未核实记录；禁止高频轮询全店商品。PUB-06B、PUB-06、PUB-04 与 ACC-01 的依赖顺序已更新。 |
| 2026-11-30 | PR #143 Squash Merge：LICENSE 中文权利人改为范宾朋（FAN BINPENG），README 重整为产品介绍、核心流程、架构、项目结构和文档导航 |
| 2026-11-30 | PR #137/#138 联合生产部署完成；生产业务源码基线为 6705d5db，七态订单、自动 SLA 和消息中心统计上线 |
| 2026-11-30 | PUB-06A 收口：一次点击创建全店全站点父/子任务；Ding 按父任务 ID 聚合并保留已完成站点进度，校验站点/物流/子卖家映射；迁移 0029、CI 与 Windows x64/Rust/NSIS QA 全 PASS，待后续复审与合并 |
| 2026-11-30 | 新增 PUB-06B：增量商品刷新只提交变更商品 ID，复用 PUB-06A 的服务端持久队列与统一详情处理流程；Webhook、定时补偿、手动触发分阶段接入，不扫描全店 |
| 2026-12-01 | CI 门禁 #144 Squash Merge `154adbc`；#147 完成复审三项收尾，当前 HEAD `80025529` 的 CI/Windows 全 PASS，随后于 2026-12-01 Squash Merge，合并提交 `7b0726cb976d5593da4e4afbf9adbb9ccfa740ec`；执行隔离另立 Issue #148。 |
| 2026-11-29 | FIN-02B 后端生产部署，0026 已应用；真实净额和成本端到端验收仍待办 |
| 2026-11-29 | TR-02F 首次生产只读 plan 为 no-op；官方 dump 无变化，未调用 LLM、未写 active、未启用 timer |
| 2026-11-28 | TR-02E 完成正式词典发布；中文 10,928/10,954，managed 保护生效 |


## 7. 历史记录与产品文档

- [重整前完整台账快照（含历史变更记录与 Mermaid 流程图）](FEATURE-STATUS-ARCHIVE-20261130.md)
- [产品工作流与商品编辑器](PRODUCT-WORKFLOW-AND-EDITOR.md)
- [技术路线 Delivery](../architecture/DELIVERY.md)
- [架构原则 Foundation](../architecture/FOUNDATION.md)
- [领域模型与执行契约](../architecture/DOMAIN_AND_EXECUTION.md)
- [完整文档索引](../README.md)

---

**维护要求：** 新需求先分配唯一 ID；开发开始时在原 ID 上记录 PR；合并后按实际部署/验收迁移状态；只有约定范围真实验收 PASS 才能标记已完成。任何时候只维护一份当前状态，不在历史归档中继续追加新进度。
