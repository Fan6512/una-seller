# 商品工作台 V2.2 · 阶段 1A 商品定价设置实施记录

> 日期：2026-12-03（北京时间）
> 范围：阶段 1「工作台及定价」的第一批可独立验收交付
> 状态：阶段 1A 当前代码通过 PR CI（PR #160 仍为 Draft，HEAD `1b41c4a4`）；自动计算与转库快照未启用。最后复核：2026-12-04 00:06（北京时间）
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

## 明确暂不接入自动计算的原因

V2.2 第 11.5.2 节明确要求阶段 0 核实打包费计费单位及 FIN-02A 成本分摊口径。现有 FIN-02B 的订单级 `packing_cost_cny` 不能证明商品定价中的账户级打包费是按件还是按包裹/订单收取。

在该单位未确认前：
- 本批只保存打包费金额，不将其乘入商品或 SKU 成本。
- 不向工作稿写入自动 `target_net_proceeds_usd`。
- 不修改产品箱/已刊登商品。
- 不改变 FIN-02A/02B 的任何计算或数据。

## 后续阶段 1 待办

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
