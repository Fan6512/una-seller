# FIN-02B 生产后端升级部署回执

> 日期：2026-11-29（北京时间） · 固定业务源码 `62fd502133c97ba7987f659251722876876a084d`
> 结论：**生产后端升级与 0026 迁移 PASS，未回滚。** 旧打包成本 1 笔无损迁移；现役 V0.8.0 客户端所需 `extra_cny` / `can_set_extra_cost` / `extra_cost_only` 兼容字段保留；FIN-02B `order-profit` 路由已上线。Windows GUI、真实订单净额确认及 V0.9.0 客户端发布不在本轮范围，保持 NOT_RUN。

## 1. 发布源与构建一致性

| 项 | 结果 |
| --- | --- |
| 目标提交 | `62fd502133c97ba7987f659251722876876a084d`，提交时间 `2026-11-29T10:54:14Z`，标题 `docs: fix deployment table and desktop release status` |
| 提交树 | `43854cab1944207153482fe27100931add9b49d0`，与本地 `62fd5021^{tree}` 相同 |
| 源码洁净度 | 目标提交源码包传输后重建仓库：`HEAD=62fd5021…`、树哈希一致、`git status --porcelain` 为空；394 个文件全部 `100644` |
| CI | #134 PR CI [46252326197](https://github.com/Fan6512/una-seller/actions/runs/46252326197)、合并后 Main CI [46253714035](https://github.com/Fan6512/una-seller/actions/runs/46253714035) PASS（此前登记） |
| 构建 | 服务器 `/tmp/una-fin02b-src` 洁净检出；Docker `golang:1.26`（go1.26.11），`CGO_ENABLED=0 GOOS=linux GOARCH=amd64`，`-trimpath -buildvcs=true`，`GOPROXY=goproxy.cn` |
| 产物 | 19,520,977 字节，ELF x86-64，SHA-256 `2d88cbea8dc8de603ccde2ecb5690f0e4cf38575a317f8e8f39c74f947959aa2` |
| 构建元数据 | `vcs.revision=62fd502133c97ba7987f659251722876876a084d`、`vcs.time=2026-11-29T10:54:14Z`、`vcs.modified=false` |

## 2. 主机、基线与数据库身份

- 专属主机 `152.136.41.105`（`ubuntu@`，hostname `VM-0-13-ubuntu`）；服务 `una-seller-api`，Linux 用户 `una-seller`；二进制 `/opt/una-seller/una-seller-api`，配置 `/etc/una-seller/api.env`。未操作其他项目主机。
- 升级前运行版本：`a7848839cda946c03faa9632bcfaa4b4724c00b2`，二进制 SHA-256 `bce9a25d2d58061f590687539fc3c461694c514f444f223ffc78bcfa1b0c23d1`，PID 2631089，`NRestarts=0`，进程存活约 6 小时 40 分。
- 数据库：PostgreSQL 17.11，Supabase 项目 `rwktwfxzfkzglxwaulcm`，Session Pooler 5432、TLS `verify-full`；运行角色 `postgres`（非 superuser，`BYPASSRLS=true`，与既有登记一致）。
- 升级前业务规模：`app` schema 31 张表、2 家店铺、88 笔订单（83 paid、2 partially_refunded、3 cancelled）；订单身份指纹 `52548e871b5b069c2c799baa7a79007f`；`expected_profit_extra_cny` 1 笔非空、合计 2.00；账单估算 69 笔、采集尝试 79 笔、日汇率 40 行、人工确认 0。
- 同机其他服务仅 `vaultwarden`（已运行 13 天）与 Nginx；未重启、未改配置。

## 3. 备份与恢复点

| 对象 | 值 |
| --- | --- |
| 数据库加密备份 | `/var/backups/una-seller/postgres/app-20261129T134636928492776Z.dump.gpg`，684,967 字节，SHA-256 `6889a01191386d5ada5882f6bfdcd290f0576f1ac8be14d98808ea2f1793d07f`；由既有 `una-seller-db-backup.service` 生成（`pg_dump -Fc --schema=app` + GPG AES256，服务内已自校验） |
| 解密与可恢复性 | 解密后 684,591 字节，SHA-256 `949bae699751f78684ae4115bdb9e1b20067c5d8ea2dab8fe669bccf2526468e`；`pg_restore` 退出 0 |
| 隔离恢复 | 临时 `postgres:17.11-bookworm`，`--network none`、无公开端口、tmpfs 数据目录；恢复后 88 单、2 店铺、31 表、订单指纹 `52548e871b5b069c2c799baa7a79007f`、旧打包成本 1 笔 2.00、账单估算 69、汇率 40，与生产一致；验证后容器已删除 |
| 旧二进制与配置 | `/var/backups/una-seller/api-20261129T135015Z-pre-62fd5021/`，0700；27 项 `SHA256SUMS` 逐项复核 0 FAILED。含旧二进制（`bce9a25d…`）、`api.env`（`699b0383…`）、systemd unit（`68a4c433…`）、Nginx vhost（`2c8dfa66…`）、完整 `cbt-category/` 及两份回滚 SQL |
| 同盘回滚副本 | `/opt/una-seller/una-seller-api.rollback-20261129T135215Z-a7848839`，SHA-256 `bce9a25d…` 与旧二进制一致 |

## 4. 隔离迁移演练（PG17.11，无网络）

- 使用候选二进制 `api migrate`，在同一隔离库连续执行两次，退出码均为 0（首次 0.12 秒）；0001–0026 按既有顺序幂等重放。
- 两轮后：31 张表不变、88 单、指纹 `52548e871b5b069c2c799baa7a79007f` 不变；`billing_estimate` 69、汇率 40 均不变。
- 订单行内容哈希：排除新增/删除的打包成本列后，迁移前后整行 `md5` 均为 `0727ff9538841d34f965c80a7be8dd30`（另做一次独立恢复→迁移复核），证明既有订单字段内容未被改写，不仅身份集合一致。
- 打包成本无损：旧列 `expected_profit_extra_cny` 1 笔 `2.00`（订单 `2000019697477114`）迁入 `packing_cost_cny` 后仍为 1 笔 `2.00`；0026 删除旧列，`order_profit_confirmation` 新列可空。
- 新列约束：`packing_cost_cny` 非负、< 1e12、最多两位小数，与旧列约束一致。

## 5. 旧版本回滚字段兼容（隔离验证）

0026 删除旧列后，`a7848839` 二进制的 `expected-profit` 读取/写入会引用 `expected_profit_extra_cny` 而失败；仅回滚二进制不足以恢复该接口。已准备并验证反向兼容方案（存于备份目录）：

- `rollback-field-compat.sql`（SHA-256 `fb122ef878aa4dab6e6475927a72a47f45d9e6aea753e0e53cd38667adcc8109`）：重建旧列并把 `packing_cost_cny` 回填；`BEFORE INSERT OR UPDATE` 触发器双向同步两列。
- 隔离实测：旧列读取 `2.00` 与 `packing_cost_cny` 一致；旧式写入 `expected_profit_extra_cny=3.33` 后两列均为 3.33；新式写入 `packing_cost_cny=4.44` 后两列均为 4.44。
- 重新升级实测：再次执行 0026 后 `packing_cost_cny` 保留 4.44，旧列删除；验证后已还原测试值 2.00。
- **必要条件**：重新升级前必须先执行 `rollback-field-compat-cleanup.sql` 删除触发器；否则 0026 删除旧列后触发器仍引用该列，`meli_orders` 的所有 UPDATE 会报 `record "new" has no field`。此缺陷在隔离环境实际触发并已由 cleanup 脚本修复。
- 回滚步骤：恢复旧二进制并重启 →（如继续使用预计利润）执行 compat SQL → 需要再升级时先 cleanup → 用新二进制执行 `api migrate`。不要用旧二进制执行 `api migrate`，它会重建旧列但不带同步触发器。

## 6. 生产执行与数据结果

| 步骤 | 结果 |
| --- | --- |
| 预检 | 等待锁 0、5 分钟以上 idle-in-transaction 0、磁盘可用 46G；88 单与指纹一致 |
| 停止服务 | 21:52:15 CST 停止 `una-seller-api`，状态 `inactive`，8787 端口关闭 |
| 生产迁移 | 21:52:24 CST，候选二进制 `api migrate`，`lock_timeout=3s`、`statement_timeout=120s`，退出 0，耗时 2,262 ms |
| 迁移后结构 | 31 表；`packing_cost_cny`、`order_profit_confirmation` 存在，`expected_profit_extra_cny` 已删除 |
| 迁移后数据 | 88 单、指纹 `52548e871b5b069c2c799baa7a79007f` 不变；`packing_cost_cny` 1 笔 `2.00`（订单 `2000019697477114`）；账单估算 69、人工确认 0、汇率 40 不变；等待锁 0 |
| 原子替换 | 同目录 `mv -Tf` 替换，21:52:34 CST 启动；构建产物、`/opt/una-seller/una-seller-api`、`/proc/2748567/exe` SHA-256 均为 `2d88cbea…` |
| 服务状态 | `active/running`，PID 2748567，`NRestarts=0`；部署窗口内 panic/fatal 0 |

## 7. 健康、鉴权与业务回归

| 检查 | 结果 |
| --- | --- |
| 本机 `/healthz` | 200（启动后持续） |
| 公网 `https://mkd.186512.xyz/healthz` | 200，`Cache-Control: no-store` |
| 匿名 `/api/v1/collections`、`/api/v1/stores` | 401 |
| 匿名 `expected-profit`、`order-profit`（带 site/logistic） | 401（路由存在，非 404） |
| 真实授权流量 | 运行中的桌面客户端在部署后持续请求 `GET /api/v1/stores/operations-summary`，21:52:46–21:54:19 连续 4 次 200；证明鉴权、店铺范围与财务汇总链路可用 |
| 启动日志 | `collections configured: true; Mercado Libre OAuth configured: true`；`CBT category dictionary: state=loaded translated=10927` |
| FX | 40 个锁定日期不变，2026-11-29 锁定 6.6 已存在，重启不覆盖 |
| Billing | 启动首轮 `collector.meli.billing pass result=ok targets=0`；69 笔估算不变 |
| Webhook | 仅订单/货件主题；入口配置 mtime 仍为 2026-11-26，未改；通知收据由 11325 增至 11327，入口仍在消费 |
| 自动补偿 | 24 小时内 4 次 `notification compensation sweep unavailable`（18:57、20:08、21:36 均在部署前），节律与部署前一致，非本轮引入；未改调度 |
| 配置未变 | `api.env` `699b0383…`、unit `68a4c433…`、Nginx vhost `2c8dfa66…` 前后一致；Nginx 未 reload；未改环境变量、店铺授权或其他服务 |

## 8. API 兼容与 FIN-02B 专项

只读核对工具使用固定源码中的 `GetExpectedOrderProfit` / `GetOrderProfit`，连接生产库时每条连接显式 `SET default_transaction_read_only=on`（`SHOW` 为 `on`），不调用官方接口、不写库。

| 项 | 结果 |
| --- | --- |
| V0.8.0 客户端字段 | 客户端源码使用 `extra_cny`、`can_set_extra_cost`、`extra_cost_only`；新服务端输出保留 `extra_cny` 与 `can_set_extra_cost`，输入接受 `extra_cny` / `extra_cost_only`，并同时给出 `packing_cost_cny` / `can_set_packing_cost` |
| 旧接口读取（样本订单 `2000019697477114`） | `expected_err=nil`；`can_set_extra_cost=true`、`extra_cny=2.00`、`packing_cost_cny=2.00`、`net_usd=null`、`has_confirmation=false`、`reason=billing_review` |
| FIN-02B 新接口 | `profit_err=nil`；`packing_cost_cny=2.00`、`net_usd=null`、`has_confirmation=false`、`reason=net_unconfirmed`；未确认净额时不产出利润数字 |
| 兼容边界 | 旧客户端不认识新增字段会被忽略；旧客户端 POST 的 `extra_cny` 会映射为打包成本，`extra_cost_only` 走同一设置路径 |

## 9. NOT_RUN 与边界

- 未取得账号会话，未直接发起带 Bearer 的 `expected-profit` / `order-profit` HTTP 200 验收；该两项为**源码路径 + 生产只读数据**验证，非客户端 GUI 验收。
- 未录入真实订单净额/采购/打包成本，未验证非空实际利润数值；不虚构经营数据。
- Windows 客户端 GUI、升级安装、V0.8.0 实机字段显示由负责人手动验收，**NOT_RUN**。
- 未创建 `desktop-test-v0.9.0` tag、未签名构建、未发布 Release/OTA，未修改客户端 UI。
- 未修改 Nginx、环境变量、systemd、店铺授权及 Supabase 权限；未操作其他项目主机。
- 未补录历史采购成本；未触发真实刊登、通知回放或其他非必要业务写入；未主动制造 429。

## 10. 负责人手动验证清单

1. 用现役 V0.8.0 打开订单 `2000019697477114` 的预计利润：应显示“额外成本 ¥2.00”，可编辑；保存后刷新仍为 2.00，不出现字段缺失或 400。
2. 打开同一订单的 FIN-02B 订单利润区域：应显示打包成本 ¥2.00、净额待确认；未填 Seller Center 净额前不出现利润金额。
3. 填入同一订单 Seller Center USD 7.90（确认净额）后：按 6.6 汇率、采购 ¥16.80、打包 ¥2.00，预期人民币利润 ¥33.34；刷新、重启客户端后不变。
4. 运营首页今日账单估算利润与同店铺/站点/北京日订单逐笔汇总一致；历史订单不计入今日。
5. 采集箱、产品箱、店铺、订单列表/详情、Webhook 状态正常；不点击真实刊登、不执行通知回放。

## 11. 证据强度

生产备份/恢复、迁移前后数据、二进制哈希、进程状态、健康与匿名鉴权、配置哈希、真实授权 `operations-summary` 200、FX/Billing/词典现状为直接观察。带 Bearer 的预计利润/订单利润 HTTP 200、Windows GUI、真实净额与成本录入未执行。总体服务端置信度 **B+**；客户端兼容仅到字段合同与只读数据路径，不能替代负责人 GUI 验收。
