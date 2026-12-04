# 商品工作台 V2.2 · 阶段1A/1B 商品定价实施记录

> 日期：2026-12-03（北京时间）
> 范围：阶段 1「工作台及定价」的第一批可独立验收交付
> 状态：阶段1A保留；阶段1B已实现并提交，Linux/PG17结果见PR最新HEAD检查及PR描述，等待独立复审；PR #160保持Draft。阶段1A历史验证与阶段1B检查点分别见下文。
> 基线：main `0b3a60d1aff8a182944a48f5626795108bf152e2`

## 本批交付

- 新增 `app.user_product_pricing_settings`，每个 Supabase 用户独立一行。
- 全局打包费 CNY、自动/手动汇率、无限数量阶梯利润率档位、revision CAS 保存。
- 档位校验：第一档从 0 开始；下限包含、上限不包含；相邻边界连续相等；最后一档无上限；利润率小于 100%。
- 汇率自动模式只读取既有 `daily_usd_cny_rates` 当天记录和 `locked_rate`；不新增采集器、Worker 或后台任务。
- 新增「设置 → 商品定价」UI；无固定档位数量上限，手动汇率和自动汇率状态均可查看。
- ListingFieldsEditor 初步改为「基础与类目属性 / 图片管理 / SKU 变体」三个 Tab，采集箱和产品箱共用；产品箱图片墙加载后默认不自动选中第一件商品。
- 采集箱与产品箱已接入独立分栏比例；拖动后吸附到 30:70、50:50、70:30，并分别保存在本地；分隔条支持键盘方向键/Home/End。
- 包装重量/尺寸在编辑器中作为唯一输入源；CBT 官方属性表隐藏 PACKAGE_* 重复输入，隐藏属性仍计入已管理必填；刊登准备阶段按当前类目官方数值类型与单位转换，拒绝非公制、缺失规则、只读或 SKU 依赖属性。UI 额外识别并提示无法由统一包装字段映射的 CHILD_PK / CHILD_DEPENDENT、非数值、只读、固定、多值及条件必填规则；不把这些规则错误标记为已覆盖。
- 工作台未保存修改已接入统一三选一对话框（保存并继续 / 放弃修改 / 取消）；Tauri 原生窗口关闭事件也会拦截未保存修改。保存或明确放弃后，先同步清理关闭保护 ref，再执行导航/关闭，避免 Tauri 再次读到旧 dirty 状态并重复弹窗。
- API 使用已验证的 Supabase Bearer 身份作为 owner；不接受客户端 owner ID；DB 表启用 RLS 并撤销浏览器角色权限。

## 阶段1A当时暂不接入自动计算的原因（已由负责人确认解除）

V2.2 第 11.5.2 节明确要求阶段 0 核实打包费计费单位及 FIN-02A 成本分摊口径。现有 FIN-02B 的订单级 `packing_cost_cny` 不能证明商品定价中的账户级打包费是按件还是按包裹/订单收取。

在该单位未确认前：
- 本批只保存打包费金额，不将其乘入商品或 SKU 成本。
- 不向工作稿写入自动 `target_net_proceeds_usd`。
- 不修改产品箱/已刊登商品。
- 不改变 FIN-02A/02B 的任何计算或数据。

## 阶段1A结束时的后续待办（阶段1B进展见末节）

1. 确认打包费计费单位后，实现 Go 端统一十进制定价计算；采购成本匹配利润率档位，打包费只进入成本一次，汇率 CNY/USD。
2. 金额精度核实已完成：现有工作稿 `ListingFields` 的 `moneyPattern` 最多 4 位小数（[`collections/types.go:105`](../../backend/internal/collections/types.go#L105)），官方刊登请求构造器接受最多 6 位（[`publication/prepare.go:108`](../../backend/internal/publication/prepare.go#L108)）。本地目标净回款持久化遵循现有 4 位精度；计算内部保持精确十进制/有理数，只在最终 USD 结果处一次性按 4 位小数舍入，不在采购价、利润率或汇率中间步骤舍入。
3. 工作稿读取时刷新自动模式；手动商品值保持；SKU 独立采购成本优先，缺省继承商品基础目标净回款；SKU 手动覆盖独立。
4. 转入 OwnProduct 时冻结目标净回款、模式、基础/SKU 成本、档位、打包费及计费依据、汇率来源/观察日和计算时间；产品箱后续不跟随全局设置变化。
5. 将商品基础采购价与目标净回款显示在包装字段上方；支持直接手动改值和恢复自动计算。
6. 将 SKU 采购成本、目标净回款、自动/手动及恢复自动计算接入 SKU 表格。
7. 三选一保存保护和 Tauri `onCloseRequested` 已接入；采集箱/产品箱独立分栏记忆已接入。三 Tab 和产品箱默认不选中已在本批初步接入，仍需 UI 实测。
8. 包装字段唯一入口到 CBT 官方 Package 属性映射已接入；保留现有 100 SKU 上限和稳定 variant_id。仍需用真实 CBT 类目只读读取核实具体类别的层级、单位与只读标签，未通过前不做真实刊登。

## 验收与部署边界

- 最新 PR CI：run `47146028866` SUCCESS，HEAD `1b41c4a4ae40078923c18b0159fd3878a6cfa775`。Go Backend 的 gofmt、go vet、全量 go test、go build 及 PG17 停库/重启持久化验证 PASS；Desktop Frontend TypeScript/Vite PASS，`editorUx.test.mjs` 16/16，`categoryAttributes.test.mjs` 浏览器 fixture 1/1。Windows workflow run `47146028588` 的 previous-validation 与 scope 检查 PASS，但实际 Windows 编译按路径门禁跳过，不计作本轮新构建；Browser Extension 未涉及并跳过。

- Go 单元、PG17 集成、React TypeScript/Vite 由 PR CI 验证；UI fixture 覆盖隐藏 PACKAGE_WEIGHT 的单一输入源/必填展示、SKU 依赖 PACKAGE_WEIGHT 的显式警告，以及工作台三选一 dirty guard 的同步状态清理。
- 本批迁移只随代码合并，不代表已在生产执行。
- 不运行生产 `api migrate`，不部署生产 API，不进行图片上传或真实刊登。

## 阶段1B执行计划与检查点（2026-12-04）

需求权威：PR #160 评论7396441449；用户批准基线 eaed1554 + main 67ea27bf。
独立工作区 E:/程序项目/UNA-SELLES-pr160；原工作区和未跟踪内容保留。
main 正常合并；仅 FEATURE-STATUS 文本冲突，保留 FIN-159 和阶段1A记录。

代码变更必要：现有字段只有手填值，不能表达模式或冻结依据。复用 collections 的 ListingFields、SKU、工作稿/产品箱 CAS、Promote 事务；账户设置读取归 collections 单一所有者，HTTP 继续复用。
兼容边界：历史非空目标视为手动；缺失成本不造值；旧客户端遗漏新字段保留服务器模式/依据；产品箱普通编辑保留快照，显式恢复自动才重算。无新表、新依赖、Worker、Collector，无订单财务写入。

执行任务：
1. Go 精确计算、账户配置统一读取、模式及计算依据类型。
2. 工作稿读取自动值、保存 CAS、转库事务冻结、产品箱保留或显式恢复自动。
3. 商品/SKU手动输入和恢复自动交互，显示状态与依据。
4. 单元与PG17回归：包裹、档位、舍入、继承、模式、快照、并发、财务隔离。
5. Go全量/PG17、TS/Vite和UI fixtures，正常提交推送，更新PR并保持Draft。

TDD Route：off；post-change regression，金融路径必须有针对性测试。
停止条件：远端固定基线变化、额外代码冲突、持久化无法安全兼容。
当前检查点：代码和定向回归完成。独立PG17.12（55660）上新增定价/CAS/并发转库/失败回滚/FIN订单、采购和锁定汇率不变测试连续三轮通过。TS/Vite和全部52项前端测试通过（浏览器fixtures顺序执行，避免默认5173端口冲突）。迁移0031与阶段1A代码保留；无新增迁移或依赖。

实现合同：
- 账户设置/API字段仍为package_fee_cny；计算依据明确packing_fee_per_package_cny、per_package和package_count=1。商品与其每个SKU各自独立报价，每份报价只加一次本商品包裹费，不按SKU或件数推断包裹数。当前没有真正的组合报价上下文：商品与SKU路径固定package_count=1，不会把两个商品的采购成本合计成一份报价（`quoteTarget` 虽接受合计成本与显式包裹数，但无调用方传入合计值或count>1）。直接测试固定该行为：A=20+2=22、B=30+2=32，两个SKU同单仍分别报价22与32。
- 采购成本匹配[下限,上限)，（采购+包裹费）×（1+百分比/100）÷CNY每USD；big.Rat中间不舍入，最终USD半入到4位；缺输入返回null和原因。JSONB显式null覆盖旧自动目标，避免旧值被合并恢复。
- 客户端定价依据不受信任，由Go重建；历史非空或显式清空目标保留为手动。SKU依variant_id匹配，无法唯一识别的旧规格快照拒绝保存并要求升级，不按行号猜测。
- 采集箱GET只计算视图，不修改revision；保存和转库用最新设置，转换后的工作稿不刷新。产品箱普通编辑保留已有依据和目标；restore_auto是一次性命令，保存后清除。自动/手动模式分别属于商品和每个SKU，不继承商品手动目标。
- 汇率设置与当天锁定值由同一SQL读取，Promote在原事务内冻结。手动汇率观察日记录账户设置更新时间的北京时间日期；自动汇率保留源观察日。无订单财务写入。

验证限制：本机Go-race因未启用CGO不能运行；已实际运行并发goroutine测试。Windows全量Go运行在未改动的cbtcategory目录fsync遇到Access is denied，交由既有Linux CI完成全量验证，不修改类目发布模块。Windows安装包仅按既有门禁决定。

### 提交与交付证据入口

- 正常合并main：fea4de4e；阶段1B实现：df26afe4；旧SKU身份升级保留冻结依据修复及回归：9a58c463。2026-12-04 复审合并 main `814a7530`（`53076230`，仅 FEATURE-STATUS 冲突）。
- 旧SKU增加服务器稳定ID时，按已有唯一规格投影保留冻结依据；重复旧规格无法唯一识别时仍拒绝猜测，沿用升级提示。
- 全量Linux Go/PG17及Windows路径门禁以[PR #160最新HEAD检查](https://github.com/Fan6512/una-seller/pull/160/checks)为最终入口；PR描述回填具体run与结论，不以阶段1A旧HEAD检查代替阶段1B。
- GitHub首次未生成检查任务；保留Draft，关闭后重新打开触发既有reopened规则。未改工作流、构建门禁或发布配置。同HEAD重复触发时按最新有效run验收，取消的旧run不算通过。
- 2026-12-04 独立复审：新增 A=20+2=22、B=30+2=32 直接测试（`514f2e4e`），修正组合报价表述（`6c88c1bf`）并 gofmt（`77ea0c1e`）；CI run `47246499235` 的 Go Backend（gofmt/vet/全量测试/build/PG17）SUCCESS，Desktop Frontend 首次 headless Chrome fixture 在 30s 窗口内未产出期望 DOM、同 HEAD 重跑通过。
- 后续提交仅更新交付台账与测试/文档，业务代码仍为9a58c463。原工作区保持main及10项未跟踪内容；独立工作区提交后无未提交变更。
