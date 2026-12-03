# FIN-02A V3 独立生产部署回执 — 2026-12-03

负责人明确批准固定 Artifact 部署、0030 及 T+30 验收；沿用 `C:/tmp/una-fin02a-v3-evidence/REPORT.md`，Collector 保持关闭。

**生产部署完成，T+30 观察完成，核心检查通过；完整验收保留 WARN，置信度 B。** 既存模式的 Webhook 400/503 未定位，自然订单 Webhook 本窗口无新增样本，不能登记为全项 PASS。客户端页面由负责人自行人工验证，本回执不代报结果。

## 最终状态

| 字段 | 结果 |
|---|---|
| DEPLOYMENT_STATUS | DEPLOYED_WITH_ACCEPTANCE_WARNINGS |
| PRODUCTION_HEALTH | CORE_HEALTHY_WITH_WEBHOOK_WARNINGS：active/running，NRestarts=0，本机/公网 healthz 200 |
| MIGRATION_0030 | PASS：115 行命中，115 笔旧 attempt、96 笔旧 estimate 清除 |
| MIGRATION_SCOPE | PASS：仅 0001—0027 + 0030，0028/0029 四表不存在 |
| DATA_PRESERVATION | PASS：冻结窗口订单其余字段、采购及固定汇率全行相等；观察期间受保护数据未变 |
| COLLECTOR_DISABLED | PASS：配置/运行环境=0，专用 advisory lock=0，无新 attempt/estimate |
| WEBHOOK_HEALTH | PARTIAL / WARN：1 条自然物流回执及后续更新；自然订单样本缺失；400/503 仍存在 |
| COMPENSATION_HEALTH | PASS（限定 known-resource 订单/物流）：112 / 22 条回执均对应后续资源更新 |
| T0 | CORE_PASS，09:19:15.716988；完整只读采样 09:19:30.699513 |
| T15 | CORE_PASS_WITH_WEBHOOK_WARN，09:34:54.637309（T+15:39） |
| T30 | CORE_PASS_WITH_WEBHOOK_WARN，09:49:16.779865（T+30:01） |
| ROLLBACK_STATUS | NOT_TRIGGERED；未恢复数据库或旧派生数据，Collector 继续关闭 |

时间均为北京时间 UTC+8。T+30 瞬时有 5 个正常处理中任务；09:49:30 复核全部清空，失败、死信、过期租约和 idle-in-transaction 均为 0。不将短暂处理中任务判为故障。

## 产物与实际执行

- 原生产源码：`fdc3267195adc0b5a3ea370903060fbc7566028b`。
- 固定候选及实际运行 revision：`729072e3dcfb33d89c8ee2c712b8ca008bbc0df9`。
- [CI Run 46922567553](https://github.com/Fan6512/una-seller/actions/runs/46922567553)；[Artifact 15629715556](https://github.com/Fan6512/una-seller/actions/runs/46922567553/artifacts/15629715556)。直接使用原验收产物，没有重新编译或重跑 CI。
- Go `1.26.11`，Linux/amd64，CGO_ENABLED=0，vcs.modified=false。
- 运行 `/proc/<MainPID>/exe` 与磁盘二进制 SHA256 均为 `cb9fd118ca2ae54f7922716ab13e42e0777cb422094ad074acd2974db837e0c2`。
- `una-seller-api` 于 09:19:12 启动；T+0 至收尾 PID 756106，NRestarts=0。未以磁盘文件代替运行身份核验。

部署前实际运行、磁盘二进制、配置及 unit 哈希均与批准基线一致。源码差异仅已审查的 9 个 Go 文件、0030 SQL 与迁移入口，无 PUB-06A。首次误连构建机被默认认证拒绝，无变更；后续使用已核实的生产主机。

09:17:31 发布新加密备份；09:18:43 完成独立 PG17.12 真实恢复、固定 Linux Artifact 迁移两遍及完整性比较。隔离数据库和临时反向 SSH 隧道随后停止。

09:19:08 开始停旧 API，确认 MainPID=0、无遗留 API 可执行进程；旧 Collector 随 API 退出，无独立 Collector 服务。将 Collector 配置设为 0，其余配置逐字不变，unit 不变。原子切换固定二进制并 fsync，暂不启动 API。

冻结前快照 09:19:09.167314；新版 `/opt/una-seller/una-seller-api migrate` 显式执行、退出 0，09:19:12 日志确认完成；冻结后快照 09:19:12.443457。完整性及范围检查通过后才启动 API，09:19:15 完成健康及匿名保护检查。生产 migrate 仅执行一次；“两遍”仅指隔离恢复演练。

候选嵌入及执行集合为 0001—0027 + 0030，共 28 SQL；API 不自动迁移。app 列元数据迁移前后相同，以下四表迁移前、后及观察期间均不存在：`app.meli_listing_tasks`、`app.meli_listing_task_items`、`app.meli_listing_sync_runs`、`app.meli_listing_sync_run_tasks`。0030 为显式幂等清理，无独立版本登记。

## 动态盘点与保留证明

| 项目 | 冻结前 | 冻结后及 T+30 |
|---|---:|---:|
| 订单 | 137 | 137 |
| 0030 命中行 | 115 | 0 |
| 采集状态 / 自动估算 | 115 / 96 | 0 / 0 |
| 人工预计净额 / 实际结算确认 | 0 / 0 | 0 / 0 |
| 采购记录 / 非空打包成本 | 1 / 1 | 1 / 1 |
| 固定汇率记录 | 49 | 49 |

旧状态为 done 96、review 15、billing_read 2、pending 2；22 单原本无状态。没有硬编码准备报告的 136/112/94。

冻结窗口全部订单逐行比较，仅排除批准清除的 `expected_profit_billing_attempt`、`expected_profit_billing_estimate`，其余 19 字段完全相等；采购及固定汇率全行相等。保留版本的派生字段亦显式比较，本次生产没有算法 3 或未来版本记录。生产人工/实际确认均为空，其非空保留的补充证据来自此前方案中的隔离夹具，不冒充生产非空样本。

37 个部署后只读样本覆盖至 T+30 收尾。正常刷新使 126 单 `updated_at`、23 单 `shipment_snapshot` 变化；无订单丢失，人工确认、实际结算、打包成本、采购表和固定汇率未变，自动状态/估算全程为 0。预计净回款为空是 Clean Break 预期结果。

## 健康及验收边界

本机/公网 healthz 200，匿名 stores/collections 401；独立 Windows 公网复核分别于 09:21:13、09:34:55、09:50:00 返回 200。运行哈希和配置哈希全程相同，无非预期重启、已记录数据库错误、panic、容量拒绝、死信或过期租约。

自然物流 Webhook 09:40:03 持久化，有 HTTP200、admission committed 及对应资源随后更新；自然订单无新增回执，不补造事件。订单/物流补偿 112/22 条均匹配回执后对应资源更新时间，仅覆盖现有 known-resource 补偿，不扩张为全量发现或遗漏回放验收。

Webhook 专用日志：部署前 30 分钟 400=213、503=22、200=3、499=1；T+0—T+30 为 400=164、503=25、200=1、499=2。常规访问日志无 5xx，不能据此忽略专用日志。前后都有 503、接收器源码相同，未发现候选导致版本/迁移/财务/队列退化的证据；原因仍未知，不能断言都是禁用主题或正常拒绝。

被动生产日志记录真实 GET200：stores 7 次、collections 1 次、stores/operations-summary 1 次。未读取或重放用户 Bearer，未验收具体财务响应内容。客户端页面由负责人人工验证，结果尚未回报。另见商品初始化 listing-sync-tasks / published-listings/sync 请求 404/405，没有为此部署明确排除的 PUB-06A，也不计入本次通过范围。

没有回滚：核心健康、运行身份、迁移范围及财务完整性未触发批准方案的回滚条件；既存模式的 Webhook 503 不足以证明候选回归。但严格“无持续性 5xx”和自然订单 Webhook 子项未满足，整体保留 WARN。

## 备份、回滚及脱敏证据

- 新备份：`/var/backups/una-seller/fin02a-v3-deploy-20261203/app-20261203T011731519639722Z.dump.gpg`；310018 字节；SHA256 `05b780c9ead08e63dddd4b3b707dc6d69253b06ce251450e1d6721028649eebc`。
- AES256 加密，解密/pg_restore 解析和真实 PG17.12 恢复通过，再以固定 Artifact 迁移两遍并比较。仅 app schema，不承诺角色、其他 schema 或整实例恢复。没有明文 dump 落地；本地加密副本 `C:/tmp/una-fin02a-v3-deploy-20261203/app-backup.dump.gpg` 哈希相同。
- 回滚目录：`/var/backups/una-seller/fin02a-v3-deploy-20261203/rollback/`，0700；`binary`、`config`、`unit` 均 0600，含 SHA256SUMS。旧二进制 SHA256 `6821ce3ec1825dfe02c65ae4e8c2c18c375e572b59c3075dec31c363780c4442`。
- 原配置 SHA256 `02211663004d1ba3d5c479322756c40d863314a07935850b63d1b3e4c66345b7`；关闭 Collector 后 `13f87db76271b718a94e674f3c785519dbf39d96ced67befac9f2ac06dba0c26`。unit 始终为 `68a4c433acd6aba7598203822b49a9e20c7b56469fd9999116f53d1ce75a6875`。
- 如需回滚，旧二进制恢复仍须 Collector=0，不可盲目还原含 Collector=1 的原配置。默认不恢复旧估算；禁止整库/整 schema 回灌覆盖新增订单。
- 脱敏包：服务器同目录 `redacted/`；本机 `C:/tmp/una-fin02a-v3-deploy-20261203/` 的 FINAL.json、deployment.json、restore-verified.json、preservation-proof.json、T15/T30、连续观察、业务 HTTP 计数、迁移日志及 SHA256SUMS。导出文件已逐个校验哈希。完整订单快照和运行环境只保留在服务器 0700 目录，不进入仓库或脱敏包。

## 停止边界

Collector 保持关闭，停止于启用审批前。未部署 PUB-06A，未应用 0028/0029，未启用商品同步 Worker，未创建 V0.9.0 Tag、签名构建、Release 或 OTA。本任务未主动执行官方平台写入或人工财务确认，未修改其他功能。

后续独立事项：核查既存 Webhook 400/503、补充自然订单样本；负责人完成客户端人工验证；Collector 启用及按既有频率/范围自然重建另行审批。本回执不授予后续执行权限。
