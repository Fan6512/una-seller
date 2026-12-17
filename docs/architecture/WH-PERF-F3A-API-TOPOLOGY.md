# PERF-F3A · API 调用拓扑审计（第一批）

状态：AUDIT_IN_PROGRESS / 不批准限流修改。负责人批准四条隔离研发线，基线 main `ad529a1b6767b68e265cedb02e7e483f393ff7bd`，[#286 V1.2](WH-PERF-B0-F0-ARCHITECTURE.md)。#285 合并后 [CI 49962534785](https://github.com/Fan6512/una-seller/actions/runs/49962534785) 5/5 PASS，#286 合并后 [CI 49972358441](https://github.com/Fan6512/una-seller/actions/runs/49972358441) PASS。仅源码/既有证据，真实 API 请求 0，不读取凭证/生产数据；真实平台配额、P50/P95/实际请求次数分布 UNKNOWN。

## 已核实的共享链路

| 入口 | 固定源码证据 | 已确认成本/作用域 |
|---|---|---|
| 订单前台同步 | [orders.go:591–609](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/orders.go#L591-L609) | 每搜索页一次 GET，每详情一次 GET，重试/补充读取另计 |
| 订单通知 | [order_notifications.go:99,144](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/order_notifications.go#L99) | orderGET 详情；实际整任务成本待测 |
| 物流通知 | [order_notifications.go:190,234–247](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/order_notifications.go#L190-L247) | shipment snapshot、shipment→orders 关联读取，整链次数待核 |
| 状态通知 | [status_notifications.go:216–257](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/status_notifications.go#L216-L257) | resource GET，按条件 detail GET；各 topic 成本待核 |
| Missed Feed | [missed_feeds.go:16–41](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/missed_feeds.go#L16-L41) | 每页一次 GET，backgroundOrderRead |
| Discovery | [order_discovery.go:16–56](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/order_discovery.go#L16-L56) | 每搜索页一次 GET，backgroundOrderRead |

[orderGET](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/orders.go#L145-L223) 串行 gate、共享 coordinator 启用时15s上下文、100ms 普通请求与650ms search pacing；应用级 [order_coordination.go](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/order_coordination.go) 使用 pg_try_advisory_xact_lock，事务贯穿 pacing 和一次外部 GET，结束时持久化 next_request_at/next_search_at/retry_until（greatest），独立2s cleanup context。前台等待在途后台，后台不越过等待前台；本地忙拒绝与真实429区分；共享429 至少一分钟冷却。不是官方配额，不推断每个 endpoint 都经过此路径。F1 保留现 coordinator，不改频率。

## 待完整盘点

消息/索赔/问答/商品通知每个 Prepare 与内部 GET；订单财务预览/面单/物流补读；OAuth refresh；WB-06 单件/批量 GET gate；刊登/商品同步、真实写入、退款等独立调用者。逐函数列 method/endpoint family、credential scope、现有限流权威、前后台分类、重试、共享 DB 连接，查明绕过 orderGET 的路径；不可从函数名推断额度归属。既有 #285 模拟 Worker external_requests=0，不可拿本地 finish/s 充当 GET/s。

## 后续退出证据

1. 完整 caller/endpoint 矩阵及共享应用/店铺/方法 scope，明确未协调的路径。
2. 利用已有 mock/隔离 transport 证据或经单独批准的测试原语统计每任务实际 GET 数 P50/P95、耗时 P50/P95、429/本地busy/重试/冷却；不触发真实平台请求。
3. 估计可持续 completion/s <= min(worker并发/平均耗时, 扣除其他业务后的可用API rate/平均calls, 本地投影吞吐)。真实平台 rate UNKNOWN；给出假设区间而非承诺。
4. F3B 前证明单一权威、兼容旧 pacing/cooldown、R07 全实例累计额外发送上界。当前不新增 permit、不改配置、不部署。

本次仅第一批源码入口与现有协调器证据，尚未达到 F3A 退出条件。

## 第二批：共享与非共享调用权威（源码定向审计）

现行 `orderGET` 不是整个 application 的通用限流器。以下为直接调用点和已核实的分支成本，不是观测分布。Authorization/refresh、分页、重试、缺字段补读单独计入总请求数；不能把一次业务任务等同一次 HTTP。

| 业务路径 | 源码证据 | HTTP / 计数下界或分支 | 当前协调边界 |
|---|---|---|---|
| 问答与客户通知 | [customer_notifications:224–253](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/customer_notifications.go#L224-L253) | resource GET；消息分支另走 pack reader | orderGET，当前授权 |
| Pack 消息同步 | [after_sales_sync:231–235](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/after_sales_sync.go#L231-L235) / [after_sales_sync:483–565](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/after_sales_sync.go#L483-L565) | 每 pack page 一次 GET；unread inventory 条件读取；历史查找/内页采样可多页 | orderGET；分页成本不可视为固定1 |
| 索赔动作读取 | [after_sales_claim_actions:183–274](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/after_sales_claim_actions.go#L183-L274) / [after_sales_claim_actions:619](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/after_sales_claim_actions.go#L619) | snapshot、expected resolutions、available offers、actions history 各一次调用；按 action/状态选择，非每次均调用 | claimActionGET → orderGET |
| 索赔动作写入 | [after_sales_claim_actions:572](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/after_sales_claim_actions.go#L572) | POST，结果确认与重试受现有 CS-05 契约 | 直接 HTTP；不能将 GET permit 当退款授权 |
| 客服回复 | [after_sales_reply:176–210](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/after_sales_reply.go#L176-L210) / [after_sales_reply:403](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/after_sales_reply.go#L403) | 问答 GET 前置/回读；POST 有独立状态机 | GET orderGET；POST 直接 HTTP |
| 物流详情 | [order_shipment:178](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/order_shipment.go#L178) / [order_shipment:286](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/order_shipment.go#L286) | snapshot + 条件各 suffix GET；关联订单另计 | orderGET |
| 账单及运费预览 | [order_billing:426–450](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/order_billing.go#L426-L450) | 账单 GET；条件 shipment costs GET | orderGET |
| 财务后台 Collector | [order_billing_collector:252–269](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/order_billing_collector.go#L252-L269) | 持久估算与后台批次；实际 GET 数待展开 | session advisory lock 持连接，另有读取路径自身协调；不能认为只消耗 Worker slot |
| WB-06 单件/批量读取原语 | [import_source:152–172](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/import_source.go#L152-L172) / [import_source_gate:14–15](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/import_source_gate.go#L14-L15) | 逐 importGetter 调用；206 补读、Family/UP 证据、重试、复用影响总数 | importSourceRequests lane gate，100ms 本地间隔；listingGET 是共享 transport，不自动进入 orderGET |
| 商品扫描/详情 | [listing_scan:64](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/listing_scan.go#L64) / [listings:257](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/listings.go#L257) / [listing_worker_gate:14–17](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/listing_worker_gate.go#L14-L17) | 每扫描页/详情一次调用，初始化、补读、重试另计 | Listing Worker 独立本地 gate 1s；不能推断所有 listingGET 调用都走该 gate |
| 刊登 | [product_publication:365–382](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/product_publication.go#L365-L382) / [product_publication:650](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/product_publication.go#L650) / [product_publication:885](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/product_publication.go#L885) | capacity、category metadata、readback GET；create POST；条件分支 | listingGET/直接 HTTP；既有 reservation/idempotency/unknown contract |
| OAuth 连接 | [oauth:198–229](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/oauth.go#L198-L229) / [marketplaces:25](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/marketplaces.go#L25) | token POST、users/me GET、marketplaces GET；失败与映射重读另计 | OAuth 独立交换与授权；不走 orderGET |
| OAuth 续签 | [refresh:212–256](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/refresh.go#L212-L256) / [refresh:315–341](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/refresh.go#L315-L341) | token POST（需要续签时）；lease/status/save fencing | singleflight + DB refresh lease；不是通用 API quota |

上述为当前已核对的入口；WB-06 coordinator/child 全调用链、Listing Worker 任务层、前台 refresh、财务 estimate/snapshot、类目预测、价格自动化、图片及其他 transport 尚需展开；不得把这张表称为全 repo 完整矩阵。外部 POST 与真实资金/刊登写入保持独立授权、结果回查与防重，F3A 不执行。

### 成本证据口径

- Source-count：单个显式 GET 调用点的计数为1；有条件分支分别列出，分页按实际页数；对 retry/206 补读分别计物理 HTTP。
- Mock-count：固定 fixture 下按请求 method + endpoint family 聚合，记录输入任务数、GET/POST、重试、零网络 busy、各 task P50/P95、等待及外部 mock latency；未知字段不以0填充。必须区分 mock transport 与真实平台。当前未执行该统计，P50/P95 仍 UNKNOWN。
- Shared coordinator：100ms、650ms 仅为代码本地间隔，且持锁 GET/pacing、其他调用者及 cooldown 会进一步降低吞吐。假设可用10 GET/s、每任务3次 GET，则上界约3.33 jobs/s；这是推演，非实际额度。
- DB 占用：order coordinator 持事务直到 GET 完成，财务 collector 另持 session-level lock；实际并发池占用和其他业务前台影响待隔离测量。任何改为短事务 permit 或独立 pool 的方案均留待 F3B/对应验收。

### 后续审计清单

1. 逐一覆盖剩余 caller，追踪底层 transport 与授权刷新，标识当前跨进程权威/仅进程内 gate/无确认权威三类，列出实际调用者及共享 scope。
2. 在允许的隔离 mock 范围内取证真实计数和分位数；不为取证执行真实 API、不读取 token、买家或生产业务数据。
3. 对不同 workload 和前台占用做有界吞吐估算，若未取证仍 UNKNOWN；F3B HOLD，不能增加平台并发/配额。

第二批仍是 AUDIT_IN_PROGRESS：仅源码覆盖扩大，尚未完成所有 caller 与 mock 成本数据。

## 第三批：直接调用边界与本地 Mock 计数

源码补充（固定 main）：

- [WB-06 child](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/import_copy_batch_child.go#L195-L205) 在 getter 之外增加 child GET reserve、step cursor/limit 和 incomplete retry；[coordinator](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/import_copy_batch_coordinator_run.go#L264) 另建 coordinator GET budget。任务级预算不等于应用全局速率，不能在 F3B 忽略。
- [价格自动化读取](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/listing_price_automation.go#L132) 与 [类目预测](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/category_predictor.go#L63-L91) 直接 listingGET；[订单图片刷新](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/order_image_refresh.go#L50) 走 orderGET。相同 item endpoint 可由不同协调边界访问。
- [listingGET transport](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/listings.go#L380-L418) 仅在 worker request context 下使用 Listing Worker gate，不是所有调用的统一预算权威；orderGET 与 import getter 各自有前置 gate。实际 HTTP 由 client.Do 发出。
- [import getter](https://github.com/Fan6512/una-seller/blob/ad529a1b6767b68e265cedb02e7e483f393ff7bd/backend/internal/meli/import_source.go#L150-L205) 每 getter 最多200次调用、累计16MiB响应预算；局部拒绝也可能消耗调用计数，不能直接等同物理 HTTP 次数。

本轮新增 test-only `backend/internal/meli/perf_f3a_mock_cost_test.go`，复用现有 orderGET/importSourceGetterWithRetry/listingGET，httptest loopback server 统计实际物理 GET。每种 wrapper 场景5次，记录总调用数、每次精确次数、elapsed P50/P95（nearest rank，n=5，P95等于最大值）；另验证本地 busy、实际429、冷却后抑制分别0/1/0个 GET。预期正常场景25 GET、429 1 GET，实际结果待 CI 证据，禁止用预期数冒充实测。Mock fixture 不覆盖完整业务任务/PG共享协调器/真实平台；当前不推断任务P95及官方额度。后续需完整任务 fixture、逐调用者/分页/重试证据和明确逐用例日志。真实外部请求仍为0。

状态：AUDIT_IN_PROGRESS；未完成 F3A 退出门禁，不启用 F3B。

## 第四批实测与第五批入口（2026-12-17）

历史候选 `c727f9df8e5567eb033698bad54cdc6171cf7e31` / [CI 50000159959](https://github.com/Fan6512/una-seller/actions/runs/50000159959)，checkout `7a327d55f4d776d2e4c33e1108ae3d94a6b34aed`：20次双页枚举40 GET，P50=1.300860782s、P95=1.301117313s，invalid scope 0 GET；空页/缩页/429各1，冷却0。完整 Sweep→Worker 单任务3 GET（1 search + 2 detail，含一次503重试），2.027443478s，人为缩短 backoff，投影PASS。首5样本是20样本前缀；不重复累计。第三批wrapper仅历史全量包PASS，无逐用例指标；第五批公共证据门禁要求单独verbose取证。R1/R2隔离范围收口，不代表真实平台额度/完整任务P95。

第五批新增双Service、独立PG pool共享coordinator竞争测试，实际数据待新CI。完整caller、持续负载/前后台公平性及官方配额仍未证实。AUDIT_IN_PROGRESS / F3B HOLD。真实平台请求0。
