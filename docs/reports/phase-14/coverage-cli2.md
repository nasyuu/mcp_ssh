# Q201 internal/cli 覆盖率补强报告（feature/cov-cli2）

## 1. 范围与基线

- 分支：`feature/cov-cli2`（worktree `/Users/nasyuu/Code/mcp_ssh-wt/cov-cli2`），基于 `main`（至少含 `12da72b`，当前 HEAD 为 `5aac58d`）。
- 基线口径：`go test -count=1 -coverprofile=/tmp/cli2.cov ./internal/cli`，补强前 Go 语句覆盖 2590/3793 = **68.3%**（与 `docs/reports/phase-14/coverage-extra.md` 记录一致）。
- 补强后口径：`go test -count=1 -coverprofile=/tmp/cli2.cov ./internal/cli`，exit 0，Go 语句覆盖 3391/3793 = **89.4%**（+21.1pp，多覆盖 801 条语句；分母未变，无产品代码改动）。
- 全量测试文件仅使用隔离夹具（`t.TempDir`、本地 `httptest`、注入后端接口、本地回环 daemon socket），未连接真实主机/凭据/容器/K8s/外网。
- 未改动产品代码和既有测试文件，未发现需要修复的产品缺陷；未触碰共享状态文档（progress/remaining/traceability/current-status/handover），只新增本报告与独立测试文件。

## 2. 总体结果

| 指标 | 基线 | 最终 | 变化 |
|---|---|---|---|
| internal/cli 语句覆盖率 | 68.3% | **89.4%** | +21.1pp |
| 覆盖语句/总语句 | 2590/3793 | 3391/3793 | +801 |
| 新增测试文件 | 0 | 8 | +8 |
| 新增测试函数（`TestCovCli2*`） | 0 | 46 | +46 |

≥80% 验收目标已达成；未改产品代码，故语句分母保持 3793。

## 3. 新增文件与测试清单

全部位于 `internal/cli/`，文件名均以 `coverage_cli2_` 开头，测试函数均以 `TestCovCli2` 开头，helper 均带 `covCli2` 前缀：

- `coverage_cli2_container_test.go`：`TestCovCli2ContainerSpec`、`TestCovCli2ContainerRunCreateExec`、`TestCovCli2ContainerLifecycleActions`、`TestCovCli2ContainerShellCommands`、`TestCovCli2ContainerImagesAndCompose`
  - 覆盖容器 spec 解析、run/create/exec 参数与输出、生命周期动作（start/stop/restart/rm 等）及缺失目标/后端错误、shell 类命令（logs/inspect/stats/shell）、镜像与 compose 命令的参数校验和输出路径。
- `coverage_cli2_core_test.go`：`TestCovCli2SessionCommands`、`TestCovCli2HandoverCommands`、`TestCovCli2TaskCommands`、`TestCovCli2ApprovalHostCredentialCommands`、`TestCovCli2ClientCommands`、`TestCovCli2WatchCommand`、`TestCovCli2HostChangeCommands`
  - 覆盖 session 的 create/list/attach/detach/close/rename 等、session handover 子命令、task 的 list/show/wait/input/stop/output、approval 的 list/show/approve/deny、host 的 add/update/delete/change 预览与应用、client 管理、watch 命令参数与输出。
- `coverage_cli2_daemon_test.go`：`TestCovCli2DaemonStatusAndLifecycle`、`TestCovCli2DaemonRunForegroundAndLogFile`、`TestCovCli2DaemonUnlockAndNoDaemonErrors`、`TestCovCli2ReadPassphrasePiped`、`TestCovCli2WriteJSON`、`TestCovCli2DaemonServiceArgValidation`
  - 覆盖 daemon 状态/停止/重启/解锁命令、前景运行与 log-file 输出、无 daemon 错误路径、管道读取口令、writeJSON 错误分支、service 安装/卸载参数校验。
- `coverage_cli2_exec_test.go`：`TestCovCli2ExecCommand`、`TestCovCli2ConnectAndShellCommands`
  - 覆盖 exec 的目标/会话模式、命令与 argv、stdin/env/cwd/timeout/pattern/approval/idempotency/pty 等参数、auto 等待与超时容忍、waiting_approval/denied 错误映射、后端错误；connect 与 shell 的参数校验、非终端报错路径、连接失败路径。
- `coverage_cli2_misc_test.go`：`TestCovCli2CredentialBackend`、`TestCovCli2ReadCredentialNeedsTerminal`、`TestCovCli2CredentialChangeValidation`、`TestCovCli2MCPCommandValidation`、`TestCovCli2DoctorChecks`、`TestCovCli2TUIRequiresTerminal`、`TestCovCli2InitFunctions`、`TestCovCli2ConfigErrorAndPrint`、`TestCovCli2LoaderAndImport`、`TestCovCli2DecodeStrictHostYAML`
  - 覆盖 credential 后端选择（system/file/未知/不可用回退）、非终端 secret 读取失败、credential add/rotate/delete 参数校验、mcp serve/config 参数校验与输出、doctor 检查项、TUI 非终端、init 函数、config 导出/校验/来源/schema 及错误、loader/import、严格 YAML 解码边界。
- `coverage_cli2_ops_test.go`：`TestCovCli2LogQueryCommand`、`TestCovCli2LogWatchCommand`、`TestCovCli2CaptureCommands`、`TestCovCli2DiagnoseCommand`、`TestCovCli2AuditCommands`、`TestCovCli2EmergencyCommands`
  - 覆盖 log query/watch 的 host/source/since/until/limit/trigger 参数与文本/JSON 输出、capture 的 list/show/mark/export/clean、diagnose 的 timeline/correlate/compare、audit 的 list/show/export/verify（测试内临时 audit 目录播种记录）、emergency stop/unlock（`MSSH_PASSPHRASE` 注入）。
- `coverage_cli2_release_test.go`：`TestCovCli2FetchReleaseURLValidation`、`TestCovCli2FetchReleaseServer`、`TestCovCli2UpdateCommand`、`TestCovCli2BackupAndMigrateCommands`
  - 覆盖 fetchRelease URL/平台校验与本地 httptest 服务器（manifest/checksums/包/签名/状态码覆写）、update 参数互斥与坏 URL、本地无 manifest、无升级状态回滚、backup/migrate 命令路径。
- `coverage_cli2_transfer_test.go`：`TestCovCli2TransferCopyUploadDownload`、`TestCovCli2TransferAsyncAndJobs`、`TestCovCli2TransferBatch`、`TestCovCli2TransferPackExtractArchive`、`TestCovCli2SyncCommands`、`TestCovCli2DiffCommands`
  - 覆盖 transfer copy/upload/download 参数与输出、异步作业、批量传输、pack/extract 与归档选项、sync 的 apply/plan 选项与输出、diff 命令参数、预览与错误路径。

## 4. 发现并修复的缺陷

无。全部新增测试仅针对既有实现，测试过程中未发现需要修改产品代码的缺陷；未做任何产品代码最小修复提交。

## 5. 验证

均在 `/Users/nasyuu/Code/mcp_ssh-wt/cov-cli2` 执行：

- `go test -count=1 -coverprofile=/tmp/cli2.cov ./internal/cli` → `ok mssh/internal/cli ... coverage: 89.4% of statements`（exit 0）
- `go tool cover -func=/tmp/cli2.cov` → `total: (statements) 89.4%`
- `gofmt -l internal/cli/` → 无输出
- `go vet ./internal/cli` → 通过
- `staticcheck ./internal/cli` → 无告警
- `golangci-lint run ./internal/cli` → `0 issues.`

## 6. 剩余缺口

internal/cli 的 89.4% 已超过 80% 目标。剩余未覆盖主要为强终端/交互或系统集成路径：

| 函数 | 覆盖率 | 未覆盖原因 |
|---|---|---|
| `daemon.go:newDaemonServiceCmd` | 22.8% | 系统服务安装/卸载脚本（launchd/systemd）需真实 OS 服务环境 |
| `mcp.go:newMCPServeCmd` | 40.4% | stdio/HTTP MCP 服务运行时需长驻进程与协议会话 |
| `credential.go:readCredential` | 42.1% | 交互式终端口令读取 |
| `credential.go:credentialChange` | 43.9% | 交互式凭据录入与 keychain 流程 |
| `daemon.go:readPassphrase` | 45.5% | 非管道终端口令读取 |
| `cmd_files.go:newFileCmd` | 67.5% | 部分交互式文件编辑/终端 attachment 分支 |
| `cmd_tui.go:newTUICmd` | 70.6% | 真实终端 TUI 运行 |
| `cmd_cluster.go:printCluster` | 71.4% | 集群表格输出的部分分支 |
| `env.go:backendFor` | 71.4% | daemon 连接探测失败分支 |
| `init.go:runInit` | 74.3% | 交互式初始化分支 |
| `attach.go:terminalSize` | 75.0% | 真实 TTY ioctl |
| `doctor.go:newDoctorCmd` | 76.7% | 部分本地环境检查分支 |
| `cmd_release.go:newUpdateCmd` | 77.6% | 实际二进制替换/升级分支 |

（以上为该次覆盖 profile 中低于 80% 的函数；其余函数均 ≥80%。）
