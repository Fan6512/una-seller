# AI-CORE 最小基础层

## 目的

AI-CORE 是 UNA Seller 的轻量公共 AI 调用边界，不是新的 AI 平台。它为业务模块提供统一的文本生成与机器翻译接口，并把用户级 Provider 解析委托给现有账号凭据系统。

## 当前实现

- `internal/aicore`：定义 `TextGenerator`、`Translator`、请求类型、错误语义和按用户解析接口。
- `httpapi.accountAICoreResolver`：适配现有 `AICopyService`、`TranslationService`、`AccountServices.AI` 和 `AccountServices.Translation`。
- 现有 `/api/v1/products/ai-copy` 与订单标题中文翻译入口改为经过 AI-CORE facade；请求格式、Prompt、输出验证、账号隔离、频率限制和现有 Provider 行为保持不变。
- 不增加 HTTP endpoint、数据库表、迁移或新的凭据存储。

## 两种翻译路径必须区分

1. **Prompt 驱动的生成式翻译**：通过 `TextGenerator.Generate` 提交业务 Prompt，由 AI 模型生成。例如 AI-03 将英文商品详情翻译为墨西哥西班牙语和巴西葡萄牙语。
2. **传统机器翻译**：通过 `Translator.Translate` 调用现有 Azure / 百度 / 火山服务。当前已有 `TranslationService` 的目标语言固定为简体中文（`zh-Hans`），用于商品/订单字段中文阅读，不可错误地拿来做 ES/PT 商品详情翻译。

## 账号与安全边界

- 每次能力解析都使用已验证的 owner ID；账号凭据仍由 `AccountServices` 加密保存、缓存和按 owner 隔离。
- 只解析本次请求需要的能力：AI Key 失效不能阻断机器翻译，翻译 Key 失效也不能阻断文本生成。
- 启用账号自有凭据管理时，不回退到全局服务端 Key；未启用时才沿用现有默认服务配置。
- 不把 API Key、Endpoint 凭据或 Provider 内部错误返回给业务调用方。
- 沿用现有超时、Provider 限流、AI 每用户冷却和翻译缓存；不增加自动 Provider 故障切换。
- AI 返回内容仍是未可信数据，必须由调用业务执行严格结构、事实、字符数、数字/单位及内容安全校验后才能保存。

## AI-03 使用约束

AI-03 通过 `TextGenerator.Generate` 执行成员标题、组级英文详情和 ES/PT 生成式翻译；每个步骤使用自己的业务 Prompt 和输出校验。成功结果由 AI-03 逐步持久化到同款组候选字段，候选采纳由用户显式操作。AI-03 不得直接依赖具体 Provider、Endpoint、Key 或 `TranslationService` 的 zh-Hans 专用接口。

## 暂不建设

不建设动态插件市场、独立微服务、Agent/复杂工作流引擎、通用计费平台或自动付费 Provider 切换。新 Provider 只在确有业务需求时以随主程序构建的适配器接入。

## OpenAI 兼容协议与自定义地址

文本生成统一使用 OpenAI Chat Completions（Bearer、model、messages、JSON Object 模式）。用户自填 Base URL、Model、Key，无需服务器白名单审批。仅接受公开 HTTPS 地址（标准 HTTPS 端口）；连接时检查 DNS 返回的每个 IP，拒绝私有、回环、链路本地、特殊用途地址，直接连接已校验 IP，保持 TLS 主机名校验，禁止代理及重定向。账号自有凭据路径采用此限制，部署管理员维护的固定服务配置不受本次变更影响。无 DNS 查询或真实请求发生在保存配置时。

### 合并前收尾与部署边界

- 废弃 `AI_ALLOWED_BASE_URLS`：非空时启动 WARNING，不打印其内容；上线后按审批清理旧环境项。
- 标准 HTTPS 端口可省略或显式写 `:443`，其他端口拒绝。DNS 空结果 fail closed。
- 账号 transport 禁用环境代理，生产若依赖 egress proxy 必须先确认可直连；默认运维 AI 不受这一变更影响。应用层地址校验不能替代网络层出口隔离（包含本机公开地址回流风险）。
- 每 owner/revision transport 复用既有128项缓存、30秒 idle 回收；当前不建设新的共享池，后续按实测资源压力优化。
