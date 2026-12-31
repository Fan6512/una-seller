# PUR-01B1A · 货小易只读物理合同 V0.1

2026-12-18 · DESIGN_READY / DDL_NOT_RUN / PRODUCTION_HOLD

依据 [B1 V0.5 §2、§7、§9](https://github.com/Fan6512/una-seller/blob/8900d2f84a39b83ee114334ba3c4e19393dabf08/docs/architecture/PUR-01B1-DATA-TRANSACTIONS-RECONCILIATION.md) 与 [V1.5.1](https://github.com/Fan6512/una-seller/blob/8900d2f84a39b83ee114334ba3c4e19393dabf08/docs/architecture/PUR-01B-PROCUREMENT-FULFILLMENT-ARCHITECTURE.md)，基线 72b844da。直接进入 B1A，未执行上一版专项复审。只读限定货代侧，服务端可在隔离环境维护本地授权、目录、映射和观察。B1B 的执行、预留、费用确认及 D2 不在本片。无生产迁移编号。

## 1. PostgreSQL 17 列与约束

四表均在 app，默认 NOT NULL，? 表示可空。外部 ID 用 text，保留前导零，禁止空白和未证实的大小写折叠。索引键每个外部 ID 最多 128 字节，超限拒绝并报告，禁止截断。时间为 timestamptz，revision 为正 bigint 从 1 递增。所有外键 ON DELETE RESTRICT。账户不外键依赖 users 或店铺，删除前由服务端撤权清密，保留身份防重复登记。无公开角色授权，启用 RLS，后端逐请求校验 owner，禁止信任客户端自报 owner。

### app.procurement_accounts

- id uuid PK，owner_user_id uuid，provider text（本片只接受 hxy），account_name text，base_url text（服务端允许列表），canonical_tenant text?，external_account_id text?。两项身份同空或同有，tenant 必须涵盖已核实客户边界，无法区分客户则禁用。核实后身份及 owner 不可改。
- status text ∈ pending/active/disconnected，encrypted_credentials bytea?，key_id text?，credential_revision bigint，auth_revision bigint，updated_at 时间。密文与 key 同空同有，active 要求身份及密文齐全，disconnected 要求无密文。pending 仅允许隔离鉴权。密文绑定 owner/provider/id，轮换以凭据版本 CAS，撤权与权限变更递增 auth_revision。
- lease_token uuid?，lease_until 时间? 同空同有，sync_epoch bigint 默认 0 非负。仅 active 可持租约。UNIQUE(provider,canonical_tenant,external_account_id) WHERE external_account_id IS NOT NULL，跨 owner 及断开后仍唯一。索引 (owner_user_id,status,id)。同一身份重连复用原行，跨 owner 返回统一冲突。
- 沿用 [0002](../../backend/migrations/0002_meli_store_connections.sql) 当前店铺授权，禁止把 [0011](../../backend/migrations/0011_user_service_credentials.sql) 的 kind 扩展为货代账号。未核实的 AppKey 不能生成正式身份。

### app.procurement_warehouses

account_id uuid FK → procurement_accounts.id，warehouse_id text，name text?，status text ∈ active/disabled，revision bigint，observed_at 时间，auth_revision bigint。PK(account_id,warehouse_id) 支持按账号读取。仅已核实归属的仓可用。部分响应不得停用缺页仓。明确失效或撤权后旧缓存不得作为当前可用量。

### app.warehouse_sku_mapping

id uuid PK，account_id uuid FK → procurement_accounts.id，store_id uuid，parent_seller_id、site_id、logistic_type、child_seller_id、item_id、variant_key 均 text。variant_key 只允许已证单规格 single 或 variation: 加非空官方 ID。拒绝缺行身份、多义变体与仅标题匹配。store_id 为当前连接定位，读取时重验完整授权，重连不能自动继承旧确认。

goods_id、goods_sku_id、spec_summary 均 text，outer_id text?，unit_ratio integer CHECK = 1，unit_cost_cny numeric? CHECK 在 0 至 99999999999999.99 且等于 trunc(value,2)，禁止入列前隐式舍入。仅手工确认，空值表示未知，不写订单。status text ∈ confirmed/invalid，confirmed_by uuid，confirmed_at 时间，revision 和 auth_revision 为 bigint。只保存用户已确认或已失效的映射。确认前按账号客户、goods_id 验证唯一父商品、goodsClass=1、规格及库存返回的 goodsSkuId。

部分唯一索引 (account_id,parent_seller_id,site_id,logistic_type,child_seller_id,item_id,variant_key) WHERE status='confirmed'。同账号换店铺连接须先失效旧行。反查索引 (account_id,goods_sku_id)。仓库不进入映射唯一键。

### app.warehouse_stock_cache

account_id uuid，warehouse_id、goods_sku_id、goods_id 均 text，outer_id、goods_sku_warehouse_id 均 text?。PK(account_id,warehouse_id,goods_sku_id)，前两列复合 FK → procurement_warehouses 主键。按 (account_id,goods_sku_id,warehouse_id) 建跨仓查询索引。禁止以映射 ID 或 OuterId 复制库存。

stock、available、locked、on_way 各 bigint? CHECK 非负，严格解析 JSON 整数，拒绝溢出。observed_at 时间，sync_epoch、auth_revision、warehouse_revision 均为正 bigint，status text ∈ current/stale。current 要求 available 非空。只用 available 判断候选，不加在途、不再减 locked。查询时同时校验父商品、授权版本、仓版本与时效。缺行、过期、版本不符或失败范围显示未知，可单列历史观察时间。零仅来自明确响应。

## 2. 写入路径和锁顺序

| 本地操作 | 事务顺序与失败处理 |
|---|---|
| 绑定、轮换、撤权 | 核对有效 owner → 账户 FOR UPDATE → 版本 CAS。身份并发登记由唯一索引裁决。轮换或撤权同时清租约并递增 epoch。断开清密文并递增授权版本。 |
| 仓库目录 | 账户 → 仓库按 warehouse_id 排序。只对归属、启用状态等实质变化递增仓版本。 |
| 人工确认映射 | 当前店铺连接 FOR UPDATE → 账户 → 映射按 id 排序。重验 parent/child/site/logistic、账户和商品证据版本。旧行失效与新行确认同事务，冲突回滚刷新。 |
| 库存刷新 | 短事务锁账户，按数据库时钟领取空闲或过期租约，epoch 加一。提交确认后释放连接。网络读取结束再锁账户 → 仓库 → 缓存主键升序。校验 token、epoch、未过期、凭据与授权版本、仓版本，拒绝旧轮次。 |
| 列表与提醒 | 单条只读查询按当前 owner 和有效店铺关系连接映射、仓库与缓存。禁止逐单调用货代。 |

禁止持 SQL 锁等待 HTTP。单事务仅处理一个账户。服务端须核对真实撤权、用户删除及店铺断开路径的锁顺序，现有代码尚未接线。提交结果未知按 token/epoch 或映射 ID 回读，禁止盲目重复更新。

同步以单仓为一轮。完整分页后同事务发布，缺席旧行标 stale，禁止补零。超预算、重复页、身份冲突或部分失败时仅将受影响范围标 stale，保留原数量与时间。失租旧任务无权标记。读端对未完成或过期未清的租约保守显示待核实，接管者先将前轮不确定范围失效（范围不可知时整个账号）。精确单 SKU 查询只影响目标键，必须共享租约。没有远端版本证明时 epoch 只代表本地顺序，不能证明远端快照一致或库存已预留。

## 3. D1 隔离预算与边界

仅允许 B1 §9.2 的货品、库存两条 POST 查询。日志查询独立关闭。隔离初值如下，未测生产容量。

| 资源 | 初始上限与超限行为 |
|---|---|
| 调度 | 单实例全局 2 轮，每账号 1 轮，等待全局 8、每账号 1，重复请求合并，满载返回忙。外部写 0。 |
| 分页 | 每轮合计 3 页，每页 100 行，累计解码输入 2 MiB，暂存 8 MiB。串行读取，超限终止。 |
| 时间 | HTTP 每次 3 秒，整轮 15 秒，租约 20 秒，不自动续租或重试。缓存新鲜期暂取 5 分钟，仅用于模拟提醒。 |
| 数据库 | 隔离池最多 2 连接，获取 250 ms，单事务 1 秒含提交预留 250 ms。超时释放连接并回读不确定提交。 |

订单列表无外部请求。无后台常驻 Worker，UNKNOWN 执行回查属 B1B，禁止挪用其容量。只记录耗时、计数和错误类别，禁止保存完整响应及密钥。生产预算、保留期与删除策略未批准。

## 4. PG17 + 模拟货代验收清单

| 编号 | 隔离输入 | 必须断言 |
|---|---|---|
| A01 | 两 owner 并发绑定同身份，断开后再绑定 | 唯一登记，清密，拒绝跨 owner，无身份泄露 |
| A02 | 轮换、断开、店铺更换 child 与在途刷新交错 | 旧结果无法发布，越权不可见 |
| A03 | 同销售键双确认，跨站点同物理 SKU | 单个有效映射，缓存不重复，失效重确认原子化 |
| A04 | 同 OuterId 多 SKU、缺 variation、错误父商品、非 1:1 | 拒绝确认，无伪造关联 |
| A05 | available 为 0、缺失、负数、小数、溢出，locked/onWay 非零 | 零与未知分离，非法输入不发布，锁定不重复扣除 |
| A06 | 缺页、重复页、超限、旧租约晚到、崩溃接管 | 保留历史值，未知不清零，旧轮次不可覆盖新值 |
| A07 | 模拟慢 HTTP、SQL 超时、提交回执丢失 | 网络等待不占连接，预算有界，回读确认 |
| A08 | 订单列表、跨账号同仓同 SKU、过期与禁用仓 | 无外部逐单请求、无串户、无费用或履约写入 |

建表顺序为账户、仓库、映射、缓存。隔离回退先停入口和租约，验证撤权与旧读路径，逆序移除测试库对象。生产禁止按此删除身份登记。以上为设计断言，尚无 PG17 执行结果。

## 5. 隔离实现增量（待 CI 与复审）

- #295 基于 main `de674ed1`。取消先前误加的 0047 候选编号；DDL 位于 `backend/internal/procurement/testdata/b1a_schema.sql`，只由隔离测试显式执行，正常迁移注册表与 main 一致。store_id 保留连接定位而不添加 Core 外键，避免新扩展阻止旧店铺删除；现有授权仍须逐次核验。
- 本轮增加 AES-256-GCM/AAD 凭据封装、统一身份冲突、映射单调版本、无损小数约束、单轮租约提交消费及弃置轮次失效。账户级租约不允许读取当前可用量，发布完成后原子清租约。现有账户身份仍需实际 D1 外部证明，不能把测试布尔标识当运行时授权。
- A01–A08 不是已经通过的验收证据：当前只覆盖部分本地持久化断言。完整商品证据、精确 SKU 刷新、目录轮次 fencing、连接池预算/提交未知回读、真实 Core 撤权接线和 D1 模拟 HTTP 尚待实现或专项验证。不得据本提交解锁 D1 生产、B1B 或 D2。

- 第三轮 CI `50260911779` 的 Go 格式已通过，Vet 因映射 QueryRow 缺 Scan 失败；本轮补 Scan 并从初始四表 DDL 重建候选文件，移除重复 SQL，新增正常迁移不创建采购表的回归断言。实际 PG17 执行结果仍待新 HEAD CI。

## 6. A01–A08 集中整改增量（待新 HEAD CI）

基线 CI `50296169991` PASS；采购包实际执行 0.494s。新候选保留隔离 DDL、原 CI 门禁及四表模型。增加同 owner 重连定位、目录租约 fencing、映射 ID+revision CAS、内部结构化商品证据与授权版本、严格库存 JSON 整数解析、精确 SKU 发布范围、父商品冲突保护、事务获取/提交预算及 token/映射 ID 回读、单条映射库存联合查询和 5 分钟上限。内部 evidence 不是外部签名证明，尚需 D1 真实适配器输入及模拟 HTTP 证据；现有普通账号激活仍须 D1 身份核实。未新增生产入口。

未完成/不宣称 PASS：A01/A03 多轮并发压力和跨站点去重（新增双并发基础用例）、A02 真实 Core 授权变更/撤权接线、A06 分页和预算的模拟货代故障、A07 提交回执丢失注入及发布结果回读、A08 完整订单投影与跨账号同仓同 SKU 专项（新增映射 owner/child/过期/禁用仓测试）。新接口和测试均须精确 HEAD CI、后续独立复审。

本轮亦加入两 owner 同时绑定、同销售键双确认、目录旧 token 拒绝、精确 SKU 失败不影响另一 SKU、店铺 child 移除、过期/禁用仓、池满 250ms 获取超时等 PG17 断言；仍非 CI PASS。A07 的提交结果未知仅返回原 token/ID 的 readback 原语，尚未注入真实断连或提供库存发布的确定收据。未执行真实货代请求。

## 7. 故障注入与跨域补充候选（待执行）

新增隔离 normalizedStockPage 读取边界（非货小易真实响应合同），覆盖缺页、重复页/SKU、3 页/2 MiB 输入限制、非法数量；PG17 测试通过本地 httptest 延迟第二页核验网络期间无连接占用、部分失败保留历史。四表仍不入正式迁移，账户增加单条 last_sync_receipt，原子记录 token/epoch/auth/仓/SKU/结果；旧收据被覆盖或授权变更时保守 UNKNOWN，不盲重试。真实 PG17 COMMIT 后模拟应用层回执丢失并回读，非网络代理断连试验。补跨站点共享物理 SKU、独立账号同仓同 SKU 不串量断言。新增证据均待精确 HEAD CI；8 MiB 暂存实际内存测量、真实 Core 撤权/订单接线、D1 商品/库存真实适配器、网络级提交丢包及更广泛压力实验仍未执行。未授权生产迁移和外部写入。

## 8. 最终收口候选（待精确 HEAD CI）

前一候选 `6ea58e97` 的 CI `50436006819` PASS，Core 实际 `go test -p 1 -count=1 ./...`，采购包 1.320s；隔离 PG17、模拟慢 HTTP、失去应用回执及跨域回归均在该包执行。新候选补凭据版本显式租约/收据 fencing，映射父商品冲突拒绝，重复 JSON 字段拒绝，数据库锁/语句超时及轮换交错专项。CI Core 在保留全部既有门禁的基础上追加采购专项逐用例日志及 A01–A08 标记核对。此前 PASS 不替代本候选证据。

范围裁决：本 PR 只验收未接线的本地四表与归一化模拟读取，不允许真实 Core/货代 API/订单入口生产接线。真实 D1 身份与商品证据、全局调度/等待队列、真实响应解码和内存预算实测、Core 撤权和订单投影属于 B1A+D1 联合退出门禁。提交回执实验仅模拟真实 COMMIT 后应用回执丢失，不声称网络层丢包。待独立复审裁决这些限制是否阻断隔离合并，禁止将其视为生产 PASS。

## 9. R1 最小整改 / R2 联合阻断

前一精确 HEAD ee7cac40 的 CI 50437185567 PASS，采购专项 4/4 顶层、12/12 分页、零跳过。R1 将剩余账号写入、查询及回执读取统一接入 beginBounded（250ms 获取、1s 事务、700ms SQL、写入 commitBounded 预留 250ms）；读取以 rollback 结束，写入提交不确定仍返回 UNKNOWN，不盲重试。新增 11 条池耗尽路径断言，待新 HEAD CI。R2 明确为 B1A+D1 联合退出硬阻断：同连接撤权再授权必须具备 Core 授权代际 fencing，旧映射不可自动恢复，必须实际测试后才允许生产接线。此次不修改 Core、DDL、D1、B1B、D2 或 CI 工作流。独立复审仍须完成。

## 10. R2 · Core 授权代次隔离源码候选（2026-12-30）

[0073 Core 代次合同](PUR-CORE-AUTHORIZATION-GENERATION.md) 提供真实 Core 字段/触发器及 OAuth、refresh 最小接线，隔离夹具不再重复安装原模拟 trigger；没有建立正式采购四表或 HXY/1688 入口。R2 的源码及合成验收不代表生产合流完成，仍须真实运行角色、实际授权与版本切换验收，B1A+D1 生产退出与 B1B/D2 写入 HOLD。
