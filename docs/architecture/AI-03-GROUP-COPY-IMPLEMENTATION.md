# AI-03 · 同款组同步 AI 整理实施边界

基线：AI-CORE #163/#165、WB-04 #161。#179 在同款组原页面接入按步操作，沿用现有候选 JSONB 和既有事实变更触发器，不增加迁移。

## 实现合同

1. 复用现有三语标题 Prompt、严格 JSON/文本校验；英语目标 45–55 字符，ES-MX/PT-BR 买家标题各不超过 60 字符（NFC 后 Unicode 字符数）。同款组英文详情专用契约仅 description/missing_facts，拒绝 selling_points；不改变既有 AI-02。翻译复用专用生成式翻译及型号、数量、单位、段落校验，不使用 zh-Hans TranslationService。
2. 在既有 product_groups.candidates JSONB 中按步骤保存候选及输入证明；只使用当前 owner 的 active 成员、采购信息 A、确认事实、来源标题/描述/Bullet Points。成员标题独立，组级英文详情共用；ES/PT 翻译绑定同一次有效英文详情的内容证明。不得以候选结果推断商品事实。优先复用现有 input_digest 与 facts_version/revision，若实际输入新增字段则同步审查 digest 覆盖。
3. 每次明确用户操作只运行一个同步步骤，使用现有 AI-CORE TextGenerator、限流/超时；不增加 Worker、不自动重试付费请求。外呼前取有效输入快照，外呼时不持有数据库事务；写入时事务内校验 owner、当前有效成员、digest、facts_version 及 revision，防止晚响应覆盖新状态。并发冲突需读回，部分失败保留成功候选。英文重新生成后旧翻译失效。无效或过期候选不能采纳；不得覆盖来源快照、已转库商品或其他工作稿。HTTP 的 save 和 adopt 只修改当前组候选，不写采集资料、产品库或工作稿。采用标记确认当前候选，可复制使用；后续再次编辑或生成需重新确认。
4. POST /api/v1/product-groups/{id}/ai-copy 一次处理一个步骤，接收 expected_revision。生成仅在明确操作时调用一次 AI-CORE；保存和采用不调用模型。候选保存在 candidates.ai03，带 input_digest / facts_version；读取旧候选可用于核对，但事实改变后不能采用。相同英文正文也不会自动继承重新生成前的翻译。
5. 按当前有效成员选择标题，组内共享英文与 ES-MX/PT-BR 详情。打开同款组读回进度；较旧或结果待确认时先读回再操作。验收只用模拟 Provider，真实付费调用及实机发布另行授权。

不新建服务、任务表或通用工作流引擎；当前 V1.0 Beta 制品保持不变。代码、隔离验收、发布和生产启用分别记录。
