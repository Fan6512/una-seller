# UNA Seller · 功能状态总台账

> **唯一现行状态入口** · 更新时间：2026-12-31（北京时间）
>
> 产品范围：Mercado Libre CBT 跨境运营 ERP。主链路：采集 → 工作稿/产品库 → AI 整理 → CBT 刊登 → 已刊登管理 → 订单、物流、售后与财务。
>
> **固定功能 ID：92 个，全部保留。** 本文件记录当前状态、下一门禁与执行顺序；不再把每次 PR 的完整审查日志堆在现行台账。历史细节见 [2026-12-08 重构前快照](FEATURE-STATUS-ARCHIVE-20261208.md)、[2026-12-03 归档](FEATURE-STATUS-ARCHIVE-20261203.md) 和 [2026-11-30 归档](FEATURE-STATUS-ARCHIVE-20261130.md)；本轮压缩重复摘要，原始结论、旧门禁和逐次证据仍保存在 [12-23 更新前固定快照](https://github.com/Fan6512/una-seller/blob/53fdb87f174fbe468bb76b12f3017ccf295d5d4e/docs/product/FEATURE-STATUS.md)及原 PR，不用旧状态充当现行事实。

## 1. 当前项目快照

| 项目 | 当前已核实事实 |
|---|---|
| 仓库 | [Fan6512/una-seller](https://github.com/Fan6512/una-seller)，Public 仓库、Proprietary Software 专有许可；公开仓库不代表开源 |
| 上轮全量盘点基线 | main `90f55332210ba042a0afe58006c2a1a87fff3d48`，[#387](https://github.com/Fan6512/una-seller/pull/387) 已合并，[主线 CI 52719370671](https://github.com/Fan6512/una-seller/actions/runs/52719370671) SUCCESS。生产和实机沿用已有回执，未重新核验 |
| 证据口径 | 本轮核对 GitHub 合并结果、开放 PR HEAD 和本次 main CI，并沿用负责人已给出的脱敏升级/启用回执；未重新连接生产。CI、代码合并、部署、启用、真实业务验收、签名、发布/OTA 各自判定 |
| 生产后端 / Schema | 12-22 Beta.3 升级回执：revision `95890693b84520e9c47e3a5249a6c1d51fed3a48`（含 [#179](https://github.com/Fan6512/una-seller/pull/179)），0038–0049 applied（5.73s、15 新表、数据保留）；12-23 Beta.4 受控升级回执：revision `4cf8ab035f37bbd9a5211890304b8a1eb18baa1b`（[#307](https://github.com/Fan6512/una-seller/pull/307)），新增 0050 applied、服务健康正常。[Beta.3 同源演练](https://github.com/Fan6512/una-seller/actions/runs/51014304167)、[Beta.4 0050 隔离演练](https://github.com/Fan6512/una-seller/actions/runs/51104608131) 是隔离证据，不替代生产回执。最新 [#308](https://github.com/Fan6512/una-seller/pull/308) 的 0051 和 [#302](https://github.com/Fan6512/una-seller/pull/302) 的 0052 随 Beta.5（负责人受控部署回执 revision `0eee6ab6717074d015e83b65c729490cc39e59c0`）applied；0053–0072 已入 main、尚无生产迁移回执；旧 Beta.6 冻结候选 `aa8cb4afe95fdae8c496114d87de62e3899dd2e7` 未发布，不是最新主线或当前发布承诺 |
| 桌面客户端 | Beta.3 [正式签名构建](https://github.com/Fan6512/una-seller/actions/runs/51026362718) 与 Beta.4 [正式签名构建](https://github.com/Fan6512/una-seller/actions/runs/51116923079) SUCCESS，Beta.4 固定版本 tag `desktop-test-v1.0.0-beta.4`，候选 `c05dc7391` 与发布合并树一致；Release draft / pre-release，未正式发布或 OTA。负责人本轮取消旧客户端兼容与发布前 Windows 原生同源业务验收，改本人升级后实际使用；未执行项 NOT RUN，不能将已签名包当作安装或真实业务 PASS；Beta.5 正式签名客户端 Draft，Beta.6 冻结候选尚未发布 |
| 店铺 | [#299](https://github.com/Fan6512/una-seller/pull/299) 经营模式核实与 0047 已进入已部署版本；FTI 与普通自发货官方细分仍未知，统一按自发货口径处理。[#308](https://github.com/Fan6512/una-seller/pull/308) 四开关（启用/停用整店、接受消息、只读保护、允许刊登）已合并、CI 与独立复审通过；0051 已随 Beta.5 部署；四开关实际用户业务验收仍待核对。[#309](https://github.com/Fan6512/una-seller/pull/309) 合并范围已迁入 #308，原 PR 关闭未合并 |
| 商品复制 | [#265](https://github.com/Fan6512/una-seller/pull/265) D3.5A–F、D3.6–8 隔离验收通过；[#283](https://github.com/Fan6512/una-seller/pull/283) E1 安全续接、[#305](https://github.com/Fan6512/una-seller/pull/305) 首次受控契约已合并且包含于 Beta.4。生产仅按受控回执开放 ZYC 白名单试点；真实单件/批量执行、图片业务闭环未验，不扩大白名单、不把契约启用等同真实复制成功。详见 WB-06 |
| 售后 | [#306](https://github.com/Fan6512/una-seller/pull/306) 已部署显式打开订单会话与未读提示方案，后台只读未读索引、用户确认点开才读取。本地服务开关与 `marketplace_messages` 本地接收主题已按回执配置，官方订阅是否启用、自然事件与真实会话 NOT RUN；不宣称全量正文自动同步或读取不改平台已读 |
| AI / 采购 / Webhook | [#179](https://github.com/Fan6512/una-seller/pull/179) 同款组 AI 已合并且后端进入 Beta.3/4，真实付费 Provider 未验；[#295](https://github.com/Fan6512/una-seller/pull/295) 仅隔离 PG17 采购持久化合并，未接生产；[#289](https://github.com/Fan6512/una-seller/pull/289)、[#301](https://github.com/Fan6512/una-seller/pull/301)、[#303](https://github.com/Fan6512/una-seller/pull/303) 为隔离研发阶段交付，生产新调度未切换；[#304](https://github.com/Fan6512/una-seller/pull/304) 专项失败，冻结 HOLD。证据见 §3 与相关 ID |
| CI 工程 | [#293](https://github.com/Fan6512/una-seller/pull/293) Shadow 与 [#296](https://github.com/Fan6512/una-seller/pull/296) 并行切换已合并（`5f863530`，[主线 CI 50434059507](https://github.com/Fan6512/una-seller/actions/runs/50434059507) 15/15、8m38s；#289 同步首轮 7m59s、#295 7m32s，最新两业务候选均绿，#296 不再重复实验）；各次耗时仅相应范围证据，不承诺所有 CI <10 分钟。独立可信门禁与分支保护治理另行批准，不降低验证覆盖。 |
| 开放 PR（12-31，创建 #389 前的历史快照） | 共 20 个，19 Draft。#370–386 已整合，另有采购、Webhook、依赖更新各一项。详见下方 |
| 对象存储 | 图片管理已选腾讯云 COS；现有 S3 适配器已通过 MinIO 隔离验证。COS #404 北京桶单图实测通过，生产接入暂缓 |

### 1.1 主线交付与开放 PR 核对

| 范围 | 已合并内容及边界 |
|---|---|
| #337 后至 [#341](https://github.com/Fan6512/una-seller/pull/341) | Beta.6 候选准备，不能覆盖后续增量。下表保留 12-24 证据 |
| #342–353 | 授权缓存全量搜索、已刊登详情、采购明细、索赔详情、运营驾驶舱、手工单行跟踪、仓需预览、刊登历史与恢复预检、售后工作台与显式翻译（#346）、经营模式与新增站点同步（#347）、真实时钟 CDP 诊断（#348）、货小易精确订单只读合同。以 [#352](https://github.com/Fan6512/una-seller/pull/352) 和 [#353](https://github.com/Fan6512/una-seller/pull/353) 为核对入口 |
| [#368](https://github.com/Fan6512/una-seller/pull/368) `d446ce307` | #354–367 已整合。含解绑恢复、测试模型修正、采购证据、复制回执、商品编号归档、本地图片工具、Catalog 身份、Excel 预览、AI 采纳、只读财报、缩略图缓存和历史站点证据 |
| [#369](https://github.com/Fan6512/una-seller/pull/369) `d0923a807` | 复制 Worker 会话退出后的受控恢复与原策略校验，未确认线上切换 |
| [#387](https://github.com/Fan6512/una-seller/pull/387) `90f553322` | 运营、订单、已刊登与记录界面及刊登 V2 已整合。含队列、防重、回读、修改、归档和迁移恢复保护。真实写入与上线未核验 |

**#389 盘点时开放 PR 的处理决定**

- #370–386 共 17 个 Draft，逐个比对 HEAD 与[整合复审矩阵](../architecture/PUBLICATION-STACK-370-386-REVIEW.md)一致。#371 采用文档差异，#382 与 #383 分叉择取，其余按实现链整合。不要逐条重合或重新立项。出现新提交只复核相对 #387 的净增量。
- [#388](https://github.com/Fan6512/una-seller/pull/388) `7121a6dacb` Draft，1688 买单离线证据、货小易只读审批。继续在此核对归属、授权变更与人工记录保护。生产 HOLD。
- [#304](https://github.com/Fan6512/una-seller/pull/304) `466582671b` Draft，冻结，详见 §3。#368 中 #355 仅修正测试模型，不能消除原专项失败。
- [#334](https://github.com/Fan6512/una-seller/pull/334) `888b28af20` 非 Draft，工作流依赖更新，PG17 Webhook admission baseline 失败，单独处理。

**12-24 历史交付证据**

#324 所在 main `7d1d4d88` [主线 CI 51384777946](https://github.com/Fan6512/una-seller/actions/runs/51384777946) SUCCESS；后续 #325 台账及以下业务/治理增量已进入主线。逐项引用最终 PR 与实际 main push CI，scope skipped 不计业务通过；旧红灯及精确候选证据留原 PR。

| PR | 合并 SHA / 主线 CI | 限定交付、剩余边界 |
|---|---|---|
| [#327](https://github.com/Fan6512/una-seller/pull/327) | `92656f6c` · [CI 51485785994](https://github.com/Fan6512/una-seller/actions/runs/51485785994) SUCCESS | 经营提醒三渠道联合交付；#326 已关闭未合并，由联合候选承接，不重复合并；0055/0056 未部署，真实推送与采购提醒待核实。 |
| [#328](https://github.com/Fan6512/una-seller/pull/328) | `55a45814` · [CI 51499980028](https://github.com/Fan6512/una-seller/actions/runs/51499980028) SUCCESS | Action SHA 固定、CSP 正式/开发/隔离 QA 分离、独立依赖报告及历史离线合同修复；历史 WH 红灯保留。 |
| [#329](https://github.com/Fan6512/una-seller/pull/329) | `79150a25` · [CI 51504524462](https://github.com/Fan6512/una-seller/actions/runs/51504524462) SUCCESS | 连接池默认3、可配2–5（复制资源合同仍保留）、短价格事务局部超时、安全诊断、panic 未知结果不重放、10s 停机预算；生产等待基线未验。 |
| [#335](https://github.com/Fan6512/una-seller/pull/335) | `b5fdc410` · [CI 51518096803](https://github.com/Fan6512/una-seller/actions/runs/51518096803) SUCCESS | Cargo.lock 最小4包升级，固定 RustSec 数据库同口径五漏洞→零、七条旧警告保留；Windows check-only 原生Rust测试通过，非GUI/签名/上线。 |
| [#330](https://github.com/Fan6512/una-seller/pull/330) | `2c58808e` · [CI 51523464215](https://github.com/Fan6512/una-seller/actions/runs/51523464215) SUCCESS | 索赔中文显示、默认隐藏子账号 ID；未知细项不乱翻，诊断仍可访问。 |
| [#331](https://github.com/Fan6512/una-seller/pull/331) | `f1143ca2` · [CI 51528729832](https://github.com/Fan6512/una-seller/actions/runs/51528729832) SUCCESS | 仅刊登标题偏好新增 owner 云端保存（0057），CAS、账号切换、未知不重放、显式手选；旧本机全局值不默认迁入；店铺历史证据仅诊断。 |
| [#332](https://github.com/Fan6512/una-seller/pull/332) | `d33f56ef` · [CI 51532159489](https://github.com/Fan6512/una-seller/actions/runs/51532159489) SUCCESS | 订单同步跨导航保持、官方变体完整性保护/冲突未知、标题及规格展示；真实订单未验。 |
| [#333](https://github.com/Fan6512/una-seller/pull/333) | `704f3f57` · [CI 51535838718](https://github.com/Fan6512/una-seller/actions/runs/51535838718) SUCCESS | 真实分页计数、同款组视图控制同排，初始化/完成紧凑展示，失败及待核仍醒目；非真实全店验收。 |
| [#336](https://github.com/Fan6512/una-seller/pull/336) | `a1619003` · [CI 51544376642](https://github.com/Fan6512/una-seller/actions/runs/51544376642) SUCCESS | 经营模式自动两GET展示，原刊登C0三GET与门禁不变；局部取消/暂停/授权漂移中性清理，真实失败保留退避、五次暂停；5店既有失败阶段UNKNOWN，真实恢复未验。 |
| [#338](https://github.com/Fan6512/una-seller/pull/338) | `35d55117` · [CI 51564579065](https://github.com/Fan6512/una-seller/actions/runs/51564579065) SUCCESS | 回复核实本地初次及最后许可失败零派发，原未知回执及预算、手动冷却/CAS 保留；真实上游失败仍计数，不重发原POST。隔离PG17测试通过，未部署/真实平台未验。 |
| [#340](https://github.com/Fan6512/una-seller/pull/340) | `b925fc17` · [CI 51573417202](https://github.com/Fan6512/una-seller/actions/runs/51573417202) SUCCESS | #331–333 小项：加载/未核实/401提示，标题偏好仍非刊登许可；订单规格外围空白与旧重复身份冲突处理；已刊登越界末页仅补读rows、不重COUNT，失败保留上次核实，权限拒绝清空。未部署/真实使用未验。 |
| [#339](https://github.com/Fan6512/una-seller/pull/339) | `557da9f0` · [CI 51578221723](https://github.com/Fan6512/una-seller/actions/runs/51578221723) SUCCESS | 精确候选 `7abf4165` [CI 51575088260](https://github.com/Fan6512/una-seller/actions/runs/51575088260)、[PG17隔离演练 51575088247](https://github.com/Fan6512/una-seller/actions/runs/51575088247) PASS：0052→0057 69ms/replay66ms，9项旧哨兵/notify patch NULL/私有schema/worker-off保留；锁等待15026ms失败关闭、解锁104ms。非生产耗时；旧CI失败及复验记录留PR，未放宽门槛。运维失败/不确定处置合同已补，生产未迁移/部署。 |

**缺生产迁移回执清单：** 0053（#318 新订单缺失商品定向补齐）、0054（#319 已刊登商品事件投影）、0055（#327 经营提醒基础）、0056（#327 三渠道与持久额度/去重）、0057（#331 owner 标题偏好）。#327 存量0055→0056隔离演练 [51481440698](https://github.com/Fan6512/una-seller/actions/runs/51481440698)、#331 0056→0057 精确候选演练 [51525704399](https://github.com/Fan6512/una-seller/actions/runs/51525704399) 有历史证据；需要统一新发布候选，不能复用旧包宣称生产应用。 新增 0058 店铺信息、0059 采购跟踪、0060 解绑、0061 商品编号归档、0062–0070 刊登规则至已刊登操作、0071 绑定归档、0072 批次封存。核对[迁移目录](../../backend/migrations/)与[切换恢复约束](../architecture/LISTING-BINDING-0071-CUTOVER.md)，先确认实际库版本。

## 2. 当前执行路线

先完成已有能力的真实业务闭环，后端功能与客户端验收按依赖协调。以下为当前执行顺序，不替代 [DELIVERY.md](../architecture/DELIVERY.md) 的长期目标或 [ACCEPTANCE.md](ACCEPTANCE.md) 的验收动作。

**12-31 负责人已选范围与联合验收**

[#389](https://github.com/Fan6512/una-seller/pull/389) 已合并。更新基线 main `ab3d3d136be2575edd98b6a6a540c561cb93ed04`，[CI 52927229552](https://github.com/Fan6512/una-seller/actions/runs/52927229552) SUCCESS。当前只推进桌面浅色的采集商品刊登、复制商品刊登和采购。移动端、深色模式、Excel 草稿回写暂停，AI 与图片独立扩展后置。第 4 节主状态仍按已合并或已有部署证据，以下 Draft 不算交付。

- **采集及复制后刊登**。[#395](https://github.com/Fan6512/una-seller/pull/395) `3108122ed` 已修复刷新目标遮盖原批次核实错误的问题，桌面构建与定向浏览器复测 5/5 通过。后端与 `d76020f57` 相同，在临时 PG17 通过 4 项定向测试，其中刊登含 38 个子场景。采集保存、工作稿、转库和受管复制任务入队、独立入库、保存、复核分别进入同一刊登队列，租约恢复后各只模拟创建一次。已刊登商品导入修改后重新取目标审批，原刊登未改。图片资产和目标上传回执为合成数据。0074 仅隔离迁移，包内审批交接尚无真实上传调用方，无法直接用于正式刊登。
- **手工采购**。[#394](https://github.com/Fan6512/una-seller/pull/394) `38b36a4b4` 从唯一匹配的订单商品详情复制采购资料或进入整单关联。桌面构建与订单范围回归 2/2 通过。保留人工填写、只读保护与冲突重读，不自动下单。
- **复制、刊登、失败恢复与归档同步**。main `549c83872` 与上述主线 backend 无差异。独立 PG17、合成账号与模拟平台，meli 定向测试分三批 30 + 3 + 6 条顶层通过。覆盖跨站复制、并发防重、提交回执丢失、刊登部分失败与确认未创建、绑定归档、增量刷新。另跑独立实例重启，停机前复制及列表租约 2 条，停机中复制 1 条，重启后 2 条通过。首次数据库名缺少 _test 后缀被测试保护拒绝，重建隔离库复跑。各用例独立，未验证同一真实商品从复制到官方刊登再归档。
- **采购与物流**。[#388](https://github.com/Fan6512/una-seller/pull/388) `7121a6dac` 独立 PG17 采购包 30、授权代际 2、迁移重放 1 条通过。其上叠加 [#392](https://github.com/Fan6512/una-seller/pull/392) `9a972e557` 后采购包 31 条通过（含原 30）。仅比对已授权的离线买单、人工关联和货小易六页签证据。单包裹运单一致、未报采购号时只确认运单，禁止推断签收、转运或官方发货。未接真实 API、后台派发或回写。
- **AI 与图片**。在上述主线上本地合测 [#390](https://github.com/Fan6512/una-seller/pull/390) `c3ec57500` 与 [#391](https://github.com/Fan6512/una-seller/pull/391) `4c9bcbc93`。TS/Vite 构建通过，Node 与 Chrome 定向测试 90/90，含模拟授权、部分失败后回读、PNG 回调、订单切换与刊登记录重载。#390 早期 CI 的 Chrome 启动失败保留在[原始记录](https://github.com/Fan6512/una-seller/actions/runs/52927320240)。Tone 文件检查 MUST=0，构建产物视觉检查只到登录页，浅色桌面通过，深色背景和移动端输入字号未通过。
- **未验收**。Windows WebView2、macOS、真实账号、付费模型、真实资产上传后重开、生产迁移、发布及 OTA 均 NOT_RUN。下一步先在隔离环境补同一商品端到端回执、真实客户端交互及失败后重开，仍需分别批准外部操作。

**七包联合验证（2027-01-01，均为 Draft）**

- WP1 #400 `eed3e6341` 增加 0078 私有授权，续审仅限同范围同资产，成功回执复用，未知占位过期后仍显示并禁止重发，同组重复图在发送前拦截。WP2 #401 `2c477da8a` 验证转入混合结果，来源不匹配保留勾选，正确副本可打开并查看 SKU 库存缺项。WP3 #402 `06f95007e` 版本变化或未核实的行不参与批量提交，已验证四件中只提交三件。WP4 #397 `744316b3b` 覆盖同商品多规格、部分失败、未知核实及归档同步。
- WP5 #399 `380340e36` 整单实付含国内运费，不重复计入。采购号或运单变化清除发货勾选。WP6 #396 `1ed23caf0` 只读比对采购号、退款、多包裹和成本。WP7 #398 `a6c027e44` 核对 MLB remote 货小易六页收据、仓库事件与平台运单，增加两侧核对前的人工关联版本校验，失败清除旧证据。#396 单独不含后者，须与 #398 联审。等待授权接口资料，保持人工核对。
- [联合验证 #403](https://github.com/Fan6512/una-seller/pull/403) `092271502` 仅供验收，禁止合并。保留本地采购整合 `3f03faaed` 和七包整合 `6ee3af999` 的订单页、测试与 0073、0074、0075、0078 注册冲突处理。修复后空库 PG17.6 环境 Go 顶层 25 项、桌面 TS/Vite、Chrome 交互与启动诊断 8/8 通过。独立审查及交叉复核为技术建议，未取得 GitHub 合并批准。#399 早期 Tone 全局未通过，联合浅色桌面历史检查仍有 transition-all 警告。
- [七个固定提交的独立验证](https://github.com/Fan6512/una-seller/actions/runs/53092844364) 7/7 通过（按包定向 Go 与桌面构建，#400 另跑历史隔离，#401 另跑转入交互）。由 QA 分支单独运行，原堆叠 PR 不触发完整 CI。[首次](https://github.com/Fan6512/una-seller/actions/runs/53091052216)和[第二次](https://github.com/Fan6512/una-seller/actions/runs/53091432564)联合 CI 的订单测试均在 Chrome 启动期缺调试端口，后续推送取消旧运行。已保留总时限、记录启动耗时并调整端口等待。
- [第三次 CI](https://github.com/Fan6512/una-seller/actions/runs/53091914812) 订单测试通过，刊登历史测试按旧返回字段截取源码失败，修复定位并保留历史回读不解锁未知请求的断言。最后一次增量仅涉及测试和 QA 工作流，重跑该单测与两项浏览器回归 3/3 通过。[联合 CI](https://github.com/Fan6512/una-seller/actions/runs/53092850612) 15/15、[隔离 PG17 升级、重放及恢复演练](https://github.com/Fan6512/una-seller/actions/runs/53092850663) 通过。#403 汇总 25 成功、6 跳过。
- Windows 工作流跳过原生构建，WebView2、macOS、真实平台、正式对象存储和物流、付费服务、生产操作均未验。

**IMG-01B · 腾讯云 COS（2027-01-02）**

- [图片用量与客户端 Draft #405](https://github.com/Fan6512/una-seller/pull/405) `d78bc36ef` 依赖 #404。产品箱支持确认转存采集原图、手动建墙，复制商品复用受管图片墙。200/600 像素缩略图在服务端生成，客户端仅缓存到本次登录结束。存量按用户与存储配置统计，缩略图字节和命中次数仅代表本机，不推算账单。保留原图，无 CDN、付费图片处理或真实云调用。
- [联合验收 Draft #406](https://github.com/Fan6512/una-seller/pull/406) `b3addb2e7` 仅供验证，禁止整支合并。正式集成须带入 `ae8d8fde8` 的审核修复，按受管资产核对已转存采集商品，拒绝原始 URL。独立复审后已处理删除 SKU 残留配图阻塞、刊登历史回退旧图问题。PG17.6 本地联合定向通过 26 项顶层测试（含刊登 39 个子场景），4 项专用 CI 用例本地未通过环境门禁或跳过，在 [功能 CI](https://github.com/Fan6512/una-seller/actions/runs/53189244225) 和 [联合 CI](https://github.com/Fan6512/una-seller/actions/runs/53189249740) 日志中均确认编辑提交、幂等迁移、并发领取与重启三阶段通过。两分支各通过 Chrome 6 项，含主图、SKU、大图与重开。浏览器使用模拟接口，另以数据库读回验证持久化。原生 WebView 与真实业务未验。


- [独立 Draft #404](https://github.com/Fan6512/una-seller/pull/404) `cefc57fa6` 基于 main `ab3d3d136`，复用原图资产服务。独立复审已补匿名访问检查和存储驱动误配拦截。本地 PG17.6 定向 8 项通过，[远端 CI](https://github.com/Fan6512/una-seller/actions/runs/53176683497) 10 项成功、5 项跳过。
- 本地联合提交 `2f30830b1` 在 #403 `092271502` 上叠加 COS 适配，5 项顶层测试通过，含刊登 38 个子场景。采集原图与受管复制商品验证签名读回、审批、模拟平台上传、未知不重发与续审复用。匿名可读、原图损坏和来源不符会阻断。联合测试依赖未合并的刊登分支，未计入 #404 远端结果。
- #404 最新提交 `9e6ed6d5f` 已支持自定义 HTTPS 源站的 60 秒签名预览。先核验所属桶的域名绑定及两端匿名拒读，原图上传和刊登取图仍用官方端点。需补桶级只读权限 `cos:GetBucketDomain`。独立复审通过，PG17.6 定向 9 项通过，本地联合提交 `1f1cca13c` 6 项通过（含 38 个刊登子场景）。[最新远端 CI](https://github.com/Fan6512/una-seller/actions/runs/53182675957) 10 项成功、5 项跳过。未使用真实密钥或云端图片。
- 以上隔离阶段未调用真实 COS。后续经单独授权，2027-01-02 03:14（北京时间）在 #404 `9e6ed6d5f` 使用临时测试入口验证北京真实桶。仅一张 90 字节合成 PNG，15 次请求。检查域名、版本和桶 ACL 通过，条件写入 200，同键再次条件写入 409，两次签名回读均与原图一致。官方端点和自定义域名匿名 GET 均为 403，自定义域名 60 秒签名 GET 为 200，原字节一致，无强制附件响应。保留测试对象，费用未核算。
- 仅证明单图存储与读取路径。未验证有效权限全集、策略防变更、过期后拒读、旧资产可读性、原生桌面渲染或真实平台刊登。未做生产配置、部署或迁移。

| 顺序 | 复用入口与本轮增量 | 验收和停止条件 |
|---|---|---|
| P0 采集商品刊登 | #395 → #400 → #401，转入逐件核实，进入产品箱保存并核对 SKU 缺项 | 上传默认关闭，受信审批后明确确认，未知结果不重发。转入跳转已隔离验证，真实原图到平台回执仍待验 |
| P0 复制后刊登 | #401 → #402，副本图片和跨店目标逐件核对。#397 从 #395 分支验证失败恢复与归档 | 新版本重新审批，原商品不改。待验批量上传交互、客户端重开和真实平台状态 |
| P0 采购 | ORD-02 #394 → #399 整单手工采购。ORD-05/06 #388 → #392 → #396 → #398 隔离核对 | 保留人工核对，等待获授权的 1688 历史买单、退款、物流和货小易入库、转运接口文档。无自动下单、自动关联或货代推送 |
| 暂停 | WB-02/03 从现有 Excel 差异预览增加勾选确认和原草稿回写，先限已有商品及 SKU | 空白不覆盖，版本冲突停止该商品，跨账号拒绝，逐项回执，重开值一致。只写草稿 |
| 后置 | AI-03 仅同款组有效成员缺失的三语标题，依次确认回执。IMG-005/02 仅受管复制商品或 SKU 追加编辑或纯色去背景的 PNG，保留原图。普通链接草稿和复杂背景分割未覆盖 | AI 验证费用确认、取消与部分失败。图片验证原图不变、版本冲突、撤销及重开。付费调用与正式存储另批 |
| P1 条件满足后 | OPS-04 先证实 caller/client 与订阅权限。PUB-03 先盘点现有队列对 429/500 的处理，只补缺失的安全重试 | 各自独立放行。采购不覆盖人工记录，竞争数据保持只读，刊登仅对确定未发送或未创建且仍获授权的目标有限退避，未知转核实 |
| P2 后置 | 主图辅助预测、拆包、资产清理、macOS 分别等待有效图 ID、物流与财务归属、引用保护和设备条件 | 保留人工选择、数量与费用守恒、清理只预览、原生平台独立验收。第三方物流和 Webhook 冻结项不自动恢复 |

每批开工前重查 main、开放 PR 和同 ID 实现，记录缺口与验收样本。已有实现优先补验收，缺口消失即取消对应开发。

### 2.1 后端线

1. **P0 · #316–#387 后续发布准备。** Beta.5 已部署含 0051–0052；旧 Beta.6 冻结 aa8cb4af 未发布，最新 main 增量另行决定新候选；复用有效证据，针对实际增量执行隔离迁移演练、制品来源核对和必要精确 CI。后端迁移/部署与正式签名构建另行授权，保留回滚证据。不是本次台账改动授权的一部分。
2. **P0 · WB-06 / CS-02 / CBT-02 实际业务。** 先在现有已获准范围验证真实单件商品复制入库，非真实刊登；再按显式打开方案核验未读提示与用户主动打开，不能再以读正文测试无已读副作用；首次 Brazil Remote 刊登仍须准备商品、类目、图片、店铺、站点、库存与净回款，分别批准真实官方写入。普通读取、启用 Worker 与写入分开。
3. **P1 · [#302](https://github.com/Fan6512/una-seller/pull/302) 已合并，待业务验收。** 从已刊登商品选择单件导入独立产品库草稿，隔离模拟七项字段、缺项有界官方 GET 补读、同源重进不覆盖人工编辑、单商品模拟刊登通过。真实平台、图片原件转存及 Windows 原生 NOT RUN；0052 已随 Beta.5 迁移部署，不改原商品、不自动刊登，按授权范围验收。详见 WB-02。
4. **P1 · ORD-01 / PUB-06A 同步可靠性。** #260 成功前缀入库与续跑已进入已部署版本，继续按自然样本量测分页、延迟、429 与详情覆盖；4,024 条 partial 历史不因 42 条分层抽样自动重扫。先量测再调并发。

### 2.2 客户端线

1. **P0 · 四开关实际使用。** #308 代码已合并、0051 随 Beta.5 部署，正式签名客户端为 Draft；实际使用时验证重开/跨设备云端值、整店停用保留历史、消息独立、只读保护及刊登许可。不可用旧客户端推断四开关实际使用通过。只读仍可安全查看/同步，不允许可能改变已读、平台新写入或人工业务变更；整店停用优先，不承诺补偿无历史缺口。
2. **已合并桌面收尾。** DS-06C #207/#271（视觉确认、100 SKU 布局和隔离测试）及 DS-06D #211/#212/#214、#218、#220、#228、#261、#223 不再重复开发。0042 别名、0044 站点偏好及 #228 网关需在实际客户端复验；隐藏站点只影响显示，不改变授权/汇总数据。保留 #223 2026-12-11 用户确认的旧包范围，不能替代新版本验收。
3. **P1 · 发布自动化后置。** [#156](https://github.com/Fan6512/una-seller/pull/156) 已关闭未合并，旧版本限制不适用现行 Beta 签名/独立发布合同；确需自动化时另立最小范围，先 dry-run、版本与 tag 安全，不触发真实发布或覆盖已有签名制品。

### 2.3 共同验收

- 按[联合验收清单](ACCEPTANCE.md)单独留存回执；普通发布前旧客户端兼容及 Windows 同源原生业务验收按负责人决定取消，延期由本人安装后使用验证。原生/真实平台未执行仍记 NOT RUN；此前 #265 QA-only 原生隔离 PASS 与 #283 原生 NOT RUN 均保留。原生 Windows、macOS、签名构建、实际安装不是同一结论。
- 安全与数据边界不可随发布简化而取消：跨 owner、停用/只读/刊登权限、资金动作、防重、未知结果回执、真实官方写入、生产迁移和 OTA 继续独立判定。
- **FIN-02A / FIN-02B / OPS-05** 使用已获准的真实样本核对认证态 API、金额/核算覆盖率、北京时间口径及客户端展示；未知利润不显示为零。
- 商品复制先验证 ZYC 小范围试点，售后先验证提示与显式打开，不开启客服回复、索赔/退款、图片 Worker 或新增官方订阅；任何扩大开关范围均单独批准。

### 2.4 模块架构与后续

- **模块化。** [#224](https://github.com/Fan6512/una-seller/pull/224) 架构 V2 与 [#226](https://github.com/Fan6512/una-seller/pull/226) 数据归属/依赖审计已合并，是规范/证据而非迁包验收。ARCH-OPT-02A 生命周期边界、03A 低风险只读调用后置；保持集成式 Core 和独立扩展，不做机械迁包、动态插件、微服务。
- **采购。** [#295](https://github.com/Fan6512/una-seller/pull/295) 仅隔离持久化通过；R2 Core 撤权代际、真实 D1 身份/商品、调度/内存与订单投影仍是联合硬门禁，B1B/D2 写入冻结。不要预先接通生产仓库或货代动作。
- **Webhook。** #304 冻结，不阻断正常业务；优先维护现有线上接收，无新调度、角色/池切换。历史失败保留，后续合同与 COMMIT 长尾治理另批，勿盲重跑。
- **刊登工作台。** #262 隔离模拟已通过；真实单站点闭环是扩大真实刊登范围前置。已合并范围见 §4.4。
- **后续优化。** 先安全与数据正确性；DS-07 依赖财务/经营数据口径，DS-08 / IMG-005 / IMG-02 依赖原图及资产版本保护。M4 组织/成员/角色、支付、订阅、充值、多租户继续冻结；现有后端主体-资源-动作边界留给未来，不提前新增组织表。

- **本轮项目复核收口：** #338 回复核实预算、#340 标题/规格/分页小项、#339 迁移演练与运维恢复合同均已合并、独立复审及CI通过（见 §1.1）；真实生产/平台/实际使用仍待验。#334 依赖 Action 更新范围核实但 WH-PERF 原始红灯未关闭，继续 HOLD；后续依赖审计按实际证据另行处置。#156 已关闭未合，#304 保持冻结。

### 2.5 后续功能清单（12-31 校准）

原三项 P0 与经营提醒已合并待验。Excel、AI 与 Catalog 已有局部实现，下表仅安排缺口。官方能力与实际账号权限分开核验，所有真实操作单独授权。

| 优先级 / 归属 ID | 待开发增量 | 目标、约束与实施后验收 | 官方依据 |
|---|---|---|---|
| P2 · CAT-01 / IMG-01 | 待开发：主图辅助类目预测（后置） | 现有标题预测 `GET /marketplace/domain_discovery/search?q=...` 作为主流程，优先完善并用真实账号/商品验收。仅当标题预测不准确且已取得当前有效官方主图 `picture_id` 时，才考虑增加 `picture_id=...` 辅助预测；不准确情况优先保留人工选择。无图 ID 或辅助预测不可用时继续标题预测，不为预测专门上传图片、不把来源 URL 当 Picture ID、不作为刊登必经步骤。未来实施时验收已有图 ID 辅助、权限、失败回退及人工确认，未知不伪造 | [Category predictor](https://global-selling.mercadolibre.com/devsite/category-predictor/) |
| P0 · CAT-01 / CBT-02 / PUB-03 | 已合并待验收：禁刊类目检查（#316） | `GET /categories/prohibited?category_id=CBT...`；按真实店铺业务模型、物流、目标站点和卖家例外解释结果，不把全局类目状态套用到所有站点。实际点击刊登时拦截确认为禁刊的目标站点并给出原因，不把缺证据/查询失败当允许；未知仍待核实。草稿可一直保存，不因禁刊检查拦截草稿。验收禁刊/允许/例外/未知及多站点独立判定，不真实创建商品 | [Prohibited categories](https://global-selling.mercadolibre.com/devsite/en_us/metadata/prohibited-categories) |
| P0 · AUTH-02 / OPS-04 / CBT-03 | 已合并待验收：店铺绩效、刊登额度信息（#317） | `GET /global/users/seller_reputation`，只读展示店铺级别/信誉、交易、投诉、迟发、取消及核算口径；无值显示未知，按实际店铺归属隔离。`GET /marketplace/users/cap` 已在 `publicationCapacity` 用于刊登前服务端校验：要求唯一的已授权站点/物流/子卖家匹配、非负 `total_items`、`quota=0` 表示无限额、有限额度按 `quota-total_items` 校验数量，**不重复建预检**。只补店铺/站点/物流额度只读展示、quota 为 0 显示不限额、已使用 `total_items` 与剩余额度区别、异常/未知不伪造、更新时点及实际样本核对；实际刊登仍重新校验。暂停或撤权遵守现有门禁 | [Seller reputation](https://global-selling.mercadolibre.com/devsite/seller-reputation-global-selling) · [Global listing](https://global-selling.mercadolibre.com/devsite/global-listing) |
| P0 · ORD-01 / PUB-06A / PUB-01 | 已合并待验收：订单发现缺失已刊登商品后定向补齐（#318） | Webhook/订单先持久保存，不依赖商品补齐结果；后台按 owner/store/site/seller/真实 listing ID 识别本地缺失，复用 PUB-06A 单商品补齐链（若现有入口缺口仅补必要部分），`GET /marketplace/items/{item_id}`，需要时补 CBT/UP 关联。多单同商品去重、有界续跑，不阻塞订单或 Webhook、不全店重扫、不自动导入产品库或刊登。尊重整店停用、只读与授权变化；验收真实身份、任务去重、缺失及失败不影响订单读取、补后关联正确 | [Orders](https://global-selling.mercadolibre.com/devsite/manage-orders-cbt) · [Items and searches](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/items-and-searches-global-selling) |
| P1 · WB-02 / WB-03 / AI-03 | 已合并预览和候选采纳，Excel 回写暂停，AI 标题生成见 #391：产品库 Excel / AI 批量编辑 | 商品公共资料与 SKU 不拆分成两套商品导入：按原产品草稿导出 Excel、修改标题/详情/规格/重量后导回原草稿；仅 SKU 支持单独导入/导出更新。稳定且可隐藏的商品 ID、SKU ID 与版本用于归属及 CAS；预览差异，显式确认，空白不覆盖，版本冲突拒绝，保留其他字段及原图，低频内部字段只在高级资料。后续 AI 复用同一草稿批量更新入口而非另建写入链；不直接刊登、不改来源。验收跨 owner、未知/重复 ID、错版及空白反例和单独 SKU 回读 | 本地编辑需求（非平台 Excel API）；[Items and searches](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/items-and-searches-global-selling) 仅供商品字段/身份参照，AI 真实付费调用另批 |
| P1 · PUB-03 / PUB-08 / PUB-06 | 已有队列与受控恢复，待核差：429/500 闲时有限后台重试 | 复用现有失败记录及冷却、`Retry-After`，有限次数/退避/任务恢复；只自动重试已确认未发送或未创建的目标。结果未知先回读、进入独立恢复/人工核对，不能因 429/500 或超时就视为未提交；成功目标不重刊。闲时不代表无限额；遵守店铺四开关、授权、限流预算。验收明确未发重试、冷却、取消、未知零重复、既成功绝不二次创建 | [Sync and modify listings](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/sync-and-modify-listings-gs) · [Global listing](https://global-selling.mercadolibre.com/devsite/global-listing) |
| P1 · OPS-04 / PUB-04 / PUB-06B | 本地身份已合并，在线待接：Catalog 跟卖竞争监控 | 第一阶段只读获取竞争通知、`GET /marketplace/items/{item_id}/price_to_win`、竞争状态与建议；先核实真实 Catalog 身份、notifier 权限和实体归属，非 Catalog 或不可比较保持未知。不自动改价，后续人工确认改价独立授权；UP 净回款与买家价分开，不用建议买家价替代目标净回款。遵守 #270 即时价格自动化状态验证，关注官方公告 12-24 起已启用价格自动化商品 API 调价限制并在真实接入前核时点/适用范围；验收事件和只读价格、未知显示、禁自动 PUT | [Catalog competition](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt/catalog-competition-gs) · [Sync and modify listings](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/sync-and-modify-listings-gs) |
| P2 · ORD-03 / ORD-04 / ORD-06 / FIN-02A / FIN-02B | 待开发：订单拆分 | `POST /marketplace/shipments/{shipment_id}/split`，仅官方支持 ME2 drop_off/cross_docking 且未发货的范围；不泛化到其他物流模型。拆为两包、仅一次，货品/数量严格守恒，禁止重复拆分或结果未知重发；原订单取消不误判退款，新订单由官方异步通知跟踪并按 `family_pack_id` 关联，采购、货代、利润及退款归属防重。保留历史和待核结果；真实平台写入先单独审批，隔离验收数量、一次性、状态/异步回读、费用归属 | [Manage shipments](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/manage-shipments) · [Orders](https://global-selling.mercadolibre.com/devsite/manage-orders-cbt) |

| P1 · OPS-02 / CS-01 / CS-02 / CS-03 / CS-05 / ORD-01 / ORD-03 / ORD-06 | 已合并待验收：经营提醒（#327） | 云端低频定时任务只复用已同步、可核实业务证据：售前24h无回复、售后24h未处理、索赔24h或官方截止<6h取早、已付款24h未采购且未安排库存发货、临近发货截止（可设阈值）。已处理、取消、无需处理退出；未知显示待核实，不凭未知生成确证告警；不主动标已读、不增加高频官方轮询。总开关、店铺多选、每类启停/阈值、默认09:00北京时间汇总、紧急独立开关及测试推送；整店停用则暂停提醒，不改变业务权限。每日同事项最多一次，普通汇总/紧急单发，持久发送状态、未知不盲重发；最少脱敏信息，不含用户隐私、凭据、消息正文。微信 Server酱 Turbo、飞书、企业微信已共同实现：独立配置、加密凭据不回显、固定官方地址、每渠道软件限额5/日、最终许可事务去重、未派发取消不占名额、未知不重发；总闸及新账号默认关闭，旧0055存量升级隔离通过。采购/库存安排缺可证数据，仍待核实、不推送；组织团队/角色保留后续扩展，不建复杂规则引擎。0055/0056 未生产迁移；真实服务商推送、实际账号和池等待灰度另验 | [Server酱 Turbo 官方通道](https://sct.ftqq.com/docs/getting-started/channels/) |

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
- 普通台账更新可按负责人决定直接提交 main 或独立纯文档 PR；本轮采用独立文档 Draft，不直接改 main；业务代码、业务规则、架构/API、数据模型/迁移、安全、部署、CI、许可和仓库治理变更仍走独立 PR。
- 当前状态冲突时以最新 main、实际 PR merge、对应 HEAD 的 CI、生产回执及真实验收证据为准；本文件只放当前摘要，历史逐轮证据放归档或专项报告。
- 不因文档写入、PR 合并或 CI 通过而授权官方写入、生产迁移、Worker 启用、对象存储接入或 OTA。

### Webhook 治理专项（WH-01，P1）

- [Issue #281](https://github.com/Fan6512/una-seller/issues/281) · WH-01A 生产只读审计 AUDIT_COMPLETE / MEDIUM-HIGH；[治理路线](../architecture/WH-01-GOVERNANCE-PLAN.md) B1 PASS、B2 FIELD_REVIEW_COMPLETE_WITH_LIMITATIONS，F2/F3 PARTIAL，独立暂停/grants UNKNOWN。[#284](https://github.com/Fan6512/una-seller/pull/284) B3 纯观测已合并（[main CI](https://github.com/Fan6512/una-seller/actions/runs/49820423217) PASS）。真实事件缺失与超时根因仍不确定，不代表业务数据全验收。
- **PERF-A / V1.3.1 设计。** [#285](https://github.com/Fan6512/una-seller/pull/285) 144/144、0 SKIP/FAIL（[专项](https://github.com/Fan6512/una-seller/actions/runs/49958347885)），仅诊断；历史 420 slot 拒绝、8 UNKNOWN 保留，[基线](../architecture/WH-PERF-01A-BASELINE.md)。[#286](https://github.com/Fan6512/una-seller/pull/286) B0/F0 与 [#300](https://github.com/Fan6512/una-seller/pull/300) 的 [统一开发计划](../architecture/WH-PERF-V131-DEVELOPMENT-PLAN.md) 已合并；#287/#288/#290/#294 历史实验/审计已关闭未合并，不恢复独立实验链。
- **阶段 1 · 条件退出。** [#289](https://github.com/Fan6512/una-seller/pull/289) 合并 `208fc2de`（[精确 CI](https://github.com/Fan6512/una-seller/actions/runs/50485991125)、[专项](https://github.com/Fan6512/una-seller/actions/runs/50485991094)、[main CI](https://github.com/Fan6512/una-seller/actions/runs/50505361513) SUCCESS）；Windows 原生构建按范围跳过。保留 [共同 writer 矩阵](../architecture/WH-PERF-C2-V131-WRITER-MATRIX.md)、[负责人条件签核](https://github.com/Fan6512/una-seller/pull/289#issuecomment-7869177942) 和未签核资源/角色/旧写入者边界，不代表生产退出。
- **阶段 2 · 隔离交付。** [#301](https://github.com/Fan6512/una-seller/pull/301) 合并 `87f7340b`（[精确 CI](https://github.com/Fan6512/una-seller/actions/runs/50712252492)、[专项](https://github.com/Fan6512/una-seller/actions/runs/50712252438)、[main CI](https://github.com/Fan6512/una-seller/actions/runs/50718571553) SUCCESS）。B1B-01～06 容量账本、生命周期、proof、权限栅栏、初始化/迁移隔离合同已交付；[现场回执](https://github.com/Fan6512/una-seller/pull/301#issuecomment-7899506440)、[专项证据](../architecture/WH-PERF-B1B-EVIDENCE.md)。B1B-05 RESOURCE_HOLD：普通连接槽57，15+15+1+18+8=57 的预算中的18为批准约束、8为故障储备，并非全部真实峰值；Supavisor 历史控制台未现场复读，旧 postgres 池排空/不可重连、受限身份与全写入入口仍须签核。生产新链路 HOLD。
- **阶段 3 · D1/D2 隔离候选。** [#303](https://github.com/Fan6512/una-seller/pull/303) 合并 `514838b1`，HEAD `dda09030`（[精确 CI](https://github.com/Fan6512/una-seller/actions/runs/50775968223)、[WH-PERF](https://github.com/Fan6512/una-seller/actions/runs/50775968242)、[main CI](https://github.com/Fan6512/una-seller/actions/runs/50819806433) SUCCESS），[独立复审](https://github.com/Fan6512/una-seller/pull/303#pullrequestreview-6441624244) PASS_WITH_LIMITATIONS；物理键碰撞/recover、请求内 stage trace 已收口，历史 A2/A3 红灯与根因不确定保留，等待公平性/有界进展/资源门禁。不等于生产激活或阶段无条件退出。
- **阶段 3 收口 / 阶段 4：冻结。** [#304](https://github.com/Fan6512/una-seller/pull/304) 仍 OPEN/Draft、HEAD `46658267`；[常规 CI](https://github.com/Fan6512/una-seller/actions/runs/50957510602) SUCCESS，[WH-PERF 专项](https://github.com/Fan6512/una-seller/actions/runs/50957510570) FAILURE。U4.4 公式未扣除前置预算拒绝，与 B 臂实际 1 COMMIT UNKNOWN、A 臂 8 UNKNOWN 是不同问题，不能只修统计公式就认定通过。原失败见 [R500/满容量回执](https://github.com/Fan6512/una-seller/pull/304#issuecomment-7933498251)；400ms、同步提交、预算与全局准入锁的合同/尾延迟治理仍待裁决。继续现役路径，不合并本 PR、不放宽阈值、不重复完整 CI、不切 Worker/权限/生产路径。

## 4. 固定功能 ID 总表（92 项）

每个 ID 只有一个主状态。详细技术合同、测试过程及历史审查结论保留在关联专项文档/PR/归档中。

### 4.1 平台、桌面与工程基础（18）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| BASE-01 | Go + PostgreSQL 基础采集 API、去重、持久化读回 | 已完成（限定范围） | #272 已合并并纳入 Beta.3/4 后端：同 owner/平台/站点明确 Mercado Libre URL 别名去重（含连续及编码尾斜杠）；歧义拒绝合并，部分卖点非破坏性补充，不清理历史或覆盖人工稿。真实历史复验仍待进行 | [#272](https://github.com/Fan6512/una-seller/pull/272) · [主线 CI 49480622841](https://github.com/Fan6512/una-seller/actions/runs/49480622841) |
| AUTH-01 | Windows 登录/退出、重开恢复、双账号隔离 | 已完成（限定范围） | API 主动越权、长期 Token 续签及注册策略仍需专项安全核验 | — |
| AUTH-02 | CBT 店铺连接、站点授权与独立经营模式识别 | 已合并待验收 | #352 已整合新增站点同步与经营模式更新，真实站点待验。#354 解绑与恢复保护默认关闭，0060 待核验。#299 经营模式研发 CLOSED/PASS_WITH_LIMITATIONS，0047 已迁移且随 Beta.3/4 部署；CN/US remote Drop Shipping 统一 self_shipping，FTI 细分及半托官方枚举未知。历史自动核实/共享租约/有界重试及原授权复核保留。#308 四开关 0051 已合并（精确 CI、独立复审通过），随 Beta.5 部署；停用 > 只读 > 刊登，消息独立；已有许可在途/未知不误判未发，历史保留；只读仍允许安全读取同步，禁止可能已读副作用及新业务写入。恢复有队列与平台重试过期边界，不承诺无缝补齐。实际使用再验云端设置和实际业务；不提前建设 M4。见[功能设置契约](../architecture/AUTH-02-STORE-OPERATION-SETTINGS.md) / [只读刊登合同](../architecture/AUTH-02-STORE-WRITE-PROTECTION.md)；[#317](https://github.com/Fan6512/una-seller/pull/317) 店铺绩效/额度显式刷新、最多两次共享节奏 GET；未知真实字段不猜、quota=0不限额且原刊登预检保留；隔离 PG17/Chromium通过，未部署/真实账户未验；[#336](https://github.com/Fan6512/una-seller/pull/336) 自动模式两GET与完整C0三GET刊登取证分离，取消/授权漂移保留真实失败计数；历史核实失败原因UNKNOWN，真实恢复未验，未部署 | [#299](https://github.com/Fan6512/una-seller/pull/299) · [#299 main CI](https://github.com/Fan6512/una-seller/actions/runs/50481350836) · [#308](https://github.com/Fan6512/una-seller/pull/308) · [#308 精确 CI](https://github.com/Fan6512/una-seller/actions/runs/51231447411) · [WH-PERF](https://github.com/Fan6512/una-seller/actions/runs/51231447418) · [#308 main CI](https://github.com/Fan6512/una-seller/actions/runs/51235795588) · [#317](https://github.com/Fan6512/una-seller/pull/317) · [CI 51317714374](https://github.com/Fan6512/una-seller/actions/runs/51317714374) · [CI 51321879754](https://github.com/Fan6512/una-seller/actions/runs/51321879754) · [#368](https://github.com/Fan6512/una-seller/pull/368) |
| ACC-01 | 账户设置、改密、再认证及编辑偏好 | 已合并待验收 | 真实 Supabase 改密/再认证及 Windows GUI 未 PASS；[#331](https://github.com/Fan6512/una-seller/pull/331) 0057仅标题偏好owner云端写读/CAS，未生产迁移；其他既有设置及设备本地配置不泛化为所有设置已云端化；[#340](https://github.com/Fan6512/una-seller/pull/340) 标题偏好加载/未核实/401提示与回读、不重放，已合并未部署 | [#78](https://github.com/Fan6512/una-seller/pull/78) |
| DESK-01 | 桌面版本交付、Beta/正式 OTA | 暂缓 / 依赖阻塞 | Beta.3、Beta.4 与 Beta.5 正式签名制品已构建，Release draft 未正式发布/OTA。负责人取消本轮发布前旧客户端与 Windows 原生同源验收，改本人实际使用；不将跳过记 PASS，正式发布/OTA 继续 HOLD。#156 自动化旧 Draft 已关闭未合并，不自动创建 tag | [#177](https://github.com/Fan6512/una-seller/pull/177) · [#178](https://github.com/Fan6512/una-seller/pull/178) · [#307](https://github.com/Fan6512/una-seller/pull/307) · [Beta.4 正式签名](https://github.com/Fan6512/una-seller/actions/runs/51116923079) · [#156](https://github.com/Fan6512/una-seller/pull/156) |
| DESK-02 | macOS arm64/x64 原生登录、业务 UI 与 OTA | 待开发 | 需真实 macOS 设备与获批构建；Windows 结果不能代替 macOS PASS | [跨平台规范](../architecture/CROSS_PLATFORM.md) |
| DESK-03 | 统一图片组件、高清预览、懒加载与本地缓存 | 已合并待验收 | #366 已有会话级公开缩略图缓存，持久缓存和高清预览覆盖另验。#211 已合并共享 ProductImage，覆盖工作台、产品箱和已刊登商品图片展示，具备有界 fallback / 手动重试；跨会话持久缓存仍待评估，Windows WebView2、真实图片源、IME/DPI 与页面视觉验收也未完成 | [#211](https://github.com/Fan6512/una-seller/pull/211) · [Issue #83](https://github.com/Fan6512/una-seller/issues/83) · [#368](https://github.com/Fan6512/una-seller/pull/368) |
| DESK-03A | 已刊登商品高清图片 URL 优先级修复 | 已合并待验收 | #172 已优先 secure_url；待 Windows 多页面、像素和 DPI 实机核验 | [#172](https://github.com/Fan6512/una-seller/pull/172) |
| DESK-04 | 冷启动重新登录与缓存隔离 | 暂缓 / 依赖阻塞 | 按既定策略后置；不跨冷启动持久化 ERP 会话 | — |
| DESK-05 | 桌面统一状态动效与交互反馈 | 已完成（限定范围） | V0.7.0 已交付；#261 补充保留操作现场、统一状态反馈和减少动效，已合并并纳入 Beta.3/4 签名客户端。Chromium/TS/Vite 有证据，原生 WebView2/IME/DPI 与真实使用未验 | [#114](https://github.com/Fan6512/una-seller/pull/114) · [#261](https://github.com/Fan6512/una-seller/pull/261) · [主线 CI](https://github.com/Fan6512/una-seller/actions/runs/49008710228) |
| DESK-06 | Ding 全局操作反馈、Batch & Counter、Task 生命周期 | 已合并待验收 | #186/#187 已合并、后端源码纳入 Beta.3/4；Ding 的真实 Worker 进度/重开恢复及 GUI 仍待实际使用验收 | [#186](https://github.com/Fan6512/una-seller/pull/186) · [#187](https://github.com/Fan6512/una-seller/pull/187) |
| DESK-07 | 桌面主导航与运营中心入口 | 已完成（限定范围） | 基础导航已交付；DS-07 运营中心是后续独立业务范围 | [#114](https://github.com/Fan6512/una-seller/pull/114) |
| DESK-08 | 窗口退出与长时间运行稳定性 | 已合并，Windows 实机验收由用户确认 | #223 已合并（12bc397d），退出状态机、失败恢复、8 秒 destroy 看门狗、三编辑器 20 秒保存超时、通知持久化和最小权限；旧 NSIS QA artifact 16499654985 用户 2026-12-11 确认限定实机通过（逐项日志未附）。后续签名 Beta.3/4 不代替新版本实机验收，未正式发布/OTA | [#223](https://github.com/Fan6512/una-seller/pull/223) |
| DS-01 | Design System V1.0 规范与文档治理 | 已完成（限定范围） | 规范与 AI 开发约束已合并；不代表后续 DS 包均完成 | [#192](https://github.com/Fan6512/una-seller/pull/192) |
| DS-06A | 商品工作台视图与基础编辑器 | 已合并待验收 | #203 与 [#218](https://github.com/Fan6512/una-seller/pull/218) 已合并；紧凑布局、来源资料只读折叠与标题去重、按需店铺管理入口及全局选择器/站点标签统一的代码和适用 CI 验收通过；待原生客户端、真实商品、保存/恢复 GUI 验收 | [#203](https://github.com/Fan6512/una-seller/pull/203) |
| DS-06B | 商品图片墙与链接管理 | 已合并待验收 | #205 已合并；待 WebView2/IME/DPI、拖拽、上传与真实商品验收 | [#205](https://github.com/Fan6512/una-seller/pull/205) |
| DS-06C | SKU 编辑器、批量编辑与定价交互 | 已合并待验收 | #207/#271 已合并；#271 视觉确认、最终源码复审、精确 PR CI PASS。原合并 [CI 49492703600](https://github.com/Fan6512/una-seller/actions/runs/49492703600) CANCELLED（并发取消，非测试失败），包含 #271 的 #268 主线 [CI 49503647812](https://github.com/Fan6512/una-seller/actions/runs/49503647812) SUCCESS，Chromium/类目 7/7、editorUx 45/45、组合 3/3 零跳过；100 SKU 布局/生产构建、TS/Vite 通过。Beta.3/4 已签名；100 SKU 真实端到端、原生实机改实际使用验收 | [#207](https://github.com/Fan6512/una-seller/pull/207) · [#271](https://github.com/Fan6512/una-seller/pull/271) |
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
| AI-03 | 同款组 AI 整理、候选逐步保存与人工采纳 | 已部署待业务验收 | 新增 [J1 同款组已有候选批量核对与采纳](AI-GROUP-BATCH-J1.md) 仅合并待验，先复核已有生成能力再扩围。#179 同款组 AI 真实功能代码已合并并随 Beta.3/4 后端部署：active 成员事实快照、独立三语标题、共享英文详情及 ES/PT 翻译、候选保存/CAS、人工采纳；明显中/英文隐私标签过滤，不保证自由文本完美脱敏；401 不重放付费 POST，未知先读回。隔离 PG17/mock Provider、Chromium/TS/Vite、独立复审通过；真实付费 Provider/真实业务流程/原生操作 NOT RUN，付费调用另批 | [#179](https://github.com/Fan6512/una-seller/pull/179) · [精确 CI](https://github.com/Fan6512/una-seller/actions/runs/51008823923) · [main CI](https://github.com/Fan6512/una-seller/actions/runs/51011342155) · [Windows NSIS 构建](https://github.com/Fan6512/una-seller/actions/runs/51011325391) · [#368](https://github.com/Fan6512/una-seller/pull/368) |
| AI-CORE | 统一 AI 服务/模型调用基础设施 | 已部署待验收 | 服务级 egress 隔离及定向测试已过；GitHub 资产连通性需复核，真实付费 Provider 本轮无验收回执 | [#163](https://github.com/Fan6512/una-seller/pull/163) · [#165](https://github.com/Fan6512/una-seller/pull/165) |
| CRED-01 | 用户自有 AI/翻译 Key 绑定、替换、删除与显式测试 | 已合并待验收 | 核验服务端保存、owner 隔离、替换/删除和小样本调用 | [#77](https://github.com/Fan6512/una-seller/pull/77) · [#78](https://github.com/Fan6512/una-seller/pull/78) |

### 4.3 商品工作台与图片资产（16）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| WB-01 | 采集箱工作稿编辑、保存、CAS 冲突与重启恢复 | 已合并待验收 | #272 已合并并纳入 Beta.3/4：未补齐刊登字段仍可保存工作稿，保留结构校验、权限与 CAS；保存/离开保护已接入；待 Windows 实际使用验证保存、放弃、取消及重启读回 | [#160](https://github.com/Fan6512/una-seller/pull/160) · [#272](https://github.com/Fan6512/una-seller/pull/272) |
| WB-02 | 独立产品库、转库、来源追溯与加入时间 | 已合并待验收 | #359 固定商品编号与归档、#362 [Excel 导出和差异预览](PRODUCT-WORKBOOK-PREVIEW.md) 已合并，无工作簿回写。#166/#272 已合并并纳入 Beta.3/4，不完整自有草稿可保存及重开、按目标反馈；Chromium 回归通过。日期筛选、编辑不改变加入时间及真实使用待验。#302 已 Squash Merge `9bf9cadc`，最终 HEAD `f45f0bf981f261322caa51610c88b860c4f161df`，精确 CI、独立复审与合并主线 CI 通过。隔离模拟标题、详情、重量尺寸、规格/SKU、分类、来源价格/货币、图片七项投影；仅选定商品缺项有界补读（最多 4 次 GET/13s），逐派发授权重验、明确身份冲突拒绝；重复导入返回原草稿、不覆盖人工编辑；缺项可保存，单件草稿补齐后模拟既有刊登一次及目标回读通过（不表示真实刊登 PASS）。历史纯缓存及上一候选的 CI/复审整改保留于 PR。0052 随 Beta.5 迁移部署；真实平台、原图转存及 Windows 原生未验，图片 URL 仅为可编辑候选引用，源价格不等于目标净回款。不改来源、不新增 Worker、不自动刊登。 | [#166](https://github.com/Fan6512/una-seller/pull/166) · [#272](https://github.com/Fan6512/una-seller/pull/272) · [#302](https://github.com/Fan6512/una-seller/pull/302) · [精确 CI](https://github.com/Fan6512/una-seller/actions/runs/51243260628) · [main CI](https://github.com/Fan6512/una-seller/actions/runs/51248326080) · [导入契约](PUBLISHED-LISTING-TO-PRODUCT-LIBRARY.md) · [#368](https://github.com/Fan6512/una-seller/pull/368) |
| WB-03 | 多语言编辑、图片墙、变体 SKU/成本/收益 | 已合并待验收 | 仅 SKU 工作簿可比较已有规格，未新增 SKU 或写回。DS-06A/B/C 与 #271 已合并；SKU 规格组合、颜色快捷选择、批量编辑及草稿保护通过 PR CI、源码复审及包含 #271 的 [主线 CI 49503647812](https://github.com/Fan6512/una-seller/actions/runs/49503647812)，视觉已确认；待真实商品验证属性组合、SKU 图片/成本/库存/净回款保存及 100 SKU 端到端与原生实机验收 | [#203](https://github.com/Fan6512/una-seller/pull/203) · [#205](https://github.com/Fan6512/una-seller/pull/205) · [#207](https://github.com/Fan6512/una-seller/pull/207) · [#271](https://github.com/Fan6512/una-seller/pull/271) · [#368](https://github.com/Fan6512/una-seller/pull/368) |
| WB-04 | 同款整理组模型、采购信息与成员生命周期 | 已合并待验收 | API 与桌面工作区已合并，Nginx 路由已修复；待合法会话列表、创建/添加/转出/冲突/历史保留实测 | [#161](https://github.com/Fan6512/una-seller/pull/161) · [#182](https://github.com/Fan6512/una-seller/pull/182) |
| WB-05 | 账户级定价、阶梯利润率、汇率及目标净回款 | 已合并待验收 | 计算引擎已合并/部署；待 GUI 核对商品/SKU 手动目标、恢复自动及全局设置只影响采集箱 | [#160](https://github.com/Fan6512/una-seller/pull/160) · [#168](https://github.com/Fan6512/una-seller/pull/168) |
| WB-06 | 跨 seller_id 一次性复制到独立账号级 OwnProduct | 已部署待业务验收 | #358 原回执核实与 #369 会话退出恢复仅合并待验，生产 Worker 不变。#265（e1d192e2）D3.5A–F/D3.6–8 隔离验收与独立复审通过；QA-only WebView2 T0–T10 PASS（非默认沙箱正式原生），107/107 PG17、0 SKIP，100 行 81.74s/Family 75.58s ≤90s，单件等待 P95 增量 200.864ms ≤210ms（非端到端）。#274 中文错误指引与未知读回、重授权新批次已合并。#283 E1 控制/撤权/安全续接已合并，专项 50737934451 PASS；原生端到端仍 NOT RUN（负责人调整本次发布门禁，改实际使用验收），签名 smoke 不替代业务验收。#305 首次契约及同 digest/白名单检查已合并，随 Beta.4 部署且限 ZYC 受控试点；0043/0048/0049 applied。不得扩大白名单、开启其他 Worker、触发真实刊登。真实复制/图片与批量业务验收 NOT RUN，按现役允许范围先单件入库，独立核对入库来源与人工内容。见[WB-06E 门禁](../architecture/WB-06E-PRODUCTION-RELEASE-PLAN.md) | [#265](https://github.com/Fan6512/una-seller/pull/265) · [#265 main CI](https://github.com/Fan6512/una-seller/actions/runs/49465337427) · [#274](https://github.com/Fan6512/una-seller/pull/274) · [#283](https://github.com/Fan6512/una-seller/pull/283) · [E1 专项](https://github.com/Fan6512/una-seller/actions/runs/50737934451) · [#283 main CI](https://github.com/Fan6512/una-seller/actions/runs/50745519185) · [#305](https://github.com/Fan6512/una-seller/pull/305) · [精确 CI](https://github.com/Fan6512/una-seller/actions/runs/51099175392) · [#305 main CI](https://github.com/Fan6512/una-seller/actions/runs/51101402576) · [#369](https://github.com/Fan6512/una-seller/pull/369) |
| IMG-01 | Mercado Libre 官方图片上传与 Picture ID 管理 | 暂缓 / 依赖阻塞 | 等 CBT-02 可销售商品、合法素材、正式存储决策及单独官方写入授权 | — |
| IMG-01A | 图片资产模型、不可变版本、用户隔离与引用管理 | 已合并待验收 | #197 最小模型与隔离 PG17 验收通过；0038–0041 随 Beta.3 迁移 applied。生产正式 S3 接入及图片业务仍待独立验收，不因 Schema applied 推断已启用 | [#197](https://github.com/Fan6512/una-seller/pull/197) |
| IMG-01B | 通用 S3 私有存储适配器与短期签名读取 | 已合并待验收 | 已选[腾讯云 COS](../architecture/IMG-01AB-INDEPENDENT-ORIGINALS.md)。通用适配器已通过 MinIO 隔离验证，[#404](https://github.com/Fan6512/una-seller/pull/404) 已完成隔离回归及真实桶单图防覆盖、私有访问和签名读取验证，原生预览待验。图片墙与用量优化见 [#405](https://github.com/Fan6512/una-seller/pull/405)，尚未合并 | [#197](https://github.com/Fan6512/una-seller/pull/197) |
| IMG-01C | 用户内 SHA-256 秒传、上传确认与缩略图 | 已合并待验收 | 依赖 A/B；先实现实际字节校验、并发防重和未确认对象隔离；#320 e53760f5 已合并：owner/hash 验证已提交原图引用，实际字节校验、孤儿/跨 owner 拒绝、并发有界；本地 PNG 缩略图函数 max edge 240、保留原图，非持久派生/客户端缓存。PG17/MinIO 与 Media Race 隔离 CI PASS；#323 复制商品图库接线见 IMG-01D。真实存储、原生和部署 NOT RUN | [#320](https://github.com/Fan6512/una-seller/pull/320) · [CI 51345387377](https://github.com/Fan6512/una-seller/actions/runs/51345387377) · [CI 51349286205](https://github.com/Fan6512/una-seller/actions/runs/51349286205) |
| IMG-01D | 采集箱/产品箱异步图片持久化 | 已合并待验收 | 依赖 A/B/C；WB-06 必要原图任务不等于完整采集箱上传体系；#323 8e828654 已合并，仅复制商品图库本地显式上传：digest 命中不发送字节，未命中确认后 CAS 附着，未知不重发、重复组 no-op；Chromium 场景通过。通用采集/产品箱异步持久队列、关闭重启前未附着文件恢复、真实存储/原生及上线仍 NOT RUN | [#323](https://github.com/Fan6512/una-seller/pull/323) · [CI 51371686731](https://github.com/Fan6512/una-seller/actions/runs/51371686731) · [CI 51374789128](https://github.com/Fan6512/una-seller/actions/runs/51374789128) |
| IMG-01E | 无引用资产与异常上传清理 | 待开发 | 依赖 A–D；按真实引用关系、保留期和并发保护设计，生产清理另行批准 | — |
| IMG-02 | 商品背景处理、抠图与白底/透明背景 | 已合并待验收 | [本地简单背景去除](LOCAL-BACKGROUND-EDITOR-CANDIDATE.md) 已合并，复杂背景质量、原生资源占用和图库应用待验证 | [#368](https://github.com/Fan6512/una-seller/pull/368) |
| IMG-03 | AI 商品图与广告视频生成 | 候选 | 等 IMG-02、素材权利、模型许可和真实服务能力确认后立项 | — |
| IMG-004 | Mercado Libre 官方主图诊断 | 已合并待验收 | 实施前核验官方接口合同；本地诊断、官方结果、未检测和失败必须区分；#321 20eb5eb4 已合并，仅隔离官方诊断契约/Mock sender，完整授权 listing 的首个唯一官方 picture ID 与站点类目；无真实传输/路由/UI/启动开关，不改图片或刊登；PG17/零实际 HTTP 模拟 PASS，真实 API/生产 NOT RUN | [#321](https://github.com/Fan6512/una-seller/pull/321) · [CI 51354547281](https://github.com/Fan6512/una-seller/actions/runs/51354547281) · [CI 51359032664](https://github.com/Fan6512/una-seller/actions/runs/51359032664) |
| IMG-005 | 主图/副图专注图片编辑器 | 已合并待验收 | [本地编辑器](LOCAL-IMAGE-EDITOR-CANDIDATE.md) 支持裁剪、旋转、撤销及 PNG 副本，未改变商品引用 | [#368](https://github.com/Fan6512/una-seller/pull/368) |

### 4.4 CBT 类目与刊登（15）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| CAT-01 | CBT 类目预测、必填属性、枚举与单位 | 待实测 / 待联调 | 用真实商品核对至少两种类目、枚举/单位及切换类目后的历史字段保留；写入归 CBT-02；[#316](https://github.com/Fan6512/una-seller/pull/316) 禁刊预检按业务模型/物流/站点及卖家例外精确判定，缺证据不允许刊登，禁刊不阻断草稿；隔离 PG17/模拟 HTTP 和复审通过，实际官方 API、真实刊登、部署 NOT RUN | [#68](https://github.com/Fan6512/una-seller/pull/68) · [#316](https://github.com/Fan6512/una-seller/pull/316) · [CI 51306172839](https://github.com/Fan6512/una-seller/actions/runs/51306172839) · [CI 51317368697](https://github.com/Fan6512/una-seller/actions/runs/51317368697) |
| CBT-01 | 官方 C0 发布模型、只读探针与五站点授权识别 | 已完成（限定范围） | 仅只读能力识别；不包含图片上传、商品创建或官方写权限 | — |
| CBT-02 | 首次真实刊登：标准 UP + Net Proceeds + Remote | 暂缓 / 依赖阻塞 | 当前缺真实可销售商品；负责人准备商品并明确授权后再分别批准图片上传和商品创建 | — |
| CBT-03 | 站点售价/币种、库存、销售条件和店铺模板 | 已合并待验收 | 店铺规则、库存覆盖及保修已有限实现。真实售价、币种、库存和销售条件按站点核验，扩大范围依赖 CBT-02 | [#387](https://github.com/Fan6512/una-seller/pull/387) |
| PUB-01 | 已刊登商品只读读取、站点/SKU 展示与本地快照 | 已合并待验收 | #342/343 授权缓存搜索及详情、#367 历史站点证据、V2 归档与同步恢复已合并。双账号核心读取已有实测；补齐覆盖、详情/描述/规格完整性和性能验证。#302 已刊登单件导入产品库已合并且隔离模拟验收通过，0052 已随 Beta.5 部署，真实读取/实际业务待验（详见 WB-02）；[#333](https://github.com/Fan6512/una-seller/pull/333) 精确分页计数与状态紧凑展示，已合并未部署；[#340](https://github.com/Fan6512/una-seller/pull/340) 越界末页只补读不重COUNT、失败保留上次核实，权限拒绝清空 | [#27](https://github.com/Fan6512/una-seller/pull/27) · [#302](https://github.com/Fan6512/una-seller/pull/302) · [#387](https://github.com/Fan6512/una-seller/pull/387) |
| PUB-02 | 已刊登同步偶发 504 与首屏慢请求 | 观察 / 待复现 | 只有真实复现时采集 Go、代理、客户端分段证据后定点修复，不预先重构 | [Issue #38](https://github.com/Fan6512/una-seller/issues/38) · [Issue #41](https://github.com/Fan6512/una-seller/issues/41) |
| PUB-03 | 刊登记录、逐站点错误定位、安全重试与防重 | 已合并待验收 | #351 历史和预检、V2 失败原位修改与原站点恢复已合并，未知禁止重发。持久化尝试/防重核心已有；真实逐目标写入与重试验收等待 CBT-02 | [#115](https://github.com/Fan6512/una-seller/pull/115) · [#387](https://github.com/Fan6512/una-seller/pull/387) |
| PUB-04 | 已刊登商品二次编辑与官方更新 | 已合并待验收 | 含库存节点与跨站图集核实，真实更新待单独批准。复用 [#270](https://github.com/Fan6512/una-seller/pull/270) 即时自动调价核实、既有授权与详情编辑器。已核实 UP 支持按站点暂停、恢复、删除、净回款和描述更新，标题确认同站家族影响，包装与图片按变体跨站，库存按共享范围。见下方第八批限制。 | [自动调价保护设计](../architecture/PUB-04-PRICE-AUTOMATION-PROTECTION-20261214.md) · [UP 更新](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt) · [商品状态](https://global-selling.mercadolibre.com/devsite/sync-and-modify-listings-gs) · [#387](https://github.com/Fan6512/una-seller/pull/387) |
| PUB-05A | 单店单站点 UP 多变体 Family 刊登核心 | 已合并待验收 | 原 #115 代码与 0021/0022 已部署；#272 随 Beta.3/4 后端纳入：严格全局 HTTP 400 请求错误白名单且无创建候选才可事务释放、保留摘要及审计、修订递增；须新修订授权和主动确认才可重试，其他未知结果继续锁定。同店活动尝试仍以商品/店铺防重，不是完整多站点刊登。真实拒绝、原生操作及真实刊登待验；真实图片上传和官方创建分别授权，依赖 CBT-02 | [#115](https://github.com/Fan6512/una-seller/pull/115) · [#272](https://github.com/Fan6512/una-seller/pull/272) · [主线 CI 49480622841](https://github.com/Fan6512/una-seller/actions/runs/49480622841) |
| PUB-05B | V2 单店铺、多站点、多商品批量刊登 | 已合并待验收 | 含尺码多值、保修、规则后校验、持久队列及原 UP 追加站点。真实启用仍需单店单站点真实闭环。每次仅提交一家店，可连续切店提交独立任务。详见下方刊登工作台约定 | [#387](https://github.com/Fan6512/una-seller/pull/387) |
| PUB-06 | 平台刊登生命周期与状态管理 | 已合并待验收 | 归档和绑定恢复已合并，待核对 0071/0072。依赖 PUB-06B/PUB-01；原始状态、子状态、待核实与本地记录保护需完整定义；#322 e9047a9c 已合并：仅只读缓存生命周期，原始未知状态保留；描述 503 不改变在售状态，精确 item/site/logistic GET 单独重试，模拟/Chromium 通过。未实现真实描述更新，未部署/原生/真实平台 NOT RUN | [#322](https://github.com/Fan6512/una-seller/pull/322) · [CI 51361282547](https://github.com/Fan6512/una-seller/actions/runs/51361282547) · [CI 51365404425](https://github.com/Fan6512/una-seller/actions/runs/51365404425) · [#387](https://github.com/Fan6512/una-seller/pull/387) |
| PUB-06A | 全店全站点初始化、父子任务、断点续传与 Ding 进度 | 已部署待业务验收 | 10/10 子任务扫描完成；4,024 partial 保留。42 条抽样不代表全量验收；#183/#190 已部署，吞吐待自然样本验证；#318 新订单缺项后台定向补齐已合并（见 ORD-01），不全店重扫、0053 未部署 | [#141](https://github.com/Fan6512/una-seller/pull/141) · [#190](https://github.com/Fan6512/una-seller/pull/190) · [#183](https://github.com/Fan6512/una-seller/pull/183) · [#318](https://github.com/Fan6512/una-seller/pull/318) |
| PUB-06B | 商品增量同步：仅刷新发生变化的商品 | 已合并待验收 | V2 回读入库和持续增量同步路径已合并，另验运行角色和实际事件覆盖。依赖可核实的 marketplace_items 订阅、事件投影与安全消费者；当前主题未启用；#319 已 Squash 至 d4097d94；授权及时间戳约束下投影通知的已知字段，仅已刊登列表读模型，不伪造缺失商品、不覆盖更新的全量快照、不投影价格。隔离 PG17/模拟 GET 通过，0054 未迁移、真实订阅及平台未验 | [#319](https://github.com/Fan6512/una-seller/pull/319) · [CI 51338031452](https://github.com/Fan6512/una-seller/actions/runs/51338031452) · [CI 51345066039](https://github.com/Fan6512/una-seller/actions/runs/51345066039) · [#387](https://github.com/Fan6512/una-seller/pull/387) |
| PUB-07 | 已刊登商品 Family 视图、规格展开、图片墙与详情 | 已合并待验收 | 待 Windows GUI 核对 3/5/10 规格、展开/收起、窗口重排、图片清晰度和隔离 | [#114](https://github.com/Fan6512/una-seller/pull/114) · [#172](https://github.com/Fan6512/una-seller/pull/172) |
| PUB-08 | 商品 × 店铺 × 站点独立刊登记录与安全重试 | 已合并待验收 | V2 另有逐目标恢复及成功目标保护，#324 只读限制仅描述旧批次。#324 7d1d4d88 已合并：仅只读精确 product/store/site/logistic 目标历史、UNKNOWN 保持核验且防重发；原商品/店铺创建锁保留，未扩展跨站独立创建或实际重试。精确 CI 15/15 SUCCESS，新增 unit/Chrome 步骤实际通过；合并主线 CI 已核实 SUCCESS。未部署，真实官方创建/恢复、Windows 原生 NOT RUN；后续各目标记录/重试键须含 site_id，真正增加站点须按官方 existing Siteless UP 合同另验，禁止拆成独立站点 POST | [#324](https://github.com/Fan6512/una-seller/pull/324) · [CI 51381706307](https://github.com/Fan6512/una-seller/actions/runs/51381706307) · [CI 51384777946](https://github.com/Fan6512/una-seller/actions/runs/51384777946) · [#387](https://github.com/Fan6512/una-seller/pull/387) |

**刊登工作台约定（#387 已合并限定实现，以下需求按整合复审核对，未做真实刊登验收）**

- **先跑通首笔（CBT-02 / PUB-05A）：** 复用产品库现有「准备刊登」和 #115 的提交/核验底座，先做一件真实可售、单规格商品，选一家已验证店铺的一个 Standard UP / Net Proceeds / Remote 站点。首笔不加短码，不先上定时、翻译或批量。先核对类目、图片、库存、价格和额度；真实图片上传（如需）及首次刊登分别授权。提交一次并回读店铺、站点、SKU 与官方刊登 ID，核对官方刊登可打开，才记真实成功；超时只核对，不重发。
- **V2 独立刊登页（PUB-05B / PUB-08）：** 产品库单选、多选共用同一页面，带入商品编号及数量。一次只选一家店，可勾选多个站点。仅显示已验证且设为显示的站点，全选不含隐藏站点。仅用净回款 USD，不显示定价模式，不做刊登模板。点击「确认刊登」直接提交，无独立检查页或重复确认，保留服务端授权、映射、必填项及防重校验。
- **连续切店：** 切店、切站点及提交后均留在页面，保留商品编号、强制替换品牌和库存的开关与值、保修设置。仅主动清空或从产品库重新选择才替换商品列表。切店保留共同可用站点，不兼容项明确提示，不自动增加目标。切回原店恢复该店的尺码表选择并复核有效性，禁止跨店沿用尺码表 ID。
- **店铺规则：** 服务端按账号和店铺持久保存标题前后缀、指定词语替换、分语言描述前后缀及各自开关。切店加载对应规则，切站不清空。临时覆盖及文案处理不改产品库原稿，不重复追加前后缀。
- **尺码表：** 用户主动选择，不自动选表。支持手动同步店铺可用尺码表、查看、复制新建及从 ERP 创建并上传。按官方商品领域、性别和技术规格校验，逐个变体核对尺码行及目标站点结果。缺表或缺行不猜测，记录受影响目标的具体原因。
- **后台执行：** 每次确认固定本次商品版本、店铺、站点、尺码表及实际配置。服务端独立执行，在刊登记录自动刷新状态，不显示进度条，切店、修改设置或关闭客户端不改变已提交任务。按商品、变体及目标记录结果，合法目标可继续。成功、执行中或结果未知的目标禁止重复提交，新增站点沿用 PUB-08 约束。
- **短码规则（历史方案，本轮仅实现店铺文案前后缀与词语替换）：** 不加、仅随机码、仅固定店铺短码三选一，默认不加，可选标题前或后。固定短码由用户在店铺设置填写并可修改，刊登页明确显示实际固定码和位置；短码确实用于支持提交本地标题的买家站点标题，不改变产品库原标题或英文 Family 名。选定后随尝试保存，重传沿用，修改店铺设置不影响已提交的记录。按站点/类目规则校验总长度（含分隔符与短码），只列受影响的商品与站点，不自动截断、不依赖平台截断；不把短码当作防重或绕过平台重复判定的手段。
- **结果与重传：** 按「商品 × 店铺 × 站点 × 物流」记录结果，区分各变体。官方回读确认后自动进入已刊登商品，部分成功仅纳入已核实项。左侧刊登记录展示失败原因，点击后右侧复用产品库详情，定位失败站点和变体，不另建编辑面板或重复提示。支持保存修改，仅对已确认未创建的失败目标重新刊登，保留历史快照。待核实先回读，核验不到不重发。

**当前验收证据：** [#262](https://github.com/Fan6512/una-seller/pull/262) 已合并，隔离 PG17 + 模拟平台通过单商品、单店、单站点的成功、确认未创建后的受控重试、超时未知不重发。此证据不代表桌面自助重传或真实刊登；CBT-02 状态不变。

**V2 历史开发记录**（以下状态仅指当批提交时。现行实现以 #387 及 §1.1 复审矩阵为准，早期约定与最终实现冲突时按后者验收。）

- **PUB-05B 第二批（历史批次）** 店铺文案规则按账号、店铺与修订保存，支持标题前后缀、单组原词替换（可仅标题）及英、西、葡描述前后缀。库存和品牌为本轮覆盖，切店保留，不改产品库。复用单站 UP 刊登和回读，未开放多站创建。0062 仅在隔离 PostgreSQL 验证，模拟平台及 Chrome 交互通过，真实店铺与原生客户端待验。
- **PUB-05B 第三批（历史批次）** 刊登页按已保存商品的领域和官方筛选属性手动同步当前店铺可用表，支持查看、逐变体手选行、复制新建及确认上传。切店隔离，按商品版本和品牌保留当轮选择，不自动匹配。单站 UP 提交前重新查询并校验，回读区分来源与目标尺码行。0063 防重仅在隔离 PostgreSQL 验证，模拟平台和 Chrome 交互通过，原生客户端、真实店铺创建与目标站点回读待验。参考 [同步](https://global-selling.mercadolibre.com/devsite/api-docs/first-steps)、[建表](https://global-selling.mercadolibre.com/devsite/en_us/size-chart-validation/manage-size-chart)、[UP 关联](https://global-selling.mercadolibre.com/devsite/en_us/about-us/user-products-with-a-size-chart)。
- **PUB-05B 第四批（历史批次）** 同店勾选多个已获批 Remote 站点，一次确认提交，按站点和变体保留回执。任一站点未通过提交条件时整批不发。部分成功后，刊登记录仅对明确拒绝的变体开放本站补刊，沿用原版本和授权，复核成功站点的 UP、SKU 与最新映射，结果未知只核实。0064 调整防重索引，保留商品与店铺的整批创建锁。隔离 PostgreSQL、模拟平台及 Chrome 通过，生产迁移、原生客户端与真实刊登待验，保留 CBT-02 门禁。参考 [UP 创建与新增站点](https://global-selling.mercadolibre.com/devsite/messaging-after-sale-global-selling/price-per-variation-cbt)、[分站结果](https://global-selling.mercadolibre.com/devsite/en_us/official-storesglobal-selling/user-products-with-a-size-chart)。
- **PUB-05B 第五批（历史批次）** 产品库多选后，同一店铺勾选多个 Remote 站点，一次确认，桌面页按商品逐件提交，请保持页面打开。各商品独立核对版本、授权和手选尺码表。批量请求按站点隔离校验，类目禁刊等原因通过 0065 单独记录为「未提交」，其余站点继续。正式回执按商品、站点和变体保留，结果未知只核实，补刊沿用第四批已验证的其他站点 UP。客户端读取失败或版本变化仅在本轮显示。单商品流程保持原规则。隔离 PostgreSQL、模拟平台、Chrome 三商品双站及桌面构建通过，生产迁移、原生客户端和真实刊登未验，保留 CBT-02 首笔单站门禁。参考 [UP 创建与新增站点](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt)、[分站结果](https://global-selling.mercadolibre.com/devsite/en_us/manage-promotions-gs/user-products-with-a-size-chart)。
- **PUB-05B 第六批（历史批次）** 多商品一次确认，服务端持久接收后可关闭页面或客户端。0066 保存任务、站点及版本，API 后台按商品领取，服务中断后过期任务自动接续，已预留的平台请求只读核实。刊登记录每 3 秒读取 ERP，按刊登中、刊登成功、刊登失败筛选，可确认后只重试符合条件的失败目标。0067 保存后台核实进度，最多自动核实 5 次，仍可手动核实。无回执时按原站点卖家和未核实变体的 [seller_sku](https://global-selling.mercadolibre.com/devsite/items-and-searches-global-selling) 查询。间隔至少 1 分钟两次完整空查后归入失败，仅允许核实，不解除防重锁。查询限频、超时、查询异常或同 SKU 命中但身份未确认均归入刊登失败，停止后台自动核实。人工重提时先核实原请求，未确认未创建前不重复创建。按账号、店铺、站点和唯一商品编号对应的产品库 ID 在入队前排除已成功目标，不受商品修订号影响。新批次补其他站点仍需核对原版本、授权和 UP 身份。提交终止的 429 显示平台限流；[校验错误](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/validations-cbt) 跳过警告，显示可识别的阻断原因及代码。跳过站点如已有成功兄弟，核实原版本、共享资料和 UP 映射后仅新增缺失站点。整单明确未创建仍需新版本与审批。替代第五批客户端逐件提交。单商品与批量按[官方禁刊规则](https://global-selling.mercadolibre.com/devsite/en_us/metadata/prohibited-categories)处理，明确禁刊的站点直接记录刊登失败，显示站点、类目及修改建议，不发创建请求。查询异常不判为禁刊。0068 保存禁刊类目和重提来源。修改分类并取得新版审批后，可只重提禁刊站点。其他站点已有成功记录时，按新类目独立创建，保留原站点和 UP，未核实的预留仍阻止创建。隔离 PostgreSQL 测试覆盖过期接续、跨账号隔离、版本失效、拒绝重复、禁刊修正及补站，Chrome 模拟覆盖重开与重试。未执行生产迁移、原生关窗、真实进程宕机与真实刊登，保留 CBT-02 门禁。参考 [UP 新增站点](https://global-selling.mercadolibre.com/devsite/messaging-after-sale-global-selling/price-per-variation-cbt)、[站点错误判断](https://global-selling.mercadolibre.com/devsite/en_us/user-products-cbt/create-an-item-with-size-chart)。
- **PUB-05B / PUB-06B 第七批（历史批次）** ERP 回读核实的站点变体与刊登成功记录同事务写入已刊登商品，未核实项不入库。迁移 0069 后，服务端同时开启 MELI_LISTING_SYNC_WORKER_ENABLED=1 与 MELI_LISTING_CONTINUITY_ENABLED=1 可自动初始化新店及新增已验证站点，续用任务断点。已完成站点间隔 24 小时核对 ID，补齐缺失商品，按周分组复查详情（5 天内跳过，满 14 天兜底）。已配置 marketplace_items 通知时按商品补取详情，旧响应不得回退较新快照。商品未出现在扫描结果中时保留本地资料。显式重新初始化仍为全量。隔离 PostgreSQL 与模拟接口验证，未启用生产同步或真实通知。
- **PUB-04 第八批（历史批次）** 迁移 0070 后由 MELI_LISTING_ACTIONS_ENABLED=1 单独启用，默认关闭。仅店主、有操作和刊登权限、未开启只读保护、实时映射唯一的站点 UP 可修改。勾选确认后逐条处理，删除要求已暂停或关闭，保留产品库和订单。单变体弹窗支持净回款 USD、包装、图片（含单次上传 ≤ 5 MB JPEG/PNG）及库存。交叉配送回读数量，其他自管仓需手填仓库和节点，依赖平台单节点明确回执，缺失时不能用总库存确认。平台仓不改。回读后仅按已核实 ERP 关联和 SKU 回写包装，关联变化不覆盖。联动商品由第七批同步 Worker 回读。未知结果保留待核实记录，不自动重发。隔离 PostgreSQL 和模拟接口、桌面构建与浏览器交互已验证，真实店铺、原生客户端和生产迁移未验。
- **PUB-05B 第九批（历史批次）** 从失败行打开原商品详情，沿用保存、版本校验与离开保护。未提交且允许重试的后台任务可按原批次、原站点和新保存版本确认重提。已成功站点不随保存更新。已有平台回执按原记录补刊或核实。自动核实达到 5 次仍未确认的记录转入失败，只允许核实。SKU 空查不能单独解除防重锁，需有未创建证据并按原审批流程恢复。保留未选站点的失败原因。
- **PUB-04 / PUB-05B / PUB-06B 第十批（统一模拟验收）** 已刊登操作部分失败时只核实未知项，明确拒绝保留原原因。隔离 PostgreSQL 验证禁刊修正、分站重试、回读入库、包装回写、通知与断点，并单独停库重启验证租约。浏览器模拟验证原商品保存和单站重提、混合结果核实，Windows WebView2 本机模拟验证打开失败详情与重提入口。未做真实平台写入、全量 DPI/IME、macOS 或生产验收。依赖 #370 → #372 至 #379，#371 为独立原则台账。上线前先复核合并顺序、权限、迁移与各独立开关，回退时停止新提交和相关后台任务，保留回执、任务与防重记录。参考 [类目校验](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/validations-cbt)、[尺码表](https://global-selling.mercadolibre.com/devsite/manage-questions-answers-global-selling/first-steps)、[限频](https://global-selling.mercadolibre.com/devsite/en_us/pricing-reference/question-3)、[商品查询](https://global-selling.mercadolibre.com/devsite/items-and-searches-global-selling)。
- **PUB-05B 联合审查（历史批次）** 新任务入队时保存店铺文案规则快照，已有成功目标先跳过。重试重新校验店铺刊登权限，排队期间不重复显示同批次同目标的旧失败。旧任务无快照时仍校验原规则版本。
- **PUB-05B / PUB-06B 复审修正（未上线）** V2 刊登原则以 [#371](https://github.com/Fan6512/una-seller/pull/371) 为准。后台刊登与自动核实需在迁移 0065–0069 和前置迁移完成后配置 `MELI_PUBLICATION_WORKER_ENABLED=1`，默认关闭。关闭后拒绝新批次及批次重试，保留旧任务，单商品同步请求和手动回读仍独立。启用时检查队列、回执与商品库关键列。批次全跳过不创建任务，未完成的尺码表草稿需完成或取消。增量核对会补取部分详情。站点补刊遇到异常停止后续发送，已有 UP 的失败站点仍依赖原版本、有效审批及成功站点身份，不能仅凭修改资料或 SKU 空查重建。未做真实店铺写入。

**PUB-05B · #380 复审（历史批次）** 单商品回执按站点显示。补刊记录分开展示已拒绝和已发送待核实的变体。仅当原版本授权有效、同组其他站点已核实对应变体、当前没有待核实补刊时才允许尝试补刊，发送前仍需回读平台映射。无其他站点身份或已改版的失败记录仍需核实，不能直接重发。示例配置默认关闭各写入与同步开关。CI 增加目标分支为 feat/v2-* 的 PR 触发条件，历史提交未补跑，真实店铺验收仍待 CBT-02。

**PUB-05B · 第十一批（历史批次）** 单站或多站均明确拒绝、但已返回全球变体 ID 时，可在「刊登失败」按原获批版本仅补刊本站。没有已核实的其他站点时，须核实原响应全部全球变体的店铺归属、家族成员、SKU 一一对应和适用的尺码行。目标映射已存在、缺失或不明确、版本或授权已变化、有待核实发送时禁止重发。单商品上传可勾选同店已获批的新站点，复用原变体和现有后台补刊路径。按[官方 UP 追加站点规则](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt)仅发送目标销售条件。确认未创建、禁刊类目和结果未知仍分别沿用既有处理流程。隔离 PostgreSQL、模拟平台及浏览器验证，真实店铺待 CBT-02。

**PUB-05B · 第十二批（历史批次）** 单商品上传、商品编辑器刊登和确认未创建后的重新刊登统一提交现有后台队列，按商品和站点自动刷新刊登记录。队列保存商品修订、店铺文案规则、手选尺码表和保修设置，沿用过期租约恢复及发送前防重。后台仍需启用 `MELI_PUBLICATION_WORKER_ENABLED=1`。新建 UP 可由平台决定保修，或明确选择无保修、卖家保修、厂家保修，后两种按天填写期限；保修随各变体的 [sale_terms](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt) 提交。追加站点使用原 UP 并沿用官方追加请求字段。后台对应用店铺规则后的标题和描述检查 ERP 上限及 [CBT 类目文案限制](https://global-selling.mercadolibre.com/devsite/en_us/validations-cbt/category-predictor)，按失败站点记录字段、字数和上限。隔离 PostgreSQL、模拟平台和桌面浏览器回归验证；真实店铺待 CBT-02。

**PUB-05B · 第十三批（历史批次）** 手动同步和查看保留整组等效尺码。复制和新建按 [官方领域技术规格](https://global-selling.mercadolibre.com/devsite/api-docs/first-steps) 的 `multivalued` 标签编辑多个列表值，上传前校验官方选项、必填和重复值。刊登仍逐商品或变体手动选择尺码表和尺码行。后端按 [UP 尺码表关联规则](https://global-selling.mercadolibre.com/devsite/en_us/price-discount/user-products-with-a-size-chart) 核对站点、主尺码和所选行，商品的等效尺码可以匹配该行中的任一对应值。模拟平台和隔离 PostgreSQL 验证通过，真实店铺待 CBT-02。

**PUB-05B · 第十四批（历史批次）** 已刊登商品按所选站点的变体和子卖家读取可用库存节点，一次只更新同一全球变体的一个卖家仓节点。保存后核对该节点数量，数值已一致时跳过写入，平台仓维持只读。图片更新提交同一全球变体的完整有序图集。确认上传成功的文件可按摘要取回图片 ID，结果未知的上传不自动重发，图集保存结果待核实时仅做回读。公开文档未提供跨境专用节点回读或按文件摘要查询上传结果的接口。当前节点回读参照官方站点接口，真实跨境授权下的可用性待 CBT-02。参考 [Global Selling 变体更新](https://global-selling.mercadolibre.com/devsite/en_us/price-per-variation-cbt) 和 [多仓库存接口](https://developers.mercadolibre.com.mx/en_us/tools/multi-origin-stock)。

**PUB-05B · 第十五批（历史批次）** 迁移 0071 按店铺、站点、物流和子卖家隔离刊登快照与同步断点。解绑后保留历史，同一 ERP 用户和全球卖家在原有 720 小时内重授权时恢复原店铺。映射一致的站点继续原任务，新增或更换的子卖家使用独立任务，旧映射恢复时可继续原断点。缺少子卖家证据的旧快照留作历史。变体归属变化须经更新且完整的官方回读确认，旧快照归档后才切换当前数据。仍待核实的商品写入会阻止解绑。迁移修改了表主键，API 与数据库须协调升级及回退。参考 [Global Selling 店铺及站点映射](https://global-selling.mercadolibre.com/devsite/api-docs/manage-users-global-selling) 和 [UP 变体映射](https://global-selling.mercadolibre.com/devsite/en_us/support-for-integrators/price-per-variation-cbt)。

**PUB-05B · #370–386 联审（历史批次）** 第十二批沿 #383 继续，#382 为平行实现，不重复合入。#386 补齐旧入口与后台任务互斥、旧批次重试限制、类目身份与文案上限核对。混合批次跳过已有进行中或未解决记录的商品并返回数量，其他商品继续。站点变化后的续传请求保留已完成断点，显式重新初始化仍为独立操作。

### 4.5 订单、物流与财务（11）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| ORD-01 | 订单只读同步、列表详情与跨店/站点搜索 | 已部署待业务验收 | #344 采购详情与 #370 订单界面、单笔预计利润率仅合并待验。双账号隔离已有验证；#260 补齐详情 429/503 成功前缀入库与续跑，已纳入 Beta.3/4 后端。真实平台、Windows/DPI 及同步延迟、分页、详情覆盖仍需实际观察；[#318](https://github.com/Fan6512/una-seller/pull/318) 订单持久保存后缺失商品定向补齐、同源任务去重及有界恢复；授权漂移拒绝，0053 未迁移/部署，真实生产角色和平台未验；[#332](https://github.com/Fan6512/una-seller/pull/332) 同步跨导航及规格完整性、官方未知保护，已合并未部署；[#340](https://github.com/Fan6512/una-seller/pull/340) 规格外围空白/旧重复身份不继承，未知不伪造 | [#90](https://github.com/Fan6512/una-seller/pull/90) · [#260](https://github.com/Fan6512/una-seller/pull/260) · [主线 CI](https://github.com/Fan6512/una-seller/actions/runs/49123644123) · [#318](https://github.com/Fan6512/una-seller/pull/318) · [CI 51321993600](https://github.com/Fan6512/una-seller/actions/runs/51321993600) · [CI 51325191056](https://github.com/Fan6512/una-seller/actions/runs/51325191056) · [#387](https://github.com/Fan6512/una-seller/pull/387) |
| ORD-02 | 1688 采购单号、CNY 成本及国内运单手工关联 | 已合并待验收 | 当前为人工关联；核对保存、跨店隔离和真实成本读回，不称自动同步 | [#46](https://github.com/Fan6512/una-seller/pull/46) · [#54](https://github.com/Fan6512/una-seller/pull/54) |
| ORD-03 | 官方订单状态、七态履约筛选与发货 SLA | 已部署待业务验收 | 生产七态统计与 SLA 落库通过；补真实 404/非法响应退避、异常隔离和 GUI | [#137](https://github.com/Fan6512/una-seller/pull/137) |
| ORD-04 | 官方 Shipment 发货/运输/签收、运单与时间轴 | 已部署待业务验收 | 后端物流缓存已通过；新版查询入口、签收时间、北京时间及单笔刷新待 GUI 复验 | [#66](https://github.com/Fan6512/una-seller/pull/66) · [#95](https://github.com/Fan6512/una-seller/pull/95) |
| ORD-05 | 1688 授权、采购自动同步与厂家国内物流 | 暂缓 / 依赖阻塞 | #356 离线对照已入 #368，#388 扩展买单证据，自动采购和物流未放行。WP6 候选在隔离 PG 和 Chrome 核对已保存采购单、单据归属、退款及多包裹。授权读取默认关闭，1688 买家 OAuth、历史单与物流接口合同及真实验收待补，不自动覆盖成本 | [#388](https://github.com/Fan6512/una-seller/pull/388) |
| ORD-06 | 货代仓库签收/转运与官方物流双物流关联 | 暂缓 / 依赖阻塞 | #350 手工跟踪与仓需预览、#353/#357 精确订单只读合同已合并，#388 审批隔离仍在审。WP7 候选按销售订单核对货小易六页收据、独立仓库事件和官方运单。仅隔离合同，真实事件源、收据生产接线和验收待补。货小易只读证据已取样；#295 PUR-01B1A 仅隔离 PG17 四表与 Go 持久化合并（无正式迁移、无生产入口），R1 11 条池耗尽路径、A01–A08 隔离断言通过；R2 Core 授权代际、D1 真实身份商品/内存调度、订单投影为联合硬门禁。生产 D1 接线和 B1B/D2 写入仍 HOLD | [#295](https://github.com/Fan6512/una-seller/pull/295) · [精确 CI](https://github.com/Fan6512/una-seller/actions/runs/50439549782) · [main CI](https://github.com/Fan6512/una-seller/actions/runs/50466844649) · [独立复核](https://github.com/Fan6512/una-seller/pull/295#issuecomment-7861296215) · [#388](https://github.com/Fan6512/una-seller/pull/388) |
| ORD-07 | Track718 / 17TRACK 第三方物流 API | 暂缓 / 依赖阻塞 | 负责人已明确暂缓；保留官方查询和网页入口 | — |
| FIN-01 | CBT 账单只读、费用/冲正明细与快照 | 已合并待验收 | 持久化、单笔缓存和重启读回通过；补退款/共享货件费用对账及真实 429 来源 | [#49](https://github.com/Fan6512/una-seller/pull/49) · [#97](https://github.com/Fan6512/una-seller/pull/97) |
| FIN-02A | 唯一订单利润展示：预计净回款、采购/打包成本及订单日固定汇率 | 已部署待业务验收 | #181 保留单卡内人工净额兜底：账单快照缺失时，仅 paid、MLB/MLM、remote、USD、单一授权用户且本地 Pack/Shipment 均唯一的订单可核对 Seller Center 订单级净额；2026-12-10 只读快照（Supabase `una-seller` PG17.11）318 单，旧确认 0、FIN-02A 确认 0；无现存历史记录造成的 UI 损失。#191/0036 数据级验收通过；认证态 API、真实补图与净回款覆盖率待核，未知继续显示待核实 | [#181](https://github.com/Fan6512/una-seller/pull/181) · [#162](https://github.com/Fan6512/una-seller/pull/162) · [#191](https://github.com/Fan6512/una-seller/pull/191) |
| FIN-02B | 历史 Seller Center 订单净额确认接口（不等同资金到账） | 已部署待业务验收 | #181 收敛独立 UI，后端 `order-profit` API、迁移及历史字段继续保留；2026-12-10 只读计数为 0 条旧确认，不需要额外历史提示，不迁移/清理数据。真正资金结算/到账须以转账批次和收款流水证据另行建设 | [#181](https://github.com/Fan6512/una-seller/pull/181) · [#191](https://github.com/Fan6512/una-seller/pull/191) |
| FIN-03 | 高级财务统计与利润分析 | 已合并待验收 | [本地只读财报](FINANCE-REPORT-LOCAL.md) 支持最多 90 日分组和 CSV。高级利润分析仍候选，待核 FIN-01/02 退款、汇率、成本和实际结算 | [#368](https://github.com/Fan6512/una-seller/pull/368) |

### 4.6 运营、Webhook、客服与模块边界（16）

| ID | 功能范围 | 当前状态 | 下一门禁 / 说明 | 证据 |
|---|---|---|---|---|
| OPS-01 | Webhook 统一入口、持久队列与 Worker 基础设施 | 已完成（限定范围） | 基础设施完成不等于所有官方主题均已启用 | [#153](https://github.com/Fan6512/una-seller/pull/153) |
| OPS-02 | 运营通知中心、待办统计与最新动态 | 已部署待业务验收 | 无观测数据时 pending=null；#217 已于 2026-12-10 Squash Merge（merge SHA `49e7b909`）：已打印面单正常时仅显示最近动态，只有官方 dispatch SLA expected_date 已到期才进入待办；无官方期限不推断、不提醒。订单页 ready_to_ship 仍显示待发货；待真实问答/消息/索赔样本及 GUI 验收；[#327](https://github.com/Fan6512/una-seller/pull/327) 三渠道经营提醒已合并待验收，0055/0056未迁移，默认OFF，真实推送及采购提醒证据未验 | [#105](https://github.com/Fan6512/una-seller/pull/105) · [#138](https://github.com/Fan6512/una-seller/pull/138) · [#217](https://github.com/Fan6512/una-seller/pull/217) |
| OPS-03 | 订单/物流 30/60 分钟自动补偿 | 已部署待业务验收 | 已验证既有周期桶及任务清理；继续按自然样本观察，不外推至所有主题 | — |
| OPS-04 | 高级运营分析、商品监控、调价与报表 | 已合并待验收 | [Catalog F1](CATALOG-COMPETITION-F1.md) 仅本地身份接线和隔离查询，未开在线监控、订阅或自动调价。高级分析仍候选 | [#368](https://github.com/Fan6512/una-seller/pull/368) |
| OPS-05 | 运营中心每日销售额与利润总览 | 已部署待业务验收 | #349 驾驶舱与 #370 界面整合已合并，新增范围无生产验收回执。汇总接线已部署；正式用户 Bearer API、首页 GUI、财务覆盖率和日期口径待验证。新版驾驶舱与信息中心已合并待验收：USD 商品销售额、既有 FIN-02A 预计利润、实际结算待核实；逐店显式核实官方信息及既有 updater 版本信号。0058 尚未迁移生产，0057→0058 专项发布演练、真实平台及 Windows 实机 NOT RUN。详见 [运营概要](../architecture/OPS-02-OPERATIONS-SUMMARY.md)、[信息中心](../architecture/STORE-INFORMATION-CENTER.md) | [#116](https://github.com/Fan6512/una-seller/pull/116) · [#118](https://github.com/Fan6512/una-seller/pull/118) · [#387](https://github.com/Fan6512/una-seller/pull/387) |
| WH-03 | 订单与物流 Webhook 处理器 | 已部署待业务验收 | orders/shipments 主题链路有生产自然样本；其他主题不因本项通过自动开放 | [#100](https://github.com/Fan6512/una-seller/pull/100) · [#153](https://github.com/Fan6512/una-seller/pull/153) · [#157](https://github.com/Fan6512/una-seller/pull/157) |
| WH-04 | 售前问答与售后消息只读后端 | 已部署待业务验收 | #221/#231 历史免已读路径已被 #306 显式打开策略收束。真实诊断旧路径 403、新端点即使 mark_as_read=false 仍改变一条未读；已停止探测。Beta.4 已部署：后台只请求未读索引提示，用户显式确认点开才读取可能标已读的正文，不自动重试未知。0050 applied；本地 explicit-open 及 marketplace_messages 接收主题按回执启用；官方订阅与自然事件未核实，真实提示/点开验收 NOT RUN，旧正文同步不回退 | [#101](https://github.com/Fan6512/una-seller/pull/101) · [#221](https://github.com/Fan6512/una-seller/pull/221) · [#231](https://github.com/Fan6512/una-seller/pull/231) · [#306](https://github.com/Fan6512/una-seller/pull/306) · [精确 CI](https://github.com/Fan6512/una-seller/actions/runs/51081981796) · [main CI](https://github.com/Fan6512/una-seller/actions/runs/51085043735) |
| WH-05 | 投诉纠纷与商品状态通知只读后端 | 已合并待验收 | claims 主题已纳入现行配置；仍需真实索赔样本和字段/期限核对，不执行官方纠纷动作 | [#139](https://github.com/Fan6512/una-seller/pull/139) · [#151](https://github.com/Fan6512/una-seller/pull/151) |
| WH-06 | Webhook ACK、去重、漏单与故障恢复 | 已部署待业务验收 | 保留 other 主题不可见、索赔自然样本不足及 missed-feed replay 关闭边界 | [#117](https://github.com/Fan6512/una-seller/pull/117) · [#153](https://github.com/Fan6512/una-seller/pull/153) · [#157](https://github.com/Fan6512/una-seller/pull/157) |
| CS-01 | 售前问答客户端 | 已合并待验收 | #241 人工确认、持久防重、只读核验已合并且后端在 Beta.3/4；真实样本、发送开关和客户端使用独立验收；不因签名或消息提示启用自动开放发送 | [#241](https://github.com/Fan6512/una-seller/pull/241) |
| CS-02 | 售后消息客户端 | 已部署待业务验收 | #352 新增工作台与显式翻译仅合并待验。#242 单页回复和 #263/#264、#266 浏览器验收门禁已合并。#306 显式打开策略中订单消息回复及 legacy 自动正文同步被关闭；Beta.4 新会话打开/未读提示后端已部署，0050 applied。每次用户主动确认可能标已读，已证实未派发才可安全重试，未知不重发；真实未读提示/会话正文、官方订阅和原生实际使用 NOT RUN。#308 店铺暂停/只读未派发原因改进随 Beta.5 部署，真实使用待验。不要将消息开关等同发送启用；[#338](https://github.com/Fan6512/una-seller/pull/338) 初次/最后本地许可失败已证零派发时中性退回核实次数、真实失败仍计数，已合并未部署 | [#242](https://github.com/Fan6512/una-seller/pull/242) · [#263](https://github.com/Fan6512/una-seller/pull/263) · [#264](https://github.com/Fan6512/una-seller/pull/264) · [#266](https://github.com/Fan6512/una-seller/pull/266) · [#306](https://github.com/Fan6512/una-seller/pull/306) · [#306 main CI](https://github.com/Fan6512/una-seller/actions/runs/51085043735) · [#308](https://github.com/Fan6512/una-seller/pull/308) |
| CS-03 | 投诉纠纷管理客户端 | 已合并待验收 | #240/#243 索赔对话及按阶段回复代码随 Beta.3/4 后端部署，读取/发送默认关闭。仅指定明确拒绝可重新确认一次，未知不重发。0045 applied；真实角色、回执及读取是否改变已读状态仍独立验收；[#330](https://github.com/Fan6512/una-seller/pull/330) 官方枚举中文化、默认隐藏子账号 ID，已合并未部署；不改变索赔权限；[#338](https://github.com/Fan6512/una-seller/pull/338) 回复恢复仅question/message，索赔不因此新增核实读取或重发 | [#240](https://github.com/Fan6512/una-seller/pull/240) · [#243](https://github.com/Fan6512/una-seller/pull/243) · [主线 CI](https://github.com/Fan6512/una-seller/actions/runs/49104190361) |
| CS-05 | 索赔调解、部分/全额退款与退款核验 | 已合并待验收 | #345 索赔详情和 #352 售后整合已合并，真实动作另批。#268 隔离 Go/PG17 专项 29/29（meli 24/httpapi 4/migration 1，零跳过）、Chromium、TS/Vite、Race 与迁移重启通过；0046 applied 且代码随 Beta.3/4 后端部署，操作开关默认关闭。平台 POST 必须回查索赔、允许 offer、expected-resolutions、actions-history；部分退款买家接受前不标完成，UNKNOWN 只允许核验不重复写。#308 既有回执安全核验与新写入分离、整店暂停保留回执已随 Beta.5 部署。真实平台退款/调解、受限原生操作仍未验 | [#268](https://github.com/Fan6512/una-seller/pull/268) · [精确 CI](https://github.com/Fan6512/una-seller/actions/runs/49498717990) · [main CI](https://github.com/Fan6512/una-seller/actions/runs/49503647812) · [CS-05 设计契约](../architecture/CS-05-CLAIM-ACTIONS-AND-REFUND-RECONCILIATION.md) · [#308](https://github.com/Fan6512/una-seller/pull/308) · [#352](https://github.com/Fan6512/una-seller/pull/352) |
| CS-04 | AI 客服辅助、翻译与回复候选 | 候选 | 仅人工采纳；自动回复不纳入当前范围 | — |
| MOD-01 | 模块 ID、数据归属、内部接口和内置模块边界 | 已完成（限定范围） | 模块 V2 规范与数据归属审计已合并；仅规范/审计完成，ARCH-OPT-02A/03A、迁包、运行时与生产验收未做 | [#224](https://github.com/Fan6512/una-seller/pull/224) · [#226](https://github.com/Fan6512/una-seller/pull/226) |
| MOD-02 | 内置应用目录/模块启用管理 | 候选 | MOD-01 稳定后再设计；不预设收费、订阅、支付或第三方动态插件 | — |

## 5. 生产、存储与发布门禁

| 范围 | 当前边界 | 放行条件 |
|---|---|---|
| 后端生产 | 已部署 Beta.4 revision `4cf8ab035`，0038–0050 applied（受控升级回执）；Beta.5 已部署 revision `0eee6ab6`、0051–0052 applied；最新核对 main `90f553322`，#316–#387 后续主线增量未获生产部署回执、0053–0072 缺生产迁移回执；旧 Beta.6 冻结候选 `aa8cb4af` 未发布，不是当前发布承诺。#279 Linux/PG17 演练工作流已合并（[精确演练](https://github.com/Fan6512/una-seller/actions/runs/50985610197)、[main CI](https://github.com/Fan6512/una-seller/actions/runs/50991103232) PASS）；Beta.4 同源专项 [CI 51104608131](https://github.com/Fan6512/una-seller/actions/runs/51104608131) 通过 | 统一新候选、实际迁移增量演练、制品来源/哈希、备份回滚与独立批准；不以旧生产预检/旧制品替代新候选，不直接用旧二进制覆盖新数据 |
| Schema / 四开关 | 0038–0049 Beta.3 applied，0050 Beta.4 applied，0051 #308 与 0052 #302 Beta.5 applied；0053 #318、0054 #319、0055/0056 #327、0057 #331 及 0058–0072 见 §1.1；不将迁移等同功能启用 | 先核对 0053–0072 实际差异，获批后仅迁移缺项 并升级后端/客户端，实际核对四开关、owner 隔离、未派发与 UNKNOWN、在途/历史保留及独立导入草稿去重 |
| 商品复制 | #265/#283/#305 代码与契约已纳入 Beta.4，ZYC 白名单试点受控开放，不扩范围；真实业务 NOT RUN | 先验真实单件复制到产品库，不自动刊登；实际批量、图片、正式扩面各自批准；不放宽 100 行/Family ≤90s、单件等待增量 ≤210ms 隔离硬门槛 |
| 图片 Worker | `UNA_SELLER_COPY_IMAGE_WORKER_ENABLED` 默认关闭，正式图片 Worker 及真实图片任务未验 | 必要图片 ready 闭环、存储 profile 一致性、限流/容量保护和单独授权 |
| 对象存储 | 图片管理已选腾讯云 COS 北京桶，单图实测通过 | 追加云端验收、历史图片迁移和生产启用分别授权。保留旧资产读取、桶策略与真实客户端验收门槛 |
| Webhook / 售后 | orders/shipments/claims 原有自然链路保留；Beta.4 本地 `marketplace_messages` 接收主题与显式打开方案按回执配置，官方订阅未核实、未读提示/真实会话 NOT RUN；其他新主题及阶段4调度未授权启用。历史读取改变未读事故保留 | 新主题分别确认官方订阅、处理器、权限、幂等和回滚；后台仅索引提示，用户明确确认才读正文；回复、索赔、资金动作与真实写入另批 |
| 官方写入 | 图片上传、商品创建/更新、客服回复、纠纷动作、订阅修改和付费 Provider 调用均未获本文件授权 | 每项操作独立批准，完成读回/防重/未知结果处理，不借 CI 或部署绕过 |
| 桌面发布 | Beta.3/4/5 正式签名构建 PASS，固定 tag / 制品保持不变；Beta.4 签名 [run](https://github.com/Fan6512/una-seller/actions/runs/51116923079) SUCCESS，Release draft，未正式发布、未 OTA。#223 旧包实机确认不替代新版本；新版本原生安装/使用 NOT RUN，负责人将发布前同源 Windows GUI 与旧客户端兼容改为自行升级后业务验收 | 前后端版本与 hash 对齐，按实际使用记录缺口、独立验证财务/资产与敏感动作，正式发布和 OTA 单独批准；macOS 另验 |
| 发布自动化 | [#156](https://github.com/Fan6512/una-seller/pull/156) 已关闭未合并，旧脚本不符合现行版本与 Draft 签名发布合同；未授权自动创建未来版本或 tag | 后续确需时重新立项，先 dry-run、安全检查、CI 与独立复审，真实 tag/正式发布另批 |

## 6. 维护入口与历史

- **当前功能状态、执行顺序、生产边界：** 只维护本文件。
- **业务阶段路线：** [DELIVERY.md](../architecture/DELIVERY.md)，只描述 M0–M4 交付目标，不复制各功能 ID 的状态。
- **桌面视觉与交互合同：** [UNA-DESIGN-SYSTEM-V1.0.md](UNA-DESIGN-SYSTEM-V1.0.md)，只描述设计规范与 DS 包边界；当前进度引用本文件。
- **历史审查过程：** [12-23 更新前固定快照](https://github.com/Fan6512/una-seller/blob/53fdb87f174fbe468bb76b12f3017ccf295d5d4e/docs/product/FEATURE-STATUS.md)、[2026-12-08 重构前快照](FEATURE-STATUS-ARCHIVE-20261208.md)及更早归档。历史记录不作为现行状态来源。
- **专项证据：** 生产部署报告、独立审查报告、PR/CI run 和真实业务验收回执；本台账只摘录当前结论与下一门禁。

维护本文件时，先核对 main SHA 和对应 CI，再核对开放 PR、生产部署回执与用户实测；更新后检查第 4 节每个 ID 只出现一次、分组与总数相符、链接有效、无旧状态残留。
