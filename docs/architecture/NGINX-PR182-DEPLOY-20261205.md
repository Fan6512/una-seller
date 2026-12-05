# PR #182 生产 Nginx 同款组路由部署回执

日期：2026-12-05；全文时间均为北京时间 UTC+8。

**NGINX_ROUTE_ACCEPTANCE=PASS；PRODUCT_GROUP_BUSINESS_ACCEPTANCE=PENDING_CLIENT_ACCEPTANCE。** 已完成授权的固定 HEAD Squash Merge、实际 HTTPS server 路由增补及 T0/T5/T15 定向观察。没有合法用户会话可用于本轮测试，不能将代理入口通过写成同款组列表/编辑业务通过。

## 1. 批准范围与合并身份

- 负责人明确批准 [PR #182](https://github.com/Fan6512/una-seller/pull/182) 的固定 HEAD `5f8b386b642401a1299d9094a6a7c856ff8b7251` Squash Merge，以及独立生产 Nginx 路由变更。
- 15:32:52 完成 Squash Merge，提交 `967882034f3836b7eb74c8f2b5f152532b94f593`；没有变更 PR 源码 HEAD。
- 目标仅为 `ubuntu@152.136.41.105` 的 `https://mkd.186512.xyz` 对应 HTTPS server。
- 复用前次生产诊断；本轮前置 `nginx -T` 的 mkd 有效配置与前次取证逐字一致。未重跑完整专项审计或 T120。
- 固定 PR 的标准 CI [47491564375](https://github.com/Fan6512/una-seller/actions/runs/47491564375) 中 Changed Files、Go Backend、Desktop Frontend、Browser Extension 均 SUCCESS。本轮未手动重跑 CI、客户端构建或发布 OTA；开始执行时已有 Windows signed smoke 工作流在运行，未将其当作本次生产路由验收。

## 2. 实施、备份与差异边界

实际文件为 `/etc/nginx/sites-available/mkd.186512.xyz.conf`；`/etc/nginx/sites-enabled/mkd.186512.xyz.conf` 链接保持不变。

| 对象 | SHA256 |
|---|---|
| 原生产文件/备份 | `2c8dfa661df840563bb0a38dd8ecf19aaa702b46048a6ab27247531f23ed1631` |
| 修改后实际文件 | `b5a20c46bb6d61ed38323d34f8f6cb8f8b3a0cc3fe80a484032bd6c58e078a1d` |

备份：`/var/backups/una-seller/nginx182-20261205T073339Z/mkd.186512.xyz.conf`，目录0700、备份0600，并有 `SHA256SUMS`；备份读取校验与原文件完全相等。

仅在原 HTTPS server 的404兜底前增加以下批准内容：

```nginx
location ~ "^/api/v1/product-groups(?:/|$)" {
    proxy_pass http://127.0.0.1:8787;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Authorization $http_authorization;
    proxy_connect_timeout 5s;
    proxy_read_timeout 20s;
    add_header Cache-Control "no-store" always;
}
```

此块与固定 PR 源码逐字匹配。修改后有效 mkd 内容去掉此块及插入空行，与变更前完全相等；没有整体覆盖仓库模板。其他全部 Nginx include、Webhook 入口/allowlist/ingress、安全及 Vault 配置 SHA256 在 T0/T5/T15 均保持原值。

`nginx -t` 退出0后，`systemctl reload nginx` 退出0。reload完成时间 **2026-12-05T15:33:39.978936+08:00**。Nginx master PID16065、启动时间及重启计数不变，属于reload，未restart。

## 3. 路由与安全验收

T0、T5、T15每次均执行38项公网 HTTP 检查，均PASS：

| 范围 | 结果 |
|---|---|
| 分组集合、UUID子路由、嵌套子路由匿名 GET | 401，未开放匿名读取 |
| 合法 Origin：`http://tauri.localhost`、`https://tauri.localhost`、`tauri://localhost` | OPTIONS204；Allow-Origin精确匹配，Vary为Origin；Methods含GET/POST/PUT/DELETE/OPTIONS，Headers含Content-Type/Authorization |
| 非法 `https://invalid.example` Origin | GET/OPTIONS403，无授权Allow-Origin |
| 无Origin的分组匿名GET | 401 |
| `product-groups-xxx` / `product-groupsxxx` | GET/OPTIONS404，无授权Allow-Origin |
| products、stores、collections | 匿名GET401、合法预检204，原鉴权边界不变 |
| healthz | 200 |

Windows另有6项公网独立复测通过，涵盖集合GET、合法预检、子路由GET、非法来源预检、相似路径及healthz。

本轮未使用有效用户会话：带Bearer的真实同款组列表读取为 **NOT_RUN / 待客户端验收**。创建、添加成员、转出、冲突恢复、历史保留等业务也未验收。匿名401和预检204只证明入口及鉴权/CORS边界，不证明业务数据正确。

## 4. 定向观察与运行影响

| 采样 | 实际采样时间 | 距reload | 商品已处理 | HTTP检查 | 运行/隔离检查 |
|---|---|---:|---:|---|---|
| 变更前 | 2026-12-05T15:32:40.599216+08:00 | — | 1944 | 原路由404（前次诊断） | 基线 |
| T0 | 2026-12-05T15:34:32.986785+08:00 | 55.1s | 1990 | 38/38 PASS | PASS |
| T5 | 2026-12-05T15:38:59.454859+08:00 | 321.8s | 2098 | 38/38 PASS | PASS |
| T15 | 2026-12-05T15:48:58.274658+08:00 | 920.7s | 2344 | 38/38 PASS | PASS |

T0另有reload完成后即时配置/运行采样；完整T0 HTTP采样在约+55秒开始，未冒充精确零秒。

- Go API全程 PID1577834、12:21:05启动、NRestarts0，运行二进制/环境/effective unit SHA256完全不变。
- systemd实际生效的IP allow/deny及egress drop-in不变；API cgroup有效BPF挂载仍为 `sd_fw_egress` ID1736、`sd_fw_ingress` ID1737。未卸载、替换或放宽网络规则；本轮通过有效挂载/配置与指纹比对确认保持，未再执行元数据/私网主动访问试验。
- 两家店铺原有10个子任务ID完全相同；6个有商品的scope在T0/T5/T15均保持发现数、处理计数不回退，T15较变更前均推进。4个零记录站点任务保持completed。
- 最终发现18611条，完整保存2010、部分保存334、待处理16267，已处理2344；部分保存不作为完整业务成功。
- 三次观察任务过期租约均0，通知任务dead/expired均0。没有API panic/fatal或listing worker step失败记录；Nginx error.log在reload后未见新增错误。
- 同机运行服务清单、Vault公网状态、其他Nginx配置均不变。未连接或修改UnaAPI主机；未另做UnaAPI业务E2E，不扩大为UnaAPI业务验收PASS。

以下为6个非空scope进度；店铺标识及任务指纹仅供脱敏对照，完整原任务ID保留于本地证据：

| 店铺标识 | 站点 | 任务ID SHA256前12位 | 变更前 | T0 | T5 | T15 |
|---|---|---|---:|---:|---:|---:|
| 4ad34219 | MLA | `51c527998146` | 245 | 253 | 271 | 312 |
| 4ad34219 | MLB | `2a5c09a2a1c2` | 194 | 202 | 220 | 261 |
| 4ad34219 | MLM | `5790e0cd50d7` | 233 | 240 | 258 | 299 |
| d4d80442 | MLA | `2d5cf210a286` | 433 | 440 | 458 | 499 |
| d4d80442 | MLB | `1cde75563d63` | 420 | 428 | 446 | 487 |
| d4d80442 | MLM | `6a98c9e25e80` | 419 | 427 | 445 | 486 |

## 5. 回滚与执行边界

未出现触发回滚的接口回归、代理异常或安全问题，**ROLLBACK=NOT_TRIGGERED**。

已准备并校验配置备份。回滚只恢复本次原文件；先确认当前文件仍是本次修改后哈希，避免覆盖其他并发变更；恢复后 `nginx -t` 成功才reload并复验旧入口及核心接口。部署阶段若 `nginx -t` 失败，不执行reload，恢复原文件。本轮未实际演练配置回滚或故障注入。

没有重启Go API、写数据库/运行迁移、停止/删除/重建任务、修改Worker数量/限流、手动触发财务Collector、修改AI出口隔离、重构建客户端或发布OTA。T0/T5/T15期间均无Collector pass日志；不从日志缺失扩大推断未来调度状态。

## 6. 证据与完成边界

本地证据目录：`C:/tmp/una-nginx182-deploy-20261205/`，含preflight/deployment、T0/T5/T15和逐项checks、Windows公网复测、固定HEAD/合并元数据及SHA256清单。生产备份只位于上述受限目录；不将凭据、完整环境或Webhook ingress secret带入回执。

结论置信度：Nginx路由与本次运行影响为B（直接目标证据、限定观察）；同款组真实业务及UnaAPI业务为未覆盖。后续由负责人在现有客户端合法会话下验收同款组列表读取，再继续业务操作验收；本次不提前关闭WB-04或OTA HOLD。
