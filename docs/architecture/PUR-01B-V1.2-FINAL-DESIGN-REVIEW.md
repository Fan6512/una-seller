# PUR-01B V1.2 最终设计复审及 B0 冻结记录

裁决：B0_DESIGN_SCOPED_PASS / FROZEN_FOR_B1_DESIGN / IMPLEMENTATION_HOLD。
精确设计 HEAD：860d951e7b8850847d77f0bc38151c7a1e571c61；设计 blob 645ebd65fa7207e7f236d94b13ea38511790ec26。
main：9b210fe4503b77f77fbce005a3e0aea240b896d5；V1.1→V1.2 实际1个 Markdown +51/-11。此记录固定上述候选，不把后续文档提交冒充已复审 HEAD。原文中的待复审状态是历史候选状态，本记录为其后续裁决。依据负责人同意按“归档→V1.2→复审→冻结→B1”路线推进，冻结仅限后续 B1 设计；不是实现或上线批准。

## 证据

- [V1.2](https://github.com/Fan6512/una-seller/blob/860d951e7b8850847d77f0bc38151c7a1e571c61/docs/architecture/PUR-01B-PROCUREMENT-FULFILLMENT-ARCHITECTURE.md)；[实际增量](https://github.com/Fan6512/una-seller/compare/5348a9a28ea7fd9a2e8f5492f440e6cfc147f797...860d951e7b8850847d77f0bc38151c7a1e571c61)。
- [A4-SVC](https://github.com/Fan6512/una-seller/blob/dba7b44cf111c1506696e7f5a657b6b1abe60cc6/docs/reference/procurement/tms/2026-12-17/PUR-01A4-SVC-HXY-REPORT.public.json)、[R2](https://github.com/Fan6512/una-seller/blob/b471ac42145423aa16d708ef3476cb07775e2f8e/docs/reference/procurement/tms/2026-12-17/PUR-01A4-SVC-R2-HXY-REPORT.public.json) 均 PARTIAL；R2 103行、93/10、三个 MATCH_YUAN 与报告一致；无币种/独立流水 ID，快照一致性及正式费用归属均未确认。
- main 实际核对：0002 store parent seller 全局 UNIQUE，marketplaces JSON child mapping；0004 orders→store、0005 purchase→orders 均 ON DELETE CASCADE；0005 人工 cost numeric(14,2)、完整复合键；0025/0026 packing_cost_cny 位于 meli_orders、允许 NULL/显式0，现有两类确认合同；0011 凭据表 kind 仅 ai/translation、主键 owner/kind，不适合直接复用为多账号货代凭据表。migrations.go 登记至0046（缺号0037不回填）。
- 实际源码 order_purchase.go:100–135 锁与 CAS；orders.go:471–475、951–962 作用域与采购 JOIN；OrderLine 的 ElementID 可缺失，ItemID/VariationID/数量不自动视为供应商行唯一 ID；order_expected_profit_runtime.go:17–64、246–301 与 order_actual_profit.go:18–38、154–176，预计和实际 revision 不同；operations_sales.go:99–101 复用预计利润 fields/joins；order_search.go 采购 JOIN。保留旧运行路径。
- 当前开放 #287/#288/#289/#290/#293、#283、#278/#279 等涉及基础设施或发布。此次两个文档不改这些运行时/CI；B1 实施前须刷新冲突清单，尤其 #289 seller alias/auth revision 尚非主线合同，不能提前依赖。

## F1–F12 复审矩阵

| 项 | 设计裁决 | B1/实现硬门禁 |
|---|---|---|
| F1 | PASS | 独立稳定 execution、相交单元冲突声明；不随本地 store 重建或 FK cascade 清除；共享/未知阻断 |
| F2 | PASS | 不可逆许可 CAS、仅原 CAS 确认者一次发送；UNKNOWN 恢复只读；权威无副作用证据缺失不解锁 |
| F3 | PASS | approval 绑定实质字段、期限、来源与允许自动补运单范围；撤权竞态不宣称消除 |
| F4 | PASS | 确定性锁序+同事务数量守恒；手工运单 P0 不伪造1688采购行；UNKNOWN不释放 |
| F5 | PASS | M0–M4 分段且单一权威写入；旧接口不可表示 N:M 时拒绝写；回退不删除历史 |
| F6 | PASS | 同一经济事项报价/明细/扣费只计一次；人工优先；快照候选不直接生效 |
| F7 | PASS | canonical account 与凭据分离；跨主冲突拒绝且不泄露；重绑不解锁 |
| F8 | PASS | 分页数量与一致性分别判定；空读不证明未提交或零费用；归因与履约事实分离 |
| F9 | PASS | 有界资源与阶段分离；具体参数、基准及隔离实测后冻结，不提前承诺性能 |
| F10 | PASS | 最小私有证据及清理保护；B1 定义容量/留存及删除授权 |
| F11 | PASS | 独立只读/执行/试点/自动/费用/回调门禁，试点不需先开常规 Worker |
| F12 | PASS | pack+pack_added；实际历史服务读取非空、现目录为空，不混同；元候选/精确十进制、实际费用去重门禁保留 |

新增审查重点：现有 store/order/purchase 级联路径不能作为安全 claim 的生命周期；不能直接把 store.updated_at 视为授权 revision；现有预计利润 revision 不含采购成本版本、实际利润 revision 含旧采购行及汇率，B1 统一投影切换时需分别兼容而非修改净额证据语义。无稳定流水 ID 的分类快照只用于候选；需要供应商权威完整性/冲正合同或独立稳定流水键及全部归属证明，才可讨论自动入账。

## 阶段边界

本次为同一助手重新读取精确候选、实际差异及源码后的设计复核，非另一名审查者的独立签字；不声称运行测试或生产验收。允许 B1 编写精确 schema/事务/授权/对账及兼容迁移文档。B1 必须复审并单独批准后才实施；物理迁移编号、最终资源预算、密钥运行方案和全部 writer 枚举仍待完成。A4 前置身份、真实代打包与面单、有服务试点、1688授权、回调、费用完整性/冲正/自动入账均 HOLD。未合并、未部署、未启用 Worker、未运行生产迁移、未发起任何新的真实货代请求、未改功能台账。设计冻结不等于真实合同全部 PASS。
