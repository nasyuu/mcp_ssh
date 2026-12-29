# Q201 低覆盖包补测报告（cov-lowpkgs）

- 分支：`feature/cov-lowpkgs`（从 `main@266d8d5` 切出；收尾时合并最新 `main`，合并提交 `c230781`）
- 覆盖范围：`internal/scp`、`internal/connect`、`internal/daemonclient`、`internal/daemon`、`internal/forward`、`internal/cred`、`internal/shellparse`、`internal/config`、`internal/audit`、`internal/container`
- 其余低于 85% 的包按主控安排由 cov-mid1 / cov-mid2 及其他 Agent 负责，本分支未接手。
- 未修改共享表 `docs/tasks/progress.md`、`docs/tasks/remaining.md`、`docs/tasks/traceability.md`、`docs/project/current-status.md`、`docs/project/handover.md`；未修改任何既有测试文件（只新增 `coverage_<pkg>_<topic>_test.go`，测试函数均以 `TestCoverage` 命名并先 grep 确认不重名）。

## 一、基线 / 最终覆盖率（语句覆盖率，`go test -cover`）

| 包 | 基线 | 最终 | 提升 | 说明 |
|---|---:|---:|---:|---|
| internal/scp | 25.2% | **87.1%** | +61.9 | 4ceb136 新增测试 |
| internal/connect | 60.9% | **99.5%** | +38.6 | 933fd68 新增测试 |
| internal/daemonclient | 67.5% | **97.8%** | +30.3 | c7a5684 新增测试（合并 main 后含其他 Agent 的 wire 测试） |
| internal/daemon | 68.0% | **97.8%** | +29.8 | b44f708 新增测试 |
| internal/forward | 63.7% | **99.6%** | +35.9 | a13937b 新增测试 |
| internal/cred | 65.8% | **93.8%** | +28.0 | 8838572 新增测试（合并 main 后含其他 Agent 的 cred 测试） |
| internal/shellparse | 69.6% | **96.4%** | +26.8 | 351a9b3 新增测试 + 3 个缺陷修复 |
| internal/config | 91.0% | 91.0% | 0 | 已 ≥85%，未改动 |
| internal/audit | 87.2% | 87.2% | 0 | 已 ≥85%，未改动 |
| internal/container | 81.3% | 81.3% | 0 | 按任务说明（目标 80）已达标跳过；若 Q201 按 85% 口径则仍差 3.7%（见“剩余缺口”） |

收尾验证时全仓 `./internal/...` 合并语句覆盖率 **85.2%**（`go tool cover -func=/tmp/low.cov | tail -1`），全部包测试通过。

基线总数来自主控任务说明及 `docs/reports/phase-14/coverage-extra.md`；其余模块的覆盖由各自 Agent 的提交合并入 main。

## 二、新增测试清单（全部为新文件，均使用隔离夹具：t.TempDir / os.MkdirTemp("/tmp")、net.Pipe / 回环 unix socket、内存 fake；无真实主机、公司资料、私钥、回放）

### internal/scp（基线 25.2% → 87.1%）
- `internal/scp/coverage_scp_runner_test.go`（7 个测试，701 行）：
  - `TestCoverageSCPHelpers`：Runner 选项/默认值、路径与命令构造等辅助分支。
  - `TestCoverageSCPReceiveAndSendRoundTrip`：SCP 接收/发送协议往返（C/S 模式、目录/文件记录、权限与时间）。
  - `TestCoverageSCPReceiveValidationAndSessionErrors`：协议记录校验错误、会话读写失败。
  - `TestCoverageSCPReceiveRemoteAndReaderErrors`：远端读取失败、reader 错误路径。
  - `TestCoverageSCPFSRemoveAndWriteEdges`：清理/写入文件系统边界（删除失败、写入截断等）。
  - `TestCoverageSCPSendProtocolErrors`：发送侧协议错误（非法确认码、提前 EOF、长度越界）。
  - `TestCoverageSCPReceiveProtocolErrors`：接收侧协议错误（非法记录类型、权限字段、超出限制）。

### internal/connect（基线 60.9% → 99.5%）
- `internal/connect/coverage_connect_dial_test.go`（3 个测试）：`TestCoverageConnectDialFreshIsExclusiveAndClosesOnRelease`（新连接独占与释放关闭）、`TestCoverageConnectApprovalPaths`（拨号审批通过与拒绝路径）、`TestCoverageConnectNilPolicyAndResolutionErrors`（nil 策略与解析失败）。
- `internal/connect/coverage_connect_helpers_test.go`（7 个测试）：`TestCoverageConnectResolutionClassification`、`TestCoverageConnectDialClassification`（错误分类）、`TestCoverageConnectReferenceHelpers`（引用/凭据引用构造）、`TestCoverageConnectAgentSocket`（agent socket 路径与校验）、`TestCoverageConnectAnswerer`（审批回答者）、`TestCoverageConnectSSHXOptions`（SSHX 选项拼装）、`TestCoverageConnectConnectionStateAndExec`（Connection 状态机及 Exec/Release/Close 幂等）。

### internal/daemonclient（基线 67.5% → 97.8%）
- `internal/daemonclient/coverage_daemonclient_client_test.go`（6 个测试）：安全名称与凭据路径、`ConvertError` 分类、凭据保存错误分支、`New` 失败路径、每个 RPC 方法的错误分支、nil 结果归一化。
- `internal/daemonclient/coverage_daemonclient_wire_test.go`（4 个测试）：线缆方法错误与成功分支、nil/closed 辅助函数、凭据路径校验、`New` 失败路径。
- 覆盖点：`transportError(nil)`、`*ipc.Error → ConvertError`、其它错误 → `CodeUnavailable "cannot reach the MSSH daemon (is it running?)"`；nil client / closed client 调用；凭据文件 0600 与空注册不落盘；各方法参数校验与错误码映射。

### internal/daemon（基线 68.0% → 97.8%）
- `internal/daemon/coverage_daemon_internal_test.go`（19 个测试，package daemon 白盒，727 行）：`TestCoverageNewValidation`、`TestCoverageNewDefaultsAndInfo`、`TestCoverageNewAppliesOptionsAndRoutes`、`TestCoverageDecodeParams`、`TestCoverageRegisterParamsValidate`、`TestCoverageNotFoundOrInternal`、`TestCoverageFromItem`、`TestCoverageMemoryClientStore`（重复 id/重复 token/撤销后复用 hash/ByTokenHash/List 排序/Touch/Revoke）、`TestCoverageApprovalsNotConfigured`、`TestCoverageDaemonInfoAndStatusWithoutStart`、`TestCoverageHandleControlAndUnknownRoutes`、`TestCoverageStoreFailures`（coverageFailingStore 的 List/Create/Revoke 失败）、`TestCoverageAuthenticateBranches`、`TestCoverageClientResolution`、`TestCoverageTrackAndSessions`、`TestCoverageWithoutServerHelpers`、`TestCoverageStartMkdirAndLockFailures`、`TestCoverageStartListenFailure`、`TestCoverageStartSocketAlreadyRunning`。
- `internal/daemon/coverage_daemon_protocol_test.go`（6 个测试）：`TestCoverageDaemonHooksAndCustomRoutes`（自定义 Handler 路由 + OnClientConnected/Disconnected hooks）、`TestCoverageDaemonMultipleSessions`、`TestCoverageDaemonRevokeUnnamedRecord`、`TestCoverageDaemonApprovalErrors`（approval 各方法参数/未知 id/生命周期/撤销已批准项/重复撤销/非请求者取消）、`TestCoverageDaemonApprovalsNotConfigured`、`TestCoverageEnsureRunningFailures`（取消、spawn 失败、锁目录不可创建、锁被占超时）。
- 覆盖点：`MemoryClientStore` 全部分支、approvals 未配置的 8 个 handler、`handlePing/handleStatus` 无 Start、control 通道白名单、`register` 参数校验、authenticator 各分支、`Client()/clientByID/closeSessions/hasLiveSession`、`track`（重复/空 id/closing）、`Start` 的 MkdirAll/锁被占/Listen 失败/同 SocketPath 已有 daemon、多会话 hook、撤销无名记录、`EnsureRunning` 取消/超时/错误。
- 测试经验：`OnClientConnected` 仅在会话发出首个请求时 `track` 触发（dial 后立即等待会超时）；普通 handler error 被 ipc 层脱敏为 `INTERNAL_ERROR`；`approval.Revoke` 在合并 main 后允许撤销 approved 项（`53edafb fix(approval): allow revoking an approved item in MemoryStore`），重复撤销才返回 `INVALID_PARAMS`，本测试已按新语义对齐。

### internal/forward（基线 63.7% → 99.6%）
- `internal/forward/coverage_forward_internal_test.go`（3 个测试，package forward 白盒）：回环监听与 scope 辅助、`Open` 校验分支、SOCKS5 服务端协议处理。
- `internal/forward/coverage_forward_tunnel_test.go`（3 个测试）：本地拨号失败、SOCKS5 端到端、远端拨号失败与列表顺序。
- 覆盖点：隧道参数校验（监听范围/目标/名称）、会话打开与关闭、SOCKS5 握手与 CONNECT 应答（成功/失败/非法版本/未支持命令/域名与 IPv4 目标）、目标拨号失败错误、`List` 排序。

### internal/cred（基线 65.8% → 93.8%）
- `internal/cred/coverage_cred_errors_test.go`（3 个测试）：锁生命周期、引用与 binding、Describe 文本与密钥输入（终端/non-terminal）。
- `internal/cred/coverage_cred_ref_test.go`（1 个测试）：`refFor` 的 kind/target 组合。
- `internal/cred/coverage_cred_service_test.go`（7 个测试）：锁状态迁移、`checkLock` 分支、`ResolveNamed` 及解析错误、Store/DescribeText、密钥读取与终端、后端打开错误、`ChangeRequest` 校验与擦除。
- 覆盖点：锁文件并发/过期/解锁、不同凭据 kind 的引用格式、校验失败与后端不可用的错误类型、密钥输入读取失败、ChangeRequest 校验。

### internal/shellparse（基线 69.6% → 96.4%）
- `internal/shellparse/coverage_shellparse_tables_test.go`（5 个测试，860 行）：`classify` 分支、prefix 规则、wrapper 形式（sudo/su/env/command 等）、解析辅助函数、风险辅助函数（`hasAny`/`result` 等）。
- `internal/shellparse/coverage_shellparse_nestedflags_test.go`（1 个测试）：解释器布尔长选项后仍能分析 `-c` 内嵌命令，以及 `-o/-O` 后的继续扫描。
- `internal/shellparse/coverage_shellparse_riskgap_test.go`（1 个测试）：`sgdisk` 必须判定为 critical/destructive。

### internal/config / internal/audit / internal/container
- 未新增测试：config 91.0%、audit 87.2% 已达标；container 81.3% 按任务说明（目标 80）已达标跳过。

## 三、发现的真实缺陷（先写失败测试，最小修复，单独提交）

1. `2ccda8d fix(shellparse): classify sgdisk as critical destructive (Q201)`
   - 现象：`tables.go` 的 `prefixRules` 已把 `sgdisk` 列为 critical/destructive，但同文件 exact-name 规则里的 `sgdisk` 覆盖了它，实际判定为 High/system-change，低估了磁盘分区工具的破坏性。
   - 修复：删除 exact 规则中的 `sgdisk` 条目，使其走前缀规则的 critical/destructive；新增 `TestCoverageShellparseSgdiskIsDestructive` 守护，并校验 `gdisk`/`cgdisk` 一致性。
2. `ec095ec fix(shellparse): do not let boolean interpreter flags swallow -c (Q201)`
   - 现象：`bash --norc -c 'rm -rf /'`、`--noprofile`、`sh --posix` 等布尔长选项把后面的 `-c` 与脚本文本吞成选项值，解释器停留在 High/interpreter，内嵌命令的风险完全未分析。
   - 修复：`wrappers.go` 解析解释器选项时区分布尔长选项与带值选项（只有带值选项才跳过下一个词）；新增 `TestCoverageShellparseBoolLongOptionsAnalyseCommand`。
3. `05c6848 fix(shellparse): keep scanning interpreter options after -o/-O (Q201)`
   - 现象：`bash -o pipefail -c 'rm -rf /'`、`bash -O extglob -c ...` 在 `-o/-O` 选项处理后提前退出选项扫描，漏掉后续 `-c` 及其命令。
   - 修复：`wrappers.go` 中 `-o/-O` 分支改为 `continue Options` 继续扫描；上述测试追加断言。
   - 说明：以上三项为缺陷修复，单独提交，不与覆盖测试混在一起；测试分别在对应修复前可复现失败。

## 四、验证

- 全量覆盖（顺序执行，避免高并发负载干扰）：`go test -count=1 -p 1 -coverprofile=/tmp/low.cov ./internal/...` → **exit 0**，69 个包全部 `ok`；`go tool cover -func=/tmp/low.cov | tail -1` → `total: (statements) 85.2%`。
- 曾以默认并行 `go test -count=1 -cover ./internal/...` 运行：本任务包全部通过，但其他 Agent 的包出现偶发失败（`internal/daemon/api` `TestCoverageAPIRequestValidation`、`internal/login` `TestRunExpectBranchFailure`，以及既有 `internal/daemon` `TestStopIsHumanOnlyAndGraceful` 一次 5s 超时）；单独重跑这些包均通过，顺序全量（`-p 1`）全绿。这些失败与本次改动无直接关系，属并行负载下的 flake，已在报告中记录供主控复核。
- `internal/daemon` 额外通过 `go test -count=1 -race ./internal/daemon/`（9.x s，ok）。
- `gofmt -l internal/ cmd/`：无输出（全部格式正确）。
- `go vet ./...`：无输出（通过）。
- `staticcheck` 本任务涉及包：0 issues（`./internal/daemon/... ./internal/daemonclient/... ./internal/connect/... ./internal/scp/... ./internal/forward/... ./internal/cred/... ./internal/shellparse/... ./internal/config/... ./internal/audit/...`）。
- `golangci-lint run` 本任务涉及包：0 issues（修复了新增测试中的 3 处 `errcheck` 与 2 处 `revive` 未使用参数）；全仓剩余 `internal/termx/probe_noise.go:20 stripChildSetpgidNoise` unused（main 既有的 U1000，非本任务引入）。
- 全仓 lint 其余包归各 Agent 范围；本任务提交未触碰共享表与既有测试文件。

## 五、剩余缺口与说明

- `internal/container` 最终 81.3%：按本任务说明“目标 80? 已达标则跳过”未补测；若 Q201 严格按 85% 验收，仍有 3.7% 缺口，且不在 cov-mid1 / cov-mid2 的已分派列表内，需主控决定是否另派。
- `internal/sshtest` 66.1%（测试夹具包，不在本任务明确清单内），本任务未改动。
- 其余低于 85% 的包（ipc、host、connpool、storage、executor、release、backup、userservice、inspect、render、migrate、filex、mirror、changeplan、workflow、diagnosis、skills、rsync、share、doctor、termx、output、cmd/* 等）已由主控分派给 cov-mid1 / cov-mid2，本分支未接手，避免重复与覆盖冲突。
- 本报告所指“全仓 85.2%”为 `./internal/...` 的语句覆盖率（`/tmp/low.cov`），与 Q201 验收口径一致；cmd 包与集成测试未纳入该 profile。
