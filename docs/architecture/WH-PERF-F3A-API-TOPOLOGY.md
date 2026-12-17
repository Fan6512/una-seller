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
