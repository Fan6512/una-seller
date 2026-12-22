# UNA Seller 文档索引

> 本目录包含产品定义、架构规范、实施说明和验收回执。**当前功能进度只以 [功能状态总台账](product/FEATURE-STATUS.md) 为准**；架构文档中的旧阶段状态和部署说明不自动代表当前生产状态。

## 日常入口

- [项目首页 README](../README.md)：产品定位、核心业务流程、技术架构与项目介绍。
- **[功能状态总台账](product/FEATURE-STATUS.md)**：唯一当前状态入口，记录功能 ID、开发状态、PR、部署、验收和下一步。
- [联合验收清单](product/ACCEPTANCE.md) · 按环境选取操作、样本与判据，逐项记录证据。
- [桌面端本地运行](../apps/desktop/README.md) · [后端开发说明](../backend/README.md) · [浏览器扩展](../apps/browser-extension/README.md)
- [产品工作流与商品编辑器](product/PRODUCT-WORKFLOW-AND-EDITOR.md)：采集箱 → 产品库 → 产品列表、整理工作稿、AI 文案、图片编辑和刊登边界。

- [UNA Design System V1.0](product/UNA-DESIGN-SYSTEM-V1.0.md)：桌面统一视觉、组件、业务布局、运营图表、图片编辑及分阶段验收规范。
- [AI 开发约束](../AGENTS.md)：人工与 AI 辅助变更的统一入口。

### 提交前检查

在仓库根目录执行 `node scripts/ci/check-docs.mjs`，无需安装前端依赖。新增文件先加入 Git 暂存区。CI 在面向 main 的 PR 和 main 推送时运行同一检查。

检查台账 ID、分组及总数，核对验收清单的 ID、名称、五列必填内容与分流统计，检查 Markdown 行内相对文件路径及验收原件是否误入库。外链、页内锚点、历史结论和实际验收结果仍需人工核对。

## 现行架构规范

1. **[模块架构 V2：核心 ERP、独立扩展与共享基础设施](architecture/MODULE-ARCHITECTURE-V2.md)**：组织边界总纲，优先于旧组织描述，不作为实现状态证明。
2. [Foundation：产品与技术原则](architecture/FOUNDATION.md)
3. [Delivery：分阶段开发路线](architecture/DELIVERY.md)
4. [Domain：数据模型与写入契约](architecture/DOMAIN_AND_EXECUTION.md)
5. [后端设计（Go 单体）](architecture/BACKEND-DESIGN.md)
6. [CI 与运行环境](architecture/CI_AND_RUNTIME.md) · [验证门禁](architecture/CI-VALIDATION-GATES.md)
7. [Windows/macOS 双平台规范](architecture/CROSS_PLATFORM.md)
8. [架构决策记录（ADR）](decisions/README.md)

## 重点业务与验收资料

### 商品与刊登
- [图片原件与引用隔离](architecture/IMG-01AB-INDEPENDENT-ORIGINALS.md)
- [商品复制来源回读](architecture/WB-06-PHASE1-SOURCE-READBACK.md) · [批量复制发布与启用条件](architecture/WB-06E-PRODUCTION-RELEASE-PLAN.md)
- [CBT C0 发布模型](architecture/CBT-PUBLISH-C0.md)
- [PUB-05A 多变体 Family 核心](architecture/PUB-05A-FAMILY-CORE.md)
- [商品工作台 V2.2 阶段0静态审计与 API 契约](architecture/PRODUCT-WORKBENCH-V2.2-PHASE0-AUDIT-20261203.md)
- [商品工作台 V2.2 阶段1A 定价设置实施记录](architecture/PRODUCT-PRICING-PHASE1-IMPLEMENTATION-20261203.md)
- [商品采集插件 MVP](product/BROWSER-COLLECTION-PLUGIN-MVP.md)

### 订单与财务
- [官方账单、净回款与利润口径](architecture/CBT-BILLING-CNY-PROFIT.md)
- [FIN-02A 预计利润专项](architecture/FIN-02A-EXPECTED-PROFIT.md)
- [FIN-02B 生产部署回执](architecture/FIN-02B-PRODUCTION-DEPLOY-20261129.md)
- [订单、财务与退款边界](architecture/ORDER-FINANCE-REFUNDS.md)
- [1688 采购接入研究](architecture/1688-PURCHASE-INTEGRATION.md)

### Webhook、运营中心与客服
- [Webhook 联合优化开发计划（V1.3.1 阶段 2–7）](architecture/WH-PERF-V131-DEVELOPMENT-PLAN.md)
- [运营补偿](architecture/OPS-03-COMPENSATION.md) · [日销售额口径](architecture/OPS-05A-DAILY-SALES.md)
- [索赔通知](architecture/WH-05-CLAIM-ITEM-NOTIFICATIONS.md) · [索赔操作与退款核验](architecture/CS-05-CLAIM-ACTIONS-AND-REFUND-RECONCILIATION.md)
- [Webhook 启用条件](architecture/WH-06-ACTIVATION-GATES.md)
- [Webhook 队列设计与复审](architecture/OPS-01-WEBHOOK-QUEUE-REVIEW.md)
- [运营中心统计口径](architecture/OPS-02-OPERATIONS-SUMMARY.md)
- [订单/货件通知处理器](architecture/WH-03-ORDER-SHIPMENT-NOTIFICATIONS.md)
- [问答与消息只读能力](architecture/WH-04-CUSTOMER-NOTIFICATIONS.md)
- [索赔责任与期限字段审计](architecture/WH-05-CLAIM-FIELD-AUDIT-20261130.md)
- [WH-06 ACK 与延迟验收](architecture/WH-06-ACK-LATENCY.md)

### 翻译与类目词典
- [TR-02 受保护增量维护设计](architecture/TR-02-INCREMENTAL-MAINTENANCE-DESIGN-20261128.md)
- [TR-02E 最终生产验收](architecture/TR-02E-FINAL-PRODUCTION-ACCEPTANCE-20261128.md)
- [TR-02D 质量校正记录](architecture/TR-02D-SECOND-ROUND-ACCEPTANCE-20261127.md)

## 审计与验收证据

以下记录仅覆盖报告注明的版本、环境和样本。核对当前部署与未完成验收时，请回到[功能台账](product/FEATURE-STATUS.md)。

- [模块数据归属与依赖审计](audit/ARCH-OPT-01-DATA-OWNERSHIP-AND-DEPENDENCY-AUDIT.md) · [生产证据](audit/ARCH-OPT-01-PRODUCTION-EVIDENCE-20261211.md)
- [单商品模拟刊登验收](audit/PUB-SINGLE-SIMULATED-ACCEPTANCE.md) · [桌面交互状态审计](architecture/DESK-MOTION-STATE-AUDIT.md) · [PR #207 复审](audit/2026-12-08-PR207-DS06C-REVIEW.md)
- [Webhook 生产预检](architecture/WH-06-PRODUCTION-PREFLIGHT-20261126.md) · [验收报告](architecture/WH-06-ACCEPTANCE-REPORT-20261126.md)
- [TR-02D 模型复审](architecture/TR-02D-LLM-REVIEW.md) · [TR-02E 候选](architecture/TR-02E-RELEASE-CANDIDATE.md) · [原子发布记录](architecture/TR-02E-ATOMIC-RELEASE.md)

本地验收原件放在 `docs/audit/evidence/`，该目录由 Git 忽略。公开文档仅引用可共享的脱敏结论。原件需单独核实备份。

## 实施任务书与历史资料

- 台账快照（2026 年） · [11 月 30 日](product/FEATURE-STATUS-ARCHIVE-20261130.md) · [12 月 3 日](product/FEATURE-STATUS-ARCHIVE-20261203.md) · [12 月 8 日](product/FEATURE-STATUS-ARCHIVE-20261208.md)
- [交付路线历史版本](architecture/DELIVERY-ARCHIVE-20261208.md) · [Issue #57 远程部署记录](architecture/ISSUE57-REMOTE-ROLLOUT.md)

- [ERP MVP 早期任务书](architecture/ERP-MVP.md)：早期实施基线，具体当前状态以功能总台账为准。
- [部署 M0 说明](architecture/DEPLOYMENT_M0.md)：历史部署准备资料，不代表当前生产环境。
- [云端 Go API 部署说明](architecture/CLOUD_GO_API_DEPLOY.md)：部署操作参考；生产当前基线以最新部署回执为准。
- [M0-01 实施说明](architecture/M0-01-IMPLEMENTATION.md) 与 [M0-01 状态快照](architecture/M0-01-STATUS.md)：历史阶段资料，不作为当前状态来源。

## 架构决策

- [ADR-0001：语言与模块化单体](decisions/0001-language-and-modular-monolith.md)
- [ADR-0002：数据任务与同步](decisions/0002-data-jobs-and-sync.md)
- [ADR-0003：集成与 AI 边界](decisions/0003-integration-and-ai-boundaries.md)
- [ADR-0004：简单优先](decisions/0004-simplicity-first.md)
- [ADR-0005：M0 基础设施选型](decisions/0005-m0-infrastructure.md)
- [ADR-0006：身份与授权边界](decisions/0006-auth-identity-boundary.md)

**文档优先级：** 当前用户确认的需求与官方平台规则 > 功能状态总台账 > 现行架构规范与 ADR > 对应功能实施/验收报告 > 历史阶段任务书与研究资料。
