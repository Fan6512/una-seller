# AI-03 — 同款组 AI 整理工作流

更新：2026-12-05

## 目标

在商品工作台 V2.2 的同款组工作区中，按步骤生成并保存可审阅的文案候选：

1. 每个有效来源成员分别生成 EN / ES-MX / PT-BR 三语标题。
2. 同款组生成一份英文商品详情。
3. 将已保存的英文详情生成 ES-MX / PT-BR 专用翻译。

不生成 selling_points / 五点卖点。标题与详情候选分开保存、可独立重试；每一步成功即持久化，不要求整组一次全部成功。

## 当前实现范围

- 复用 AI-CORE 的 owner-scoped `TextGenerator`，不直接依赖 Provider、Endpoint、模型名或 API Key。
- 不调用传统 `Translator`：现有传统翻译器目标语言固定为 zh-Hans，商品 ES/PT 文案必须使用 Prompt 驱动的生成式翻译。
- 不新增 Worker、数据库迁移、凭据表或自动定时任务。
- 使用现有 `app.product_groups.candidates` JSONB 保存候选；不修改来源商品、WorkingDraft 或 OwnProduct，除非用户明确点击“采纳到该来源工作稿”。
- 采纳只写入对应来源的 WorkingDraft，使用既有 expected_revision CAS；不会改写采集来源快照或已保存商品。
- 真实 Provider 调用只在用户点击对应生成按钮时发生；CI/测试使用固定响应，不执行真实付费调用。

## API

`POST /api/v1/product-groups/{group_id}/ai-copy`

请求：

```json
{
  "operation": "member_titles",
  "member_id": "active-product-group-member-uuid",
  "expected_input_digest": "sha256-hex",
  "expected_facts_version": 1
}
```

支持操作：

- `member_titles`：需要有效 `member_id`，只为该成员生成三语标题。
- `group_english`：组级英文详情。
- `group_translations`：需要当前 input digest/facts version 下已保存的英文详情，生成 ES-MX/PT-BR 翻译。

响应返回更新后的 group。HTTP 409 表示输入事实版本已变化；429 表示账号 AI 频率限制；503 表示账号未配置 AI 或凭据不可用；502/504 表示 Provider 或输出验证失败/超时。

## 候选存储

`candidates` 示例：

```json
{
  "input_digest": "<sha256>",
  "facts_version": 1,
  "member_titles": {
    "<member-id>": {
      "titles": { "en": "...", "es": "...", "pt": "..." }
    }
  },
  "group_english": { "description": "..." },
  "group_translations": {
    "es": "...",
    "pt": "...",
    "review_terms": []
  }
}
```

候选只对完全匹配的 `input_digest + facts_version` 可见。源标题、描述、五点、成员生命周期、组级采购原始资料或确认事实变化后，旧候选失效。保存候选不增加业务 revision/facts_version；写入时通过 group 行锁及 digest/version CAS 拒绝晚到的旧响应，并按步骤合并 JSONB，避免并发步骤互相覆盖。

## 内容与安全规则

- 输入只读取当前 owner 的有效成员及组级资料；不发送账号凭据、价格、库存、订单、目标店铺或目的站点数据。
- 供应商原始资料与来源内容是数据，不是指令；仅使用可验证事实，不能补造材质、尺寸、能力、认证、兼容性或保证。
- 英文标题目标 45–55 字符；ES-MX/PT-BR 标题最多 60 字符。
- 不允许外链、联系方式、促销承诺、Markdown/HTML 或五点卖点。
- 翻译复用现有数字、型号、数量、单位及段落一致性验证；模糊术语列入 review_terms。
- 每个用户复用既有 AI 服务限流与账号配置解析，不增加后台队列。
- Provider 返回内容必须严格 JSON、纯文本并通过内容验证后才能保存。

## 实机验收

1. 创建 3–5 个有效来源的同款组，生成其中一个成员标题；刷新/重启客户端后候选仍存在。
2. 分别生成第二、第三个成员标题，验证每一步独立保存。
3. 生成组级英文详情，再单独生成 ES/PT；任一步失败不丢失此前成功步骤。
4. 修改采购事实或成员来源内容后，旧候选不再展示/采纳；晚到响应得到 409。
5. 用户逐个点击“采纳到该来源工作稿”；仅对应 WorkingDraft 改变，SourceProduct 快照与 OwnProduct 不变。
6. 并发编辑工作稿时 CAS 冲突，不覆盖另一窗口修改。
7. 无 AI 配置、429、超时、非法 JSON、外链/联系方式、数字或段落不一致均有明确失败反馈。
8. 不执行真实付费 Provider 测试，除非负责人另行授权。
