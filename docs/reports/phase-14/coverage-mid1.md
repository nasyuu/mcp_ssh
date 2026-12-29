# Q201 覆盖率补强报告（中间包，feature/cov-mid1）

## 1. 范围与基线

- 分支：`feature/cov-mid1`（worktree `/Users/nasyuu/Code/mcp_ssh-wt/cov-mid1`），基于 `main` 的 `24f1d30`（`fix(termx): keep ordinary command output verbatim; strict probes opt in to noise stripping`）。
- 基线口径：沿用任务委派时对 `main` 的逐包测量值（语句覆盖率）；本轮未改动产品代码与既有测试，只在八个包各新增独立测试文件。
- 补强后口径：执行
  `go test -count=1 -coverprofile=/tmp/mid1.cov ./internal/ipc ./internal/host ./internal/connpool ./internal/storage ./internal/executor ./internal/release ./internal/backup ./internal/userservice`，八个包全部通过；八包合计覆盖 2451/2601 条语句 = **94.2%**。
- 测试只使用 `t.TempDir`、本地回环/Unix socket、`net.Pipe`、`internal/sshtest` 与注入的 fake（handler、listener、进程/命令执行器、认证器等），未连接真实主机、未使用公司资料或私钥、未做未脱敏回放。

## 2. 总体与分包结果

| 包 | 基线 | 补强后 | 变化 | 覆盖/语句 |
|---|---|---|---|---|
| internal/ipc | 79.5% | 93.3% | +13.8pp | 627/672 |
| internal/host | 79.7% | 100.0% | +20.3pp | 330/330 |
| internal/connpool | 78.1% | 99.0% | +20.9pp | 104/105 |
| internal/storage | 73.4% | 89.7% | +16.3pp | 401/447 |
| internal/executor | 72.5% | 93.8% | +21.3pp | 273/291 |
| internal/release | 73.1% | 98.9% | +25.8pp | 173/175 |
| internal/backup | 74.0% | 92.2% | +18.2pp | 379/411 |
| internal/userservice | 70.6% | 96.5% | +25.9pp | 164/170 |

八个包均达到 Q201 要求的 85% 语句覆盖率；按补强后语句数加权，基线约 75.8%，补强后为 94.2%。

## 3. 新增测试文件与用例

新增文件（均为独立测试文件，未改动既有测试或产品代码）：

- `internal/ipc/coverage_ipc_branches_test.go`（package `ipc_test`）：
  `TestCovMid1DialValidationAndClamps`、`TestCovMid1DialPeerRejections`、`TestCovMid1DialHandshakeFailures`、`TestCovMid1ClientReadLoopFailures`、`TestCovMid1ClientCallNotifyAndEvents`、`TestCovMid1ServerHandlerErrorBranches`、`TestCovMid1ServerRawAndAuthenticatorBranches`、`TestCovMid1ServerHandlerLimit`、`TestCovMid1ServerLifecycle`、`TestCovMid1ConnReadErrors`、`TestCovMid1ConnLimitsAndWriteErrors`、`TestCovMid1SingleInstanceFailures`、`TestCovMid1TransportListenErrors`。
  覆盖：Dial 参数默认值与上限夹紧、peer 身份/端点属主拒绝、原始 Unix socket 畸形握手与畸形 welcome、客户端 readLoop 异常帧/非法帧/EOF 关闭原因、Call/Notify 编码与结果解码错误、事件队列溢出计数、Server 侧 handler 错误映射（取消/超时/内部错误/结果编码失败）、nil Handler、原始协议畸形 hello 与握手后非 request 帧、非 `*Error` 认证器错误、并发 handler 上限与通知丢弃、Server 生命周期、Conn 帧读取各错误分支与写入部分失败、单实例锁/pid 文件错误、Unix 监听/过期 socket 权限错误。
- `internal/ipc/coverage_ipc_internal_test.go`（package `ipc`）：
  `TestCovMid1NegotiatedFrameTable`、`TestCovMid1NewServerDefaultsAndZeroAuthenticator`、`TestCovMid1PeerIdentityOfNonUnixConn`、`TestCovMid1ServeAcceptTimeoutThenShutdown`、`TestCovMid1ServeAcceptError`、`TestCovMid1ServeAcceptAfterClose`。
  覆盖：帧大小协商表、NewServer 上限夹紧、零值 TokenAuthenticator、非 UnixConn 的 peerIdentityOf、Serve 的 accept 超时/普通错误/关闭后已接受连接分支（fake listener 注入）。
- `internal/host/coverage_host_branches_test.go`：
  `TestCovMid1NewValidationAndAccessors`、`TestCovMid1ResolveBranches`、`TestCovMid1JumpChainBranches`、`TestCovMid1FindTagsInheritance`、`TestCovMid1RiskInspections`、`TestCovMid1ApplyBranches`。
  覆盖：主机条目校验与访问器、主机名/IP/别名解析、Jump 链解析与成环拒绝、标签继承与 Find 过滤、风险检查、Apply 的冲突/受保护项/未知主机分支。
- `internal/connpool/coverage_connpool_branches_test.go`：
  `TestCovMid1DefaultsAndHealthSetter`、`TestCovMid1TrackRejectionsAndDuplicates`、`TestCovMid1MaxIdleEviction`、`TestCovMid1ReleaseDiscardBranches`。
  覆盖：默认值、健康状态 setter、拒绝与重复跟踪、空闲上限驱逐、释放时丢弃分支。
- `internal/storage/coverage_storage_branches_test.go`：
  `TestCovMid1OpenErrors`、`TestCovMid1StoreErrorPaths`、`TestCovMid1SchemaAndMigrationErrors`、`TestCovMid1DataSourceAndHelpers`、`TestCovMid1ApprovalBranches`、`TestCovMid1ClientBranches`、`TestCovMid1PendingMigrationsAndValidation`。
  覆盖：Open/权限/损坏数据库错误、Store 错误路径、Schema 与迁移错误、DataSource 与辅助函数、审批队列状态转换/过期/结算、客户端令牌生命周期、待执行迁移与参数校验。
- `internal/executor/coverage_executor_branches_test.go`：
  `TestCovMid1ExecValidationAndEncodings`、`TestCovMid1ExecStreamsAndInteractiveInput`、`TestCovMid1ExecInterruptModes`、`TestCovMid1ShellValidationAndProviderErrors`、`TestCovMid1ShellResultBranches`、`TestCovMid1ShellOptionsAndMaxOutput`、`TestCovMid1ShellInFlightInputAndInterrupt`、`TestCovMid1ShellInputErrorsAndSecret`。
  覆盖：Exec 参数校验与输出编码、输出流与交互输入、中断模式（interrupt/terminate/kill/detach）、Shell 校验与 provider 错误、Shell 结果未知/退出分支、Shell 选项与输出上限、运行中输入与中断、输入错误与敏感输入（fake ShellHandle + `sshtest` 本地回环）。
- `internal/release/coverage_release_branches_test.go`：
  `TestCovMid1VersionOrderingBoundaries`、`TestCovMid1HashFileErrors`、`TestCovMid1BuildManifestBranches`、`TestCovMid1ManifestReadWriteBranches`、`TestCovMid1ChecksumBranches`、`TestCovMid1PrivateKeyEncodings`、`TestCovMid1PublicKeyEncodingsAndVerify`、`TestCovMid1SBOMSkipsAndWrites`。
  覆盖：版本排序边界、文件哈希错误、清单构建/读写、校验和分支、私钥/公钥编码与验签、SBOM 跳过与写入。
- `internal/backup/coverage_backup_branches_test.go`：
  `TestCovMid1CreateErrors`、`TestCovMid1CollectBranches`、`TestCovMid1SnapshotDBBranches`、`TestCovMid1FileCopyHashBranches`、`TestCovMid1WriteArchiveBranches`、`TestCovMid1VerifyBranches`、`TestCovMid1ListBranches`、`TestCovMid1RestoreBranches`、`TestCovMid1ExtractBranches`、`TestCovMid1AtomicCopyBranches`。
  覆盖：创建错误、采集分支、SQLite 快照错误、文件拷贝/哈希、归档写入、校验、列表、恢复、解包与原子拷贝。
- `internal/userservice/coverage_userservice_branches_test.go`：
  `TestCovMid1NewDefaults`、`TestCovMid1UnsupportedPlatformOperations`、`TestCovMid1InstallFileErrors`、`TestCovMid1InstallRunnerFailures`、`TestCovMid1RestartStopAndStatus`、`TestCovMid1LogsBranches`、`TestCovMid1RemoveBranches`、`TestCovMid1RenderQuoting`。
  覆盖：New 默认值、不支持平台操作、安装文件错误与 runner 失败、重启/停止/状态、日志分支、移除分支、服务单元模板渲染与引号处理。

## 4. 发现并修复的缺陷

本轮未发现需要修复的产品缺陷；所有新增测试在正确读取现有接口/错误语义后通过，未改动任何产品代码，因此没有单独的缺陷修复提交。

## 5. 剩余缺口

- `internal/ipc`（627/672）：剩余主要为难以稳定注入的防御性/系统错误分支——`crypto/rand` 失败 panic、关闭后/pending 竞态分支、Server 回写 welcome/response 失败、协商后 `SetMaxFrame` 失败（当前参数已夹紧，正常不可达）、`peercred` syscall 失败、`writeError` 里 deadline 与 ctx 已取消的竞态分支，以及文件 chmod/pid 写入中间步骤错误。
- `internal/storage`（401/447）：迁移应用/加载的更多损坏文件组合、`settle`/`Expire` 的竞态与时间边界、`ListKV` 扫描错误、`newID` 随机源失败、`ensureFileMode` 错误路径。
- `internal/executor`（273/291）：`SendSecret` 仍未覆盖（0%）；`SendInput` 64.3%、`run` 89.9%、`Interrupt` 88.2%、`decodeOutput` 85.7%，剩余集中在真实 SSH/PTY 提供方的终端输入错误与输出解码兜底。
- `internal/backup`（379/411）：`writeArchive` 81.8%、`collect` 87.3%、`snapshotDB` 88.9%、`atomicCopy` 90.5%，剩余为归档/文件系统 I/O 失败与部分恢复解包边界。
- `internal/release`（173/175）：仅剩清单写入/临时文件重命名的少量 I/O 错误分支与 `WriteSBOM` 的写入失败分支。
- `internal/userservice`（164/170）：`Run` 0%（需要真实系统服务管理器执行，按测试规则不连接真实环境）、`New` 88.0%、`Install` 95.0%，剩余为平台服务管理器调用相关错误。
- `internal/host` 未覆盖语句为 0；`internal/connpool` 仅剩 `Close` 的 1 条防御性分支。

上述缺口均为错误注入困难的系统/竞态/平台分支，不影响八个包达到 85% 目标。

## 6. 验证记录

- `go test -count=1 -coverprofile=/tmp/mid1.cov ./internal/ipc ./internal/host ./internal/connpool ./internal/storage ./internal/executor ./internal/release ./internal/backup ./internal/userservice`：八个包全部 `ok`，覆盖率见第 2 节。
- `gofmt -l`（八个包目录）：空输出。
- `go vet`（八个包）：通过。
- `staticcheck`（八个包）：通过。
- `golangci-lint run`（八个包）：`0 issues`。
- `go test -count=1 -race`（八个包）：全部通过。
- 仅新增上述测试文件与本报告；未修改既有测试、产品代码及 `progress`/`remaining`/`traceability`/`current-status`/`handover` 等共享状态文档。
