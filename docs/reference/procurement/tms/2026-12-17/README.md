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
