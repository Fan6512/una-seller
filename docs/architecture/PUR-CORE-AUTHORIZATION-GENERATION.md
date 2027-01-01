# PUR · Core 店铺授权代次（0073 源码 Draft）

状态：**ISOLATED_CANDIDATE / PRODUCTION_HOLD**。基线 main `90f55332`，独立于尚未合并的 HXY 持久读取候选 #388。只给现有 Core 店铺授权行增加稳定代次，以及后续读取协调器可调用的本地无网络核对原语。未增加采购正式表、订单写入、真实外部权限、UI、路由或后台任务。

## 1. 最小合同

`meli_store_connections.procurement_generation` 为非空 UUID，每个连接初次生成。0073 按现有显式 migrations.Apply 顺序一次建立；历史行不补猜任何 HXY 绑定，只获得新代次，旧角色权限、业务信息、订单和采购记录不改变。重放保持已经产生的代次。生产数据库如曾装入 B1A 测试触发器属于异常，不按真实生产兼容迁移；B1A 的一次性 fixture 现使用正式迁移，不再重复安装模拟触发器。

- 真实 OAuth 成功回调即使 owner/seller/marketplaces 相同，也明确产生新代次；保持现有 OAuth state、seller advisory lock、旧连接归属及回调错误裁决，不修改其授权逻辑。
- 绑定 ID、owner、CBT parent、站点映射及其 verified 状态、总运营开关、连接状态、归档/解绑历史任一变化则旋转。移除再恢复映射或关闭再开总运营开关都不是原授权（ABA）。消息/刊登独立开关、显示名、刊登规则/元数据、仅 read-only 保护变化不旋转**读取**代次；仍按既有 `storeSafeRead` 语义允许只读店铺，后续采购写入口必须有独立限制。
- 普通同授权 token 刷新依据现有 owner+refresh_lock CAS，正常领取 lease 不改变绑定；其在途期间禁止创建新采购读 permit。正常成功刷新显式在既有 UPDATE 请求 `procurement_generation=NULL`：它仅是 BEFORE trigger 的瞬时“请求保留”参数，而非可授权、可持久化的值。列始终 NOT NULL。触发器只在 OLD 活 lease、NEW 清锁、完整唯一可信映射、owner/store/seller/status/权限/归档均稳定、成对密文实际变化、新有效期仍未来时保留旧代次。裸写/旧 writer、过期 lease、半套密文、未知清锁、非法 NULL、未核实或多义映射一律旋转，而非猜测旧授权有效。既有刷新 CAS 的条件和业务错误语义不改；不以本地判断覆盖或自动重试外部刷新。
- 采购 in-flight checkpoint 独立地在同一次数据库读确认 store 目前 connected、master operations 开启、未解绑、refresh_lock/lease为空、非过期有效凭据、完整唯一站点/物流/子卖家。包内私有 permit 包含代次和两份密文的 SHA256/expiry（不是平台 token，不序列化、返回客户端、记录日志或持久存储）用于精确比对。普通刷新后仍是同一绑定代次，但旧在途 permit 必须失效。后续真正的批准/派发/发布事务还需绑定订单、采购账号、仓和独立商家映射并在对应锁下核对；该 permit 不授权外部调用。

## 2. 现有路径及前置验收

- `oauth.go` 的成功 UPSERT 和 `refresh.go` 的成功 CAS 是唯一现有新增字段写点。其他现有 Disconnect/Unbind/restore、市场同步、操作设置与旧写路径由同一数据库触发器覆盖。Startup 对已配置 ML 服务显式要求新 schema 和触发器、默认值、NOT NULL、基础表/函数权限完备；不在服务启动时自动迁移，不改旧生产数据库。
- 预期 PG17 隔离测试：实际旧 0072 SQL 数据升级、重放；本地 httptest OAuth 同身份重新授权、并发持有 refresh lease 的晚到刷新、普通刷新、不明/失效刷新、跨 owner、断开、解绑后旧 callback、同 owner 恢复、read-only 及独立策略、站点新增/未修改重查，以及裸写/非法 marker/ABA 多义映射。测试正常 migrations.Apply 不建立采购正式表。源码测试不证明真实运行角色可用、完整生产性能或任何第三方授予的权利。
- HXY #388 隔离批准/绑定候选使用同名 generation；单独合入或一起后续验收时仍需使用真实 Core 代次、订单/人工采购 revision、独立 merchant/shop evidence。既有库存 SKU 映射只读隔离；不得自动迁移旧映射或混用订单读和库存读取额度。

## 3. 发布 HOLD

必须另获负责人批准，在代表性生产备份恢复的 PG17 环境测量 0073 加列锁和业务影响，并以实际 Go API 角色验证触发器、读写和授权/刷新完整链路。全部旧 API/worker 写者先停，再用配套候选迁移并核验新 schema，才允许新二进制；不能混跑之前没有此标记的旧二进制或将其热回滚，尤其不得破坏0071/0072已确认的恢复规则。按原配对备份恢复/前向修复流程处理不确定迁移状态。

本候选不提供真实 merchant/shop 独立授权证据、真实 HXY/1688 认证、独立发送总预算、真实在途撤权和端点权限的联合证明；正式 Core 代次仅解开 R2 的**源码/隔离候选**部分，采购生产接线继续 HOLD。不进行真实外部请求、生产迁移、真实店铺操作、发布构建、部署或合并。
