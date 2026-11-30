# #137 / #138 生产后端联合部署回执

> 日期：2026-11-30（北京时间） · 固定业务源码 `6705d5db9e55a850bcd71a17f518458e18a58e21`
> 结论：**生产后端升级 PASS，未回滚。** 七种订单业务状态、发货 SLA 自动读取与消息中心统计接口均已上线；无新增迁移，未执行 `api migrate`。V0.9.0 客户端发布保持暂缓；真实授权会话 API 烟测、404/非法 SLA 退避样本等按 NOT_RUN 如实登记。

## 1. 发布源与构建一致性

| 项 | 结果 |
| --- | --- |
| 目标提交 | `6705d5db9e55a850bcd71a17f518458e18a58e21`，标题 `feat(operations): scoped customer work counts and live acceptance gate (#138)` |
| 合并链 | #137 `45611553` → 台账 `53882b78` → #138 `6705d5db`；台账提交 `d7356d01` 仅文档，未作为构建基线 |
| CI | #137/#138 联合 Main CI 46278797671，Go Backend / Desktop Frontend / Changed Files 均 PASS |
| 源码洁净度 | 生产独立目录 `/tmp/una-deploy-6705d5db`，`git init` + `fetch --depth 1` 固定 SHA，`HEAD=6705d5db…`，`git status --porcelain` 为空 |
| 迁移 | `62fd5021..6705d5db` 无新增 SQL，`backend/migrations` 仍止于 `0026_order_profit.sql`；本轮未运行 `api migrate` |
| 构建 | Docker `golang:1.26`（go1.26.11），`CGO_ENABLED=0`、`GOOS=linux`、`GOARCH=amd64`、`-trimpath -buildvcs=true`、`GOPROXY=goproxy.cn,direct` |
| 产物 | 19,545,278 字节，SHA-256 `7be3b78caadda284237bba7bdf9177c4ddeafaf0393cf27008ecd5a5cbb18ea3` |
| 构建元数据 | `vcs.revision=6705d5db9e55a850bcd71a17f518458e18a58e21`、`vcs.modified=false` |

## 2. 主机、基线与身份核对

- 主机 `152.136.41.105`（`ubuntu@`，hostname `VM-0-13-ubuntu`），服务 `una-seller-api`，二进制 `/opt/una-seller/una-seller-api`，配置 `/etc/una-seller/api.env`；未操作其他项目或主机。
- 数据库：PostgreSQL 17.11，Supabase 项目 `rwktwfxzfkzglxwaulcm`，Session Pooler 5432、TLS `verify-full`；`app` schema 31 张表、2 家 connected/verified 店铺。
- 升级前运行版本：`vcs.revision=62fd5021…`，SHA-256 `2d88cbea8dc8de603ccde2ecb5690f0e4cf38575a317f8e8f39c74f947959aa2`，PID 2748567，`NRestarts=0`，启动于 2026-11-29 21:52 CST。
- 基线一致性：实际源码、二进制哈希、进程、服务健康均与登记一致，未发现未经登记的变化。
- 升级前业务规模：90 笔订单，七态分布 未采购 2 / 已采购 0 / 已发货 10 / 已签收 73 / 已取消 3 / 已退款 2 / 物流异常 0；`meli_orders` 非内部触发器 0。
- 配置哈希：`api.env` `699b0383…`、systemd unit `68a4c433…`、Nginx vhost `2c8dfa66…`，部署前后完全一致。

## 3. 备份与回滚点

| 对象 | 值 |
| --- | --- |
| 数据库加密备份 | `/var/backups/una-seller/postgres/app-20261130T011050418560464Z.dump.gpg`，746,156 字节，SHA-256 `1b9442985b67cf2756da560630e274af1e4043a058a311a1ffd29a8c0af94c11`；既有 GPG AES256 口令加密机制 |
| 可恢复性 | 解密后 1,155,142 字节，`pg_restore -l` 列出 72 个 TABLE DATA 项，含 `app.meli_orders`、`app.meli_store_connections`、`app.meli_order_dispatch_sla` |
| 配置备份 | `/var/backups/una-seller/api-20261130T011049Z-pre-6705d5db/`，0700，26 个文件 / 46 MB；含旧二进制、`api.env`、systemd unit、Nginx vhost、完整 `cbt-category/` |
| 备份校验 | `SHA256SUMS` 25 项逐项 `sha256sum -c` 通过，0 FAILED |
| 同盘回滚副本 | `/opt/una-seller/una-seller-api.rollback-20261130T011115Z-62fd5021`，SHA-256 `2d88cbea…`，与升级前二进制一致 |

## 4. 生产执行

| 步骤 | 结果 |
| --- | --- |
| 停服 | 2026-11-30 09:13:00 CST，`una-seller-api` 停止，systemd `Deactivated successfully` |
| 原子替换 | 新二进制先落 `/opt/una-seller/una-seller-api.new`（root:root 0755），同文件系统 `mv -f` 覆盖 |
| 启动 | 09:13:00 CST 启动，PID 2931036 |
| 运行哈希 | `/opt/una-seller/una-seller-api` SHA-256 `7be3b78c…`，与构建物一致 |
| 进程元数据 | `vcs.revision=6705d5db…`、`vcs.modified=false`；`NRestarts=0` |
| 迁移 | 未执行（本轮无新迁移） |

## 5. 部署后验收

### A. 基础健康 — PASS

- 本机 `http://127.0.0.1:8787/healthz` 200；公网 `https://mkd.186512.xyz/healthz` 200。
- 匿名访问 `/api/v1/stores`、`/api/v1/stores/operations-summary`、`/api/v1/products`、`/api/v1/collections`、`/api/v1/account/service-configs` 均 401。
- systemd `active/running`，`NRestarts=0`；部署后日志无 panic、无 `sqlstate`/`fatal`，无持续 SQL 错误。
- 启动日志 `CBT category dictionary: state=loaded translated=10927 version=2026-10-14T21:12:35.000Z`；`collector.meli.billing pass result=ok`。
- `api.env`、systemd、Nginx 哈希与备份一致；其他服务未重启。

### B. #137 七种订单业务状态 — PASS（数据层）

| 业务状态 | 数量 |
| --- | --- |
| 未采购 | 2 |
| 已采购 | 0 |
| 已发货 | 10 |
| 已签收 | 73 |
| 已取消 | 3 |
| 已退款 | 2 |
| 物流异常 | 0 |
| 合计 | 90 |

- 以前端同构 SQL 在生产库执行，七态互斥、合计等于订单总数；未修改任何订单制造样本。
- 2 笔 `partially_refunded` 均归入“已退款”；物流异常按 `not_delivered` / 异常 substatus 独立归类，当前无样本。
- 旧 `raw` 与 `fulfillment_` 筛选表达式保留在同一 `WHERE` 分支，代码级兼容；带 Bearer 的真实接口筛选 JSON 未执行，NOT_RUN。

### C. ORD-03 发货截止自动化 — PASS（自然样本）

- 部署前 `meli_order_dispatch_sla` 24 行；部署后 26 行，新增仅 2 行，均为 `paid + remote + pending/handling/ready_to_ship` 待发货订单。
- 订单 `2000019871053066`：`checked_at=2026-11-30 01:30:05Z`，`sla_status=on_time`；订单 `2000019869965424`：`checked_at=2026-11-30 01:40:03Z`，`sla_status=on_time`。两者均在各自 `last_updated` 后满 30 分钟的首个补偿周期被自动读取并持久化，证明 30 分钟补偿节律、自动 SLA 读取与落库正常。
- 已签收/取消/退款等终态订单没有新增 SLA 行（部署后新增仅上述 2 行）；自动查询范围限定 `paid`、`remote`、快照 `pending/handling/ready_to_ship` 且 `shipped_at` 为空。
- 订单同步未被 SLA 读取阻断：部署后 60 分钟内订单收件 158 条、货件收件 10 条持续入库。
- 队列无积压：活动作业 0、冷却 0、死信 0；共享限流未出现异常日志。
- 404/非法 SLA 响应 → `unavailable` + 24 小时退避：无真实异常样本，NOT_RUN（代码路径与单元测试已在联合 CI 通过）。
- SLA 异常不阻断正常订单同步：无真实异常样本，NOT_RUN。

### D. #138 消息中心 — PASS（数据层）/ NOT_RUN（真实会话 JSON）

- `operations-summary` 已含 `messages.questions / messages.messages / messages.claims` 三项及 `scope_count`、`observed_scopes`、`uncertain`。
- 以与代码同构 SQL 在生产库分别按两个账号执行：各 5 个授权站点作用域；问答、消息、索赔观测数均为 0，三项 `pending` 均不输出数值（JSON 为 `null`），未伪造 0。
- 统计口径：问答按 `UNANSWERED`；消息按 pack 会话 `incoming/outgoing` 最大创建时间去重，仅严格新于卖家回复的买家消息计入；索赔仅 `opened` 且存在强制处理期限（`due_at`）才计入；开放但无期限记为 uncertain，不当作新消息。
- 账号/店铺/站点隔离由 `owner_user_id`、`store_id`、`site_id`、`parent_seller_id`、`seller_id` 精确匹配，两账号互不可见；无缓存总数冒充新消息。
- 匿名接口 401；带合法 Bearer 的 `operations-summary` HTTP 200 JSON 因无生产用户会话，NOT_RUN。

### E. 原有业务回归 — PASS（可验证项）

- FIN-02A / FIN-02B：`meli_orders` 财务列与 `packing_cost_cny` 保留，`order-profit` 路由随新二进制保留；匿名访问仍 401。带会话的真实利润读写 NOT_RUN。
- V0.8.0 客户端兼容：`extra_cny` / `can_set_extra_cost` / `extra_cost_only` 兼容字段与旧筛选契约在代码中保留；真实旧客户端联调 NOT_RUN。
- FX 固定汇率：当日 `daily_usd_cny_rates` 锁定汇率 6.6（`frankfurter_v2_ecb`，会计日 2026-11-30）。
- Billing 账单估算：采集器启动 `result=ok targets=0`；历史估算数据未变。
- CBT 正式词典与 managed 保护：`active.json` 版本仍为官方 `2026-10-14T21:12:35Z`（MD5 `f5acbe4a…`，11,668 条），启动 `translated=10927`；`llm-release-managed.json` 存在；普通 updater 保护未变更。
- 通知 Webhook：`POST /api/v1/mercadolibre/notifications` 无令牌 403，端点存活；60 分钟内订单 158 条、货件 10 条正常入库。
- 自动补偿：见 C，两笔待发货订单按 30 分钟节律完成；队列 0 积压。
- 双账号隔离：订单按店铺归属 74 / 16 笔，站点授权各 5 个，未见跨账号数据。
- 桌面更新清单：`/api/v1/desktop/updates` 返回 204（无发布清单），与 V0.9.0 暂缓一致，非回归。

## 6. WH-04/05 真实联调预检（只读）

| 项 | 结果 |
| --- | --- |
| 生产启用主题 | `MELI_WEBHOOK_TOPICS=marketplace_orders,marketplace_shipments`；`MELI_WEBHOOK_ENABLED=1`、`MELI_COMPENSATION_ENABLED=1`、`MELI_MISSED_FEEDS_REPLAY_ENABLED=0` |
| 官方订阅可观测证据 | 应用属主店铺 `missed_feeds` 200，20 条，主题为 `items`、`marketplace_items`、`marketplace_item_competition`；未见 questions/messages/claims。另一店铺 401 `You must be the owner of the app`，符合预期 |
| 售前问答 | 4 个 MLM/MLB 站点作用域 `questions/search` 均 200，`total=0`；无真实样本可校验字段 |
| 售后消息 | 未找到不产生已读副作用的会话列表端点；pack GET 会标记官方已读，按禁令未调用；无消息投影/通知样本，NOT_RUN |
| 索赔 | 店铺 A 的 MLB `claims/search?user_id=` 200，`paging.total=15`，抽样 10 条；状态 `closed`/`opened`，阶段 `claim`/`dispute`/`none`；条目字段含 `stage`、`resolution`、`players.available_actions`，**无顶层 `due_at`/强制期限字段**；其余 3 个作用域 total=0 |
| 数据合同结论 | 索赔强制处理期限只能来自通知 payload（`due_at`），搜索接口不足以判定“待处理”；三类主题均未订阅，需在获批后逐个启用并复验 ACK、归属、方向、去重与自然样本 |
| 主题变更 | 未修改官方订阅、未启用新主题、未回放历史通知、未发送消息、未标记已读、未执行退款/索赔动作 |

## 7. 结果汇总

| 项目 | 结果 |
| --- | --- |
| 固定源码 / 构建 SHA-256 | `6705d5db…` / `7be3b78caadda284237bba7bdf9177c4ddeafaf0393cf27008ecd5a5cbb18ea3` |
| 备份 | DB 加密备份 + 25 项配置校验全通过；同盘回滚副本就绪 |
| 服务状态 | 部署前 PID 2748567 → 部署后 PID 2931036；`NRestarts=0`；健康 200；匿名 401 |
| 七态订单 | 2 / 0 / 10 / 73 / 3 / 2 / 0，合计 90 |
| 自动 SLA | 2 笔待发货订单自动 `on_time` 落库；队列 0 积压 |
| 消息中心 | 数据层隔离与 null 语义 PASS；真实会话 JSON NOT_RUN |
| 原有功能回归 | FX、Billing、CBT、Webhook、补偿、双账号隔离 PASS；带会话接口 NOT_RUN |
| 回滚 | 未执行 |

### PASS / FAIL / NOT_RUN 明细

- **PASS**：构建一致性与 vcs 元数据；备份与校验；停服/原子替换/启动；运行哈希与进程；本机与公网健康；匿名 401；无 panic/SQL 错误；配置未变；七态分类与部分退款归类；30 分钟补偿与自动 SLA 落库；终态订单不新增 SLA；队列无积压；消息统计账号/店铺/站点隔离与 null 语义；FX 固定汇率；Billing 采集器；CBT 词典与 managed 保护；Webhook 收件；双账号隔离；桌面更新 204 符合暂缓。
- **FAIL**：无。
- **NOT_RUN**：带合法 Bearer 的七态筛选/订单利润/operations-summary HTTP JSON；404/非法 SLA 的 `unavailable` 与 24 小时退避真实样本；SLA 异常下订单同步不中断的真实样本；V0.8.0 旧客户端联调；Windows GUI；WH-04 真实问答/消息样本；WH-05 索赔强制期限真实行为；V0.9.0 tag/Release/OTA。

## 8. 回滚预案（未触发）

如出现启动失败、关键接口异常或严重业务回归：停止 `una-seller-api` → 用 `/opt/una-seller/una-seller-api.rollback-20261130T011115Z-62fd5021` 覆盖二进制 → 启动 → 复核健康、进程哈希与原有业务接口。本轮无数据库迁移，正常回滚只需恢复二进制，不恢复数据库，不覆盖部署期间产生的正常业务数据。

## 9. 遗留与下一步

- 保持 V0.9.0 客户端发布暂缓；#137/#138 台账状态移至“待实测/联调”，不以本次数据层验收替代真实客户端与真实主题联调。
- WH-04/05 主题启用、官方订阅变更、历史回放、消息回复、索赔动作均需另行审批。
- 404/非法 SLA 退避、异常下同步不中断等负向路径，待自然样本或受控隔离环境验证，不以推断记 PASS。
