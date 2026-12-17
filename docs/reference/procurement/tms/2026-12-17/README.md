# PUR-01A · TMS 商家端接口参考（临时资料）

- 来源：用户于 2026-12-17 导出的 Apifox TMS 文档。
- [原始在线索引](https://s.apifox.cn/13af442b-528b-42a9-9680-4045e3e1ebff/llms.txt)
- [快速接入](https://s.apifox.cn/13af442b-528b-42a9-9680-4045e3e1ebff/doc-9211870)
- [请求与响应](https://s.apifox.cn/13af442b-528b-42a9-9680-4045e3e1ebff/doc-9211877)
- [消息推送说明](https://s.apifox.cn/13af442b-528b-42a9-9680-4045e3e1ebff/doc-9465397)

本目录仅为采购链路研发临时参考；不是经验证的运行时合同。公开仓库仅保留脱敏结构：OpenAPI 移除 example/examples 和 x-run-in-apifox；Markdown 移除围栏示例。原始导出保留在仓库外，不提交凭据、个人联系方式或真实业务数据。

OpenAPI 3.0.1 含 27 个 path；Markdown 有 25 个 POST 标题。在线索引的消息推送存在共用路径，导出可能覆盖同路径定义；需另行核对订单状态变更、备货单状态变更。OpenAPI servers 为空，尚缺正式域名、签名算法与完整接入说明。平台站点示例未证实美客多支持；不能据此宣布真实授权或代打包 PASS。

原始上传文件 SHA-256：
- 默认模块.openapi.json: eb7bd2d37144f6ee5b99311e0fa4ae06d7a4604b9d589fb7bbd9e207606dacad
- 默认模块.md: 1229b0d15bd034a5f5f5299d1d3f0e0bd7acc65e4fc47dea30e2a923fb17eb3f

状态：PUR-01A PARTIAL。未调用外部业务 API、未修改运行时代码。功能完善且验收后，经负责人批准删除临时参考分支/目录；删除 Git 文件不等同清除历史。


## PUR-01A4-INV / INV-R2 · 只读取证收口（2026-12-18 北京时间）

负责人已批准收口现有取证阶段。子阶段裁决 **CLOSED / PASS_WITH_LIMITATIONS**，不再开启 INV-R3；原始报告 PARTIAL 原样保留。上方 PUR-01A PARTIAL 是历史参考基线，并非本次库存子阶段的裁决。

- 证据：仓库外用户提供的 `PUR-01A4-INV-HXY-REPORT.json` 与 `PUR-01A4-INV-R2-HXY-REPORT.json`；生成 UTC 分别为 2026-12-17T16:48:45.368984+00:00、2026-12-17T16:52:19.357383+00:00。仅登记脱敏检查摘要，不提交原始报告、请求 ID、账户/商品标识或实际库存数量。
- 两轮各 7 次真实 fetch POST，HTTP 200 / business success 14/14；写请求 0。报告记录单并发、间隔 1s、禁重试与重定向。
- R2：账户、仓库及货品/库存列表读取成功；货品与库存列表分页计数完整，仓库列表没有分页 total，跨请求快照一致性未证明。父货品身份、商品分类、库存范围及数量关系 12/12；指定仓+SKU 精确返回单条且身份一致（单样本）。90 天仓库流水 8/8 范围与算术检查通过，2 条外部 SKU 编码为空。
- 真实货品响应未观测到可识别的嵌套 SKU 目录；库存接口提供 goodsId、goodsSkuId、goodsSkuOuterId 与数量。以账号/客户范围内 goodsId 唯一关联父货品，物理库存键 canonical account+warehouseId+goodsSkuId；OuterId 为核验与请求辅助字段，不声明全局唯一。ID 无损兼容 JSON 整数/字符串并保存 TEXT，数量严格非负整数，未知不等于 0。
- 只读适配器不得依赖 skuList，按 availableStockNum 展示，部分/失败不能清零；库存非完整货品 SKU 目录。UNA Seller 实际映射、无库存/未备货 SKU 完整性、跨请求一致性、非零锁定/在途语义、精确订单出库归因、远端原子占用/不足拒绝、提交/回查/防重均未证实。
- 可进入原 PUR-01B1 设计最小增量复审，D1/F 只读查询、人工确认映射及提醒与 D2 写入分别验收。不得以本裁决批准 DDL、实现、生产接线、库存扣减/发货、自动入账、部署或 OTA；不影响其他 PUR-01A 限制项。
