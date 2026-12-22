# UNA Seller

**面向 Mercado Libre 跨境卖家的桌面运营 ERP**

UNA Seller 聚焦 Mercado Libre CBT 业务，目标是把商品采集、商品整理、多站点刊登和日常订单运营整合到一个桌面工作台中。产品以真实业务闭环为导向，按需建设能力，不做大而全的通用 ERP。

> **软件许可：完全闭源的专有软件（Proprietary Software）。** 本项目不是开源软件，不授予一般使用、复制、修改、分发或商业化许可。商业使用须事先取得权利人的书面授权。公开仓库仅表示 GitHub 上可见；GitHub 平台内对公开内容的访问和 Fork 权限，依 GitHub《服务条款》处理。详见 [LICENSE](LICENSE)。
>
> **版权权利人：范宾朋（FAN BINPENG）。**  
> **Copyright holder: FAN BINPENG (范宾朋).**

---

## 产品定位

- **核心平台：** Mercado Libre，重点服务 CBT 跨境运营场景。
- **辅助来源：** Amazon 等平台可作为商品研究和信息采集来源，不代表在这些平台提供完整店铺运营能力。
- **产品形态：** Windows / macOS 桌面客户端，配套 Go 后端和 Chrome / Edge 浏览器采集扩展。
- **设计原则：** 自用与真实运营需求优先；先完成可验证的业务闭环，再扩展模块；避免不必要的微服务、复杂插件运行时和通用 ERP 功能。

## 核心业务流程

`商品采集 → 工作稿整理 → 产品库 → AI 辅助 → CBT 多站点刊登 → 已刊登商品管理 → 订单 / 物流 / 售后 / 财务`

主要业务模块：

| 模块 | 用途 |
|---|---|
| 商品采集 | 通过浏览器扩展采集商品信息、图片、描述和真实变体 |
| 工作稿与产品库 | 保存来源快照，整理商品资料，并形成独立产品数据 |
| AI 辅助 | 辅助翻译、商品文案和图片处理；结果由用户审核采纳 |
| 店铺与刊登 | 管理 Mercado Libre 店铺、站点、商品发布及发布结果 |
| 商品运营 | 查看和维护已刊登商品 |
| 订单与经营 | 订单、物流、售后、回款和利润等日常运营能力 |

以上是产品模块范围，不代表每个模块的所有功能均已交付。各功能的开发、部署、发布和实测状态，以[功能状态总台账](docs/product/FEATURE-STATUS.md)为准。

## 技术架构

| 层次 | 技术 |
|---|---|
| 桌面客户端 | Tauri 2、React、TypeScript、Rust |
| 后端 API | Go |
| 数据库 | PostgreSQL |
| 用户认证 | Supabase Auth |
| 浏览器扩展 | Chrome / Edge Manifest V3 |
| AI 能力 | 通过后端服务接入和管理 |

采用**单一 Go 后端 + PostgreSQL** 的主体架构。桌面端和浏览器扩展通过 API 访问业务数据；桌面客户端不直接连接数据库。核心 ERP 紧密集成，商品复制、售后、采购物流及 AI 等额外能力按需独立模块化，共用基础设施；不强制拆分既有核心业务。详见[模块架构 V2](docs/architecture/MODULE-ARCHITECTURE-V2.md)。浏览器扩展与桌面端内置业务模块是两种不同的扩展形态。

## 项目结构

```text
.
├── apps/
│   ├── desktop/             # Tauri 桌面客户端
│   └── browser-extension/   # Chrome / Edge MV3 采集扩展
├── backend/                 # Go API、业务逻辑与数据库迁移
├── deploy/                  # 部署配置模板
├── docs/
│   ├── architecture/        # 架构、技术规范与实施说明
│   ├── decisions/           # 架构决策记录（ADR）
│   └── product/             # 产品定义、功能台账与任务书
└── research/                # 独立研究资料
```

## 项目进度

项目持续迭代中。请通过以下入口了解真实状态：

- **[功能状态总台账](docs/product/FEATURE-STATUS.md)**：已完成、进行中、待开发、待部署、待实测及对应 PR / 验收记录。
- **[产品工作流与编辑器规划](docs/product/PRODUCT-WORKFLOW-AND-EDITOR.md)**：商品工作流、编辑体验和模块边界。
- **[文档索引](docs/README.md)**：现行规范、架构资料、实施任务书和历史研究入口。

注意：代码合并、CI 通过、生产部署和真实业务验收是不同阶段；请以台账中的最新证据为准，不要仅凭 PR 状态判断功能已经交付。

## 文档导航

### 产品与规划

- [产品工作流与编辑器](docs/product/PRODUCT-WORKFLOW-AND-EDITOR.md)
- [UNA Design System V1.0](docs/product/UNA-DESIGN-SYSTEM-V1.0.md)
- [AI 开发约束](AGENTS.md)
- [功能状态总台账](docs/product/FEATURE-STATUS.md)
- [精简开发路线（Delivery）](docs/architecture/DELIVERY.md)
- [产品与技术原则（Foundation）](docs/architecture/FOUNDATION.md)

### 架构与工程

- [后端设计](docs/architecture/BACKEND-DESIGN.md)
- [领域模型与写操作契约](docs/architecture/DOMAIN_AND_EXECUTION.md)
- [Windows / macOS 跨平台规范](docs/architecture/CROSS_PLATFORM.md)
- [CI 与运行环境](docs/architecture/CI_AND_RUNTIME.md)
- [架构决策记录（ADR）](docs/decisions/README.md)

### 各组件说明

- [桌面客户端说明](apps/desktop/README.md)
- [Go 后端说明](backend/README.md)
- [浏览器采集扩展说明](apps/browser-extension/README.md)
- [完整文档索引](docs/README.md)

## 许可与贡献

UNA Seller 采用**完全闭源的 Proprietary Software 许可模式**，不使用 MIT、Apache-2.0、GPL 等开源许可证。未经权利人事先书面授权，不得在授权范围外使用、运行、部署、复制、修改、分发、转授权或商业化本项目材料。

第三方依赖、字体、图标和素材仍适用其各自的许可证。本项目不默认接受代码贡献；任何贡献及其权利安排须事先取得权利人的书面确认。

完整条款：[LICENSE](LICENSE)。

---

*README 是项目介绍与导航入口，不作为详细开发日志或实时验收记录。功能状态请始终以功能状态总台账为准。*
