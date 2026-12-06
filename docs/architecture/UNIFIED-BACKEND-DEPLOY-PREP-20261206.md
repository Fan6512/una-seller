# UNA Seller #185 / #190 / #191 统一后端发布准备与安全验收

日期：2026-12-06（北京时间）
状态：**PREDEPLOY_BLOCKED；PRODUCTION_DEPLOY_READY=NO**
范围：仅统一后端发布准备；不含生产切换、数据库迁移、服务重启、客户端 OTA 或真实平台写入。

## 1. 固定代码基线

业务代码基线为 #191 merge `53189b6d`；当前 main 在该合并后仅有文档跟进提交，未改变后端源码。最终制品构建前必须重新读取并固定当时最新 main SHA，不得沿用本文件早期文档提交 SHA。

| PR | 范围 | Squash Merge |
|---|---|---|
| [#185](https://github.com/Fan6512/una-seller/pull/185) | WB-06 Phase 2A：owner/merchant 持久化身份与事务去重 | `50a2e9156746b8e850756be3d3d585062e6bc9b3` |
| [#190](https://github.com/Fan6512/una-seller/pull/190) | PUB-06A：scroll cursor 生命周期、取消恢复及重启安全 | `b7d9e3aad75d8fba0a6c196670908d03d943c00d` |
| [#191](https://github.com/Fan6512/una-seller/pull/191) | FIN-02A/02B：本地订单图片缓存与财务证据解耦 | `53189b6d35f97af0212933bbe02da17a67ca4de0` |

#191 PR HEAD `cd9c9d57d297db87b261c1e730cccff4cd6fc714` 的 Git tree 与 squash merge `53189b6d` 完全相同（tree `5c8c26bcae27efa288fd2b0b896e3770e0e73591`）。main 后续 `d0f0a6dd` 相对 merge commit 仅新增 `docs/product/FEATURE-STATUS.md`，未改变业务代码。

CI 证据：
- #191 PR CI [47653500977](https://github.com/Fan6512/una-seller/actions/runs/47653500977)：Changed Files、Desktop Frontend、Go Backend、Browser Extension 均 SUCCESS。Go Backend 实际执行 gofmt、vet/test/build、P1 财务证据专项 PG17、Race、worker cancellation/DB guard、PG17 stop/restart/persistence。
- #191 Windows workflow [47653500992](https://github.com/Fan6512/una-seller/actions/runs/47653500992)：scope 与 previous-validation SUCCESS；生产环境审批、原生 Windows build 按 scope 跳过。
- merge push CI [47654808405](https://github.com/Fan6512/una-seller/actions/runs/47654808405) 的 Go Backend 首次被并发取消；单独重跑后仍在 Race 阶段被更高优先级 main CI 取消。不得记为 merge-push Go PASS。PR CI 已在与 squash merge 完全相同的 Git tree 上完整通过。
- merge 后的一次 docs-only push CI [47654897824](https://github.com/Fan6512/una-seller/actions/runs/47654897824) SUCCESS，但 Go Backend 因仅文档变更而 SKIPPED，不能将其记为新的 Go Backend PASS。

**制品要求：** 旧候选 `b7d9e3aa` 的 Artifact SHA256 `0af11dd2c320e62a4a0871f58b3b729506ed5c45234d74a0dd6fa45b9b415c1d` 不包含 #191，禁止用于本次发布。必须从本轮实际固定的最新 main SHA 重新构建并记录唯一 Artifact SHA256、`go version -m`、VCS revision、构建环境及干净源码证明。

相对生产 revision `c5dc0ffd`，当前固定业务范围共 **32 个 backend 文件，+6579 / -268**（包含测试）；迁移新增 0034、0035、0036，`migrations.go` 增加顺序注册。该 diff 是代码审查范围，不等于全部文件都在运行路径。

## 2. 上次准备回执与生产状态边界

2026-12-06 最近一份发布准备回执最后生产身份复核时间为 18:48:25，结论是 **PREDEPLOY_BLOCKED**，不是已经完成生产切换后的服务部署失败：

- 当时记录的生产 API 为旧 revision `c5dc0ffdd2a3ad5562d235b1fe8ccdb380e0957f`，进程 active、PID `1577834`、NRestarts=0；运行二进制 SHA256 `6fbdf40b83420f0fa8b311636866c6de0dd3b79aeae52c7ebf80e187789d9182`。
- 当时没有执行生产 `api migrate`、没有替换生产二进制、没有重启 API、没有改配置或生产业务数据。
- 旧候选 `b7d9e3aa` 只在生产主机 `/tmp` 暂存，没有安装到服务路径；它现已过期。
- 该快照早于 #191 合并，且距本文件编写已有数小时。所有生产身份、配置、迁移结构、任务和备份状态必须在未来维护窗口前重新只读核实；不得把上述 PID/hash/开关视为当前实时值。

## 3. 迁移链及不可逆边界

当前 `backend/migrations/migrations.go` 的 `migrations.Apply` 按顺序重放全部嵌入 SQL **0001–0036**；不是只执行 0034/0035/0036，也没有可依赖的逐版本 migration ledger。每个 SQL 文件依序执行，整个 0001–0036 链没有一个包住全部迁移的总事务；中途失败时，较早文件可能已经成功，必须检查实际结构后再决定重跑或恢复。

| 迁移 | 功能 | 部署验收 |
|---|---|---|
| 0034 | WB-06 `meli_import_identities`、唯一索引、复合 FK、RLS | 表、约束、索引、RLS 与授权边界正确；不得开放 anon/authenticated |
| 0035 | PUB-06A `scroll_id_updated_at`、`cursor_expiry_restarts` | timestamp nullable timestamptz；restart counter integer NOT NULL DEFAULT 0 且 CHECK >= 0；既有非空游标时间不可伪造 |
| 0036 | FIN-02A/02B 财务证据 finance-v2 | 四个 evidence 存储字段分别仅在精确匹配 V1 当前载荷或可证明的全图片键缺失载荷时改绑；其余未知/陈旧/混合历史保留原样 |

0036 的 SQL 会对含四类财务 evidence 的订单行执行 `FOR UPDATE`；重复 Apply 虽不应重写已迁移 evidence，仍会扫描并锁住相关行。只能在 API、Collector 及其他数据库写入者停止的维护窗口执行。

**0036 是前向迁移：** 它就地把可证明的 V1 evidence 改为 V2，没有安全反向 SQL。旧生产二进制 `c5dc0ffd` 的证据算法不含 `finance-v2`，不能直接读取迁移后的 V2 evidence；因此此前通用“恢复旧二进制即可回滚”的方案不再适用。

当前 `api migrate` 在 `backend/cmd/api/main.go` 中使用 15 秒总 Context 调用 `migrations.Apply`。设置 PostgreSQL `lock_timeout` / `statement_timeout` 不能延长 Go Context 的 15 秒硬上限。必须在最新生产备份恢复出的 PG17 隔离库上测量完整 0001–0036 两次执行耗时；若 15 秒内无法稳定完成，停止发布，先单独修复迁移命令超时/事务策略并重新 CI，不得在生产临时绕过超时。

## 4. 当前部署门禁

| 阶段 | 状态 | 放行条件 |
|---|---|---|
| DEPLOY-01 生产只读预检 | **PENDING** | 核实当前运行身份、unit/env 指纹、DB/锁/任务/队列/迁移结构、健康和容量；3–5 分钟轻量性能抽样尽力记录，缺少样本不阻断 |
| DEPLOY-02 固定 Linux Artifact | **REBUILD_REQUIRED** | 从本轮固定 main 用 Go 1.26.11、linux/amd64、CGO_ENABLED=0、GOAMD64=v1、trimpath、buildvcs=true 构建；记录并独立复核 SHA/buildinfo |
| DEPLOY-03 备份、恢复、完整迁移演练 | **PARTIAL / BLOCKED** | 新鲜加密 app-schema 备份；隔离 PG17 真实恢复；从恢复库完整执行 0001–0036 两次；核对旧表数据指纹、0034/0035 结构、0036 四字段证据变化及重复 Apply 不重写 |
| DEPLOY-04 最终安全复审 | **BLOCKED** | DEPLOY-01/02/03 强制安全项均 PASS；核对制品、数据、迁移及回滚证据，标记 PRODUCTION_DEPLOY_READY 后停止等待负责人批准 |
| DEPLOY-05 生产切换 | **NOT_RUN** | 仅在 DEPLOY-04 完成且负责人单独明确批准后执行 |
| DEPLOY-06 业务联合验收 | **NOT_RUN** | PUB-06A、WB-06 Phase 2A、FIN-02A/02B、OPS-05 按限定范围验证 |
| DEPLOY-07 T0/T+5/T+15/T+30/T+60/T+120 | **NOT_RUN** | 运行身份、健康、业务读回、队列、错误、容量与回滚门禁连续观察 |

### DEPLOY-01：生产只读预检（2026-12-06 负责人批准简化）

上次回执缺少过去60分钟 API/DB 耗时基线，仅作为历史事实保留。**取消固定60分钟性能基线的强制阻断门禁**；缺少合法会话性能样本、数据库P95或统计窗口不得单独阻断发布。真实健康异常、容量风险、权限错误、锁等待/长事务或无法核实生产身份仍是阻断项。

- 核实运行PID、磁盘与运行制品SHA、VCS revision、unit/env/egress/Nginx指纹、回环/公网健康及匿名鉴权边界。
- 只读检查PG17、连接容量、存储空间、锁/长事务、实际schema、任务/队列/租约及Collector自然运行状态。
- 有合法会话时做3–5分钟低频GET耗时抽样；若无会话或日志无样本，明确NOT_AVAILABLE，不伪造P95，不阻断。pg_stat_statements仅在可取得有效区间快照时记录支持的统计。
- 不修改生产Nginx/PostgreSQL/systemd/日志配置，不增加监控组件，不触发新任务或Provider调用。性能效果在部署后自然流量和T+120观察中继续验收。

### DEPLOY-02：制品

旧 `b7d9e3aa` Artifact 不得复用。新 Artifact 必须绑定本轮固定的最新 main SHA，在可信 Linux amd64 构建机干净检出后构建；核验 `vcs.modified=false`、revision 完全匹配、产物 SHA256 与独立副本一致。生产主机仅允许在另行批准后暂存；本阶段不覆盖 `/opt/una-seller/una-seller-api`。

### DEPLOY-03：备份与 PG17 隔离演练

1. 维护窗口前重新生成新鲜加密 `app` schema 备份，验证文件 SHA256、完整解密及 `pg_restore --list`；角色/成员/ACL 另存受保护快照。备份只覆盖 app schema，不冒充 Supabase 全实例/PITR 备份。
2. 将该备份恢复到独立 PG17（优先与生产相同 17.11 补丁版本），断开生产凭据后才允许执行恢复。
3. 用最新候选执行 `api migrate` 两次；记录每次耗时与退出码，必须稳定低于 15 秒 Context。设置保守 lock_timeout/statement_timeout；任何锁冲突、超时或部分失败都判 BLOCKED。
4. 比较迁移前后原有 38 张 app 表的行数和逐行规范化数据指纹；确认订单、人工确认、采购/打包成本、汇率、商品、已刊登缓存、任务和任务明细均保留。
5. 0034：核对身份表、复合外键、唯一索引、CHECK、RLS、无 anon/authenticated 授权。
6. 0035：核对两个列类型/默认值/约束；不伪造旧非空 scroll cursor 时间。
7. 0036：逐列统计四类 evidence 的 V1 精确匹配、可证明 V1-no-image、未知/陈旧/混合历史及迁移后 V2；只允许符合条件的 V1 改绑。比较四个 JSONB payload 除 evidence 外所有成员、金额、source、observed_at、packing_cost_cny、retry_unix、calculation 均未变化。第二次 Apply 验证不重写已迁移 payload（可用 xmin/内容指纹），同时记录其仍会获取行锁。
8. 用恢复前 V1 数据库单独验证旧二进制的回退读路径；OAuth/Auth 只能用隔离 mock 与虚构凭据，workers 全关闭，不访问生产 Provider。旧二进制不得针对已完成 0036 的 V2 数据库做“兼容回退”测试。

此前已有 PG17.6 隔离恢复与 0001–0035 两次重放、38 张原表保留的证据；#191 另有 PG17.6 独立专项测试。但**完整生产备份 + 最新 main + 0001–0036 两次重放**仍未完成，不能将分段证据拼接为整链 PASS。

### DEPLOY-04：最终安全复审

复用相同业务代码已取得的完整CI与独立复审证据，不重复已通过测试；重新校验实际固定SHA、Linux制品及备份恢复、完整迁移耗时、数据保护和恢复边界。仅在强制安全项全部PASS后标记 `PRODUCTION_DEPLOY_READY`，停止等待负责人单独批准生产部署。性能样本不足记录为非阻塞，缺失的实际安全证据不得标为PASS。

## 5. 获批后的生产切换顺序（本阶段不执行）

1. 维护窗口前最后一次只读核实生产进程、二进制、配置指纹、DB/锁、任务、队列及备份新鲜度；与审批基线任何不符立即停止。
2. 确认新的加密备份与独立恢复验证完成，保留旧二进制/配置/证书/egress/Nginx 的私有哈希快照。
3. 停止且只停止 `una-seller-api`，确认进程完全退出、没有 API/Collector/Worker 或其他残留写入者；在停写后建立并校验最终迁移前恢复点，确保包含之前准备备份后产生的全部业务数据。不能证明无写入或恢复点完整则停止。不动其他服务/容器，不改 Nginx。
4. 用最新固定 Artifact 和与现役服务相同的受保护环境配置执行显式 `api migrate`；不要把 DSN 放入命令行/日志，不要直接 `source` 未核实的 env 文件。
5. 迁移后只读验证 0034/0035/0036 结构与数据证据，确认 0036 完成后再安装并启动新二进制。失败时保持服务停止，不启动 V1 旧二进制。
6. 新服务启动后核验运行进程的 revision/buildinfo/SHA 与 Artifact 完全一致；环境文件、systemd unit、egress drop-in、Nginx 配置与审批基线一致。
7. 现有生产开关按最后批准的现场值原样保持：Webhook、compensation、listing worker、daily FX、billing Collector 不擅自改动；missed-feed replay 保持关闭。API 启动会自然启动已启用 Worker/Collector；Billing Collector 有启动即执行的自然轮次。**候选进程一旦启动，就必须假定 Worker/Collector 可能已发起 Provider 请求或写入数据库；T0 健康检查期间不再承诺可直接恢复旧二进制。** 不手动运行 billing probe、missed-feed replay，不创建新全量同步任务，不重复触发店铺初始化。
8. HTTP 冒烟只读：healthz 200、匿名 stores/collections 401、合法会话 GET stores/orders/order detail/products/operations-summary 成功；不执行订单/商品/刊登/采购/退款等写入。
9. 联合验收：通过自然补图或独立已批准的样本核对图片刷新不改变预计净回款/人工确认；真实金额变化 fail-closed 由隔离测试证明，不人为修改生产金额；记录迁移造成的一次 order revision 变化与 UI 409 刷新提示；观察 Collector 自然启动轮次与5分钟调度，不手动触发；确认 listing tasks/run 状态不回退、不重复、不新建全量任务；验证 WB-06 身份表权限边界。
10. 依次记录 T0、T+5、T+15、T+30、T+60、T+120。任一健康、5xx、鉴权、财务证据、任务/租约、数据完整性或容量门禁失败，立即停止后续验收并进入故障冻结流程。

## 6. 回滚边界（替代旧版“仅恢复旧二进制”方案）

- **0036 未执行：** 先确认 0034/0035 是否已提交。它们是追加式结构变更，不能仅凭 0036 未完成就假设数据库完全未变；核实无 V2 evidence 写入且旧版兼容后，才决定继续重跑或恢复旧服务。
- **迁移中失败：** 保持 API 停止；确认哪些前序迁移已提交、0036 是否提交。不得假设 0001–0036 整链事务回滚；先比对结构与 V1/V2 evidence 分布，再选择经隔离验证的继续重跑或恢复。若确认 0036 未提交且仅有 0034/0035 追加结构，旧二进制是否可启动仍须以隔离兼容验证及现场读回为准。
- **0036 已成功、候选进程尚未启动、且能证明无任何其他写入者：** 只有在负责人批准并完成备份恢复验证后，才可恢复迁移前 app 备份及配套角色/权限快照，核对 V1 evidence 后再启动旧版。
- **候选进程已经启动（即使 T0 尚未完成）：** 由于现有 Worker/Collector 开关可能让任务立即运行，必须假定已有 Provider 请求或数据库写入；除非只读证据能证明两者均为零，否则禁止恢复旧快照或启动 V1 旧二进制。不能证明时一律冻结写入并采用前向修复/单独审批的数据协调方案。
- **新版本已恢复任何写入：** 禁止恢复迁移前快照覆盖新订单/人工确认；禁止直接启动 V1 旧二进制；冻结写入，采用前向修复或单独审批的数据协调方案。
- 不执行 DROP 0034/0035、反向改签 V2 evidence、整库覆盖或无审批恢复。

## 7. 明确停止边界

本文件仅为发布准备与安全验收计划。当前没有生产切换授权；不得把本文件视为生产操作批准。DEPLOY-01/02/03 可在准备权限内一次性完成，无需逐项审批；DEPLOY-04 复审全部强制安全证据后才可登记 PRODUCTION_DEPLOY_READY 并申请生产切换授权。生产迁移、二进制替换、服务重启、Worker/Collector 开关变化、Nginx/数据库配置调整及真实平台写入均需另行明确批准。
