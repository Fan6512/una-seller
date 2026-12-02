# CBT Pack / Shipment 费用归属诊断

日期：2026-12-02（北京时间）。**状态：只读盘点和独立诊断工具已交付；完整官方费用归属证据链 BLOCKED，不能据此新增订单净额或提高利润覆盖率。**

## 代码基线与边界

- 最新 origin/main 在任务启动时为 `e18bc65dcb9c66331f9cfa45d94a89c9bd2719ec`。
- 独立分支：`codex/fin02a-pack-shipment-diagnostic-20261202`；worktree：`C:/tmp/una-pack-group-20261202`。
- 不复用 FIN 联合验收分支；未修改任务 A、main 台账、现有单订单 probe、自动采集器、人工确认、汇率、成本、UI 或迁移。未合并、部署或发布。
- 诊断 CLI 以临时可执行工具运行，不替换生产服务，不启动后台循环。生产数据库使用 REPEATABLE READ / READ ONLY 事务；只调用官方 GET。
- 只在既有服务内部使用当前授权；不导出用户 Token，不触发 OAuth 刷新。过期授权直接拒绝。未扫描凭据目录。
- 所有业务标识使用 SHA-256 前 12 位摘要；摘要只供本报告关联，不能用作授权凭据。没有买家信息、原始账单响应或凭据。

## 2026-12-02 复审修订（代码，原现场证据不变）

- CCSI 无有效货件关联时保持 unknown_scope，不因唯一销售引用升级为 order_scoped。
- 诊断请求前后以独立当前连接快照复核授权、刷新锁、有效期及映射；结束分类前比较当前订单组及关联货件证据摘要。观察到变化时停止，不刷新 OAuth，不写业务数据。请求与授权变更之间仍存在并发窗口，不宣称跨外部 HTTP 的原子授权。
- 只复用订单/Pack/Shipment/作用域及当前证据指纹、计算摘要均匹配的估算原始白名单 Billing 输入；不采用估算净额或其成员结论。
- 429 和请求协调繁忙均立即停止后续请求并返回非零退出；授权快照的数据库故障单独标记 snapshot_unavailable，不伪装成授权变更。detail_id 去重仅限单次 Pack 报告，跨 Pack 报告不可直接累计货件或共享费用。重复 detail 的 sales_info 顺序先规范化再比较。
- 人工确认与 Billing 估算是独立来源：经核实的 Seller Center 订单级总净额可按现有确认合同另行验收，不因成员 API 401 自动否定；Pack 合计或算术候选不得替代。此轮未修改 FIN-02A/B 确认合同、未执行新的生产查询或写入，新增测试结果以新 HEAD CI 为准。取消组拒绝字段及官方权限原因仍未核实。
- `InventoryBillingGroups` 是显式的全数据库只读盘点，输出按 owner/store 摘要分组；owner 级跨 store 关联统计属于全库工作量，后续订单规模增长时应优化聚合查询，不能将其结果理解为单店范围。

- 本轮收尾：直接 Billing 快照须有非零 CheckedAt 且不早于订单 last_updated；否则依次尝试当前证据匹配的 attempt/estimate，再批量读取缺失订单。跨 Pack Shipment 不扩大 Billing 读取范围，保留 operation 唯一性未知及订单级费用待核。最终授权快照错误与请求阶段使用同一错误分类；普通 BONUS 等调整单独提示复核，不冒充退款。原生产证据未重新采集。

## 生产只读群组盘点

13:08 北京时间读取专属生产库；13:14–13:15 完成代表组官方诊断；随后只读复核确认记录。连接主机名及内网地址与专属环境一致，数据库项目身份核对通过。

| 指标 | 本地缓存结果 |
| --- | ---: |
| 订单 | 129 |
| paid / cancelled / 部分退款或退款 | 119 / 8 / 2 |
| Pack / Shipment 分组 | 126 / 126 |
| 多订单 Pack / 多订单 Shipment | 2 / 2 |
| 含 paid 的共享 Pack / Shipment | 1 / 1（同两笔订单，不是两个独立 paid 共享组） |
| 含取消的共享 Pack / Shipment | 1 / 1（同三笔订单） |
| 含退款的共享组 | 0 |
| 同 owner 缓存中跨 Pack 的 Shipment | 0 |
| 同 owner 缓存中跨 Seller 的共享组 | 0 |
| 缺 Pack / Shipment 标识的订单 | 0 / 0 |
| Billing 快照 / 已保存估算证据 | 4 / 90 |
| 已保存 attempt.preview | 0 |
| 人工预计净额确认记录 | 0 |

快照数、估算数是证据存在数量，不等于当前有效利润数。库存缓存不证明官方不存在其他订单、Pack 或 Seller。两个共享组没有已保存 Billing 快照，也没有估算；已付款组因此合批读取两笔 Billing，历史对照组复用已有快照。未补写任何快照。

## 官方关系与代表组

选择全部两个本地共享组，另加用户指定历史样本作对照。其余本地单订单组未逐一调用官方接口，避免为盘点全量重读账单。

| 项目 | paid 共享组 | cancelled 共享组 | 指定历史对照 |
| --- | --- | --- | --- |
| owner / store 摘要 | 5cc84cffb488 / 7be5ddceb65c | 1e61c0665639 / 946533fbf9a9 | 5cc84cffb488 / 7be5ddceb65c |
| site / logistic | MLB / remote | MLM / remote | MLB / remote |
| seller 摘要 | 44785601e7c1 | a971cb046d33 | 44785601e7c1 |
| Pack 摘要 | 5fd7cbe670b1 | eca2da8caac8 | 4a777b964844 |
| Shipment 摘要 | 7f95d33401ca | 0cc86ad6795b | 81a68534dc45 |
| Pack 本地 / 官方订单数 | 2 / 2 | 3 / 3 | 1 / 1 |
| 官方 Pack HTTP / 集合精确匹配 | 200 / 是 | 200 / 是 | 200 / 是 |
| 官方 Pack status | released | cancelled | released |
| status_detail 存在 / family_pack_id 存在 | 否 / 否 | 是 / 否 | 否 / 否 |
| Pack 本地是否拆为多个 Shipment | 否 | 否 | 否 |
| 逐单 shipments HTTP | 401 × 2 | 404 × 3 | 401 × 1 |
| forward / return 完整性 | UNKNOWN | UNKNOWN | UNKNOWN |
| Shipment 完整成员 HTTP | 401 | 401 | 401 |
| Shipment 本地订单数 | 2 | 3 | 1 |
| Shipment 官方订单数 | UNKNOWN | UNKNOWN | UNKNOWN |
| Shipment 本地 Pack 数 / 同 Seller 订单数 | 1 / 2 | 1 / 3 | 1 / 1 |
| Shipment 官方 Pack 数 / 同 Seller 订单数 | UNKNOWN / UNKNOWN | UNKNOWN / UNKNOWN | UNKNOWN / UNKNOWN |
| Shipment 本地与官方完整成员一致 | 未证实 | 未证实 | 未证实 |
| costs HTTP / currency | 200 / USD | 200 / USD | 200 / USD |
| senders 中本 Seller 的 cost | 57.95 | 6.48 | 3.38 |
| receiver.cost_details 观察 | 未见明细；不证明完整无买家费用 | 未见明细；不证明完整无买家费用 | 该 Seller amount 7.72 |
| 订单级费用数量 | 0 个已证实 | UNKNOWN | 0 个已证实 |
| Pack 级费用数量 | 0 个已证实 | UNKNOWN | 0 个已证实 |
| Shipment 级 Billing 费用数量 | 0（另有 1 笔 shared_multi_order） | UNKNOWN | 1 |
| shared_multi_order 数量 | 1 | UNKNOWN | 0 |
| unknown_scope 数量 | 6 | UNKNOWN | 0 |
| 共享卖家运费金额 | USD 57.95，货件层只保留一次 | USD 6.48，仅当前 costs 观察，不证明实际扣款 | 不认定共享；货件 Seller cost USD 3.38 |
| 退款 / 冲正 / 税费 | 已解析 Billing 未见；完整性未知 | cancelled；Billing 被严格解析器拒绝，财政明细未知 | 已缓存 Billing 未见；完整性未知 |
| 单笔独立净额能否由本次证据确定 | 否 | 否，且当前非 paid | 否 |
| 阻塞 | 单订单关系和完整货件成员 401；共享 CCSI 无分摊 | 单订单关系 404、完整货件成员 401；Billing 响应不满足现有合同 | 单订单关系和完整货件成员 401；不能用本地单订单替代官方证据 |

指定历史样本与用户给定 Order 的本地关联匹配；官方完整 Pack 数组只有一单。**它不是多订单 Pack，不能拿来替代共享组核验。**“released”是 Pack 接口状态，不冒充订单已结算或资金实际到账。

401 的原因按接口状态记录为认证失败；没有据此断言 Token 已失效、权限永久缺失或订单不存在。相同授权的 Pack 与 costs 成功，不证明受阻成员接口可用。204、403、404、429 的处理均由合成测试验证，不冒充真实观察。

## Billing 费用证据

paid 共享组两单合批读取，归并后为 7 笔唯一 detail。没有逐单请求 Billing，没有并发重复请求；已正常取得的两单 Billing 未再次读取。

| detail 摘要 | type / subtype | currency | amount | debited_from_operation | reversal | 诊断归属 |
| --- | --- | --- | ---: | --- | --- | --- |
| e529f9a0a2c0 | CHARGE / CCSI | USD | 57.95 | YES | 未见 | shared_multi_order（关联两单） |
| aed9b7fc6d12 | CHARGE / CVMPI | USD | 0.51 | YES | 未见 | unknown_scope |
| 268f5733ed81 | CHARGE / CVMPCB | USD | 1.65 | NO | 未见 | unknown_scope |
| e0fd2afd79cd | CHARGE / CVMLCB | USD | 2.48 | NO | 未见 | unknown_scope |
| 696cd486ad47 | CHARGE / CVMPI | USD | 1.38 | YES | 未见 | unknown_scope |
| 1dae75999ab9 | CHARGE / CVMPCB | USD | 4.56 | NO | 未见 | unknown_scope |
| b372933d291a | CHARGE / CVMLCB | USD | 6.81 | NO | 未见 | unknown_scope |

六笔佣金类费用仍按保守门禁列为 unknown_scope：本次未完成逐单 forward 及完整货件成员交叉证明，不将名称或金额当作可自动入账的订单分摊。NO 不代表免费；YES 也不能证明净额已经完整。

历史对照快照包含一个 Shipment 级 CCSI：detail 摘要 ea4349c7bee5，USD 11.10，YES。当前 costs 的 seller cost 为 3.38，receiver 该 Seller 明细为 7.72。三者是不同层面的财务观察，**不能把 CCSI 11.10 和 seller cost 3.38 再同时扣除**。本次不重新计算或确认该单 7.90 净额。

取消组已尝试按三单合批读取 Billing，但返回内容被既有 `parseBillingPreview` 拒绝，不能确定费用数量、退款、冲正或税费。未保存原始响应，也未为兼容该异常放宽解析器。无有效处理结果，不将其登记为“无费用”。调试期间取消组出现过重复只读尝试，均未得到可接受的 Billing 结果；已成功处理的 paid 两单没有重读 Billing。独立审核可在另行受控取证时进一步定位被拒字段；工具没有自动重试逻辑。

## 独立工具合同

新增 `ProbeBillingPackGroup`，保留原 `ProbeBillingByPack` 单订单限制及全部调用行为。新命令：

```text
UNA_SELLER_BILLING_PACK_GROUP_PROBE_ENABLED=1 api billing-pack-group-probe inventory
UNA_SELLER_BILLING_PACK_GROUP_PROBE_ENABLED=1 api billing-pack-group-probe OWNER_UUID STORE_UUID SITE LOGISTIC PACK_ID
```

以上为配置已存在于受控服务环境时的命令形态，不要求把凭据写进命令行。inventory 不调用 OAuth 或官方 API。命令不会启动 HTTP 服务、自动采集、迁移或 Worker。

- 按 owner/store/site/logistic/唯一授权 child 读取 Pack；重复 ID、空组、超过 60 单或模糊授权范围均在官方请求之前拒绝。
- Pack 核对 ID、完整 orders 集合、shipment.id、family_pack_id、status、status_detail；缺失、额外、重复或不一致均不能确认成员。
- `/orders/{id}/shipments` 按数组处理，显式识别 forward，return 和 return_to_buyer 分开计数；不会用逐单查询替代完整成员查询。
- `/shipments/{id}/orders` 核对全部 order / pack / seller / requested_quantity；本地对照读取同一店铺站点物流下该货件的全部缓存，不仅当前 Pack。出现额外 Seller 或未知成员也不能判为完整匹配。官方跨账号成员不会被合并入本账号订单费用计算。
- 两类关系请求使用 `X-New-Domain: true`；costs 使用 `x-format-new: true`。每个唯一货件每次诊断只读一次成员和 costs。
- 401、403、404、204 保留明确未知/阻塞状态；只有 200 且完整合法成员集合匹配才确认。响应中的 `observed_*` 是观察数量，非 200 时的 0 不表示真实成员为 0。
- 429 立即终止本次诊断的后续请求；遵守现有请求门禁、间隔和 Retry-After。工具复用 collector 的 advisory lock，避免与正在执行的 Billing pass 或另一诊断并发重读，但不修改采集器代码或状态。
- 优先复用身份匹配且 CheckedAt 不早于订单 last_updated 的 Billing 快照；attempt.preview 仅在绑定证据匹配时复用，estimate 仅复用指纹和摘要有效的原始 Billing 输入。其余缺失订单只发一个 <=60 的批次，不重复读取同一批已处理订单。
- 所有 detail 全组去重；相同内容仅保留一笔，内容冲突拒绝核算。operation 映射冲突也不能当作订单级费用。输出 detail、Pack、Shipment、订单及 operation 摘要，保留 type、subtype、currency、amount、YES/NO 和冲正标记。
- `order_scoped` 需要唯一订单、唯一 operation、相符引用、已核对成员及 `debited_from_operation=YES`；跨 Pack Shipment 的 operation 证据不完整时保持 unknown_scope，不额外读取其他 Pack 的 Billing。`pack_scoped`、`shipment_scoped`、`shared_multi_order`、`unknown_scope` 均不分摊。CCSI 即使只有一个 sales 引用，也不升级为订单级费用；不会复制到每单。
- 本工具只诊断归属，`net_computable` 保守为 false。即便费用可以标记 order_scoped，也不自动证明完整净额、预计净额确认或实际结算。没有新增计算算法，没有生产写接口。

## 定向测试与验证

使用专属 PostgreSQL 17.12，监听本机 55574，仅合成 fixture。未在生产创建测试订单。

覆盖单订单、多订单同 Pack/Shipment、多 Pack 同 Shipment、佣金与 CCSI 区别、完整成员 401/403/204/404/429/500、逐单关系 401 后继续独立完整成员核对、return 与 forward 分离、detail 去重及冲突拒绝、部分缓存只取缺失批次、外部 owner 拒绝、超过 60 单请求前拒绝、过期授权不刷新、连接及财务缓存不写入、脱敏输出；复审新增请求繁忙立即停止、共享协调器只读保护、组外引用、非借记费用、SalesRefs 顺序归一、授权/订单组变化、估算摘要失效、过期快照重新读取、跨 Pack operation 拒绝升级、Pack 500 错误分类、BONUS 与 REFUND 区分。新增用例结果以最终 HEAD CI 为准。

```text
go test ./internal/meli ./cmd/api -run '^(TestPackGroup|TestBillingProbe|TestRedactBillingProbe|TestBillingExpectedNetCandidate|TestBillingEstimatedNet|TestBillingEstimate|TestBillingCollector)' -count=1
go vet ./internal/meli ./cmd/api
git diff --check
```

原基线定向测试记录为 12 个顶层测试；PackGroupProbeReadOnly 原有 11 个集成子场景；上一轮增至 13 个，本轮增至 17 个（新增 stale_cache、pack_500、bonus、refund）。本次复审补充请求繁忙立即停止、共享协调器只读保护、规范化重复 detail、组外引用、非借记费用及完整成员到订单级分类断言。上述新增用例以新 HEAD CI 结果为准，不沿用旧 HEAD 的 PASS 结论。原基线 meli 包退出码 0，cmd/api 编译、go vet、go build ./cmd/api、git diff --check 均通过；未运行全仓测试或客户端测试，未做真实退款/冲正链验收。

## 八项结论

1. **真实多订单 Pack：已确认 2 个**，官方完整 Pack 数组分别为 2 单、3 单；其中只有 1 个组含 paid 两单。
2. **跨多个 Pack 的 Shipment：本地缓存 0 个，官方完整数量 UNKNOWN**。不能把 0 个本地发现写成平台全量不存在。
3. **官方 Shipment 完整成员接口当前不能正常读取**：三个代表货件均 401，完整证据链 BLOCKED。
4. **此次可直接进入单订单计算的费用：0 个已证实**。六笔佣金类费用保留待核；合成完整关系样本验证了唯一订单/operation 的 order_scoped 分类。
5. **明确共享费用：paid 组 CCSI USD 57.95，只能保留在共享组层**。costs 的 Seller cost 属 Shipment/Seller；取消组 USD 6.48 不等于实际已扣且未退。对照单 CCSI USD 11.10 属 Shipment；未观察到可独立确认的 Pack 级 Billing 费用。
6. **未取得官方订单级运费分摊金额**。关系接口受阻，不能断言官方永远没有该字段，也不能自行创造平均、按金额或按数量分摊算法。
7. **本诊断新增可独立确认净收益订单：0**。三个代表组的六单均无完整证据链；全库没有人工预计净额确认。既有 90 个估算证据不等于本次确认可独立核算。
8. **继续待核账**：共享 paid 两单 a1878e2785ab / 9abc78a278a6；取消组三单 f82319dc2248 / 8bf63b188e89 / 4c6be593ad29；对照单 8e7dcee9356c。其余本地单订单组没有逐一完成官方成员和净额核验，不据盘点给出新核算资格。

## 检查点与审核交接

已完成：最新 main 核对、独立隔离、129 单群组盘点、两个共享 Pack 的官方成员复核、历史样本纠偏、独立 CLI、定向合成测试和脱敏报告。

未解决：官方订单货件关联及 Shipment 完整成员访问；取消组 Billing 被拒的具体字段；订单级分摊及完整税费/退款证据。下一步由负责人及独立审核决定官方权限排查或受控取证，不自动重复查询，不变更现有财务保护。ArchitectureReviewRequired：yes。TDD Route：off / skipped，采用定向回归。没有旧逻辑退休或新持久化方案。

## 官方资料

- [Orders 官方说明](https://global-selling.mercadolibre.com/devsite/messaging-after-sale-global-selling/manage-orders-cbt)：新版数组、forward / return、X-New-Domain。
- [Shipments 官方说明](https://global-selling.mercadolibre.com/devsite/manage-shipments)：完整 Shipment 成员和 costs 请求头。

官方资料提供接口合同，真实访问状态与金额以本次受控只读观察为准。

## 全量本地群组附表

下表是完整 owner/store/site/logistic/seller/group 维度的本地盘点，共 252 行。P=Pack，S=Shipment；“快照/估算”仅为证据存在数。“跨 Seller”及“Pack 数”按同 owner 的缓存检查，不跨账号合并。除上文三个诊断组外，官方成员、费用类别数量、共享运费及单笔净额均 UNKNOWN，未作全量官方读取。取消与退款计数独立显示，不把未知当 0 元。

| 类别 | owner | store | site | logistic | seller | group | 订单 | paid | cancelled | refund | 快照 | 估算 | 本地 Pack 数 | 本地 Shipment 数 | 同 owner Seller 数 |
| --- | --- | --- | --- | --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 080eeefb5628 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 08bb7cf9a04f | 1 | 0 | 1 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 108be46fa07b | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 10d207b1826a | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 1c3e1515b545 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 1f6bea6c3ec7 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 27c4c87de05f | 1 | 0 | 0 | 1 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 2b82fe2a2452 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 2ead6a6156ac | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 3986841470ad | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 39d84b5c03af | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 3efeeef1c720 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 4544e44dcd42 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 4a777b964844 | 1 | 1 | 0 | 0 | 1 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 4a85ef3f82bc | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 4bf39a73e966 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 58ce7c67be95 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 5a87194bca8f | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 5f84d5b46bc2 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 5fd7cbe670b1 | 2 | 2 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 64242236c53b | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 6a5ed3673af1 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 715b8769d910 | 1 | 0 | 1 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 7ab8db46ec86 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 8253ab8f31fa | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 8414046c201a | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 846971d9c28c | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 8cc922d01cff | 1 | 0 | 0 | 1 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 8d9a68f5baa4 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 8fecd3521942 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 9072c7d0e635 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 9a3db5cbb6a0 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 9df0c5abb28e | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | a4bb918fcbbe | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | a4ed272d92b2 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | a9e125642d72 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | ab5dfdb6b139 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | abe289ae70d2 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | c4cf21999853 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | c647e102838e | 1 | 0 | 1 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | c6aa3f546e98 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | c8db786eaa1c | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | ca43ad6a6441 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | cd0a2b178da9 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | d17352235305 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | d224e814208f | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | db7259eba37b | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | dd95bd4f6b10 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | e2a802311f7f | 1 | 1 | 0 | 0 | 1 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | e5a1dce67bd8 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | e619ac8f2127 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | e6cc1a155539 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | ebaa6d87f574 | 1 | 1 | 0 | 0 | 1 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | f16829e45bf2 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | f2f6782896a1 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | f36f9e610552 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | f509d27ca8de | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | f63e04dc7937 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 052aa5dda301 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 0deda02728de | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 1afe8a98d313 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 2f653d7231c3 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 3bce3f7ed38c | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 3ca6a0cef413 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 573f41e353f6 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 74f25860d93e | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 75e3f953e373 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 7fe1ac98ae2c | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 9cb35b5a4183 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | c78bb7487ede | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | ca376fc4b223 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | cc2a8acdb915 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | e612a0438789 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | fa0abfed5e47 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLA | remote | 961e2af20fec | 03896b99d80b | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLA | remote | 961e2af20fec | 4f0cea3f025a | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | 1fc7dd502675 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | 2773fd6e6b7e | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | 312972efdcd5 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | 90891c2e6d11 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | a5dca7921d1d | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | c47e5929d6ce | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | f7ed1a3c89a7 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | f8bef5159a50 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | 22befc92d583 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | 26a2dd662c97 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | 483f5a164c01 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | 4ad084e0ba00 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | 73e116b822cc | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | b4c5cbd9cc13 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | d63bf24f0448 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | e1f0d067f741 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | eca2da8caac8 | 3 | 0 | 3 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLA | remote | fb815a12af8f | 5627c28aaa13 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLA | remote | fb815a12af8f | 63b97fd9d3c9 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLA | remote | fb815a12af8f | 6a8ca89176c5 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | 51ac640636a8 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | 5351284977af | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | 603a3c18d1b9 | 1 | 0 | 1 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | 92a0e0ce5734 | 1 | 0 | 1 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | b5ffebae11fc | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | f6f1b998b9fa | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | faf9f7b8d98e | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLM | remote | a7e4db02e149 | 04cab9e6d646 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLM | remote | a7e4db02e149 | 68b3044fe2db | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLM | remote | a7e4db02e149 | 70aa75686fd2 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLM | remote | a7e4db02e149 | 938d4d6e393c | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLM | remote | a7e4db02e149 | 9938aba67b69 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | adda2392af18 | MLM | remote | a7e4db02e149 | b7da2f16cde1 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 1cb35aae161a | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 257b6cb106dc | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 2f3aaf771c47 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 47285186091a | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 4fe7f8af3aad | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 5b524faa39b5 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 692488fcdaf9 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 8dbc2968f1b7 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | a06de4d0b8e5 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | e8bebed0a79c | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | 0fb2c1d24986 | 1 | 1 | 0 | 0 | 1 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | 2b1065dacc2d | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | 423c884a1265 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | 89c2a93061e6 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | ae4878ed1014 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | c3bc93a45758 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| P | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | fed2f3aa36d1 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 033a8aafa348 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 0f52ce6da26b | 1 | 0 | 1 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 110891064d03 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 114b91dabfb6 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 11c1f7ef4cb8 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 1410c76039cf | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 1aee7c7acc7c | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 287c6c6ce67e | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 2a679430ba52 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 2c0cdf0082b7 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 37b76846ed4f | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 3aac6dc543f1 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 3ae5b5316181 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 3c4a3b7dc1f9 | 1 | 0 | 0 | 1 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 3c8c19dfeef8 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 3d5d26b4ab6f | 1 | 0 | 0 | 1 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 417ac1364efe | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 44e7e3e0d136 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 4be486d28cab | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 4ed3639e84fb | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 54395b077917 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 5922ef86c315 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 63e419b91985 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 6fabae84eb8b | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 7469b8a94a40 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 74c258413c69 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 74fe4aa7e7ff | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 77bc8a4e9186 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 795eda5d3032 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 7c5ba596b411 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 7f95d33401ca | 2 | 2 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 802ac8b6c17b | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 81a68534dc45 | 1 | 1 | 0 | 0 | 1 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 844821fb11b6 | 1 | 1 | 0 | 0 | 1 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 8d3c24253cb1 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 90efea037eb5 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 94dea3ee9576 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 9907e830a75d | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | 9ed1010e7254 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | a0ff80f86eb3 | 1 | 1 | 0 | 0 | 1 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | a333c09b61e1 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | a748f6376827 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | b0e0b441adb8 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | b10bc9f4030c | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | b7ee0b90b35e | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | b89ce0aa5839 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | ba2248e0157c | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | bcc7e2e5d3ba | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | cc89ee5045a9 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | ccd1e234c7e0 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | cd804e407dc4 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | ce437e3b7fa8 | 1 | 0 | 1 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | e2ae85d55e77 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | e6e9b1766cd1 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | ecca79de180a | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | ef3875544a49 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | fbcba9420ab0 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLB | remote | 44785601e7c1 | fed32fc3e938 | 1 | 0 | 1 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 0969526eb4b3 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 123ff9287a3c | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 2c624ecf99a3 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 2f913c6e1cee | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 4558ec8e751e | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 4ef508e1ef0d | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 51e3b2d6b42c | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 64ae550a2ac9 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 787ca0f5bbcb | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | 7d3cfb0de8ed | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | b2a49a2354db | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | bb62dceb761c | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | d732e8b5c281 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | eb84592de07e | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | f0f7e76734f3 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 5cc84cffb488 | 7be5ddceb65c | MLM | remote | a213f0e0bb38 | f574c156dc84 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLA | remote | 961e2af20fec | 3d7bc8dffa08 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLA | remote | 961e2af20fec | d47a4185c856 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | 0ba79b2a96ea | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | 3a9999405c5e | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | 7803238b1c22 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | 8b965bedc3de | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | 99271744823f | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | a1a6cc6d296f | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | b485bd7e4d0b | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLB | remote | bea68dbe8e7c | ee32ba6c0072 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | 0cc86ad6795b | 3 | 0 | 3 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | 3faf587440a2 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | 94f1ee5b1d01 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | a968b46e37f5 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | b1238486a381 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | b608820d57d1 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | cc35ecc4a963 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | daa66b2a566b | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | 946533fbf9a9 | MLM | remote | a971cb046d33 | e36e2d4fa169 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLA | remote | fb815a12af8f | 71df01d73d43 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLA | remote | fb815a12af8f | b992d0965578 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLA | remote | fb815a12af8f | c5155cacedda | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | 183c53b21a14 | 1 | 0 | 1 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | 82be7dad6c37 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | cf5713aa31b3 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | d2b73ed9825e | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | dae25b48e092 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | dae8190b59e0 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLB | remote | bbe9ad8473f3 | fe5d950eb7cc | 1 | 0 | 1 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLM | remote | a7e4db02e149 | 285a0c4983dd | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLM | remote | a7e4db02e149 | 50ce796bb5e6 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLM | remote | a7e4db02e149 | 730875f68911 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLM | remote | a7e4db02e149 | 822f4ae06d71 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLM | remote | a7e4db02e149 | a38dd9335140 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | adda2392af18 | MLM | remote | a7e4db02e149 | bb08e4f8347c | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 06b337b9c288 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 570bce7838b3 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 63f29d168307 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 8c7dc16be200 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | 90de8ebce9dd | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | bc6197a82acf | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | cea3333bf538 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | dc754b49a658 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | e72f378a07ad | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLB | remote | 9e6984101817 | fd0d0eee18bc | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | 0ab666567cc7 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | 14fe08dfc0bc | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | 73cafb041029 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | 7b66d5c6d9c0 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | 83b512644408 | 1 | 1 | 0 | 0 | 0 | 1 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | 8e1d5c259e5e | 1 | 1 | 0 | 0 | 1 | 0 | 1 | 1 | 1 |
| S | 1e61c0665639 | e8f8adbe6206 | MLM | remote | bd1390831346 | aa216bb1be10 | 1 | 1 | 0 | 0 | 0 | 0 | 1 | 1 | 1 |
