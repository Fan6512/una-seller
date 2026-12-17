# PUR-01B V1.5 / B1 V0.4 · FINAL-R1 收口及最终业务架构冻结

日期：2026-12-18。裁决：B0 FROZEN_FOR_B1_DESIGN；B1 LOGICAL_CONTRACT_FROZEN / PHYSICAL_CONTRACT_HOLD；IMPLEMENTATION_HOLD。
负责人明确批准“完成 FINAL-R1 后直接冻结 V1.5 / B1 V0.4”。不再增加业务架构版本，不再开展 INV-R3。

## 固定证据

- 联合复审候选：25ad3e245b3af5bdda516c74cce0d33195920140；main：9b210fe4503b77f77fbce005a3e0aea240b896d5。
- 冻结设计精确候选 HEAD：330a60d4a794b2f0acc59a854afdfb916c2150da。此记录后续提交不冒充设计候选 SHA。
- [V1.5 总体架构](https://github.com/Fan6512/una-seller/blob/330a60d4a794b2f0acc59a854afdfb916c2150da/docs/architecture/PUR-01B-PROCUREMENT-FULFILLMENT-ARCHITECTURE.md)，blob d10039fd0a922097f5ac86e02d5c8a9abb0606a8；[B1 V0.4](https://github.com/Fan6512/una-seller/blob/330a60d4a794b2f0acc59a854afdfb916c2150da/docs/architecture/PUR-01B1-DATA-TRANSACTIONS-RECONCILIATION.md)，blob 13748cb4ae3e6301b531a619c8c2e89f4aa2b93d。
- [FINAL-R1 实际增量](https://github.com/Fan6512/una-seller/compare/25ad3e245b3af5bdda516c74cce0d33195920140...330a60d4a794b2f0acc59a854afdfb916c2150da)：两份 Markdown +46/-43。
- [A4-INV 收口归档](https://github.com/Fan6512/una-seller/blob/498a76d53550528032e52a49f00a59b523368d6c/docs/reference/procurement/tms/2026-12-17/README.md)：CLOSED / PASS_WITH_LIMITATIONS，14/14成功、0写入；两份原始报告仍 PARTIAL。历史 V1.2 限定复审记录不改。

## 最终设计复核

| 项 | 裁决 |
|---|---|
| INV-R1 | PASS（设计）：最新 available 与其他未反映占用及本单数量重新核算，刷新不自动改变批准条件 |
| INV-R2 | PASS（设计）：独立执行/占用不随账号、店铺、映射、缓存删除 |
| INV-R3 | PASS（设计）：一般出入库读取有证据；订单精确出库归因与锁定/扣减因果、释放预留仍 HOLD |
| INV-R4 | PASS（设计）：映射 writer 与 permit 共用锁/CAS，许可后变更按未知恢复 |
| INV-R5 | PASS（设计）：原成本行最小来源区分及无采购号候选；列级迁移与旧客户端兼容仍 HOLD |
| INV-R6 / FINAL-R1 | PASS（设计）：V1.5 与 B1 §11 同步真实合同、阶段状态及限制 |

真实合同：D1 不依赖 skuList；父货品资料来自货品接口，仓库 SKU 身份来自库存接口，按账号/客户+goodsId 关联父货品（12/12），物理库存键 canonical account+warehouseId+goodsSkuId，OuterId 为请求/核验辅助，非全局唯一。ID 无损解析整数/字符串为 TEXT；数量非负整数，未知不清零。单仓+SKU 精确查询单样本通过，8条一般流水范围/算术通过，2条 OuterId 为空。未证完整 SKU 目录、非零锁定/在途、UNA Seller 实际映射、跨请求一致性、订单出库归因及远端原子占用。不得将只读通过解释为库存发货通过。

财务维持 pack+pack_added 两项候选及现有成本字段，人工优先，不建账单/WMS/库存会计；正常采购与库存发货共享一次性执行身份，UNKNOWN 不重发或切换来源。F1–F12 设计方向保留；安全、资源、物理约束、实现验证均不因冻结取消。

## 后续分片与批准边界

1. B1A：先完成账户、授权、仓库、SKU 映射、库存缓存的最小物理字段、约束、索引、实际 writer/锁图、资源预算、加密与 fixture；只读/候选写入本地的合同。审查通过后单独批准 D1。
2. D1 / F1：货小易只读适配器、商品匹配及库存提醒；按独立门禁验收，不依赖1688授权或库存发货验证。
3. B1B / D2：后续履约执行、来源互斥、预留、许可、回查、库存成本兼容与模拟验收；真实单笔试点另批。库存成本允许空采购号的受控例外仅是未来新迁移候选，旧成本字段、净额确认 Hash、现有利润算法保持。
4. A4 自然待提交订单、1688授权、真实面单/写入、服务选择、自动费用生效、回调、生产接线与发布仍为独立门禁。禁止将 A4-INV 重开以补这些实现门禁。

本次由同一助手依据精确 Git 候选、实际增量、公开脱敏归档及此前已核对的主线源码执行设计复核与证据同步，并非另一名独立审查者签字，未重读仓库外两份原始库存报告。未运行 CI、DDL、业务代码、真实 API、生产接线、合并、部署或 OTA。冻结只批准业务架构与逻辑合同，不批准实现或上线。
