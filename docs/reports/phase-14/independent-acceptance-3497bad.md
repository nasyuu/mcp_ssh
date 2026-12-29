# MSSH V1.0 Phase 14 独立验收报告（最终候选 3497bad）

- 候选提交：`3497badacde94cf6dc5f8be7d4669a4f0c047771`（main HEAD；D15 修复 `a76a9f5`，其后文档提交 `3497bad`）
- 范围：`2ea374e..3497bad` 含已合入的 `fix/codex-v1-closeout` 安全/隔离/审批持久化/CLI 修复 17 个提交、D13 覆盖率补测 `095c308`、D14 静态门禁修复 `1b627d0`、D15 `daemon.stop` 时序修复 `a76a9f5` 及相关验收/状态文档；相对 `07375dd` 仅 `a76a9f5` 代码/测试修改 + 状态文档（6 文件 +58/-2）。本轮完整候选纳入 codex closeout 合入，不将其误记为“仅测试增量”。
- 独立工作树/分支：`/Users/nasyuu/Code/mcp_ssh-wt/qa-3497bad`，`feature/qa-3497bad`（基于 3497bad；不修改实现代码、测试代码、验收标准与共享状态表，不推送 main；仅新增本报告与 `docs/reports/phase-14/evidence/3497bad/`）
- 日期：2026-12-30；验收人：Agent 7 独立验收（qa-verifier）
- 开发者自测引用：`docs/tasks/progress.md` D14/D15 行；`docs/requirements/traceability.md` Q150（:156）/Q201（:207）；`docs/reports/phase-14/defect-fixes.md`、`docs/reports/phase-14/remediation-2026-12-29.md`、`docs/reports/phase-14/remediation-48fbf74-followup.md`；本轮 `acceptance/acceptance.md` 由独立 `make acceptance` 在候选 3497bad 上生成
- 环境：macOS 27.3 build 26C62，darwin/arm64，10 CPU；go1.27.5；golangci-lint 2.16.0；staticcheck 2026.2.2；模型 deepseek-flash；全部为仓库内隔离夹具（回环 SSH、临时文件库、假容器/K8s 后端），无真实主机、真实凭据或个人配置

## 结论

**通过（Phase 14d 可签收）。** 在候选 `3497bad` 上独立复跑的全部门禁通过：静态检查 6 项全过（`golangci-lint run ./...` 0 issues）；全仓普通 `go test -count=1 ./...` EXIT=0（73 包 ok、0 FAIL）；全仓 `go test -race -count=1 ./...` **连续三轮均 EXIT=0**（73 包 ok、0 FAIL、0 DATA RACE）；`make acceptance` EXIT=0，**9/9 套件 PASS**，5097 用例（5078 过、0 败、19 跳），11 项环境受限 NOT VERIFIED；Q201 覆盖率总体语句 **89.6%**、估算行 **40533/44879 = 90.3%**，`internal/sshx` 语句 **87.8%**、估算行 **507/577 = 87.9%**，总目标 85% 与全部模块目标均达标。**D1–D15 全部关闭**，无未关闭缺陷、无 P0 缺陷、无新 P1 阻断项。

**发布就绪说明：** 本结论支持签收 Phase 14d（隔离夹具范围）；**不构成全环境正式发布结论**。Q218（至少 50 条自然语言 Agent 评测）与验收报告 11 项环境受限项（真实 Windows/Linux 服务、真实 Keychain、真实容器/K8s 集群、真实远端矩阵、72 小时稳定性、正式签名/在线发布等）仍为 **NOT VERIFIED**，不得记为 PASS，需主控在发布决策中另行验收或接受残余风险。

## 任务、范围与排除

- 任务：在 main HEAD `3497bad` 上独立复验 Phase 14d 最终候选，包括全仓静态、普通测试、竞态测试、覆盖率（Q201）、`make acceptance`，D14（静态 lint 门禁）与 D15（`daemon.stop` 响应/关闭竞争）修复复验，D8/D2/D10/D11/D12 与既有 flaky 定向回归，以及 codex closeout 安全变更（重点 `f7bcd83`、`3e5ecff`、`09a797b`、`01a11d3`）的定向回归；复核 08.3e/08.3f、09–11、14–24 的 Q/AT（含 17 `mssh_host`、15 `mssh_plan`、16 `mssh_audit`、19 原生写逐动作审批与无默认授权、23 工具目录 24 注册 = 23 目录独立名 + `mssh_command`、Q218 与真实环境项）。
- 范围：本地隔离夹具与固定候选 3497bad；范围含 `2ea374e..3497bad` 的 codex closeout 合入、D13/D14/D15 修复及文档；不实现被验收功能，不改实现/测试代码、验收标准和共享状态表。
- 排除：真实远端 Linux/多 Shell/跳板矩阵、原生 Windows/Linux 服务、真实 Keychain、真实容器/K8s 集群、72 小时连续运行、模型评测与正式签名/在线发布，均因环境缺失记 NOT VERIFIED（见 acceptance 报告 11 项）。

## 前置、重放与清理

- 前置：`git fetch origin` 后确认 main HEAD = `3497badacde94cf6dc5f8be7d4669a4f0c047771`；新建独立 worktree/branch，工作树干净；`git diff 07375dd..3497bad` 复核：代码/测试仅 `internal/daemon/daemon.go`、`internal/ipc/server.go`、`internal/ipc/server_test.go`（`a76a9f5`），另 3 个状态文档。
- 全部命令在 `/tmp/qa-349/` 留存原始输出并复制到证据目录；耗时来自 `/usr/bin/time` 或测试自身 `real`。
- 清理：`make acceptance` 与定向测试均使用 `t.TempDir()`/独立回环端口并在结束时关闭；本轮全部后台测试结束后检查无遗留 `go test`/`mssh-acceptance` 进程。
- 重放命令：
  - `gofmt -l .`；`gofmt -s -l .`；`go vet ./...`；`staticcheck ./...`；`golangci-lint run ./...`；`go build ./...`
  - `go test -count=1 ./...`
  - `go test -race -count=1 ./...`（连续 3 轮）
  - `ACCEPTANCE_OUT=/tmp/qa-349/acceptance make acceptance`
  - `go test -count=1 -p 1 -coverprofile=/tmp/qa-349/coverage.out ./...`；`go tool cover -func=/tmp/qa-349/coverage.out`；将 profile 首行改为 `mode: atomic` 后 `awk -f scripts/coverage-lines.awk` 计算估算行覆盖
  - D15：`go test -race -count=500 -run '^TestCovCli2DaemonRunForegroundAndLogFile$|^TestCovCli2DaemonStatusAndLifecycle$' ./internal/cli`；`go test -race -count=500 -run '^TestCovCli2DaemonStatusAndLifecycle$' ./internal/cli`；`go test -race -count=200 -run '^TestAfterResponseRunsAfterReplyFrame$' ./internal/ipc`；`go test -race -count=1 ./internal/ipc ./internal/daemon/... ./internal/cli`
  - 其余定向命令见下文表格与证据日志文件名（`/tmp/qa-349/` 与证据目录同名文件）

## 基础门禁（3497bad）

| 检查 | 环境 | 命令 | 预期 | 实测与退出码 | 证据 |
|---|---|---|---|---|---|
| 格式 | 隔离 worktree | `gofmt -l .`；`gofmt -s -l .` | 无输出 | 无输出，两项 EXIT=0 | `static.txt` |
| vet/staticcheck/lint/build | 同上 | `go vet ./...`；`staticcheck ./...`；`golangci-lint run ./...`；`go build ./...` | 0 issues / 成功 | vet/staticcheck 无输出 EXIT=0；lint `0 issues.` EXIT=0；build EXIT=0 | `static.txt` |
| 全仓普通测试 | 同上（与 coverage、acceptance 并行带载） | `go test -count=1 ./...` | 全 ok | **EXIT=0，73 包 ok、0 FAIL，real 141.75s** | `gotest.txt` |
| 全仓竞态测试（3 轮） | 同上（与 acceptance 并行带载） | `go test -race -count=1 ./...` ×3 | 全 ok、无 DATA RACE | **三轮均 EXIT=0，73 包 ok、0 FAIL、0 DATA RACE**；real 189.16s / 183.13s / 184.38s | `gorace1.txt`、`gorace2.txt`、`gorace3.txt` |
| 覆盖率命令 | 同上 | 见上 | 全 ok | EXIT=0，73 包 ok、0 FAIL；语句总 89.6%、估算行 40533/44879=90.3%；sshx 语句 87.8%/行 87.9% 达标 | `coverage-raw.txt`、`coverage.out`、`coverage-func.txt`、`coverage-lines.txt` |
| 验收套件 | 同上（与全仓测试并行带载） | `ACCEPTANCE_OUT=/tmp/qa-349/acceptance make acceptance` | 全 PASS | **EXIT=0，9/9 套件 PASS**；5097 用例（5078 过、0 败、19 跳）；11 项 NOT VERIFIED | `acceptance.txt`、`acceptance/` |

说明：本轮全仓普通测试、coverage 命令、`make acceptance` 与 `-race` 三轮存在并发带载（coverage 与 acceptance、普通/race 同时运行），所有门禁仍通过，未出现 D2/D8/D10/D11/D15 症状；带载下无 DATA RACE 与失败。

### 验收套件明细（独立复跑）

| 套件 | 状态 | 通过 | 失败 | 跳过 |
|---|---|---|---|---|
| ssh | PASS | 240 | 0 | 0 |
| session | PASS | 750 | 0 | 0 |
| transfer | PASS | 677 | 0 | 3 |
| log | PASS | 587 | 0 | 5 |
| container | PASS | 850 | 0 | 3 |
| k8s | PASS | 874 | 0 | 3 |
| mcp | PASS | 224 | 0 | 2 |
| security | PASS | 876 | 0 | 3 |
| performance | PASS | 0 | 0 | 0 |

（`acceptance/acceptance.md` 标题固定为“开发自测”，但内容为本轮独立 `make acceptance` 在候选 3497bad 上生成，提交/分支与证据一致；`make acceptance` EXIT=0，real 615.55s。）

### 覆盖率（Q201）

- 总体：语句覆盖 **89.6%**（目标 85%）、估算行覆盖 **40533/44879 = 90.3%**（目标 85%）；覆盖率命令 EXIT=0、73 包 ok。
- 分模块语句覆盖（`coverage-raw.txt`）：approval 98.6（≥95）、vault 96.3（≥95）、redact 97.9（≥95）、policy 98.8（≥95）；session 90.7（≥90）、task 91.2（≥90）、config 91.2（≥90）；files 90.6（≥85）、transfer 88.1（≥85）、logsource 91.8（≥85）、logwatch 90.2（≥85）、mcpserver 93.7（≥85）、**sshx 87.8（≥85）**；cli 92.6（≥80）、container 83.6（≥80）、cluster 89.6（≥80）；tui 91.3（≥70）；app 86.0。
- 估算行（`scripts/coverage-lines.awk`）：total 40533/44879=90.3%；**`mssh/internal/sshx 507/577 = 87.9%`**；approval 98.6、vault 96.3、redact 97.9、policy 98.8、session 90.7、task 91.2、config 91.2、files 90.6、transfer 88.1、logsource 91.8、logwatch 90.2、mcpserver 93.7、cli 92.6、container 83.6、cluster 89.6、tui 91.3、app 86.0 均达标。
- 对照 `docs/testing/test-plan.md:19` 的全部阈值：策略审批/凭据脱敏 ≥95、session/task/config ≥90、files/transfer/logsource/logwatch/sshx/mcpserver ≥85、cli/container/cluster ≥80、tui ≥70、总 ≥85；全部满足，**Q201 PASS**。sshx 低覆盖函数（`coverage-func.txt`）主要为 `loadSigner` 69.2、`Stop` 70.0、`WriteInput` 72.7、`Signal` 73.7、`dialHop` 74.1、`handshake` 76.2、`Ping` 80.0，但模块整体已达标。
- 历史轮次记录（`history-07375dd/coverage-*`、`history-07375dd/baseline-02a3d0c/`）：07375dd 为 89.6%/90.3%、sshx 87.8%/87.7%；02a3d0c 为 89.6%/90.3%、sshx 87.8%/87.9%（02a3d0c 另有 D14 lint 9 条失败，07375dd 已修复）。

## Q/AT 复核

环境均为隔离夹具；候选 3497bad 相对 2ea374e 的变更包含 codex closeout 安全/隔离/审批/CLI 修复、D13 覆盖补测、D14 静态修复与 D15 时序修复；前轮已审的 08.3–24 实现与 schema（`mssh_host` 动作/schema、`mssh_plan`、`mssh_audit`、原生写逐动作审批与无默认授权、工具目录 23+1）在本轮以全仓测试、race×3、acceptance、P0/P1 与安全定向复核。

| Q / AT | 环境 | 步骤 | 预期 | 实测与退出码 | 证据 | 结论 |
|---|---|---|---|---|---|---|
| Q90、Q96（08.3e 切层后有界编辑） | 隔离 | 全仓测试/race×3、acceptance session、P0/P1 定向 | 审批绑定摘要/用户/层，拒绝未审批编辑 | 全仓 EXIT=0；race×3 EXIT=0；acceptance session 750/0；`TestSwitchedSessionEditApprovalBoundToDigest` race×3 PASS | `gotest.txt`、`gorace1-3.txt`、`acceptance/`、`app-security-race3.txt` | PASS |
| Q96（08.3f 切层后流式传输） | 隔离 | 全仓测试/race×3、acceptance transfer、D10 定向 | 分块/清理/两端校验/暂停恢复/未验证层拒绝 | acceptance transfer 677/0/3；`TestSwitchedSessionTransferAsyncPauseResume -race -count=10` 20/20 PASS（223.237s）；全仓/race×3 PASS | `acceptance/`、`d10-pause-race10.txt`、`gorace1-3.txt` | PASS |
| Q85、Q87、Q91、Q94、Q96（09–11） | 隔离 | 全仓测试/race×3、acceptance transfer/log | 传输完整性、断点续传、日志/监听一致性 | 全仓 EXIT=0；race×3 EXIT=0；acceptance transfer 677、log 587 全过 | `gotest.txt`、`gorace1-3.txt`、`acceptance/` | PASS |
| Q97、Q131（14 审批/计划基础） | 隔离 | P0/P1 定向（失败关闭、单次消费、策略拒绝、修订冲突） | 风险命令需审批、绑定计划/摘要、拒绝即不执行 | `TestPlanRevisionChangeConflictsBeforeExecution`、`TestHostChangeApprovalBindingAndRevisionConflict` 等 app 18 项 race×3 PASS；全仓/race×3/acceptance PASS | `app-security-race3.txt`、`gotest.txt`、`gorace1-3.txt` | PASS |
| Q97、Q150（15 `mssh_plan`） | 隔离 | 工具注册/schema、计划修订冲突、审批后执行 | 计划-审批-执行绑定，修订变化不执行；full 含 `mssh_plan` | PlanRevision 定向 PASS；`TestPlanCLICommands`/`TestPlanCreatePreservesRemoteTargets` race PASS；全仓含 `TestV1CatalogEntriesMapToRegisteredTools`/`TestPresetsPublishExactBaseline` PASS；acceptance mcp 224/0/2 | `app-security-race3.txt`、`cli-target-race.txt`、`gorace1-3.txt`、`acceptance/` | PASS |
| Q144、Q145、Q150（16 `mssh_audit`） | 隔离 | 审计查询范围/过滤/分页/脱敏/导出拒绝、工具注册 | 按范围重新脱敏、隐藏链字段、拒绝导出与非法参数 | `TestQueryAuditScopingAndFilters` race×3 PASS；全仓 mcpserver/audit 测试、race×3、acceptance mcp PASS；`mssh_audit` 已注册 | `app-security-race3.txt`、`codex-pkgs-race.txt`、`gorace1-3.txt`、`acceptance/` | PASS |
| Q7–Q9、Q150（17 `mssh_host`） | 隔离 | P0/P1 定向 + MCP 工具/schema + 策略 | 临时凭据仅本次调用；动作枚举/参数严格；写无默认授权、删除按模式基线；预览/审批/修订冲突 | `TestHostChangeApprovalBindingAndRevisionConflict` race×3 PASS；全仓/race×3 含 host/MCP 工具测试 PASS；acceptance mcp 224/0/2；`mssh_host` 注册于 full（24） | `app-security-race3.txt`、`gotest.txt`、`gorace1-3.txt`、`acceptance/` | PASS |
| Q100、Q140（18 原生读） | 隔离 | 原生读定向、身份门禁 | 仅只读、受策略与身份约束，不越权 | `TestNativeReadRejectsRemoteHost`/`TestNativeReadRequiresIndependentAuthorization`/`TestNativeReadUnavailableAndPermissionFailures` race×3 PASS；全仓/race×3/acceptance PASS | `app-security-race3.txt`、`gotest.txt`、`gorace1-3.txt` | PASS |
| Q100、Q140（19 原生写） | 隔离 | 逐动作审批、无默认授权、取消/错误/CLI 退出码定向 | 每个写动作独立审批、不凭默认授权、失败关闭 | `TestNativeWrite*` 6 项 race×3 PASS；全仓/race×3/acceptance PASS | `app-security-race3.txt`、`gotest.txt`、`gorace1-3.txt`、`acceptance/` | PASS |
| Q102、Q103（20 容器 stdin/持久 Shell） | 隔离 | acceptance container、全仓测试/race×3 | 远端容器 stdin 与 shell 能力符合文档 | acceptance container 850/0/3；全仓/race×3 PASS | `acceptance/`、`gorace1-3.txt` | PASS |
| Q58、Q75（21 压缩日志/有界读取） | 隔离 | acceptance log、全仓测试/race×3、logwatch 定向 | 压缩/轮转/系统/容器源统一查询，本地有界缓冲与背压 | acceptance log 587/0/5；全仓/race×3 PASS；`codex-pkgs-race` logwatch 包 PASS | `acceptance/`、`codex-pkgs-race.txt`、`gorace1-3.txt` | PASS |
| Q63、Q75（22 单次查询/行与事件语义） | 隔离 | acceptance log、全仓测试/race×3 | 行模式分页独立、上下文不跨源、字节预算可续 | acceptance log 587/0/5；全仓/race×3 PASS（logsource 查询测试） | `acceptance/`、`gorace1-3.txt` | PASS |
| Q148–Q153、Q218（23 工具目录/预设/schema） | 隔离 | 目录映射与预设精确基线测试、acceptance mcp、文档审查 | 23 个独立工具名 + 既有 `mssh_command` = 24 注册；预设 exact baseline；discover 不扩权；Q218 需模型评测环境 | 全仓/race×3 含 `TestV1CatalogEntriesMapToRegisteredTools`、`TestPresetsPublishExactBaseline` PASS；full=24、deployment=21；acceptance mcp 224/0/2 | `gorace1-3.txt`、`acceptance/`、`scope.txt` | **Q148–Q153 PASS；Q218 NOT VERIFIED** |
| Q134、Q143（24 钥匙串/凭据写入） | 隔离 | acceptance security、全仓/race×3、vault 包 race | 文件凭据库写入/轮换/绑定；系统钥匙串需真实环境 | acceptance security 876/0/3（3 项跳过含真实 Keychain）；`codex-pkgs-race` vault 包 PASS；file 凭据库隔离测试 PASS | `acceptance/`、`codex-pkgs-race.txt`、`gorace1-3.txt` | **隔离 PASS；真实 Keychain NOT VERIFIED** |
| Q201（覆盖率 85%/模块目标） | 隔离 | 覆盖率命令 + 语句/行统计 | 总体 ≥85%、各模块达标 | 命令 EXIT=0、73 ok；总语句 89.6%、行 40533/44879=90.3%；sshx 语句 87.8%、行 507/577=87.9%（≥85）；其余模块达标 | `coverage-raw.txt`、`coverage-lines.txt`、`coverage-func.txt`、`coverage.out` | **PASS** |
| Q129、Q133（审批吊销持久化、TUI 紧急停止） | 隔离 | 安全定向 + 全仓/race×3 + acceptance | 吊销跨重启生效；紧急停止未确认任务 | `TestApprovalRevocationSurvivesRestart` race×3 PASS；`codex-pkgs-race` approval/storage PASS；tui/repl race PASS；acceptance security/session PASS | `app-security-race3.txt`、`codex-pkgs-race.txt`、`tui-repl-race.txt` | PASS |
| Q60、Q66/Q67/Q68、Q73/Q74（诊断日志发现/捕获隔离、logwatch 有界与恢复/触发） | 隔离 | diagnostics 定向、logwatch 包 race、全仓/acceptance | 捕获按注册隔离；日志发现受限；有界读取/恢复/触发正确 | `diagnostics-race.txt` PASS（CaptureIsolatedByRegistration、LogDiscoveryUnderFilePolicy、Diagnostics*、Checkpoint）；`codex-pkgs-race` logwatch PASS；acceptance log PASS | `diagnostics-race.txt`、`codex-pkgs-race.txt`、`acceptance/` | PASS |
| Q190（i18n）、Q126（allow_shell 上限） | 隔离 | CLI/REPL/TUI 语言定向、policy/connect 包 race、临时 scratch 测试 | 中英文目录接线；shell 上限在任何模式与规则前强制拒绝越级 | `TestInterfaceLanguage`/`TestRestoreConfirmationLanguage` race PASS；`codex-pkgs-race` policy/connect PASS；`TestQAScratchAllowShellCeiling` PASS（debug/operations 下 L3 越级均 Deny 且 reason 含 allow_shell；显式 allow 规则不能绕过） | `cli-target-race.txt`、`tui-repl-race.txt`、`codex-pkgs-race.txt`、`scratch-ceiling.txt` | PASS |
| Q193/Q194（发布签名/工件绑定） | 隔离 | `cmd/mssh-release` 包 race、upgrade 签名测试、全仓/acceptance | 校验 manifest 工件 sha256/size、SBOM 绑定签名；签名不能被未签名清单替代 | `codex-pkgs-race`（含 `cmd/mssh-release`、upgrade）PASS；全仓/race×3/acceptance PASS | `codex-pkgs-race.txt`、`gorace1-3.txt`、`acceptance/` | **隔离 PASS；正式签名/在线发布 NOT VERIFIED** |
| Q7–Q9 同步计划（fd4455a，08c Q97/Q131） | 隔离 | `TestPlanCreatePreservesRemoteTargets`、`TestPlanCLICommands`、全仓/race×3 | 同步计划保留两个主机身份 | `cli-target-race.txt` PASS；全仓/race×3 PASS | `cli-target-race.txt`、`gorace1-3.txt` | PASS |
| Q205×2、Q209、Q212、Q215、Q216、Q217、Q218、Q219、Q220、Q199 | 环境受限 | acceptance 报告未验证项 | 真实平台/权限/发布能力 | 均 NOT VERIFIED，不计通过 | `acceptance/acceptance.md` | **NOT VERIFIED** |
| Windows 专用路径（01a11d3 `freeBytes`、d081f49 Windows SID、85740d6 Windows 任务 XML） | 环境受限 | 代码审查 + darwin 全仓/定向 + 交叉编译由构建覆盖 | Windows 真机行为 | darwin 隔离测试 PASS；未在原生 Windows 运行，Windows 真机行为 NOT VERIFIED | `codex-pkgs-race.txt`、`gotest.txt` | **隔离 PASS；Windows 真机 NOT VERIFIED** |

## codex closeout 安全变更定向回归

| 提交 | 变更要点 | 定向验证 | 结果 |
|---|---|---|---|
| `f7bcd83` | 每请求人证、审批 subject 校验、审计降级时阻断高风险变更、按范围重新脱敏；`handover force`/审批需人证；审计健康检查在消费审批前 | `TestAuthorizeSubjectBeforeUse`、`TestAuditOutageBlocksChangesUntilRecovery` race×3；`codex-pkgs-race`（approval/storage/audit/session/daemon/api）；全仓/race×3/acceptance | PASS（无越权、无默认授权；代码审查未发现绕过） |
| `3e5ecff` | `allow_shell` 上限在规则前强制；池化连接按 principal/human 隔离并限流；session.list/get/handover 访问隔离 | `TestLayersVerifyAndUnknownIdentityPausesWrites`、`TestSessionTaskAndHandoverFlow`（`codex-pkgs-race` daemon/api 包）、policy/connect/session 包 race；scratch `TestQAScratchAllowShellCeiling` PASS；全仓/acceptance | PASS（L3 越级在 debug/operations 均 Deny；规则不能绕过；连接超限 fail-closed） |
| `09a797b` | 审批吊销持久化（migration 003）、过期/单次消费/状态校验 | `TestApprovalRevocationSurvivesRestart` race×3；`codex-pkgs-race` approval/storage/daemon/api；acceptance security | PASS |
| `01a11d3` | Windows `GetDiskFreeSpaceExW` 磁盘空间 | 全仓/race×3、acceptance；未在原生 Windows 运行 | 隔离 PASS；Windows 真机 NOT VERIFIED |
| `d081f49` | Windows 凭据变更校验当前 SID | `codex-pkgs-race` vault PASS；Windows 真机未运行 | 隔离 PASS；Windows 真机 NOT VERIFIED |
| `747cc82` | 发布 manifest 签名、工件/SBOM 哈希绑定 | `codex-pkgs-race`（含 `cmd/mssh-release`、upgrade）PASS；全仓/acceptance | 隔离 PASS；正式发布 NOT VERIFIED |
| `6ed3b34`、`c9f497b`、`c0758c1`、`289a09b`、`f90776e`、`85740d6`、`3a5bb03` | 捕获按注册隔离；logwatch 有界/恢复/触发；TUI 紧急停止；诊断日志发现；备份/配置/Windows 任务 XML；i18n 接线 | `diagnostics-race`、`codex-pkgs-race`（logwatch/backup/config/userservice）、`tui-repl-race`、`cli-target-race`、全仓/race×3/acceptance | 隔离 PASS（Windows 真机路径 NOT VERIFIED） |
| `6824bb4`、`892b19d`、`1300fe4`、`fd4455a` | CLI/app K8s 修复；MCP/会话/转发/分页；inspect/termkeys/executor；同步计划双主机身份 | 全仓/race×3、acceptance、`cli-target-race`、`diagnostics-race`、D10/D11 定向 | PASS（隔离） |

## D10–D12 与既有 flaky 回归（3497bad）

| 测试 | 本轮步骤 | 结果 | 判读 |
|---|---|---|---|
| `internal/app TestSwitchedSessionTransferAsyncPauseResume`（D10 症状） | `-race -count=10`；全仓 race×3；acceptance session | ok 223.237s，EXIT=0（20 子测试）；全仓/验收全过 | 不复现；D10 保持关闭 |
| `internal/executor TestExecExecutorInterruptThroughEngine`（D11 症状） | `-race -count=20`；全仓/acceptance | ok 1.765s，EXIT=0（20/20）；全仓/验收全过 | 不复现；D11 保持关闭 |
| `internal/sshx` 信号/即时启动/Dial 回归 | `TestStartExecSignalStopsTheCommand`、`TestStartExecImmediateSignalIsDelivered`、`TestExecEnvNonZeroExitAndClosedConn`、`TestDialContextCancellationAfterConnectKeepsConn` `-race -count=20` | ok 12.607s，EXIT=0；全仓 race×3 | 通过 |
| `internal/daemon/api TestBatchAndWorkflowAPIRoutes`（D12 症状） | `-race -count=20`；全仓/acceptance | ok 7.834s，EXIT=0（20/20）；全仓/验收全过 | 不复现；D12 保持关闭 |
| `internal/login TestRunSwitchesUserWithPasswordAndMFA`（D8 家族） | `-race -count=20`；全仓/race×3；acceptance ssh/log | ok 17.738s，EXIT=0；全仓/验收全过 | 不复现；D8 保持关闭 |
| `internal/app TestNewSessionAppliesLoginProfile`（D8 家族） | `-race -count=10`；acceptance log（前轮 07375dd 带载 acceptance 通过） | ok 11.795s，EXIT=0；本轮 acceptance log 587/0/5 | 不复现 |
| `internal/event TestConcurrent_PublishersAndSubscribers`（D5 症状） | `-race -count=100`；全仓/race×3；acceptance log | ok 3.536s，EXIT=0；全仓/验收全过 | 不复现；D5 保持关闭 |
| `internal/app TestSessionAsyncRelay`、`TestSwitchedSessionEditApprovalBoundToDigest`（已知历史 flaky） | 全仓普通/race×3、acceptance session、`TestSwitchedSessionEditApprovalBoundToDigest` race×3 | 全部 PASS，未复现 | 残余观察项，非阻断 |
| D9 家族 CLI 生命周期与 daemon stop | 见 D15 节：D15 修复前 07375dd 300 次组合失败 1 次；3497bad 500 次组合 + 500 次单测 PASS | 修复后不复现；D15 关闭 | 通过 |

## P0/P1 风险点复验（3497bad）

| 风险点 | 用例 | 结果 | 证据 |
|---|---|---|---|
| 审批绑定/单次/过期/修订冲突 | PlanRevision、HostChangeApprovalBindingAndRevisionConflict、NativeWrite 审批/独立授权/错误取消/CLI 退出码、ApprovalRevocationSurvivesRestart | 全部 PASS，EXIT=0（race×3） | `app-security-race3.txt`、`codex-pkgs-race.txt` |
| 凭据最小化与模板 | 临时目标仅本次调用凭证、凭证元数据工具、模板（前轮已审；本轮 `codex-pkgs-race` vault 与全仓/acceptance 复核） | PASS（隔离） | `codex-pkgs-race.txt`、`acceptance/` |
| 身份变化/切层失败关闭 | POC03 多层登录 race×10、未知身份暂停写、身份噪声恢复、未知层拒绝、身份门禁 | 全部 PASS，EXIT=0 | `app-security-race3.txt`、`poc03.txt`、`diagnostics-race.txt` |
| 审计脱敏/范围/过滤/降级阻断 | QueryAuditScopingAndFilters、AuditOutageBlocksChangesUntilRecovery、`codex-pkgs-race` audit/daemon/api | 全部 PASS，EXIT=0 | `app-security-race3.txt`、`codex-pkgs-race.txt` |
| 越权拒绝（工具/会话/连接/宿主写） | Watch/Checkpoint 越权、HostChange 拒绝、NativeRead 授权、NativeWrite 拒绝、Session 隔离、连接限流 | 全部 PASS，EXIT=0 | `app-security-race3.txt`、`codex-pkgs-race.txt`、`diagnostics-race.txt` |
| 证据清理/无真实环境 | 全部使用临时目录、回环端口、假后端 | 无遗留进程；无真实主机/凭据 | `/tmp/qa-349/` |

未发现新的产品 P0/P1 安全缺陷；D15 是已关闭的 P2 时序缺陷（见下）；D14 是已关闭的 P2 静态门禁缺陷。

## 缺陷与复测

### D15（P2，07375dd 轮发现，3497bad 已修复并复验关闭）`daemon.stop` 响应与关闭连接竞争

- 位置/范围：`internal/daemon/daemon.go` `handleStop`（修复前在返回响应前 `go d.shutdown(nil)`；`shutdown` 调用 `d.srv.Close()` 关闭全部 IPC session）；`internal/ipc/server.go` `Server.Close` 立即 `sess.Close()`，而 `handleRequest` 要等 handler 返回后才写响应帧。修复前并发关闭与响应写出竞争，客户端偶发收到 `UNAVAILABLE: connection closed`。
- 最短复现（修复前 07375dd）：`go test -race -count=300 -run '^TestCovCli2DaemonRunForegroundAndLogFile$|^TestCovCli2DaemonStatusAndLifecycle$' ./internal/cli` → EXIT=1，`TestCovCli2DaemonStatusAndLifecycle` 报 `coverage_cli2_daemon_test.go:131: daemon stop: UNAVAILABLE: connection closed`（1/300 次组合失败）；证据 `history-07375dd/d9-cli-race300.txt`。低概率、负载敏感；07375dd 修复前复跑 `-race -count=500` 单测/`-count=1000` 普通/`-count=300` Foreground 均 PASS，4×300 组合 PASS，说明约 <1/800 的竞态窗口。
- 期望：`daemon stop` 在守护进程正常停止时应返回成功响应，不应因关闭连接先于响应写出而报 `connection closed`。
- 修复（`a76a9f5`）：`internal/ipc/server.go` 为 `Request` 增加 `AfterResponse(fn)`（:105、:113），`handleRequest` 的 defer 在响应帧写出后执行回调（:533-538）；`handleStop` 改为 `req.AfterResponse(func() { go d.shutdown(nil) })`（`internal/daemon/daemon.go:689-696`）；新增 `TestAfterResponseRunsAfterReplyFrame`（`internal/ipc/server_test.go:582`）。
- 独立复测（3497bad，均 EXIT=0）：`TestCovCli2DaemonRunForegroundAndLogFile`+`TestCovCli2DaemonStatusAndLifecycle` `-race -count=500` ok 44.997s（`d15-combined-race500.txt`）；`StatusAndLifecycle` `-race -count=500` ok 17.394s（`d15-lifecycle-race500.txt`）；`TestAfterResponseRunsAfterReplyFrame` `-race -count=200` ok 5.579s（`d15-afterresponse-race200.txt`）；`go test -race -count=1 ./internal/ipc ./internal/daemon/... ./internal/cli` 全 ok（`d15-affected-race.txt`）；全仓 race×3、普通测试、acceptance 全过。无 `connection closed`、无 DATA RACE。
- 影响：修复前自动化/脚本调用 `daemon stop` 偶发报错（虽然 daemon 实际停止），属 CLI/daemon 可用性时序缺陷，非安全越权；修复后关闭，**D15 关闭**。

### D14（P2，02a3d0c 基线轮发现，07375dd 修复，3497bad 保持关闭）`golangci-lint` 9 条静态门禁失败

- 位置：02a3d0c 上 `golangci-lint run ./...` EXIT=1：errcheck `internal/backup/modular_test.go:65:16`（st.Close）、`internal/cli/cmd_logs.go:240:16`（fmt.Fprintln）；goimports `internal/app/diagnostics_owner_test.go:3:1`、`internal/backup/modular_test.go:5:1`、`internal/cli/i18n.go:9:1`、`internal/repl/i18n_test.go:4:1`、`internal/tui/i18n_test.go:4:1`；staticcheck `internal/capture/capture.go:207:10` QF1008、`internal/storage/approval.go:266:36` QF1001。
- 修复与复验：`1b627d0` 修复；07375dd 与 3497bad 上 `golangci-lint run ./...` 均 `0 issues.` EXIT=0；gofmt/gofmt -s/vet/staticcheck/build 全部 EXIT=0；证据 `static.txt`（3497bad）、`history-07375dd/baseline-02a3d0c/static.txt`（修复前失败原始证据）、`history-07375dd/static.txt`。**D14 关闭**。

### D1–D15 状态（3497bad）

| 缺陷 | 前轮严重度/位置 | 本轮复验结果 | 状态 |
|---|---|---|---|
| D1 总体覆盖率未达 85% | P1，`independent-acceptance-cbcddb8.md` | 总语句 89.6%、行 90.3% 达标；模块全达标 | 关闭 |
| D2 负载下登录/身份验证间歇失败（setpgid 噪声/普通输出去噪） | P2，`internal/termx`/`internal/login`/`internal/session` | 全仓/race×3、acceptance、POC03×10、login MFA×20、app profile×10、termx 噪声定向全部 PASS；未复现 | 关闭 |
| D3 负载下会话层/租约身份验证误拒 | P2，`internal/session`/`internal/app` | 全仓/race×3、acceptance、app 相关定向 PASS；未复现 | 关闭 |
| D4 取消异步上传清理残留 `.mssh-part` | P2，`internal/app` 文件传输 | 全仓/race×3/acceptance PASS；未复现 | 关闭 |
| D5 event 测试 gap marker 记账 | P3，`internal/event/concurrent_test.go` | 全仓/race×3/acceptance PASS；`TestConcurrent_PublishersAndSubscribers -race -count=100` PASS | 关闭 |
| D6 追踪表/报告计数陈旧 | P3，traceability/phase-06 | 共享表已更新至 24=23+`mssh_command`、full=24、deployment=21；Q201/Q150 建议行见下 | 关闭（留共享表更新建议） |
| D7 `Conn.watch` ctx 到期关闭新 IPC 连接 | P2，`internal/ipc/conn.go` | 全仓/race×3、D15 相关 IPC 测试、daemon/cli 回归 PASS | 关闭 |
| D8 身份探针 wrapper 行被嵌套 shell 冲刷 | P2，`internal/termx`/`internal/login`/`internal/session` | login MFA race×20、app profile race×10、POC03 race×10、全仓/acceptance PASS | 关闭 |
| D9 全仓 `-race` 测试代码数据竞争 | P2，`internal/cli/coverage_cli2_daemon_test.go` | D9 相关 CLI/IPC 测试在 3497bad 经 D15 修复后多轮 PASS；D9 测试 buffer 修复保持有效 | 关闭 |
| D10 switched session 下载身份探针 user="ops" 期望 "appuser" | P2，`internal/login/login.go` | pause/resume race×10（20 子测试）、全仓 race×3、acceptance，未复现 | 关闭 |
| D11 executor 中断 Engine.Cancel 10s 超时 | P2，`internal/sshx/sshx.go` | interrupt race×20、executor/sshx 定向、全仓 race×3 PASS | 关闭 |
| D12 池化连接被拨号 ctx 关闭导致 EOF/closed | P2，`internal/sshx/sshx.go` | api race×20、sshx dial/信号回归 race×20、全仓/验收 PASS | 关闭 |
| D13 sshx 模块覆盖率 <85（Q201） | P1，`internal/sshx` | 3497bad sshx 语句 87.8%、行 87.9% ≥85；总语句 89.6%、行 90.3%；Q201 PASS | 关闭 |
| D14 `golangci-lint` 9 条静态门禁失败 | P2，多文件（见上） | 3497bad lint 0 issues；静态 6 项全过 | 关闭 |
| **D15 `daemon.stop` 响应/关闭竞争** | **P2，`internal/daemon/daemon.go` + `internal/ipc/server.go`** | 见上；3497bad 定向 500+500+200 次及全仓 race×3/验收全过 | **关闭** |

## 未满足条件

1. Q218 与验收报告 11 项环境受限项（Q205×2、Q209、Q212、Q215、Q216、Q217、Q218、Q219、Q220、Q199）仍为 NOT VERIFIED，不得记为通过。
2. 未在原生 Windows 运行 Windows 专用路径（01a11d3 `freeBytes`、d081f49 Windows SID、85740d6 Windows 任务 XML），Windows 真机行为 NOT VERIFIED；隔离构建/测试通过不等于 Windows 真机通过。
3. 真实 Keychain、真实容器/K8s、真实远端 Linux/多 Shell/跳板矩阵、72 小时稳定性、模型评测、正式签名/在线发布均 NOT VERIFIED（环境缺失）。这些不属于本轮 14d 阻断缺陷，但限制正式发布结论；需主控决定补验或接受残余风险。

## 残余风险

- codex closeout 合入范围较大（`2ea374e..3497bad` 含 17 个安全/隔离/审批/CLI 提交 + 测试/文档，141 文件改动含测试/文档），本轮以全仓普通/race×3/acceptance + 定向包/测试覆盖验证，但未在真实慢网络、多 Shell、跳板机与真实容器/K8s 环境运行；`f7bcd83`（每请求人证/审计降级）、`3e5ecff`（allow_shell 上限/池化连接隔离）在本轮隔离夹具下通过，真实环境仍需观察。
- D10/D11/D12/D15 属时序/低概率修复：本轮隔离网络下通过（D15 修复后 500 次组合 + 500 次单测 + 200 次回调测试 0 败，全仓 race×3 在并行带载下 0 DATA RACE），但极端负载/慢网络/停机时连接状态仍建议作为发布后观察项。
- 07375dd 轮 D15 原始复现为 1/300 组合失败，修复后 3497bad 在相同/更高压力下 0 败；不排除修复前版本（历史构建）仍有该缺陷，发布必须使用 ≥3497bad。
- 真实平台未覆盖：原生 Windows/Linux 服务、真实 Keychain、真实容器/K8s、真实远端 Linux/多 Shell/跳板矩阵、72 小时稳定性、模型评测、正式签名与在线发布（NOT VERIFIED）。本地隔离结果不能推断这些环境。
- `acceptance/acceptance.md` 由工具固定生成标题“开发自测”，但内容为本次独立复跑在候选 3497bad 上的结果；不改变独立结论。
- 本轮临时 scratch 测试（`TestQAScratchAllowShellCeiling`，验证 `allow_shell` 上限与规则不能绕过）未提交、已从工作树删除，仅留存输出日志 `scratch-ceiling.txt`；它不是仓库测试套件的一部分。

## 通过/失败/阻塞/未通过统计与证据路径

- 基础门禁：静态 6 项（gofmt、gofmt -s、vet、staticcheck、lint、build）全过；全仓普通 `go test` EXIT=0（73 包 ok、0 FAIL）；全仓 `-race` 连续 3 轮 EXIT=0（73 包 ok、0 FAIL、0 DATA RACE）；`make acceptance` EXIT=0、9/9 套件 PASS、5097 用例（5078 过、0 败、19 跳）、11 项 NOT VERIFIED；覆盖率命令 EXIT=0（语句 89.6%、行 90.3%，sshx 语句 87.8%、行 87.9%）。
- Q/AT：08.3e/08.3f、09–11、14–24 的 Q/AT 与 codex closeout 安全/功能项在本轮隔离范围内均 PASS；Q201 PASS；Q148–Q153 PASS 而 Q218 NOT VERIFIED；Q134/Q143 隔离 PASS 而真实 Keychain NOT VERIFIED；Windows 专用真机路径与 11 项环境受限项 NOT VERIFIED；无 FAIL、无 BLOCKED、无未关闭缺陷。
- 缺陷：D1–D15 全部关闭；D15 为 07375dd 轮发现、3497bad 修复并复验关闭的 P2；D14 为 02a3d0c 基线轮发现、07375dd 修复并保持关闭的 P2；无 P0，无新 P1 阻断项。
- 证据根目录：`docs/reports/phase-14/evidence/3497bad/`，包含：`static.txt`、`gotest.txt`、`gorace1.txt`/`gorace2.txt`/`gorace3.txt`、`coverage-raw.txt`、`coverage.out`、`coverage-func.txt`、`coverage-lines.txt`、`acceptance.txt`、`acceptance/`、`d15-combined-race500.txt`、`d15-lifecycle-race500.txt`、`d15-afterresponse-race200.txt`、`d15-affected-race.txt`、`d10-pause-race10.txt`、`d11-interrupt-race20.txt`、`d11-sshx-race20.txt`、`d12-api-race20.txt`、`d8-login-mfa-race20.txt`、`d8-app-profile-race10.txt`、`event-race100.txt`、`app-security-race3.txt`、`codex-pkgs-race.txt`、`diagnostics-race.txt`、`cli-target-race.txt`、`tui-repl-race.txt`、`scratch-ceiling.txt`、`scope.txt`、`history-07375dd/`（含 D15 修复前失败日志 `d9-cli-race300.txt`、07375dd 全量证据、`baseline-02a3d0c/` 基线证据）。原始日志同时在 `/tmp/qa-349/`（历史 07375dd 在 `/tmp/qa-0737/`）。
- 主控共享状态表建议更新行（本报告不修改共享表）：
  - `docs/requirements/traceability.md` Q150 行：独立验收 PASS（3497bad）：24 注册 = 23 目录独立名 + 既有 `mssh_command`；full=24、deployment=21；`TestV1CatalogEntriesMapToRegisteredTools`/`TestPresetsPublishExactBaseline` 通过；Q218 NOT VERIFIED。
  - `docs/requirements/traceability.md` Q201 行：独立验收 3497bad **PASS**：覆盖率命令 EXIT=0、73 包 ok；总语句 89.6%、估算行 40533/44879=90.3%；`internal/sshx` 语句 87.8%、估算行 507/577=87.9%（≥85）；全部模块目标达标；D13 关闭。
  - `docs/requirements/traceability.md` codex closeout 相关 Q 行（Q60、Q66/Q67/Q68、Q73/Q74、Q126、Q129、Q133、Q190、Q193/Q194、Q7–Q9 同步计划等）：独立验收 3497bad 隔离 PASS；Windows 真机专用路径、真实 Keychain、正式发布项 NOT VERIFIED。
  - `docs/tasks/progress.md` 14d 行：独立验收 3497bad **PASS（签收 14d）**；静态 6 项全过（lint 0 issues）、全仓普通 go test 73 包 ok、全仓 race×3 EXIT=0（0 DATA RACE）、`make acceptance` 9/9 PASS（5097 用例：5078 过/0 败/19 跳，11 项 NOT VERIFIED）、Q201 总语句 89.6%/行 90.3%、sshx 87.8%/87.9%；D1–D15 全关闭；D14/D15 定向复测通过；Q218、真实 Keychain/Windows/真实环境项 NOT VERIFIED；证据 `docs/reports/phase-14/evidence/3497bad/`；报告 `docs/reports/phase-14/independent-acceptance-3497bad.md`。
  - `docs/plans/remaining-v1.md` 14d 行：14d 独立验收 3497bad PASS（隔离范围）；正式发布仍待 Q218/真实环境项处理；codex closeout 已纳入范围并通过安全定向回归。
  - `docs/project/current-status.md`/`docs/project/handover.md`：记录 14d 于 3497bad 签收；发布范围限定隔离夹具，真实环境/Q218 未验证。

## 声明

本报告仅基于隔离夹具与固定候选 `3497badacde94cf6dc5f8be7d4669a4f0c047771` 的独立复跑结果；未在真实主机/凭据/生产环境执行，未修改实现代码、测试代码、验收标准与共享状态表，未推送 main，未授予全环境发布。3497bad 在隔离验收范围内通过 Phase 14d 全部门禁并可签收；Q218 与 11 项环境受限项仍为 NOT VERIFIED，正式发布需主控对这些残余项作补验或风险接受。`history-07375dd/` 中保留了 D15 修复前 07375dd 的失败原始证据，证明本轮缺陷发现、修复与独立复测闭环。证据目录中为脱敏的本地测试输出。
