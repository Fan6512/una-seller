# UNA-BILLING-COLLECTOR-159 自然轮次只读取证附录

> 日期：2026-12-04（北京时间）
> 范围：#159 生产部署后的自然 Collector 轮次观察；不包含故障注入、手动触发或重试路径测试。
> 结论：四轮 journal 自然运行 PASS；ErrOrderBusy admission retry 为 NOT_EXERCISED；指定订单已在后续数据库观察中自然产生估算，但仍有 shipment membership 风险。

## 1. 证据来源与安全边界

1. **生产 journal 与服务状态**：由负责人本地受控环境在 `ubuntu@152.136.41.105` 执行 `journalctl` 只读查询和 `systemctl show`。窗口为 2026-12-04 01:15–07:50（北京时间）。仅提取脱敏的 Collector 聚合行与服务状态；未输出 Token、订单 ID、买家信息或其他原始日志正文。
2. **生产数据库**：使用 Supabase 对 `app.meli_orders` 执行显式 `BEGIN READ ONLY` 查询；没有 INSERT、UPDATE、DELETE、迁移或任何生产写入。
3. **运行边界**：未重启服务、未修改配置、未手动触发 Collector、未制造并发冲突、未写入预计净额或实际结算。

生产运行身份沿用 #159 独立候选 `77566cbd1bfcc8bb377fb7067785ddab34f10d89`，PID `995488`。

## 2. 四轮 journal 自然运行证据

窗口内全部匹配到的汇总行共 4 条：

| 轮次（北京时间） | result | targets | done | review | deferred | retries |
|---|---:|---:|---:|---:|---:|---:|
| 01:22:42 | ok | 6 | 6 | 0 | 0 | 0 |
| 03:22:46 | ok | 10 | 10 | 0 | 0 | 0 |
| 05:22:40 | ok | 7 | 5 | 2 | 0 | 0 |
| 07:22:46 | ok | 10 | 9 | 1 | 0 | 0 |
| **合计** | **4/4 ok** | **33** | **30** | **3** | **0** | **0** |

四轮均满足：

`targets = done + review + deferred`

即 6=6+0+0、10=10+0+0、7=5+2+0、10=9+1+0。四轮间隔约两小时，无重复 pass、无漏轮。Review 是评估闸门分类，不是 Collector pass 失败。

同一窗口的错误计数：`ErrOrderBusy=0`、`request_busy=0`。服务状态：

- `ActiveState=active`
- `MainPID=995488`
- `NRestarts=0`

## 3. 对 #159 重试修复的判定

- 四轮 `retries=0`，窗口内没有触发 `ErrOrderBusy`。
- 因此有界等待及 1/3/7 秒 admission retry 路径：**NOT_EXERCISED**。不能登记为重试路径 PASS，也没有理由为取得 PASS 而人为制造生产竞争。
- 没有整批 deferred；四轮 deferred 均为 0。
- 负责人指出 2026-12-03 19:29 曾观察到 `ErrOrderBusy → deferred=10`；该场景在本次四轮窗口未复现。
- 未发现异常重试或计数膨胀。

## 4. 与数据库观察的交叉核对

在 2026-12-04 09:12（北京时间）的数据库快照中：

- `meli_orders`：147 单。
- Billing attempt：53 条，其中 done 48、review 5。
- Estimate：48 条。
- 直接按 estimate 的 `observed_at` 分组为 5、10、5、9，合计 29 条；但这不是 Collector pass 的可靠分组键，因为 estimate 的 `observed_at` 使用 Billing 预览的 `CheckedAt`。当轮复用已有有效 Billing preview 时，`CheckedAt` 可能早于本轮。
- 进一步按持久化 attempt 的 `retry_unix - 2 hours` 反推本轮时间（Collector 在关系阶段将 `retry_unix` 设为本轮 `now + billing.Interval`）后，数据库得到：
  - 01:22 北京时间：6 done；
  - 03:22：10 done；
  - 05:22：5 done、2 review；
  - 07:22：9 done、1 review。
  这与四条 journal 汇总逐轮完全一致。第一轮 6 笔 done 在数据库中也对应 6 笔 estimate：其中 5 笔的 `observed_at` 落在 17:00 UTC，另 1 笔落在 13:00 UTC；该笔 Billing `CheckedAt` 早于本轮，Billing/relation durable attempts 仍各为 1。当前实现允许复用仍有效的 Billing preview（保留原 `CheckedAt`），这与该记录相符；不是漏采或缺少 estimate。
- 该口径解释由当前代码实现支持：[Collector 的 retry 时间与复用 preview](../../backend/internal/meli/order_billing_collector.go)；[estimate ObservedAt 取 Billing.CheckedAt](../../backend/internal/meli/order_billing_estimate.go)。
- 已核对的 durable billing/relation attempts 单笔最大均为 1。
- 当时 jobs、dead、expired leases、DB lock waiters 均为 0。

## 5. 09:22（北京时间）后的补充数据库观察

此部分发生在上述 01:15–07:50 journal 窗口之后，单独登记，不混入前述四轮。

截至 2026-12-04 09:29:51（北京时间）的只读快照：

| 指标 | 数量 |
|---|---:|
| 订单 | 147 |
| Billing attempts | 59 |
| done | 53 |
| review | 6 |
| estimates | 53 |
| 带 `shipment_membership_unknown` 风险的 estimates | 53 |

数据库在 09:22:23 观察到额外一轮：按 `retry_unix - 2 hours` 反推为 09:00 北京时间的 pass，包含 6 条 attempt（5 done、1 review）及 5 笔 estimate。该轮超出负责人提供的 01:15–07:50 journal 窗口；当前只有数据库证据，未把它计入前述四条 journal pass。指定订单 `2000019697477114` 已自然进入估算：

- attempt state：`done`；algorithm：3。
- durable billing attempts：1；relation attempts：1。
- 估算金额：USD 7.90。
- estimate `observed_at`：2026-12-04 09:22:23（北京时间）。
- 风险：`shipment_membership_unknown`；Shipment 查询 HTTP 401，官方 `shipment_orders` 不可用，本地关联数量 1 不能替代官方完整归属证明。
- `expected_profit_confirmation` 与 `order_profit_confirmation` 仍为空。

因此，USD 7.90 是新算法生成的预计净回款估算，不是人工确认或实际结算。现役生产源码允许保留 shipment_membership_unknown 风险的合格账单估算参与预计利润计算，并非无风险净额。不得因 attempt state 为 done 而清除 shipment 风险；不得使用管理员 SQL 绕过正式 API 确认。

## 6. 最终验收状态与后续动作

| 验收项 | 结论 |
|---|---|
| 四轮自然 Collector pass | **PASS** |
| 两小时节拍与轮次完整性 | **PASS** |
| pass 计数自洽 | **PASS** |
| 整批 deferred | **PASS（均为 0）** |
| 服务运行与重启状态 | **PASS** |
| ErrOrderBusy 重试路径 | **NOT_EXERCISED** |
| journal done 与 DB estimate 行数对账 | **PASS（已按 retry_unix 反推 pass 时间解释；一条复用 preview 的 CheckedAt 早于本轮）** |
| 指定订单自然估算 | **已取得，仍有 shipment membership 风险** |
| 预计利润 | **生产源码允许合格的带风险估算参与计算；09:54 只读复算 33.34 CNY，正式 API/GUI 待读回** |
| 实际结算确认 | **仍未确认，付款释放状态 pending，不得以估算代替结算** |

不需要再次部署、重启、手动触发采集或重复运行 CI/PG17 测试。后续只在自然运行出现真实 `ErrOrderBusy` 时，利用聚合 `retries=N` 证据核验重试路径；指定订单先执行正式用户会话下的预计利润 GET/GUI 只读验收；Shipment 归属风险继续明确展示，实际结算仍需独立证据。

---

**证据解释原则：** `result=ok` 证明本轮 pass 正常返回；`done/review/deferred` 是本轮处理分类；`retries=0` 仅说明重试分支未触发。三者不得混为同一个验收结论。

## 7. 2026-12-04 09:54 北京时间补充：预计利润门禁裁决

#159 竞争修复限定范围收口：部署、T+120、四轮自然 pass 和数据库对账 PASS；生产 busy retry 未触发（NOT_EXERCISED），保留自然观察，不作为继续开发的阻塞项。

独立复核实际生产候选 `77566cbd` 的 [预计利润运行时](https://github.com/Fan6512/una-seller/blob/77566cbd1bfcc8bb377fb7067785ddab34f10d89/backend/internal/meli/order_expected_profit_runtime.go)、[计算合同](https://github.com/Fan6512/una-seller/blob/77566cbd1bfcc8bb377fb7067785ddab34f10d89/backend/internal/meli/order_expected_profit.go) 和 [首页汇总](https://github.com/Fan6512/una-seller/blob/77566cbd1bfcc8bb377fb7067785ddab34f10d89/backend/internal/meli/operations_sales.go)：有效 billing_estimate 即使带 shipment_membership_unknown，也允许在成本、日汇率齐全且 calculationValid 等门禁通过时计算带风险的预计利润；人工确认优先；首页分别累计人工确认预计利润与账单估算利润。现役 V0.8.0 的 ExpectedProfitPanel 已含账单估算、风险提示和刷新入口。401 不再作为单订单带风险预计利润验收的阻塞；共享费用仍不得擅自分摊，实际结算仍需独立证据。

09:53:48 数据库只读快照：147 订单、135 paid、59 attempts（53 done/6 review）、53 estimates（全部保留货件风险）；固定汇率 147/147，采购及打包费各 1 单，完整估算输入 1 单，人工预计净额和实际结算确认均 0。09:54:23 指定样本：当前 evidence hash 重算一致，计算摘要存在但未独立重算 Go 序列化摘要；授权站点映射唯一且匹配，本地 Pack/Shipment 各 1；账单估算金额和既有成本、固定汇率独立算术复算为 33.34 CNY。订单创建日为北京时间 2026-11-22，不能将此历史订单利润计入 12-04 今日首页。付款释放仍 pending，不确认实际到账。

预期正式 GET 返回 reason=ready_estimate、net_source=billing_estimate、net_risk=shipment_membership_unknown、profit.kind=billing_estimate、profit.profit_cny=33.34，前提是服务端所有证据校验通过。当前无可用的真实用户会话，HTTP/GUI NOT_RUN；本次仅只读 SQL 和源码复核，未写入确认、未调用官方 API、未重复测试、未部署。不得将条件性复算冒充 HTTP 实测。
