# M0-02B：Una Seller 云端 Go API 最小部署操作说明

> 2026-11-17 · 对应 [Issue #17](https://github.com/Fan6512/una-seller/issues/17) · **准备/待服务器验收（SERVER_E2E_BLOCKED）**
>
> 仓库配置可以通过 CI 验证；**以下命令没有在现有 Ubuntu 主机上执行过**。只有 SSH 真机、HTTPS 与 Windows 真实登录后才允许标记 `CLOUD_DEPLOYED / PASS`。

## 目标与范围
- 现有 Ubuntu 服务器（不改变同机其他服务）+ 现有 Nginx + Cloudflare `mkd.186512.xyz` + 一个 Go API + 已有 Supabase Auth/PostgreSQL。
- 本地 `tauri:dev` 仍默认 `http://127.0.0.1:8787`，正式 Windows 打包默认 `https://mkd.186512.xyz`；`VITE_API_BASE_URL` 是编译时覆盖选项。**部署完成前不要把新包作为可用的云端客户端**。
- Go 服务在云端仍只监听 `127.0.0.1:8787`，Nginx 暴露 HTTPS；公网仅开放 `/healthz` 探活、已批准的鉴权业务 API（包括采集、店铺、产品、账号等）及既有特殊公开入口（OAuth 回调、签名更新清单；通知入口按独立批准启用，模板默认关闭）。`/readyz` 只在服务器本机直接访问，不经公网代理。使用已验证的 Supabase Auth Access Token；不得直接开放 8787。
- 不建新数据库、不引入 Redis、Caddy、K8s 或自动 SSH 部署；**绝不修改或重启其他业务容器**。

### ORD-04 官方物流升级兼容顺序

- 合并后经负责人批准，先确认生产备份、订单表规模、锁等待及长事务，再执行 0010 迁移；该迁移需要表级 DDL 锁，避免业务高峰或长事务占锁。失败即停止，不强制终止其他业务连接。
- 先升级并核验生产 Go API（健康检查、已授权订单只读及 Shipment 路由），再发布使用正式签名、正常生产 API 地址的 Windows 测试版。旧 API 不支持新客户端的物流接口，可能返回 HTTP 404。
- Windows 真实订单验收通过后再发布正式 Release；后端异常优先回滚旧二进制，保留无损的新增列与备份，不执行破坏性回滚。

## 1. 先只读检查服务器，不要覆盖配置
在 Ubuntu 的 SSH 终端执行，检查输出后再决定是否继续：
```sh
uname -a
docker --version
sudo nginx -t
sudo ss -lntp | grep -E ':(80|443|8787)\b' || true
sudo nginx -T 2>/dev/null | grep -E 'server_name .*mkd\.186512\.xyz' || true
getent ahosts mkd.186512.xyz || true
curl -sS -o /dev/null -w 'Supabase Auth HTTP=%{http_code}\n' --max-time 10 https://rwktwfxzfkzglxwaulcm.supabase.co/auth/v1/user
```
对 Auth 的无凭据请求只检查是否获得 HTTP 响应；`000`/连接重置为网络阻断。已有 `mkd` 站点或 8787 端口占用时先停止操作并核对归属。不要公开完整 `nginx -T`、服务环境文件或密钥。

另在 Cloudflare 检查 `mkd` 的 DNS 指向目标主机、安全组允许 80/443、代理及 TLS 模式。不要全局修改其它域名的 SSL/TLS 策略。

**准备公网启用前的账号门禁**：本项目当前仅有一个负责人账号、尚未对外注册。进入 Supabase Dashboard → Authentication 的登录提供商/注册设置，确认**关闭新的公开账号注册**，再开放云端 Go API。现有账号的邮箱密码登录应继续可用并在客户端复测。这项设置在本地开发阶段已被允许暂缓，但**公网部署前不能继续当作已完成**；不要通过删除现有用户来达到限制注册的目的。

## 2. 从仓库构建 Linux amd64 Go 程序（不要求主机安装 Go）
服务器已有 Docker，可**仅用 Docker 临时编译**，不影响现有业务容器：
```sh
git clone --depth 1 --branch feat/m0-02b-cloud-go-api-20261117 https://github.com/Fan6512/una-seller.git /tmp/una-seller-cloud
cd /tmp/una-seller-cloud
sudo docker run --rm -v "$PWD:/src" -w /src/backend golang:1.26 sh -c 'go build -trimpath -o /src/una-seller-api ./cmd/api'
sudo install -d -m 0755 /opt/una-seller
sudo install -m 0755 una-seller-api /opt/una-seller/una-seller-api
```
适用于 `uname -m` 是 `x86_64` 的现有 Ubuntu；若架构不同，必须改成对应编译目标，不要强行运行。PR 合并后，后续更新应改为按已审核的 `main` 提交 SHA 检出，不长期依赖 Draft 分支。

## 3. 使用 systemd 管理 Go，私有配置只存服务器
```sh
id una-seller >/dev/null 2>&1 || sudo useradd --system --create-home --home-dir /var/lib/una-seller --shell /usr/sbin/nologin una-seller
sudo install -d -m 0700 /etc/una-seller
sudo install -m 0600 deploy/una-seller/api.env.example /etc/una-seller/api.env
sudoedit /etc/una-seller/api.env
sudo install -m 0644 deploy/una-seller/una-seller-api.service /etc/systemd/system/una-seller-api.service
sudo systemctl daemon-reload
sudo systemctl enable --now una-seller-api
sudo systemctl is-active una-seller-api
```
在 `sudoedit` 中填入服务器专用的 `DATABASE_URL`、`SUPABASE_URL`、`SUPABASE_PUBLISHABLE_KEY`。不要复制到 GitHub、日志或桌面程序。

**P0 / Issue #75：用户自行绑定云端 AI、翻译 Key（PR #77，独立授权后才部署）**

先审核/合并代码并确认生产备份，再单独批准执行 `backend/cmd/api/main.go` 对应的 `api migrate`（新表为私有的 `app.user_service_credentials`，版本文件 `0011`；未合并的 PR #66 使用 `0010`，两者的迁移在最终 main 合流后统一核对）。**不得在未授权时运行 migrate、重启生产 API 或试真实付费调用。**

`deploy/una-seller/api.env.example` 同步新增：
- `UNA_SELLER_SERVICE_CREDENTIALS_KEY`：在服务器内独立生成的随机 32 字节 Base64 主密钥（可用 `openssl rand -base64 32`），绝不复用 Mercado Libre Token 加密密钥；保管备份，权限仅限服务进程；留空会禁用所有账号 Key 管理功能，启动时明确 WARNING，客户端查询返回 503。
- `UNA_SELLER_SERVICE_CREDENTIALS_KEY_ID=v1`：每次正式换主密钥必须同时换 ID（例如 `v2`）。旧记录不会被自动删除或不安全降级；旧账号需重新绑定 Key，或者由负责人另行审批全量重加密流程。客户端看到“需重新绑定”的提示。严禁无计划更换或丢失主密钥。
- 用户可自行配置公开 HTTPS OpenAI-compatible Base URL，无需服务端逐域名审批。`AI_ALLOWED_BASE_URLS` 已停止使用；账号 AI transport 禁用代理和重定向，建立连接时解析、校验全部 DNS 地址并直接拨号到已校验的公网 IP。部署仍应配置网络出口隔离，防止云元数据和私有服务访问。仅支持标准 HTTPS 端口（可省略或显式 `:443`）。旧变量非空时启动记录通用 WARNING，不记录变量内容。
- **取消白名单部署检查（生产审批前）**：确认旧 `AI_ALLOWED_BASE_URLS` 已不再作为安全控制，计划清理残留配置；确认账号 AI 的 Go 服务可直接出网而非依赖 `HTTP_PROXY`/`HTTPS_PROXY`，并核实出口网络隔离（包括云元数据、私有网段及本机公开 IP 回流路径）；固定运维默认 AI 配置仍沿用旧 transport，不能用默认服务测试替代账号路径验证。真实 Provider 测试须另行授权。

### AI-CORE 整批部署门禁（生产上线必做）

AI-CORE 的账号凭据解析、Provider 构造和网络传输安全是跨文件闭环，**不得按单个文件挑拣覆盖，也不得把新旧版本文件混搭**。

- **首选方式：**从已审核的固定 `main` commit 构建完整 Go API 二进制；记录 Git commit SHA、构建产物 SHA-256 和部署前二进制 SHA-256。以完整二进制原子替换，不手工复制 Go 源文件到生产目录。
- **禁止方式：**只更新 `account_services.go`、只更新 `aicore.go`，或遗漏 `account_ai_transport.go`；也不得只替换 facade（例如 `ai_copy.go` / `translation.go`）而保留不匹配的底层实现。上述文件只是关键依赖链示例，不是可供人工拼装的完整文件清单。
- 如确实不能部署完整 `main`，必须以已审查的完整 AI-CORE 合并变更及其全部依赖为一个不可拆分的发布单元，先独立核对文件清单与构建来源；不得 cherry-pick 或覆盖其中的局部文件。
- 部署前确认构建版本来自同一个固定 commit；部署后记录运行二进制 SHA-256 与版本信息，并验证账号 AI 请求仍经过公开 HTTPS/443 校验、全部 DNS 地址检查、固定 IP 拨号、TLS 主机名验证、代理禁用和重定向禁用。
- 旧 `AI_ALLOWED_BASE_URLS` 已不再是安全控制；若生产环境仍设置该变量，启动 WARNING 属预期行为。按变更审批清理旧配置，不得把 WARNING 本身当成白名单仍生效的证据。
- 回滚也必须整体恢复上一版 Go API 二进制及对应配置，不允许只回滚上述依赖链中的个别文件。真实 Provider 外呼仍需单独授权。

- `TRANSLATION_PROVIDER`、`AI_API_KEY` 等原部署级变量仍供兼容及维护用；**启用用户 Key 模式后，未绑定的用户不能自动消费共享 Key 配额**。离线 CBT 类目全量翻译仍由独立运维配置运行，不使用用户的付费 Key。

按此前审批的 HTTPS/Go 服务流程重新加载配置后，先进行带 Bearer 的账号配置 GET（仅返回状态、不返回密钥），再由负责人手动测试一个已保存商品的云 AI；不得直接启动全词典批量翻译。操作日志仅记录 owner/kind/provider/绑定或删除事件，不能收集 Key 或用户输入。完成后仍需 Windows 集中 GUI 验收。

Supabase 数据库已建立 `app` schema，无需重新执行 migrate。连接串从 Supabase Dashboard → Connect 获取：服务器支持 IPv6 可选 Direct `:5432`；仅 IPv4 使用 **Session Pooler `:5432`**，均启用 TLS 校验（例如 `sslmode=verify-full`）。不要把 HTTP 代理用于 PostgreSQL 连接；若服务器访问 Auth 失败再单独核查服务器出站网络。

**本机验证：**
```sh
curl -i http://127.0.0.1:8787/healthz
curl -i http://127.0.0.1:8787/readyz
curl -i http://127.0.0.1:8787/api/v1/collections
```
正常预期分别 **200 / 200 / 401**（第三条故意不带 Token）。`/readyz` 已实现，仅检查 1 秒内 PG 连接池 Ping，未配置、不可用或关闭中返回 503；不核实迁移版本，不代表全部 Worker 或上游已就绪。若 `503` 或启动失败，先看 `sudo systemctl status una-seller-api` 与 `sudo journalctl -u una-seller-api -n 50 --no-pager`（分享前删去私密信息）。`UNA_SELLER_CLOUD=1` 会拒绝缺少 DB/Auth 环境配置的启动。

## 4. 为独立域名取得证书，随后启用 Nginx 反代
**先确认** `mkd.186512.xyz` 的 DNS 与 80/443 安全组、以及服务器没有同名 `server_name`。在初次签证书前，可以先为该域名创建一个只在 80 返回 404 的独立 Nginx vhost，运行 `sudo nginx -t` 后再重载；不能覆盖已有业务配置。使用 `sudo certbot --nginx -d mkd.186512.xyz` 签发 Let's Encrypt 证书；如果 Cloudflare 阻断 HTTP-01，则改用 DNS-01，不停止 Nginx。

**证书实际签发后**，对 Certbot 生成的同名站点文件做备份，再用 `deploy/una-seller/nginx-mkd.conf` 模板替换/合并**仅该域名**的 vhost 内容：
```sh
sudo cp /etc/nginx/sites-available/mkd.186512.xyz.conf /etc/nginx/sites-available/mkd.186512.xyz.conf.pre-una-seller
sudo install -m 0644 deploy/una-seller/nginx-mkd.conf /etc/nginx/sites-available/mkd.186512.xyz.conf
sudo nginx -t && sudo systemctl reload nginx
sudo certbot renew --dry-run
```
以上路径是假设 vhost 使用 `sites-available/mkd.186512.xyz.conf`；**必须先核对实际文件路径及 Certbot 编辑结果**再执行，不能盲目复制。确认证书文件路径与模板一致，Cloudflare 到源站的 TLS 使用 Full (strict)。模板的未知路径返回 404，敏感列表加 `Cache-Control: no-store`；`/healthz` 探针关闭 access log，`/readyz` 不设置公网代理 Location，按未知路径返回 404。实际线上 vhost 可能不同，受控升级时另行核对并执行 `nginx -t`，不可假定模板已部署。

## 5. 真正的外部验收（所有检查都需对准同一部署版本）
```sh
curl -i https://mkd.186512.xyz/healthz
curl -i https://mkd.186512.xyz/readyz
curl -i https://mkd.186512.xyz/api/v1/collections
```
预期 **200 / 404 / 401**（公网 readiness 404 是预期的隔离边界；PG readiness 只使用上述本机请求）。然后从新的 Windows 构建登录账号，检查右上角“服务正常”、采集箱空列表响应 **200**；不需要为了本轮验收创建测试商品或第二个账号。该登录后请求通过云端 API 获取商品，不能只凭 `/healthz` 200 宣称 DB/Auth 已通。

- 无 Token 不能读写；已验证登录后能看到属于自己的列表；Go 8787 不监听公网地址。
- 不影响既有 RSS 站点，Cloudflare 不缓存含认证的响应。
- macOS 与浏览器插件独立后续验收，不能冒充已通过。

### 站点显示偏好发布门禁（#228）

- 核对实际部署的 Go 版本、服务连接的数据库及运行角色，确认 0044 已具备所需权限且账号隔离通过；不能用数据库管理角色的结果代替。
- 仓库的 Nginx 模板与线上生效规则可能不同。只读核对实际 vhost、边缘代理和 Go 日志，确认 `/api/v1/account/store-site-visibility` 可转发到 Go、保留 Authorization，且不缓存账户响应。仅记录脱敏差异；补齐模板须独立评审，不直接覆盖现役 vhost。
- 用桌面应用真实 Origin 做 OPTIONS，预期 204、允许该 Origin、PUT 和必要请求头（Authorization、Content-Type）；匿名 GET 为 401，测试账号 Bearer GET 为 200。还须在使用同套网关配置的隔离环境以合成店铺实际 PUT、GET 读回、恢复原值并再次读回。预检和 GET 都通过不代表 PUT 可用；不要在生产为验证而修改用户偏好。
- 此门禁不覆盖店铺改名。该功能另验 PATCH、后端版本、0042 及隔离写入读回。缺证据则暂停发布，不把 CI 成功当作生产验收。

**限制：桌面应用依然直接访问 Supabase Auth。** 即使 Go API 已云端化，当前 Windows 网络若无法访问 Supabase Auth，登录/续签仍可能需要本机代理；本期不另做登录代理。

## 5.1 Auth 校验快路径（PR #81，待审核部署）

> 以下为 **PR #81 代码行为**，并非已经在 Ubuntu 服务器完成部署或真实性能验收；以实际部署 SHA 为准。

- **仅 4 类只读端点**启用快路径：`GET /api/v1/collections`、`GET /api/v1/collections/{uuid}`、`GET /api/v1/products`、`GET /api/v1/products/{uuid}`。UUID 必须通过现有 `ValidUserID` 校验。其他路径即使使用 GET（包括 `/working-draft`、`/cost`、店铺绑定/授权类接口）仍走 `/auth/v1/user` 实时验证；所有 POST、PUT、DELETE 等写操作也不走快路径。新路由不会自动进入白名单。
- 对 **HS256** Access Token：后端仍先以 Supabase `/auth/v1/user` 的成功响应确定身份，仅对上述只读端点缓存该 Token 的成功结果，最多 **30 秒**，且不会超过 Access Token 的 `exp`。缓存键为 Token 的 SHA-256 摘要、单进程内存有界，不持有 JWT 签名共享密钥；失效或失败不缓存。**残留风险**：若 Supabase 账号被删除或远端已拒绝某个 Token，快路径中仍已缓存的成功结果可能在余下 ≤30 秒内继续允许读取；写操作/其他敏感接口每次请求仍访问 Auth。普通客户端退出会清除本地凭据，但不能据此宣称已签发的 Access Token 立即全局失效。
- 对 **ES256 / RS256** Access Token：使用 Supabase 的公开 JWKS 验签并校验 `iss`、`aud`、`role`、`exp`、`iat`、`sub`。公钥缓存最多 10 分钟；未知 `kid` 触发受限刷新。允许 30 秒时钟偏差仅用于签发时间等校验，过期时间仍严格拒绝。空/异常 JWKS 不覆盖已有密钥集；JWKS 故障期间失败关闭，最多 30 秒负缓存限制重试洪峰。
- **排查办法**：先在本机已登录客户端内仅检查 Access Token *header* 的 `alg` / 是否有 `kid`；不要把完整 Access Token、Refresh Token、Authorization Header、签名密钥、完整账号会话截图写入日志或提交 PR。出现只读接口 `503` 时，检查 JWKS 网络与时钟/NTP；写接口 `503` 则优先检查远端 `/auth/v1/user` 可达性。必要时回滚该 PR 对应后端二进制，恢复全部接口远程验证，不需要修改 Supabase 密钥或清理数据库。
- 性能验收以部署后客户端 RTT / API Auth 耗时 / 数据库耗时 **P95** 为准。CI PASS 不能代替实机延迟与真实签名算法确认。

## Release migration failure recovery (offline)

A release rehearsal is evidence for its exact candidate SHA only; the synthetic 0052 baseline is not a production backup. The ordinary `api migrate` has a 15-second total Go context. For a release containing 0071, stop every old API/worker writer and use the explicitly approved offline budget, e.g. `api migrate --timeout 5m` (choose the bounded duration measured on a representative PG17 restore). Follow the [0071 binding cutover and paired-recovery gate](LISTING-BINDING-0071-CUTOVER.md); old binaries cannot run against the new seller-specific conflict targets. The default duration does not change. A timeout or nonzero exit can occur after earlier migration statements committed; neither a healthy previous revision nor `maintenance=true` proves the new schema is complete.

1. Stop the upgrade on any migration failure or ambiguous completion. Confirm the old and candidate API processes are stopped, all other writers/workers are isolated and no previous migration session or transaction is still active (including lock waits). Do not start the API to investigate a partially migrated schema.
2. Preserve the exact candidate binary/source and migration hashes, exit code, sanitized logs, pre-deploy encrypted database backup and old binary/config checksums. Verify the backup restore evidence and inspect the actual schema, constraints, privileges, worker state and affected data against the pre-deploy baseline. Do not infer rollback of all steps from the exit code.
3. Resolve the cause offline. Only after confirming no active migration and no unexpected partial data/schema discrepancy, and with the approved candidate, rerun the idempotent `api migrate` under the approved offline duration (15 seconds by default; use the previously rehearsed explicit budget for 0071, never extend it ad hoc). Recheck success and the full expected schema, ACL/RLS, sentinels and maintenance state before restarting. If incompatible/unknown data or repeated failures remain, HOLD for explicit reviewed recovery; do not edit historical SQL, manually patch the runtime row, widen timeouts or restore data autonomously.
4. For a previously published copy contract, follow [Drained maintenance reopen](WB-06E-FIRST-USE-ACTIVATION.md#drained-maintenance-reopen-already-published-contract) only after successful migration and actual offline isolation with the exact approved policy: `api copy-contract-reopen check`, then `apply-after-offline-approval` after explicit approval. Never manually change maintenance or replay an unknown send. Startup and Worker enablement remain separately approved.

A database restore or old binary restart after partial migration is not an automatic fallback. Require verified schema/binary compatibility, reconciled writes, the approved recoverable backup and a separately reviewed recovery decision.

## 6. 回滚
Go 服务可执行文件更新前备份上一版；需要回滚时恢复对应二进制并 `sudo systemctl restart una-seller-api`。Nginx 每次修改前备份新建的 `mkd` vhost，`nginx -t` 失败绝不 reload；已有其他站点保持原样。不要清空 Supabase 数据库或修改其他 Docker 容器。

**完成状态判定：** 仓库 CI 通过 = `CODE_READY`；Ubuntu 服务器进程、DNS、TLS、客户端 Bearer 读回均通过 = `CLOUD_DEPLOYED / PASS`。目前只提交代码与部署模板，尚无后者的实测证据。

## FIN-02A 预计利润上线门禁（PR #118）

仅在批准合并及生产升级后执行；不复制覆盖现有私有 env。顺序固定：备份与角色/锁检查 → 使用批准版本的 `api migrate` 应用 0023/0024/0025 → 两个采集开关均关闭启动 API 并核验健康及授权读写 → 单独启用 FX → 核验锁定汇率和缺失日回填 → 再启用 Billing。实际部署用同一服务的配置及运行角色，核对 0023 私有表读写权限；不得为解决权限错误开放匿名/客户端访问。使用 Session Pooler/Direct 连接，不使用 Transaction Pooler 运行持有会话 advisory lock 的 Billing collector。

- `UNA_SELLER_DAILY_FX_ENABLED=1`：30分钟采集，订单北京日固定参考汇率，先写不覆盖；默认关闭。核对真实提供方连通和已锁定行。
- `UNA_SELLER_BILLING_COLLECTOR_ENABLED=1`：默认关闭；必须有已配置 OAuth。#184 / #188 候选现行规范为启动即执行、首次定时轮次 5 分钟 + 37 秒，随后每 5 分钟检查到期任务；跨 scope 公平选取，每轮全局最多 10 单、2 分钟预算，同一 scope 独立合批；新 Billing 批次或 relation 订单启动前剩余不足 15 秒则延后。真实失败、429（含未发送共享冷却）和不确定崩溃预留保留 2 小时退避，明确未发送的本地 busy/中断退款并于下一正常周期重试。共享门禁仍遵守 Retry-After，不重置历史 retry_unix。观察 `collector.meli.billing pass result=... targets=... done=... review=... deferred=... retries=...` 脱敏日志（ok / partial / deferred / unavailable / persistence_failed / lock_busy）、429 退避、401 风险、目标查询耗时、前台延迟及订单/首页一致性。此处为候选规范，不代表已完成生产升级。
- 任一阶段失败暂停下一步；可单独关闭采集模块，保留已保存记录。未人工完成 Windows GUI 验收前不标记正式发布通过。上述开关的生产启用需明确批准。

**0023 权限说明：** 汇率是公共参考数据，但该表是后端私有且首次锁定后不可被客户端改写的财务输入。迁移刻意撤销 PUBLIC、anon、authenticated 及 service_role 的显式表权限并启用 RLS；不是遗漏授权。后端数据库运行角色应为适当的表所有者/获准私有角色，部署前用实际 DSN 验证读写能力；不要为了客户端读取而开放该表。正常 API 汇总仍由后端授权读取。此次仅说明既有权限设计，不变更迁移 SQL。
