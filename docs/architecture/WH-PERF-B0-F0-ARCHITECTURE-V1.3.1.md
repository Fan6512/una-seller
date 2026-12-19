# WH-PERF-B0 / PERF-F0 · 联合架构设计 V1.3.1

> 2026-12-18 | 正式设计送审稿（DESIGN_REVIEW_REQUIRED / IMPLEMENTATION_HOLD / STABILITY_HOLD）
>
> 固定源码 main：9b210fe4503b77f77fbce005a3e0aea240b896d5。本文是完整的联合契约修订候选，保留 V1.2 原件与历史失败。只有主要独立审核者复核、未决设计项收口及负责人明确批准后，本文才成为冻结实施依据。本文不是运行时已实现或通过验收的声明。
>
> 关联 #286 / #287 / #288 / #289 / #290 / #292。#292 是唯一总体裁决记录。纯文档候选；禁止合并、运行时改动、迁移、生产接线、启用 Worker、平台请求或 R3 合成调参的自动授权。

## 1. 决策背景、证据等级与适用范围

### 1.1 依据和优先级

1. [V1.2 已合并基础设计](https://github.com/Fan6512/una-seller/blob/9b210fe4503b77f77fbce005a3e0aea240b896d5/docs/architecture/WH-PERF-B0-F0-ARCHITECTURE.md)：保留 D01–D13、R01–R07、安全及发布边界；本文显式修订处优先，未修订约束继续适用，不隐式删除。
2. [V1.3 初始 ADR](https://github.com/Fan6512/una-seller/issues/292#issuecomment-7813432413)、[本助手反例复审](https://github.com/Fan6512/una-seller/issues/292#issuecomment-7813556802)。
3. 负责人提交的第一份独立审核报告（2026-12-18，固定 main，8 P0 / 8 P1 / 6 P2，HOLD）：主设计依据。其 §8 唯一推荐架构、§10.2 阶段0–7、§12 六项强制输入为本版结构基础。
4. 第二份审核（5 P0 / 5 P1 / 4 P2，HOLD）：补充资源、角色、刷新与简化反例；[43 项归并 C1–C8](https://github.com/Fan6512/una-seller/issues/292#issuecomment-7815367016)；[负责人选择第一份主导后的取舍](https://github.com/Fan6512/una-seller/issues/292#issuecomment-7815477627)优先于归并中的冲突建议。两份报告由负责人提供，作者模型身份未另行认证。本版不冒充外部审核者已批准。
5. [R2.5 实际失败及170 CSV复算](https://github.com/Fan6512/una-seller/issues/292#issuecomment-7813283319)。所有历史有效失败保留，不能以新绿灯删除或追认 ACK。

### 1.2 精确研究锚点

| 对象 | SHA | 限定结论 |
|---|---|---|
| main | 9b210fe4503b77f77fbce005a3e0aea240b896d5 | 本轮读取基线 |
| #287 | ff00dfc7ee78ef18b4c6a1413e665fa043d71809 | R02/R06 隔离原语冻结，联合退出 HOLD |
| #288 | 964dfa8c3c8add47b3c173cd0cf59aeeba53efbf | Worker 研究/诊断，Draft |
| #289 | 6215dc22028bccef1b7a8e0edf81ca11af4ee825 | C2 隔离研究，Draft |
| #290 | 30dfc9d666f1cae376531e67489f3bb07b04edfd | F3A 调用成本审计，Draft |
| #292 R2.5 | b74e8c396e24faff4a1a5a3ad1f6ed8b34549ff6 | 最终合成 FAIL，优化窗口关闭 |

固定 main 的 receiver.go、postgres.go、replay.go、worker.go、compensation.go、discovery.go、main.go、collections/store.go、meli/order_coordination.go、meli/orders.go、meli/refresh.go 为设计证据。实际 writer/最终 schema/角色仍须在 #289 和 B1B 全量盘点，不能用七个文件代替完整证明。

- [R2 隔离实验](https://github.com/Fan6512/una-seller/actions/runs/50098220183)：1600正式+160预热；控制SQL 5→3，slot P50 2.354600→2.133553ms；最大慢COMMIT保留。单条收益不是吞吐证明。
- [R2.5](https://github.com/Fan6512/una-seller/actions/runs/50102504587)：每臂24000前台，Control/R1/Compact拒绝621/655/650、冷45/48/46、正常UNKNOWN=0；双seed aggregate失败，29291 hot95/pure两桶P99失败。360混合后台均被水位拒绝，48/48合法页是独立eligible实验，不证明长期混合公平。
- [#287 原 C8](https://github.com/Fan6512/una-seller/actions/runs/50039206557/job/154256669539) 192请求8 unresolved；[配对诊断](https://github.com/Fan6512/una-seller/actions/runs/50067232687/job/154353056410) 1536请求4 UNKNOWN（2 present_without_ack、2 absent_at_fence）；[#288 open_r500](https://github.com/Fan6512/una-seller/actions/runs/50005878829/job/154143125985) 第三轮1000请求5 unresolved；历史 uniform_100 失败也保留。均为隔离真实代码路径，不是生产流量或唯一根因证明。
- 源码 collections/store.go 的 MaxConns=3；既有专项使用4实验连接；运行中生产实例及总实例数尚未重新取证。orderGET 当前在共享事务中执行 pacing/HTTP，单应用 gate 和 advisory try-lock 不支持“三个同应用 GET 必然同时持协调锁”的推断；一笔慢协调事务叠加其他业务仍可能耗尽连接。未证实生产事故。
- 设计反例是可构造风险，未运行新增并发实验、故障或长稳。隔离测试 PASS 不代表真实 writer、迁移、RLS、容量或多进程 PASS。

## 2. 唯一目标架构与不变约束

采用现有 Go 集成式 Core + 八槽内简单有界执行调度 + PostgreSQL 17 单阶段原子准入 + 精确分片容量；继续普通表，持久事实只有数据库。拒绝提前 ACK、异步裸写、无界缓冲、独立 Receipt Journal/Promotion、Redis/Kafka、强制微批、微服务、复杂分区、自动弹性调拨及 R3。除非另作证据驱动 ADR，不增加现有入口槽或连接总预算。

```mermaid
flowchart TD
  W[Webhook / 私有入口] --> H[绝对期限 / 八生命周期槽]
  H --> S[有界执行调度 / 非授权提示]
  B[Replay / Discovery / Compensation] --> P[有界后台执行资格]
  S --> P
  P --> T[PG17 原子事务]
  T --> V[Writer fence / Operation / Alias / Scope]
  V --> J[Receipt / Resource / Job / FK / 本地业务准备]
  J --> A[App32 栅栏 / 分片精确账本 / Proof]
  A --> C[最终 CAS / 同步 COMMIT]
  C --> Y[确认提交 / 期限内成功响应尝试]
  C --> U[非成功响应 / UNKNOWN 独立核验]
  C --> Q[持久任务]
  Q --> K[Claim 确认 / Lease]
  K --> G[API 资格 / 外部 GET]
  G --> F[重新授权 / 业务版本 / Apply Retry Terminal]
  F --> T
```

不可变约束：
- 可信代理来源校验后注入私有 ingress token（非平台签名）；现有 allowlist、Application、资源路径、16KiB、ID 字符串精确解析、禁用主题拒绝及授权错误语义不降级。未知/歧义 scope fail closed；已知暂不可用可重试；不得扩大 topic admission。
- Receipt、Job/generation、实际容量 delta、必要 proof 同一事务。重复只确认已合法且仍有效的收据，不新增 generation/额度。已确认事件不因容量、迁移或清理丢失。
- 400ms 本地 Handler 绝对预算；8 槽覆盖完整生命周期；同步提交确认后才可尝试200。网络实际到达不可由 WriteHeader 证明。旧 503 不因回查而改写。
- 7d 官方/missed_feed、2h compensation/discovery、30d dead 保留及必要 proof 的恢复窗。外部读取只是通知 hint 后的业务校验；授权、业务版本、lease、token、incarnation 共同保护投影。
- Application 32 为后台准入水位，不是实时全局硬 cap。保留原精确序列化语义及来源差异；不以最终一致近似数放行。
- 所有真实 writer 使用同一版本、锁序、账本及恢复合同。未验证旧新兼容时禁止混跑。
- 现有订单 Coordinator 为显式兼容例外，资源成本纳入真实混合验收；在 F3B 安全替代前不移除。例外不是目标允许持 DB 事务跨 HTTP 的常态。

## 3. C1/C3 · 有界接收、调度与共享连接资源

### 3.1 执行资格与调度边界

入口验证开始时建立唯一 deadline；先做固定开销 method/ingress 校验及有界槽获取，非法/无槽快速拒绝。占槽后才读 Body。所有 parse、wait、db、commit、response 名额之和 <=8；无额外隐藏等待区，不能提前释放槽再排 DB。解析成功的请求在同一槽内等待执行资格，不再获取新的生命周期名额。取消或拒绝终止本次请求，不将内存排队当持久化。

调度只提供性能提示，不提供授权、容量、全局公平或 ACK 权威：
- Application 与受校验格式的原始 alias/resource 提供粗粒度提示；仅已有可信但可过期的 canonical hint 时才细分同一资源争用。两个 child 指向同一 job 的可能性必须保留，提示缺失走普通有界通道，不新增每事件强制 DB 预查或永久未知 alias 记录。
- 已知明显冲突尽量同域单执行者，不同可执行请求采用轮转/年龄；同一域等待时不占工作连接。Owner 优先仅基于可信映射提示且不作为硬授权/账本判定；不承诺无条件零冷域拒绝。已进入持久化事务的请求不可抢占。禁止固定 C1/C2 合成硬保留、复杂自适应、DRR 及额外队列。
- 全部授权、真实资源争用、余额、Epoch、cooldown 在 DB 事务最终检查；本地 hint 错误不允许错误写入。实际域漂移或 try-lock 失败先 rollback/释放连接和资格，才可在原期限内有限重新调度；不得持一域锁再等待另一域本地资格。首版候选为一次有界重路由上限，具体预算在阶段0签核；若剩余预算不足明确拒绝。
- 本地调度不能证明跨实例公平；App32 后台跨实例协议见 §6。所有执行资格、等待区及拒绝原因可观测。

### 3.2 连接总预算与现有 Coordinator

将资源保护定义为全调用者的执行资格，而非仅通知模块的 semaphore。阶段1/2 盘点 HTTP API、Worker、Replay、Discovery、Compensation、OAuth/Refresh、清理、统计、Recovery、order coordination、其他模块及 CLI 的 Acquire/Begin/QueryRow 生命周期，包括事务清理及连接复用。固定总预算下明确各类最大并行占用、前台保障、后台可执行窗口、跨实例总量与故障保留；不可证明覆盖的调用者视为未受控占用，不宣称硬隔离。物理 pool 拆分及生产配置并非本版批准事项。

每次工作连接只在已获执行资格时 Acquire；数据库 try/bounded lock、statement/lock timeout 与剩余绝对预算共同约束。失败释放所有资源再重调度。禁止在事务/工作连接内 sleep、等待本地队列或外部 GET（现有 order coordinator 兼容例外除外）。

保留现有 orderGET coordinator 直到 F3B 验收；在阶段4 用同一总连接预算施加真实 ERP/Worker/后台/维护及模拟慢 HTTP，计入该长事务的占用，前台与通知性能、安全和资源保障同时通过才可退出。若不能通过，阶段4 HOLD，向负责人提出一次明确的最小 F3B 依赖调整：优先经验证的短事务持久 permit/在途权威，或经批准的固定总预算内物理隔离。不得无证明放开原共享限流、扩大连接数或靠 TTL 重新发在途 GET。F3A #290 只读提供拓扑、物理调用数及成本；真实额度 UNKNOWN 不提高流量。

阶段0须冻结调度窗口、连接预算/保留的计算方式和混合负载退出指标；阶段4实际验证。历史4连接实验原样回归，源码3连接及实际生产拓扑另列，不混用。若不可在原预算达到目标，明确 HOLD 而非改门禁。

## 4. C3 · 规范身份、授权及凭证隔离

保持既有 receipt 和 active job 唯一身份语义：
- Receipt = store_id, owner_user_id, application_id, notification_user_id, topic, resource_id, event_key。官方 ID 优先 hash；缺失 ID 使用原 received 时间 hash。Source/parent/time 不随意加入唯一键。
- Active resource/job = store_id, owner_user_id, parent_seller_id, application_id, topic, resource_id；child 不是 job 身份。历史 dead 不占 active 唯一键，incarnation 另设不可复用身份。
- 调度 hint、Receipt identity、Resource identity、Ledger bucket 不可互换；稳定资源 guard 在不同 incarnation 间仍互斥；历史行释放使用原 bucket/epoch/归属。
- 保留官方 webhook/missed-feed 相同事件去重；compensation/discovery key namespace 隔离、Discovery 仍按现有2h来源保留。短窗收据与长窗异常碰撞不可悄然 ACK，隔离并另行兼容裁决。

#289 合同：
1. 规范化 alias→scope 映射与稳定索引，保留现 resolveScope 全局 seller alias 搜索范围（不可提前按 owner/app 缩窄歧义），同 store parent/child 重合去重；零候选/多 store 候选拒绝。定义 numeric/string 标准化、parent/child/site/logistic 的精确来源；未知 alias 不建永久 bucket。
2. Alias guard 读共享、写排他，包括不存在 alias。old/new/parent alias 全集排序并去重，OAuth 创建/重连/解绑、Refresh 状态、删除/管理员/迁移全部 Writer 合作。DB 权威解析与修订号读取在共享 guard 后新语句执行；最终候选数和授权状态复验。事务级 advisory key 采用受控命名空间、稳定复合键编码；碰撞只能导致额外互斥，不得用 hash 替代实际 identity 检查。
3. 不可复用 auth_revision/授权世代：撤销、重连、映射、权限/可用状态变更具有可验证的版本语义，旧世代 GET/Apply 不得写入新世代。普通 token 轮换不任意重置世代；若变化影响授权必须同步推进。GET 前、完成/重试/业务投影前重验实际 scope/revision；回查持久证据不得将旧授权重新授予请求。
4. 优先把 scope 权威与 token ciphertext/refresh lease 存储分离（或经证明的等价锁隔离）。保留现一用 refresh token、lease fencing、refresh_unknown 禁止盲重试和旧 lease 不覆盖新授权。跨 scope/credential 更新使用明确全序与同事务授权变更，普通轮换不持 scope 排他锁跨 HTTP。实际父行/FK 及触发器锁一并纳入矩阵。
5. DB 强制角色/权限边界见 §10。不能只依赖调用者自报 owner、version 或缓存。RLS 实际策略/owner/BYPASSRLS 负控须实测。

验收：alias phantom、交换、重复 parent/child、跨 owner 同 resource、冷启动/无提示、撤销→同 store 重连 ABA、旧 token/旧 revision、Refresh/解绑、删除 FK、RLS/角色与旧二进制。#289 不独立切换生产 schema；先共享矩阵再实现，消除 D1 等 C2 的循环依赖。

## 5. C4 · 精确分片容量、终止与恢复保障

### 5.1 唯一事实与不变量

采用静态预建的有限 bucket、明确 app/class/owner 归属、资源稳定映射和不可复用 budget epoch；普通 PostgreSQL 表。初期不自动调拨、不在每请求写全局 app/class/owner 行，不在热路径 OFFSET/全局 COUNT 或 SUM 所有 bucket。Owner/Core floor 采用净保障，不重复计同一份保留。使用 A、D 两份精确事实；E= A+D 推导，不再维护第三份同义 Used。每桶：
- 0 <= R_o <= limit_o，0 <= R_c <= limit_c；R_o+R_c 全局不得超过原收据上界20000。
- 0 <= A <= active_limit，A+D <= terminal_envelope；全局 jobs 总上界保留原20000（A/D 之和），不因重新分片提高原硬容量。
- O_used + O_normal_reserved + O_recovery_reserved <= O_limit；分类预留互斥，不能重复算同一份义务。
- 对每独立资源 k：sum(allocated[b,k])+unallocated[k]=global_limit[k]；同一 escrow 纳入 sum 后不再重复累加。所有适用 owner/class/global 限制从局部分配守恒推导；真实共享桶必须证明 owner 上界与历史归属，首版默认显式归属而非任意 shared。
- 账本与实体实际 delta 同事务，失败归零；精确对账在同一栅栏快照；不以异步修账实现正确性。发现偏差停止受影响写入、保留证据、栅栏核对后才恢复。

配置 header/epoch 的共享保护与实际资源更新分离；低频配置调拨/退役排他。A、D 在同一可原子检查 envelope 的账本记录或经证明的等价锁内更新；receipt/Proof 可独立资源行但所有适用行固定全序。禁止把 R06 fixture 的 bucket header FOR UPDATE 照搬每操作造成无必要串行；不能无证明弱化锁。先比较同桶跨资源/同资源、跨桶、owner 多桶、慢 COMMIT 传播。固定额度空闲拒绝允许但须计量、告警，保留低频人工授权调整；禁止回收已用额度或在途恢复保障、自动 reshuffle。

R_o/R_c 分配、A floor、envelope、O 硬上界/恢复最长窗口、有效 app/bucket 数、onboarding 和安全人工调拨矩阵是 B1B 必须交付的数值/公式与约束。本文不将 #287 合成28、floor3、100tick 或实验预算用作生产参数；在未明确实际额度且通过初始化对账前不得激活。

### 5.2 Delta 矩阵（全部真实 Writer）

| 操作 | R_o/R_c | A | D | O 与恢复义务 |
|---|---:|---:|---:|---|
| 合法重复 | 0 | 0 | 0 | 不新增；原proof仍按期限 |
| 新收据合并当前active | +1对应来源 | 0 | 0 | 保留已有义务；generation+1 |
| 新收据+新活动资源 | +1 | +1 | 0 | 原子预留必要恢复/终止保障 |
| 有历史dead且合法新episode | +1 | +1 | 0 | 新incarnation，保留历史义务 |
| Claim | 0 | 0 | 0 | 当轮最坏分支原子预留，未确认不GET |
| Retry/冷却/过期重排 | 0 | 0 | 0 | reserved→used、释放未用、保留恢复 |
| Superseded/旧gen完成 | 0 | 0 | 0 | 证明本轮结果，不减新gen工作 |
| 最新gen成功完成 | 0 | -1 | 0 | 完成proof/必要业务证明，释放未用预留 |
| Terminal/耗尽租约 | 0 | -1 | +1 | 原子终止proof，A+D不变 |
| 到期receipt实际删除 | -n按来源 | 0 | 0 | 不删未决依赖 |
| 到期dead实际删除 | 0 | 0 | -n | 保留仍需的proof/历史身份 |
| proof实际安全清理 | 0 | 0 | 0 | used减实际删除数 |
| 显式删除/修复 | 实际delta | 实际delta | 实际delta | 明确授权、保留窗及进度同事务 |

新收据不等于新 Job；真实 admit 必须输出确切 duplicate、新 receipt+merge、新 receipt+new job、明确拒绝及实际 delta，不能依据旧 accepted_new 同时扣 A。使用已声明身份/唯一索引及真实 INSERT/UPDATE/DELETE 结果，避免并发读后猜 delta。重复在满额下仍允许确认，不被预检误拒。所有容量不足回滚整个事务。

O 在准入时保障必要恢复/终止空间，在每次 claim 前预留该轮最坏分支；确认写证明时转 used、释放未用部分，不挪用既有恢复预留。未认领任务缺余量时暂停认领、告警及保留任务，已认领任务必须可退出。复用能唯一证明本次 operation 的现有持久事实；否则独立 proof，绑定 scope、incarnation、claimed/current gen、token/operation、result、bucket/epoch、记录时间和保留期限。禁止证明已过期后猜成功、无限墓碑、在 O 耗尽时先删未决证明。控制面调拨 proof 同样有独立预算、保留期与回收。

### 5.3 长期保留与容量

7d/2h/30d 与最长必要恢复/重投窗口并行生效；Proof 可能比相关实体保留更久，实体清理不能破坏尚未解决的证明义务。按实际 DELETE RETURNING 原归属扣减；同一维护协调器有界批次/压力退避，不提前删除。stats/operations_summary 允许标注新鲜度的有界软快照，不参与硬准入。普通表与必要唯一/到期索引优先；WAL、bloat、vacuum、备份及清理负载实测后再研究分区。

必要条件：lambda_official*604800 + lambda_compensation*7200 <= 可用收据额度。全为唯一官方收据时20000/7≈2857条/日；500店*100条/日需350000条七日容量。短时100/s 不代表可持续100/s 或商用500店。实际业务量未取证、额度不扩大。分别验收 offered、唯一新收据、job/coalescing、消费、到期清理、终止率/Proof、业务规模；Worker outage 恢复须净消化率为正，不靠拒绝全部流量伪造收敛。任何生产容量调整另批。

## 6. C2 · Application 32 精确水位与可恢复公平

### 6.1 语义及精确余额

App32 保留现行后台准入线性化语义，不选第二份“仅后台互斥、实时不参与”的放宽方案。实时 Webhook 不因32被拒，但所有真实 A 增减（新增、最新完成、terminal、复活、删除、修复等）参与同一 app 事务栅栏。纯 duplicate/无A delta 的实时 merge 不更新 A 计数；claim 若含 exhausted→dead 则属于 A 变化。

Application active 从固定且有界、明确 app 归属的 A 分片精确求和，无单一 app Active 热写行。配置集受 version/epoch 保护；普通每事件只触本地 ledger，不做 sum；后台获取排他栅栏后用下一条独立 READ COMMITTED 查询读取完整分片，不能用取锁同语句的旧快照、重复读旧快照、异步统计或缓存作权威。

- 实时实际 A delta：同 app 事务级共享栅栏 S，保持到 commit；若 X/让行冲突，以有界 try 或短期限处理，先回滚释放资源再重调度。
- 后台需要水位检查：从开始声明 X 模式，不先取 S 再升级；try-X 失败整笔 rollback/DEFER，不持工作连接排队。多 app/资源键全序，页契约原则上单 app；遇不符合来源契约的页 fail closed。
- Replay 先锁 checkpoint、全页 alias/scope/resource/实体，准备实际变化但尚未更新 A 账本；拿 X 后独立 SQL 读 pre-page A（尚未应用本页 delta），严格 pre-page A+原始 len(page)<=32（含重复），再应用真实 delta、其他账本及 checkpoint revision/offset 整笔提交。禁止先更新 A 再重复加 len，也禁止折减为新job数。最后操作必须是预声明对象，发现新低阶锁依赖则整页回滚。
- Discovery 已覆盖可安全确认；未覆盖时水位/冷却/容量受阻不得越过覆盖游标。Compensation 按既有覆盖/收据/cooldown/active>=32 合法 suppress；不能统一成 error=nil。非覆盖后台路径在 X 下以新快照核验实际 eligibility，和自身 delta 原子决策。
- 精确线性化点为持有 X 后读取 pre-state 并持锁至整笔提交；不声称实时提交后 A 永远<=32。两个不同 checkpoint 同时22+10不能各自按22提交；如果第一页重复导致实际 delta=0，第二页可在新余额仍满足时合法执行。真实实时增减在 S/X 顺序中可解释。

### 6.2 跨实例后台执行意图（首选最小协议）

try-X 立即失败不会形成排队公平，因此不可只靠指数退避或本地 pending flag。采用每 app 有界低频控制记录，包含 intent token、owner/operation/page identity、单调 intent epoch、created_at、deadline（DB clock）、状态及下一可选时刻；只由后台短事务登记/回收，不在每个实时请求排他 UPDATE 该记录。禁止自动无限续租或创建无界意图历史；记录及控制面 proof 有容量/期限。

候选状态：IDLE → PENDING → EXECUTING（实际 X 权威）→ DONE/DEFER/EXPIRED → IDLE。
1. 后台先获得有界本地执行资格及可观测的 eligibility 提示（不是最终放行）。同 app 低频控制事务串行登记，CAS 注册非续期意图；每 app 至多一个活动意图。候选排序优先最长持续 eligible age、同龄按稳定来源/操作键轮转；跨实例使用同一持久年龄与选择依据，不能由各进程自己的时钟决定先后。优先复用已有持久 checkpoint/page/扫描进度；必要的控制记录只允许有效已配置来源及有限在途操作，按固定上界、租约、保留期回收，不成为第二任务队列。短事务只选取并登记有界候选，不持业务锁等待 X，不允许新实例以更新自身时间戳插队。精确候选集合、年龄首次确认/失去资格的重置规则、跨源轮转及有界选择索引须在阶段0/1冻结并反证；若无法证明有限合法候选的进展则HOLD。
2. 新进入需 A delta 的事务在取 S 前先用新 READ COMMITTED 语句非锁定检查意图（已知可能增减A时可提前做保守提示，但不可误拒可确认重复）；有效让行意图存在即 rollback/释放资格，不反复进入 S 造成短共享锁重叠饥饿。预检通过后以有界 try-S 获取共享栅栏，再用另一条独立新语句重验意图，覆盖预检与取锁之间的登记竞态。若有效让行，提交任何 A 变更前全 rollback/释放连接。只有意图可见前已通过重验的有限事务可正常排空，不能重新延长工作期限。纯重复/无 A delta 仍按自身资源条件运行。已等待者不得持连接睡到窗口结束；先行预检不是权威，所有实际 A 变更必须通过 S 内重验。
3. 意图所有者在原后台操作预算内尝试完整锁序和 X；失败立即释放全事务，仍受同一固定 intent deadline 约束。获取 X 后独立语句重验 token/epoch、实际水位、授权/页身份，再应用原子变化。意图 final CAS 行锁排在 App guard 后、ledger 更新前；意图写入者只持控制行，不等待 app/业务锁，避免逆序。进入最终 CAS 后不补低阶锁；过期/替换 token 的事务回滚。成功、合法 DEFER 或失败后清理以 token 条件更新；崩溃/失联由 DB clock 到期回收。持 X 直到 commit；若 CAS 后慢提交，不能提前声称 X 释放或允许另一后台同时推进。
4. 每轮窗口固定上限；到期后恢复前台资格，不允许一个后台连续霸占。新意图/重试必须重新获公平资格，调度记录不得无界增长。合法后台最大 eligible age、连续让行预算、每类公平窗口和拒绝代价在阶段0预登记；若水位/授权/cooldown/容量不合格记 INELIGIBLE 而非饥饿；具备资格但未被服务才记 STARVED。
5. 活性为有条件保证：数据库健康、有限事务排空/提交、持续具备合法资格且有执行资源；故障或持续超水位时不承诺成功。当前只是可验证协议候选，不是数学/运行时活性证明。至少两个独立进程持续重叠 S、意图持有者崩溃、多后台竞争、意图过期/慢 COMMIT、重复页、配置变更及合法页持续 eligible 的实际 PG17 反例必须通过；同时保留前台拒绝/P99 门禁。若做不到则 HOLD，不能改成近似水位或无限延长窗口。

## 7. 统一锁矩阵、事务边界与全部 Writer

固定 rank 按 V1.2 §6.2/R01 修订。每对象首次取本事务需要的最强模式；同 rank 复合键全序，所有 implicit FK/unique/trigger lock 也计入。先识别实际依赖，必要时预锁父行、资源不存在 guard 和唯一键；不依赖“SQL 看起来顺序正确”。以下为设计矩阵，#289/B1B 交付真实表/字段/SQL/角色逐条映射，D1/D2 以 PG17 证明；未覆盖 writer 即阻断。

| rank | 对象/模式 | 约束 |
|---|---|---|
| 0 | Writer version fence S，切换 X | 受保护DB身份，非每次全局UPDATE |
| 1 | operation/checkpoint/coverage guard，必要 X | Replay/Discovery/Proof操作身份固定；先声明所有key |
| 2 | alias/scope/父行；读S，old/new变更X | 包含不存在alias、owner/store/FK；凭证锁序显式 |
| 3 | receipt identity/resource guard/job/lease，必要 X | 同资源跨child/incarnation；预锁不存在行；实际 identity复验 |
| 4 | 本地业务行、必要 cooldown、FK/unique/Proof依赖 | 短本地 Apply；外部GET不在此处；预声明可能插入键 |
| 5a | Application guard S/X | 仅实际A delta或后台检查；取S前意图预检、取S后新快照重验；禁止S→X |
| 5b | 后台意图最终token条件行锁（仅适用） | 控制面仅持该行，不反向取App/低阶锁 |
| 5c | bucket配置epoch S/X、class/ledger/proof实际行固定序 | 局部精确delta，不取新的低阶锁；全局额度仅低频控制面 |
| 6 | 预锁对象最终CAS、同步COMMIT | DB clock终检；不得新增潜在等待依赖 |

rank5c 资源行顺序按固定 app/class/bucket/resource-kind/proof-key 编码排序；A/D envelope 同原子保护，O 使用和预留同保护。配置调拨/退役仅走控制面，预锁所有相关 bucket 及 proof；不持配置锁等待业务对象。遇未知隐式锁、锁升级、追加新 key 或逆序全 rollback，设计/测试未排除不得接线。

| Writer | 事务合同及禁止行为 |
|---|---|
| Webhook duplicate/new/merge | 0→2→3→4（如需）→5（仅实际delta）→6，授权/精确重复/实体/账本同提交；不能凭 accepted_new 推 A |
| Replay | 0→1→2/3 全页全序→4→5a X→5b/5c→6，pre-page 32、整页/checkpoint同提交 |
| Compensation | 同一 scoped admission；coverage/suppress、cooldown、App32最终检查；合法抑制无虚构receipt |
| Discovery | 持久page和进度各自有 rank1/revision；逐条已持久或确认覆盖前缀后CAS推进；未覆盖受阻不越过，原页幂等重试 |
| Claim/expired maintenance | 先无锁选候选，0/2/3重验SKIP LOCKED，预留Proof与inflight；exhausted terminal单独有界维护，若同事务含A变更走S及ledger |
| Finish / Retry / Terminal / Expire | 0→1→2/3→4→5→6，最终token/gen/incarnation/auth/lease，投影/结果/实际delta同事务；UNKNOWN不得普通retry |
| Prune / Repair | 先选候选、预锁父行/资源/证明依赖、重验retention、DELETE RETURNING，按原归属实际delta；不扫描并早删有效数据 |
| OAuth/Refresh/Disconnect | 0→2 old/new alias及scope/credential固定序，授权世代原子变化；HTTP事务外、旧lease防重 |
| Store delete/Admin/迁移 | DB受控入口；先停用和阻新写，再有序处理引用/账本/证明；RESTRICT，禁止隐式CASCADE绕过 |
| 其他业务投影 writer | 0/2/资源/业务版本共同契约；禁止旧读取覆盖新值；实际列表 #289/F1 收口 |
| F3B permit（未来） | 独立短事务；不与通知业务锁交织；现协调器例外到替代验收 |

低阶实体准备允许最终额度不足整笔回滚；必须实测无效写放大、WAL、锁等待和死元组，不得以非原子分步写规避。最终 CAS 后只有预声明对象变更与 COMMIT；若实际 DML 可能触发未预锁 FK/unique，则重排或 HOLD。

## 8. C5 · Worker、Generation、Lease 与业务投影

维持现有 Worker 为唯一执行体系。最小安全 Worker 与 B1B/D1/D2 同版本实现；F1/#288 并行槽、调度权重、吞吐和完整 F3B 后置。保持45s lease、35s runOnce、30s work、每gen8 attempts 和现有24h deferred语义作为历史基准，不自行改生产值。

状态：
- Receipt 确认 → Active ready/cooling/retry → Claim confirmed (leased) → 外部 GET → Apply/Retry/Superseded/Terminal。Claim 未确认禁止 GET；未确认完成不是普通业务失败。
- 资源稳定身份与不可复用 incarnation 分开；同一资源最多一个 active；保留历史 dead 与符合策略的合法新 active 共存，不能删死信才能新建。旧 seq/token/operation 即使资源重建仍不能完成新生命周期。
- first_pending_at/episode age、consecutive_failures、generation_pending_at/attempts、last_success_at、resource cooldown/next_eligible_at 分离。新通知仅推进 generation/child，不清除共享退避、保护期限或连续失败。保留 V1.2 R03：有界保护窗口/探测余量不因持续新通知延期；旧gen失败不直接终止未尝试新gen；耗尽时受控 terminal/复核并记录最后尝试与未处理版本。429/本地额度/暂不可用授权不伪装业务探测失败。重建继承仍有效的保护，避免无限复活；具体 episode 上限/错误分类阶段2冻结。
- GET 前重验 scope/revision、lease/剩余执行预算；事务外读取（现 order coordinator 例外见§3）。返回后再重验最终授权、resource、incarnation、token、claimed/current generation 与官方业务版本。
- 可比较官方版本/更新时间条件更新；相等冲突与合法状态回退明确策略。不可比较时用跨 writer 的经过验证观察 fence，不能把队列 generation 当跨 topic/跨生命周期业务版本。无法证明旧结果安全时，旧 generation 不执行覆盖性 Apply，保留最新工作。前台同步、不同 topic 和其他实际投影 writer 同契约。
- R07 最终 CAS：所有可能阻塞的 scope/resource/业务/FK/app/ledger/proof 锁取得之后，在持有 job X 的事务内以 DB clock 检验 token、incarnation、generation、auth revision、lease。G=g 最新完成可删除；G>g 只能经版本保护的旧结果或 stale/no-op 后释放旧 token 保留最新G；G<g、旧token、授权漂移拒绝。CAS 之前过期必须全回滚；CAS成功后慢COMMIT与过期前CAS分账，job锁持有期间替代token不可建立，不能仅按回包时间认定非法完成。
- Claim/Finish/Retry/Expire/Terminal均以稳定 operation 身份及可唯一证明结果的持久凭据回查。区分 COMPLETED、SUPERSEDED、LEASE_LOST、CONFIRMED_ROLLBACK、COMMIT_UNKNOWN、AUTH_CHANGED；只有确认回滚且策略允许才普通 retry；UNKNOWN走恢复。Job不存在不证明该次完成，旧 incarnation proof 不可影响新 incarnation。所有必要持久状态事务显式同步提交。

后续 F1 在已证明的容量/proof契约下增加固定有界执行槽，claim不超过空闲执行资格及持久 in-flight 限制，比较1/2/4/8/16/32（研究值非生产），跨实例共享公平、token lease、业务版本均验。F3B 全调用者 permit 权威、429 cooldown、已发送请求与未知结果、重启及在途恢复、前台保护、真实额度确认后方可提高流量。现协调器未替代前不绕过。首批只研究基础轮转/aging，不无证据升级 DRR。

## 9. C6 · 400ms、HTTP、提交 UNKNOWN 和恢复协议

两个维度独立记录：

| 持久状态 | 含义 |
|---|---|
| NOT_STARTED | 未开始可能写入的事务 |
| NOT_COMMITTED | 有证据原事务终止且未提交（如确认回滚） |
| COMMITTED | 同步COMMIT明确确认或后续独立持久证明 |
| UNKNOWN | 原提交/操作结果无唯一证明 |

| 响应状态 | 含义 |
|---|---|
| NOT_ATTEMPTED | 未尝试响应 |
| SUCCESS_RESPONSE_ATTEMPTED | 本地在确认提交、最终期限检查后尝试200 |
| ERROR_RESPONSE_ATTEMPTED | 尝试非成功响应 |
| DELIVERY_UNKNOWN | 本地不能确认对端收到（含断连/缓冲/超期） |

- 单一 Handler 起点 monotonic deadline=400ms，认证/解析/排队/Acquire/锁/SQL/COMMIT/响应尝试共同消耗；适用 read/write deadline 和最终检查。提交前剩余不足不启动不具备预算的新工作，阈值由预登记/证据批准，不为每阶段刷新400ms。代理100ms余量是现有设计预算，不是对端送达保证。
- 只有确认提交且最终本地成功响应决策仍在 deadline 内，才可尝试200。确认迟到、确认但写出失败记 COMMITTED_NO_ACK（分别标记决策/发送/客户端观测）；WriteHeader 不等于远端 ACK。故障时无法写503则记录未送达/未知，不伪造已经成功返回。
- Context/SQLSTATE/连接取消不能独立证明回滚。COMMIT发出但回包不明，或不能证明原事务已终止时 UNKNOWN。原响应事实不因回查修改；回查后仍可记录 present_without_ack 或 absent_at_fence，后者只有在原事务已排除且有效保留窗内有意义，不等于改写原始结果。
- 请求取消后的 rollback/close 采用独立有界 cleanup Context；不是新的执行/ACK预算，不启动业务重试。无法确认连接/事务已安全结束则隔离/关闭，不把仍活动连接交回池；资源占用直到真实释放，cleanup尾延迟独立观测。恢复查询另有有界资格，不能抢光实时连接。
- Webhook 用完整 receipt identity（含原 scope）与可排除原 writer 的资源/operation fence；Replay 用 checkpoint id、原revision/offset、page digest及receipts；Discovery 用页面/覆盖前缀/原revision；Worker 用不可复用 incarnation、operation、token、claimed/current gen 及proof；Permit用 permit_id/epoch/state。独立新快照前先排除原写入（实际同协议互斥/确认事务结束），不能仅查不到行、pid消失或现有资源存在即判成功/失败。有效证据被清理、身份不唯一、无法取得fence仍UNKNOWN。新授权不得借回查追认旧请求。
- 自有调用方同 operation identity 幂等恢复；Webhook 合法重投按原事件键，不承诺平台一定重投。Unknown claim不GET，Unknown complete不普通retry，Unknown checkpoint不盲推进，Unknown refresh/permit不盲重发。Proof的时间字段不是WAL提交时刻。
- 测试真实PG socket cut before/after commit、PG重启、原backend仍活、迟到回包、lease/fence、proof到期、删除重建、慢Body/慢写/客户端取消、连接复用与恢复资源。区分正常负载零UNKNOWN、故障注入允许UNKNOWN但必须安全核验。

## 10. C7 · DB 强制 Writer Fence、迁移、删除与关闭

设计候选选择数据库可执行的受限版本化写入入口，而非仅应用自报版本。迁移 owner 与新运行角色、旧角色、只读诊断角色分离；持久计数表、proof、队列/授权表禁止旧角色及不受控 DML。首选受限领域 SQL/函数入口（如需 SECURITY DEFINER，固定安全 search_path、限定 EXECUTE、验证实际 scope/角色/epoch、禁止任意 SQL/公用 EXECUTE），Go 事务使用同连接调用；业务投影角色及同事务边界须按实际表验证。#289/B1B 固定最终对象/GRANT/REVOKE/触发器/RLS策略，若选择等价 DB 强制机制须提供同等反例证据，不能仅用字符串版本或预检表存在。RLS ENABLE 不代表 owner/BYPASSRLS受限；实测应用身份与跨租户负控，RLS若作为安全边界则实际策略和适用角色必须生效。数据库管理特权另行受控审计，不声称可阻止超级用户。

迁移首选 V1.2 短维护窗口（实际生产规模与可接受停写窗口未取证）。先 expand compatible，仅经证明可安全运行旧代码；停新 admission/claim/后台/所有其他 writer，数据库禁止旧身份新写并确认已开始旧事务排空或终止；在同一 fence 下回填 alias/revision、实体归属、账本、lease、checkpoint、inflight、必要 proof（历史未知不伪造）；逐域核对实际计数/保留/授权；激活新 epoch、真实旧二进制与CLI写入拒绝负控、新 writer 验证。任何半成品不得解除 fence；未完成阶段可恢复/重做对账。滚动混写未经证明禁止。切换后已产生新ACK默认 forward fix；仅经证明的逆迁移兼容和再对账才可回旧，不恢复旧备份覆盖新ACK。

删除/解绑分开：先授权停用及世代推进，阻止新准入/claim/旧 Apply；未完成、未到期和未决proof保留；最终 FK 采用 RESTRICT/经证明等价显式有序处理（最终 FK 清单待阶段1/2），禁止 cascade 绕过账本；分批按实际行释放原归属，进度与账本原子提交，重启可重入；剩余引用/保留义务清零且明确删除授权才删父行。

服务 shutdown：统一停止新 admission/claim/后台资格，有限 drain；持久 lease/proof/checkpoint 恢复未决工作，不依赖优雅关闭才能正确。测试直接断电/强制退出、claim/GET/Apply/COMMIT/回放中间、长事务、旧进程自动重启、连接重连、回填和激活中断。REL-04/WB-06E/E1 等其他发布门禁独立保留。

## 11. C8 · 可观测、验收与可持续负载

指标采用有界 source/topic/class/shard/stage/reason；不得 raw payload/token/买家内容或任意 ownerID 指标基数。受控诊断可按 owner/store 查样本。每条诊断按固定 identity 记录原结果，不改变状态。

| 维度 | 必需观测 |
|---|---|
| 接收 | offered、解析/slot/调度/连接/锁/容量/授权/水位/UNKNOWN拒绝分账，成功及拒绝P50/P95/P99，deadline/cleanup/响应尝试和客户端观测分离 |
| 资源 | 每lane执行资格/池使用、acquire/begin/guard/receipt/apply/ledger/commit、锁持有链、其他ERP业务延迟与错误、WAL/IO/CPU |
| 公平 | 每app/bucket/owner/class 最差eligible age、连续拒绝、零服务窗口、闲置额度拒绝；INELIGIBLE与STARVED分开 |
| 生命周期 | oldest episode、latest generation、receipt→durable Apply、inflight/lease/claim/finish/net backlog、terminal/恢复 |
| 容量 | R_o/R_c/A/D/O、分配/保留/实际使用、Proof耗尽、清理速率/expired backlog、同fenced snapshot对账 |
| API | caller/endpoint物理GET、429/cooldown/permit unknown、其他业务资源及跨进程竞争 |
| 迁移恢复 | writer拒绝、epoch/alias/账本不一致、未知结果回查、故障/重启/关闭恢复 |

安全硬门禁：0错误成功响应决策、0跨租户/旧授权Apply、0已确认事件丢失、0错误duplicate generation、0容量超限/漂移、0 token/lease越权、0未知盲重试/游标越过、0连接/锁泄漏。正常负载0 UNKNOWN及0超预算成功响应决策；故障负载允许真实UNKNOWN但可核验且原响应不改写。不可缩短retention、弱化同步提交或忽略业务投影。

| 验收族 | 必须覆盖 | 退出证据 |
|---|---|---|
| C3 授权 | alias phantom、重绑、同store新授权世代、Refresh、父行/FK、真实角色 | 精确scope、无旧授权或跨租户写、DB旧writer拒绝 |
| C4 容量 | near-full、满载重复、各delta、多个owner/桶、floor/epoch、proof耗尽、人工调拨/原桶释放 | 同快照实体=账本，已认领可退出、无超限，过期按实际删除 |
| C2 App32 | 22+10含全/部分重复、两checkpoint、实时新增/完成交错、超32实时、独立快照/own delta、try失败/崩溃 | 原后台线性化语义、无错误超准入/游标推进 |
| 后台活性 | 多进程连续重叠S、合法页持续eligible、意图过期/崩溃/竞争 | 预登记有界窗口内进展，实时拒绝/P99仍达标；水位不合格另计 |
| C5 生命周期 | CAS前过期/CAS后慢commit、dead共存新active、旧operation、G>g持续更新、前后台GET乱序 | token/gen/incarnation/auth正确、无旧版本覆盖、episode可退出、proof守恒 |
| C6 真实故障 | socket切断before/after commit、restart、迟到确认/响应丢失、慢body/write/cleanup、原writer仍活 | 无错误ACK、可核验UNKNOWN、原响应不改、无泄漏 |
| C1 资源 | 同总连接预算 ERP/慢HTTP coordinator/worker/维护/后台、多进程、热同资源/冷域 | 可执行资源保护及混合性能门禁；失败HOLD，F3B最小前置另批 |
| C7 切换 | 旧二进制/CLI、跨切换旧事务、回填中断、权限、删除/关闭/重启 | DB拒绝旧写、对账完整、无已ACK丢失、回滚边界明确 |
| 长稳 | 合法可持续负载、到期清理、Worker停10min后恢复、满载安全、其他业务压力 | backlog可收敛、保留完整、零长期漂移；满载拒绝可解释 |

保留 #285 基线/原 PERF-A、closed_c8、open_r500、历史 uniform_100 的真实路径门禁及失败记录；R2.5 既有两 seed 29291/29292 与前后顺序、80%/95% hot pure/mixed、100/s 30s、32 clients、8 slots、4实验连接、400ms、同步提交、原容量语义、每seed总与冷拒绝<=对照、每场景桶拒绝率<=对照+1个百分点、P99<=对照*1.10+5ms、背景非水位拒绝<=对照、48合法页及正常零UNKNOWN/超预算ACK等原登记门禁作为历史锚与联合验收要求。真实路径必须用固定实际 baseline、同输入/环境/语义做同模型匹配对照；不得直接把合成 Control 数当生产基线，不偷换 offered/eligible 分母。保留原失败，新增真实路径验证不是 R3 合成调参；不通过 HOLD，明确重新裁决，不自动循环重跑。

V1.2 候选性能目标仍属待批准研究数值：L1/L2 ACK P99<=50ms，L3<=100ms研究，64并发eligible>=95%研究，mock消费10/30/100/s，其他业务P95退化<=10%候选、P99/错误率另门禁，清理>=1.5倍到期速率候选，1h/6h/24h分级长稳按资源审批。短时 offered、持续唯一收据、商用500店、5000店远期研究不得混同。必须先批准测试矩阵/统计方法/窗口/资源预算，再取得精确 HEAD 原始日志、无关键跳过、原始数据、独立复算与复审；未通过不宣称发布能力。

## 12. 阶段0–7：唯一研发责任线与退出门禁

| 阶段 | 交付与依赖 | 退出/禁区 |
|---|---|---|
| 0 | V1.3.1 本文 + 六项强制输入、C1–C8合同及分歧裁决 | 主审核者针对性复审、未决设计值/协议无矛盾、负责人明确批准；当前HOLD |
| 1 | 原 #289 C2 与全writer/权限/锁矩阵、真实映射/凭证隔离设计；#290既定F3A只读审计可并行 | 共同矩阵及证据交付；不独立切换真实schema、不提高真实流量 |
| 2 | B1B 容量生命周期、delta/Proof预留、额度初始化、迁移合同 | 所有writer/身份/计量/保留/恢复/角色具体对象与测试预登记；不接线生产 |
| 3 | D1/D2 单一真实数据库写入候选，纳入 Admission/Replay/Discovery/Compensation、最小Worker安全生命周期、Prune/Delete、DB fence | C2/R02/R06真实联合PG17，权限/账本/事务/UNKNOWN故障通过；不是生产实现批准 |
| 4 | 真实 Receiver、八槽内调度、共享资源保护与现order coordinator、真实混合负载 | §11历史门禁及安全/公平/资源同时PASS；若现例外阻断则HOLD另批最小F3B安全隔离，不自动前置完整F3B |
| 5 | #288 F1并行执行/公平、F3B共享API配额与现协调器替代 | 多进程租约/在途/投影/429/unknown与真实额度边界；替代前保留旧协调器，不混用权威 |
| 6 | PERF-D/E、长稳、实际迁移/回滚隔离验收、前台资源保护 | 原始证据、最终精确候选、独立复审；生产发布仍单独审批 |
| 7 | 独立生产决策 | 真实配置/容量/维护窗/发布及回滚审批；不自动部署/迁移/启用 |

#287 冻结原语及反例，不直接搬 fixture；#288 保留已有安全/诊断证据，暂停独立性能原型，提前提供生命周期合同；#289优先前置；#290只读审计；#292唯一总体记录，原 staging 冻结。B1B/D1/D2 同一集成责任方、同一 schema/writer 合同；不要机械合并四个实验PR，不重复修改同一核心 writer 或公共CI补丁。阶段边界证据可复用但不得替代联合实际验证。

## 13. 决策日志、审查归并和签核矩阵

| 决策 | 选择/拒绝 | 原报告追踪 |
|---|---|---|
| D-131-01 | 单阶段同步Go/PG17；不拆中间件 | 第一份§8–9，共同PASS |
| D-131-02 | 八槽内简单有界调度、hint非权威；不首版删除、不复杂化 | 第一份P0-03/§8.1–2，第二份P0-5补充，C3 |
| D-131-03 | App32分片精确余额+S/X+跨实例意图；不放宽后台水位 | 第一份P0-01/02，第二份P0-2分歧，C2 |
| D-131-04 | 现Coordinator条件兼容；资源失败才另批最小F3B前置 | 第一份P1-04/§8.4，第二份P0-1实际风险，C1 |
| D-131-05 | 规范alias/auth、DB最终重验；凭证隔离优先或等价证明 | 第一份P0-03/04，第二份P0-5/P1-1，C3 |
| D-131-06 | A/D唯一事实、固定分配、R02/R06原语、proof及全部writer | 第一份P0-07/P1-01/02/03/05，第二份P0-3/P1-3，C4 |
| D-131-07 | 最小Worker安全前置，最终CAS/死信共存/投影/episode | 第一份P0-06/07/P1-07，第二份P1-2，C5 |
| D-131-08 | HTTP/持久双维状态、原deadline、fenced UNKNOWN | 第一份P0-05/06，第二份P0-4，C6 |
| D-131-09 | DB强制writer权限、短维护fence、forward fix、统一关闭 | 第一份P0-08/P1-08，第二份P1-5，C7 |
| D-131-10 | 真实路径、固定资源、长期容量与公平，保留失败 | 第一份P1-06/P2-01–06，第二份P2-1–4，C8 |

主要审核者六项强制输入与送审定位：
1. App32精确快照及跨进程公平：§6/7/11。请反证意图注册、共享持有者、try-X、token过期/慢COMMIT、pre-page delta 的线性化与活性条件。
2. 可信路由、auth revision、全writer与隐式锁矩阵：§3/4/7/10。请指出未覆盖或逆序对象及权限机制不可执行处。
3. R02/R06联合生命周期、终止重建、最终lease CAS：§5/7/8。请给出局部守恒、Proof耗尽、旧incarnation与CAS后慢提交反例。
4. 400ms、同步COMMIT、HTTP/UNKNOWN状态机：§3/9。请检查本地决策与网络证据、清理预算和原writer排除。
5. DB强制版本栅栏、迁移与不可逆后的恢复：§10。请反证角色绕过、旧长事务、删除及回填/激活中断。
6. 固定容量、可持续吞吐、后台进展与共享资源保护：§3/5/6/11/12。请复核真实3/实验4的边界和Coordinator例外的HOLD条件。

阶段0待签核的明确事项：调度轮转/年龄及最大重路由合同、App32意图窗口/公平选择/预算与可执行锁序、全资源总预算与保护方案、可持续容量/Proof单位和初始化责任、角色强制入口最终技术选择、验收指标/统计方法。数值依赖实测或业务规模者标明待阶段1/2产出与负责人批准；不得被当作已冻结生产参数。阶段0可冻结条件性设计契约与后续明确退出门禁，不可冻结尚无答案的运行时安全选择。

| 签核 | 当前状态 |
|---|---|
| 主审核者（第一份AI）针对六项 | PENDING，需对本文件精确SHA复核 |
| 第二份补充反例/源码检查 | PENDING，按差异而非整篇重复 |
| 本助手合同归并/文档自检 | 文档送审，非独立第三方通过 |
| 负责人阶段0设计冻结及单候选研发授权 | PENDING |
| 实际运行时、迁移、生产 | NOT_RUN / HOLD |

本稿完成的是设计文档，不是实际安全、性能、迁移或部署验收。不启动 R3、不放宽旧门禁、不批准合并或运行时实现。若主要审核者发现 P0，集中修订本稿，避免扩展为新的优化分支。
