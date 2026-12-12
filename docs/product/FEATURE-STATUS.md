# UNA Seller · 功能状态总台账

> **唯一现行状态入口** · 更新时间：2026-12-11（北京时间）
>
> 产品范围：Mercado Libre CBT 跨境运营 ERP。主链路：采集 → 工作稿/产品库 → AI 整理 → CBT 刊登 → 已刊登管理 → 订单、物流、售后与财务。
>
> **固定功能 ID：90 个，全部保留。** 本文件记录当前状态、下一门禁与执行顺序；不再把每次 PR 的完整审查日志堆在现行台账。历史细节见 [2026-12-08 重构前快照](FEATURE-STATUS-ARCHIVE-20261208.md)、[2026-12-03 归档](FEATURE-STATUS-ARCHIVE-20261203.md) 和 [2026-11-30 归档](FEATURE-STATUS-ARCHIVE-20261130.md)。

## 1. 当前项目快照

| 项目 | 当前已核实事实 |
|---|---|
| 仓库 | [Fan6512/una-seller](https://github.com/Fan6512/una-seller)，Public 仓库、Proprietary Software 专有许可；公开仓库不代表开源 |
| 本次台账核对基线 | `fdd7e6a5cf630481df15b5fadcf6cd496ccfb074`（main，含 #223、#226、#228）；非生产 revision |
| 证据口径 | 以精确 PR HEAD 的实际执行 job 和部署回执为准；文档／scope 通过不等于产品验收 |
| DS-06C | PR [#207](https://github.com/Fan6512/una-seller/pull/207) 已 Squash Merge，merge `1705e9763d63584e43234b35ce85bf2774486652`；代码 HEAD `c314b1bf`，文档 HEAD `8b9ec96d`。PR CI [48079780101](https://github.com/Fan6512/una-seller/actions/runs/48079780101) SUCCESS；174 项前端测试、editorUx 42/42、托管图片墙 35/35、TS/Vite、生产性能门禁与滚动几何门禁通过。Windows workflow [48079780236](https://github.com/Fan6512/una-seller/actions/runs/48079780236) SUCCESS，但原生 Tauri/签名按 scope 跳过；不等于真实 WebView2 验收 |
| 生产后端 | 固定 revision `f0b67f4f60c0a197073cebc5d689bd9dc29d5736`；部署及 T+120 运行观察通过，生产迁移 0034–0036 已应用。认证态业务 API 仍有 NOT_RUN 项；不因健康检查通过而声称业务全验收 |
| 生产 Schema / 图片 | 0038–0041、0042（店铺别名）、0043（批量复制底座）已进入代码主线；未取得这些迁移的生产 applied 证据，不推断已部署 |
| 桌面客户端 | DS-06 收尾 [#212](https://github.com/Fan6512/una-seller/pull/212)、[#214](https://github.com/Fan6512/una-seller/pull/214)、订单详情 [#181](https://github.com/Fan6512/una-seller/pull/181)、工作台与全局 UI [#218](https://github.com/Fan6512/una-seller/pull/218) 已合并；[#220](https://github.com/Fan6512/una-seller/pull/220) 店铺别名与 0042 已合并（`2b1495d9`）。固定 Beta.1 制品不覆盖；[#216](https://github.com/Fan6512/una-seller/pull/216) Beta.2 `897aba02` 为旧 Windows QA 包，不含 #217/#218/#220 与 DESK-08 修复。[#223](https://github.com/Fan6512/una-seller/pull/223) DESK-08 第二轮修复与 Windows 实机验收已通过（用户于 2026-12-11 确认；逐项日志未附）。运行时代码 HEAD `2f6bbf22` 的完整 CI/Race PASS（48740435566）；Windows NSIS QA artifact 16499654985 已核验，用户于 2026-12-11 确认 Windows 实机验收通过（逐项日志未附）。PR 分支已同步 main 的 #226 文档提交；后续仅文档更新，当前精确 HEAD 的 CI/Windows 检查以 PR Checks 为准，合并前必须全绿。代码及增量复审无源码阻断；不发布/不 OTA |
| 商品复制 | P0；单件 A–D 已合并；D3.5B [#227](https://github.com/Fan6512/una-seller/pull/227) 已合并（0179701e），D3.5C [#230](https://github.com/Fan6512/una-seller/pull/230) 为 Draft。D3.5B 内部批次 API/幂等/状态/原子取消完成；精确代码 HEAD `ff29a43c` 的 CI [48745248881](https://github.com/Fan6512/una-seller/actions/runs/48745248881) SUCCESS，PG17 联合专项 46/46、0 SKIP（D3.5B 14/14），100 条取消实测 39.99 ms；Windows scope [48745248826](https://github.com/Fan6512/una-seller/actions/runs/48745248826) SUCCESS，原生 Tauri 按 scope 跳过。公共批次 API 编译期关闭（503）；0043 无生产 applied 证据，不推断当前运行库已迁移。 |
| 对象存储 | 通用 S3 适配器和隔离 MinIO 证据已具备；正式厂商/区域选择、追加区域测试及生产接入按负责人决定暂缓 |
| 开放 PR | [#216](https://github.com/Fan6512/una-seller/pull/216) 旧 Windows QA 候选、[#221](https://github.com/Fan6512/una-seller/pull/221) 售后工作台（Draft）、[#230](https://github.com/Fan6512/una-seller/pull/230) D3.5C 批次协调与分组（Draft）、[#229](https://github.com/Fan6512/una-seller/pull/229) DESK-08 台账补记。#179 AI-03、#171 验收文档、#156 发布自动化暂不占当前线；#194 已替代、禁止合并。 |

## 2. 当前执行路线

后端功能与客户端设计优化并行开发、分别合并；客户端 UI 收尾不等待 WB-06E。批量复制只在 D3.5 的 API 和状态口径确定后，于 D3.6 接入桌面端。功能状态与证据仍以第 4 节固定 ID 登记为准。

### 2.1 后端线

1. **P0 · WB-06 商品批量复制：D3.5A/B 已合并，D3.5C 开发中。** [#210](https://github.com/Fan6512/una-seller/pull/210) D3.2、[#213](https://github.com/Fan6512/una-seller/pull/213) D3.3、[#215](https://github.com/Fan6512/una-seller/pull/215) D3.4A、[#222](https://github.com/Fan6512/una-seller/pull/222) D3.4B 均已合并；D3.4B 仅 Schema 与隔离 PG17 验证，未执行生产迁移。D3.5A [#225](https://github.com/Fan6512/una-seller/pull/225) 已 Squash Merge，merge SHA `d89171616c13c487dd676fbd82c81457e4e92600`；同步 main 后精确 HEAD `41d6f8d2` 的 CI [48707413315](https://github.com/Fan6512/una-seller/actions/runs/48707413315) 与 Windows scope [48707483718](https://github.com/Fan6512/una-seller/actions/runs/48707483718) SUCCESS，D3.4B+D3.5A PG17 32/32、0 SKIP。已合并 [#227](https://github.com/Fan6512/una-seller/pull/227) D3.5B：内部 owner-scoped 批次 create/query/cancel、规范化幂等、持久统计、原子取消；公共批次路由 hard-disabled，内部测试仅在隔离 `_test` DB 创建不可领取的 Batch / Coordinator / Child fixtures。上一轮精确代码 HEAD `ff29a43c` 的 [CI 48745248881](https://github.com/Fan6512/una-seller/actions/runs/48745248881) PG17 联合专项 46/46、0 SKIP（D3.5B 14/14）；合并提交为 0179701e。D3.5C [#230](https://github.com/Fan6512/una-seller/pull/230) 仅包含基础逻辑与测试，D/E/F 未开始。C/D 必须同步实现 GET 预留、Lease fencing、容量约束和失败收口；D3.5F 完整验收并另行批准前禁止真实批次执行。不恢复 #194，不将复制变成持续同步或直接刊登。本轮未执行生产迁移/部署。
   - **D3.5C 分项审查。** 先区分单步暂停、累计容量超限与真实身份冲突。单步达到 200 次 GET 或 90 秒时保留进度，不记失败、不释放未完成分组。累计 4096 次 GET、16 MiB 证据分别核算，超限保留已完成结果，不自动拆批。
   - **恢复与释放。** 依照 [D3.4A 事务设计](../architecture/WB-06D-3.4A-DATA-MODEL-TRANSACTIONS.md)，在 Family 成员读取中途暂停并重启，验证能从下一成员继续、复用已验证映射、逐行复核锚点。验证 UPTIN 等待、授权变更、租约失效及取消竞争后，才可按商户原子封存并创建分组与子任务。
   - **2026-12-12 · D3.5C 待审增量。** [#230](https://github.com/Fan6512/una-seller/pull/230) 为基础，依次审查 [#233 暂停分流](https://github.com/Fan6512/una-seller/pull/233)、[#234 单份 Family 证据容量](https://github.com/Fan6512/una-seller/pull/234)、[#235 直接 UP 成员续读](https://github.com/Fan6512/una-seller/pull/235)、[#236 首个断点保存与重领](https://github.com/Fan6512/una-seller/pull/236)、[#237 预留后复核超时与取消](https://github.com/Fan6512/una-seller/pull/237)。均为 Draft，后一项基于前一项分支。合入主线前分别核对目标分支、增量差异、独立复审及最新提交 CI，尤其注意父项 squash 后的提交历史。
   - **验证边界。** #237 提交 0b3833fc 在本地隔离 PG17、模拟来源下运行 `go test ./internal/meli -count=1 -run 'TestCopyBatchPlan|TestWB06D35C|TestWB06D35BBatch(Cancel|APIAndWorker)'`，28 个顶层用例通过，0 跳过。新服务实例重领覆盖尚未保存其他行证据或分组的直接 UP 断点。未验证进程重启、Legacy 续读、跨行证据总量和自动调度。#233–237 的基线非 main，未触发主线 CI。Worker 和公共批次接口仍关闭。
   - **后续顺序。** D3.5D 负责子任务重新核验与商品事务，E 负责异常恢复和部分成功结算，F 验证容量、单件优先与开关。逐项提交 Draft PR，列出基线和依赖，等负责人审查合并。D3.6 桌面接入及后续验收仍按下节门禁执行。
2. **P1 · PUB-06A / ORD-01 同步可靠性。** PUB-06A 两店 10/10 子任务完成；历史 18,611 discovered、14,587 saved、4,024 partial、0 pending。42 条分层抽样（30 条 206、12 条 200）不代表全量；保留 partial，不自动重扫。先量测订单到达至可见、分页、429、成功前缀持久化与续跑，观察商品同步吞吐、前台延迟和 Ding 恢复；不先提高并发，不以减少请求为由漏订单。

### 2.2 客户端线

1. **P0 · DS-06D 已刊登商品页收尾。** #211 共享图片、#212 定价设置与 #214 已合并；#214 已重放到 main `969e89a1` 后 Squash Merge（merge `2b2074bd`）。精确 HEAD CI [48457009955](https://github.com/Fan6512/una-seller/actions/runs/48457009955) PASS，Windows scope [48457009944](https://github.com/Fan6512/una-seller/actions/runs/48457009944) 的 29 项检查 PASS、`windows_mode=none`。店铺/站点、Family/Listing、当前页搜索及未保存保护已完成代码收敛；计划内 UI 范围冻结，进入 V1.0 Windows 集成实机验收。
2. **V1.0 UI 代码已收尾，转验收。** [#218](https://github.com/Fan6512/una-seller/pull/218) 紧凑工作台、选择器与站点标签已合并。[#220](https://github.com/Fan6512/una-seller/pull/220) 店铺管理已合并：统一「自定义名称 → 官方昵称 → seller ID」，0042 与 owner-scoped PATCH；不改变授权、官方昵称或店铺身份。原生客户端的保存/清空、改名后全局显示和授权恢复待验证；别名写入只在匹配含 0042 的隔离后端验证。
   - 店铺管理后续（[#228](https://github.com/Fan6512/una-seller/pull/228)）：已合并（`fdd7e6a5`）、未部署；原生 Windows 验收未运行。批准沿用紧凑列表；站点显示由 UNA Seller 云端按登录账号和店铺保存（需 0044），应用于订单、已刊登、运营中心站点选择；其他设备改动在重新打开客户端或重新登录后读取。本机写入确认后只更新对应站点；忙碌时不发送，单店结果未知只锁该店并按站点读回。全部站点汇总数据不变，站点筛选项按隐藏偏好收缩；全店同步、平台授权及实际刊登目标不变。原站点恢复绑定时，同账号同店的显示偏好保留。上线前须通过[站点偏好网关与 0044 门禁](../architecture/CLOUD_GO_API_DEPLOY.md#站点显示偏好发布门禁228)。改名线上端到端验收仍待核对网关、后端版本及 0042。

3. **P0 · 关闭异常（DESK-08，见 [#223](https://github.com/Fan6512/una-seller/pull/223)）。** 第一轮修复 destroy capability、重复关闭、保存超时与通知去重；第二轮补齐 destroy 失败/挂起恢复、审批期间状态锁、导航失败保留 dirty、主写入与旧键清理隔离。已完成：关闭失败回到 idle、8 秒 destroy 看门狗、重试/干净态原生 fallback/二次确认强制关闭；审批期间不占用 leaveGuard；导航成功后才清 dirty，失败恢复原意图；三编辑器统一 20 秒写超时与中文未知结果提示；通知卸载前 flush 并对失败写入重试。Tauri capability 显式授予 `core:window:allow-close` 与既有 `core:window:allow-destroy`，并增加权限回归断言；App.tsx 变更触发 Windows NSIS QA，普通页面组件仍不触发。精确代码 HEAD `2f6bbf22` 的 Changed Files、Desktop Frontend、TypeScript/Vite、Browser Extension MV3、Go Backend 与 Race 全部 PASS（[CI 48740435566](https://github.com/Fan6512/una-seller/actions/runs/48740435566)）。运行时代码 HEAD `2f6bbf22` 的完整 CI/Race PASS（[CI 48740435566](https://github.com/Fan6512/una-seller/actions/runs/48740435566)）；PR 后续提交均为文档变更，已同步 main 的 #226 文档提交。Windows NSIS artifact 16499654985（Beta.1，unsigned manual QA only）已核验，用户于 2026-12-11 确认实机验收通过（逐项日志未附）。当前 PR 精确 HEAD 的 CI/Windows 检查以 PR Checks 为准，合并前必须全绿。代码复审及最新增量复审均无源码级阻断。已合并（`12bc397d`）；不发布、不部署、不 OTA。

### 2.3 共同验收

1. **P0 · WB-06 批量复制（依赖 D3.5 完整验收）。** D3.5 契约明确后再做 **D3.6 桌面多选、结果与 Ding → D3.7 隔离联合验收 → D3.8 独立复审 → WB-06E 真实联合验收**。隔离测单件/批量、Family/Legacy 去重、部分成功、取消/断网/重启、图片失败重试、加入时间与独立副本；20 SKU/2 站点是首批样本，不是上限，保留 100 SKU 本地目标。真实来源 GET-only、正式存储、生产开关和官方写入各自单独审批；不以人工样本替代跨实例冷却及订单影响证据。
2. **V1.0 Windows 实机验收。** 旧 Windows NSIS QA 包 [48724457401](https://github.com/Fan6512/una-seller/actions/runs/48724457401) 基于旧 HEAD `4fec49a8`，不得作为第二轮修复的验收包。修复后的新 HEAD 必须重新触发 Windows NSIS 构建并安装测试；优先测 X/Alt+F4、干净/有未保存修改、保存/放弃/取消、destroy 失败与 8 秒超时、重试/强制关闭、审批期间关闭、导航守卫失败、真实进程退出；再测长时打开、休眠恢复、后台服务端任务连续性。合并覆盖登录/店铺隔离、工作台、图片墙/SKU、定价、Ding、WebView2、IME、键盘与 DPI；别名写入依赖隔离 0042。OTA HOLD。
3. **FIN-02A / FIN-02B / OPS-05 与运营真实数据。** 用获准的正式用户会话只读核对订单、预计净回款、实际结算和运营汇总；未知利润显示待核实/—。逐项核对 ORD-03/04、FIN-01/02、WH-03/04/05/06、OPS-02/05 的真实会话、自然样本与 GUI；没有样本保留 NOT_RUN。

### 2.4 模块架构与后续

- **模块架构 V2 · [#224](https://github.com/Fan6512/una-seller/pull/224)（Draft）。** 已确认核心 ERP 集成在一起；商品复制、售后管理、采购物流作为三个独立扩展。官方物流留在核心，外部采购/物流通过适配器接入，独立保存外部事实，不覆盖人工成本或官方结算。保留单 Go 后端、单 PostgreSQL、Tauri/React，复用认证、任务、媒体等基础设施；不做动态插件或微服务拆分。精确 HEAD `eb55cdf9` [CI 48567136120](https://github.com/Fan6512/una-seller/actions/runs/48567136120) 文档范围 PASS，后端/桌面/MV3 按范围 SKIPPED，增量复审和合并待完成。不追溯改在途 PR，不提前迁包；规范获批后，先从低耦合的新边界做小步验证，不能抢占批量复制与桌面验收门禁。
- **模块化推进建议（不等于实施批准）：** 先收口 #224，再并行做 ARCH-OPT-01 只读依赖、数据归属和性能基线，不改代码。规范生效后，第一项代码试点选 ARCH-OPT-02A 后端生命周期，只缩到应用启动/取消/等待/释放边界，先核对在途 Worker 差异，不动业务任务语义、SQL、API 或 Schema；到不了独立范围就暂缓。#223 收口后，再选一个低风险只读调用验证 ARCH-OPT-03A，不批量迁移。复制业务优先交付，独立边界可先明确，存量迁包待闭环后再做；售后从 #221 只读能力增量进入，采购物流等首个真实外部系统再做单适配器，不先搭平台。
- **后续优化：** 先处理安全及数据正确性（采集会话隔离、订单 429/503 成功前缀续跑、刊登不完整字段保护）；性能先合并刊登查询与列表刷新，再按首屏路线拆包。以请求次数、PG 查询量、Windows P50/P95 对照为准，不承诺整机 100 倍。

- **非本轮：** #179 AI-03、#156 发布自动化、#171 客户端验收文档 PR 暂不占当前两条开发线；不因此延后必要实机验收。#194 已替代、禁止合并。团队/子账号权限、充值、支付、订阅、多租户等 M4 商业化能力继续冻结。未获批准不调用真实付费 Provider。
- **DS-07 运营中心：** 先确认 FIN-02A/02B/OPS-05 的真实 API 口径与覆盖率，再做 KPI、趋势、站点分布、商品排行和待办；未知利润不显示为零。
- **PUB-06B / PUB-06 / PUB-04 / PUB-08：** 先完成 CBT 单店单站点真实刊登闭环，再按已有依赖推进增量刷新、刊登生命周期、二次编辑与商品×店铺×站点记录；先确认官方订阅、字段完整性、站点防重和安全重试。
- **DS-08 / IMG-005 / IMG-02：** 后置图片编辑器与本地背景处理；先落实原图保护、资产版本、局部填色坐标、撤销重做和引用隔离。
- **CS-01/02/03：** 第一阶段 [#221](https://github.com/Fan6512/una-seller/pull/221) 只读接入既有本地投影。真实样本、订阅状态及索赔沟通记录的无副作用读取须单独核实；不以合成记录代替生产验收。

## 3. 状态定义与维护规则

| 状态 | 含义 |
|---|---|
| 开发中 | 有有效实施分支/PR，代码、测试或复审仍未完成 |
| 已合并待验收 | 代码已进入 main；原生 GUI、真实账号、自然样本或端到端证据仍缺 |
| 已部署待业务验收 | 生产部署已证实，但认证态 API、真实业务样本或用户操作验收未完成 |
| 已完成（限定范围） | 仅约定的范围有充分证据通过；必须保留未覆盖边界 |
| 待开发 | 尚无可交付实现，且不属于明确暂缓 |
| 暂缓 / 依赖阻塞 | 负责人已暂停，或等待真实商品、权限、数据源、厂商等前置条件；未经恢复批准不启动 |
| 候选 | 仅登记方向，未立项、不承诺当前版本 |
| 阶段结项 | 某轮试验结束；可能未达质量门槛，不等于产品交付通过 |

维护纪律：

- 固定 ID 只登记一次；新能力先判断是否属于现有 ID，禁止因拆 PR 重复建功能 ID。
- **实现、CI、合并、部署、生产迁移、真实 API、GUI、真实 CBT 写入、签名发布**是不同门禁，逐项记录，不互相替代。
- 任何 skipped job 都写 SKIPPED，不折算 PASS；Windows scope PASS 不代表 Tauri 原生构建/签名已运行。
- 普通台账更新直接提交 main；业务代码、业务规则、架构/API、数据模型/迁移、安全、部署、CI、许可和仓库治理变更仍走独立 PR。
- 当前状态冲突时以最新 main、实际 PR merge、对应 HEAD 的 CI、生产回执及真实验收证据为准；本文件只放当前摘要，历史逐轮证据放归档或专项报告。
- 不因文档写入、PR 合并或 CI 通过而授权官方写入、生产迁移、Worker 启用、对象存储接入或 OTA。

## 4. 固定功能 ID 总表（90 项）

每个 ID 只有一个主状态。详细技术合同、测试过程及历史审查结论保留在关联专项文档/PR/归档中。

### 4.1 平台、桌面与工程基础（17）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| BASE-01 | Go + PostgreSQL 基础采集 API、去重、持久化读回 | 已完成（限定范围） | 不代表全部业务模块完成 | — |
| AUTH-01 | Windows 登录/退出、重开恢复、双账号隔离 | 已完成（限定范围） | API 主动越权、长期 Token 续签及注册策略仍需专项安全核验 | — |
| AUTH-02 | CBT 店铺连接与站点授权盘点 | 已完成（限定范围） | 4 条连接分属 2 个 owner；本轮 3 家核验 scopes，第四家及续签/重授权仍待核 | — |
| ACC-01 | 账户设置、改密、再认证及编辑偏好 | 已合并待验收 | 真实 Supabase 改密/再认证及 Windows GUI 未 PASS | [#78](https://github.com/Fan6512/una-seller/pull/78) |
| DESK-01 | 桌面版本交付、Beta/正式 OTA | 暂缓 / 依赖阻塞 | Beta.1 签名制品保留；手动 GUI、财务 API、资产连通性及发布门禁通过前 OTA HOLD | [#177](https://github.com/Fan6512/una-seller/pull/177) · [#178](https://github.com/Fan6512/una-seller/pull/178) |
| DESK-02 | macOS arm64/x64 原生登录、业务 UI 与 OTA | 待开发 | 需真实 macOS 设备与获批构建；Windows 结果不能代替 macOS PASS | [跨平台规范](../architecture/CROSS_PLATFORM.md) |
| DESK-03 | 统一图片组件、高清预览、懒加载与本地缓存 | 开发中 | #211 已合并共享 ProductImage，覆盖工作台、产品箱和已刊登商品图片展示，具备有界 fallback / 手动重试；账号隔离 LRU 本地缓存尚未实现，Windows WebView2、真实图片源、IME/DPI 与页面视觉验收也未完成 | [#211](https://github.com/Fan6512/una-seller/pull/211) · [Issue #83](https://github.com/Fan6512/una-seller/issues/83) |
| DESK-03A | 已刊登商品高清图片 URL 优先级修复 | 已合并待验收 | #172 已优先 secure_url；待 Windows 多页面、像素和 DPI 实机核验 | [#172](https://github.com/Fan6512/una-seller/pull/172) |
| DESK-04 | 冷启动重新登录与缓存隔离 | 暂缓 / 依赖阻塞 | 按既定策略后置；不跨冷启动持久化 ERP 会话 | — |
| DESK-05 | 桌面统一状态动效与交互反馈 | 已完成（限定范围） | V0.7.0 已交付；日常发现具体问题再定点修复 | [#114](https://github.com/Fan6512/una-seller/pull/114) |
| DESK-06 | Ding 全局操作反馈、Batch & Counter、Task 生命周期 | 已合并待验收 | #186/#187 已合并；#187 后端接口部署、真实 Worker 进度/重开恢复及 GUI 仍待验收 | [#186](https://github.com/Fan6512/una-seller/pull/186) · [#187](https://github.com/Fan6512/una-seller/pull/187) |
| DESK-07 | 桌面主导航与运营中心入口 | 已完成（限定范围） | 基础导航已交付；DS-07 运营中心是后续独立业务范围 | [#114](https://github.com/Fan6512/una-seller/pull/114) |
| DESK-08 | 窗口退出与长时间运行稳定性 | 验收通过，待合并 | #223 完成第二轮退出状态机、失败恢复、8 秒 destroy 看门狗、三编辑器 20 秒保存超时、通知持久化修复及 Tauri close/destroy 最小权限；运行时代码 HEAD `2f6bbf22` 完整 CI/Race PASS；PR 后续提交仅更新文档并已同步 main 的 #226。Windows NSIS artifact 16499654985 已核验，用户于 2026-12-11 确认 Windows 实机验收通过（逐项日志未附）。当前精确 HEAD 的 CI/Windows 检查以 PR Checks 为准，合并前必须全绿。代码及增量复审无源码级阻断；已同步 main 的 #226 文档提交，待用户批准合并，未发布/未 OTA | [#223](https://github.com/Fan6512/una-seller/pull/223) |
| DS-01 | Design System V1.0 规范与文档治理 | 已完成（限定范围） | 规范与 AI 开发约束已合并；不代表后续 DS 包均完成 | [#192](https://github.com/Fan6512/una-seller/pull/192) |
| DS-06A | 商品工作台视图与基础编辑器 | 已合并待验收 | #203 与 [#218](https://github.com/Fan6512/una-seller/pull/218) 已合并；紧凑布局、来源资料只读折叠与标题去重、按需店铺管理入口及全局选择器/站点标签统一的代码和适用 CI 验收通过；待原生客户端、真实商品、保存/恢复 GUI 验收 | [#203](https://github.com/Fan6512/una-seller/pull/203) |
| DS-06B | 商品图片墙与链接管理 | 已合并待验收 | #205 已合并；待 WebView2/IME/DPI、拖拽、上传与真实商品验收 | [#205](https://github.com/Fan6512/una-seller/pull/205) |
| DS-06C | SKU 编辑器、批量编辑与定价交互 | 已合并待验收 | #207 已合并；性能 CI PASS 不替代采集箱 100 SKU 端到端及原生实机验收 | [#207](https://github.com/Fan6512/una-seller/pull/207) |
| DOC-01 | 早期文档与当前产品状态对齐 | 待开发 | 逐份标注历史/现行并更新索引；不得大规模重写仍有效的技术合同 | — |

### 4.2 采集、翻译与 AI（16）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| COL-01 | Amazon 单商品采集 → Go 入库 → Windows 采集箱读回 | 已完成（限定范围） | 复杂变体和图片质量由 COL-02 承接 | — |
| COL-02 | 高清图、去重、视频过滤、复杂变体完整性 | 已完成（限定范围） | 单商品闭环已完成；补复杂商品真实样本核对高清图、变体归属和部分失败提示 | [Issue #6](https://github.com/Fan6512/una-seller/issues/6) |
| TR-01 | 商品标题、类目、属性和枚举中文阅读翻译 | 已合并待验收 | 登录实机核对 EN/ES/PT、缓存、失败提示及人工文案不被覆盖 | [#120](https://github.com/Fan6512/una-seller/pull/120) |
| TR-02 | CBT 中文离线词典、人工覆盖与受保护更新 | 已完成（限定范围） | active 词典保护有效；增量更新由 TR-02F 单独跟踪 | [TR-02E](../architecture/TR-02E-FINAL-PRODUCTION-ACCEPTANCE-20261128.md) |
| TR-02A | 公共词典机器翻译额度保护 | 已部署待复核 | 90 万字符硬上限已设；本地/控制台计数差 930，保留较高值并完成最终运行核对 | [#125](https://github.com/Fan6512/una-seller/pull/125) |
| TR-02B | 百度通用翻译、缓存、批处理及受限试译 | 已完成（限定范围） | 不代表所有文本、语种和词典均通过 | — |
| TR-02C | 词典语境/术语第一轮质量试验 | 阶段结项 | 200 条准确率 89.0%，未达 95% 门槛；不作为正式发布依据 | — |
| TR-02D | 词典第二轮质量试验 | 阶段结项 | 200 条 190/200（95%），仍有 10 条叶子级语义错误；候选 400 条未直接发布 | — |
| TR-02E | CBT 词典完整路径、质量复验与受保护正式发布 | 已完成（限定范围） | 10,928/10,954 中文译名；26 条英文延期；维护由 TR-02F 承接 | [验收报告](../architecture/TR-02E-FINAL-PRODUCTION-ACCEPTANCE-20261128.md) |
| TR-02F | Managed CBT 词典受保护增量维护 | 已部署待复核 | 只读 plan 为 no-op；等待官方 dump 变化，timer 保持关闭 | [#133](https://github.com/Fan6512/una-seller/pull/133) |
| TR-03 | 火山引擎通用机器翻译 | 已合并待验收 | 曾遇服务账号状态未同步；先解决账号状态，再做小样本真实调用 | [#120](https://github.com/Fan6512/una-seller/pull/120) |
| AI-01 | 按商品事实生成 EN/MX/BR 三语 SEO 标题 | 已合并待验收 | 用真实商品核对字符数、事实准确性及人工采纳；MX/BR ≤60 字符优先 | [#71](https://github.com/Fan6512/una-seller/pull/71) |
| AI-02 | 英文卖点/详情生成、ES/PT 翻译与译文过期提醒 | 已合并待验收 | 核对数字/单位、手动修改后的过期提示和重启读回 | [#71](https://github.com/Fan6512/una-seller/pull/71) |
| AI-03 | 同款组 AI 整理、候选逐步保存与人工采纳 | 开发中 | #179 先同步最新 main，再补快照、候选持久化/CAS、Provider-neutral、PG17/HTTP 与桌面接入；不调用付费 Provider | [#179](https://github.com/Fan6512/una-seller/pull/179) |
| AI-CORE | 统一 AI 服务/模型调用基础设施 | 已部署待验收 | 服务级 egress 隔离及定向测试已过；GitHub 资产连通性需复核，真实付费 Provider 尚未调用 | [#163](https://github.com/Fan6512/una-seller/pull/163) · [#165](https://github.com/Fan6512/una-seller/pull/165) |
| CRED-01 | 用户自有 AI/翻译 Key 绑定、替换、删除与显式测试 | 已合并待验收 | 核验服务端保存、owner 隔离、替换/删除和小样本调用 | [#77](https://github.com/Fan6512/una-seller/pull/77) · [#78](https://github.com/Fan6512/una-seller/pull/78) |

### 4.3 商品工作台与图片资产（16）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| WB-01 | 采集箱工作稿编辑、保存、CAS 冲突与重启恢复 | 已合并待验收 | 保存/离开保护已接入；待 Windows GUI 保存、放弃、取消及重启读回 | [#160](https://github.com/Fan6512/una-seller/pull/160) |
| WB-02 | 独立产品库、转库、来源追溯与加入时间 | 已合并待验收 | #166 已合并；核对生产 migration ledger、北京时间日期筛选及编辑不改变加入时间 | [#166](https://github.com/Fan6512/una-seller/pull/166) |
| WB-03 | 多语言编辑、图片墙、变体 SKU/成本/收益 | 已合并待验收 | DS-06A/B/C 已合并；待真实商品验证属性组合、SKU 图片/成本/库存/目标净回款保存及 100 SKU 端到端 | [#203](https://github.com/Fan6512/una-seller/pull/203) · [#205](https://github.com/Fan6512/una-seller/pull/205) · [#207](https://github.com/Fan6512/una-seller/pull/207) |
| WB-04 | 同款整理组模型、采购信息与成员生命周期 | 已合并待验收 | API 与桌面工作区已合并，Nginx 路由已修复；待合法会话列表、创建/添加/转出/冲突/历史保留实测 | [#161](https://github.com/Fan6512/una-seller/pull/161) · [#182](https://github.com/Fan6512/una-seller/pull/182) |
| WB-05 | 账户级定价、阶梯利润率、汇率及目标净回款 | 已合并待验收 | 计算引擎已合并/部署；待 GUI 核对商品/SKU 手动目标、恢复自动及全局设置只影响采集箱 | [#160](https://github.com/Fan6512/una-seller/pull/160) · [#168](https://github.com/Fan6512/una-seller/pull/168) |
| WB-06 | 跨 seller_id 一次性复制到独立账号级 OwnProduct | 开发中（P0） | D3.5A #225、D3.5B #227 已合并。D3.5C #230 Draft：已加入 Family Proof V1、可选身份字段保全、Family mapping 读取/校验、按 UP 计量 aliases、merchant 局部冲突隔离、Coordinator 专属认领/租约及 Batch 级预先 GET 预留（200 次/90 秒、4096 总上限）。额外复审 M1/M2 已在原 PR 修复：过期 running 租约可回收，failure 计数到 5 转 needs_review/retry_exhausted；resolving Batch 与未完成 Selection 原子终态化；4 个 Family 读取辅助均补测试，覆盖预加载命中、非选中成员恰好一次 mapping GET、错误传播、原始 mapping link 字段保全及 PG17 服务级读取。完整源读取的别名上限从全局 500 调整为每 UP 500；仍受下游 188 GET/段、4096 次读取及 16 MiB 响应预算约束；相关失败码由 ErrImportSourceIncomplete 变更为 ErrImportSourceBudgetExceeded / ErrImportCheckpointLimit。CI 零匹配计数器已加保护，未知 COMMIT 回读路径有故障注入测试。精确代码 HEAD 8b5d81ff 的 CI run 48856597466 全绿：Go Backend、Desktop Frontend、MV3、Changed Files 全部 SUCCESS；WB-06 D3.4B–D3.5C 专项 PG17 证据 62/62 PASS（28/4/14/16），0 个专项 SKIP。Go Backend 另有 2 个非本范围 opt-in 用例 SKIP（PostgreSQL 实际重启阶段、显式启用的 loopback S3）；Windows scope 与 previous-validation SUCCESS，原生 Tauri 按范围 SKIPPED。接线前仍须实现 Coordinator checkpoint/resume、UPTIN 等待、Family 缓存与行级锚点复核、yield 与永久失败分流、Family 级 checkpoint 字节/别名上限、merchant partition 原子封存/Group+child task 释放；copying 阶段最后一个 child 完成后的 Batch 结算留待 D3.5E；task_kind 索引留待 D3.5F 容量实测。Worker 未接线，编译期关闭仍保持。无生产迁移、部署或真实商品读取。D3.5D–F 未开始 | [#199](https://github.com/Fan6512/una-seller/pull/199) · [#204](https://github.com/Fan6512/una-seller/pull/204) · [#206](https://github.com/Fan6512/una-seller/pull/206) · [#208](https://github.com/Fan6512/una-seller/pull/208) · [#209](https://github.com/Fan6512/una-seller/pull/209) · [#210](https://github.com/Fan6512/una-seller/pull/210) · [#213](https://github.com/Fan6512/una-seller/pull/213) · [#215](https://github.com/Fan6512/una-seller/pull/215) · [#222](https://github.com/Fan6512/una-seller/pull/222) · [#225](https://github.com/Fan6512/una-seller/pull/225) · [#227](https://github.com/Fan6512/una-seller/pull/227) · [#230](https://github.com/Fan6512/una-seller/pull/230)
| IMG-01 | Mercado Libre 官方图片上传与 Picture ID 管理 | 暂缓 / 依赖阻塞 | 等 CBT-02 可销售商品、合法素材、正式存储决策及单独官方写入授权 | — |
| IMG-01A | 图片资产模型、不可变版本、用户隔离与引用管理 | 已合并待验收 | #197 最小模型与隔离 PG17 验收通过；0038 未有生产 applied 证据 | [#197](https://github.com/Fan6512/una-seller/pull/197) |
| IMG-01B | 通用 S3 私有存储适配器与短期签名读取 | 已合并待验收 | 适配器/MinIO 隔离验证通过；正式厂商/区域选择和生产接入按负责人决定暂缓 | [#197](https://github.com/Fan6512/una-seller/pull/197) |
| IMG-01C | 用户内 SHA-256 秒传、上传确认与缩略图 | 待开发 | 依赖 A/B；先实现实际字节校验、并发防重和未确认对象隔离 | — |
| IMG-01D | 采集箱/产品箱异步图片持久化 | 待开发 | 依赖 A/B/C；WB-06 必要原图任务不等于完整采集箱上传体系 | — |
| IMG-01E | 无引用资产与异常上传清理 | 待开发 | 依赖 A–D；按真实引用关系、保留期和并发保护设计，生产清理另行批准 | — |
| IMG-02 | 商品背景处理、抠图与白底/透明背景 | 待开发 | 本地模型优先；按 DS-08 评估质量、CPU/GPU、内存、许可及按需下载 | — |
| IMG-03 | AI 商品图与广告视频生成 | 候选 | 等 IMG-02、素材权利、模型许可和真实服务能力确认后立项 | — |
| IMG-004 | Mercado Libre 官方主图诊断 | 待开发 | 实施前核验官方接口合同；本地诊断、官方结果、未检测和失败必须区分 | — |
| IMG-005 | 主图/副图专注图片编辑器 | 待开发 | DS-08 设计已定义；依赖原图/版本/引用隔离，先做本地非破坏性编辑 | — |

### 4.4 CBT 类目与刊登（15）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| CAT-01 | CBT 类目预测、必填属性、枚举与单位 | 待实测 / 待联调 | 用真实商品核对至少两种类目、枚举/单位及切换类目后的历史字段保留；写入归 CBT-02 | [#68](https://github.com/Fan6512/una-seller/pull/68) |
| CBT-01 | 官方 C0 发布模型、只读探针与五站点授权识别 | 已完成（限定范围） | 仅只读能力识别；不包含图片上传、商品创建或官方写权限 | — |
| CBT-02 | 首次真实刊登：标准 UP + Net Proceeds + Remote | 暂缓 / 依赖阻塞 | 当前缺真实可销售商品；负责人准备商品并明确授权后再分别批准图片上传和商品创建 | — |
| CBT-03 | 站点售价/币种、库存、销售条件和店铺模板 | 暂缓 / 依赖阻塞 | 依赖 CBT-02 单站点真实闭环；不得预先扩展多站点批量发布 | — |
| PUB-01 | 已刊登商品只读读取、站点/SKU 展示与本地快照 | 已合并待验收 | 双账号核心读取已有实测；补齐覆盖、详情/描述/规格完整性和性能验证 | [#27](https://github.com/Fan6512/una-seller/pull/27) |
| PUB-02 | 已刊登同步偶发 504 与首屏慢请求 | 观察 / 待复现 | 只有真实复现时采集 Go、代理、客户端分段证据后定点修复，不预先重构 | [Issue #38](https://github.com/Fan6512/una-seller/issues/38) · [Issue #41](https://github.com/Fan6512/una-seller/issues/41) |
| PUB-03 | 刊登记录、逐站点错误定位、安全重试与防重 | 已合并待验收 | 持久化尝试/防重核心已有；真实逐目标写入与重试验收等待 CBT-02 | [#115](https://github.com/Fan6512/una-seller/pull/115) |
| PUB-04 | 已刊登商品二次编辑与官方更新 | 待开发 | 先核对 Product↔Listing 关联、字段权限与差异预览；平台更新成功后才可按 ACC-01 规则同步产品库 | — |
| PUB-05A | 单店单站点 UP 多变体 Family 刊登核心 | 已合并待验收 | 代码与 0021/0022 已部署；真实图片上传和官方创建未执行，依赖 CBT-02 | [#115](https://github.com/Fan6512/una-seller/pull/115) |
| PUB-05B | 多店多站点批量刊登 | 暂缓 / 依赖阻塞 | 单店单站点真实闭环通过后再开发；成功目标不得重复创建 | — |
| PUB-06 | 平台刊登生命周期与状态管理 | 待开发 | 依赖 PUB-06B/PUB-01；原始状态、子状态、待核实与本地记录保护需完整定义 | — |
| PUB-06A | 全店全站点初始化、父子任务、断点续传与 Ding 进度 | 已部署待业务验收 | 10/10 子任务扫描完成；4,024 partial 保留。42 条抽样不代表全量验收；#183/#190 已部署，吞吐待自然样本验证 | [#141](https://github.com/Fan6512/una-seller/pull/141) · [#190](https://github.com/Fan6512/una-seller/pull/190) · [#183](https://github.com/Fan6512/una-seller/pull/183) |
| PUB-06B | 商品增量同步：仅刷新发生变化的商品 | 待开发 | 依赖可核实的 marketplace_items 订阅、事件投影与安全消费者；当前主题未启用 | — |
| PUB-07 | 已刊登商品 Family 视图、规格展开、图片墙与详情 | 已合并待验收 | 待 Windows GUI 核对 3/5/10 规格、展开/收起、窗口重排、图片清晰度和隔离 | [#114](https://github.com/Fan6512/una-seller/pull/114) · [#172](https://github.com/Fan6512/una-seller/pull/172) |
| PUB-08 | 商品 × 店铺 × 站点独立刊登记录与安全重试 | 待开发 | 活动防重键必须含 site_id；成功站点不重复创建，未知结果先核实 | — |

### 4.5 订单、物流与财务（11）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| ORD-01 | 订单只读同步、列表详情与跨店/站点搜索 | 已合并待验收 | 双账号隔离已有验证；优先测同步延迟、分页、429、中途失败续跑和完整信息拉取 | [#90](https://github.com/Fan6512/una-seller/pull/90) |
| ORD-02 | 1688 采购单号、CNY 成本及国内运单手工关联 | 已合并待验收 | 当前为人工关联；核对保存、跨店隔离和真实成本读回，不称自动同步 | [#46](https://github.com/Fan6512/una-seller/pull/46) · [#54](https://github.com/Fan6512/una-seller/pull/54) |
| ORD-03 | 官方订单状态、七态履约筛选与发货 SLA | 已部署待业务验收 | 生产七态统计与 SLA 落库通过；补真实 404/非法响应退避、异常隔离和 GUI | [#137](https://github.com/Fan6512/una-seller/pull/137) |
| ORD-04 | 官方 Shipment 发货/运输/签收、运单与时间轴 | 已部署待业务验收 | 后端物流缓存已通过；新版查询入口、签收时间、北京时间及单笔刷新待 GUI 复验 | [#66](https://github.com/Fan6512/una-seller/pull/66) · [#95](https://github.com/Fan6512/una-seller/pull/95) |
| ORD-05 | 1688 授权、采购自动同步与厂家国内物流 | 暂缓 / 依赖阻塞 | 先核实合法可靠授权和官方数据接口 | — |
| ORD-06 | 货代仓库签收/转运与官方物流双物流关联 | 暂缓 / 依赖阻塞 | 依赖稳定可用的货代/国内物流数据源 | — |
| ORD-07 | Track718 / 17TRACK 第三方物流 API | 暂缓 / 依赖阻塞 | 负责人已明确暂缓；保留官方查询和网页入口 | — |
| FIN-01 | CBT 账单只读、费用/冲正明细与快照 | 已合并待验收 | 持久化、单笔缓存和重启读回通过；补退款/共享货件费用对账及真实 429 来源 | [#49](https://github.com/Fan6512/una-seller/pull/49) · [#97](https://github.com/Fan6512/una-seller/pull/97) |
| FIN-02A | 唯一订单利润展示：预计净回款、采购/打包成本及订单日固定汇率 | 已部署待业务验收 | #181 保留单卡内人工净额兜底：账单快照缺失时，仅 paid、MLB/MLM、remote、USD、单一授权用户且本地 Pack/Shipment 均唯一的订单可核对 Seller Center 订单级净额；2026-12-10 只读快照（Supabase `una-seller` PG17.11）318 单，旧确认 0、FIN-02A 确认 0；无现存历史记录造成的 UI 损失。#191/0036 数据级验收通过；认证态 API、真实补图与净回款覆盖率待核，未知继续显示待核实 | [#181](https://github.com/Fan6512/una-seller/pull/181) · [#162](https://github.com/Fan6512/una-seller/pull/162) · [#191](https://github.com/Fan6512/una-seller/pull/191) |
| FIN-02B | 历史 Seller Center 订单净额确认接口（不等同资金到账） | 已部署待业务验收 | #181 收敛独立 UI，后端 `order-profit` API、迁移及历史字段继续保留；2026-12-10 只读计数为 0 条旧确认，不需要额外历史提示，不迁移/清理数据。真正资金结算/到账须以转账批次和收款流水证据另行建设 | [#181](https://github.com/Fan6512/una-seller/pull/181) · [#191](https://github.com/Fan6512/una-seller/pull/191) |
| FIN-03 | 高级财务统计与利润分析 | 候选 | 等 FIN-01/02 的净回款、退款、汇率、成本口径收口后再立项 | — |

### 4.6 运营、Webhook、客服与模块边界（15）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| OPS-01 | Webhook 统一入口、持久队列与 Worker 基础设施 | 已完成（限定范围） | 基础设施完成不等于所有官方主题均已启用 | [#153](https://github.com/Fan6512/una-seller/pull/153) |
| OPS-02 | 运营通知中心、待办统计与最新动态 | 已部署待业务验收 | 无观测数据时 pending=null；#217 已于 2026-12-10 Squash Merge（merge SHA `49e7b909`）：已打印面单正常时仅显示最近动态，只有官方 dispatch SLA expected_date 已到期才进入待办；无官方期限不推断、不提醒。订单页 ready_to_ship 仍显示待发货；待真实问答/消息/索赔样本及 GUI 验收 | [#105](https://github.com/Fan6512/una-seller/pull/105) · [#138](https://github.com/Fan6512/una-seller/pull/138) · [#217](https://github.com/Fan6512/una-seller/pull/217) |
| OPS-03 | 订单/物流 30/60 分钟自动补偿 | 已部署待业务验收 | 已验证既有周期桶及任务清理；继续按自然样本观察，不外推至所有主题 | — |
| OPS-04 | 高级运营分析、商品监控、调价与报表 | 候选 | DS-07 先做只读经营分析；自动调价及平台写入仍不在当前范围 | — |
| OPS-05 | 运营中心每日销售额与利润总览 | 已部署待业务验收 | 汇总接线已部署；正式用户 Bearer API、首页 GUI、财务覆盖率和日期口径待验证 | [#116](https://github.com/Fan6512/una-seller/pull/116) · [#118](https://github.com/Fan6512/una-seller/pull/118) |
| WH-03 | 订单与物流 Webhook 处理器 | 已部署待业务验收 | orders/shipments 主题链路有生产自然样本；其他主题不因本项通过自动开放 | [#100](https://github.com/Fan6512/una-seller/pull/100) · [#153](https://github.com/Fan6512/una-seller/pull/153) · [#157](https://github.com/Fan6512/una-seller/pull/157) |
| WH-04 | 售前问答与售后消息只读后端 | 已部署待业务验收 | questions/messages 当前未启用；寻找无已读副作用读取路径，暂无真实样本 | [#101](https://github.com/Fan6512/una-seller/pull/101) |
| WH-05 | 投诉纠纷与商品状态通知只读后端 | 已合并待验收 | claims 主题已纳入现行配置；仍需真实索赔样本和字段/期限核对，不执行官方纠纷动作 | [#139](https://github.com/Fan6512/una-seller/pull/139) · [#151](https://github.com/Fan6512/una-seller/pull/151) |
| WH-06 | Webhook ACK、去重、漏单与故障恢复 | 已部署待业务验收 | 保留 other 主题不可见、索赔自然样本不足及 missed-feed replay 关闭边界 | [#117](https://github.com/Fan6512/una-seller/pull/117) · [#153](https://github.com/Fan6512/una-seller/pull/153) · [#157](https://github.com/Fan6512/una-seller/pull/157) |
| CS-01 | 售前问答客户端 | 开发中 | #221 只读显示已保存的问题及已有回复；WH-04 自然样本与合法读取前置仍待验，不发送回复 | [#221](https://github.com/Fan6512/una-seller/pull/221) |
| CS-02 | 售后消息客户端 | 开发中 | #221 Draft：默认只读本地收发；增加通知队列自动同步及打开已同步订单时补齐的候选路径（默认关），隔离用例已跑；真实未读不变、订阅与上线待独立验收，不发送消息 | [#221](https://github.com/Fan6512/una-seller/pull/221) |
| CS-03 | 投诉纠纷管理客户端 | 开发中 | #221 只读显示已保存的索赔状态、责任证据、动作及期限；未接入索赔沟通记录或处理，真实样本待验 | [#221](https://github.com/Fan6512/una-seller/pull/221) |
| CS-04 | AI 客服辅助、翻译与回复候选 | 候选 | 仅人工采纳；自动回复不纳入当前范围 | — |
| MOD-01 | 模块 ID、数据归属、内部接口和内置模块边界 | 开发中 | #224 只做规范、未合并；核心 ERP 集成，商品复制/售后/采购物流为扩展。代码迁移、运行时和生产验收均未开始，不追溯重构在途工作 | [#224](https://github.com/Fan6512/una-seller/pull/224) |
| MOD-02 | 内置应用目录/模块启用管理 | 候选 | MOD-01 稳定后再设计；不预设收费、订阅、支付或第三方动态插件 | — |

## 5. 生产、存储与发布门禁

| 范围 | 当前边界 | 放行条件 |
|---|---|---|
| 后端生产 | revision `f0b67f4f` 已部署；0034–0036 applied；T+120 通过；认证态业务仍未全验收 | 新部署须有独立候选、回滚策略、迁移清单和真实验收；禁止直接回滚旧二进制覆盖新数据 |
| 图片 Schema | 0038–0041 仅确认进入 main，当前无生产 applied 证据 | 单独核对生产 migration ledger、旧 writer/任务、备份和停写窗口，获批准后执行 |
| 商品复制 | P0；`UNA_SELLER_COPY_TASKS_ENABLED` 默认关闭，D3.5B 批次 API 编译期关闭（公共路由 503）；0043 无生产 applied 证据，未核实运行库实时版本，未授权执行 0043。 | WB-06E、容量/并发/限流保护、真实业务证据及单独生产授权全部通过 |
| 图片 Worker | `UNA_SELLER_COPY_IMAGE_WORKER_ENABLED` 默认关闭 | 必要图片 ready 闭环、存储 profile 一致性、限流/容量保护和单独授权 |
| 对象存储 | 通用 S3 适配器及 MinIO 隔离验证已完成；正式厂商/区域与生产接入暂缓 | 恢复时重新核对成本、网络、性能、数据位置、私有桶和回滚；不默认选 COS/R2/七牛 |
| Webhook | orders/shipments/claims 为当前启用主题；items/questions/messages 未启用 | 新主题必须逐项验证官方订阅、处理器、权限、幂等、回放和回滚 |
| 官方写入 | 图片上传、商品创建/更新、客服回复、纠纷动作、订阅修改均未获本文件授权 | 每项操作单独获得负责人明确授权并完成读回/防重/未知结果处理 |
| 桌面发布 | Beta.1 与 #216 Beta.2 只作固定旧基线；#223 运行时代码 HEAD `2f6bbf22` CI/Race PASS，后续 PR 提交仅文档变更且已同步 main 的 #226；当前精确 HEAD 的 CI/Windows 检查以 PR Checks 为准，合并前必须全绿；Windows NSIS QA artifact 16499654985（SHA-256 `4dbf546d227bf9d9156008d045c0291e7d6cbb916ea04f21de8009da4e674d31`）已核验，用户确认 Windows 实机验收通过；#223 待合并审批，未发布、未 OTA | 精确候选构建、Windows 真机退出及业务 GUI、财务 API、资产连通、回滚独立通过后再审批 |

## 6. 维护入口与历史

- **当前功能状态、执行顺序、生产边界：** 只维护本文件。
- **业务阶段路线：** [DELIVERY.md](../architecture/DELIVERY.md)，只描述 M0–M4 交付目标，不复制 90 个 ID 的状态。
- **桌面视觉与交互合同：** [UNA-DESIGN-SYSTEM-V1.0.md](UNA-DESIGN-SYSTEM-V1.0.md)，只描述设计规范与 DS 包边界；当前进度引用本文件。
- **历史审查过程：** [2026-12-08 重构前快照](FEATURE-STATUS-ARCHIVE-20261208.md)及更早归档。历史记录不作为现行状态来源。
- **专项证据：** 生产部署报告、独立审查报告、PR/CI run 和真实业务验收回执；本台账只摘录当前结论与下一门禁。

维护本文件时，先核对 main SHA 和对应 CI，再核对开放 PR、生产部署回执与用户实测；更新后检查 90 个 ID 恰好各出现一次、链接有效、无旧状态残留。
