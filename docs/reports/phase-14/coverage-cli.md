# Q201 internal/cli 覆盖率补强报告（feature/cov-cli）

## 1. 范围与基线

- 分支：`feature/cov-cli`（worktree `/Users/nasyuu/Code/mcp_ssh-wt/cov-cli`），基于 `main` `266d8d5`。
- 口径：Go 语句覆盖率，`go test -count=1 -coverprofile=/tmp/cli.cov ./internal/cli` + `go tool cover -func=/tmp/cli.cov | tail -1`。
- 基线：**68.3%（2590/3793 条语句）**，来自 `docs/reports/phase-14/coverage-extra.md` 的 `internal/cli` 基线记录；本分支起始与之一致。
- 最终：**86.4%（3279/3793 条语句，实际比例 86.45%）**，较基线 **+18.1pp，多覆盖 689 条语句**，达到 internal/cli 80% 目标。
- 全程只新增 `internal/cli/coverage_cli_*_test.go` 测试文件，未修改既有测试或产品代码；测试全部使用注入的 `wire.Backend` 假实现、`t.TempDir()` 与 `httptest` 本地回环，不连接真实主机/凭据/容器/外网。

## 2. 总体与分包结果（internal/cli 文件级）

| 文件 | 覆盖/语句 | 覆盖率 |
|---|---|---|
| completion.go | 78/78 | 100.0% |
| platform.go | 5/5 | 100.0% |
| cmd_logs.go | 356/359 | 99.2% |
| cmd_automation.go | 167/169 | 98.8% |
| cmd_core.go | 470/490 | 95.9% |
| cmd_files.go | 505/527 | 95.8% |
| env.go | 71/75 | 94.7% |
| cli.go | 17/18 | 94.4% |
| cmd_plan.go | 53/57 | 93.0% |
| cmd_audit.go | 38/41 | 92.7% |
| cmd_cluster.go | 350/378 | 92.6% |
| cmd_repl.go | 27/30 | 90.0% |
| cmd_hostchange.go | 51/57 | 89.5% |
| mcp_skills.go | 24/27 | 88.9% |
| attach.go | 70/79 | 88.6% |
| cmd_release.go | 166/188 | 88.3% |
| root.go | 178/202 | 88.1% |
| init.go | 69/79 | 87.3% |
| cmd_container.go | 368/439 | 83.8% |
| cmd_share.go | 77/93 | 82.8% |
| mcp.go | 54/83 | 65.1% |
| cmd_tui.go | 11/17 | 64.7% |
| doctor.go | 13/30 | 43.3% |
| credential.go | 25/68 | 36.8% |
| daemon.go | 36/204 | 17.6% |
| **合计** | **3279/3793** | **86.4%** |

## 3. 新增文件与提交

新增测试文件（共 6 个，2448 行）：

- `internal/cli/coverage_cli_core_test.go`：`connect/exec/shell/session/task/approval/client` 等核心命令族的参数构造、错误分支、输出格式；`TestCoverageCLIConnectFlagsAndErrors`、`TestCoverageCLIExecRequestConstruction`、`TestCoverageCLIExecAutoWaitAndOutput`、`TestCoverageCLIExecStdinErrors`、`TestCoverageCLISessionHandoverAndTaskCommands`、`TestCoverageCLITaskOutputFormats`、`TestCoverageCLIWatchStreamsAndStops`、`TestCoverageCLICoreBackendErrorBranches`、`TestCoverageCLIValidationErrors`。
- `internal/cli/coverage_cli_logs_test.go`：日志查询/观察、捕获、诊断、审计导出与校验、应急命令；`TestCoverageCLILogQueryTextAndFilters`、`TestCoverageCLILogQueryValidationAndErrors`、`TestCoverageCLILogWatchActionsAndTriggers`、`TestCoverageCLICaptureCommands`、`TestCoverageCLIDiagnoseTextAndErrors`、`TestCoverageCLIAuditExportAndVerify`、`TestCoverageCLIEmergencyCommands`、`TestCoverageCLILogHelpers`。
- `internal/cli/coverage_cli_files_test.go`：文件 list/stat/read/search/edit/mkdir/move/delete/history/restore/diff 及会话校验；`TestCoverageCLIFileListStatRead`、`TestCoverageCLIFileSearchAndEdit`、`TestCoverageCLIFileMutationsAndDiff`、`TestCoverageCLIFileSessionValidation`。
- `internal/cli/coverage_cli_release_test.go`：备份 create/list/verify/restore、迁移 preview/apply、升级校验/回滚、`findArchive`、`fetchRelease`（httptest 回环，含 HTTP 错误/无匹配平台/不可达分支）；`TestCoverageCLIBackupCommands`、`TestCoverageCLIMigrateCommands`、`TestCoverageCLIUpdateValidationAndRollback`、`TestCoverageCLIFindArchive`、`TestCoverageCLIFetchRelease`。
- `internal/cli/coverage_cli_transfer_test.go`：传输 copy/batch/jobs/show/pause/resume/cancel 的同步/异步输出与后端错误；`TestCoverageCLITransferCopyAndBatch`、`TestCoverageCLITransferJobs`。
- `internal/cli/coverage_cli_container_test.go`：`containerSpec` 与端口解析、镜像命令族、Compose 命令族、host/runtime 等参数透传；`TestCoverageCLIContainerSpec`、`TestCoverageCLIContainerImagesCommands`、`TestCoverageCLIContainerComposeCommands`、`TestCoverageCLIContainerHostFlagsForwarded`、`TestCoverageCLIContainerSpecInvalidPorts`。

提交（sha 全称）：

- `9a578342d231ebaabfc21a1dae3d381921a5a296` test(cli): cover core, log, capture, diagnose, audit and emergency commands (Q201)
- `9084541d2bb3960492ed361da1cb6f59d62c4f38` test(cli): cover file, backup, migrate and update commands (Q201)
- `01f8f0efee4beba3029f1b8a792ecdc620081ba0` test(cli): cover transfer jobs and container images/compose commands (Q201)
- 本报告随后的 docs 提交。

## 4. 发现并修复的缺陷

无。本次补强全部为测试新增，未发现需要修改产品代码的真实缺陷；测试编写中仅修正了测试自身对既有接口的假设（如 `files.Entry` 无 `SHA256` 字段、`credentialChange` 校验空会话等）。

## 5. 验证

- `go test -count=1 -coverprofile=/tmp/cli.cov ./internal/cli`：全绿，输出 `ok mssh/internal/cli ... coverage: 86.4% of statements`。
- `go tool cover -func=/tmp/cli.cov | tail -1`：`total: (statements) 86.4%`。
- `gofmt -l internal/cli`：无输出。
- `go vet ./internal/cli`：通过。
- `staticcheck ./internal/cli`：通过。
- `golangci-lint run ./internal/cli`：`0 issues.`。

## 6. 剩余缺口

| 文件 | 未覆盖语句 | 主要原因 |
|---|---|---|
| daemon.go | 168 | 守护进程生命周期、systemd/launchd 服务安装/卸载、pty 读取口令，需真实 OS 服务与终端环境 |
| credential.go | 43 | 交互式终端口令读取（`RequireTerminal`/`term.ReadPassword`）及需运行中 daemon 的凭据仓库路径 |
| cmd_container.go | 71 | 运行/启动/执行/复制归档等操作的成功路径与更多参数组合（容器执行语义由后端承担） |
| cmd_files.go | 22 | 打包/解包（pack/extract）与同步部分分支 |
| cmd_tui.go | 6 | TUI 入口需要真实终端 |
| doctor.go | 17 | 需要已启动 daemon 的完整健康检查与远程探测 |
| mcp.go | 29 | MCP serve 的 stdio/HTTP 服务循环及信号处理 |
| cmd_share.go | 16 | 分享命令的入站监听/审批相关分支 |
| root.go | 24 | 根命令与全局错误处理少量分支 |
| 其余文件 | ≤9/文件 | 零散错误分支 |
| **合计** | **514** | |

上述缺口主要依赖真实终端、运行中的 daemon、操作系统服务管理或容器运行时，不适合在隔离单元测试中伪造；`internal/cli` 已显著超过 80% 目标，剩余部分如实记录。
