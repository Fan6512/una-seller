# WH-157 Webhook 拒绝原因观测 · 独立生产部署回执 — 2026-12-03

负责人已批准 #157 独立生产部署，仅部署 Webhook 脱敏日志补丁，不修改业务行为。本次使用固定 Artifact，未重新编译；无数据库迁移，未执行 `api migrate`。

**部署完成，T+120 观察完成，核心健康与配置不变；400/503 拒绝原因已取得实测分布，非「日志补丁消除状态码」。** 观察期内无新增生产回归，未触发回滚。

## 最终状态

| 字段 | 结果 |
|---|---|
| DEPLOYMENT_STATUS | DEPLOYED（日志观测补丁，业务行为未变） |
| ARTIFACT_VERIFIED | PASS：Artifact 15690258567，SHA256 与批准值逐字一致，`vcs.revision=e3f2c038`、`vcs.modified=false` |
| PRODUCTION_HEALTH | PASS：active/running，NRestarts=0，本机与公网 healthz 全程 200，匿名 `/api/v1/stores`、`/api/v1/collections` 401 |
| CONFIG_UNCHANGED | PASS：`api.env` SHA256 前后同为 `13f87db7…`，unit 同为 `68a4c433…`，运行环境 4 项开关与批准值一致 |
| COLLECTOR_DISABLED | PASS：`UNA_SELLER_BILLING_COLLECTOR_ENABLED=0`，文件与进程环境一致 |
| T0 | 2026-12-03 14:05:16.642（北京时间，下同）；停旧 14:05:11.833 |
| T30 | 14:35:16（T+30:00），实际采样 14:36:03 |
| T120 | 16:05:16（T+120:00），实际采样 16:06:21 |
| ROLLBACK_STATUS | NOT_TRIGGERED；回滚点保留未动 |

## 产物与执行

- 原生产：`729072e3dcfb33d89c8ee2c712b8ca008bbc0df9`，二进制 SHA256 `cb9fd118ca2ae54f7922716ab13e42e0777cb422094ad074acd2974db837e0c2`（磁盘与 `/proc/<PID>/exe` 一致）。
- 新候选：`e3f2c038a52dfaf51b723a34b8f4631fe9754c7d`；[CI Run 47045622879](https://github.com/Fan6512/una-seller/actions/runs/47045622879) SUCCESS；[Artifact 15690258567](https://github.com/Fan6512/una-seller/actions/runs/47045622879/artifacts/15690258567) `una-seller-wh157-linux-e3f2c038`。
- 二进制 SHA256 `20226458886848e7be8c8fa4b7fe96f84ec84db23286f5a3cee1e31b98dc6a49`；Go 1.26.11，linux/amd64，`CGO_ENABLED=0`，`-trimpath`。
- 源码差异仅 2 文件：`backend/internal/notifications/receiver.go`（+74/−8 行日志与 reason-code 分类）与 `receiver_test.go`（+91 行用例）。HTTP 状态码、校验顺序、限流、并发槽、事务、ACK 均未改动。
- 14:04:56 下载固定 Artifact 并本地校验哈希；14:05:11 停 API，确认 MainPID=0、无遗留可执行进程；`install` + `sync` + `mv` 原子替换并 fsync；14:05:12 启动，14:05:16 完成健康检查。
- 运行身份全程 `2022645888…`，PID 835166，NRestarts=0，`ExecMainStartTimestamp=14:05:12`。

## 拒绝原因分布（T+0—T+120 精确窗口）

应用侧 969 条与 Nginx 侧 969 条逐类相等，构成 1:1 对照。

| 维度 | 计数 | 占该状态 |
|---|---:|---:|
| HTTP 400（应用） | 891 | 100% |
| └ `unsupported_topic` | 891 | 100% |
| HTTP 503（应用） | 78 | 100% |
| └ `topic_disabled` | 78 | 100% |

其余 reason-code **全部为 0**：`invalid_json`、`body_too_large`、`invalid_application_id`、`invalid_user_id`、`invalid_resource_path`、`invalid_resource_id`、`invalid_received`、`slot_exhausted`、`request_deadline`、`request_cancelled`。

### 400 的主题分布

| topic 标签 | 计数 | 占 400 |
|---|---:|---:|
| `other`（超出日志 8 名白名单，名称被脱敏折叠） | 684 | 76.8% |
| `marketplace_item_competition` | 193 | 21.7% |
| `items` | 14 | 1.6% |

### 503 的主题分布

| topic 标签 | 计数 | 占 503 |
|---|---:|---:|
| `marketplace_items` | 78 | 100% |

### Nginx access log 对照（同窗口）

| status + upstream_status | 计数 |
|---|---:|
| 400 400 | 891 |
| 503 503 | 78 |
| 499 - | 101 |
| 200 200 | 4 |
| 400 -（Nginx 自身拒绝，未到应用） | 1 |

边缘限流拒绝（`503 -`）为 **0**，`limit_req` 未触发；全部 503 均由 Go 应用自身返回，无中间代理层。

## 队列与容量

- `capacity=20000`，观察期收件箱 753–760 行（约 3.8%），峰值远低于 80% 告警线。
- `jobs_total=0`、`pending=0`、`leased=0`、`dead=0`、`expired_leases=0`、`oldest_pending=0s` 全程成立。
- 容量拒绝（`at_capacity` / `ErrCapacity`）计数 **0**。

## 自然通知与补偿

- 自然 Webhook：`admission outcome=committed` 4 次，`final_stage=committed`，无失败阶段。
  - 15:18:25 `marketplace_shipments` 落库（296 ms）；15:21:29 `marketplace_orders` 落库（261 ms）。
  - 新增回执 2 行（订单 1、物流 1），另 2 次提交为同资源重投的去重命中，属预期幂等。
  - 15:18 之前 73 分钟内无成功样本，最后一条成功回执在 13:46:10（部署前 19 分钟），属自然流量空窗，非回归。
- 索赔：观察期无自然索赔通知样本（历史累计仅 7 条），不补造事件。
- 补偿：`compensation` 回执订单 432 行 / 5 个 30 分钟桶、物流 91 行 / 3 个 60 分钟桶，节律与既有配置一致；全部无死信、无活跃租约。

## 日志完整性

- `journalctl` 全天 dropped/suppressed/rate-limit 计数 **0**。
- 应用 `notification receiver outcome=` 总数（969）与 Nginx 同窗口 upstream 状态数（969）逐类相等，未见日志缺失。
- `/var/log/nginx/una-seller-webhook-status.log` 在窗口内未轮转（`log.1` 为 00:09），首尾时间戳连续覆盖 14:05:16—16:07:02。
- 应用侧与 Nginx 侧均无 panic / fatal / OOM。

## 性能

| 指标 | 部署前 60 分钟 | T+0—T+120 |
|---|---|---|
| 400 upstream_response_time P50 / P99 / max | 1 ms / 1 ms / 3 ms | 1 ms / 2 ms / 5 ms |
| 503 upstream_response_time P50 / P99 / max | 1 ms / 1 ms / 1 ms | 1 ms / 3 ms / 21 ms |
| 200 upstream_response_time P50 / P99 | 234 ms / 232 ms | 297 ms / 297 ms |
| admission `elapsed_ms` | 240–400 ms（历史基线） | 261–296 ms（n=4） |

拒绝路径 P99 增加 1–2 ms，处于毫秒级日志写入量级；准入路径未超历史区间。**未观察到日志记录造成的明显性能回归**，但 200 样本仅 4 条，不足以做统计显著性判断。

## 根因裁决

1. **400 的主要 reason-code 是 `unsupported_topic`**，891/891 = 100%。没有一条 400 来自 JSON 解析、application/user 校验、资源路径或资源 ID 校验。
2. **产生最多 400 的是脱敏折叠桶 `other`（684 条，76.8%）**；在有名字的桶里，`marketplace_item_competition` 最多（193 条，21.7%），`items` 仅 14 条（1.6%）。
3. **`items` 14 条，`marketplace_item_competition` 193 条**，二者之比约 1 : 13.8。
4. **不是。** `marketplace_items` 在观察期产生 **0 条 400**，其全部 78 条请求被 **503 `topic_disabled`** 拒绝；全窗口 `invalid_resource_path` 与 `invalid_resource_id` 均为 0，说明其资源路径与 ID 均合法。
5. **503 全部来自 `topic_disabled`（78/78），`slot_exhausted` 为 0。** 且 78 条全部指向 `marketplace_items` —— 即该主题在官方订阅中被投递，但不在生产启用的 3 个主题内。
6. **未再次发生 capacity 拒绝**，计数 0；收件箱占用 3.8%，队列无积压。
7. **正常。** 订单与物流自然通知各 1 条新回执并提交成功，补偿按 30/60 分钟节律持续运行、无死信；索赔本窗口无样本，无法给出肯定结论，也不构成异常。
8. **没有明显回归。** 拒绝路径 P99 +1–2 ms，准入路径在历史区间内；NRestarts=0、无 panic、无 5xx 异常扩散。

**结论：400 与 503 都不是「请求格式坏」或「系统过载」，而是官方订阅覆盖面大于应用处理器与启用主题集合。** 应用对订阅里投递来的、自身不支持的主题返回 400，对支持但未启用的主题返回 503。持续存在的 400/503 属既有配置事实，不构成回滚条件，本次也未以回滚处理。

### 未解边界

`other` 桶（684 条）在补丁的 8 名脱敏白名单之外，名称被折叠为 `other`，**无法从日志判定具体主题名**。这是脱敏设计的有意取舍，不是日志缺失：该桶的 reason-code（`unsupported_topic`）与状态码（400）是确定的，只有主题名不可见。若要精确命名，需另行评审在日志中增加低基数主题标签（例如把已知但未处理的主题加入白名单，或输出主题名的定长短哈希），不在本次部署范围。

同样地，`invalid_resource_id` 为 0 这一事实**不能**用来推断 CBT ID 的占比；本次结论不涉及 CBT 白名单。

## 回滚点

- 目录 `/var/backups/una-seller/wh157-deploy-20261203/rollback/`，0700；`binary`、`config`、`unit` 均 0600，含 `SHA256SUMS`。
- 旧二进制 `cb9fd118…`，配置 `13f87db7…`，unit `68a4c433…`。
- 本次未触发回滚；如需回滚，仍须保持 Collector=0，不可盲目还原更早的含 Collector=1 的配置。

## 停止边界

未修改 Webhook 校验逻辑、未启用新主题、未扩大并发、未调整 Nginx 限流、未开启 Collector、未开启 missed-feeds replay、未修改 Mercado Libre 官方订阅。未执行 `api migrate`，未做数据库迁移，未重跑全量测试。停止于最小修复方案评审前。

## 证据

- 本机 `C:/tmp/una-wh157-deploy/`：`artifact/`（原始 Artifact 与 `SHA256SUMS`、`buildinfo.txt`）、`samples/`（13 个 T+0—T+120 采样快照）、`collect.sh`。
- 采样含：时间、PID、NRestarts、运行 SHA、本机/公网 healthz、队列行、receiver outcome 分布、admission 分布、Nginx 分组、journal 丢弃计数。
