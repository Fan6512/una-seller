# V1.0.0-beta.2 Windows 集成验收记录

## 目标与边界

- 候选版本：`1.0.0-beta.2`（界面显示 V1.0 测试版）。
- 本轮候选源码以本 PR 的精确 HEAD SHA 为准；只有该 SHA 的 Windows Actions 产物可作为本轮证据。
- 本候选用于 Windows 集成验收，不是正式发布，不公开 Release，不推送生产 OTA。
- 保留 `desktop-test-v1.0.0-beta.1`、其 Draft Release 和全部资产，不覆盖、不移动、不删除。
- 不执行生产迁移、部署、真实订单同步、刊登、复制入库、采购、退款或任何会改变生产数据的操作。

## 构建证据

本 PR 的新增根级 QA 文档触发 Windows workflow 的 `signed_smoke` 范围：

- Windows x64 NSIS 安装包和桌面 EXE 由 Windows runner 实际构建。
- 使用本次 workflow 临时生成的 Tauri updater 密钥；不读取 `desktop-production` 的正式签名密钥。
- Artifact 名称：`una-seller-updater-smoke`，保留期 1 天。
- Artifact 应包含 NSIS 安装包、对应 `.sig`、`una-seller.exe` 和 `updater.pub.b64`。
- `.sig` 是 Tauri updater 签名，不等于 Windows Authenticode 代码签名；不得据此声称 SmartScreen/发布者身份已验证。
- 临时 updater 公钥只用于解释和验证本次候选产物；不得用于正式版本或生产更新源。
- 本模式不构建随包本地 Go API；默认 API 目标沿用桌面正式配置。生产数据检查只允许只读操作。

## 验收步骤

### A. 制品与版本身份

- [ ] Actions run 的 `head_sha` 与 PR HEAD 完全一致。
- [ ] Windows job 真正执行并 SUCCESS；不是 SKIPPED、REUSED 或仅 scope PASS。
- [ ] 下载 Artifact 后确认四类文件齐全；记录安装包与 EXE 的 SHA-256。
- [ ] 文件版本、安装器显示版本、应用内版本均为 `1.0.0-beta.2`。
- [ ] 记录 Windows 版本/Build、CPU 架构、WebView2 Runtime 版本和显示缩放比例。

### B. 安装、升级与恢复

- [ ] 在专用 Windows 测试机/测试 Windows 用户下执行全新安装，确认安装目录、开始菜单入口、卸载项。
- [ ] 从已安装的 Beta.1 或 V0.8 测试版本执行 NSIS 覆盖安装，确认安装成功、应用数据目录和登录状态按预期保留。
- [ ] 首次启动、关闭、重新打开、Windows 重启后再次启动均正常。
- [ ] 不通过本候选的应用内 updater 升级旧 Beta.1：本候选使用临时 updater key，与 Beta.1 的受管 updater key 不同。生产密钥的升级链路另设门禁。
- [ ] 卸载/回滚只在确认本地数据备份与恢复方式后执行；不删除用户数据目录。

### C. WebView2、窗口与输入

- [ ] WebView2 正常初始化，无白屏、黑屏、崩溃或控制台持续错误。
- [ ] 窗口最小尺寸 780×540、最大化、还原、连续拖动缩放正常；没有横向溢出或控件遮挡。
- [ ] 在 100%、125%、150%、200% DPI 下检查侧栏、顶栏动态岛、弹窗、表格、图片墙和详情面板。
- [ ] 中文输入法组合输入、候选选择、Enter/Esc、Tab/Shift+Tab、焦点恢复正常；输入过程中不误提交、不误关闭 Dialog。
- [ ] 复制、粘贴、快捷键、滚动与 Tooltip 不遮挡主要操作。

### D. 业务集成（生产只读）

- [ ] 登录、自动恢复会话、退出及重新登录正常；不截取或分享 Token、密码、数据库连接串。
- [ ] 订单列表、订单详情、物流时间轴、预计利润/已核实利润标签可读取；未知金额继续显示“待核实”，不伪造数值。
- [ ] 店铺/站点切换正确隔离数据；已刊登商品 Family/Listing 切换、当前页搜索、图片加载和详情展开正常。
- [ ] 商品箱、采集箱和定价设置只做读取/查看；不得保存、删除、刊登、复制或触发后台同步。
- [ ] Ding 后台任务胶囊在已有安全任务样本下检查进度、阶段、收起/展开和结束态；没有隔离样本时记为 NOT_RUN，不启动真实全量任务。

### E. 稳定性与证据

- [ ] 连续使用至少 30 分钟无崩溃、无持续高 CPU/内存异常、无明显 UI 卡死。
- [ ] 应用关闭重开后窗口、登录会话和本地偏好符合预期。
- [ ] 对 FAIL/BLOCKED 项记录复现步骤、截图、时间、候选 SHA 和日志；截图不得包含凭据或个人敏感信息。
- [ ] 每项结果只允许标记 PASS / FAIL / BLOCKED / NOT_RUN；未实际执行的项目不得标记 PASS。

## 最终发布门禁（本候选不包含）

1. 本轮 Windows GUI 集成检查全部完成并独立复审。
2. 另行批准正式受管 updater key 的签名候选构建，核对签名与 Release Draft 资产；不得复用本轮临时 key。
3. 使用两个同一受管密钥签名的递增版本，独立验收应用内升级、稍后安装、重启、签名拒绝、网络异常和数据保留。
4. 明确批准后才可公开 Release / OTA；在此之前保持 HOLD。
