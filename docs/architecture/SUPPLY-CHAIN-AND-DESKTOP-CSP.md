# 供应链与桌面 CSP 安全合同（隔离研发）

本切片不变更签名密钥、发布审批、Tag、OTA、业务权限、依赖版本或生产配置。未发布/部署。

## Actions 来源与固定策略

按 [GitHub Secure use reference](https://docs.github.com/en/actions/reference/security/secure-use) 的完整 SHA 固定建议，通过各官方仓库 Git refs 校验原 major tag 指向的提交（2026-12-24）。只固定仓库自身可执行 workflow 的 Action 引用；不将此视为依赖或间接 Action 全面无漏洞。

- actions/checkout v7: 3d3c42e5aac5ba805825da76410c181273ba90b1
- actions/setup-go v7: d8cbb8045d7f43706b9177cceb36c1f91a6644d5
- actions/setup-node v7: 8fccf151e3ba8038c300f83b40c8fd1e94f9c5ce
- actions/cache v4: 0057852bfaa89a56745cba8c7296529d2fc39830
- actions/upload-artifact v4: ea165f8d65b6e75b540449e92b4886f43607fa02
- actions/download-artifact v4: d3f86a106a0bac45b974a628896c90dbdf5c8093
- dtolnay/rust-toolchain: 原 stable 分支 e3de266d830a87de7ef0d2a8fd0427848d6e58f1，固定官方 master d915a31d3cb64096b97269d1c7dd6373c82e7d31。两个引用的 action.yml 仅工具链输入默认值/required 差异；按[上游说明](https://github.com/dtolnay/rust-toolchain#choice-of-full-length-commit-sha)必须固定 master 历史，显式 toolchain: stable 保持原工具链合同。未提升工具链版本要求。

现有 Shadow/WB06E 保留（仍有测试/历史证据依赖），不删归档或修改现有门禁。归档脚本不是可执行 GitHub workflow，原始 SHA/Tag 证据保留。

[Dependabot 官方 Actions 更新](https://docs.github.com/en/code-security/how-tos/secure-your-supply-chain/secure-your-dependencies/auto-update-actions)：周频建议更新 PR，人工核对源提交与版本、独立复审与既有 CI 后再批准；不自动合并或发布。

## 低频依赖漏洞检查

独立周频及可手动启动的主线只读报告；不触发每次 PR，不部署、无 secrets/写入权限/自动修复，不上传制品或凭据。只输出工具版本和漏洞检查结果。Go 使用 [govulncheck](https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck) v1.11.0（官方 Git tag 039e9e7ff8de846d324f0c5d818718b35cb10194，与 Go 1.26 支持匹配），npm 使用现有 Node 22.24.0 的 [npm audit](https://docs.npmjs.com/cli/audit.html/) 检查 lockfile 且不执行包脚本，Cargo 使用 [cargo-audit](https://github.com/rustsec/rustsec/tree/main/cargo-audit) 0.22.0（官方 Git tag b1cc21a867eb938d227a8f9b836c5c1261efa671），只读 Cargo.lock。漏洞数据库持续变化；命令失败或发现漏洞均保留红色报告并人工区分，报告通过也不是安全认证。首次真正漏洞扫描 NOT_RUN，待合并后首次计划报告取证。

## CSP 与真实运行边界

[Tauri CSP](https://v2.tauri.app/security/csp/) / [SecurityConfig](https://v2.tauri.app/reference/config/#securityconfig)：生产 csp 和开发 devCsp 分离。正式包只保留业务 HTTPS API、Supabase Auth、IPC 以及既有 asset/HTTPS/data 图片，不开放 8787 明文或 1420 HMR WebSocket。devCsp 保留原开发来源。

已有 workflow_dispatch.loopback_api=true 明确选择隔离本地 API 的非正式 QA 构建，单独覆盖 csp 仅增加 http://127.0.0.1:8787；非正式 signed smoke 同样受显式 workflow_dispatch+smoke+API 三重检查。Tag push 不进入覆盖路径，原正式签名配置/审批/Updater endpoint/制品身份不变。QA 日志明确记录覆盖，不能将此包作为正式发布。原生 WebView2/正式发布包实际安装验收 NOT_RUN；静态合同测试不替代原生业务验收。


## Historical offline gate correction (2026-12-24)

The original BASE `92656f6c046036e619abd97ee7be33e097e4c4ed` already contained eight live WH acceptance steps while the retired experiment contains the original four. The stale offline fixture did not account for the later U4.4/U4.5 and artifact steps. [Original offline failure](https://github.com/Fan6512/una-seller/actions/runs/51487233020/job/159113980761) is preserved. The corrected contract names all eight steps in order, compares each of the original four nonempty shell bodies to the retained archive, checks the later two complete shell bodies by stable newline-normalized SHA-256, and verifies their execution conditions and both raw-log upload steps including `always()` and 30-day retention. A deliberate change to a later gate requires review of its full body and the corresponding hash; the executed workflow itself is unchanged by this fixture correction.

[Original WH failure](https://github.com/Fan6512/una-seller/actions/runs/51487232969/job/159113980491) at the initial candidate `65ed4906d833b4d1be43e7afb82d2b867babb08b`: A2/A3 open_r500, 1000 sent, 666 ACK, 334 HTTP503 (326 pre-enqueue, 8 persistence unresolved, two present and six absent at the readback fence). The stage was untraced and does not establish an exact COMMIT root cause. The historical latest prior successful WH PR run [51231447418](https://github.com/Fan6512/una-seller/actions/runs/51231447418) on `37c0d615b16de48580fdaea12d8cfeedf3d7fd3f` has an identical `backend/internal/notifications` tree and WH workflow to BASE before the action pins; it is evidence of the prior baseline only, not a pass for this candidate. There was no main-branch run returned by the workflow history query (the workflow is PR-path-triggered or manually dispatched). No main run was triggered. The 400 ms, UNKNOWN and all other performance gates remain unchanged; no #304 reopening.

Dependabot groups GitHub Actions version updates into one weekly proposal with `open-pull-requests-limit: 1`; manual review remains required. GitHub security-update PRs have a separate limit, so this is not a promise of at most one security alert PR. See [official grouping options](https://docs.github.com/en/code-security/reference/supply-chain-security/dependabot-options-reference). The first real dependency report remains NOT_RUN until main is merged and the main-only workflow is separately run.
