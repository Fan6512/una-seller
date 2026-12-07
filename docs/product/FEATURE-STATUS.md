# UNA Seller · 功能状态总台账

> **当前唯一状态入口** · 更新日期：2026-12-07（北京时间）
>
> 产品范围：Mercado Libre CBT 跨境运营 ERP。核心链路：商品采集 → 工作稿/产品箱 → AI 整理 → CBT 刊登 → 已刊登管理 → 订单、物流、售后与财务。Amazon 等平台主要作为采集来源。
>
> **状态统计：87 个固定功能 ID。** 当前状态与执行顺序只以本文件为准；重整前历史快照见 [2026-12-03 归档](FEATURE-STATUS-ARCHIVE-20261203.md) 和 [2026-11-30 归档](FEATURE-STATUS-ARCHIVE-20261130.md)。

## 0. 项目当前快照

| 项目 | 当前已核实状态 |
|---|---|
| 仓库 | [Fan6512/una-seller](https://github.com/Fan6512/una-seller) |
| 仓库可见性 | Public |
| 软件许可 | Proprietary Software，完全闭源专有许可；不授予一般开源使用权 |
| 版权权利人 | 范宾朋（FAN BINPENG） |
| 组织迁移 / Blacksmith | 负责人已决定暂不迁移，暂不接入 Blacksmith；继续使用个人仓库与现有 GitHub Actions |
| main | 当前主线已包含 #185（WB-06 Phase 2A，merge `50a2e915`）、#190（PUB-06A，merge `b7d9e3aa`）、#191（FIN-02A/02B，merge `53189b6d`），三项均**已部署、数据级验收通过、认证态/真实业务待验收**。#191 PR CI 47653500977 的完整 Go Backend PASS，且 PR HEAD 与 squash merge 的 Git tree 完全相同；Windows scope workflow 47653500992 SUCCESS。merge push CI 47654808405 的 Go Backend 两次因 main 并发优先级取消；一次 docs-only follow-up CI 47654897824 SUCCESS 但 Go Backend 按 scope SKIPPED，不冒充 main Go PASS。统一后端已部署固定候选 `f0b67f4f`，发布范围 #180/#183/#184/#185/#188/#190/#191；[runbook](../architecture/UNIFIED-BACKEND-DEPLOY-PREP-20261206.md) 为历史准备方案。开放 Draft（相关开发记录）：#179、#181、#186、#187、#156、#171；WB-06 #194 与 IMG-01A/B #197 已启动并行开发，均未合并。#177 Tag `desktop-test-v1.0.0-beta.1` 仍指向 `591051b9`，不移动、不覆盖现有签名制品。 |
| 最近已核实 CI | #185 PR CI 47635041013 与 Windows workflow 47635041019 SUCCESS，Squash Merge 50a2e915。#190 同步后 HEAD `e3e875fd` 的完整 CI [47636556135](https://github.com/Fan6512/una-seller/actions/runs/47636556135) 与 Windows workflow [47636556136](https://github.com/Fan6512/una-seller/actions/runs/47636556136) SUCCESS；Go全量、Race、PG17双迁移重复Apply、真实停库/重启/恢复及Desktop Frontend均PASS，Windows原生构建按scope跳过。 #190 最终审核 HEAD `aac114da` CI [47637238829](https://github.com/Fan6512/una-seller/actions/runs/47637238829)、Windows [47637238803](https://github.com/Fan6512/una-seller/actions/runs/47637238803) SUCCESS；合并后 main push CI 尚未取得最终证据，部署前需核对，不以文档 CI 替代业务回归。；#194 HEAD `2f5cc1b2` [CI 47736452711](https://github.com/Fan6512/una-seller/actions/runs/47736452711) SUCCESS，Go格式/Vet/Test/Build、Race、通用PG17停启步骤通过，不代表历史对账Worker恢复已验；#197 HEAD `aa13ab0f` [CI 47736810877](https://github.com/Fan6512/una-seller/actions/runs/47736810877) SUCCESS，两者Windows scope workflow SUCCESS。 |
| WH-03/WH-06 Hotfix Linux CI | [Run 46806370917](https://github.com/Fan6512/una-seller/actions/runs/46806370917) SUCCESS；固定源码 fdc32671，Artifact 15568793531，二进制 SHA 与本次 FIN-02A 部署前运行文件一致；当前生产身份见下行 |
| 生产后端 | 2026-12-06 23:33:22 北京时间部署 `f0b67f4f60c0a197073cebc5d689bd9dc29d5736`，Artifact SHA256 `8bf26aa6b26b4057ba1a9e6075239ec78b670b90bed232cb08a467708cd85c3d`；0001–0036 完整Apply 2.93s、退出0；38张原表完整（36不变+2预期变化），新增身份表单独统计。2026-12-07 01:33:23 T+120 PASS；六检查点运行身份一致、无重启、healthz 200/匿名401，网关5xx/429为0、无死信或过期租约。DEPLOY-06数据级PASS、认证态NOT_RUN；独立凭据维护事项待完成。独立只读复核39张app表、0034存在、0035两列存在。OTA HOLD。 |
| 桌面客户端 | V1.0.0-beta.1 已正式签名构建：Tag `desktop-test-v1.0.0-beta.1` → `591051b9`；Run 47474625154 SUCCESS；安装包 `Una-Seller_1.0.0-beta.1_x64-setup.exe`，SHA256 `4f62c356f5dc09c68add112e4b80e7265982b323c9353d60b2f74bee556da78a`。负责人本地验收确认 minisign 签名、`version:1.0.0-beta.1` trusted comment、公钥与仓库 `TAURI_UPDATER_PUBLIC_KEY` 一致，latest.json 与 .sig/资产哈希匹配。GitHub Release 为 Draft + Pre-release、未公开发布；因原 draft-release job 被上游 skipped，负责人按相同逻辑手工补齐 Draft。#178 已修复后续 tag push 的 job 条件；现有 Tag/签名制品不重打、不覆盖。V1.0 客户端已提供手动安装包，Windows GUI 与财务 API 联合验收由负责人进行；Beta OTA 当前 HOLD。 |
| 店铺与账号 | 2026-12-03 生产只读盘点：2 个 UNA Seller 内部 owner、4 条 connected/verified CBT 店铺连接，每条 5 个站点映射；其中 3 家纳入本轮官方授权 scopes 核验，另 1 家仅确认连接状态；不据此推断全部为 UP 店 |
| 近期 PR | #185（仅 WB-06 Phase 2A）、#190（PUB-06A 游标生命周期）、#191（FIN-02A/02B 图片/财务证据解耦）均已 Squash Merge，已部署、数据级验收通过、认证态/真实业务待验收；#180、#182、#183、#184、#188 也已合并。#179 AI-03、#181订单详情、#186同步进度、#187后台任务胶囊仍Draft；#156与#171仍Draft。；#194/#197 为负责人批准的并行开发 Draft。 |
| CI 门禁 | #185 已合并（PR CI 47635041013、Windows 47635041019 SUCCESS）；#190 同步业务HEAD `e3e875fd` 完整CI [47636556135](https://github.com/Fan6512/una-seller/actions/runs/47636556135) 与Windows [47636556136](https://github.com/Fan6512/una-seller/actions/runs/47636556136) SUCCESS，包含Go全量/Build、Race、PG17停库重启及恢复；最终审核HEAD `aac114da` CI 47637238829、Windows 47637238803 SUCCESS，已合并；main push CI 待核。#178 artifact action Node.js 24升级等既有维护项继续单独跟踪。 |

**生产部署边界：DEPLOYED_WITH_ACCEPTANCE_WARNINGS。** DEPLOY-05、0034–0036、生产数据完整性及DEPLOY-07 T+120均PASS；DEPLOY-06认证态业务与自然事件验收仍待执行，独立凭据维护尚待完成。0036为finance-v2前向迁移；新版本已恢复写入，禁止直接启动V1旧二进制或以迁移前快照覆盖新数据。任何后续维护单独确认，既有功能开关、首次全量同步显式点击、OTA HOLD及P2/P3暂缓边界不变。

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

**UNA Design System V1.0 / DS-01（2026-12-06 负责人确认）：** 设计讨论完成，正式规范 [UNA-DESIGN-SYSTEM-V1.0](UNA-DESIGN-SYSTEM-V1.0.md) 与 [AI 开发约束](../../AGENTS.md) 已由 [#192](https://github.com/Fan6512/una-seller/pull/192) 完成独立复审、4项P2收尾及 Squash Merge（`a3895937`）；DS-01 文档治理限定范围完成。未改变任何业务代码、生产状态或签名制品。DS-02客户端只读审计 → DS-03 Token → DS-04公共组件/UI Lab → DS-05 App Shell → DS-06业务页面 → DS-07经营可视化 → DS-08图片编辑器 → DS-09联合验收，均需逐阶段批准；现有业务ID继续跟踪，DS-02–09为专项实施包而非重复功能ID。负责人2026-12-07批准#193、#195按顺序Squash Merge及DS-03B实施；DS-02 [#193](https://github.com/Fan6512/una-seller/pull/193) 合并 `82193b3a`，[审计报告](../architecture/DS-02-DESKTOP-DESIGN-AUDIT-20261207.md) 固定基线101/101路径（2锁文件仅元数据）静态设计范围收口，非持续覆盖/GUI验收；DS-03A [#195](https://github.com/Fan6512/una-seller/pull/195) 合并 `bfa93d99`，最终HEAD `867421a7`，45语义Token、11份CSS检测、订单状态仅展示层调整，CI 47730025707/job 146338501151真实90/90前端测试与TypeScript/Vite构建PASS；两PR的Ready后Windows 47731694918/47731699872均SUCCESS，原生构建跳过。DS-03A开发完成、已合并，GUI/DPI/性能待验收；DS-03B [#196](https://github.com/Fan6512/una-seller/pull/196) 已 Squash Merge（`c34e6f5f`），最终HEAD `8bcb32aa`，两轮5项审核问题闭环；CI 47735345150/job 146354024719 实际96/96前端测试、85组自动图标渲染、动效异常行为测试与TypeScript/Vite构建PASS；Windows 47735345173及Ready后47736233390均SUCCESS，原生构建跳过。DS-03基础视觉开发已收口，GUI/DPI/性能NOT_RUN；负责人批准DS-04公共组件/UI Lab实施；DS-04A [#198](https://github.com/Fan6512/una-seller/pull/198) 已 Squash Merge（`c41ee526`），最终HEAD `c5bba1af`，8类原生控件、独立UI Lab及账号设置8按钮迁移，两轮6项审核问题闭环；CI 47739168123/job 146366204085 实际104/104前端测试、8/8组件测试、108路径、TypeScript/Vite构建及UI Lab产物排除PASS，Go Backend/PG17/Race/MV3 SUCCESS；Windows 47739168091 SUCCESS，Ready后47740067338实际签名NSIS构建及隔离smoke制品上传PASS，正式Release跳过。DS-04A开发收口，原生GUI/DPI/IME/读屏/性能NOT_RUN；负责人批准DS-04B IconButton、Tooltip、Tabs、SegmentedControl、Dialog及焦点管理/UI Lab实施，P1按需组件尚未实施，DS-05–09仍待逐阶段批准；不抢占既定生产部署/财务验收和开放业务PR，不移动Beta Tag、不重签、不解除OTA HOLD。

**#182 生产 Nginx 路由修复（12-05）：** 固定 HEAD `5f8b386b` 已于15:32:52 Squash Merge为 `96788203`，15:33:39仅向实际 mkd HTTPS server 增补已审核 product-groups 路由；备份、SHA256、nginx -t及reload通过。T0/T5/T15各38项公网检查通过：集合/子路由匿名401、合法Tauri预检204/CORS正确、非法Origin403无授权CORS、相似路径404，原products/stores/collections/healthz正常。Go API PID/启动/重启次数、BPF有效挂载和其他Nginx配置保持；两店10个原任务ID未变，处理量1944→2344，dead/expired为0；未重启API、写DB、调Worker、触发Collector、改出口隔离或构建/发布客户端。**路由部署与安全验收PASS，合法会话同款组列表及GUI创建/添加/转出等真实业务仍待客户端验收**，不提前关闭WB-04/OTA HOLD。见[部署回执](../architecture/NGINX-PR182-DEPLOY-20261205.md)。

**V1.0 生产只读专项诊断与后续修复（12-05 13:09–15:13，北京时间）：** 初始诊断确认生产 Nginx 缺少 product-groups 代理；该问题已由 #182 合并并完成生产 reload，T0/T5/T15 各38项路由/CORS/安全边界检查 PASS，原诊断中“待生产修复”的状态不再适用。同期订单手动同步21次200/2次499、商品后台同步启动2次202、任务聚合轮询2974次200/1次503；14:07:47 任务轮询/图片刷新/标题翻译共同出现503，根因未定，缺阶段耗时/错误码，不将499定为超时。PUB-06A 15:12:10 历史快照为18611 discovered、1275 saved、134 partial、17202 pending，200.25s处理87条、26.07/min；固定等待1.25s约54%，DB往返约59ms/次，完整保存约12次往返（模型估算），官方RTT未实测。随后 #182 部署观察中两店原任务处理量1944→2344，dead/expired为0；这不是全量扫描完成证明。**#183 商品同步吞吐优化** 最新 HEAD `7df7982a` 的 PR CI 47501295860 与 Windows workflow 47501295823 SUCCESS，仍 Draft、分支基于较早 main，待同步主线、最终独立复审及本地/生产性能验收；未部署。FIN-02A 15:13 历史只读快照记载 due76（47首次、25 done证据变化、4 review证据变化）、8 scopes；该数字不是当前队列值。**#184/#188 代码开发已完成并合并**：#184 `bbb1027a` 完成跨 scope 公平调度与失败隔离；#188 `1260550d` 完成5分钟正常调度、独立2小时真实失败退避、15秒剩余预算保护、deferred 聚合结果及文档/测试。二者均尚未进入生产 `c5dc0ffd`，待统一后端候选与单独部署审批。18笔历史拒绝细因仍无法逐笔还原（16笔无账单快照、2笔缺最终关系证据），不得放宽财务门禁。#181 订单详情 PR 当前仍 Draft：首批静态履约说明移除/费用归属提示等代码待验，最新 CI 47491798052 FAILURE、Windows workflow 47491798063 SUCCESS、分支基于较早 main；财务卡布局搬移与重复字段整合尚未闭环。

**V1.0 后端最终观察（2026-12-05，北京时间）：** 上传报告 `V1-BACKEND-FINAL-OBSERVATION-20261205.md`（14:22:20 生成）结论 `FINAL_RUNTIME_PASS_LIMITED_ACCEPTANCE`；固定候选 `c5dc0ffd`，T120 14:21:10，`PASS_WITH_T0_DETAIL_DELAY`，未回滚。122 个样本，Webhook jobs 峰值11、listing tasks 峰值5、死信/过期租约/锁等待/长事务峰值均0、数据库总连接峰值20/60；内外健康200、匿名 stores/collections 401、BPF ingress/egress 附着、Worker=1，负责人复核配置无漂移、重启次数0。T0 完整采样延迟105.6秒，单独保留即时健康/BPF/容量证据。14:21:55 自然 Billing targets=4/done=3/review=1/deferred=0/retries=0；不是全量财务验收。Webhook 专属日志 400=3681（另8条未到上游）、503=845（marketplace_items disabled）、499=246、408=8、200=9；不是所有 API 状态统计，未批准启用其他主题。报告生成时正式财务 API NOT_RUN；后续负责人截图已证明指定订单预计利润限定范围 PASS（见实机验收补充），不得倒改历史报告。真实 Bearer 财务接口读回、OPS-05、同款组故障、GitHub 资产连通及真实 OTA 尚待核验，Beta OTA 继续 HOLD。

**V1.0 实机验收补充（12-05，北京时间，生产只读快照14:54–14:55）：** 负责人截图与DB指定订单 `2000019697477114` 的USD 7.90、shipment_membership_unknown、observed_at 2026-12-04 10:08一致，固定汇率6.6、采购16.8、打包2、预计利润33.34、利润率63.9% GUI限定范围PASS；不确认实际到账，正式API原始响应及OPS-05仍待验。219单/203 paid、101 estimates、119 attempts（101 done/18 review），paid未尝试84；人工预计及核实订单净收益均0。两个用户显式全店同步run已存在，10子任务、4个空站点完成；14:55:10历史样本为877 saved/88 partial/17646 pending，之后15:12快照为1409/18611（含134 partial），#182 T0/T5/T15期间处理量1944→2344；这些是分时快照，不代表当前剩余队列。近2h订单209/219更新；Webhook jobs/dead/expired=0，入队539订单/173物流，平均receipt→enqueue 1.23/0.75s（非端到端延迟）。0031 pricing表、0032 group/member表、0033索引已只读确认存在，但完整 migration ledger仍待核对。财务重复面板及订单详情布局由 #181 跟进；#181仍Draft，首批代码未完成最终验收。WB-04 Nginx分组路由已由 #182生产修复并通过T0/T5/T15；合法会话列表及GUI业务仍待验。WB-06 #180阶段1已合并，阶段2A当时由Draft #185推进（现已合并，待生产验收）。保持OTA HOLD，不重构建Beta，不写生产。

**PUB-06A 生产最新只读复核（2026-12-06 02:58:07，北京时间）：** 直接查询生产 Supabase PostgreSQL 17.11，两个显式触发的全站点父 run 共10个子任务，10/10 `completed`、`scan_complete=true`，18,611条商品均已从扫描清单进入处理终态；14,587条 `saved`、4,024条 `partial`（HTTP 206）、0条 `pending`/`skipped`。所有任务失败计数、扫描重启、不完整扫描重试均为0，无活跃租约；最后一个子任务于02:24:09完成。4,024条partial全部保留详情JSON且`detail_unavailable_at`为0，但仍按partial计数；其中3,823条集中在 `CNLUOYANGJINYAOWANGLUOK`，尤其MLB 2,228条。当前缓存表18,868条，另含其他历史店铺257条。**扫描枚举完成，不等于所有详情完整保存；此为02:58历史快照，后续42条分层诊断及剩余风险见 P1 · PUB-06A，不要求先批量补取。**

**并行推进（负责人 2026-12-05 确认）：** V1.0.0-beta.1 固定签名制品供负责人手动安装及实机验收；新功能开发不等待 GUI/T+120 全部收口，优先 AI-03，再按依赖推进 WB-06、PUB-08 等。验收发现的问题集中登记，独立修复，不随每个问题重构建 Beta；阻断性缺陷优先处理。Beta 公开发布/OTA 仍 HOLD，须满足原财务 API、核心 GUI、安全及 OTA 连通性门槛；不移动现有 Tag、不覆盖签名制品。T+120 最终观察报告已取得并确认限定运行 PASS；0031/0032/0033 表及索引存在，完整生产迁移回执仍待核验。Node.js 20 artifact Action 升级单独维护，当前不重构建、不重签名。

### P0 · V1.0 实机验收 + FIN-02A / FIN-02B / OPS-05 财务联合验收

目标：以同一批真实订单核对 Seller Center 净回款、采购/打包成本、订单日固定汇率、订单利润及运营中心每日销售额。账单估算不冒充实际回款；共享 Pack/Shipment 费用没有可靠官方归属证据时，不得分摊。
- **FIN-02A 账单证据与调度代码：** #162（`57566fcd`）账单证据一致性修复已包含在生产候选 `c5dc0ffd` 并部署，T+60运行检查PASS。#184（合并 `bbb1027a`）与#188（合并 `1260550d`）现已完成代码开发、独立复审及Squash Merge；PR CI分别为47505091887、47507216649，Windows workflow分别为47505915678、47507216687，均SUCCESS，#188合并后main CI 47507666483 SUCCESS。合并代码合同为5分钟正常到期检查、跨scope公平选取、每轮全局最多10单、2分钟pass预算、开始新请求前15秒保护；真实Provider失败/429保留2小时退避，未发送本地中断不消耗attempt。**#184/#188 已随 `f0b67f4f` 生产部署；Collector自然轮次及上游429退避观察PASS，完整节律与认证态财务API待验。** 指定订单 `2000019697477114` 的USD 7.90仍为V3 billing estimate，带 `shipment_membership_unknown` 风险；预计利润¥33.34已通过负责人GUI截图和DB只读交叉核对，限定范围PASS；正式Bearer API读回、覆盖率、人工预计净额确认及实际结算仍待验。#154 Pack/Shipment诊断限定范围PASS，但完整群组费用归属仍BLOCKED；共享费用不得自动分摊。

- **生产版本与开关：** 后端固定候选 `c5dc0ffd` 已生产部署，AI egress drop-in 已安装；T+60 PASS、T+120 PASS_WITH_T0_DETAIL_DELAY。商品同步 Worker 已启用，两个负责人手动触发的全店全站点扫描正在运行，完整性和吞吐量仍待验收。T0 采样延迟 106 秒已记录，不回写为准点。0028/0029 对应 Worker schema 已进入生产；0031/0032/0033 的 migration ledger 逐项核对仍需从部署报告确认。
- **生产只读快照（2026-12-03 18:36，北京时间）：** app.meli_orders 共 138 单、126 单 paid；按 V3 当前 SQL 条件可采集 92 单、分属 8 个有效 scope（MLB 52 单/4 scope，MLM 40 单/4 scope）。V3 attempt 10：9 done、1 review、0 deferred；已生成 9 笔估算，另有 82 笔尚未尝试。9 笔估算全部带 shipment_membership_unknown，不能视为无风险确认净回款。唯一 review 为 estimate_gate_rejected，数据库只保存固定原因及 evidence hash，未保存具体子门禁，不能推断失败细节。
- **采集节律与队列位置（#159 历史生产观察，2小时周期）：**
- **#159 Collector 竞争修复（历史生产版本）：**
- **#184/#188 当前 FIN-02A 代码状态：** #184 将采集从单 scope 饥饿改为跨 scope 公平调度，并修复 provider failure 的 scope 隔离；#188 将正常 due-work 周期改为5分钟（首次定时轮次启动+5分钟+37秒），保持每轮全局10单、2分钟预算、共享请求门禁与429 Retry-After。真实请求失败、已发送请求超时、429及不确定崩溃仍持久化2小时退避；明确未发送的本地 busy/中断退款attempt并在下一正常周期重排。开始新的 Billing group 或 relation 请求前剩余不足15秒则延后，不预扣、不发送。新增 `deferred` 聚合结果；架构文档已同步。**#184/#188 已随 `f0b67f4f` 部署。** 自然轮次与429退避观察通过；后续验收真实吞吐、429、前台延迟、DB查询耗时及财务证据覆盖。
- **财务覆盖：** 生产订单数最新只读快照为 147；当前 53 笔估算全部带 `shipment_membership_unknown`，09:53:48 只读快照为 147 单、135 paid、59 attempts（53 done、6 review）、53 estimates；147/147 有固定汇率，采购及打包费各 1 单，完整估算输入 1 单；人工预计净额及实际结算确认各 0。带风险合格估算可计算预计利润，不是实际到账。
- **指定订单 2000019697477114：** 当前生产库确认采购 ¥16.80、打包 ¥2.00、订单日固定汇率 6.6。该单已在 2026-12-04 09:22:23（北京时间）自然生成 V3 estimate：state=done、USD 7.90、algorithm=3，billing/relation durable attempts 各 1；但仍有 `shipment_membership_unknown` 风险，Shipment HTTP 401、官方 shipment membership 不可用。`expected_profit_confirmation` 与 `order_profit_confirmation` 均为空，因此这只是预计净回款估算，不是人工确认或实际结算。09:54:23 只读复核 evidence hash 一致、授权映射匹配且唯一、本地 Pack/Shipment 各 1，计算摘要存在但未独立重算 Go 摘要；按现役源码允许的带风险估算利润口径，复算 ¥33.34。预期 GET reason=ready_estimate、profit.kind=billing_estimate，待正式用户会话 GET/GUI 验收；释放状态 pending，不确认实际到账。Seller Center USD 7.90 的证据及操作授权已由负责人提供，无需重复索要截图或金额；正式 API 确认尚未执行，不得用管理员 SQL 绕过正式 API。
- **FIN-02B：** 后端利润 API 与迁移 0026 已部署；V1.0.0-beta.1 正式签名安装包已生成，含 `OrderActualProfitPanel`。当前待手动安装后的真实用户会话 API/GUI 验收。指定订单 USD 7.90 仍是预计净回款估算，shipment membership 风险、人工预计净额确认与实际结算确认状态均须按 API 读回，不得将估算冒充实际到账。
- **OPS-05：** 销售额/利润后端接线随候选 `c5dc0ffd` 部署；V1.0 客户端已有指标展示代码。operations-summary 带 Bearer 正式 API 与运营首页 GUI 读回仍 NOT_RUN；验证北京时间订单创建日、店铺/站点范围、销售纳入数及利润覆盖。未知利润不得按 0 展示，无订单日显示“—”。
- **联合验收完成条件：** 先手动安装 V1.0 Beta，核对同一批订单的 Seller Center 净额来源、采购/打包成本、固定汇率、预计利润及首页日汇总；账单估算/人工确认预计/实际结算必须分开。T+60 已通过可开始 GUI 验收，T+120 改为后台观察，不阻断测试；GitHub 资产连通性与 OTA 另设放行门槛。共享 Pack/Shipment 费用归属不明不得分摊。

### P1 · ORD-03 订单状态与发货 SLA 专项验收

- #137 已部署；生产七态统计及两笔待发货订单 SLA 落库已有 PASS。
- 继续验证真实 404/非法响应退避、异常隔离，以及带有效会话的筛选 API/HTTP/Windows GUI；不能以七态统计通过代替全部 SLA 场景验收。

### P1 · PUB-06A 全店全站点商品初始化同步（既有实现已合并；游标生命周期修复开发完成、已合并、待生产验收）

目标：新绑定店铺只需点击一次「全店全站点初始化同步」；服务端创建父任务，并为全部已验证站点/物流范围建立独立子任务；关闭客户端后服务器继续，重新打开后恢复父/子任务进度。

- Issue：[ #140](https://github.com/Fan6512/una-seller/issues/140)；PR：[ #141](https://github.com/Fan6512/una-seller/pull/141)；吞吐优化 PR：[ #183](https://github.com/Fan6512/una-seller/pull/183)，已合并。
- PR #141 于 2026-12-01 Squash Merge（2efbf986f197b2b3bfc3d2030a05420632749b57）；#149、#150、#152 均已合并，#152（f69f9c86）补齐父任务 → 多站点子任务 → Scan → 详情保存 → ListPublished 读回的 PG17 集成测试，包含空站点。
- Linux/PG17 集成、1025 ID 场景和真实只读扫描已有证据；ZYC 5/5 范围、285 个唯一 ID、13 页、0 重复，两次结果一致。
- **生产部署与 Worker：** 固定候选 `c5dc0ffd` 已部署；0028/0029对应任务表及Worker已启用。负责人已显式启动两个店铺的全店全站点初始化，禁止后台自行创建全量任务。2026-12-06 02:58:07（北京时间）生产 PostgreSQL 17.11 只读快照：2 个父 run、10 个站点/物流子任务，10/10 `completed` 且 `scan_complete=true`；18,611 discovered，14,587 saved，4,024 partial，0 pending/ skipped；无活跃租约、失败、扫描重启或不完整扫描重试。两个店铺分别为 6,925（6,724 saved / 201 partial）和 11,686（7,863 saved / 3,823 partial）；MLC/MCO 两站点两店均为 0 商品。已刊登缓存表 18,868 条，其中另有 ZYC 207 条、CNYIWU 50 条历史缓存；全部有详情 JSON，`detail_unavailable_at` 为0。`partial` 是官方详情请求返回 HTTP 206 后写入的明确状态，不等于404/详情不可用；代码会在存在旧缓存时合并部分响应，但这些记录已计为 processed，不在本轮 pending 队列中，当前任务不会自行再次拉取。**全量扫描枚举与终页已完成，但不能把 4,024 条 partial 计为完整保存。** #183 吞吐优化已 Squash Merge：PR HEAD `d7c21254`、merge commit `a2a98d69`；PR CI [47520216365](https://github.com/Fan6512/una-seller/actions/runs/47520216365)、Windows workflow [47555737087](https://github.com/Fan6512/una-seller/actions/runs/47555737087)、合并后 main CI [47555828575](https://github.com/Fan6512/una-seller/actions/runs/47555828575) 均 SUCCESS。#183 限定为单 API 进程最多两个不同 scope worker、共享最多2个在途请求/每秒一个请求起始节拍/429 Retry-After 冷却、减少固定等待与重复 DB 往返、补脱敏阶段耗时；不新增 Worker 进程或迁移，也不改变206处理规则。**开发完成、已合并、待生产验收；#183 尚未部署，生产仍运行 `c5dc0ffd`。**
- **验收重点：** 全部10个子任务的扫描终页、reported_total 与 discovered 对齐，扫描阶段已PASS；206 侧已完成 42 条分层只读诊断（2026-12-06，30×206 / 12×200，无重试无失败），当前样本未发现 206 合并数据丢失，结论 `206_LOGIC_PASS`，范围仅限生产 `c5dc0ffd` 的 30 条 206 样本与 25 个跟踪字段，不等于 4,024 条已逐条验证；平台为何返回 206 的触发原因仍未定因，剩余 3,994 条未抽样 partial 保持原状态，不自动补扫、不批量补取、不改写为 saved。同时完成 Ding 实际进度展示、关闭客户端后后台继续、重开后恢复和重复点击幂等的真实 GUI 验收。#183 的吞吐提升只有在独立批准部署后才能进行生产性能对比；它不自动修复或重试已完成任务中的 partial 项。T+120后台观察不替代这些验收。
- **游标生命周期与取消恢复（PR #190，O1–O4代码实现及独立复审通过；迁移顺序/PG17联合回归PASS）：** 业务实现覆盖独立 scroll_id_updated_at、3分钟游标过期阈值、同一scroll_id连续翻页不续期、第三次过期进入 needs_review（cursor_expiry_restarts）、保留已发现ID与详情；未发送请求遇共享429冷却时保留游标/出生时间/reported_total，短冷却后继续，长冷却到期由claim stale gate统一计入预算。PG17/HTTP回归覆盖缺列/错类型/NOT NULL、0035重复Apply xmin不变、连续三页、210秒Retry-After、双scope三轮600秒共享冷却、短冷却续页、停库重启与租约fencing。#185已将0034合并至main 50a2e915；#190同步提交 e3e875fd 后，migrations.go中0034 embed/Apply与0035 embed/Apply各出现一次，且0034在前。同步业务HEAD CI [47636556135](https://github.com/Fan6512/una-seller/actions/runs/47636556135) SUCCESS：Go全量测试/Build、Race（internal/meli 98.659s）、Worker取消/DB守卫、PG17双迁移重复Apply、PostgreSQL 17.12真实停库/重启/数据恢复、Desktop Frontend均PASS；Windows workflow [47636556136](https://github.com/Fan6512/una-seller/actions/runs/47636556136) SUCCESS（原生构建按scope跳过）。最终审核HEAD `aac114da` CI 47637238829、Windows 47637238803 SUCCESS，负责人批准 Squash Merge `b7d9e3aa`。**已部署、结构及历史任务数据验收通过。** 0034/0035已应用生产；活跃游标/双scope自然任务待实机验证，大scope完整枚举能力仍独立待核官方分页及吞吐，不宣称本修复保证所有大scope收敛。

**数据完整性待办（归属 PUB-06A/B 与 PUB-06 范围，不新增一级功能 ID，当前不改业务代码）：**

1. **商品详情 sub_status 投影完整性审计（PUB-06 状态识别 / PUB-06B 主题覆盖）。** 现状证据：`listingDetail` 没有 `sub_status` 字段，平台 30/30 返回的该键在 `json.Unmarshal` 阶段即被丢弃；`status_notifications.go` 另有独立 `SubStatus` 解析并写入 `app.meli_item_notifications`（`0017` 定义 `sub_status text NOT NULL DEFAULT '' CHECK(length<=160)`），其 `COALESCE` 语义正确区分"缺失/null 保留旧值"与"显式空数组清空"；但本地生产 `MELI_WEBHOOK_TOPICS` 仅为 orders/shipments/claims，`marketplace_items` 未在本地配置，官方应用级订阅状态 NOT_VERIFIED（本地配置不等于官方订阅结论）；该表 0 行、0 店铺、从未写入，`meli_notification_jobs` 亦为 0 行，且全仓无任何代码读取 `sub_status`（`operations_summary.go` 只读 `n.status`/`n.item_id`）。目标：明确 `meli_published_listings.details` 与 `meli_item_notifications` 的数据职责；确认已刊登商品筛选、状态展示、运营异常识别是否需要统一读取 sub_status；评估两条投影的关联键与更新时间一致性。约束：不重复创建字段、表或迁移；在明确实际消费者与数据覆盖前不修改业务代码。依赖：是否订阅 `marketplace_items` 属官方订阅变更，需单独批准；覆盖结论需真实通知样本。
2. **Partial Listing 字段级安全合并（PUB-06A 详情保存 / PUB-06B 部分响应合并）。** 范围：`pictures`、`attributes`、`variations`、`price`、`available_quantity`、`currency_id`。现状：六者均为 `json.RawMessage`，无空值保护，空数组/0/空串会作为显式值写入；本次 42 条中该路径未被触发（`variations=[]` 出现 19 次，但库内同为 `[]`），**当前没有任何生产已发生覆盖的证据**，不得描述为已发生故障。必须覆盖的测试矩阵：字段缺失→旧有效值保留；JSON null→旧有效值保留；空数组→区分真实清空与不完整响应；数值 0→区分真实库存/价格更新与不完整响应；空字符串→区分合法清空与不完整响应；有效新值→正确更新。设计原则：不允许不完整响应意外清空旧有效数据；不允许为保护旧数据而禁止真实业务清空；必须明确响应完整性证据与字段更新语义；PG17 集成测试与字段级单元测试均需覆盖。依赖：需先定义"响应完整性证据"，与上一条 sub_status 审计结论相关。

### P2 · 商品工作台 V2.2（阶段0审计完成；阶段1/2代码已合并，生产迁移需逐项核对；AI-CORE已部署；AI-03开发中；WB-06阶段1已合并、阶段2A已迁移未接线；M1/M3并行开发中）

- **审计基线：** 阶段0报告随 #158 合并；阶段1 PR #160、阶段2 WB-04 PR #161 已合并；AI-CORE #163/#165 已合并并随固定后端候选 `c5dc0ffd` 部署。客户端 #167–#170/#172–#174 已合并并随 V1.0.0-beta.1 签名包进入待实机验收。WB-06 阶段1 #180 已合并；阶段2A PR #185 已建立 owner/merchant 级持久化身份、别名认领、历史迁移证明及事务防重基础，Draft 审核 HEAD `ddb11ed4` 已完成代码复审（Approve），Linux/PG17 全量及 Race CI 47611583876、Windows workflow 47611583887 SUCCESS（原生构建按范围跳过）；最终HEAD `178846c5` CI 47635041013、Windows 47635041019 SUCCESS，已 Squash Merge `50a2e915`。**仅Phase 2A已部署、结构验收通过、真实导入未接线**；0034已应用生产，身份表0行（部署回执限定快照），整个WB-06仍未完成；新路线如下。
- **历史 Phase 2B 首批门禁（2026-12-06；保留原安全约束，执行顺序由下述M1–M8替代）：**
  - **O1（P1）历史迁移与当前 Family 成员演变：** 区分历史已验证映射与当前官方完整成员集合；覆盖新增/移除 SKU（含历史2、当前3及反向场景），对不一致/过期证据明确重新读取、有限重试或人工复核；禁止仅放宽成员相等或别名所有权检查、禁止静默合并。以当前验证成员确定导入 SKU，保留可靠历史身份；PG17/HTTP 回归验证正反顺序、冲突拒绝与不覆盖既有 OwnProduct。
  - **O2（P2）数据库身份冲突错误归一化：** 先验证正常商户行锁内是否可达跨 kind 竞态；仅将相关 `meli_import_cbt_root_idx` 的 SQLSTATE 23505 转为 `ErrImportIdentityConflict`，不吞其他数据库错误；验证 DB 约束仍生效、并发/回滚无部分商品或身份写入。
  - **O3（P1）授权与证据绑定：** 将来源商户、授权 marketplaces/site/child seller、官方当前及历史读取证据、观测时间/时效与授权快照绑定，事务写入前复核；对缺证据、越权站点、授权变化、过期证据 fail closed。补越权和授权撤销/变化回归，禁止未完成门禁就接入真实导入 caller、公开路由或实际写入。
  - 保留身份冲突、授权、时效、完整成员门禁；先做受控纵向验收再开放完整入口，不扩大 #185、不得据此标记整个 WB-06 完成。

#### WB-06 商品复制新路线（2026-12-07 负责人批准；M1–M8为现行交付顺序）

**产品定义：** 从当前 UNA Seller owner 已绑定且授权的来源店读取商品，一次性复制到账号级产品库，独立 OwnProduct、SKU 与图片引用；不创建目标店商品、不自动刊登、不持续同步来源。加入产品库时间为真实服务端创建时间（数据库UTC、界面北京时间），编辑不改变。用户可随后复用同一个 OwnProduct 逐店逐站点主动确认刊登；目标价格、库存、采购成本、打包费不得照搬来源，遵守工作台既有独立定价规则。来源价格仅供参考。订单、评价和问答不复制。

| 里程碑 | 交付与退出门禁 | 状态 |
|---|---|---|
| M1 | #194 后台历史对账重构：持久化根任务、独立正向身份归并、租约fencing、429/重启续跑、最终一致性与授权复核；超过单轮预算仍推进，新增/删除根及冲突有回归，不丢SKU。 | 开发中，队列底座已提交；O1尚未闭合 |
| M2 | 提前真实只读探针：经负责人单独授权，选择1个Legacy及1个2–3 SKU的UP Family，覆盖MX/BR、permalink、描述locale、类目、包装、图片、官方身份及206/429；记录脱敏响应、GET次数/字节/耗时与差异，禁止生产写入、上传或刊登。可与M1/M3并行，不等待全套设施。 | 待授权/验收 |
| M3 | #197 IMG-01A/B最小图片闭环：私有COS/S3、独立原图、校验/读回、同owner引用、单图重试；源失效后仍可读。必要安全校验提前，完整秒传/缩略图/采集箱持久化/清理（IMG-01C/D/E）后置。 | 开发中，资产模型及原图校验已提交 |
| M4 | 单商品受控异步任务与dev-only入口：官方数据读取、字段及SKU转换、封存最终证据，短事务原子写OwnProduct/SKU/图片pending引用/身份；无事务内网络。独立图片异步准备、可编辑但必要图片未ready不可刊登；授权撤销/过期、网络中断、部分图失败均有明确状态与重试。实际业务写入另行授权。 | 待开发 |
| M5 | 跨站点防重、显式副本幂等及客户端入口/Ding：MX→BR、BR→MX均只生成1件；并发/重复点击复用原商品且不覆盖编辑/加入时间；显式副本仅相同请求生成1份，记录来源、不抢canonical身份；跨merchant相似仅提示。先内部验证20 SKU/2站点（不是正式限制，禁止截断），HTTP/UI/失败模式及权限通过后再开放受控入口。 | 待开发 |
| M6 | 大Family与批量复制：100 SKU本地目标、完整多站点成员分段读取、持久化检查点/恢复、不遗漏不重复，官方上限以证据为准；批量逐项结果、失败项重试及GTIN等强证据疑似重复提示。不得用提高单轮GET上限替代可恢复路径；完成后再开放完整功能。 | 待开发 |
| M7 | 目标店铺刊登handoff：复用PUB-05A；验证同一产品分别给两个目标店独立确认类目/价格/库存/图片，授权IMG-01/CBT-02后上传独立原图获取目标seller有效Picture ID并真实刊登；A不误发B，超时未知先核实，不重复创建。 | 待开发/官方写入另行授权 |
| M8 | PUB-08 同店多站点隔离：当前0022活动索引仅(owner_user_id,own_product_id,store_id)，没有site_id；站点级attempt、成功站点不重复创建、独立记录/重试。M7只允许逐店单站点确认，不绕过约束。 | 待开发 |

**M1 技术约束（关键）：** #194早期全量同步读取所有未解析Legacy根，每个未迁移根至少2 GET、双SKU已迁移根在审查fixture中额外16 GET；后续内存分页32/页、512根枚举上限、700 GET总预算、每源/根200 GET、90s总读时限、16MiB及2分钟观测寿命仍不能保证收敛（512未迁移根至少1024 GET）。不把内存分页/提额当作完成；后台按owner/merchant根任务独立分批提交已证实的迁移身份，不修改既有商品内容；复用Go/PostgreSQL现有任务/租约/限流，无新增Redis、消息队列或微服务。根状态pending/checking/not_started/migrated/conflict；进度与有效证据分离，not_started只为有时效观测，禁止永久跳过、无条件乐观放行或静默合并。数据库唯一键只能约束已知身份，不保证未知Legacy→Family关联不重复。对超大未迁移集合须解决一致性/时效协议或取得权威反向证据；最终在store锁内核对授权、完整根集及相关证据、发现变动/冲突/缺证据fail closed，人工复核，不静默合并。证据过期不可作为写入凭据；任务可在多个预算窗口、429和进程重启后继续。大Family成员读取不能只保存页码后接受不完整/过期集合。

**M3/M4 资产与转换约束：** 最小独立图片保存不依赖完整图片平台或DESK-03缓存；不复制来源Picture ID，不把外链/签名URL当作独立资产。原图内容不可变、用户隔离、受控下载和私有桶，实际字节/格式/大小/哈希/尺寸验证不可后置，原图不覆盖；异步按引用保存，任务晚到不得覆盖用户新图；单图失败可重试/手动更换，必要主图/SKU图未ready不得显示可刊登，全部ready也需通过其他官方必填门禁。包装映射至g/cm唯一输入（抛重长×宽×高÷6000），不同SKU的矛盾包装/单位缺证据进入审核；显式locale映射、不推断站点语言，官方类目/属性及多值有据才填写，Legacy明确空variations走单规格，缺失/null不得冒充单规格。转换与最终封存来源一致，旧候选/授权变化拒绝提交。

**开发与迁移状态（本次快照）：** #194 `2f5cc1b2` 与 #197 `aa13ab0f` 均Draft，分别预留0037（root_checks）和0038（media_assets/refs），主线生产仍止于0036；两PR修改migrations.go，合并前同步真实main、核查其他PR编号，按0037→0038各embed/Apply一次，独立PG17联合重复Apply、并发/Race、真实停启恢复专项及独立复审。#194最新CI 47736452711 SUCCESS（通用停启步骤通过，非实际root Worker恢复证明）；#197 CI 47736810877 SUCCESS。首批代码未启动真实Worker、未接实际COS/S3、未创建公开入口或业务商品，禁止用旧HEAD/通用CI宣称真实复制通过。未经明确授权不合并、不部署、不跑生产迁移/重启、真实API/桶访问/官方写入；现有签名制品和OTA HOLD不变。

- **阶段0：** SourceProduct / WorkingDraft / OwnProduct 生命周期、ListingFields、SKU 100 本地上限、同步 AI/翻译、UP 创建字段、多站点官方路径、当前刊登尝试防重和桌面 UI 均已完成静态审计。初始 global_net_proceeds USD 映射 PASS；当地货币最终售价和官方 Family 100 SKU 上限仍待 TEST seller 核实。
- **阶段1：** PR #160 已交付账户级阶梯定价、三 Tab 工作台、包装属性映射、商品/SKU 独立自动/手动目标净回款与 Promote 快照；V1.0 GUI 待验收。迁移 0031 是否已在本轮生产执行，以 migration ledger 为准，尚未从摘要报告独立确认。
- **阶段2：** WB-04 / PR #161 同款组基础模型及桌面工作区已合并；V1.0 GUI 待验收。迁移 0032 的生产 applied 状态须从部署报告 migration ledger 核对，不以代码合并推断。
- **阶段3：** AI-CORE #163/#165 已随 `c5dc0ffd` 部署；服务级 egress 隔离生产 T+60 PASS。36 项隔离检查、22 项定向测试通过；GitHub 资产连接曾超时仍需复核，真实付费 Provider 调用尚未执行。AI-03 Draft PR #179 首批输出契约已完成，PR CI 47490873321、Windows workflow 47490873329 SUCCESS；当前仍仅首批切片，分支基于较早main，需同步后继续实现 owner/active-source snapshot、候选逐步持久化/CAS、Provider-neutral生成、PG17/HTTP测试及桌面接入。真实付费调用仍需明确授权。
- **阶段4：** 建立商品 × 店铺 × 站点刊登记录；新站点复用既有 Siteless UP ID，不重复创建商品。
- **当前验证边界：** V1.0.0-beta.1 已正式签名构建但尚未完成手动安装 GUI 验收；T+60 后端检查通过，T+120 最终运行观察 PASS_WITH_T0_DETAIL_DELAY。0031/0032/0033 applied 状态待 migration ledger 核对；不因候选包含 SQL 就标记生产迁移完成。未执行真实 CBT 刊登或官方图片上传。

### WH-03 / WH-06 · Webhook 拒绝原因已定因（本轮只读诊断完成）

- **#157 已完成生产部署与 T+120：** 2026-12-03 14:05 部署独立候选 e3f2c038，仅包含 receiver 脱敏 reason-code 日志；无迁移、无业务行为变化、未回滚。应用与 Nginx 969 条逐类对账，日志丢弃 0。
- **HTTP 400：** 891/891 为 unsupported_topic；脱敏主题桶 other 684、marketplace_item_competition 193、items 14。不是 JSON、资源路径或资源 ID 校验失败。
- **HTTP 503：** 78/78 为 topic_disabled，全部来自 marketplace_items；slot_exhausted、capacity 拒绝及 Nginx 边缘限流均为 0。结论是官方投递主题覆盖面大于后端处理器/生产启用主题集合，不是系统过载。
- **自然链路：** 观察窗口内订单与物流各 1 条新通知均 committed（HTTP 200），另 2 次为重投去重；订单/物流补偿 432/91 条有处理证据、无死信。索赔本窗口无自然样本，不据此判定索赔链路 PASS。
- **未解边界：** other 桶的原始主题名被脱敏白名单折叠，无法从现有日志还原；missed-feed replay 继续关闭。不要把未知主题改为 200 ACK，也不要因 DevCenter 勾选主题就自动启用生产处理器。
- **官方应用配置边界：** 负责人提供的 DevCenter 页面截图显示 16 个一级通知主题被选中；应用级 GET /applications/{id} 仍因卖家 token 身份返回 403 caller_not_user，应用级机器核验仍 NOT_VERIFIED。三家卖家现有授权 scopes 各 20 项且与修改前一致；卖家授权不等同于应用级订阅配置。生产当前启用主题仍为 orders、shipments、claims；items/questions/messages 尚未启用，其他无处理器主题不得直接开放。
- 本轮无需重复旧的 400/503 泛化排查；如需改变主题或处理器覆盖，先按明确主题逐项评审处理器、权限、幂等和回滚，再单独批准生产配置变更。只读审计不发送合成通知、不主动调用官方 API、不启用 replay。

### 图片专项（#172 图片 URL 优先级修复已合并，待 V1.0 实机确认）

- PR #149（PUB-06A 一次性只读 CBT 扫描探针）已于 2026-12-01 完成并合并，图片专项的等待门禁已解除。DESK-03A 可进入后续排期；这不替代 Windows GUI 验收、PUB-06A 后台同步端到端验收、客户端发布及官方写入的独立门禁。
- **图片专项首项：DESK-03A → DESK-03 公共显示能力。** PR #172 已将已刊登图片 URL 选择调整为优先 `pictures[].secure_url`，缩略图仅作回退，已进入 V1.0.0-beta.1。先在 Windows 实机检查卡片/SKU/详情/大图的真实分辨率与 100%/125%/150%/200% DPI；只有仍复现模糊才启动 DESK-03A 定点修复，不全量重同步、不等待 COS。
- **图片专项后续（2026-12-07调整）：** DESK-03本地显示/缓存独立推进，不再作为WB-06独立资产前置。IMG-01A/B 最小闭环 #197 与 #194 并行优先；必要原图验证/异步落图提前，完整IMG-01C/D/E及IMG-005/IMG-02/IMG-004后置，仍按既定依赖推进。IMG-01官方上传及Picture ID随CBT-02恢复，真实上传另行授权。

### 后续顺序

1. **V1.0 手动实机验收 + FIN-02A/FIN-02B/OPS-05：** 负责人手动安装已签名 `1.0.0-beta.1`，先核对登录/店铺隔离，再用有效用户会话读回指定订单 `2000019697477114` 的 USD 7.90 billing_estimate、风险提示及条件预计利润；核验 operations-summary 与首页按北京时间订单创建日统计。正式财务 API 当前 NOT_RUN；实际结算仍独立。
2. **PUB-06A 初始化与吞吐收口：** PR #183、#190 已随 `f0b67f4f` 部署；0035已应用，任务/数据保护通过，活跃任务吞吐和游标行为待验。最新只读快照显示两店10/10子任务扫描完成，18,611 discovered、14,587 saved、4,024 partial（HTTP 206）、0 pending。206 侧已完成 42 条分层只读诊断，当前样本未发现合并数据丢失（`206_LOGIC_PASS`，仅限 `c5dc0ffd` 的 30 条 206 样本与 25 个跟踪字段），触发原因仍未定因，剩余 3,994 条 partial 保持原状、不自动补取；剩余风险独立登记，不阻塞统一后端发布候选准备。后续按自然样本对比吞吐、429及前台延迟。同时验收 Ding 进度、关闭客户端后继续和重开恢复，不将扫描完成等同于所有详情完整。
3. **FIN-02A #184/#188/#191 统一后端发布：** 已随 `f0b67f4f` 部署，0036已应用；财务证据改绑与载荷保护、Collector自然轮次及T+120通过。认证态API、真实补图、性能及完整调度效果仍待验；不重复迁移。AI-03仍为独立并行开发项：#179需先同步较早main，再继续候选持久化/CAS与桌面接入，不调用真实付费Provider。
4. **商品工作台 V2.2（并行：WB-06 M1/M3开发、M2真实只读探针单独授权）：** #194/#197执行M1–M8新路线，保持Draft，不等待完整图片平台或GUI验收才开发； 从部署报告/migration ledger 逐项确认 0031/0032/0033 applied 状态；WB-06 #185 的0034、PUB-06A #190 的0035及#191的0036已生产应用，隔离Apply两遍和生产数据保护均通过；再验收 WB-02 加入时间、WB-04 同款组、WB-05 定价及 SKU 组合预览；不重复迁移。
5. **DESK-03A / DESK-03：** 先确认 #172 的图片 URL 修复是否解决已刊登图片模糊；复现后再定点修复，随后统一高清预览、懒加载和账号隔离本地缓存。
6. **PUB-06B → PUB-06 → PUB-04/ACC-01：** PUB-06A 稳定后推进 Webhook 商品增量刷新、Listing 生命周期与二次编辑；产品库同步开关默认关闭。
7. **WH-04/WH-05/OPS-02 → CS-01/02/03：** 等待真实消息/索赔样本与无已读副作用读取路径；官方回复和纠纷动作继续单独授权。
8. **CI 维护：** 单独 PR 将 upload-artifact/download-artifact 更新至 Node.js 24 兼容版本并固定 SHA；不重建当前 Beta。TR-02F 继续等待官方 dump 变化；CBT-02/03/IMG-01/PUB-03 等真实刊登仍按原授权门禁。

### 后端首轮审计待办（2026-12-06，仅 P1 提前）

**恢复/发布门禁（2026-12-07 最新回执）：** 统一候选 `f0b67f4f` 已在负责人授权后部署；0034–0036迁移2.93s，256单除evidence外逐行一致，36原表指纹不变+2预期变化=38；180/181 attempt与149/149 estimate安全改绑，1条不可证明保留，后续自然轮次更新。T+120健康通过；认证态/实机业务及独立凭据维护待完成。新版本已写入，禁止直接V1回滚或用旧快照覆盖新业务数据。P2/P3继续暂缓，OTA HOLD及首次全量同步显式点击不变。

| 优先级 / 归属 | 待办及证据 | 恢复后实施与验收 |
|---|---|---|
| P1 · FIN-02A / FIN-02B / OPS-05（**已部署、迁移数据级PASS、真实补图/认证态待验**） | 本地 `image_url` 与财务证据解耦，真实财务字段变化仍 fail-closed。 | #191 merge `53189b6d`，完整PR CI 47653500977与隔离PG17回归PASS；生产 `f0b67f4f` 已应用0036：180/181 attempt、149/149 estimate安全改绑，1条不可证明原样保留，256订单其余载荷成员0差异；T+120 203 attempt/161 estimate均V2。真实补图样本、人工确认非空样本及认证态API未验；0036前向迁移，不直接回滚V1。 | [PR #191](https://github.com/Fan6512/una-seller/pull/191) |
| P2 · ORD-01 / ORD-03 | 外部隔离 PG17 复现：同批第一单200、第二单429，成功前缀未落库，重试重复请求第一单；主线已有超时成功前缀处理，但429错误直接返回。[同步代码](https://github.com/Fan6512/una-seller/blob/c9754bfdfc4bdbf7c3437f1d450012101fe1a517/backend/internal/meli/orders.go#L602-L655) | 第二个独立修复 PR：成功前缀与剩余待处理ID原子提交，从失败单续跑；保留真实429退避、共享冷却、租约fencing、授权、整页游标及异常审核语义。验证首单429、中途429、恢复、事务失败、取消、租约失效及无遗漏/重复请求；不额外增加并发。 |
| P2 · PUB-06A | 外部隔离样本：206的空数组可清空旧图片/属性/SKU；仅含身份和状态的200也可通过详情校验。现有42条生产只读诊断未观察到覆盖，不能据此断言生产已丢数据。 | 第三个独立修复 PR：字段级完整性保护，区别缺失/null/空数组/非法类型及确证完整响应；保留已有可靠字段、不将身份状态响应标记完整、不放宽206门禁；PG17/HTTP验证图片、属性、SKU保护和合法清空语义。不自动补扫4,024条partial。 |
| 性能验收 · FIN-02A / PUB-06A | #184/#188调度与#183/#190商品提速及游标修复已部署、性能效果待验；不得重复开发。 | 部署后分开测订单到达→首次估算耗时、待核实原因占比、商品吞吐、429与前台延迟；区分调度等待和账单/货件证据缺失。不先增加并发。 |
| P2 · PUB-06A / Ding（测量后决定） | Ding活跃时2秒轮询，商品页另有轮询，后端重复统计明细；尚无生产p95/DB读量实测。[进度查询](https://github.com/Fan6512/una-seller/blob/c9754bfdfc4bdbf7c3437f1d450012101fe1a517/backend/internal/meli/listing_tasks.go#L829-L857) | 先测两接口p95、调用频率、DB读量及重复请求，再决定客户端统一轮询/合并请求、按授权范围隔离的短缓存；保持进度真实性与授权隔离，不先新增Redis、汇总表或服务。 |
| P3 · 后端第二轮效率优化 | 暂缓进一步提高同步并发及其他未量化性能改造。 | 在上述生产验收和实际瓶颈测量后重新排序；不以推测代替性能证据。 |

审计证据范围：首轮报告的两个PG17复现及商品边界来自外部审计；本次主线复核为代码阅读，未独立重跑PG17，未连接生产。恢复开发后各修复独立完整Go/PG17回归、CI及复审，不因登记视为完成。

### 独立测试基建技术债务（P2，待处理）

- **PG17 并行迁移初始化死锁：** 外部独立复审报告 `go test ./...` 多包并行对共享测试库调用 `migrations.Apply`，出现 PostgreSQL `40P01 deadlock detected`；串行 `go test ./... -p 1` 可规避，非 #185 引入。单独维护测试基建，优先核查现有隔离库守卫与迁移初始化锁，选择测试库隔离或一次性/串行初始化；不得放宽生产迁移/数据库守卫。验收：复现原问题、并行全量测试重复通过且无 40P01/交叉污染，串行全量及 Race 回归通过。修复前继续使用 `-p 1`，不阻塞 #185/#190；Windows Temp Access is denied 为已报告的基线环境问题，不在此债务中混修。

## 3. 功能状态总表

### 3.0 开发中（4）

| ID | 功能范围 | 当前状态与下一步 | 关联 |
|---|---|---|---|
| AI-03 | 同款组同步 AI 整理、无五点输出、逐步保存候选 | **开发中：Draft PR #179，当前 HEAD `b7936156`；PR CI 47490873321、Windows workflow 47490873329 SUCCESS，但分支基于较早 main，最终复审前需同步主线。** 已完成首批专用英文详情契约及 ES/PT 买家标题60字符校验；仍需实现 owner/active-source snapshot、既有 candidates JSONB 逐步持久化、owner/digest/revision CAS/readback、Provider-neutral 生成、HTTP/PG17 测试和桌面接入。未调用真实 Provider、未部署或构建新客户端。 | [PR #179](https://github.com/Fan6512/una-seller/pull/179) · [V2.2 阶段0审计](../architecture/PRODUCT-WORKBENCH-V2.2-PHASE0-AUDIT-20261203.md) |
| WB-06 | Mercado Libre 独立 seller_id 商品一次性导入账号级产品库 | **阶段1代码开发正式收口：#180 已 Squash Merge 为 230ec8b1。** **阶段2A（仅此阶段）：已部署、结构验收通过、真实导入尚未接线。#185 已于2026-12-06 Squash Merge 为 50a2e915（PR HEAD 178846c5）；migration 0034、owner/merchant范围canonical/alias identity claims、历史迁移证明、事务级幂等导入基础及PG17并发/回滚/隔离测试已进入main。0034已随 `f0b67f4f` 应用生产，身份表0行，约束及RLS通过；不代表真实导入已验收。** **当前开发中：#194 Draft HEAD `2f5cc1b2`，0037历史根持久化队列/租约/fencing/退避基础已提交，CI 47736452711 SUCCESS；IMG-01A/B 并行 #197 Draft，0038。** 授权快照、当前/历史成员分离、封存转换及包装映射已有代码；独立正向身份归并、实际 Worker 接线、未迁移根一致性协议、大 Family 恢复、语言/属性完整映射、商品事务入库、显式副本及图片保存仍待实现/验收。以第2节 M1–M8 路线为准。 来源为同一 UNA Seller owner 下已绑定的 Mercado Libre CBT merchant。注意 `app.meli_store_connections.seller_id` 实际保存 CBT parent/global user_id（即 merchant_id），`marketplaces` 保存各站点不同的 child seller_id；不得把 site child seller_id 当成商品归属主键。读取来源资料后直接创建当前 owner 的 OwnProduct（不是目标店铺专属产品库），不调用目标店铺创建接口、不自动刊登、不建立持续同步。一个 OwnProduct 可复用于多个已绑定店铺；目标刊登仍走现有逐店铺/站点确认流程，本期不包含 PUB-05B 一键批量刊登。**跨站点去重：** Legacy CBT 以 `owner_user_id + merchant_id + CBT parent item ID` 为商品唯一身份；MLM/MLB 等站点子 Item ID 只是同一父商品的刊登别名，全部映射到同一个 OwnProduct。官方 Legacy 多市场流程明确要求用现有 CBT global item ID 添加目标站点，不应重新创建一件商品。UP 以 `owner_user_id + merchant_id + family_id` 为 OwnProduct 身份；一个 Family 对应一个 OwnProduct，每个 Siteless UP `U{id}` 对应一个变体/SKU；同一 Siteless UP 在 MLM/MLB 的站点本地 UP ID、Item ID 作为该 SKU 的站点别名，不重复生成商品或 SKU。UP Siteless seller_id 使用 merchant_id，而各站点 Item seller_id 不同。扫描多个站点时先按规范身份聚合再导入；分批/重复导入时用数据库唯一约束保证幂等，后续站点只补充来源别名，不再新建 OwnProduct。若不同 merchant_id 的独立账号恰好销售同一实物，平台没有共同的父商品身份保证；只用 GTIN/品牌型号/规格等强证据提示疑似重复，默认不自动合并，交由用户确认，禁止仅凭标题/图片相似度合并。逻辑身份：UP 需 item → user_product → family → family members/mapping 查询，官方没有列出卖家全部 Family 的端点。现有 `listingDetail` 缓存包含标题/类目/价格/图片/属性/变体/UP 身份，但不包含 description 或 permalink；`own_products.source_url` 又是 NOT NULL，因此导入读取必须补取/保留官方 permalink，并另调 `GET /marketplace/items/{item_id}/description?site_id=...&logistic_type=...`。描述是站点/物流范围数据，来源多站点语言字段需按 locale 明确映射，不能假设一次读取覆盖所有语言。重复识别应新增独立来源身份/别名映射，不复用 `own_products.source_product_id`（其 UNIQUE FK 仅对应内部 SourceProduct/Promote）；默认提示已导入，明确选择副本才创建新 OwnProduct。价格只作来源参考，库存不复制；目标店铺价格/库存独立设置，不复制订单、评价和问答。图片方面，当前 OwnProduct 仅存 URL JSON，IMG-01A/B 最小闭环开发中，完整 IMG-01C/D/E 后置；完整导入需保存独立原图资产（#197 已启动最小资产模型与原图校验；允许先入库为图片准备中/失败草稿，必要图片未持久化不得刊登），后续向目标店铺刊登时用目标账号授权上传官方 Picture ID，不假定来源 Picture ID 可跨 seller 复用。当前本地 SKU 上限 100，官方 Family 上限仍未验证。阶段1单次读回增加200次GET硬预算、100ms进程内节流、429 Retry-After冷却、90秒总时限和16MiB响应上限；预算耗尽返回专用错误且不返回部分候选，因此100是数据模型上限而非阶段1单次读回保证。M1先完成后台历史对账；M2提前做经授权的真实只读探针；M4/M5仅做受控单商品纵向链路及防重验收（20 SKU/2站点为内部验证范围，不是正式上限，不截断其他站点或SKU）；M6完成100 SKU可恢复读取及批量导入再开放完整功能。**必须验收：** 同一 Legacy CBT parent 的 MLM→MLB 与 MLB→MLM 导入顺序都只产生 1 个 OwnProduct；同一 UP Family 的跨站点导入只产生 1 个 OwnProduct、每个 Siteless U 只产生 1 个 SKU；第二次导入只补站点别名；并发重复导入由唯一约束/事务防止重复；不同 merchant_id 的相似商品不得静默合并。**阶段1已合入内部 GET-only 读取代码与测试；未查询/写入生产 DB，未调用真实店铺 API，未上传图片或刊登。** | [PR #194](https://github.com/Fan6512/una-seller/pull/194) · [PR #197](https://github.com/Fan6512/una-seller/pull/197) · [V2.2 阶段0审计](../architecture/PRODUCT-WORKBENCH-V2.2-PHASE0-AUDIT-20261203.md) · [CBT 发布边界](../architecture/CBT-PUBLISH-C0.md) · [官方 UP 模型](https://global-selling.mercadolibre.com/devsite/user-products-cbt) · [官方 Legacy 多站点发布](https://global-selling.mercadolibre.com/devsite/global-listing) · [官方描述读取](https://global-selling.mercadolibre.com/devsite/en_us/validations-cbt/item-description) |
| IMG-01A | Go 图片资产模型、不可变版本、用户隔离与引用管理 | **开发中：Draft #197 HEAD `aa13ab0f`；0038 `media_assets/media_refs`、owner复合外键/RLS、不可变原图元数据、同用户同存储配置SHA-256去重、商品/SKU图片槽位与pending/ready/failed状态已提交。** JPEG/PNG实际字节校验、16MiB/8192px边长/1600万像素为初始限制，后续以真实探针调整；未接真实对象存储，不能认定独立原图已保存。完整版本编辑/缩略图/清理后置。 | [PR #197](https://github.com/Fan6512/una-seller/pull/197) |
| IMG-01B | S3 适配器及 COS 私有桶预签名直传直读 | **已启动并行开发：Draft #197；实际适配器仍待实现。** 优先同地域腾讯云 COS、aws-sdk-go-v2；服务端受控下载官方原图、限制HTTPS/域名/IP/重定向/大小/时限、禁止凭据转发，条件创建不覆盖、实际字节/哈希/尺寸及读回校验，成功后原子挂接引用、单图重试和过期任务防覆盖。短期受限预签名直读，不公开桶、不代理常规看图；客户端直传及完整IMG-01C/D/E后置。COS兼容性需实测，真实桶访问另行授权。 | [PR #197](https://github.com/Fan6512/una-seller/pull/197) |

### 3.1 已部署、待真实业务验收（2）

| ID | 功能范围 | 当前状态与下一步 | 关联 |
|---|---|---|---|
| PUB-06A | 一次点击启动全店全站点初始化；父子任务、断点续传与 Ding 进度 | #141/#149/#150/#152 已合并；Linux/PG17集成、1025 ID场景及ZYC真实只读扫描（5/5范围、285个唯一ID、13页、0重复）通过。固定候选 `c5dc0ffd` 已生产部署，0028/0029任务链路及Worker已启用；负责人显式触发的两店初始化已完成扫描，10/10子任务 `completed` 且 `scan_complete=true`。2026-12-06 02:58生产快照：18,611 discovered、14,587 saved、4,024 partial（HTTP 206）、0 pending；无活跃租约、失败、扫描重启或不完整扫描重试。#183（PR HEAD `d7c21254`，merge `a2a98d69`）已 Squash Merge，PR CI/Windows/Main CI均SUCCESS；限于双scope并发、共享请求节拍/429冷却、减少等待与DB往返，不改变partial规则。**#183已随 `f0b67f4f` 部署，任务数据保护PASS；吞吐待自然任务验证。** 206 侧已完成 42 条分层只读诊断（30×206/12×200，无重试无失败），当前样本未发现 206 合并数据丢失（`206_LOGIC_PASS`，仅限 `c5dc0ffd` 的 30 条 206 样本与 25 个跟踪字段）；触发原因仍未定因，剩余 3,994 条 partial 保持原状、不自动补取、不改写为 saved。剩余验收为 Ding真实进度、关闭客户端后继续及重开恢复；#190 游标生命周期修复已 Squash Merge `b7d9e3aa`（审核HEAD `aac114da`；CI 47637238829、Windows 47637238803 SUCCESS）；**已部署、结构及任务保护PASS**，迁移0035已应用；真实游标恢复与双scope待验；大scope完整枚举独立跟踪。 | [Issue #140](https://github.com/Fan6512/una-seller/issues/140) · [PR #152](https://github.com/Fan6512/una-seller/pull/152) · [PR #183](https://github.com/Fan6512/una-seller/pull/183) · [PR #190](https://github.com/Fan6512/una-seller/pull/190) |
| FIN-02A / FIN-02B / OPS-05 | 订单图片缓存与财务证据解耦（finance-v2） | **已部署、迁移数据级PASS、认证态/真实补图待验。** #191 `53189b6d`，生产 `f0b67f4f` 0036已应用；180/181 attempt、149/149 estimate改绑，1条不可证明保留；256订单其余成员一致；T+120证据203/161均V2。人工确认非空样本、订单revision/409、正式财务/operations-summary API及真实补图待验。禁止直接回滚旧二进制。 | [PR #191](https://github.com/Fan6512/una-seller/pull/191) |

### 3.2 待实测 / 待联调 / 自然样本观察（39）

| ID | 功能范围 | 当前状态与下一步 | 关联 |
|---|---|---|---|
| FIN-02B | 订单级利润：Seller Center USD 净额 × 订单日固定汇率 − 采购成本 − 打包成本 | 后端利润 API 与迁移 0026 已部署；#191 图片/财务证据解耦已开发完成并合并（`53189b6d`），已随 `f0b67f4f` 部署、迁移数据级PASS，0036已应用，认证态业务待验；V1.0.0-beta.1 已含 `OrderActualProfitPanel` 并完成正式签名构建。指定订单 `2000019697477114` 已有 USD 7.90 V3 billing estimate，但仍有 `shipment_membership_unknown` 风险；人工预计净额确认/实际结算确认仍为空。正式用户会话 API 与 V1.0 GUI 读回仍 NOT_RUN；实际结算不得由估算推断。 | [PR #134](https://github.com/Fan6512/una-seller/pull/134) · [部署回执](../architecture/FIN-02B-PRODUCTION-DEPLOY-20261129.md) · [V1.0 Beta Tag](https://github.com/Fan6512/una-seller/releases/tag/desktop-test-v1.0.0-beta.1) |
| TR-02F | Managed CBT 词典受保护增量维护 | 已部署并完成首次只读 plan；官方 dump 11,668 条 unchanged，no_op=true，预计翻译 0。等待官方 dump 变化；非空增量与 rollback 未验收，旧 updater 不得放开，timer 关闭。 | [PR #133](https://github.com/Fan6512/una-seller/pull/133) · [Issue #132](https://github.com/Fan6512/una-seller/issues/132) |
| DESK-03A | 已刊登商品高清显示修复 | PR #172 已将已刊登图片选择改为优先 `pictures[].secure_url`、缩略图仅作回退，已进入 V1.0.0-beta.1。待 Windows 实机核对卡片、SKU、详情、大图的实际像素、加载回退及 100%/125%/150%/200% DPI；只有模糊仍复现才创建定点修复，不全量重同步。 | [Issue #83](https://github.com/Fan6512/una-seller/issues/83) · [PR #172](https://github.com/Fan6512/una-seller/pull/172) |
| PUB-07 | 已刊登商品家族视图、规格展开、图片墙与右侧详情 | V1.0.0-beta.1 已包含 #172 图片 URL 优先级修复（优先 `pictures[].secure_url`，缩略图回退）。仍待 Windows GUI 核对 3/5/10 规格、展开/收起、窗口重排、详情切换、图片清晰度、店铺/站点隔离及未保存编辑保护。 | [PR #114](https://github.com/Fan6512/una-seller/pull/114) · [PR #172](https://github.com/Fan6512/una-seller/pull/172) |
| TR-03 | 火山引擎通用机器翻译 | 已接入并随现有版本部署；真实接口曾返回账号状态未同步错误。先解决服务账号状态，再验证配置、保存、错误提示和真实调用；不重复无效请求。 | [PR #120](https://github.com/Fan6512/una-seller/pull/120) |
| PUB-05A | 单店单站点 UP 多变体 Family 刊登核心 | 代码已合并，0021/0022 已部署；真实图片上传与官方创建未执行。等待 CBT-02 恢复，不得提前真实刊登。 | [PR #115](https://github.com/Fan6512/una-seller/pull/115) |
| OPS-05 | 运营中心每日销售额与利润总览 | 后端汇总接线已随候选 `c5dc0ffd` 部署；#191 已随 `f0b67f4f` 部署，0036已应用，数据级PASS、汇总API待验；V1.0.0-beta.1 已含指标 UI；但 operations-summary 带 Bearer 正式 API 和首页 GUI 读回仍 NOT_RUN。验收北京时间订单创建日、店铺/站点范围、销售纳入数及利润覆盖；未知利润不得按 0 展示，无订单日显示“—”。 DS-07 设计方向已确认：Bento KPI、经营趋势/站点图表、财务核算覆盖率；未知或缺乏核算证据时显示「—」或待核算，不得按零值处理；新增聚合合同需另行审批，现有验收未变。 | [PR #116](https://github.com/Fan6512/una-seller/pull/116) · [PR #118](https://github.com/Fan6512/una-seller/pull/118) |
| FIN-02A | 预计净回款、采购/打包成本、订单日固定汇率 | **已部署、数据级PASS、认证态待验：** #191（merge `53189b6d`）已解耦图片缓存与财务证据，0036已生产应用； #162（`57566fcd`）账单证据一致性修复已随生产候选 `c5dc0ffd` 部署；#184（merge `bbb1027a`）完成跨scope公平调度，#188（merge `1260550d`）完成5分钟正常调度、独立2小时真实失败退避、15秒剩余预算保护、`deferred`聚合状态及架构文档同步。#184 PR CI 47505091887/Windows 47505915678、#188 PR CI 47507216649/Windows 47507216687、#188合并后main CI 47507666483均SUCCESS。**#184/#188 已随 `f0b67f4f` 部署，Collector自然轮次与上游429退避观察通过；完整调度/性能效果待验。** 指定订单 `2000019697477114` 的USD 7.90仍为V3 billing estimate，带 `shipment_membership_unknown` 风险；预计利润¥33.34已通过负责人GUI截图和DB只读交叉核对，限定范围PASS；正式Bearer API读回、覆盖率、人工预计净额确认及实际结算仍待验。#154 Pack/Shipment诊断限定范围PASS，但完整群组费用归属仍BLOCKED；共享费用不得自动分摊。 | [PR #162](https://github.com/Fan6512/una-seller/pull/162) · [PR #184](https://github.com/Fan6512/una-seller/pull/184) · [PR #188](https://github.com/Fan6512/una-seller/pull/188) · [V3 部署回执](../architecture/FIN-02A-V3-PRODUCTION-DEPLOY-20261203.md) · [部署报告](../architecture/V1-BACKEND-DEPLOYMENT-20261205.md) · [诊断报告](../architecture/2026-12-02-CBT-PACK-SHIPMENT-ALLOCATION-DIAGNOSTIC.md) |
| WH-06 | Webhook 真实联调、ACK、去重、漏单与故障恢复 | 历史 #117/#153/#157 部署与自然样本结论保留；本轮固定候选 `c5dc0ffd` 部署后，T+60 订单/物流补偿、Webhook 与 Worker 检查 PASS，T+120 最终运行观察 PASS_WITH_T0_DETAIL_DELAY；死信、过期租约峰值均为0。仍保留 other 原始主题不可见、索赔本窗口无样本、missed-feed replay 关闭等边界；不得据此启用其他 Webhook 主题。 | [PR #117](https://github.com/Fan6512/una-seller/pull/117) · [PR #153](https://github.com/Fan6512/una-seller/pull/153) · [PR #157](https://github.com/Fan6512/una-seller/pull/157) · [部署回执](../architecture/WH-157-WEBHOOK-REASON-DIAGNOSTICS-DEPLOY-20261203.md) · [ACK 验收](../architecture/WH-06-ACK-LATENCY.md) |
| OPS-02 | 运营通知中心、待办统计与最新动态 | #138 已部署；两账号各五个授权站点范围。当前无观测时 pending=null，不伪造为 0。待带有效会话 API、真实问答/消息/索赔样本和 Windows GUI；WH-05 责任映射仍需修订。 | [PR #105](https://github.com/Fan6512/una-seller/pull/105) · [PR #138](https://github.com/Fan6512/una-seller/pull/138) |
| DESK-05 | 桌面统一状态动效与交互反馈 | 已随 V0.7.0 签名测试版交付；最后一轮专项复验按负责人决定豁免，日常使用发现实际问题再定点修复。 | [PR #114](https://github.com/Fan6512/una-seller/pull/114) |
| DESK-06 | Ding 全局操作反馈、Batch & Counter、Task 生命周期 | #169 已改进服务端商品同步进度说明并进入 V1.0.0-beta.1；PUB-06A复用现有task能力，不另建通知组件。#186（Draft，HEAD `6179dfab`）完善跨Ding/全店/站点页的累计真实工作量、混合阶段文案及未知总量/完成态保护，PR CI 47503547998、Windows workflow 47503547925 SUCCESS，分支基于较早main；仍待紧凑Ding文案、Ding 0.0.9原生API/动画核验和独立复审。#187（Draft，HEAD `6004ddf2`）记录Ding临时通知+自适应任务胶囊+点击展开任务详情的三层交互合同，CI 47503589783、Windows workflow 47503589770 SUCCESS，分支基于较早main；依赖#186，共享任务注册表/胶囊完整实现仍待后续。Worker真实初始化后的进度、重开恢复与幂等仍待GUI验收。 DS-05 视觉统一继续复用#186/#187三层Ding及单一真实任务注册表，不并行重写。 | [PR #114](https://github.com/Fan6512/una-seller/pull/114) · [PR #169](https://github.com/Fan6512/una-seller/pull/169) |
| DESK-07 | 桌面主导航与运营中心入口 | 已随 V0.7.0 签名测试版交付；日常观察，有实际缺陷再定点修复。 | [PR #114](https://github.com/Fan6512/una-seller/pull/114) |
| COL-02 | 高清图片、去重、视频过滤、部分成功原因与复杂变体完整性 | 单商品采集闭环已完成；复杂商品仍需真实样本核对高清图、重复图、变体归属和部分失败提示。 | [Issue #6](https://github.com/Fan6512/una-seller/issues/6) |
| WB-01 | 采集箱整理工作稿编辑、保存、并发冲突与重启恢复 | WorkingDraft revision/CAS、保存与重启读回继续复用。阶段1A 已接入统一保存并继续/放弃/取消三选一、采集箱/产品箱独立磁吸分栏记忆及 Tauri 原生关闭拦截；保存仍走服务端 CAS，明确放弃后同步清理关闭保护状态。PR #160 CI 已覆盖工作台导航保护与状态回归；Windows GUI 人工验收仍待后续。 | [Issue #75](https://github.com/Fan6512/una-seller/issues/75) · [PR #76](https://github.com/Fan6512/una-seller/pull/76) · [PR #160](https://github.com/Fan6512/una-seller/pull/160) |
| WB-02 | 独立工作台产品库、勾选转库、来源追溯与再次编辑 | PR #166 已合并，产品库加入时间、北京时间日期范围筛选和排序代码进入 V1.0.0-beta.1。后端候选 `c5dc0ffd` 已部署；生产迁移 0033 的实际 applied 状态须从部署报告 migration ledger 确认后再标记。Windows GUI 日期筛选、加入时间不随编辑变化仍待实测。多店多站点 Listing 关联由 PUB-08 承接。 | [Issue #75](https://github.com/Fan6512/una-seller/issues/75) · [PR #160](https://github.com/Fan6512/una-seller/pull/160) · [PR #166](https://github.com/Fan6512/una-seller/pull/166) |
| WB-03 | 多语言编辑、图片墙、变体 SKU/成本/收益、副图复用 | 后端/UI 已限制每商品 100 SKU，已有稳定 variant_id、基础采购价、SKU 成本和目标净回款字段；#160 已接入三 Tab、包装重量/尺寸唯一输入、CBT PACKAGE_* 映射及自动定价；#170 已增加紧凑 SKU 组合预览并进入 V1.0.0-beta.1。仍待实机验收属性组合、SKU 图片/成本/库存/目标净回款保存；本地图片多选/拖动排序仍待开发。官方 Family 100 SKU 上限未验证，真实类目层级/单位仍需测试卖家只读核验。 DS-06 设计规范已确认：默认30:70自适应、第一张即主图不另标记、SKU规格与编码独立、编码/库存列级批量编辑、图片末列及副图复用；实施和GUI仍待专项审计/批准。 | [PR #76](https://github.com/Fan6512/una-seller/pull/76) · [PR #160](https://github.com/Fan6512/una-seller/pull/160) · [PR #170](https://github.com/Fan6512/una-seller/pull/170) · [V2.2 阶段0审计](../architecture/PRODUCT-WORKBENCH-V2.2-PHASE0-AUDIT-20261203.md) |
| WB-04 | 同款整理组基础模型、采购信息 A、成员生命周期与输入有效性 | PR #161 已合并，Go Store/HTTP API、PG17集成测试和桌面同款组工作区已进入 V1.0.0-beta.1；#173已简化同款组编辑文案，#174已隐藏内部revision计数。后端候选 `c5dc0ffd` 已部署；生产迁移0032 applied状态仍须从部署报告migration ledger核对。生产Nginx分组路由已随#182（Squash `96788203`）修复，15:33:39 reload，T0/T5/T15各38项路由/CORS/安全边界检查PASS。**路由层已完成；合法会话同款组列表读取及GUI创建/添加/转出/冲突/历史保留仍待实测。** | [PR #161](https://github.com/Fan6512/una-seller/pull/161) · [PR #173](https://github.com/Fan6512/una-seller/pull/173) · [PR #174](https://github.com/Fan6512/una-seller/pull/174) · [PR #182](https://github.com/Fan6512/una-seller/pull/182) · [V2.2 阶段0审计](../architecture/PRODUCT-WORKBENCH-V2.2-PHASE0-AUDIT-20261203.md) |
| WB-05 | 账户级商品定价、阶梯利润率、汇率与目标净回款 | PR #160 阶段1A+1B 已合并并进入 V1.0.0-beta.1；#168 已对齐定价设置页与当前计算引擎。账户级无限档利润率、自动/手动汇率、商品与 SKU 独立目标净回款、每件各计一次包裹费及 Promote 定价快照已实现。后端候选 `c5dc0ffd` 已部署；生产迁移 0031 applied 状态待 migration ledger 确认。V1.0 GUI 计算、手动修改、恢复自动和全局设置仅影响采集箱等行为待实测。 | [阶段1A+1B 实施记录](../architecture/PRODUCT-PRICING-PHASE1-IMPLEMENTATION-20261203.md) · [PR #160](https://github.com/Fan6512/una-seller/pull/160) · [PR #168](https://github.com/Fan6512/una-seller/pull/168) |
| PUB-08 | 商品 × 店铺 × 站点独立刊登记录、attempt history 与安全重试 | WB-06 M8 / 工作台阶段4待开发；当前0022活动防重键不含site_id，M7只做逐店单站点独立确认；复用 Siteless UP ID，按站点挂接独立 Item；活动唯一键必须包含 site_id；成功站点不重复创建，未知结果先核实，价格/币种只保存官方可验证读回。 | [V2.2 阶段0审计](../architecture/PRODUCT-WORKBENCH-V2.2-PHASE0-AUDIT-20261203.md) |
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
| WH-05 | 投诉纠纷及商品状态通知只读后端 | #139/#151 责任与期限映射已合并；mandatory 必须为明确 JSON boolean，缺失/null/非法值保持证据 incomplete。生产 0027 schema 已应用；真实索赔样本及生产 claims 主题启用仍待单独核验/授权；不执行官方纠纷动作。 | [PR #139](https://github.com/Fan6512/una-seller/pull/139) · [PR #151](https://github.com/Fan6512/una-seller/pull/151) · [完整审计](../architecture/WH-05-CLAIM-FIELD-AUDIT-20261130.md) |
| DESK-02 | macOS arm64/x64 原生登录、业务 UI 与 OTA 验收 | 待真实 macOS 设备和获批构建；Windows 结果不能代替 macOS PASS。 | [跨平台规范](../architecture/CROSS_PLATFORM.md) |

### 3.3 已完成（限定范围，10）

| ID | 已完成范围 | 保留边界 |
|---|---|---|
| DS-01 | [#192](https://github.com/Fan6512/una-seller/pull/192) 已 Squash Merge（`a3895937`）；[设计规范](UNA-DESIGN-SYSTEM-V1.0.md)、[AI开发约束](../../AGENTS.md)、现行文档及台账完成；最终HEAD `b870337c` 的CI 47665229530、Windows 47665229613及Ready后47667496062均SUCCESS，业务构建按docs-only scope跳过。 | 仅文档治理验收完成；DS-02报告#193已合并、设计范围静态审计收口；DS-03A #195已合并、90/90前端测试通过，GUI未验收；DS-03B #196已合并、96/96前端测试通过；DS-03开发收口，DS-04A #198已合并、104/104前端测试及Ready后签名smoke通过，DS-04B已获准实施，DS-05–09仍待批准；不代表任何UI/GUI/性能/生产验收PASS；固定Beta和OTA HOLD不变。 |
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

### 3.5 待开发（19）

| ID | 功能范围 | 前置与下一步 |
|---|---|---|
| DESK-04 | 冷启动重新登录与缓存隔离 | 已后置；保留设置/图片缓存，ERP 会话不跨冷启动持久化；待排期 |
| DESK-03 | 统一商品图片组件、高清预览、懒加载与本地磁盘缓存 | [Issue #83](https://github.com/Fan6512/una-seller/issues/83) 已立项；DESK-03A 先修清晰度，随后统一采集箱、产品箱、已刊登及订单图片组件，按显示尺寸/DPI 选择图片，列表建议 240–500px、详情 500–800px、点击大图/编辑取最高可用分辨率；小缩略图限小图场景。有限并发/预加载、失败回退；Tauri 按账号隔离 2GB LRU 磁盘缓存（建议默认），资产 ID+版本+尺寸或规范来源标识为稳定键，不以短期签名 URL 为键；支持清理、账号切换隔离和源变化失效。缓存非持久化素材库，不新增 Go 看图代理。 |
| ORD-05 | 1688 授权、采购订单自动同步和厂家国内物流 | 先核实合法可靠授权及官方接口；P2 后置 |
| ORD-06 | 货代仓库签收/转运与官方物流的双物流关联 | 依赖可用货代/国内物流数据源 |
| CS-01 | 售前问答客户端 | 依赖 WH-04 真实问答数据；回复属于官方写入，需单独批准 |
| CS-02 | 售后消息客户端 | 依赖 WH-04 真实消息读取路径；发送消息需单独批准 |
| CS-03 | 投诉纠纷管理客户端 | 依赖 WH-05 责任/期限字段收口；官方动作需单独批准 |
| PUB-06B | 商品增量同步：只刷新发生变化的商品，不扫描整个店铺 | 依赖 PUB-06A 的服务端任务与商品处理流程。以经核实可用的官方商品 Webhook 为主，事件只提交商品 ID 到持久化去重队列；复用统一详情 GET、身份/站点/物流校验、部分响应合并、upsert、限流退避与 Ding。再评估官方漏通知补偿能力及低频、有限范围的补偿；手动触发只查询选中商品。禁止对数千商品做高频逐条轮询，禁止因增量事件触发全店扫描。`marketplace_items` 主题当前未在本地生产配置（`MELI_WEBHOOK_TOPICS` 仅 orders/shipments/claims），官方应用级订阅状态 NOT_VERIFIED，本地配置不等于官方订阅结论；对应状态投影代码存在但零覆盖（`meli_item_notifications` 0 行、无消费者），需先评估订阅、投影职责与详情刷新边界，再接入完整商品详情刷新。sub_status 投影完整性审计与字段级安全合并分别登记于 P1 · PUB-06A 数据完整性待办第 1、2 项。 |
| PUB-04 | 已刊登商品二次编辑与官方更新 | 已明确为必需能力；先核对 Product↔Listing 关联及各刊登状态/字段限制，再实现指定刊登的编辑、差异预览、官方 PUT、结果回读。账户级同步产品库开关由 ACC-01 提供，默认关闭；开启后仅在平台更新成功后同步本次修改字段至关联产品的对应站点/语言字段，不联动修改其他刊登。平台写入失败不改产品库；产品库同步失败需显示部分成功并可重试。真实官方写入另行授权。 |
| PUB-06 | 平台刊登生命周期与状态管理 | 依赖 PUB-06B、PUB-01；按官方原始状态/子状态/标签识别正常、暂停、审核中、待修改、已关闭、平台移除及待核实。Webhook 为主，选中商品手动刷新，漏通知/长期未核实记录有限补偿；不高频轮询全店。扫描缺失或单次 404 先待核实；平台状态变化只标记 Listing，不删除本地刊登记录或工作台产品库。子状态（sub_status）目前全链路未持久化：详情路径无该字段，`marketplace_items` 主题本地未配置且投影表零覆盖，统一读取口径待 P1 · PUB-06A 数据完整性待办第 1 项审计后再定。 |
| IMG-01C | 用户内 SHA-256 秒传、上传确认与本地缩略图 | 完整功能后置；依赖 A/B；必要原图字节/哈希/尺寸校验已提前列入M3，不得跳过；客户端本地哈希及约 240px WebP 缩略图，服务端按用户查已验证资产；未命中上传临时对象，验证实际字节哈希、大小、格式、尺寸后确认不可变正式对象；防重放覆盖、并发重复及未验证素材进入正式库。保留原图，预览按需生成；刊登格式按官方要求。 |
| IMG-01D | 采集箱/产品箱异步图片持久化 | 完整采集箱/产品箱异步持久化后置；依赖 A/B/C；WB-06必要原图单图任务提前由M3/M4完成；采集插件优先获取来源高清图片并直传，不依赖 Tauri 在线；失败保留 URL/待补传状态，可重试，单图失败不阻塞采集。产品库必要原图和确认编辑成品持久化；已刊登/订单默认用官方 CDN + 本地缓存，按需导入编辑素材；PUB-06A/B 同步只保存官方图片元数据，不全量下载或自动导入产品库。 |
| IMG-01E | 无引用资产与异常上传清理 | 依赖 A–D；以实际引用关系为删除依据，建议无引用保留 30 天后清理，事务/并发保护及失败重试；区分临时未确认对象与正式资产，防误删被其他商品/SKU/版本引用的文件。首版不做复杂回收站 UI/配额系统，删除及生产清理启用须另行批准。 |
| IMG-02 | 商品背景处理、抠图、白底/透明背景合成 | 本地开源模型优先，第三方 API 可选；先验证 Windows ONNX 模型的边缘质量、速度和内存 DS-08 P1本地模型按需下载、透明/纯色背景和主体位置，云端付费及上传须用户明确选择，不自动fallback。 |
| AI-CORE | 统一 AI 能力与模型/服务商插件基础设施 | PR #163/#165 已合并并包含于后端候选 `c5dc0ffd`，随本轮生产部署；systemd 服务级出口隔离已实施，隔离环境两轮共 36 项检查通过，Linux 构建及 22 项定向测试 PASS，生产 T+60 检查 PASS。GitHub 资产连接曾出现超时，未标 PASS，需继续诊断；合法公网 HTTPS/443 Provider 保持允许，未真实调用付费 Provider。AI-CORE 生产部署不等于 AI-03 业务流程完成。 | [PR #163](https://github.com/Fan6512/una-seller/pull/163) · [PR #165](https://github.com/Fan6512/una-seller/pull/165) · [部署门禁](../architecture/CLOUD_GO_API_DEPLOY.md) |
| MOD-01 | 模块 ID、数据归属、内部接口和内置插件边界 | 轻量、随主程序构建；不做第三方动态插件市场、微服务或大规模重构 |
| IMG-004 | Mercado Libre 官方主图诊断 | 使用官方 POST /moderations/pictures/diagnostic；检测尺寸、文字/Logo、水印；不包含白底检测 DS-08 合规UI区分官方/本地、未检测/失败/异常；保存后默认主图后台检测及红框原因，角色/版本变化需重验，具体官方合同及授权实施前核实。 |
| IMG-005 | 工作台主图/副图右键图片编辑器 | 单画布编辑；取消/关闭不保存；保存新版本并保留原图；背景处理复用 IMG-02 DS-08 P0新增本地局部填色（画笔/矩形/椭圆，默认白色、吸管、自定义色、硬度/羽化、撤销）；单画布非破坏性编辑、两级保存和共享SKU引用保护，具体依赖及实施待审计/审批。 |
| DOC-01 | 早期文档与当前产品状态对齐 | 根 README 已在 PR #143 重整；本轮同步文档索引，剩余早期架构/M0 文档需逐份标注历史或现行，不大规模改写技术合同 |

### 3.6 暂缓 / 依赖阻塞（7）

| ID | 功能范围 | 暂缓原因与恢复条件 |
|---|---|---|
| DESK-01 | 桌面版本交付、正式版/可选测试版 OTA | V1.0.0-beta.1 已完成正式可信密钥签名构建，Tag `desktop-test-v1.0.0-beta.1` 指向 `591051b9`；Draft + Pre-release 已建立但未公开发布。V1.0 Windows GUI 正在等待负责人手动验收；Beta OTA 当前 HOLD，须先完成财务正式 API/GUI、GitHub 资产连通性和后端放行检查。V0.8→V1.0 真实 OTA 尚未验收。 | [PR #177](https://github.com/Fan6512/una-seller/pull/177) · [PR #178](https://github.com/Fan6512/una-seller/pull/178) · [V1.0 Beta](https://github.com/Fan6512/una-seller/releases/tag/desktop-test-v1.0.0-beta.1) |
| CBT-02 | C1 首次真实刊登：标准 UP + Net Proceeds + Remote | 当前无真实可销售商品；待负责人准备商品并明确恢复，真实图片上传和官方创建分别授权 |
| CBT-03 | 站点售价/币种、库存、销售条件和店铺模板 | 最小单站点能力已在 PUB-05A 实现；剩余站点模板和映射随 CBT-02 恢复 |
| IMG-01 | 合法素材向 Mercado Libre 官方上传及 Picture ID 管理 | 随 CBT-02 暂缓；独立资产保存由 IMG-01A–E 承接，不另建重复 IMG-01F。当前 PUB-05A 仅消费已验证 picture_id；未来 Go 从 COS 读取图片并 multipart file 调用 POST /pictures/items/upload，核对处理状态、ID 归属/复用范围及产品 revision 后交给刊登流程；真实上传权限、图片使用权和真实商品待验证，不默认让平台抓取 COS URL，不预建海外中转桶。 |
| PUB-03 | 刊登记录、逐站点错误定位、安全重试与防重 | 持久化尝试/防重核心已在 #115 实现；真实逐目标错误和重试验收随 CBT-02 恢复 |
| PUB-05B | 多店多站点批量刊登 | 明确后置；先完成单店单站点真实闭环 |
| ORD-07 | Track718 / 17TRACK 第三方物流 API | 负责人已明确暂缓；保留官方查询和网页入口，不开发第三方 API 适配器 |

### 3.7 候选（5；未立项）

| ID | 候选方向 | 启动条件 |
|---|---|---|
| OPS-04 | 高级运营分析、商品监控、调价策略和报表 | 真实业务数据与人工流程稳定；自动官方写入另行批准 DS-07 仅经营排行/亏损/利润构成等分析设计方向获确认，开发待审计及分阶段授权；调价、监控和其他平台写入仍候选。 |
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
| AI 能力基础层 | AI-CORE | 统一文本生成/翻译调用接口、模型与 Provider 适配、用户凭据隔离及调用治理；不拥有商品业务状态 |
| AI 文案业务 | AI-01/02/03、TR | AI-01/02 为现有商品文案与翻译能力；AI-03 是 AI-CORE 的首个同款组完整业务使用者。业务模块负责事实输入、Prompt、结果校验、候选持久化与质量门禁；人工采纳后由商品模块保存 |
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

**插件化原则：** 先明确模块边界，不先建设复杂插件运行时。第一阶段使用随主程序构建的内置功能模块；AI-CORE 只提供轻量统一调用接口与内置 Provider 适配，AI 业务能力（AI-01/02/03）与模型/服务商适配分离。AI-03 必须通过 AI-CORE 调用，不得在业务代码中散落 Provider endpoint、Key 或供应商特定协议；复用现有 AICopyService、TranslationService 和账号凭据实现，渐进收敛而非推倒重写。任何可能产生费用的调用、额度消耗或自动切换 Provider 均须明确授权。图片处理采用本地开源模型优先、第三方 API 可选的混合路线。

**图片专项决策（2026-12-01，待实施）：** 参考 [CF-ImgHub](https://github.com/TG-Twilight/CF-ImgHub) 的客户端压缩、缩略图及对象存储分离思路；其 AGPL-3.0-or-later 代码不直接移植。采用 COS 国内优先、标准 S3 适配、原图保留、用户内 SHA-256 去重、客户端本地处理及按需缓存；不建设 Workers 网关、CFTransport、优选 IP/CNAME、智能 DNS 或海外中转桶，R2 等仅保留未来适配方向。现状静态证据：[采集箱 App.tsx](../../apps/desktop/src/App.tsx) 的 Amazon 同图高清优先逻辑、[已刊登 PublishedListingView.tsx](../../apps/desktop/src/PublishedListingView.tsx) 的 thumb() 优先 secure_thumbnail、[后端 listings.go](../../backend/internal/meli/listings.go) 的官方图片快照、[刊登 prepare.go](../../backend/internal/publication/prepare.go) 的 Picture ID 输入。当前数据库主要存 URL/元数据，客户端直接通过 WebView 加载，尚无独立磁盘 LRU；真实图片分辨率、COS 网络/签名兼容性及官方图片上传权限仍需验收，不能标记 PASS。

## 5. 部署、发布与安全门禁

- **生产 API：** 固定候选 `c5dc0ffdd2a3ad5562d235b1fe8ccdb380e0957f` 已部署；systemd drop-in `/etc/systemd/system/una-seller-api.service.d/30-egress.conf` 仅作用于 `una-seller-api`。隔离环境 36 项检查及 22 项定向测试 PASS；生产 T+60 订单/物流补偿、Webhook、Worker、容量检查 PASS。T0 完整采样延迟 105.6 秒如实记录，T+120 于 14:21:10 通过，未回滚。GitHub 资产连接超时仍 NOT_VERIFIED；财务正式 API NOT_RUN。
- **数据库：** 0028/0029 对应 PUB-06A 任务链路已在生产运行，Worker T+60 PASS。生产 migration ledger 的 0031/0032/0033 applied 版本号需从部署报告逐项回读后更新；候选包含 SQL 不等于生产已应用。既有 0026/0027/0030 历史状态保留。
- **桌面：** V1.0.0-beta.1 正式签名构建完成，Tag `desktop-test-v1.0.0-beta.1` → `591051b9`；Run 47474625154 SUCCESS，安装包 SHA256 `4f62c356f5dc09c68add112e4b80e7265982b323c9353d60b2f74bee556da78a`。Draft + Pre-release 已建立，未发布；Windows GUI/财务 API 验收待完成，OTA HOLD。#178 已修复后续 Draft 自动生成条件；不重打当前 Tag/制品。
- **PUB-06A：** 0028/0029 任务链路与商品同步 Worker 已启用；首次全店全站点初始化必须由负责人显式点击。本次两店显式启动的10个子任务已全部完成扫描，最新商品/partial分布及剩余验收见 P1 · PUB-06A；#183吞吐优化已合并但尚未部署。2026-12-06 的 42 条 206 分层诊断属只读抽样，不改变本门禁，也不构成 4,024 条 partial 的全量验收。
- **数据完整性：** 已登记两个独立待办（商品详情 sub_status 投影完整性审计、Partial Listing 字段级安全合并），归属 PUB-06A/B 与 PUB-06 范围，均不改业务代码、不建表/字段/迁移、不新增功能 ID；前者依赖是否订阅 `marketplace_items` 的单独批准，后者依赖响应完整性证据的定义。
- **词典：** managed 标记保护正式 active；普通 updater 联网前拒绝；增量 timer 关闭。
- **官方写入：** CBT 商品创建、图片上传、客服回复、纠纷动作和订阅修改均不因代码合并或本台账记录而获得执行授权。WB-06 M2 真实只读探针、COS真实桶访问、M4真实入库与M7真实刊登均按范围另行授权；0037/0038尚未生产应用。
- **仓库许可：** Public + Proprietary；公开不等于开源。许可正文见 [LICENSE](../../LICENSE)，版权权利人为范宾朋（FAN BINPENG）。

## 6. 最近变更记录

| 日期（北京时间） | 变更 |
| 2026-12-07 | #198 Squash Merge（`c41ee526`），最终HEAD `c5bba1af` 六项审核问题闭环、104/104前端测试、完整CI及Ready后签名NSIS smoke/隔离制品上传PASS；DS-04A开发收口，DS-04B获准实施；GUI/DPI/IME/读屏/性能待验收，正式Beta Tag、生产及OTA HOLD不变。 |
| 2026-12-07 | 负责人确认WB-06复制终点为账号级产品库、独立后续刊登；采用后台历史对账重构与IMG-01A/B最小资产闭环并行，提前真实只读探针和单商品纵向验收。#194 Draft `2f5cc1b2` 提交0037持久化根队列，CI 47736452711 SUCCESS；#197 Draft `aa13ab0f` 提交0038资产/引用及原图校验，CI 47736810877 SUCCESS。迁移编号当时已核查、合并前须再核，migrations.go按序各注册一次。O1仍未闭合、实际Worker/存储/真实入库未完成；不接受not_started无条件乐观放行，不提前同店多站点刊登。WB-06/IMG-01A/B移入开发中，87个ID不变。本次仅台账，未合并/生产迁移/真实API/官方写入/OTA。 |
| 2026-12-07 | DS-04A [#198](https://github.com/Fan6512/una-seller/pull/198) Draft HEAD `98a3226d`，8类基础组件、账号设置8按钮迁移、独立开发预览及生产产物排除测试；103/103前端测试、构建/产物隔离PASS，Windows工作流成功但原生构建跳过，Go Backend运行中，整体CI待完成；未独立复审/合并；DS-04B及P1未实施。无业务API、后端、生产、签名、OTA变更。 |
| 2026-12-07 | 负责人批准#196 Squash Merge（`c34e6f5f`）；最终HEAD `8bcb32aa` 五项审核问题闭环、96/96前端测试及构建PASS，Ready后Windows成功（原生构建跳过）；DS-03基础视觉开发正式收口，DS-04公共组件/UI Lab获准实施，GUI/DPI/性能仍NOT_RUN，生产/签名/OTA不变。 |
| 2026-12-07 | DS-03B [#196](https://github.com/Fan6512/una-seller/pull/196) Draft HEAD `e1ca8a42`，图标及动效公共实现、5处调用迁移、现有测试和设计规范，最终CI 93/93及构建PASS，Windows原生构建跳过，未验收GUI/跨平台/性能；不涉及业务合同、依赖、生产或发布。 |
| 2026-12-07 | 负责人批准#193→#195 Squash Merge；合并 `82193b3a` / `bfa93d99`，两轮8项审查意见闭环，Ready后Windows检查成功；DS-02固定范围静态收口、DS-03A视觉基础已合并（90/90前端测试/构建PASS），DS-03B获准实施。原生构建按范围跳过，GUI/性能NOT_RUN，生产/签名/OTA不变。 |
| 2026-12-07 | DS-02报告 [#193](https://github.com/Fan6512/una-seller/pull/193) 固定基线 `7449e975`，已通过#195实际CI清单补齐101/101跟踪路径（2锁文件仅元数据）；DS-03A [#195](https://github.com/Fan6512/una-seller/pull/195) HEAD `1f2a88f8`，45语义Token、10 CSS及现有测试，11份CSS检测、87/87前端测试及构建PASS；均Draft待独立复审，GUI、原生构建与性能未验收，不改业务、生产、签名及OTA。 |
| 2026-12-07 | 负责人批准#192 Squash Merge，合并 `a3895937`；DS-01设计规范/AI开发约束/台账限定范围正式收口，87个固定ID不变；启动DS-02客户端只读审计，禁止业务代码修改、生产写入、签名及OTA变更。 |
| 2026-12-07 | 统一后端生产部署完成：固定候选 `f0b67f4f60c0a197073cebc5d689bd9dc29d5736`，Artifact `8bf26aa6…`；2026-12-06 23:33:22启动，正式切换停机2分48秒（另有早前中止窗口）；0001–0036 Apply 2.93s、38原表36不变+2预期变化，256订单非evidence字段一致，180/181 attempt与149/149 estimate安全改绑。T+120 2026-12-07 01:33:23 PASS，未触发故障恢复。DEPLOYED_WITH_ACCEPTANCE_WARNINGS：认证态API、自然业务样本及独立凭据维护待完成；OTA HOLD，P2/P3暂缓。原始运维回执保留在受保护位置。 |
| 2026-12-06 | DS-01：负责人确认完整设计讨论（Apple桌面、碳黑/蓝、浅色优先、App Shell、工作台、公共组件、图表、Image Studio及P0局部填色/吸管）。新增正式规范与AI开发约束，登记专项路线；文档评审中，未实施DS-02–09，既有业务/部署/OTA状态不变。 |
| 2026-12-06 | 新门禁下 DEPLOY-01/02/03/04 首轮执行回执：生产 Supabase `BEGIN READ ONLY` 实测 PG17.11、连接12/60、锁等待/超过1分钟事务0、38张app表全部RLS、anon/authenticated无app USAGE；254单、18868已刊登、2父run/10子任务全部completed、14587 saved/4024 partial、无过期租约、通知jobs=0。0034表及0035两列不存在；0030待清理0；0036只读预测：146份estimate中137精确V1/6可证补图/3未证，176份attempt中165精确V1/7可证补图/4未证，两个人工确认字段均0，四字段当前V2匹配0；未执行UPDATE/migrate。DEPLOY-01数据库子项PASS，生产主机PID/运行制品/配置/磁盘/健康尚待SSH复核。DEPLOY-02固定源码 `cad1fab23cba574fb45c320d3698e7bb54b94ba2`，相对#191 merge仅文档变化，复用同树完整PR CI；新Artifact未构建（当前执行环境Go1.23.2、GitHub DNS不可达、无PG工具）。DEPLOY-03新鲜加密备份与独立PG17完整恢复/迁移未执行；DEPLOY-04已核对现有证据但保持PREDEPLOY_BLOCKED，尚未达到PRODUCTION_DEPLOY_READY；性能样本不足不再构成阻断。生产未修改、未重启，P2/P3与OTA仍暂停。 |
| 2026-12-06 | 负责人批准简化统一后端发布门禁：取消60分钟API/DB性能基线强制要求，3–5分钟轻量只读抽样尽力记录，缺样NOT_AVAILABLE不阻断；真实身份、健康、权限、容量、锁、任务异常仍阻断。DEPLOY-01/02/03准备工作可一次执行，DEPLOY-04最终复审全强制安全证据后才标记PRODUCTION_DEPLOY_READY并等待单独生产审批。0036前向迁移、停写最终备份、隔离PG17真实恢复/0001–0036两次重放、15秒期限、证据/历史数据保护和回滚边界不变；复用同树CI，不重复已验证测试。P2/P3与OTA保持暂停。 |
| 2026-12-06 | #185/#190/#191 统一后端发布准备与安全验收启动：新增 [UNIFIED-BACKEND-DEPLOY-PREP-20261206.md](../architecture/UNIFIED-BACKEND-DEPLOY-PREP-20261206.md)。主线三项均已合并；#191 PR Go Backend 完整CI在与merge相同Git tree上PASS，但merge push Go job两次被并发取消，docs-only main push Go按scope跳过。相对生产`c5dc0ffd`，当前固定业务差异32个backend文件（+6579/-268）；旧候选`b7d9e3aa` Artifact不含#191，必须重建。上次18:48:25回执为PREDEPLOY_BLOCKED，未执行生产migrate/替换/重启；阻断为60分钟API/DB耗时基线不完整及旧二进制兼容性PARTIAL，现场快照已过时须重新只读核实。0036为finance-v2前向迁移，旧V1二进制不可在迁移后直接回滚；`api migrate` 15秒总Context，需完整0001–0036在恢复PG17上两次演练。生产仍未授权，DEPLOY-01/02/03未全PASS前不申请切换；P2/P3继续暂缓。 |
| 2026-12-06 | PR #191 已按最新 HEAD `cd9c9d57` 的完整 CI（47653500977、47653500992 均 SUCCESS）批准进入 Ready 并 Squash Merge，merge commit `53189b6d35f97af0212933bbe02da17a67ca4de0`。FIN-02A/FIN-02B/OPS-05 财务图片证据解耦标记为**开发完成、已合并、待生产验收**；0036 尚未生产应用。生产前必须完成失败部署复盘、隔离备份恢复演练、停写迁移与回滚演练、热路径性能基线；生产迁移/部署另行审批。其他P2/P3事项仍暂缓。 |
| 2026-12-06 | PR #191 最终独立复审：固定 HEAD `861af30a`，代码层面 Approve、无数据完整性阻断；独立审核者补充 PG17.6 本地实测（3个新增测试、internal/meli、gofmt/vet/build PASS），cbtcategory Windows `%TEMP%` 权限失败在 main 同样存在。PR 正文已更新，列明 0036 前向迁移/回滚限制、revision 409、Collector 一次性重读、热路径性能测量、迁移锁及重复 CI 成本。PR 仍 Draft，待负责人转 Ready/合并审批；生产备份恢复演练、失败部署复盘、迁移及部署单独审批仍未完成。其余 P2/P3 维持暂缓。 |
| 2026-12-06 | P1 财务图片证据解耦独立 Draft [#191](https://github.com/Fan6512/una-seller/pull/191)，HEAD `28fd373b`，4文件；共享 evidence V2 仅排除 image_url，0036 迁移四类精确可证旧证据，保留人工确认金额/来源/时间、成本及计算证据；新增 PG17 真实补图/mock HTTP、迁移幂等、旧失效保护、真实金额变化回归。CI 47641929697 进行中、Windows 47641929932 排队；未实测通过、未合并。0036 属前向证据迁移，旧程序不能直接识别 V2；发布前须停旧写入者、备份、隔离正向及回滚演练并单独审批，不直接以旧二进制回滚。其余P2/P3不启动，生产未操作，固定原候选不变。 |
| 2026-12-06 | 负责人报告#185/#190统一部署失败（回执、根因、运行身份、迁移/回滚状态待核），仅批准将订单图片刷新导致财务证据失效的P1提前至独立修复PR；其余429、商品字段保护、Ding及效率优化仍按原计划暂停/待验。P1完整回归与独立复审后停在合并审批前；未批准重试生产部署，原业务候选保留为追溯基线，后续合并才重新固定候选。此次仅更新台账，未改业务代码、未操作生产。 |
| 2026-12-06 | 负责人确认后端首轮审计仅登记、暂缓开发：FIN-02A/02B/OPS-05图片与财务证据解耦（P1）、ORD-01/03订单429成功前缀持久化（P2）、PUB-06A不完整详情字段保护（P2），以及#183/#184/#188/#190上线性能验收、Ding轮询测量与后续并发优化。等待#185/#190生产部署及相应验收后再由负责人确认恢复。沿用既有功能ID，未改变固定业务候选，未创建修复PR、未改业务代码、未操作生产。 |
| 2026-12-06 | #190 按负责人批准 Squash Merge `b7d9e3aad75d8fba0a6c196670908d03d943c00d`（审核HEAD `aac114da`，最终Review 6210057760；PR CI 47637238829、Windows 47637238803 SUCCESS）。#185（仅WB-06 Phase 2A）及#190标记开发完成、已合并、待生产验收；0034→0035 SQL原blob保留、注册各一次，PG17联合重复迁移/Race/停启恢复均PASS。统一后端候选固定为上述业务合并SHA；main push CI 尚待核对。Phase 2B O1/O2/O3、并行迁移死锁技术债务及大scope完整枚举待办保留。未部署、未执行生产迁移/重启或真实同步；不启用新功能门禁。 |
| 2026-12-06 | PUB-06A 游标生命周期修复登记：独立 Draft PR #190，最新 HEAD `324e2b73`，已同步 main `74ba9fd5`（behind=0）。修复游标有效期与任务活动时间耦合、Worker取消后复用不确定cursor；新增0035（0034已由#185 Draft使用）。最新 PR CI [47610240622](https://github.com/Fan6512/una-seller/actions/runs/47610240622) SUCCESS：Changed Files、Go格式/Vet/全量测试/Build、Race、Worker取消与DB守卫、真实 PostgreSQL 17.12 停库/重启/重启后持久化全部PASS；Windows workflow [47610240682](https://github.com/Fan6512/una-seller/actions/runs/47610240682) SUCCESS，原生Windows编译按scope跳过。首次CI发现测试夹具参数类型不明确，已显式转text并在最新HEAD完整重跑通过。PR已转Ready for review，待独立复审/合并审批；未合并、未生产迁移/部署/重启、未触发真实商品同步。 |
| 2026-12-06 | WB-06 / #185 按负责人授权 Squash Merge，PR HEAD 178846c5，merge commit 50a2e915；PR CI 47635041013、Windows workflow 47635041019 SUCCESS。Phase 2A身份表与0034进入main，尚未生产迁移。PUB-06A / #190 同步main的提交 e3e875fd 将0034→0035注册合并为各一份、按序执行；当前HEAD完整CI 47636556135、Windows 47636556136 SUCCESS。Go全量/Race、PG17重复Apply、真实停库/重启/恢复PASS；最终独立复审后等待负责人合并授权。未部署、未应用生产迁移、未触发商品同步。 |
| 2026-12-06 11:55 | HTTP 206 分层抽样诊断收口、报告统计口径修正与数据完整性待办登记：最终有效抽样 42/42 真实官方 GET 完成（30×206、12×200，无重试、无失败、无 404/429/5xx）；不含此前探针初始化失败尝试（其中1次收到响应后被探针丢弃）。30 条 206 全部无 `X-Content-Missing`、无 `Content-Range`，响应体不小于 200，750 项字段检查未发现已有有效值被覆盖或丢失，结论 `206_LOGIC_PASS`（仅限生产 `c5dc0ffd` 的 30 条 206 样本与 25 个跟踪字段；4,024 条 partial 中仅 30 条完成直接抽样，剩余 3,994 条未逐条验证，保持原状态、不自动补扫、不改写为 saved）。报告统计修正：`sub_status` 记为 `unmodeled_key_discarded_on_unmarshal=30`（非空 22、空数组 8），`cbt_item_id` 记为 `omitempty_omitted_on_marshal=30`，原含义含糊的 `dropped_by_struct_marshal` 拆为四项且 60=22+38 自洽；JSON null 分支本次未触发，仅有代码级证据。新增两个独立待办（sub_status 投影完整性审计、字段级安全合并），归属 PUB-06A/B 与 PUB-06 范围，保持 86 个一级功能 ID 不变。本次生产诊断与本地报告订正未改 Go/TS/SQL 业务代码、未执行迁移、未部署、未重启；台账通过纯文档 PR #189 收口。 |
| 2026-12-06 02:58 | PUB-06A / #183 收口：PR #183（HEAD `d7c21254`）于2026-12-06 02:47:53（北京时间）Squash Merge，merge commit `a2a98d693e7b8ef2c5622840bbf16eefe49b01b5`；PR CI [47520216365](https://github.com/Fan6512/una-seller/actions/runs/47520216365)、Windows workflow [47555737087](https://github.com/Fan6512/una-seller/actions/runs/47555737087)、合并后 main push CI [47555828575](https://github.com/Fan6512/una-seller/actions/runs/47555828575) 均 SUCCESS。标记开发完成、已合并、待生产验收；不代表已部署。生产仍运行 `c5dc0ffd`。生产 PG17 只读快照：2个父run、10/10子任务completed且扫描终页完成；18,611 discovered、14,587 saved、4,024 partial（HTTP 206）、0 pending；无活跃租约/失败/扫描重启/不完整扫描重试。partial详情仍待原因核查与安全补取；Ding/关客户端恢复GUI验收仍待完成。 |
| 2026-12-05 18:06 | FIN-02A / #188 最终增量复审通过并按负责人批准 Ready + Squash Merge：PR HEAD `e3ead237`，merge commit / main 业务基线 `1260550d`。PR CI [47507216649](https://github.com/Fan6512/una-seller/actions/runs/47507216649)、Windows workflow [47507216687](https://github.com/Fan6512/una-seller/actions/runs/47507216687) SUCCESS；合并后 main push CI [47507666483](https://github.com/Fan6512/una-seller/actions/runs/47507666483) SUCCESS。合并内容含5分钟正常调度、独立2小时失败退避、15秒预算保护、deferred聚合状态及两份架构文档同步。**开发完成、已合并、待生产验收；未部署，生产仍运行 `c5dc0ffd`。** |
| 2026-12-05 17:45 | FIN-02A / #184 跨scope公平调度与失败隔离按负责人批准 Squash Merge，PR HEAD `505c7eaf`，merge commit `bbb1027a`。PR CI [47505091887](https://github.com/Fan6512/una-seller/actions/runs/47505091887)、Windows workflow [47505915678](https://github.com/Fan6512/una-seller/actions/runs/47505915678) SUCCESS。代码移除单scope饥饿并隔离scope级失败，后续由#188将正常周期改为5分钟。**仅代码合并，未部署生产。** |
| 2026-12-05 17:31 | WB-06阶段2A / #185 状态核对：Draft HEAD `21ab4fb3`，PR CI 47504668805、Windows workflow 47504668799 SUCCESS；实现migration 0034、owner/merchant canonical与alias身份认领、历史迁移证明和事务防重基础及PG17测试。分支基于较早main，未合并、未部署、无真实店铺API或生产写入；阶段2B仍待实现。 |
| 2026-12-05 17:18 | DESK-06 / #186/#187 状态核对：两项均Draft，#186 HEAD `6179dfab`（CI 47503547998、Windows 47503547925 SUCCESS），#187 HEAD `6004ddf2`（CI 47503589783、Windows 47503589770 SUCCESS），分支均基于较早main。#186进度语义已实现但Ding原生API/动画与独立复审待验；#187先记录三层任务UX合同，完整实现待继续，不标记完成。 |
| 2026-12-05 16:52 | PUB-06A / #183 吞吐优化最新HEAD `7df7982a` 的PR CI 47501295860与Windows workflow 47501295823 SUCCESS；仍Draft、分支基于较早main，待同步主线与最终独立复审。改动保持单API进程最多2个不同scope worker、共享max2在途/1秒起始节拍/429 Retry-After冷却、减少固定空等与重复DB往返、补脱敏阶段耗时；未部署，真实吞吐与官方RTT仍待生产验收。 |
| 2026-12-05 14:48 | AI-03 / #179 最新已核实HEAD `b7936156` 的PR CI 47490873321与Windows workflow 47490873329 SUCCESS；仍Draft且分支基于较早main。当前仅完成首批输出契约/标题长度校验，逐步持久化、CAS、完整生成流程和桌面接入仍待开发；未调用真实Provider、未部署。 |
|---|---|
| 2026-12-05 16:42 | #180 阶段1正式收口：负责人批准 Ready + Squash Merge（16:38:30），合并 `230ec8b1`，8文件与审核 HEAD `28c73831` 的 blob 一致；PR CI 47499547669、Main CI 47500152018 SUCCESS，F1–F8 代码级复审收口；Windows 原生编译按范围跳过。启动 WB-06 阶段2，先做持久化身份和事务幂等，公共台账独立维护，后续代码 PR 不修改此文件。真实 API、历史身份对账、可恢复读取、图片资产及最终导入待验/开发；未部署、未写生产。 |
| 2026-12-05 16:17 | #180 第二轮复审修复后的 HEAD `28eaeae0` 验证完成：CI Run 47498026502 SUCCESS（Changed Files、Go Backend；gofmt、go vet、全量 go test、go build PASS，PostgreSQL 17.12 服务健康）；Windows Run 47498026503 SUCCESS（scope PASS，原生 Windows 编译按范围跳过）；Desktop/Extension 按范围跳过。独立复核确认 F3 UPTIN 未启动/进行中/完成状态 fail-closed、旧变体→新 CBT/UP 全映射与 Family 归一化；200 GET预算、100ms节流、Retry-After冷却及404未知状态测试通过。PR #180 仍 Draft、mergeable、ahead 8/behind 0，等待负责人批准转 Ready；未调用真实店铺API、未写生产。 |
| 2026-12-05 15:59 | #180 第二轮复审同步 main `bd72dc6f`（保留 #182 15:48 与上一轮 15:36 台账记录），修复只读读回的200次GET硬预算、100ms进程内节流、429 Retry-After 冷却；移除恒假断言；集中封装并注明官方 CBTU / MLMU / U ID 格式；文档明确 UPTIN 未启动、400迁移中及404未知状态的 fail-closed 口径。100个Family成员不等于阶段1预算内保证完整读回，阶段2须异步/分批支持大Family。最新HEAD CI待运行，未调用真实店铺API、未写生产。 |
| 2026-12-05 15:48 | #182固定HEAD获批准后Squash Merge为 `96788203`，仅增补生产mkd分组代理；nginx -t/reload及T0/T5/T15各38项检查通过，API/BPF/原任务ID不变，商品已处理1944→2344，无新增dead/expired。路由PASS，合法会话同款组真实业务仍待验，不重启Go/不写DB/不改Worker或出口/不触发Collector/不重建Beta。详见[部署回执](../architecture/NGINX-PR182-DEPLOY-20261205.md)。 |
| 2026-12-05 15:36 | WB-06 / #180 首轮复审 F1–F6 修复：UP 歧义拒绝、官方父子映射及站点 UP 校验、历史 UPTIN 正向迁移核实与统一 Family key、原描述证据/父商品保留、HTTP/PG17 服务层测试；主线同步保留现有台账和其他代码。反向迁移身份核对与数据库防重仍为阶段2门禁。当前新 HEAD CI 与独立复审待核实，未生产写入。 |
| 2026-12-05 15:26 | 生产专项诊断收录：#182 根因闭环、隔离代理测试8/8，Ready待CI与合并；PUB-06A吞吐26/min，FIN-02A实际due76，明确阶段耗时及历史拒绝证据缺口。优先路由，随后观测与独立提速，不改变生产开关或财务门禁。 |
| 2026-12-05 15:01 | 收口 V1.0 后端 T120 最终运行观察：14:21:10 PASS_WITH_T0_DETAIL_DELAY，14:22:20 报告 FINAL_RUNTIME_PASS_LIMITED_ACCEPTANCE，122 样本，未回滚；自然 Billing 4/3/1，死信/过期租约/锁等待/长事务峰值0。保留 T0 105.6 秒完整采样延迟与财务正式 API/OTA HOLD；实机验收与后续开发继续并行。 |
| 2026-12-05 | V1.0 实机首批反馈：指定订单 GUI 金额与生产 DB 一致，PUB-06A 真实初始化运行中；#181 订单详情首批修复、#182 Nginx 模板路由修复、#180 WB-06 来源读取 Draft 已建立。详细只读快照见当前执行顺序；不提前关闭验收。 |
| 2026-12-05 | AI-03 开发启动：Draft PR #179 HEAD `b7936156`，新增同款组专用英文详情契约、ES/PT 60 字符限制校验与回归用例；首批未接入 HTTP、持久化或桌面，CI 待核实。保持现有 Beta 制品不变，不调用真实 Provider。 |
| 2026-12-05 | #178 合并后 Main CI 47477698277 SUCCESS；负责人确认 V1.0 实机验收与后续功能开发并行，AI-03 为下一开发项。继续使用既有正式签名 Beta 制品；财务 API/GUI、真实 OTA、T+120 最终报告及 0031/0032/0033 生产迁移回执保持待核验；不新增功能 ID、不重建客户端、不发布 Release。 |
| 2026-12-05 14:10 | V1.0 联合交付台账更新：#167/#168/#169/#170/#172/#173/#174 全部合并；#177 V1.0.0-beta.1 发布准备已合并，正式签名 Windows x64 构建 Run 47474625154 SUCCESS，Tag `desktop-test-v1.0.0-beta.1` 指向 `591051b9`，负责人本地 minisign/版本绑定/公钥/资产哈希验收通过，Draft + Pre-release 已建立但未公开发布；#178 修复 draft-release 上游 skipped 门禁并 Squash Merge `3f680c53`，PR CI 47476861730、Windows signed_smoke 47476953893 均 SUCCESS。后端固定候选 `c5dc0ffd` 已生产部署，systemd 服务级出口隔离已实施，隔离实验 36 项检查、22 项定向测试 PASS，生产 T+60 订单/物流补偿、Webhook、PUB-06A Worker、容量检查 PASS；T0 延迟 106 秒记录，T+120 后台观察中。正式财务 API NOT_RUN、V1.0 GUI 待负责人验收、Beta OTA HOLD、GitHub 资产超时未 PASS；PUB-06A 首次全量仍未触发。0031/0032/0033 migration ledger 需逐项核对。保留固定 86 个功能 ID；下一开发项 AI-03。 |
| 2026-12-05 00:05 | #164 AI 候选 revision 修复收尾并完成 Squash Merge。PR 同步最新 main `0a6973749d79` 后，最终 PR HEAD `bd238bd534e568344a496331b6967892064e8603`，ahead 3 / behind 0，差异严格保持 2 文件（`AICopyPanel.tsx` 与 `categoryAttributes.test.mjs`，+78/-5）；无重叠改动、无冲突。标准 PR CI [47371640805](https://github.com/Fan6512/una-seller/actions/runs/47371640805) SUCCESS：Changed Files、Desktop Frontend、CBT 类目 headless browser fixture、TypeScript/Vite 全部 PASS；Go Backend / Browser Extension 按范围跳过。Windows workflow [47371640910](https://github.com/Fan6512/una-seller/actions/runs/47371640910) SUCCESS，scope 与既有验证检查 PASS，实际 Windows 原生编译/签名打包按门禁跳过。PR 转 Ready 后于 2026-12-05 00:05（北京时间）Squash Merge，merge commit / main `9cbee979252a3a7e3bdec8fb1e11037cba869ff2`；合并后 Main CI [47371986865](https://github.com/Fan6512/una-seller/actions/runs/47371986865) SUCCESS。代码修复与回归验证完成；未生产部署、未构建/发布客户端。 |
| 2026-12-04 23:41 | WB-02 / PR #166 按负责人批准完成 Ready + Squash Merge。最终 PR HEAD `85d49750`，merge commit `e7c7f5ff2acfbb65d357220887d384346a653fbc`；PR CI `47364850167` SUCCESS（Changed Files、Desktop Frontend、Go Backend PASS；Go vet/全量测试/build、PG17 集成与重启持久化、Desktop editorUx/TypeScript/Vite PASS；Browser Extension 按范围跳过）；Windows workflow `47364850235` SUCCESS，scope PASS，实际 Windows 编译按门禁跳过。开发及合并完成；生产迁移 0033、部署和客户端发布均未执行。Squash merge commit 的 Main CI `47367431293` 在后续台账文档提交到 main 后被取消；最新 main 台账 commit `6483d2f2` 的 CI `47367559428` SUCCESS（Changed Files PASS，Go/Desktop/Extension jobs 因纯文档变更按范围跳过）。PR 精确 HEAD 的完整应用 CI `47364850167` 已 SUCCESS。 |
| 2026-12-04 23:25 | WB-02 / PR #166 最终复审收口：F1 测试数据隔离修复及全部约定 P3 补充完成；最终应用代码 HEAD `fc8ee8ca` 的 PR CI `47363767333` SUCCESS（Go Backend gofmt/vet/全量测试/build、PG17 集成及重启持久化；Desktop editorUx、TypeScript/Vite；Changed Files PASS；Browser Extension 按范围跳过）；Windows workflow `47363767322` SUCCESS，scope PASS、实际 Windows 编译按 windows=false 门禁跳过。独立复审无剩余阻断项；PR 与 main `6b577ca9` 同步，ahead 21 / behind 0、mergeable=true。PR 保持 Draft，未合并、未迁移、未部署，待负责人正式 Squash Merge 授权。 |
| 2026-12-04 23:21 | PR #166 已同步至 main 最新 HEAD `6b577ca9`，GitHub 比较结果 ahead 20 / behind 0、mergeable=true；为触发新 HEAD 的 PR 工作流，补记同步完成状态。当前仅代码/文档，未合并、未执行迁移或部署；CI 以本次提交结果为准。 |
| 2026-12-04 23:18 | PR #166 再次同步 main 最新文档提交 `6b577ca9`（#165 合并与 CI 台账修正）；该提交仅改 `docs/product/FEATURE-STATUS.md`，已将主线最新台账与 WB-02 状态合并，保留 #166 F1/P3 修复记录。main 当前 HEAD `6b577ca9` 的 Main CI `47363270588` SUCCESS；PR 合并 HEAD 的完整 CI 待核验。PR 保持 Draft，未合并、未迁移、未部署。 |
| 2026-12-04 23:16 | PR #165 完成独立复审并按负责人授权 Squash Merge：最终 PR HEAD `92e1b238b39c4924086d0b8b215cbe6bfcac7cf4`，merge commit / main HEAD `569f5ac0ff8b2d863f255c53dee06c16a00c845d`。PR CI `47356816648` SUCCESS（Go Backend、Desktop Frontend、Changed Files PASS；Browser Extension 按范围跳过）；Windows workflow `47356821930` SUCCESS（scope PASS，实际 Windows 编译按门禁跳过）；合并后 Main CI `47359475343` SUCCESS。合并内容包括账号 AI 地址输入提示、固定 422 错误信息、错误分类测试及 AI-CORE 整批部署/回滚门禁。仅代码/文档进入 main；未部署、未执行数据库迁移、未发布客户端、未真实调用 Provider。 |
| 2026-12-04 22:05 | PR #165 最小 P3 代码收尾验收：最终代码 HEAD `300c6ac8ced3a0544210e164212248fedb8a0625` 的 PR CI `47350575368` SUCCESS，Go Backend 的 gofmt/vet/`go test -p 1 ./...`/build、Desktop Frontend、Changed Files 全部 PASS；Browser Extension 按范围跳过，无迁移所以 PG17 停库/重启专项按 scope 跳过。Windows workflow `47350575245` SUCCESS（scope PASS，实际 Windows 构建按门禁跳过）。独立复审待完成；PR 仍为 Draft，未合并、未部署。 |
| 2026-12-04 22:02 | PR #165 最小 P3 修复的首轮 CI `47349967658` 在 Go formatting 阶段发现新增测试函数之间多一处空行，后续 Go test/build 因 fail-fast 未执行；Desktop Frontend PASS，Browser Extension 按范围跳过；Windows workflow `47349967708` SUCCESS（scope PASS）。已删除多余空行，未改测试逻辑；最终修复 HEAD 的 CI 待运行。 |
| 2026-12-04 22:00 | PR #165 最小 P3 收尾：为 `https://api.vendor.example.org:/v1` 增加 `errAccountAIURLFormat` 精确分类断言，为 `https://api.vendor.example.org/a\b` 增加 `errAccountAIURLPath` 精确分类断言；为 `safeAccountAIBaseURL` 增加 legacy boolean wrapper 注释，提示生产调用使用 `validateAccountAIBaseURL`；将同步 HEAD `2868de6` 的 PR CI `47342732672` 与 Windows scope workflow `47342732844` 的 SUCCESS 结果写入台账。未增加前端测试框架、未改 URL 安全策略或 AI-CORE 业务逻辑；本轮新提交 CI 待运行，PR 仍为 Draft。 |
| 2026-12-04 21:15 | PR #165 主线同步及台账冲突修复：以 main 最新 HEAD `36da6c5`（从 `e46e1ec2` 前进的 7 个提交均仅修改本台账）为第二父提交，保留 PR 原 HEAD `a28f4a2` 的全部业务代码及 AI-CORE 整批部署/回滚门禁文档；本台账以最新 main 的 86 个固定功能 ID、WB-06 条目及既有记录为基线，再叠加 #165 的 AI-CORE 状态、CI/PR 信息和本轮同步记录。采用非强推 merge commit；新 HEAD CI 待运行，PR 保持 Draft。未合并 PR、未部署、未执行迁移或真实 Provider 调用。 |
| 2026-12-04 21:14 | WB-06 跨站点重复导入规则经负责人确认后补入台账：同一 CBT merchant_id 下，Legacy 以 CBT parent item ID 去重，MLM/MLB child Item 作为同一 OwnProduct 的站点别名；UP 以 family_id 对应一个 OwnProduct、每个 Siteless U{id} 对应一个 SKU，站点本地 UP/Item 仅登记别名。核实 `meli_store_connections.seller_id` 存 CBT parent/global user_id（merchant_id），`marketplaces` 保存站点 child seller_id。不同 merchant_id 的相似商品只提示疑似重复、不自动合并。增加双向导入顺序、幂等、并发和跨 merchant 防误合并验收项。依据 Mercado Libre 官方 UP Siteless 与 Legacy 多站点说明；本轮仅更新台账，未改业务代码/数据库、未查询生产 DB 或调用真实 API。 |
| 2026-12-04 20:25 | 新增 WB-06「Mercado Libre 独立 seller_id 商品一次性导入账号级产品库」并完成只读代码/API 审查；同步更新 WB-02 的 OwnProduct 加入时间筛选要求。确认 `created_at` 已存在且应用编辑不修改；列表/API/UI 缺少时间字段与筛选。确认导入必须使用独立来源身份映射、补取官方商品描述、按 Legacy CBT parent / UP Family 聚合，并依赖 IMG-01A–D 保存独立图片资产；导入只创建账号级 OwnProduct，不触发目标店铺刊登。主线业务基线 `b5d15ecf` / 台账更新前文档提交 `e46e1ec2` 的 Main CI Run 47309734571 SUCCESS；本次仅文档变更，提交后 CI 未核验。本轮无业务代码、迁移、生产 DB、真实 API、图片上传或刊登操作。 |
| 2026-12-04 17:46 | AI-CORE #163 按负责人授权完成 Squash Merge，merge commit `b5d15ecf5937b33fb126b51f77942e1a7bfd480a`。PR 最终 HEAD `f80172c7` 已同步 #161 最新 main（ahead 19 / behind 0）；标准 CI 47308620569 SUCCESS（Go Backend gofmt/vet/全量测试/build、Desktop、Browser Extension PASS；PG17 集成覆盖，停库/重启持久化专项因无迁移变更按 scope 跳过），Windows workflow 47308620566 SUCCESS（scope PASS，实际构建按门禁跳过）。无新增 API endpoint、数据库迁移或凭据存储；未真实调用 Provider、未部署、未产生外部费用。合并后 Main CI 47309530902 正在运行。 |
| 2026-12-04 17:31 | PR #163 已同步 #161 最新 main：以 main `93d688f9` 为第二父提交创建 merge commit `12818cf96added80289951c2f37399b3c55cea1f`，保留 AI-CORE 功能提交，并合并 #161 的 product-groups 路由、HTTP API 与 WB-04 台账；PR compare 为 ahead 18 / behind 0、GitHub mergeable=true。新 HEAD 标准 CI Run 47308428993、Windows workflow 47308429029 已启动；保持 Draft，待两项 CI 完成及最终独立复审。未部署、未真实调用 Provider、未产生外部费用。 |
| 2026-12-04 17:29 | #161 WB-04 同款组基础模型按负责人授权 Squash Merge，merge commit `93d688f9a1a6e66c477c9f2bf8e6e1f9fc1a6e23`；PR HEAD `cefd4631` 的标准 CI 47304084056、Windows scope workflow 47304084083 均 SUCCESS，合并后 Main CI 47307135077 SUCCESS。规则 A、PG17 回归及桌面工作区代码已进入 main。生产迁移0032、生产部署、客户端签名构建及 OTA 均未批准、未执行。#162 已于此前合并（`57566fcd`）；现推进 #163 AI-CORE 同步 main 与最终复审。 |
| 2026-12-04 14:19 | AI-CORE #163 取消服务商白名单并完成高风险 SSRF 专项审查：实现 `99c4a38b` 的 CI `47279407773` SUCCESS，Go/PG17 集成、Desktop/MV3 通过，PG 停库重启专项按范围跳过；账号自有 AI 统一 OpenAI-compatible Chat Completions + JSON Object，公网 HTTPS 连接期校验所有 DNS 地址并固定拨号 IP、禁用代理和重定向、保留 TLS 校验。收尾补旧 `AI_ALLOWED_BASE_URLS` 非空时启动 WARNING（不记录原值）、允许显式443但拒绝其他端口、DNS 空结果及公网 IPv6 回归。部署检查必须核实生产直连能力、旧变量清理与网络出口隔离；每 owner transport 采用既有128缓存上限及30s idle 回收，暂不扩展连接池架构。收尾 CI 待验证，保持 Draft；未部署、未真实外呼。#164 独立客户端候选 revision 修复 `d23786db` CI `47279100938` PASS，待独立复审。 |
| 2026-12-04 13:32 | AI-CORE 最小基础层独立 Draft PR #163：最新实现 HEAD `8adaa64e` 已通过标准 CI Run `47274237773`（Go Backend：gofmt、go vet、`go test -p 1 ./...`、`go build ./...` 全部 PASS；覆盖 PostgreSQL 17 测试容器）。新增 account-service resolver 注入测试，验证 owner 独立解析、AI/翻译凭据错误互不阻断，以及启用账号凭据管理时不回退全局默认 Key；修复 typed-nil AccountServices 传入 interface 导致的 nil dereference。Windows Desktop Build workflow `47274237763` 成功，按 scope 跳过客户端编译。现有商品 AI 文案和订单标题中文翻译入口已接入 facade；无新增 API endpoint、数据库迁移、凭据存储或 Worker；未调用真实 Provider、未产生外部费用、未部署。PR 保持 Draft；与 #161 同步后再最终复审。详见 [PR #163](https://github.com/Fan6512/una-seller/pull/163) 与 [AI-CORE 设计](../architecture/AI-CORE-MINIMAL-FOUNDATION.md)。 |
| 2026-12-04 | #161 收口独立复审指出的重要 P3：Promote 的触发器 group-row-lock 依赖已写入代码注释；0032 活动唯一索引改为 predicate-aware 升级，重复 `api migrate` 不再重建正确索引，并增加 PG17 OID 稳定性回归；移除最后一个 active 成员后桌面立即隐藏墓碑组并切换选择；采购成本前端正则与服务端边界统一；删除无 CSS 规则的 already-promoted class。空组/墓碑语义明确为仅 owner-scoped API Get/Delete，不提供桌面归档入口。功能/测试 HEAD `b5ae340b` 标准 CI Run 47303297155 SUCCESS（Go/Vet/全量测试/Build、PG17 停库重启与持久化、Desktop 静态测试/TypeScript/Vite PASS；Browser Extension 按范围跳过）；Windows workflow Run 47303297257 SUCCESS（scope PASS，实际 Windows 构建按门禁跳过）。#161 仍 Draft、未合并；生产迁移0032、部署、签名客户端构建及 OTA 均未批准、未执行。 |
| 2026-12-04 16:18 | #161 新增幂等 Promote 生命周期修复回归并完成最终功能/测试 HEAD 验收。测试模拟旧式数据不一致：OwnProduct 已存在但组成员被置回 active；直接 SQL 触发 digest fail-closed，幂等 Promote 复用原 OwnProduct、不覆盖商品内容，在同一事务内重新转为 transferred、重算 active-only digest 并递增 revision/facts_version，组仍从活动列表隐藏。最新 HEAD `02b1b3b1` 标准 CI Run 47295963366 SUCCESS（Go gofmt/vet/全量测试/build、PG17、Desktop 静态测试/TypeScript/Vite PASS；Browser Extension 按范围跳过）；Windows workflow Run 47295963379 SUCCESS（scope PASS，实际构建按范围跳过）。#161 仍 Draft、未合并，等待针对新业务规则的最终独立复审；生产迁移0032、部署、签名客户端构建及 OTA 均未批准、未执行。 |
| 2026-12-04 16:12 | #161 WB-04 按负责人最终规则 A 完成生命周期修复。Create/Add 在 source-first 行锁事务内拒绝已有 OwnProduct 的来源，typed `SOURCE_ALREADY_PROMOTED` 返回准确 source ID，批量 Create 全部回滚；picker 使用 own_product_id 提前禁选。Promote（含幂等已有 OwnProduct 分支）同事务转移 active→transferred，按仅 active 的输入集合重算 SHA-256 digest，递增 revision/facts_version；迁移0032的唯一索引、成员/来源触发器仅认 active，转库来源后续更新/删除不再改变组摘要或历史 lifecycle；collection summary group_id、Store Save/Delete 重算仅限 active；ListProductGroups 仅返回有 active 成员的组，桌面 UI 隐藏 transferred、仅计 active，全部转库后隐藏组但保留历史。补充 PG17 Store/HTTP 测试：转库摘要/版本、转库来源更新/删除、Create/Add 拒绝、批量原子性、全部转库后组隐藏及历史保留；桌面静态测试覆盖 picker 禁选和隐藏 transferred。最新 HEAD `c44187c1` 标准 CI Run 47295038097 SUCCESS（Go gofmt/vet/全量测试/build、PG17、Desktop static/TS/Vite PASS；Browser Extension 按范围跳过）；Windows workflow Run 47295038016 SUCCESS（scope PASS，实际构建按范围跳过）。原有 HEAD `140ef985` 的独立复审 Approve 适用于此前 P2 范围；本轮新业务规则修复等待最新 HEAD 再次独立复审。PR #161 继续 Draft、未合并；生产迁移0032、生产部署、签名客户端构建及 OTA 均未批准、未执行。 |
| 2026-12-04 15:29 | #161 同款组业务边界最终裁决（负责人确认 A）：同款组是采集箱阶段 AI Listing 工作区，不是长期商品关系。成员成功 Promote 后隐藏该 transferred 成员并从 AI 输入/digest 排除；其他 active 成员继续留组；全部成员转出后隐藏活动工作区中的组，但保留 group/member 历史关系及来源、工作稿、OwnProduct，不删除数据。修正最终复审 finding：Create/Add 不得把已存在 OwnProduct 的来源硬编码为 active，应事务内拒绝 `SOURCE_ALREADY_PROMOTED`（含 source ID），picker 依据已有 `own_product_id` 置灰；Promote 需在同一事务内重算仅包含 active 成员的 digest，digest 变化时增加 facts_version，并增加 revision；UI 隐藏 transferred 且仅计 active。新增 P2 仍阻断 #161，待代码修复、PG17/桌面测试、完整 CI 和独立复审；PR 继续 Draft，0032 生产迁移、部署、客户端签名发布均未批准。 |
| 2026-12-04 14:56 | #161 台账引用校正：对照 GitHub 实时元数据，确认 CI 验证基线为 `140ef98582dda70bff427367e325073525d3a63a`，其父提交 `97ade2bcf3ec5ec6870ba6c062cc6de8ceea792f` 是最后一个功能代码提交；两者之间仅修改 `docs/product/FEATURE-STATUS.md`。标准 PR CI Run 47282727933 与 Windows workflow Run 47282728103 的 `head_sha` 均精确对应 `140ef985`，均为 SUCCESS；Windows scope PASS，实际构建按范围跳过。已修正总览及 WB-04 状态行，明确区分功能代码提交与 CI 验证提交；14:35 历史记录保留原当时 CI 引用，不回写历史。PR #161 仍为 Draft、未合并；生产迁移0032、部署、签名客户端构建及 OTA 均未批准、未执行。 |
| 2026-12-04 15:12 | #161 台账同步提交 `5942aff1` 的 CI 已完成：标准 PR CI Run 47288082641 SUCCESS（head_sha 精确对应 `5942aff1`；Changed Files、Go Backend、PG17、Desktop Frontend 全部 PASS，Browser Extension 按变更范围跳过）；Windows workflow Run 47288082542 SUCCESS（同一 head_sha；scope PASS，实际 Windows 构建按范围跳过）。总览与 WB-04 行已统一引用 `5942aff1` 及其 CI 运行记录；最后功能代码仍为 `97ade2bc`。本次跟进仍仅修改台账引用，不改业务代码；PR #161 保持 Draft，最终独立复审有新 P2 阻断，未合并，0032 未生产迁移、未部署、未发布客户端。 |
| 2026-12-04 14:35 | #161 独立复审 P2 修复完成。P2-1：同款组分栏使用 `workbenchGridTemplateColumns(split.ratio, 250, 320)`，新增纯函数测试验证 30:70、50:50、70:30 实际列模板；拖拽/键盘分隔条状态现在驱动网格。P2-2：新增 `ErrSourceAlreadyGrouped` / `SourceAlreadyGroupedError`，仅将唯一索引 `product_group_members_source_active_unique` 映射为 `SOURCE_ALREADY_GROUPED`，并返回冲突 `source_product_id`；revision CAS 独立映射 `PRODUCT_GROUP_REVISION_CONFLICT`。采集列表 `Summary.group_id` 只暴露 active/transferred 有效归属；picker 对已分组来源置灰，竞态冲突时只取消冲突来源、保留其他勾选并刷新标识；所有 409 revision 冲突要求读回核实。补充 Store/HTTP PG17 测试、桌面 UI/纯函数测试。标准 CI Run 47282188773 SUCCESS，Windows workflow Run 47282188752 SUCCESS（按范围跳过实际构建）。GitHub PR base 已刷新至 main `f0ec4107`。复审发现的 P3 查询分页、digest schema/字段语义、cost regex、迁移残留记录为非阻塞后续项，未扩大本次范围。#162 当前已是 CLOSED + MERGED（merge commit `57566fcd`），无需再次关闭。#161 保持 Draft，等待最新 HEAD 独立复审及负责人合并审批；未执行生产迁移0032、部署或客户端发布。 |
| 2026-12-04 12:07 | 正式确立 AI-CORE → AI-03 依赖：AI-CORE 先以独立 PR 交付最小统一文本生成/翻译调用接口、模型/Provider 适配边界、用户凭据隔离及调用治理；复用 AICopyService、TranslationService、accounts.AI / accounts.Translation，不重写已验证能力。AI-03 在该接口合并后作为首个同款组完整业务使用者，通过统一接口完成成员三语标题、组级详情及翻译、逐步候选持久化和独立重试；业务层不得绑定具体 Provider/Endpoint/Key，不新增 Worker。AI-01/02 后续渐进迁移；不建设动态插件市场、微服务、Agent/复杂工作流或通用计费平台。付费调用与自动切换 Provider 必须明确授权。未新增功能 ID，仍为 85 个。 |
| 2026-12-04 11:45 | WB-04 PR #161 已同步 main `f0ec4107`，merge commit `82a46ae3`，台账更新 commit `944e8668`，GitHub mergeable `clean`。最终标准 CI Run 47265406373 SUCCESS：Go Backend gofmt、go vet、全量 Go tests/build、PostgreSQL 17 持久化 fixture、停止/重启 PostgreSQL 后数据验证全部 PASS；Windows workflow Run 47265406369 SUCCESS，scope 判定无需实际 Windows 构建。最后补充的来源删除触发器会先清空 `input_digest` 并增加 revision/facts_version，Store.Delete 在同一事务重算剩余有效成员摘要；直接 DB 删除保持空摘要 fail-closed。PR 保持 Draft，未转 Ready/合并；桌面交互尚未接入；未执行生产迁移0032、部署或真实刊登。 |
| 2026-12-04 11:20 | FIN-02A #162 账单证据一致性修复 Squash Merge：PR HEAD `171d2fa5416cac0b004b813b6d6999280ff773a9`，merge commit `57566fcdac6cfc13b62f77265913abdbaadd40d0`。修复仅在同一事务内、严格验证实际胜出的等价 Billing 快照后重绑原有效 V3 估算 evidence；不放宽资格门禁、不改变金额/计算摘要/观察时间/attempt 预算。PR HEAD CI 47252198166、Windows Desktop Build 47252198288、合并后 Main CI 47255211521 全部 SUCCESS。标记开发完成、已合并、待生产验收；未部署、未迁移、未改配置、未触发 Collector，生产验收仍需单独审批。 |
| 2026-12-04 09:54 | #159 P0 竞争修复限定范围收口；四轮自然 pass 与数据库对账 PASS，busy retry NOT_EXERCISED，不重复部署或测试。按实际生产候选源码纠正预计利润门禁：合格的带风险 billing_estimate 可计算预计利润，人工确认优先，实际结算独立。生产只读复核 147 单/135 paid、53 estimates、完整估算输入 1 单，目标样本 evidence 一致，条件性利润复算 ¥33.34；Go 计算摘要未独立重算，正式用户会话 GET/GUI NOT_RUN，付款释放 pending，不写实际结算。V0.8.0 已有预计利润与风险提示代码，先核验现有客户端，不发布新版本。详见 [审计附录](../audit/UNA-BILLING-COLLECTOR-159-NATURAL-OBSERVATION-20261204.md)。 |
| 2026-12-04 09:51 | PR #160 独立复审与修正：合并 main（`814a7530` → `6f6c753f` → `7219c8b`，main 每轮 #159 台账提交都会在同一表格顶部追加行，冲突始终仅此文件；保留 #159 自然采集记录与阶段1B 记录，删除重复的 23:05 行及粘连两行的字面量 `\n`）；main 之后又前进到 `6f6c753f`，再次正常合并后冲突消解，GitHub mergeable 由 CONFLICTING/DIRTY 恢复为 MERGEABLE/clean。修正不准确的"组合报价"表述：商品与 SKU 路径固定 `package_count=1`、各自独立报价，不存在合计采购成本的组合上下文，`quoteTarget` 的合计成本/显式包裹数仅为单元函数入参、无调用方传入。新增直接测试 A=20+2=22、B=30+2=32（同单两个 SKU 仍分别 22/32）。CI run `47246499235`（HEAD `77ea0c1e`）：Go Backend（gofmt/vet/全量测试/build/PG17）SUCCESS；Desktop Frontend 首次 `ordersScope` headless Chrome fixture 断言失败（30s 超时窗口），同 HEAD 重跑通过。保持 Draft，无生产迁移/部署/真实刊登。 |
| 2026-12-04 09:27 | #159 自然 Collector 证据收口。负责人本地 journal 只读取证：01:15–07:50 窗口内 4 轮 `result=ok`，合计 33 targets、30 done、3 review、0 deferred、0 retries；`ErrOrderBusy/request_busy` 均为 0，ActiveState=active、PID 995488、NRestarts=0。重试分支 NOT_EXERCISED；此前 19:29 的 busy/deferred=10 本窗口未复现。补充 Supabase `BEGIN READ ONLY` 快照截至 09:29:51：147 单、59 attempts（53 done、6 review）、53 estimates，均带 `shipment_membership_unknown`。指定订单 2000019697477114 已于 09:22:23 自然生成 USD 7.90 estimate，billing/relation durable attempts 各 1，但 Shipment HTTP 401、官方归属不可用，`expected_profit_confirmation` 与 `order_profit_confirmation` 仍为空。此前按 estimate `observed_at` 分组出现的 1 条差异已对账：`retry_unix - 2 小时` 反推后，数据库逐轮 done/review 与 journal 完全一致；第一轮一笔估算保留了早于本轮的 Billing `CheckedAt`，与复用有效 preview 的实现路径一致。完整附录：[UNA-BILLING-COLLECTOR-159-NATURAL-OBSERVATION-20261204.md](../audit/UNA-BILLING-COLLECTOR-159-NATURAL-OBSERVATION-20261204.md)。 | 
| 2026-12-04 09:12 | #159 部署后自然 Collector 轮次数据库只读核验：`meli_orders` 共 147 单，53 条 billing attempt（48 done、5 review/estimate_gate_rejected）、48 笔估算；估算观测时间四批为 01:22:27（5）、03:22:23（10）、05:22:23（5）、07:22:23（9），每批估算均 done，时间序列符合每 2 小时 +37 秒调度相位。四批 durable billing/relation attempts 均逐单为 1；全库最大值均为 1。48 笔估算均有 `shipment_membership_unknown` 风险。jobs/dead/expired leases 均为 0，当前 DB lock waiters=0。目标订单 `2000019697477114` attempt/estimate 均为空。Supabase 日志仅含 pgbouncer/postgres/supavisor，无法代替应用 journal；`retries=N` 需本地 AI 只读取证，重试分支状态仍 NOT_VERIFIED。SQL 均使用 `BEGIN READ ONLY`。 | 
| 2026-12-04 08:32 | PR #160阶段1B：基于eaed1554正常合入main 67ea27bf，仅解决台账冲突，保留FIN-159及阶段1A记录，0031不变。Go统一有理数计算、模式/继承/恢复自动、只刷新未转库自动值、事务快照和CAS已实现；新增包裹/精度/并发/回滚/FIN隔离回归，前端52项测试及TS/Vite通过；Linux全量/PG17验证结果见PR #160最新HEAD检查和PR描述，保持Draft等待独立复审，无生产操作。 |
| 2026-12-04 01:22 | #159 独立生产候选部署完成：revision `77566cbd`、Artifact 15735039356、二进制 SHA256 与批准值一致；PID 995488、NRestarts=0；api.env SHA256、unit/effective unit/运行环境指纹前后不变，Collector=1。T+0/5/15/30/60/120 全部 PASS，回滚未触发；未迁移、未改环境变量/unit、未手动触发采集或人工写财务。启动首轮 targets=10、done=9、review=1、deferred=0、retries=0。T+120 未覆盖下一次定时轮次（预计约 01:22:19），截至台账更新时该自然轮次尚未取得只读证据，需继续核查。部署报告：`C:/tmp/una-fin159-deploy-20261203/DEPLOYMENT-REPORT.md`。 |
| 2026-12-04 00:06 | 商品工作台 V2.2 阶段1A 独立复审与回归修复：PR #160 HEAD `1b41c4a4`，CI run 47146028866 SUCCESS（Go fmt/vet/unit/build、PG17 restart、Desktop Frontend）；编辑器 16/16，CBT 属性浏览器 fixture 1/1。修复 SKU 依赖 PACKAGE_* 被误计为统一包装字段已覆盖的问题，增加 UI 显式警告；修复保存/放弃后 Tauri 关闭保护仍读到旧 dirty ref 的重复弹窗风险。Windows workflow 47146028588 复用既有验证并通过 scope 检查，实际编译跳过；无生产迁移/部署/真实刊登。PR 仍为 Draft。 |
| 2026-12-03 23:05 | 负责人明确批准部署 #159 候选 `77566cbd`。已重新下载 Artifact `15735039356`，压缩包大小 9,530,542 bytes；内含二进制 SHA256 `22fc04fc86a51426dae3c8bce3b4d4729ab81833cc5bdbc1d8fb31c2ab3c0ea4`，ELF x86-64、Go 1.26.11、Linux/amd64、`vcs.revision=77566cbd`、`vcs.modified=false`，与固定候选一致。当前 ChatGPT 执行环境未提供生产 SSH 会话/密钥，故本轮未上传、未部署、未重启、未改配置或数据库；生产仍为 `e3f2c038`，Collector 保持开启。候选已获批准，等待通过用户本地受控 SSH 环境执行。 |
| 2026-12-03 22:57 | FIN-02A #159 独立 Linux 生产补丁候选构建及产物验收 PASS。生产基线 `e3f2c038`，仅移植两个已审查 Go 运行时代码文件，候选提交 `77566cbd`；Go 1.26.11 / Linux amd64 / `vcs.modified=false`。GitHub Actions Run 47131579990 SUCCESS，Artifact 15735039356；SHA256 `22fc04fc86a51426dae3c8bce3b4d4729ab81833cc5bdbc1d8fb31c2ab3c0ea4`。未部署、未重启、未修改配置或数据库；候选待负责人生产部署审批。 | 
| 2026-12-03 22:53 | 商品工作台 V2.2 阶段1新增包装属性唯一映射：工作台只保留 g/cm 包装输入，官方 CATEGORY PACKAGE_* 属性从手工表单和 SKU 规格中隐藏；刊登准备阶段依据当前官方类目规则与允许单位转换映射。新增单位换算/非法规则测试；PR #160 CI run 47132404310 PASS（Go Backend/PG17、Desktop Frontend）；Windows 构建按门禁复用既有验证并跳过，未执行生产迁移或部署。 |
| 2026-12-03 22:21 | 商品工作台 V2.2 阶段1继续推进：采集箱/产品箱独立分栏 30:70、50:50、70:30 吸附并分别记忆；未保存修改统一提供保存并继续/放弃/取消，Tauri 窗口关闭拦截。PR #160 持续 CI 验证；未做生产迁移、部署、图片上传或真实刊登。 |
| 2026-12-03 22:16 | FIN-02A Collector P0 竞争修复：PR #159 `42ca6498` Squash Merge，main 提交 `16eb6e6c`；CI 47115810855（Go/PG17）及 Windows Desktop Build 47115810785 均 PASS。补充 37 秒调度相位、未发送 `ErrOrderBusy` 最多 3 次 1/3/7 秒 admission 重试、聚合 `retries` 计数及架构合同。仅代码/文档合并，未构建生产候选、未部署、未重启、未手动触发采集。 |
| 2026-12-03 21:05 | 商品工作台 V2.2 阶段1启动：阶段1A 账户级定价设置开发中，新增打包费/阶梯利润率/自动与手动汇率的持久化 API 和设置页。因打包费计费单位尚待确认，自动目标净回款计算与商品数据写入保持关闭；本批无生产迁移/部署。 |
| 2026-12-03 18:36 | FIN-02A 生产只读复核：138 单、126 paid；92 个 eligible/8 scopes；10 attempt（9 done、1 review）、9 estimates、82 未尝试；9 笔均有 shipment_membership_unknown，0 笔可计算利润。首个 scope 26 单，已处理排序 1–10；指定订单排序第 25，当前预计第三轮触达。Collector 保持开启；本次仅查询，无生产写入。 |
| 2026-12-03 17:29 | Billing Collector 启用：仅设置 UNA_SELLER_BILLING_COLLECTOR_ENABLED=1 并重启既有 API，PID 902078、NRestarts=0；首轮 targets=10 done=9 review=1 deferred=0。每 2 小时、每 scope 最多 10 单，未插队、未手工写净额。 |
| 2026-12-03 17:15 | 官方应用配置只读复核：DevCenter 页面截图显示 16 个一级主题选中；应用级 API 仍 403 caller_not_user，三家卖家授权 scopes 各 20 项且较基线无变化。应用级机器核验仍 NOT_VERIFIED；未刷新 Token、未重新授权、未改生产配置。 |
| 2026-12-03 16:06 | #157 独立候选 e3f2c038 T+120 完成：400=891 unsupported_topic、503=78 topic_disabled；capacity 拒绝 0，订单/物流自然通知各 1 条 committed，补偿无死信。[回执](../architecture/WH-157-WEBHOOK-REASON-DIAGNOSTICS-DEPLOY-20261203.md) |
| 2026-12-03 | FIN-02A V3 独立候选 729072e3 部署并应用 0030；清除旧派生 attempt/estimate，保留订单主数据、成本、人工/实际财务字段及固定汇率。后续以独立 #157 候选 e3f2c038 运行；Collector 后经单独批准开启。 |
| 2026-12-03 | 本次将重整前完整台账快照归档至 [FEATURE-STATUS-ARCHIVE-20261203.md](FEATURE-STATUS-ARCHIVE-20261203.md)；本文件只保留当前状态与近期关键变更。 |
| 2026-12-03 | 商品工作台 PACKAGE_* 隐藏属性映射边界：专用包装字段承接官方隐藏属性；后端仅放行 hidden 标签，继续拒绝 read_only/fixed/multivalued 和 CHILD_PK/CHILD_DEPENDENT。新增 Go 与 UI 单一输入源回归测试，最新 CI 待验。 |
| 2026-12-02 | #154 Pack/Shipment 只读诊断 Squash Merge 49585b18；限定范围诊断 PASS，完整群组费用归属仍 BLOCKED，不自动分摊。 |
## 7. 历史记录与产品文档

- [2026-12-03 重整前完整台账快照（含本次重整前的过时状态与历史记录）](FEATURE-STATUS-ARCHIVE-20261203.md)
- [2026-11-30 重整前完整台账快照（含历史变更记录与 Mermaid 流程图）](FEATURE-STATUS-ARCHIVE-20261130.md)
- [产品工作流与商品编辑器](PRODUCT-WORKFLOW-AND-EDITOR.md)
- [技术路线 Delivery](../architecture/DELIVERY.md)
- [架构原则 Foundation](../architecture/FOUNDATION.md)
- [领域模型与执行契约](../architecture/DOMAIN_AND_EXECUTION.md)
- [完整文档索引](../README.md)

---

**维护要求：** 新需求先分配唯一 ID；开发开始时在原 ID 上记录 PR；合并后按实际部署/验收迁移状态；只有约定范围真实验收 PASS 才能标记已完成。任何时候只维护一份当前状态，不在历史归档中继续追加新进度。
