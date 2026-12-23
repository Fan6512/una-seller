# UNA Seller · 功能状态总台账

> **唯一现行状态入口** · 更新时间：2026-12-21（北京时间）
>
> 产品范围：Mercado Libre CBT 跨境运营 ERP。主链路：采集 → 工作稿/产品库 → AI 整理 → CBT 刊登 → 已刊登管理 → 订单、物流、售后与财务。
>
> **固定功能 ID：92 个，全部保留。** 本文件记录当前状态、下一门禁与执行顺序；不再把每次 PR 的完整审查日志堆在现行台账。历史细节见 [2026-12-08 重构前快照](FEATURE-STATUS-ARCHIVE-20261208.md)、[2026-12-03 归档](FEATURE-STATUS-ARCHIVE-20261203.md) 和 [2026-11-30 归档](FEATURE-STATUS-ARCHIVE-20261130.md)。

## 1. 当前项目快照

| 项目 | 当前已核实事实 |
|---|---|
| 仓库 | [Fan6512/una-seller](https://github.com/Fan6512/una-seller)，Public 仓库、Proprietary Software 专有许可；公开仓库不代表开源 |
| 本次台账核对基线 | WB-06 专项收尾：`e1d192e2` 合并后 CI 已通过；此前同步基线 `26d3e4a3`，包含 #268/#271/#272 已合并台账证据（代码主线 `bbabb986` [CI 49503647812](https://github.com/Fan6512/una-seller/actions/runs/49503647812) 全绿，文档 [CI 49508159407](https://github.com/Fan6512/una-seller/actions/runs/49508159407) PASS）；#273 文档主线 `281383a6` [CI 49509110438](https://github.com/Fan6512/una-seller/actions/runs/49509110438) PASS；#274 合并主线 `01a35aa0` [主线 CI 49511276444](https://github.com/Fan6512/una-seller/actions/runs/49511276444) SUCCESS；本次文档核对至 `9fb8039a`，详见 DOC-01。本轮 WH-01/PERF-A 定向核对至 `d79aae11`，详见 Webhook 治理专项；非生产 revision，其他模块沿用既有证据，不声称本轮重新验收 |
| AUTH-02 / STORE-MODE-01 | #298 归档关闭、#299 已 Squash Merge `c7ae6f3d`；批准候选 `5b048d62` 与合并 tree 一致，PR CI 50471324649 与 [main CI 50481350836](https://github.com/Fan6512/una-seller/actions/runs/50481350836) SUCCESS（main 14 success / 1 skipped MV3）；两轮复审限定通过，研发阶段关闭，非生产发布验收。0047 生产迁移及服务上线另行批准；未部署、未 OTA。 |
| 证据口径 | 以精确 PR HEAD 的实际执行 job 和部署回执为准；文档／scope 通过不等于产品验收 |
| DS-06C | PR [#207](https://github.com/Fan6512/una-seller/pull/207) 已 Squash Merge，merge `1705e9763d63584e43234b35ce85bf2774486652`；代码 HEAD `c314b1bf`，文档 HEAD `8b9ec96d`。PR CI [48079780101](https://github.com/Fan6512/una-seller/actions/runs/48079780101) SUCCESS；174 项前端测试、editorUx 42/42、托管图片墙 35/35、TS/Vite、生产性能门禁与滚动几何门禁通过。Windows workflow [48079780236](https://github.com/Fan6512/una-seller/actions/runs/48079780236) SUCCESS，但原生 Tauri/签名按 scope 跳过；不等于真实 WebView2 验收；[#271](https://github.com/Fan6512/una-seller/pull/271) 已 Squash Merge（`805954f0b9eb3c2b6ee258ee8200d50e294afce2`），最终候选 `e29e16bc`，[PR CI 49490887858](https://github.com/Fan6512/una-seller/actions/runs/49490887858) SUCCESS（类目/Chromium 7/7、editorUx 45/45、组合校验 3/3，均零跳过；TS/Vite、100 SKU 布局及生产构建配对性能通过）；最终增量独立复审 0 阻断，用户确认实际渲染并冻结设计，待应用规格、颜色状态、净回款文案与来源数据保护四项整改闭环。[原合并 CI 49492703600](https://github.com/Fan6512/una-seller/actions/runs/49492703600) CANCELLED（后续文档提交触发并发取消，非测试失败）；由包含 #271 的 #268 合并主线 `bbabb986` [CI 49503647812](https://github.com/Fan6512/una-seller/actions/runs/49503647812) SUCCESS 补足完整回归证据（Chromium/类目 7/7、editorUx 45/45、组合校验 3/3，零跳过，100 SKU 布局/生产构建性能、TS/Vite 均通过）；接受现有窄栏响应式布局，原生 WebView2/IME/DPI、真实商品保存及端到端仍 NOT RUN，未部署、未发布、未 OTA |
| 生产后端 | 最后经回执确认的 revision `f0b67f4f60c0a197073cebc5d689bd9dc29d5736`；0034–0036 与 T+120 有证据。本轮未回读生产，不能用 main 或健康检查推断更新已部署或业务全验收 |
| 生产 Schema / 图片 | 0038–0047 已见于 main（0042 店铺别名、0043 批量复制、0044 站点偏好、0045 客服回复防重、0046 索赔操作与退款核验、0047 独立经营证据与 C0 共享租约）；本轮无对应生产 applied 证据，不据此推断已部署 |
| 桌面客户端 | DS-06 收尾 [#212](https://github.com/Fan6512/una-seller/pull/212)、[#214](https://github.com/Fan6512/una-seller/pull/214)、订单详情 [#181](https://github.com/Fan6512/una-seller/pull/181)、工作台与全局 UI [#218](https://github.com/Fan6512/una-seller/pull/218) 已合并；[#220](https://github.com/Fan6512/una-seller/pull/220) 店铺别名与 0042 已合并（`2b1495d9`）。固定 Beta.1 制品不覆盖；[#216](https://github.com/Fan6512/una-seller/pull/216) Beta.2 `897aba02` 为旧 Windows QA 包，不含 #217/#218/#220 与 DESK-08 修复。[#223](https://github.com/Fan6512/una-seller/pull/223) DESK-08 已合并（`12bc397d`）；Windows 实机验收由用户于 2026-12-11 确认（逐项日志未附），未正式发布、未 OTA |
| 商品复制 | P0：D3.5A–F 与 D3.6/D3.7/D3.8 隔离验收、独立复审已完成并合并。[#265](https://github.com/Fan6512/una-seller/pull/265) 已 Squash Merge（`e1d192e2`）；代码基线 `d12eb516` 隔离 Windows Tauri/WebView2 T0–T10 PASS（QA-only 补丁、--no-sandbox；正式发布构建/默认沙箱 NOT RUN），最终独立复审 0 阻断；仅台账变更后的 PR HEAD `d6eb6f19` [CI 49450782548](https://github.com/Fan6512/una-seller/actions/runs/49450782548) 通过。合并后 [main CI 49465337427](https://github.com/Fan6512/una-seller/actions/runs/49465337427) 四作业全 PASS，PG17 107/107、0 SKIP；默认 pacing 100 行 81.74s、Family 75.58s ≤90s、单件 lane-admission/GET gate-wait P95 基线 80.264ms / 混合 281.128ms / 增量 200.864ms ≤210ms（非端到端）。#233–#237 已核实覆盖并关闭（superseded，非单独合并）。未部署、未启用、未真实批量执行，0043 无生产 applied 回执；真实平台延迟、生产 Worker 实际进程数仍 NOT RUN。；生产发布 HOLD：先完成独立生产构建门禁设计、正式 Windows 默认沙箱验收、最新完整候选 CI、只读真实来源/生产进程数及迁移预检证据，分别授权迁移、部署、试点启用与正式发布。见 [WB-06 生产发布与启用方案](../architecture/WB-06E-PRODUCTION-RELEASE-PLAN.md)。 |
| #272 采集工作台 | [#272](https://github.com/Fan6512/una-seller/pull/272) 已 Squash Merge（`a114fb84ae7bb641471032511594c9b99720828f`），[主线 CI 49480622841](https://github.com/Fan6512/una-seller/actions/runs/49480622841) SUCCESS；精确 PR CI [49476931112](https://github.com/Fan6512/una-seller/actions/runs/49476931112)、[增量复审](https://github.com/Fan6512/una-seller/pull/272#pullrequestreview-6345795184) 通过；PG17 包级、Race、重启、editorUx 44/44 零跳过、TS/Vite 通过。Windows scope/previous-validation 通过但原生 NOT RUN；真实平台拒绝回执待验证，未部署、未发布、未 OTA。仅本项更新，不代替 WB-06 #273 专项台账收尾 |
| 对象存储 | 通用 S3 适配器和隔离 MinIO 证据已具备；正式厂商/区域选择、追加区域测试及生产接入按负责人决定暂缓 |
| 当前推进候选 | [#265](https://github.com/Fan6512/una-seller/pull/265) 已合并（`e1d192e2`），合并后 CI 通过，隔离原生联调通过，生产发布 HOLD；[#266](https://github.com/Fan6512/una-seller/pull/266) 已于 2026-12-14 Squash Merge（merge SHA `55b6cb1c`），售后浏览器测试门禁进入 main，PR 精确 HEAD CI 与合并后 main CI 均通过；[#269](https://github.com/Fan6512/una-seller/pull/269)、[#270](https://github.com/Fan6512/una-seller/pull/270) 已合并（当时 main `73a971f4`）。[#216](https://github.com/Fan6512/una-seller/pull/216) 是旧 Windows QA。#233–#237 已关闭（由 #265 替代，历史证据保留）；#194/#232 已关闭、未合并；#272/#271/#268 已合并、主线 CI 已通过，#273 已合并（`281383a6`），主线文档 CI PASS；[#274](https://github.com/Fan6512/una-seller/pull/274) 提示文案已合并（`01a35aa0`），[主线 CI 49511276444](https://github.com/Fan6512/una-seller/actions/runs/49511276444) SUCCESS；WB-06E 转入 E1 生产启用机制设计，尚未开始，不代表发布授权 |

## 2. 当前执行路线

后端功能与客户端设计优化并行开发、分别合并；WB-06 已完成 D3.5 与 D3.6 桌面接线、D3.7 隔离验收、D3.8 独立复审，生产发布单独推进。功能状态与证据仍以第 4 节固定 ID 登记为准。

### 2.1 后端线

1. **P0 · WB-06 商品批量复制：代码研发完成，转生产发布准备。** [#265](https://github.com/Fan6512/una-seller/pull/265) 已 Squash Merge（`e1d192e2`）；代码基线 `d12eb516` 隔离 Windows Tauri/WebView2 T0–T10 PASS（QA-only 补丁、--no-sandbox；正式发布构建/默认沙箱 NOT RUN），最终独立复审 0 阻断；仅台账变更后的 PR HEAD `d6eb6f19` [CI 49450782548](https://github.com/Fan6512/una-seller/actions/runs/49450782548) 通过。合并后 [main CI 49465337427](https://github.com/Fan6512/una-seller/actions/runs/49465337427) 四作业全 PASS，PG17 107/107、0 SKIP；默认 pacing 100 行 81.74s、Family 75.58s ≤90s、单件 lane-admission/GET gate-wait P95 基线 80.264ms / 混合 281.128ms / 增量 200.864ms ≤210ms（非端到端）。#233–#237 已核实覆盖并关闭（superseded，非单独合并）。未部署、未启用、未真实批量执行，0043 无生产 applied 回执；真实平台延迟、生产 Worker 实际进程数仍 NOT RUN。 保持原有单件兼容、三层公平调度及 210ms/90s 合成硬门禁，不恢复 #194。生产发布 HOLD：先完成独立生产构建门禁设计、正式 Windows 默认沙箱验收、最新完整候选 CI、只读真实来源/生产进程数及迁移预检证据，分别授权迁移、部署、试点启用与正式发布。见 [WB-06 生产发布与启用方案](../architecture/WB-06E-PRODUCTION-RELEASE-PLAN.md)。
2. **P1 · ORD-01 / PUB-06A 同步可靠性。** [#260](https://github.com/Fan6512/una-seller/pull/260) 已合并（`03715028`，[主线 CI](https://github.com/Fan6512/una-seller/actions/runs/49123644123)通过）：详情遇 429/503 时保存成功前缀，下次从失败项续跑，不重复查前面的订单。未部署，Windows 原生/DPI 与真实平台留到发布前；ORD-01 整体仍待验收。PUB-06A 保留 4,024 条 partial，不因 42 条分层样本自动重扫；先测分页、延迟和吞吐，再考虑并发调整。

### 2.2 客户端线

1. **P0 · DS-06D 已刊登商品页收尾。** #211 共享图片、#212 定价设置与 #214 已合并；#214 已重放到 main `969e89a1` 后 Squash Merge（merge `2b2074bd`）。精确 HEAD CI [48457009955](https://github.com/Fan6512/una-seller/actions/runs/48457009955) PASS，Windows scope [48457009944](https://github.com/Fan6512/una-seller/actions/runs/48457009944) 的 29 项检查 PASS、`windows_mode=none`。店铺/站点、Family/Listing、当前页搜索及未保存保护已完成代码收敛；计划内 UI 范围冻结，进入 V1.0 Windows 集成实机验收。
2. **V1.0 UI 代码已收尾，转验收。** [#218](https://github.com/Fan6512/una-seller/pull/218) 紧凑工作台、选择器与站点标签已合并。[#220](https://github.com/Fan6512/una-seller/pull/220) 店铺管理已合并：统一「自定义名称 → 官方昵称 → seller ID」，0042 与 owner-scoped PATCH；不改变授权、官方昵称或店铺身份。原生客户端的保存/清空、改名后全局显示和授权恢复待验证；别名写入只在匹配含 0042 的隔离后端验证。
   - 店铺管理后续（[#228](https://github.com/Fan6512/una-seller/pull/228)）：已合并（`fdd7e6a5`）、未部署；[Windows NSIS 测试包构建](https://github.com/Fan6512/una-seller/actions/runs/48824926161)通过，尚未验收安装和 GUI。批准沿用紧凑列表；站点显示由 UNA Seller 云端按登录账号和店铺保存（需 0044），应用于订单、已刊登、运营中心站点选择；其他设备改动在重新打开客户端或重新登录后读取。本机写入确认后只更新对应站点；忙碌时不发送，单店结果未知只锁该店并按站点读回。全部站点汇总数据不变，站点筛选项按隐藏偏好收缩；全店同步、平台授权及实际刊登目标不变。原站点恢复绑定时，同账号同店的显示偏好保留。上线前须通过[站点偏好网关与 0044 门禁](../architecture/CLOUD_GO_API_DEPLOY.md#站点显示偏好发布门禁228)。改名线上端到端验收仍待核对网关、后端版本及 0042。

3. **桌面交互与关闭。** [#261](https://github.com/Fan6512/una-seller/pull/261) 已合并（`7d6e2885`），统一操作反馈、保留现场和减少动效；Chromium 与 TS/Vite 已验证，原生 WebView、IME、DPI 留待整体验收。DESK-08 [#223](https://github.com/Fan6512/una-seller/pull/223) 已合并，详见 §4.1；用户确认的是该项 Windows 实机，不是整套 V1.0、正式发布或 OTA。

### 2.3 共同验收

按[联合验收清单](ACCEPTANCE.md)选择场景并单独留存回执。功能状态仍以本台账第 4 节为准。

1. **P0 · WB-06 批量复制：隔离联合验收通过。** [#265](https://github.com/Fan6512/una-seller/pull/265) 已 Squash Merge（`e1d192e2`）；代码基线 `d12eb516` 隔离 Windows Tauri/WebView2 T0–T10 PASS（QA-only 补丁、--no-sandbox；正式发布构建/默认沙箱 NOT RUN），最终独立复审 0 阻断；仅台账变更后的 PR HEAD `d6eb6f19` [CI 49450782548](https://github.com/Fan6512/una-seller/actions/runs/49450782548) 通过。合并后 [main CI 49465337427](https://github.com/Fan6512/una-seller/actions/runs/49465337427) 四作业全 PASS，PG17 107/107、0 SKIP；默认 pacing 100 行 81.74s、Family 75.58s ≤90s、单件 lane-admission/GET gate-wait P95 基线 80.264ms / 混合 281.128ms / 增量 200.864ms ≤210ms（非端到端）。#233–#237 已核实覆盖并关闭（superseded，非单独合并）。未部署、未启用、未真实批量执行，0043 无生产 applied 回执；真实平台延迟、生产 Worker 实际进程数仍 NOT RUN。 生产发布 HOLD：先完成独立生产构建门禁设计、正式 Windows 默认沙箱验收、最新完整候选 CI、只读真实来源/生产进程数及迁移预检证据，分别授权迁移、部署、试点启用与正式发布。见 [WB-06 生产发布与启用方案](../architecture/WB-06E-PRODUCTION-RELEASE-PLAN.md)。
2. **V1.0 Windows 实机验收。** #223 已有 NSIS QA 原件与用户确认（逐项日志未附），不重复把该项标作未测；旧包不能作为整体验收。新候选仍需覆盖登录与店铺隔离、#228 安装/GUI、#261 原生交互、工作台/图片/SKU、WebView2、IME、键盘、DPI、休眠和后台任务连续性。别名与站点偏好分别依赖 0042、0044 与网关；OTA HOLD。
3. **FIN-02A / FIN-02B / OPS-05 与运营真实数据。** 用获准的正式用户会话只读核对订单、预计净回款、实际结算和运营汇总；未知利润显示待核实/—。逐项核对 ORD-03/04、FIN-01/02、WH-03/04/05/06、OPS-02/05 的真实会话、自然样本与 GUI；没有样本保留 NOT_RUN。

### 2.4 模块架构与后续

- **模块化。** [#224](https://github.com/Fan6512/una-seller/pull/224) 模块架构 V2 与 [#226](https://github.com/Fan6512/una-seller/pull/226) 数据归属/依赖只读审计已合并；这是规范和证据，不是代码迁移或运行时验收。保留集成式 ERP Core 与独立扩展，不做机械迁包、动态插件或微服务。
- **下一步试点。** ARCH-OPT-02A 只处理启动、取消、等待、释放的生命周期边界；ARCH-OPT-03A 只选一个低风险只读调用。不改业务任务、API 或 Schema，不挤占批量复制与桌面验收。采购/物流有实际外部系统再接单适配器。
- **后续优化：** 先处理安全及数据正确性（采集会话隔离、订单续跑发布验证、刊登不完整字段保护）；性能先合并刊登查询与列表刷新，再按首屏路线拆包。以请求次数、PG 查询量、Windows P50/P95 对照为准，不承诺整机 100 倍。

- **非本轮：** #179 AI-03、#156 发布自动化 暂不占当前两条开发线；不因此延后必要实机验收。#171 客户端验收文档与 #194/#232 已关闭、未合并，历史方案不恢复。团队/子账号权限、充值、支付、订阅、多租户等 M4 商业化能力继续冻结。未获批准不调用真实付费 Provider。
- **DS-07 运营中心：** 先确认 FIN-02A/02B/OPS-05 的真实 API 口径与覆盖率，再做 KPI、趋势、站点分布、商品排行和待办；未知利润不显示为零。
- **刊登工作台。** [#262](https://github.com/Fan6512/una-seller/pull/262) 已合并，隔离 PG17 模拟 8/8；只验证单商品／单店／单站点成功、受控恢复重试和超时不重发。[#259](https://github.com/Fan6512/una-seller/pull/259) 已合并刊登需求台账，细则见 §4.4。真实首单仍须准备可售商品、验证店铺与目标站点，图片上传和真实刊登分别授权；不提前扩批量、真实写入或标完成。
- **DS-08 / IMG-005 / IMG-02：** 后置图片编辑器与本地背景处理；先落实原图保护、资产版本、局部填色坐标、撤销重做和引用隔离。
- **CS-01/02/03：** [#241](https://github.com/Fan6512/una-seller/pull/241) 售前问答、[#242](https://github.com/Fan6512/una-seller/pull/242) 订单消息、[#243](https://github.com/Fan6512/una-seller/pull/243) 索赔回复已合并，未部署、发送默认关闭。[#266](https://github.com/Fan6512/una-seller/pull/266) 已合并售后浏览器测试门禁，覆盖 Chrome 解析、缺失/启动失败保护及六个页面场景；CI 通过不代表 Windows 原生或真实平台业务验收。先用普通未读订单验双向同步和未读不变；索赔读取、真实发送回执和生产防重索引另验，不随订单消息开启。见 [售后接口与验收边界](../architecture/WH-04-CUSTOMER-NOTIFICATIONS.md)。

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

### Webhook 治理专项（WH-01，P1）

- [Issue #281](https://github.com/Fan6512/una-seller/issues/281) · WH-01A 生产只读审计 **AUDIT_COMPLETE / MEDIUM-HIGH**，报告级限定范围复审及 R1–R6 口径修订；[现场脱敏结论](https://github.com/Fan6512/una-seller/issues/281#issuecomment-7763406075)。不等于核心业务验收 PASS；现行页面订阅已由 F1 核实、独立投递暂停状态未知；存在核心事件未匹配和超时样本，未确认业务数据丢失。复用 OPS-01、OPS-03、WH-03/04/05/06，固定 92 个功能 ID 与各行既有状态不变。
- [治理路线及门禁](../architecture/WH-01-GOVERNANCE-PLAN.md)：B1 PASS（现行页面 16 一级/25 展开项全勾选，独立暂停/grants UNKNOWN）；B2 DESK_REVIEW_COMPLETE / FIELD_REVIEW_COMPLETE_WITH_LIMITATIONS，F2/F3 PARTIAL，未知按功能启用及退订对象分阶段阻断；[现场脱敏回执](https://github.com/Fan6512/una-seller/issues/281#issuecomment-7764854743)。B3 [#284](https://github.com/Fan6512/una-seller/pull/284) 纯观测研发已合并（`bfc2ccac`，[主线 CI 49820423217](https://github.com/Fan6512/una-seller/actions/runs/49820423217) 5/5 PASS），生产发布及 B4+ HOLD，禁止生产变更。REL-04、WB-06E/E1 原有门禁不变，迁移核对独立处理。
- **PERF-A 性能诊断：验收 PASS，已合并。** [#285](https://github.com/Fan6512/una-seller/pull/285) Squash Merge `d79aae11`，精确 HEAD `4561c758`，[专项 CI 49958347885](https://github.com/Fan6512/una-seller/actions/runs/49958347885) 144/144、0 SKIP/FAIL，[常规 CI 49958347958](https://github.com/Fan6512/una-seller/actions/runs/49958347958) 5/5，Windows scope PASS/实际构建 SKIPPED；[合并主线 CI 49962534785](https://github.com/Fan6512/una-seller/actions/runs/49962534785) 已触发，待完成核验。仅测试与诊断，非商用 SLA 或运行时优化；历史 420 slot 拒绝、8 unknown 及根因未知保留。最终数据、fixture 运行限制和 CI 范围见 [PERF-A 基线](../architecture/WH-PERF-01A-BASELINE.md)。[#286](https://github.com/Fan6512/una-seller/pull/286) B0/F0 纯架构设计 Draft，待独立评审及负责人冻结；未批准 B1/F1 实施、生产部署、订阅/Worker 或迁移。
- **PERF-C2 / V1.3.1 阶段1：条件退出（隔离研发证据已归档）。** [#289](https://github.com/Fan6512/una-seller/pull/289) 负责人批准 Squash Merge [`208fc2de`](https://github.com/Fan6512/una-seller/commit/208fc2de136c9433d7194aa5662abf6bd84ba813)，精确候选 `f76f6b2540135bda13bf07994c2dd1d91d07653d`，合并树与候选806/806项一致；[常规CI 50485991125](https://github.com/Fan6512/una-seller/actions/runs/50485991125) 13 success/2 scope skip，[PG17专项 50485991094](https://github.com/Fan6512/una-seller/actions/runs/50485991094) PASS（U44/U45冻结），[Windows 50485991262](https://github.com/Fan6512/una-seller/actions/runs/50485991262) 工作流PASS/原生构建scope skip；[合并主线CI 50505361513](https://github.com/Fan6512/una-seller/actions/runs/50505361513) completed/success，13 success/2 scope skip（WB06 default pacing、WB06 PG17 and D3.3 未执行）。`STAGE1_EXIT_CONDITIONAL_PASS / STAGE1_CLOSED / STAGE2_START_APPROVAL_PENDING / STAGE2_RESOURCE_BUDGET_HARD_GATE / PRODUCTION_HOLD`。以[共同writer矩阵](../architecture/WH-PERF-C2-V131-WRITER-MATRIX.md)、[#289负责人条件签核](https://github.com/Fan6512/una-seller/pull/289#issuecomment-7869177942)、[现场回执](https://github.com/Fan6512/una-seller/pull/289#issuecomment-7868172718)为证据；保留历史失败/UNKNOWN及[非阻断整改清单](https://github.com/Fan6512/una-seller/pull/289#issuecomment-7869425761)（时序屏障、workflow计数语义、fixture清理、权限前提、文档维护）。当前生产旧revision `f0b67f4f`、共享postgres/BYPASSRLS未栅栏，单观察主机/API池3，预算未批准；阶段2退出/阶段3开工须完成真实全writer与物理锁/FK/trigger/unique及角色对象映射、旧凭据/旧二进制拒写合同，实际拓扑/Pooler/DB连接和所有调用者/峰值/故障/人工管理储备的总预算（具体数值须负责人批准）、公平窗口/份额与Proof恢复额度及其验证。不得把隔离PASS当生产安全或额度批准。#287/#292实验冻结，#290只读，#288按原责任接入；B1B开工另行批准，联合研发/隔离验收后阶段7集中升级另行批准。无生产部署/迁移/重启/平台写入/OTA，固定92项功能状态不变。
- **PERF-B1B / V1.3.1 阶段2：隔离研发交付完成，资源签核及生产激活保留门禁。** [#301](https://github.com/Fan6512/una-seller/pull/301) 负责人批准 Squash Merge [`87f7340b`](https://github.com/Fan6512/una-seller/commit/87f7340b27f8fe94538e393be7f9630651a48523)，精确候选 `c57b4949e2a89c5a31564ed47663ec8ebb2b5c49`；[常规 CI 50712252492](https://github.com/Fan6512/una-seller/actions/runs/50712252492)、[WH-PERF-01A 50712252438](https://github.com/Fan6512/una-seller/actions/runs/50712252438)、[Windows 50712252363](https://github.com/Fan6512/una-seller/actions/runs/50712252363) SUCCESS（后者原生构建 scope skip），[合并主线 CI 50718571553](https://github.com/Fan6512/una-seller/actions/runs/50718571553) SUCCESS（13 success / 2 scope skip：WB06 default pacing、WB06 PG17 and D3.3）。B1B-01～03 容量账本/生命周期/恢复凭据隔离 PASS；04～06 受限角色/写入栅栏、资源预算校验、回填及封口候选交付完成；[最终现场回执及独立复审](https://github.com/Fan6512/una-seller/pull/301#issuecomment-7899506440) 记录主机单实例 gate 实际启用及健康/回退 PASS、隔离 PG17 角色断言、P0/P1 代码缺陷为0及 P2 限制。`B1B_ISOLATED_DELIVERY_COMPLETE / B1B-05_RESOURCE_HOLD / PRODUCTION_HOLD`：PG17.11 普通连接槽57，Supavisor 15/user+db、200 客户端沿用历史 Dashboard 证据（管理 API 401，未现场复读）；15+15+1+18+8=57，18 为负责人批准的平台预算约束而非实测峰值，8 为故障储备，平台真实上界和全量调用者仍须签核。旧 postgres 池未排空且仍是现役 API/备份身份，若保留完整15则72>57；必须证明旧池零后端且禁止重连、实际受限身份/写入入口与停写封口成立。不得将隔离通过视为生产资源签核或阶段2无条件退出；阶段3开工、阶段6正式演练与阶段7切换须另行批准。保留[证据与历史失败](../architecture/WH-PERF-B1B-EVIDENCE.md)，不改变固定92项功能状态；本次合并未部署、未迁移、未切换/撤销现役凭据、未启用 Worker、未 OTA。

## 4. 固定功能 ID 总表（92 项）

每个 ID 只有一个主状态。详细技术合同、测试过程及历史审查结论保留在关联专项文档/PR/归档中。

### 4.1 平台、桌面与工程基础（18）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| BASE-01 | Go + PostgreSQL 基础采集 API、去重、持久化读回 | 已完成（限定范围） | #272 已合并、未部署：同 owner/平台/站点的明确 Mercado Libre 商品 URL 别名统一去重（含连续及编码尾斜杠），历史来源独立核验、歧义拒绝合并，部分卖点非破坏性补充；不清理历史记录，不覆盖人工稿/自有商品。不代表全部业务模块完成 | [#272](https://github.com/Fan6512/una-seller/pull/272) · [主线 CI 49480622841](https://github.com/Fan6512/una-seller/actions/runs/49480622841) |
| AUTH-01 | Windows 登录/退出、重开恢复、双账号隔离 | 已完成（限定范围） | API 主动越权、长期 Token 续签及注册策略仍需专项安全核验 | — |
| AUTH-02 | CBT 店铺连接、站点授权与独立经营模式识别 | 已完成（限定范围） | #299（STORE-MODE-01 专项）研发 CLOSED / PASS_WITH_LIMITATIONS；F1–F8 闭环，经营模式与 UP/Legacy 刊登路由解耦，CN/US remote Drop Shipping 统一 self_shipping，FTI 细分及半托映射未知；历史店铺自动核实、共享租约、五次有界重试、独立刊登恢复已合并。原授权盘点第四家及续签专项仍待核；0047 生产迁移、部署、真实账号复验、必要原生 UI 验收及 OTA HOLD；2026-12-23 负责人新增店铺级「接受消息／完全暂停」需求（尚未实现，不改变既有授权及当前生产开关），见[功能设置契约](../architecture/AUTH-02-STORE-OPERATION-SETTINGS.md) | [#299](https://github.com/Fan6512/una-seller/pull/299) · [F8](https://github.com/Fan6512/una-seller/pull/299#issuecomment-7865951881) · [main CI 50481350836](https://github.com/Fan6512/una-seller/actions/runs/50481350836) |
| ACC-01 | 账户设置、改密、再认证及编辑偏好 | 已合并待验收 | 真实 Supabase 改密/再认证及 Windows GUI 未 PASS | [#78](https://github.com/Fan6512/una-seller/pull/78) |
| DESK-01 | 桌面版本交付、Beta/正式 OTA | 暂缓 / 依赖阻塞 | Beta.1 签名制品保留；手动 GUI、财务 API、资产连通性及发布门禁通过前 OTA HOLD | [#177](https://github.com/Fan6512/una-seller/pull/177) · [#178](https://github.com/Fan6512/una-seller/pull/178) |
| DESK-02 | macOS arm64/x64 原生登录、业务 UI 与 OTA | 待开发 | 需真实 macOS 设备与获批构建；Windows 结果不能代替 macOS PASS | [跨平台规范](../architecture/CROSS_PLATFORM.md) |
| DESK-03 | 统一图片组件、高清预览、懒加载与本地缓存 | 开发中 | #211 已合并共享 ProductImage，覆盖工作台、产品箱和已刊登商品图片展示，具备有界 fallback / 手动重试；账号隔离 LRU 本地缓存尚未实现，Windows WebView2、真实图片源、IME/DPI 与页面视觉验收也未完成 | [#211](https://github.com/Fan6512/una-seller/pull/211) · [Issue #83](https://github.com/Fan6512/una-seller/issues/83) |
| DESK-03A | 已刊登商品高清图片 URL 优先级修复 | 已合并待验收 | #172 已优先 secure_url；待 Windows 多页面、像素和 DPI 实机核验 | [#172](https://github.com/Fan6512/una-seller/pull/172) |
| DESK-04 | 冷启动重新登录与缓存隔离 | 暂缓 / 依赖阻塞 | 按既定策略后置；不跨冷启动持久化 ERP 会话 | — |
| DESK-05 | 桌面统一状态动效与交互反馈 | 已完成（限定范围） | V0.7.0 已交付；#261 补充保留操作现场、统一状态反馈和减少动效，已合并；Chromium/TS/Vite 有证据，原生 WebView2/IME/DPI 与发布未验 | [#114](https://github.com/Fan6512/una-seller/pull/114) · [#261](https://github.com/Fan6512/una-seller/pull/261) · [主线 CI](https://github.com/Fan6512/una-seller/actions/runs/49008710228) |
| DESK-06 | Ding 全局操作反馈、Batch & Counter、Task 生命周期 | 已合并待验收 | #186/#187 已合并；#187 后端接口部署、真实 Worker 进度/重开恢复及 GUI 仍待验收 | [#186](https://github.com/Fan6512/una-seller/pull/186) · [#187](https://github.com/Fan6512/una-seller/pull/187) |
| DESK-07 | 桌面主导航与运营中心入口 | 已完成（限定范围） | 基础导航已交付；DS-07 运营中心是后续独立业务范围 | [#114](https://github.com/Fan6512/una-seller/pull/114) |
| DESK-08 | 窗口退出与长时间运行稳定性 | 已合并，Windows 实机验收由用户确认 | #223 已合并（`12bc397d`）。第二轮覆盖退出状态机、失败恢复、8 秒 destroy 看门狗、三编辑器 20 秒保存超时、通知持久化和 Tauri close/destroy 最小权限。运行时代码 HEAD `2f6bbf22` 的 CI/Race 通过；Windows NSIS QA artifact 16499654985 已核验，用户于 2026-12-11 确认实机验收通过（逐项日志未附）。未正式发布、未部署、未 OTA | [#223](https://github.com/Fan6512/una-seller/pull/223) |
| DS-01 | Design System V1.0 规范与文档治理 | 已完成（限定范围） | 规范与 AI 开发约束已合并；不代表后续 DS 包均完成 | [#192](https://github.com/Fan6512/una-seller/pull/192) |
| DS-06A | 商品工作台视图与基础编辑器 | 已合并待验收 | #203 与 [#218](https://github.com/Fan6512/una-seller/pull/218) 已合并；紧凑布局、来源资料只读折叠与标题去重、按需店铺管理入口及全局选择器/站点标签统一的代码和适用 CI 验收通过；待原生客户端、真实商品、保存/恢复 GUI 验收 | [#203](https://github.com/Fan6512/una-seller/pull/203) |
| DS-06B | 商品图片墙与链接管理 | 已合并待验收 | #205 已合并；待 WebView2/IME/DPI、拖拽、上传与真实商品验收 | [#205](https://github.com/Fan6512/una-seller/pull/205) |
| DS-06C | SKU 编辑器、批量编辑与定价交互 | 已合并待验收 | #207/#271 已合并；#271 UI 实际渲染验收及最终源码复审 PASS，精确 PR CI PASS；[原合并 CI 49492703600](https://github.com/Fan6512/una-seller/actions/runs/49492703600) CANCELLED（后续文档提交触发并发取消，非测试失败）；由包含 #271 的 #268 合并主线 `bbabb986` [CI 49503647812](https://github.com/Fan6512/una-seller/actions/runs/49503647812) SUCCESS 补足完整回归证据（Chromium/类目 7/7、editorUx 45/45、组合校验 3/3，零跳过，100 SKU 布局/生产构建性能、TS/Vite 均通过）；采集箱 100 SKU 真实端到端及原生实机为发布前门禁 | [#207](https://github.com/Fan6512/una-seller/pull/207) · [#271](https://github.com/Fan6512/una-seller/pull/271) |
| DOC-01 | 早期文档与当前产品状态对齐 | 已完成（限定范围） | GOV-02 更新索引、台账统计与桌面说明，GOV-03 补齐联合验收清单，GOV-04 已接入台账、清单、相对链接与私有原件误入库检查。早期资料仍需逐份判定适用范围，业务验收另记。#275/#276 主线范围检查通过，#275 前端通过，#276 前端及两次后端、扩展均 SKIPPED。#277 主线 CI 5/5 通过，PR Windows x64 编译与测试通过，未验原生 GUI。 | [#275](https://github.com/Fan6512/una-seller/pull/275) · [28fd5336 CI](https://github.com/Fan6512/una-seller/actions/runs/49563043738) · [#276](https://github.com/Fan6512/una-seller/pull/276) · [f8eb1cf1 CI](https://github.com/Fan6512/una-seller/actions/runs/49578314123) · [#277](https://github.com/Fan6512/una-seller/pull/277) · [9fb8039a CI](https://github.com/Fan6512/una-seller/actions/runs/49690224902) · [Windows](https://github.com/Fan6512/una-seller/actions/runs/49689477059) |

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
| WB-01 | 采集箱工作稿编辑、保存、CAS 冲突与重启恢复 | 已合并待验收 | #272 已合并、未部署：未补齐刊登字段仍可保存工作稿，保留结构校验、权限与 CAS；保存/离开保护已接入；待 Windows GUI 保存、放弃、取消及重启读回 | [#160](https://github.com/Fan6512/una-seller/pull/160) · [#272](https://github.com/Fan6512/una-seller/pull/272) |
| WB-02 | 独立产品库、转库、来源追溯与加入时间 | 已合并待验收 | #166 已合并；#272 已合并、未部署：不完整自有草稿保存及重开、刊登前检查和按目标反馈，Chromium 回归通过；核对生产 migration ledger、北京时间日期筛选及编辑不改变加入时间 | [#166](https://github.com/Fan6512/una-seller/pull/166) · [#272](https://github.com/Fan6512/una-seller/pull/272) |
| WB-03 | 多语言编辑、图片墙、变体 SKU/成本/收益 | 已合并待验收 | DS-06A/B/C 与 #271 已合并；SKU 规格组合、颜色快捷选择、批量编辑及草稿保护通过 PR CI、源码复审及包含 #271 的 [主线 CI 49503647812](https://github.com/Fan6512/una-seller/actions/runs/49503647812)，视觉已确认；待真实商品验证属性组合、SKU 图片/成本/库存/净回款保存及 100 SKU 端到端与原生实机验收 | [#203](https://github.com/Fan6512/una-seller/pull/203) · [#205](https://github.com/Fan6512/una-seller/pull/205) · [#207](https://github.com/Fan6512/una-seller/pull/207) · [#271](https://github.com/Fan6512/una-seller/pull/271) |
| WB-04 | 同款整理组模型、采购信息与成员生命周期 | 已合并待验收 | API 与桌面工作区已合并，Nginx 路由已修复；待合法会话列表、创建/添加/转出/冲突/历史保留实测 | [#161](https://github.com/Fan6512/una-seller/pull/161) · [#182](https://github.com/Fan6512/una-seller/pull/182) |
| WB-05 | 账户级定价、阶梯利润率、汇率及目标净回款 | 已合并待验收 | 计算引擎已合并/部署；待 GUI 核对商品/SKU 手动目标、恢复自动及全局设置只影响采集箱 | [#160](https://github.com/Fan6512/una-seller/pull/160) · [#168](https://github.com/Fan6512/una-seller/pull/168) |
| WB-06 | 跨 seller_id 一次性复制到独立账号级 OwnProduct | 已合并，隔离验收通过，待生产发布 | [#265](https://github.com/Fan6512/una-seller/pull/265) 已 Squash Merge（`e1d192e2`）；代码基线 `d12eb516` 隔离 Windows Tauri/WebView2 T0–T10 PASS（QA-only 补丁、--no-sandbox；正式发布构建/默认沙箱 NOT RUN），最终独立复审 0 阻断；仅台账变更后的 PR HEAD `d6eb6f19` [CI 49450782548](https://github.com/Fan6512/una-seller/actions/runs/49450782548) 通过。合并后 [main CI 49465337427](https://github.com/Fan6512/una-seller/actions/runs/49465337427) 四作业全 PASS，PG17 107/107、0 SKIP；默认 pacing 100 行 81.74s、Family 75.58s ≤90s、单件 lane-admission/GET gate-wait P95 基线 80.264ms / 混合 281.128ms / 增量 200.864ms ≤210ms（非端到端）。#233–#237 已核实覆盖并关闭（superseded，非单独合并）。未部署、未启用、未真实批量执行，0043 无生产 applied 回执；真实平台延迟、生产 Worker 实际进程数仍 NOT RUN。 [#274](https://github.com/Fan6512/una-seller/pull/274) 失败中文提示与重新授权指引已 Squash Merge（`01a35aa087947bf79d28166b0d166653f47cec53`）；精确 HEAD `51950586` [PR CI 49509289154](https://github.com/Fan6512/una-seller/actions/runs/49509289154) 与 [主线 CI 49511276444](https://github.com/Fan6512/una-seller/actions/runs/49511276444) SUCCESS，editorUx 46/46、类目/Chromium 7/7、SKU 组合 3/3，均零跳过；原始 reason_code 保留、未知结果先核实产品库、重授权后新建批次，重选不追加 POST。Windows scope PASS 不代表原生验收，真实平台 NOT RUN。受限检查点续跑、事务原子入库、默认关闭均保留。生产发布 HOLD：先完成独立生产构建门禁设计、正式 Windows 默认沙箱验收、最新完整候选 CI、只读真实来源/生产进程数及迁移预检证据，分别授权迁移、部署、试点启用与正式发布。见 [WB-06 生产发布与启用方案](../architecture/WB-06E-PRODUCTION-RELEASE-PLAN.md)。 | [#199](https://github.com/Fan6512/una-seller/pull/199) · [#206](https://github.com/Fan6512/una-seller/pull/206) · [#208](https://github.com/Fan6512/una-seller/pull/208) · [#209](https://github.com/Fan6512/una-seller/pull/209) · [#210](https://github.com/Fan6512/una-seller/pull/210) · [#213](https://github.com/Fan6512/una-seller/pull/213) · [#215](https://github.com/Fan6512/una-seller/pull/215) · [#222](https://github.com/Fan6512/una-seller/pull/222) · [#225](https://github.com/Fan6512/una-seller/pull/225) · [#227](https://github.com/Fan6512/una-seller/pull/227) · [#230](https://github.com/Fan6512/una-seller/pull/230) · [#265](https://github.com/Fan6512/una-seller/pull/265) · [#274](https://github.com/Fan6512/una-seller/pull/274) |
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
| PUB-04 | 已刊登商品二次编辑与官方更新 | 待开发 | [#270](https://github.com/Fan6512/una-seller/pull/270) 补充平台自动调价识别与本地价格草稿 fail-closed 保护，含标签容错、查询并发控制、完整授权快照隔离及负向证据绝对有效期；候选验收以 PR 精确 HEAD 证据为准，真正的官方商品更新仍未实现。未来任何价格 PUT 必须在服务端即时复核自动化状态，不能信任本地缓存 | [自动调价保护设计](../architecture/PUB-04-PRICE-AUTOMATION-PROTECTION-20261214.md) |
| PUB-05A | 单店单站点 UP 多变体 Family 刊登核心 | 已合并待验收 | 原 #115 代码与 0021/0022 已部署；#272 已合并但未部署：严格全局 HTTP 400 请求错误白名单且无创建候选才可事务释放、保留摘要及审计、修订递增；须新修订授权和主动确认才可重试，其他未知结果继续锁定。同店活动尝试仍以商品/店铺防重，非完整多站点刊登实现。真实平台拒绝回执契约、Windows 原生及真实刊登待发布前核验；真实图片上传和官方创建仍须独立授权，依赖 CBT-02 | [#115](https://github.com/Fan6512/una-seller/pull/115) · [#272](https://github.com/Fan6512/una-seller/pull/272) · [主线 CI 49480622841](https://github.com/Fan6512/una-seller/actions/runs/49480622841) |
| PUB-05B | 多店多站点批量刊登 | 暂缓 / 依赖阻塞 | 单店单站点真实闭环通过后再开发；成功目标不得重复创建 | — |
| PUB-06 | 平台刊登生命周期与状态管理 | 待开发 | 依赖 PUB-06B/PUB-01；原始状态、子状态、待核实与本地记录保护需完整定义 | — |
| PUB-06A | 全店全站点初始化、父子任务、断点续传与 Ding 进度 | 已部署待业务验收 | 10/10 子任务扫描完成；4,024 partial 保留。42 条抽样不代表全量验收；#183/#190 已部署，吞吐待自然样本验证 | [#141](https://github.com/Fan6512/una-seller/pull/141) · [#190](https://github.com/Fan6512/una-seller/pull/190) · [#183](https://github.com/Fan6512/una-seller/pull/183) |
| PUB-06B | 商品增量同步：仅刷新发生变化的商品 | 待开发 | 依赖可核实的 marketplace_items 订阅、事件投影与安全消费者；当前主题未启用 | — |
| PUB-07 | 已刊登商品 Family 视图、规格展开、图片墙与详情 | 已合并待验收 | 待 Windows GUI 核对 3/5/10 规格、展开/收起、窗口重排、图片清晰度和隔离 | [#114](https://github.com/Fan6512/una-seller/pull/114) · [#172](https://github.com/Fan6512/una-seller/pull/172) |
| PUB-08 | 商品 × 店铺 × 站点独立刊登记录与安全重试 | 待开发 | 活动防重键必须含 site_id；成功站点不重复创建，未知结果先核实 | — |

**刊登工作台约定（2026-12-13；需求已定，尚未交付）：**

- **先跑通首笔（CBT-02 / PUB-05A）：** 复用产品库现有「准备刊登」和 #115 的提交/核验底座，先做一件真实可售、单规格商品，选一家已验证店铺的一个 Standard UP / Net Proceeds / Remote 站点。首笔不加短码，不先上定时、翻译或批量。先核对类目、图片、库存、价格和额度；真实图片上传（如需）及首次刊登分别授权。提交一次并回读店铺、站点、SKU 与官方刊登 ID，核对官方刊登可打开，才记真实成功；超时只核对，不重发。
- **统一刊登界面（PUB-05B / PUB-08）：** 从产品库选择商品；单目标和多目标共用同一页面。店铺按自定义名分组，站点直接勾选；默认只显示已验证且设为显示的站点，隐藏站点不被批量选中，展示偏好不是授权。确认页只显示选择范围、各店短码规则和可刊登数量，不逐条展示实际买家标题，也不放标题示例。先从一件商品支持多个目标，再扩到多件商品；不为批量另做一套页面。
- **短码规则：** 不加、仅随机码、仅固定店铺短码三选一，默认不加，可选标题前或后。固定短码由用户在店铺设置填写并可修改，刊登页明确显示实际固定码和位置；短码确实用于支持提交本地标题的买家站点标题，不改变产品库原标题或英文 Family 名。选定后随尝试保存，重传沿用，修改店铺设置不影响已提交的记录。按站点/类目规则校验总长度（含分隔符与短码），只列受影响的商品与站点，不自动截断、不依赖平台截断；不把短码当作防重或绕过平台重复判定的手段。
- **结果与重传：** 店铺只分组；按「商品 × 店铺 × 站点 × 物流」单独记录结果，同店不同站点可同时成功、失败、刊登中或待核实。失败行给简明中文原因与下一步，可展开看官方错误码；仅对已确认未创建的失败目标提供修改后重传。成功行给官方链接，不重复创建；待核实先读回，核验不到不再提交。

**当前验收证据：** [#262](https://github.com/Fan6512/una-seller/pull/262) 已合并，隔离 PG17 + 模拟平台通过单商品、单店、单站点的成功、确认未创建后的受控重试、超时未知不重发。此证据不代表桌面自助重传或真实刊登；CBT-02 状态不变。

### 4.5 订单、物流与财务（11）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| ORD-01 | 订单只读同步、列表详情与跨店/站点搜索 | 已合并待验收 | 双账号隔离已有验证；#260 补齐详情 429/503 成功前缀入库与续跑。未部署；发布前仍须 Windows/DPI 和真实平台验收，并继续观测同步延迟、分页和详情覆盖 | [#90](https://github.com/Fan6512/una-seller/pull/90) · [#260](https://github.com/Fan6512/una-seller/pull/260) · [主线 CI](https://github.com/Fan6512/una-seller/actions/runs/49123644123) |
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

### 4.6 运营、Webhook、客服与模块边界（16）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| OPS-01 | Webhook 统一入口、持久队列与 Worker 基础设施 | 已完成（限定范围） | 基础设施完成不等于所有官方主题均已启用 | [#153](https://github.com/Fan6512/una-seller/pull/153) |
| OPS-02 | 运营通知中心、待办统计与最新动态 | 已部署待业务验收 | 无观测数据时 pending=null；#217 已于 2026-12-10 Squash Merge（merge SHA `49e7b909`）：已打印面单正常时仅显示最近动态，只有官方 dispatch SLA expected_date 已到期才进入待办；无官方期限不推断、不提醒。订单页 ready_to_ship 仍显示待发货；待真实问答/消息/索赔样本及 GUI 验收 | [#105](https://github.com/Fan6512/una-seller/pull/105) · [#138](https://github.com/Fan6512/una-seller/pull/138) · [#217](https://github.com/Fan6512/una-seller/pull/217) |
| OPS-03 | 订单/物流 30/60 分钟自动补偿 | 已部署待业务验收 | 已验证既有周期桶及任务清理；继续按自然样本观察，不外推至所有主题 | — |
| OPS-04 | 高级运营分析、商品监控、调价与报表 | 候选 | DS-07 先做只读经营分析；自动调价及平台写入仍不在当前范围 | — |
| OPS-05 | 运营中心每日销售额与利润总览 | 已部署待业务验收 | 汇总接线已部署；正式用户 Bearer API、首页 GUI、财务覆盖率和日期口径待验证 | [#116](https://github.com/Fan6512/una-seller/pull/116) · [#118](https://github.com/Fan6512/una-seller/pull/118) |
| WH-03 | 订单与物流 Webhook 处理器 | 已部署待业务验收 | orders/shipments 主题链路有生产自然样本；其他主题不因本项通过自动开放 | [#100](https://github.com/Fan6512/una-seller/pull/100) · [#153](https://github.com/Fan6512/una-seller/pull/153) · [#157](https://github.com/Fan6512/una-seller/pull/157) |
| WH-04 | 售前问答与售后消息只读后端 | 已部署待业务验收 | 旧只读后端状态不变；#221 订单包免已读同步和 #231 关闭回退保护已合并，未部署。普通未读会话、现行订阅和自然通知待验 | [#101](https://github.com/Fan6512/una-seller/pull/101) · [#221](https://github.com/Fan6512/una-seller/pull/221) · [#231](https://github.com/Fan6512/una-seller/pull/231) |
| WH-05 | 投诉纠纷与商品状态通知只读后端 | 已合并待验收 | claims 主题已纳入现行配置；仍需真实索赔样本和字段/期限核对，不执行官方纠纷动作 | [#139](https://github.com/Fan6512/una-seller/pull/139) · [#151](https://github.com/Fan6512/una-seller/pull/151) |
| WH-06 | Webhook ACK、去重、漏单与故障恢复 | 已部署待业务验收 | 保留 other 主题不可见、索赔自然样本不足及 missed-feed replay 关闭边界 | [#117](https://github.com/Fan6512/una-seller/pull/117) · [#153](https://github.com/Fan6512/una-seller/pull/153) · [#157](https://github.com/Fan6512/una-seller/pull/157) |
| CS-01 | 售前问答客户端 | 已合并待验收 | #241 人工确认、持久防重、只读核验已合并；真实样本、发送开关和部署待独立验收 | [#241](https://github.com/Fan6512/una-seller/pull/241) |
| CS-02 | 售后消息客户端 | 已合并待验收 | #242 单页完整会话可人工回复，未知不重发；#263/#264 已补会话补齐、只读重试、保留旧记录和列表返回的浏览器模拟证据。#266 于 2026-12-14 Squash Merge（merge SHA `55b6cb1c`）：统一 Chrome 解析与 CI fail-closed 门禁；精确 HEAD `9a05976a` 的售后逻辑 9/9、Chrome 行为 12/12、浏览器页面 6/6、TypeScript/Vite 均 PASS；合并后 main CI [49204561317](https://github.com/Fan6512/una-seller/actions/runs/49204561317) 四个 Job 全部 SUCCESS。该项是浏览器测试基础设施验收，不代表售后业务功能已完成；Windows 原生 Chrome/WebView2、真实普通未读 CBT 会话双向同步、不改平台未读及发送门禁仍待单独验收 | [#242](https://github.com/Fan6512/una-seller/pull/242) · [#263](https://github.com/Fan6512/una-seller/pull/263) · [#264](https://github.com/Fan6512/una-seller/pull/264) · [#266](https://github.com/Fan6512/una-seller/pull/266) |
| CS-03 | 投诉纠纷管理客户端 | 已合并待验收 | #240 索赔对话和 #243 按阶段人工回复已合并，未部署、读与发默认关闭。仅指定明确拒绝可重新确认一次；未知不重发。启用前核对真实角色和回执、读取的已读影响及生产 0045 防重索引 | [#240](https://github.com/Fan6512/una-seller/pull/240) · [#243](https://github.com/Fan6512/una-seller/pull/243) · [主线 CI](https://github.com/Fan6512/una-seller/actions/runs/49104190361) |
| CS-05 | 索赔调解、部分/全额退款与退款核验 | 已合并待验收 | [#268](https://github.com/Fan6512/una-seller/pull/268) 已 Squash Merge（`bbabb986450e50eba01d62eb01967a9c2b5f6acf`）；最终 PR HEAD `cb569dd58785631365e3de90c9a697b235b88ef2` [精确 CI 49498717990](https://github.com/Fan6512/una-seller/actions/runs/49498717990) SUCCESS；[合并主线 CI 49503647812](https://github.com/Fan6512/una-seller/actions/runs/49503647812) SUCCESS，Go/PG17 CS-05 专项 29/29（meli 24、httpapi 4、migration 1，零跳过）、Chromium CS-05、TS/Vite、Race、迁移及重启回归均通过；0046 已合入 main，未执行生产迁移，操作开关默认关闭。平台 POST 后必须回查索赔、expected-resolutions 与 actions-history；部分退款仅提交平台允许的 offer，买家接受前不标记退款完成；未知结果只允许 GET 核验并阻断后续写入。Windows 原生与真实平台写入均未验，未部署、未启用、未发布、未 OTA | [#268](https://github.com/Fan6512/una-seller/pull/268) · [CS-05 设计契约](../architecture/CS-05-CLAIM-ACTIONS-AND-REFUND-RECONCILIATION.md) |
| CS-04 | AI 客服辅助、翻译与回复候选 | 候选 | 仅人工采纳；自动回复不纳入当前范围 | — |
| MOD-01 | 模块 ID、数据归属、内部接口和内置模块边界 | 已完成（限定范围） | 模块 V2 规范与数据归属审计已合并；仅规范/审计完成，ARCH-OPT-02A/03A、迁包、运行时与生产验收未做 | [#224](https://github.com/Fan6512/una-seller/pull/224) · [#226](https://github.com/Fan6512/una-seller/pull/226) |
| MOD-02 | 内置应用目录/模块启用管理 | 候选 | MOD-01 稳定后再设计；不预设收费、订阅、支付或第三方动态插件 | — |

## 5. 生产、存储与发布门禁

| 范围 | 当前边界 | 放行条件 |
|---|---|---|
| 后端生产 | revision `f0b67f4f` 已部署；0034–0036 applied；T+120 通过；认证态业务仍未全验收 | 新部署须有独立候选、回滚策略、迁移清单和真实验收；禁止直接回滚旧二进制覆盖新数据 |
| 图片 Schema | 0038–0041 仅确认进入 main，当前无生产 applied 证据 | 单独核对生产 migration ledger、旧 writer/任务、备份和停写窗口，获批准后执行 |
| 商品复制 | P0：D3.5A–F 与 D3.6/D3.7/D3.8 隔离验收、独立复审已完成并合并。[#265](https://github.com/Fan6512/una-seller/pull/265) 已 Squash Merge（`e1d192e2`）；代码基线 `d12eb516` 隔离 Windows Tauri/WebView2 T0–T10 PASS（QA-only 补丁、--no-sandbox；正式发布构建/默认沙箱 NOT RUN），最终独立复审 0 阻断；仅台账变更后的 PR HEAD `d6eb6f19` [CI 49450782548](https://github.com/Fan6512/una-seller/actions/runs/49450782548) 通过。合并后 [main CI 49465337427](https://github.com/Fan6512/una-seller/actions/runs/49465337427) 四作业全 PASS，PG17 107/107、0 SKIP；默认 pacing 100 行 81.74s、Family 75.58s ≤90s、单件 lane-admission/GET gate-wait P95 基线 80.264ms / 混合 281.128ms / 增量 200.864ms ≤210ms（非端到端）。#233–#237 已核实覆盖并关闭（superseded，非单独合并）。未部署、未启用、未真实批量执行，0043 无生产 applied 回执；真实平台延迟、生产 Worker 实际进程数仍 NOT RUN。 | 生产发布 HOLD：先完成独立生产构建门禁设计、正式 Windows 默认沙箱验收、最新完整候选 CI、只读真实来源/生产进程数及迁移预检证据，分别授权迁移、部署、试点启用与正式发布。见 [WB-06 生产发布与启用方案](../architecture/WB-06E-PRODUCTION-RELEASE-PLAN.md)。 |
| 图片 Worker | `UNA_SELLER_COPY_IMAGE_WORKER_ENABLED` 默认关闭 | 必要图片 ready 闭环、存储 profile 一致性、限流/容量保护和单独授权 |
| 对象存储 | 通用 S3 适配器及 MinIO 隔离验证已完成；正式厂商/区域与生产接入暂缓 | 恢复时重新核对成本、网络、性能、数据位置、私有桶和回滚；不默认选 COS/R2/七牛 |
| Webhook | orders/shipments/claims 为当前启用主题；items/questions/messages 未启用 | 新主题必须逐项验证官方订阅、处理器、权限、幂等、回放和回滚 |
| 官方写入 | 图片上传、商品创建/更新、客服回复、纠纷动作、订阅修改均未获本文件授权 | 每项操作单独获得负责人明确授权并完成读回/防重/未知结果处理 |
| 桌面发布 | Beta.1 与 #216 Beta.2 只作固定旧基线；#223 运行时代码 HEAD `2f6bbf22` CI/Race PASS；Windows NSIS QA artifact 16499654985（SHA-256 `4dbf546d227bf9d9156008d045c0291e7d6cbb916ea04f21de8009da4e674d31`）已核验，用户确认 Windows 实机验收通过（逐项日志未附）；#223 已合并（`12bc397d`），未正式发布、未 OTA | 精确候选构建、Windows 真机退出及业务 GUI、财务 API、资产连通、回滚独立通过后再审批 |

## 6. 维护入口与历史

- **当前功能状态、执行顺序、生产边界：** 只维护本文件。
- **业务阶段路线：** [DELIVERY.md](../architecture/DELIVERY.md)，只描述 M0–M4 交付目标，不复制各功能 ID 的状态。
- **桌面视觉与交互合同：** [UNA-DESIGN-SYSTEM-V1.0.md](UNA-DESIGN-SYSTEM-V1.0.md)，只描述设计规范与 DS 包边界；当前进度引用本文件。
- **历史审查过程：** [2026-12-08 重构前快照](FEATURE-STATUS-ARCHIVE-20261208.md)及更早归档。历史记录不作为现行状态来源。
- **专项证据：** 生产部署报告、独立审查报告、PR/CI run 和真实业务验收回执；本台账只摘录当前结论与下一门禁。

维护本文件时，先核对 main SHA 和对应 CI，再核对开放 PR、生产部署回执与用户实测；更新后检查第 4 节每个 ID 只出现一次、分组与总数相符、链接有效、无旧状态残留。
