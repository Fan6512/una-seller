# 信息中心 · 第一阶段观察和通知边界

## 接口和数据

- `GET /api/v1/stores/information` 仅读取当前登录 owner 的本地店铺授权、经营核实状态、站点映射状态、已授权范围内的当前刊登同步 failed/needs_review 任务及最后官方观察快照。不自动访问平台，不读取售前售后正文。任务最多返回 500 个，超过时显式标记截断。
- `POST /api/v1/stores/{id}/information/refresh` 是用户点击单店核实信息。最多 5 次官方 GET，25 秒共享总时限；复用订单读取 pacing/cooldown、每店 CBT 读取 lease、精确 owner/token/expiry/映射/lease 逐次派发前核验及末端 CAS。停用店、错误授权、授权漂移、过期及锁占用一律拦截，不续签、不重放；只读保护允许这些只读平台观察。
- `0058_store_information.sql` 私有 RLS 单表，每 owner/store 最多一个快照，绑定父子授权范围 hash。仅保存脱敏后的展示数据。范围变化时旧快照不显示；错误/缺失观察保留上次已核实记录和原时间戳，并标记本次未核实。额度和信誉的首次完整观察是基线，信誉等级缺失/null/未知不能清除上一确认等级或时间戳，额度 0 为不限额而非缺项；后续只记录最近已确认的 quota/level 变化，一站点×物流×指标一条，重复值不新增变化记录。
- 官方公告每次仅请求首 20 条（total/截断明确）。ID 在单店结果中去重且互相矛盾的重复 ID 不接收；剥除标签、限制长度、控制字符归一化；不返回 actions、链接或原始响应。React 只渲染 text node，不执行 HTML、不打开通知中的 URL。
- `status.list.allow=false` 只展示平台暂停刊登，`status.sell.allow=false` 只展示平台限制销售；字段未知及401/403都不推断封店或永久处罚。原始站点状态与两个能力分别显示。MPE仅秘鲁名称映射；本功能不修改刊登支持名单、店铺四开关或授权映射。
- 联合候选中 `OperationsInformationPanel` 由运营页面父组件共享一个本地读取/逐店核实状态，普通视图和大屏不重复请求；接受 `storeId/siteId` 及现有桌面 updater 的只读 `availableVersion`，只有真实已检测出的新版才展示，不另发更新网络请求或发起 OTA。

## 官方依据

- [Communications](https://global-selling.mercadolibre.com/devsite/en_us/support-for-integrators/seller-news)：每个卖家 token 的 `GET /communications/notices?limit=20&offset=0`，仅当前有效消息。公告源仍待真实 CBT 响应验收。
- [Moderations](https://global-selling.mercadolibre.com/devsite/manage-sales-global-selling/moderations-gs)：账户经营状态、刊登限制与销售状态分开；本地授权错误不是平台禁用证据。
- [Manage users](https://global-selling.mercadolibre.com/devsite/manage-users-global-selling)：`GET /marketplace/users/{ID}` 子站点映射，只读投影，不自动扩授权；新增组合仅对当前已知 remote/fulfillment/fulfilment 类型显示新增待核实，未知或异常物流类型一律显示映射待核实。与 #347 组合时保持其实际同步授权门禁和本信息中心保守提示，不引入未经验证的经营支持。
- [Seller reputation](https://global-selling.mercadolibre.com/devsite/seller-reputation-global-selling) 和 [Global listing validations](https://global-selling.mercadolibre.com/devsite/en_us/validations-cbt/global-listing)：复用既有 #317 信誉及 CAP 归一化和精确子账号匹配。
- [Authentication and authorization](https://global-selling.mercadolibre.com/devsite/authentication-and-authorization-global-selling)：正常访问令牌到期与授权异常不同。

## 明确保留

本切片没有新的定时任务或 Worker，也未接入真实经营提醒推送；官方信息目前按单店显式刷新，本地已有系统任务状态进入页面时读取。UNA Seller 自身的功能升级公告仍需可信发布元数据来源；不能从版本号推断升级内容。新版提示仅由 App 已有 updater 的只读状态触发。0057→0058 专项发布候选迁移演练已接入现有 `release-candidate-backend.yml`（PG17.11、精确候选二进制、仅隔离 synthetic_0057 库）。核对旧两 owner/store 业务、定价、标题偏好及 worker-off 行，升级后新表初始为空；验证列/主键/复合外键/索引、ACL/RLS、错误输入拒绝和事务内级联回滚，二次迁移比较 schema 与旧新行。此处是待执行合同，本机 PG17 NOT RUN，旧0057演练不代表0058证据；生产升级仍独立审批。真实商家公告响应、生产迁移/部署、平台业务验收、Windows 原生 GUI 均 NOT RUN。
