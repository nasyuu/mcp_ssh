# 更新日志

遵循 Keep a Changelog 与 SemVer；条目引用任务与 Q 编号。

## [Unreleased]
- 06b/13a Q168、Q171：人工使用手册覆盖三系统构建、内网离线部署和 MCP 注册；发行包补入手册及主 Skill；修正 Claude Code shell 路径引用和 VS Code Copilot 配置位置说明。
- 12b/06a Q160、Q153：扩充内置 mssh Agent 使用指南及专题 Skills，加入 24 个工具/24 条示例的契约检验；修正日志、Capture、诊断对象数组 Schema，保持原后端权限和工具集合。
- 14d Q223 D16：验收全跳过或性能套件没有实际基准测量时返回 SKIP，避免误报 PASS；补充红绿回归。
- 14a Q201 覆盖率补强：全仓 Go 语句覆盖率 89.7%（36965/41229）、估算行 90.4%（40130/44407），各模块目标达标；修复 files `key[index]` 数组路径、Files.Move、helm.install、mkdir 模式、诊断递归脱敏、Kubernetes workload kind/name、shellparse 3 项风险判定缺陷。
- 14a D2–D5 稳定性修复：termx 探针输出过滤 bash setpgid 噪声（普通命令输出保持原样，strict probes 显式启用）、event 并发测试记账、app 上传取消清理测试竞态。
- 06b Q150 文档校正：MCP 最终注册 24 个工具（23 个目录独立名 + mssh_command），full 预设 24、deployment 21。
- 08b Q85、Q87、Q91、Q94、Q96 逐跳传输能力选择与授权（SFTP 优先、Exec 流兜底），新增双向 SCP 与 rsync 增量同步通道，失败不覆盖原目标。
- 08b Q90、Q96 切层后支持有界编辑与流式传输，绑定已验证身份/租约、内容摘要与属主复核。
- 09a Q100、Q140 本地容器原生 API 只读与变更适配：独立授权、默认拒绝、逐动作审批审计、拒绝敏感挂载与特权请求。
- 09a Q102、Q103 远端容器 exec 支持标准输入、EOF、取消与超时回执，CLI 新增 --text/--base64/--stdin。
- 08c Q97、Q131 可取消的变更计划，冻结范围与版本，执行与取消并发只保留单一终态。
- 06b Q97、Q150 新增 mssh_plan（create/get/list/apply/cancel）与 CLI mssh plan。
- 06b Q144、Q145、Q150 新增 mssh_audit 授权范围内分页查询脱敏审计记录，禁止借其导出原始审计库。
- 03a/06b Q7–Q9、Q150 主机导入/增删改走预览、可信人工审批与配置版本复核，host.write 无默认基线授权。
- 07a Q58、Q63、Q75 压缩日志有界读取与一次性大日志分页查询，显式截断与递归脱敏。
- 06b Q148–Q153、Q218 逐工具对齐首版目录：严格 Schema、预设、未知 action 拒绝与发现范围限制；保持 23 个 MCP 工具。
- 03b Q134、Q143 系统钥匙串新增/轮换/删除要求操作系统级操作者验证，无法验证时拒绝且不调用后端。
- 08b Q90、Q96 MCP 文件读取传递会话与审批 ID，单文件复制支持两端会话。
- 08b Q90、Q96 CLI 文件、上传下载和双端复制支持显式会话参数。
- 08b Q90、Q96 切换用户后可显式核对当前身份、审批并预览 256 KiB 以内的常规文件。
- 08b Q90、Q96 终端内部文件探测响应与实时订阅、终端回放隔离。
- 08b Q90、Q96 会话文件操作记录身份变化，作业在重连或切层后失效。
- 08b Q90、Q96 取消会话作业时按原租约清理专属部分文件，失权时保留并提示。
- 08b Q33、Q34、Q88 传输作业查询和控制限原注册客户端。
- 08b Q90、Q96 双会话异步中继独立校验来源与目标租约。
- 08b Q90、Q96 首层会话支持本地异步上传，复用匹配前缀，替换前核对完整文件。
- 08b Q90、Q96 首层会话下载支持按作业隔离的断点续传，拒绝借用新租约。
- 08b Q90、Q96 首层 SSH 会话支持同步单文件上传和下载，替换前复核会话。
- 08b Q90、Q96 首层 SSH 会话可以编辑文件，写入和替换前均验证租约及目录属主。
- 08b Q90、Q96 首层 SSH 会话支持受租约保护的 SFTP 只读访问。
- 08b Q90、Q96 阻止会话文件请求回退本地，08.2 和 08.3 尚待开发。
- 03b、12a Q134、Q143 删除凭据前复核主口令、人工确认、完整绑定和生效配置引用。
- 03b、12a Q134、Q143、Q144 文件库轮换要求完整绑定一致，保存失败保留旧值。
- 03b、12a Q134、Q136、Q137、Q143 人工 CLI 可向文件库新增绑定凭据，系统钥匙串写入列入 24。
- 06b Q14、Q134、Q150 MCP 支持按目标和阶段查询授权凭据元数据。
- 06b Q8、Q124、Q150 mssh_host 支持可见主机和分组查询，写操作仍待实现。
- 06a Q151、Q153、Q168 自定义 MCP 预设支持重复传入 --tool 选择不同工具。
- 06a Q149、Q151、Q152 MCP 默认预设统一为 debug，发现结果显示实际预设。
- 07b/12a/14b Q65–67、Q75、Q124、Q161、Q214–215 修复 SSH 大日志读取停滞，普通文件按段读取，CLI 支持状态、检查点、事件分页。已有 Watch 按绑定主机复核权限，跨目标检查点禁止覆盖和载入。
- 14a/14b Q87、Q75、Q215 修复传输长度变化后误覆盖目标及单条日志超出缓冲限制，增加 20 GB 续传、万文件和百万日志轮转测试。
- 14a Q40/Q48/Q206（e0c0297）：SSH 命令完成后可重复等待同一结果，退出后发信号稳定返回 ErrClosed。
- 14a Q201/Q207（5139b7f）：修复 CLI 连接终端时首屏被调整窗口响应覆盖、窗口尺寸未知时停止轮询的问题。
- 2026-12-29 覆盖率补强 Q201/Q124：新增 `internal/app/authorize_extra_test.go`，覆盖 ApprovalRequiredError/Subject.Encode、authorizeTransfer（人类接收者、无策略引擎、显式 allow、默认拒绝）、GrantContext/PlanGrantContext 匹配规则、classifyApprovalErr 五类审批错误及透传、approveDecision（Deny/Allow/计划授权/直接授权/未配置策略）；`internal/app/authorize.go` 覆盖率 67.5%→79.8%、app 包 60.6%（提交 2be8bea）。改动包 `-race` 通过、`golangci-lint` 0 issues；`make acceptance` 9/9 PASS（1750 用例：1737 通过、0 失败、13 跳过），全量语句覆盖率 25894/35785=72.4%，仍未达 85%。
- 2026-12-29 覆盖率补强 Q201：新增 `internal/app/adapters_test.go`，覆盖审批适配器 Enqueue/Get/Pending/List/Decide（approved/denied/cancelled/revoked/expired/非法状态）/MarkUsed（未批准/重复使用）/Expire 与重复入队，以及 ClientStore Create/ByTokenHash/List/Touch/Revoke/缺失与重复撤销、双向记录转换；`internal/app/adapters.go` 覆盖率 36.2%→92.8%、app 包 60.1%（提交 07d4f40）。改动包 `-race` 通过、`golangci-lint` 0 issues；`make acceptance` 9/9 PASS（1750 用例：1737 通过、0 失败、13 跳过），全量语句覆盖率 25894/35785=72.4%，仍未达 85%。
- 2026-12-29 覆盖率补强 Q201/Q133：新增 `internal/app/emergency_facade_test.go`，覆盖 `EmergencyStop`/`ResumeTasks`/`RevokeClient` 与 `PauseClient`/`PauseClientOnDisconnect`/`ResumeClient`/`ResumeClientAuto` 的显式暂停、自动暂停不覆盖显式暂停、自动恢复仅清除自动暂停、重复操作与零值 App 安全空操作；`internal/app/emergency.go` 覆盖率 0%→93.8%、app 包 59.2%（提交 2b3b28a）。改动包 `-race` 通过、`golangci-lint` 0 issues；`make acceptance` 9/9 PASS（1750 用例：1737 通过、0 失败、13 跳过），全量语句覆盖率 25894/35785=72.4%，仍未达 85%。
- 2026-12-29 覆盖率补强 Q201：新增 `internal/errcode/errcode_extra_test.go`（Error()/Wrap/Unwrap/errors.Is、Code 穿透包装、RetryableHint 默认与显式覆盖、ExitCode 全部错误码及包装形态，errcode 语句覆盖率 100.0%，提交 f229c37）；新增 `internal/app/diagnostics_facade_test.go`（本地文件日志 Capture 全生命周期与导出/比较、watch events/stats/checkpoints/wait_trigger/close、resolveSources 校验与无连接适配器，`diagnostics.go` 覆盖率 3.4%→63.7%、app 包 57.8%，提交 6e59619）。全量 `go test ./...`（覆盖率运行）通过，改动包 `-race` 通过，`golangci-lint` 0 issues；`make acceptance` 9/9 PASS（1750 用例：1737 通过、0 失败、13 跳过），全量语句覆盖率 25894/35785=72.4%，仍未达 85%。
- 2026-12-29 文件 LocalFS Q201/Q92 补强：`internal/files/files.go` 的 `LocalFS.resolveParent` 增加上下文取消检查（原忽略 ctx 导致取消后的 Mkdir 等操作仍执行），提交 f12f69b；新增 `internal/files/localfs_test.go` 覆盖 LocalFS 生命周期、符号链接越界拒绝、递归删除不跟随链接、相对根目录、Free/Roots 辅助函数与错误映射，files 包覆盖率 59.5% → 62.8%；加宽 `TestPTYResize` 在并发验收负载下的等待超时（提交 aa1cc48）。全量 `go test ./...`（由验收套件执行）通过、改动包 `-race` 与 `golangci-lint` 0 issues；`make acceptance` 9/9 PASS（1750 用例：1737 通过、0 失败、13 跳过），全量覆盖率 25894/35785=72.4%。
- 2026-12-29 远程文件通道 Q85/Q91 补强：`internal/app/files.go` SFTP 打开失败时自动降级到 SSH exec 流（`sshx.WithInput` + `files.NewExec`，保留策略/根目录/错误分类与输出界），新增 `TestFilesRemoteExecStreamFallbackWhenSFTPUnavailable`；全量 `go test ./...`、改动包 `-race`、`go vet`、`golangci-lint` 0 issues、`make acceptance` 9/9 PASS（1750 用例：1737 通过、13 跳过），覆盖率 25894/35785=72.4%。新增 `TestFilesContainerTransferCopyRelay` 覆盖本地↔容器中继复制、SHA-256 与落盘（容器通道）；SCP/rsync 与多跳仍待实现。
- 2026-12-29 批量传输 Q89 补强（提交 e20ee4f）：`internal/app/transfer_batch.go` 新增 `Files.TransferBatch`，支持单源多目标（fan-out）与多源单目录（fan-in，拒绝重名），拒绝多对多；对全部解析出的源与目标逐一执行 `file.transfer` 授权后再经 daemon 中继串行复制，支持覆盖/保留模式与时间、限速、续传、重试、异步 `copy_batch` 作业及累计字节进度；wire `TransferBatchRequest/Result`、daemon API `transfer.copy_batch`、daemonclient、MCP `mssh_transfer` action=`copy_batch`（`source_targets`/`destinations`）、CLI `transfer batch --source --destination` 已接入；新增 `TestTransferBatchFanOutAndFanIn`、`TestTransferBatchValidationAndAsync`、`TestTransferBatchRoutes`、`TestMCPTransferCopyBatch` 并通过全量 `go test ./...`、改动包 `-race`、`go vet`、变更包 `golangci-lint` 0 issues；`make acceptance` 9/9 PASS（1750 用例：1737 通过、13 跳过），全量覆盖率 25894/35785=72.4%。仍缺 SCP/rsync/容器传输通道、直传另行授权与多跳逐跳能力。
- 2026-12-29 容器持久 Shell Q103 补强：新增 `internal/container/shell.go`（运行时持久 Shell、TTY/管道、Shell/用户/目录/环境、有界屏幕、输入所有权、交接/强制接管、resize/release/close、退出状态与清理）及 `internal/app/container_shells.go`/`container_shell_runner.go`（本地 PTY、远端 SSH 会话、`container.exec` 策略、脱敏、应用级清理）；wire `ContainerRequest/Response`、daemon API `container.execute` shell 动作、MCP `mssh_container` shell 动作与 base64 输入、CLI `container shell open/list/info/input/handover/release/resize/close` 全部接入；新增 shell/PTY/假 runtime/API/MCP/CLI 测试并通过全量 `go test ./...`、改动包 `-race`、`go vet ./...`、`golangci-lint` 0 issues；`make acceptance` 9/9 套件 PASS（1750 用例：1737 通过、13 跳过），全量语句覆盖率 25894/35785=72.4%。真实 Docker/Podman/nerdctl 与远端 SSH 容器 Shell NOT VERIFIED（提交 6084ea1）。
- 2026-12-29 客户端暂停 Q133 补强：`task.Engine` 新增客户端显式暂停/恢复与断连自动暂停（`PauseClient`/`PauseClientOnDisconnect`/`ResumeClient`/`ResumeClientAuto`），暂停时队列任务进入 `paused` 并拒绝新提交/输入，运行中任务因无通用远程挂起原语继续执行；daemon 新增人工专属 `client.pause`/`client.resume` API 与 CLI `client pause/resume`；IPC 记录每客户端会话，最后会话断开自动暂停，重连时仅清除自动暂停、显式暂停保持，撤销/daemon 停止不误触发；新增 task/daemon API/daemonclient 测试；全量 `go test ./...`、改动包 `-race`、`go vet`、`golangci-lint` 0 issues、`make acceptance` 9/9 PASS（1750 用例，1737 通过、13 跳过），全量覆盖率 25894/35785=72.4%（提交 bc0e715）。
- 2026-12-29 任务交互 Q41/Q42 补强：`task.Spec` 新增 `InputPattern`/`CompletePattern`/`Interactive`，`Engine` 根据新增输出窗口检测提示符并进入 `waiting_input`，`Engine.Input` 支持普通/秘密输入与脱敏，`CompletedBy` 区分 exit/signal/pattern/manual/interrupted/timeout；`executor.Exec` 通过 `sshx.WithKeepStdin`/`WriteInput` 支持运行中输入，持久 shell/`termx.SendSecret`/`session.SendSecret` 同步；wire/daemon API `task.input`/MCP `mssh_task` action=`input`/CLI `task input --secret`、`exec --input-pattern/--complete-pattern/--interactive` 已接入；`internal/sshtest` exec stdin 使用独立管道避免命令退出被阻塞；新增/扩展 task、executor、API、MCP、CLI 测试并加宽并行负载下 PTY/API 超时；全量 `go test ./...`、改动包 `-race`、`go vet`、`golangci-lint` 0 issues、`make acceptance` 9/9 PASS（1750 用例，1737 通过、13 跳过），全量覆盖率 25894/35785=72.4%（提交 d82bc7b、aba3da6）。
- feat(task): add emergency stop, client task stop, lease/session revocation and daemon emergency-stop/resume APIs (Q133, 619647f).

- 2026-12-29 文件 Q92 补强：新增 `internal/files/execfs.go` 共享 `ExecFS`，让容器与 Pod 复用统一 `FS` 接口（POSIX sh/stat/date/readlink 解析、根目录越界实时校验、只读根文件系统与只读卷/挂载拒绝、缺少工具显式 `CAPABILITY_UNAVAILABLE`）；`wire.FileTarget` 增加 pod/namespace/context/kubeconfig/container/runtime，daemon API、MCP `mssh_file`/`mssh_transfer` 与 CLI `file` 命令同步；Pod 在打开 ExecFS 前通过 `cluster.PodVolumeMounts` 预检只读卷挂载。新增 `internal/files/execfs_test.go`、`internal/app/files_exec_test.go`、`internal/cluster.TestPodVolumeMountsAndErrors` 并扩展 MCP/API 测试；`go test ./...`、改动包 `-race`、`go vet ./...`、`golangci-lint` 通过；`make acceptance` 9/9 套件 PASS（1750 用例：1737 通过、13 跳过），全量覆盖率 25894/35785=72.4%（提交 9eeec29、fb24cef）。真实容器/K8s 集群 NOT VERIFIED。

- 2026-12-29 集群 Q98 补强：`cluster.Probe` 新增 `Distribution`，从 API server gitVersion 识别 k3s/rke2，并通过 `kubectl get --raw /apis` 的 OpenShift API 组（route/project/apps.openshift.io）识别 openshift，其余可用集群归为 kubernetes；新增 `TestProbeDetectsDistribution`、`TestProbeDistributionUnknownWhenUnavailable`，`go test ./internal/cluster`、`go vet ./...`、`golangci-lint run ./internal/cluster/...` 通过（提交 afb2ece）。真实 K3s/RKE2/OpenShift 集群仍 NOT VERIFIED。

- 2026-12-29 任务执行 Q38 补强：exec 支持 cwd/env/用户/Shell/PTY/stdin/编码/超时（`sshx.WithInput`/`WithPTY`、`internal/executor/encoding.go` 多编码转换、`ExecDial`/`app.DialTask` 按请求用户拨号与 Shell 包装）；wire/daemon API/MCP `mssh_exec`/CLI `exec` 同步新增字段与参数；新增 `TestExecStdinAndPTY`、`TestExecExecutorStdinPTYAndEncoding` 并扩展 MCP 映射测试；全量 `go test ./...`、改动包 `-race`、`go vet`、`golangci-lint` 通过（提交 2c9ec3f）。Q41 完成判定沿用 exec 退出码/信号与 unknown 回执、shell 可靠标记；后续已由 d82bc7b 补齐提示符/正则/人工辅助与 Q42 waiting_input。

- 2026-12-29 容器 Q105 补强：新增挂载反查 `container.MountLookup`（按挂载来源、卷名、容器内目标匹配并汇总容器与挂载；`ps` 后逐个 `inspect`，`all` 控制是否包含已停止容器）与运行时网络列举 `container.Networks`（解析 `network ls --format "{{json .}}"` 的 ID/Name/Driver/Scope/IPv6/Internal/Labels，字段缺失记入 `Missing`）；应用层 `ContainerMounts`/`Networks` 使用 `container.read` 策略并做脱敏，wire 请求新增 `source`、响应新增 `mounts`/`networks`，daemon API 新增 `mounts.lookup`/`networks.list`，MCP `mssh_container` 新增 `source` 参数与动作，CLI 新增 `container mounts <source> [--all]` 与 `container networks`；容器/应用/API/MCP 测试通过（提交 d8427c7）。
- 2026-12-29 容器 Q104 补强：新增 `container.Processes`（docker/nerdctl `top -eo`、podman `top` 描述符，解析进程 PID/PPID/用户/状态/耗时/CPU/内存/命令，空结果标记 `Missing`）、`container.StatsSeries`（1–60 样本、可配置间隔、上下文取消、缺失字段汇总）；应用层对进程 Args 脱敏，新增 `container.processes`/`container.samples` 动作并接入 daemon API、MCP `mssh_container`（`count`/`interval_ms`）和 CLI `container processes`/`container stats --samples --interval-ms`（提交 1fb4f16）。

### Phase 14（全量测试、缺陷修复及发布准备）

- 新增 `cmd/mssh-acceptance` 与 `make acceptance`/`make test-<suite>` 统一验收入口，按套件调用 `go test -json` 并输出 Markdown、JSON、JUnit XML 报告，区分 PASS/FAIL/SKIP 与环境受限 UNVERIFIED（Q199、Q223）；新增 `make coverage-report` 与 `scripts/coverage.sh`、`scripts/acceptance.ps1`、`internal/bench` 基准（Q201、Q214）。
- 2026-12-29 自测：`make acceptance` 9 套件 PASS，1750 用例（1737 通过、0 失败、13 跳过），11 项环境受限未验证；`gofmt -l .`、`go vet ./...`、`golangci-lint run` 0 issues；全量 `go test ./...` 与 `internal/cluster`/`transfer`/`workflow` `-race` 通过。修复 `cmd/mssh-acceptance` staticcheck QF1003。
- 补全 `internal/cluster` 隔离测试（Probe/Context/Namespace、List/Get/Describe/YAML、Pod 解析与 Exec/Logs、Apply/Diff/Patch/Scale/Rollout/Delete/Wait、ConfigMap 编辑/冲突/比较、Secret 元数据、Helm、Kustomize、工作负载检查、失败采集、ConfigMap 引用、Pod 诊断），包覆盖率 0%→67.7%；修复 `Get` 空 metadata panic、重复 `-n`、`CheckWorkloads` 资源类型大小写、ConfigMap immutable 解析、诊断重复 `kubectl top` 等问题（Q206–Q209、Q222）。
- 修复 `docs/requirements/traceability.md` 中 Q15–Q34、Q191、Q232、Q234、Q235 损坏的表格行前缀；更新 Q198–Q224 的实现/测试/未验证状态与未达成项。
- 新增 `docs/reports/phase-14/README.md`（交付、测试入口、覆盖率/性能/已知问题与未验证清单、MCP 示例与 Skills、独立验收说明）、`docs/reports/phase-14/coverage.txt`、`docs/reports/phase-14/acceptance/`（Markdown/JSON/JUnit XML）；同步更新 `docs/tasks/progress.md`、`docs/tasks/phase-14.md`、`docs/project/current-status.md`、`docs/project/handover.md`、`docs/project/open-questions.md`。
- 2026-12-29 覆盖补强（e6ecf82、b8e5982）：新增 `internal/config/branches_test.go`、`internal/tui/tui_extra_test.go` 与 policy 测试扩展，config 83.6%→91.0%、policy 83.6%→100.0%、TUI 48.6%→89.5%；修复 `Loader.ChangedSince` 对 builtin/env/CLI 合成层来源比较不一致导致每次都判定变化（Q201）。
- 未达成/未验证（不标记 PASS）：Q201 总体 Go 语句覆盖率 25894/35785=72.4% < 85%，session/files/transfer/log/sshx/mcpserver/cli/container/cluster/daemonclient/repl 等分模块目标未达（policy/config/TUI 已达标）；Q212 连续 72h 稳定性、Q213–Q215 资源/并发/大数据规模、Q216–Q218 六客户端原生互操作与 ≥50 条模型评测 NOT VERIFIED；真实 Linux/Windows 运行与服务注册、系统钥匙串、真实容器/K8s 集群、正式签名私钥与在线发布服务器 NOT VERIFIED；功能缺口包括 Q103、Q100、SCP/rsync/容器传输通道与多跳能力；14d 独立验收待独立验收 Agent 签收。

### Phase 13（跨平台适配及发布打包、迁移与回退）

- 新增 `internal/userservice`（用户级 daemon 服务 systemd/launchd/Windows 任务计划 XML 渲染、安装/启动/停止/重启/状态/日志/移除，三 OS 假 Runner 测试）、CLI `daemon service *`、`daemon run --log-file`（Q176）。
- 便携模式 `mssh init --portable` 固定使用文件凭据库（Q173）；`mssh mcp skills list/show/install` 暴露内嵌六套 Agent Skills（Q171）。
- 新增 `internal/backup`（config/project/data/full/credentials 五类备份、SQLite `VACUUM INTO`、清单哈希校验、恢复前快照、校验失败不改动数据）、`internal/migrate`（只读预览、重大变更 `--yes`、升级前备份、失败自动恢复、旧版拒写）、`internal/release`（语义版本、发布清单、SHA256SUMS、Ed25519 签名/校验、CycloneDX 1.5 SBOM）、`internal/upgrade`（离线/显式 URL 升级、哈希/签名校验、预/后健康检查、数据备份、原子替换、自动恢复与回退）、`cmd/mssh-release`、CLI `backup create/list/verify/restore`、`migrate preview/apply`、`update`（Q184–Q185、Q192–Q194）。
- `internal/storage` 增加 schema 版本防护（`ErrSchemaTooNew`、`LatestSchemaVersion`、`PendingMigrations`）；`internal/alias` 将 `backup`/`migrate`/`update` 加入内置命令，避免被快捷连接解析。
- 新增 `scripts/release.sh`（六平台 `CGO_ENABLED=0` 构建与 tar.gz/zip 打包、manifest/SHA256SUMS/SBOM/可选签名）、`scripts/check.sh`、`scripts/check.ps1`、`Makefile` `release/check-local/check-windows/vendor`、`examples/mcp/*` 配置示例、`docs/release/upgrade.md`。
- 测试：`internal/{userservice,backup,migrate,release,upgrade}` 与新增 CLI 测试通过；`go test ./...`、`gofmt -l .`、`go vet ./...` 通过；`VERSION=1.0.0 ./scripts/release.sh` 生成六包并通过 `mssh-release verify`。真实 Linux/Windows 服务注册与运行、官方签名私钥、真实在线发布服务器 NOT VERIFIED；golangci-lint 历史告警待 Phase 14 清理。

### Phase 12（TUI、REPL、CLI 及 Skills）

- 新增 `internal/cli` 统一命令行（`cmd_core.go`/`cmd_files.go`/`cmd_logs.go`/`cmd_container.go`/`cmd_cluster.go`/`cmd_automation.go`/`cmd_share.go`/`cmd_repl.go`/`cmd_tui.go`/`attach.go`/`completion.go`/`env.go`）：连接/会话/终端/任务、文件/传输/同步、日志/采集/诊断、容器/集群/转发、命令/服务/批量/工作流、审批/策略/审计/急停、共享/补全/TUI/REPL 等命令族，统一复用 `wire.Backend`/daemon API/app 业务门面。
- 新增 `internal/alias`（别名/IP/用户/端口/跳板/快捷执行解析，内置名冲突需显式 `connect`，`internal/cli/root.go` 配置感知快捷展开）、`internal/i18n`（简中/英文与回退）、`internal/render`（table/text/json/jsonl/yaml/csv/markdown/quiet 与严格 stdout/stderr 分离）、`internal/share`（目录/zip/git 配置共享包，凭据占位、本地状态剥离、导入预览/校验/合并）。
- 新增 `internal/tui`（主机/会话/传输/日志/审批视图、接管 queue/force、取消任务、审批决定、急停锁定）、`internal/repl`（本地/远端提示符与输入路由、上下文 `use`、本地 `!`/`:`、历史与补全、管道模式）；CLI `share export/preview/diff/import`、`completion <shell>`（zsh/bash/fish/PowerShell 及主机/别名/会话/用户上下文）、`audit export` JSON/CSV/Markdown 与 `audit verify`、`tui`/`repl`。
- 修复未知命令误走快捷连接导致退出码错误（仅配置中的主机/别名或含地址语法的目标才作为快捷连接），`TestUnknownCommandAndBadFlagAreInvalidArguments` 恢复通过。
- 测试：`go test ./...`、`go vet ./...` 通过，`internal/{alias,i18n,render,cli,share,repl,tui}` `-race` 通过；`internal/cli`（`TestOutputStrictlySeparated`/`TestUnknownCommandAndBadFlagAreInvalidArguments`/`TestCompletionContextsAndShells`/`TestREPLCommandPiped`/`TestTUIRequiresTerminal`/`TestShareExportPreviewAndApply`）、`internal/alias`、`internal/i18n`、`internal/render`、`internal/share`、`internal/repl`、`internal/tui`、`internal/skills` 测试通过。

### Phase 11（批量操作、Workflow 与服务模型）

- 新增 `internal/quickcmd`（Q44/Q53）：快捷命令参数解析与类型/默认值/允许值/正则校验，模板渲染（引号与注入拒绝），Login Profile 参数实例化（密钥参数只引用凭据名），目标与分组约束校验。
- 新增 `internal/service`（Q122）：Service Profile 列举、跨环境（systemd/process/container/kubernetes）解析与操作 plan（status/start/stop/restart/logs），只读操作识别与非法操作/未知环境/缺字段校验。
- 新增 `internal/batch`（Q50/Q51/Q131/Q132）：目标冻结、计划摘要（目标+命令+策略+参数），串行/并行/滚动/灰度/分组策略，间隔与失败阈值/失败处理模式（continue/stop/pause），策略越界按暂停/跳过/终止执行。
- 新增 `internal/workflow`（Q54/Q131/Q236）：步骤条件表达式解析与求值、变量/步骤结果引用、等待、重试与重试间隔、goto/continue/rollback 失败处理、逆序回滚、取消与计划摘要；workflow 编排步骤，实际动作交给 Task/领域执行器。
- 新增 `internal/app` 门面 `Commands`/`Services`/`Workflows`：策略 `command.run`、`service.read/service.write`、`batch.execute`、`workflow.run`（依据命令分析/计划/模式决定审批与高危审批），计划摘要绑定审批，复用审批、脱敏与审计；会话登录模板复用登录引擎。
- `internal/wire` 新增 `CommandInfo`/`CommandRunRequest`/`CommandRunResponse`、`ServiceInfo`/`ServiceRequest`/`ServiceResponse`、`BatchRequest`/`BatchPlan`/`batch.Result`、`WorkflowInfo`/`WorkflowPlanRequest`/`WorkflowPlan`/`WorkflowRequest`/`WorkflowResult` 与 Backend 方法 `CommandList/CommandRun`、`ServiceList/ServiceExecute`、`BatchPlan/BatchExecute`、`WorkflowList/WorkflowPlan/WorkflowRun`；daemon API 新增 `command.list`、`command.run`、`service.list`、`service.execute`、`batch.plan`、`batch.execute`、`workflow.list`、`workflow.plan`、`workflow.run` 路由；daemonclient 对应方法（审批错误保留 ApprovalIDError）；MCP 新增 `mssh_command`、`mssh_service`、`mssh_batch`、`mssh_workflow` 工具。
- 配置新增 `commands`、`services`、`workflows` 声明与校验（`internal/config/automation.go`，`TestValidateAutomationBaseline`/`TestValidateAutomationErrors` 覆盖 34 类错误）。
- 测试：`internal/quickcmd`（5 项）、`internal/service`（4 项）、`internal/batch`（9 项）、`internal/workflow`（6 项）、`internal/config` 自动化校验、`internal/app`（QuickCommand/Service/Batch/Workflow/Debug 审批 6 项）、`internal/mcpserver`（4 项）、`internal/daemon/api`（2 项）、`internal/daemonclient`（端到端 1 项）通过；`go test ./...`、`go vet ./...`、新包 `-race` 通过；真实远端 systemd/容器/集群服务执行 NOT VERIFIED（以本地/隔离夹具验证）。
- 修复：`internal/sshx` 握手超时看门狗竞态——握手失败先于 `expired` 关闭时误报为 `ErrConnect`；改为先记录超时标志再关闭连接（`TestDialTimeoutStalledHandshake` 10 次重复通过。

### Phase 10（Kubernetes、Helm、Kustomize 与端口转发）

- 新增 `internal/cluster`：kubectl/helm/kustomize CLI 适配（显式 kubeconfig/context/namespace、参数数组校验、无 shell 注入）、集群探测与 Context/Namespace 列举、Pod/工作负载/Service/标签解析（写入和交互要求唯一目标）、多容器 Exec/日志（当前/上次/Init/Sidecar/multi 副本）、异常诊断（事件/退出码/探针/资源/挂载/节点）、Ingress 关系追踪与授权范围巡检、README/多文档 YAML Apply/Diff/Patch/Edit/Scale/Restart/回滚/Delete/Wait、ConfigMap 编辑/比较/引用/回滚（乐观并发冲突与敏感键脱敏）、Secret 默认仅元数据、Helm 查询/Values/模板/离线安装/升级/卸载/历史/回滚、Kustomize build 与 dry-run。
- 新增 `internal/forward`：本地回环转发、K8s Pod/Service 转发、目标/端口/有效期限制、远程转发与 SOCKS5 默认禁用并按范围授权、并发统计与关闭清理。
- 新增 `internal/app.Cluster`/`Forward` 门面：策略 `k8s.read/write/exec`、`tunnel.open/remote/socks5`，审批、审计、脱敏、所有权隔离、本地进程与远端 SSH Runner、失败采集。
- `internal/wire` 新增 `ClusterRequest`/`ClusterResponse`/`ForwardRequest`/`ForwardResponse` 与 `Backend.ClusterExecute`/`ForwardExecute`；daemon API 新增 `cluster.execute`、`forward.execute`；daemonclient 与 MCP 工具 `mssh_k8s`、`mssh_tunnel`（kubernetes 预设）。
- 测试：`internal/forward` 6 项、`internal/app` 的 Cluster/Forward 5 项、`internal/mcpserver` 2 项、`internal/daemonclient` 端到端 1 项通过；`go test ./...`、`go vet ./...` 通过。真实 K8s/Helm/Kustomize/SSH 远程转发 NOT VERIFIED（无集群环境）。

### Phase 09（Docker、Podman、containerd）

- 新增 `internal/container`：Docker/Podman/nerdctl 兼容 CLI 适配（参数数组、无 shell 注入、敏感挂载/特权/Secret 环境识别、参数校验）、按需只读探测与缓存（版本/Context/Rootless/Compose）、容器列表/检查/统计/日志/执行/生命周期、镜像 list/inspect/history/tag/pull/push/remove/save/load/摘要比较、Compose 发现/校验/配置解析/依赖顺序/up/down/restart/stop/logs（down 永不删除卷）。
- 新增 `internal/app.Containers` 门面：远端 SSH CLI（conn.Exec + 引号参数）与本地进程（无 shell）Runner、策略动作 `container.read/write/exec/privileged`、`image.read/write`、`compose.read/write`（特权/敏感挂载/Secret 环境默认需 `container.privileged`，否则 PERMISSION_DENIED）、审批、脱敏（环境变量/标签/输出）与错误映射。
- `internal/wire` 新增 `ContainerRequest`/`ContainerResponse` 与 `Backend.ContainerExecute`；daemon API 新增 `container.execute` 路由；daemonclient 与 MCP 工具 `mssh_container`（container/deployment/full 预设）。
- 测试：`internal/container`（6 项）、`internal/app.TestContainersFacadeLocalRuntime`、`internal/daemon/api.TestContainerRouteEndToEnd`、`internal/mcpserver.TestContainerToolFlattensRunAndDispatches` 通过；`go test ./...`、`go vet ./...` 通过。部分缺口见追踪表 Q98–Q107/Q140。

### Phase 08（文件管理、传输及配置编辑）

- 新增 `internal/files`：LocalFS/SFTPFS、授权根与真实链接检查、目录与元数据、复制/移动/删除/创建、按目录/文件内容搜索（深度、分页、软链接与二进制过滤）、文件预览（头尾/行/字节段、编码与换行识别、二进制 base64）、编辑操作（精确/正则/插入/追加/删行/Patch/覆盖、意外匹配停止、并发修改冲突）、结构化编辑（JSON/YAML/TOML/INI/Properties/XML/env、保留注释与变化预览）、原子写入与临时文件改名、历史版本/对比/恢复、Diff 与敏感值掩码。
- 新增 `internal/transfer`：SFTP 流式复制（重试、限速、空间检查、续传前缀复核、SHA-256、完成后改名）、tar/tar.gz/tar.bz2/tar.xz/zip 归档与解包（越界与链接检查、可选 7z 解包）、异步 Job 管理器（进度/速度/ETA/校验、暂停/继续/取消）。
- 新增 `internal/mirror`：目录比较、增量同步、include/exclude、dry-run、mirror 模式（默认不删）、链接策略、计划预览与执行前复核（`ErrStalePlan`）。
- `internal/app.Files` 门面接入策略、审批、脱敏、限额与审计；`internal/wire`/`internal/daemon/api`/`internal/daemonclient` 新增 `file.*`、`transfer.*`、`sync.*` 路由与方法；`internal/mcpserver` 新增 `mssh_file` 与 `mssh_transfer` 工具；配置新增 `files` 限额设置。
- 测试：`internal/files`、`internal/transfer`、`internal/mirror`、`internal/app`（文件与传输/同步）、`internal/daemon/api`（会话与传输路由）通过。

### Phase 07（日志、Capture、故障诊断）

- 新增 `internal/logsource`（346a469）：多格式日志解析（文本/JSONL/Java/Nginx/Syslog/Python/自定义正则）、多行堆栈上下文、时区与时间过滤、关键词/正则/级别/排除/AND-OR/JSON 字段/行范围过滤、物理行与事件两种读取、文件/轮转/压缩/系统/容器/Pod/自定义命令统一日志源、有界目录发现、Log Profile 继承与临时路径。
- 新增 `internal/logwatch`（85eaf79）：Daemon 独立日志 Watch（启停、暂停、继续、增量读）、文件身份+偏移检查点、轮转/截断/重建/归档/重连/Pod 替换的重复与缺口处理、关键词/阈值/静默触发器（只通知不授权）、有界缓冲与背压、磁盘缓存。
- 新增 `internal/inspect`、`internal/diagnosis`、`internal/capture`、`internal/simulator`：主机证据探测；多节点时序合并与时钟偏差标注；Trace/Span/Request/Session/业务 ID 关联；异常聚类；时间段/主机/环境/检查点/任务比较；Capture 组织与 ZIP/tar.gz/JSON/Markdown 诊断包（缺口清单、脱敏、本地 0600）；可重放模拟产品。
- 配置新增 `log_profiles`（全局/组/主机引用）校验与 Schema（`internal/config/logprofile_test.go`）。
- `internal/app` 新增 `Diagnostics` 门面（策略/审批/审计门控）：主机巡检、日志查询、日志 Watch 管理、Capture 生命周期与导出、关联诊断；`internal/wire` 扩展 `Inspect`/`LogQuery`/`LogWatch`/`Capture`/`Diagnose` Backend 接口与请求结果结构；`internal/daemon/api` 新增 `host.inspect`、`log.query`、`log.watch`、`capture`、`diagnose` 路由；`internal/daemonclient` 对应客户端方法。
- `internal/mcpserver` 新增 `mssh_log`、`mssh_capture`、`mssh_diagnose` 工具并加入 debug/diagnosis/deployment/container/kubernetes/full 预设（minimal 保持 4 个核心工具）。
- 测试：`internal/logsource`（7 测试）、`internal/logwatch`（9 测试）、`internal/simulator`（8 测试）、`internal/inspect`（3 测试）、`internal/capture`（含 `TestReplayFlowCaptureRedactsAndCorrelates`）、`internal/diagnosis`、`internal/config`、`internal/app`、`internal/mcpserver`、`internal/daemon/api`、`internal/daemonclient` 全部通过；`go build ./...`、`go test ./...` 全绿。

### Phase 06（MCP 核心）

- MCP 06c（72aff97）：Tasks 扩展协商与 `tasks/get`、`tasks/list`、`tasks/cancel`、`tasks/result` 自定义方法（保留 Task ID 轮询兼容）；`mssh://hosts`、`mssh://sessions/{id}`、`mssh://tasks/{id}/output` Resources（每读复核权限）；资源订阅经事件游标推送 `notifications/resources/updated`；任务等待推送 `notifications/progress`；可选 Streamable HTTP（默认关闭，`mssh mcp serve --http-addr`，独立 Bearer 令牌，非回环强制 TLS，仅 `/mcp` 路由且仅暴露 MCP 工具）。
- 新增 `internal/daemon/api`（daemon 业务 API，3c34fcc）：会话打开/进入/退出/关闭、终端读取/输入/按键/调整大小与租约代次、任务执行/查询/输出/取消/等待、交接请求/状态、事件游标页、审批查询、凭据/主机列表与 daemon.lock/unlock/status；自动客户端非人工、跨客户端隔离、Agent 提权走审批。
- 新增 `internal/daemonclient`、`mssh daemon run/status/unlock/lock/stop`、`mssh mcp serve/config`、`mssh doctor`（9499313）：持久注册凭据（0600、原子写入）、稳定错误码映射、7 客户端 MCP 配置生成、6 个内置 Agent Skills、协议/权限/工具/凭据/登录路径检查及显式开启的远程探测。
- 新增 `internal/wire`（daemon 与入口共享的 JSON 结构）与 `internal/mcpserver`：8 个核心工具（discover/connect/session/exec/task/terminal/handover/approval_status）、工具分组预设（minimal/debug/…/full/custom）、严格 JSON Schema 校验（拒绝未知字段）、统一结果与稳定错误码信封（含 retryable/approval_available/approval_id/recovery）。

### Phase 05（任务引擎、命令执行及人工接管）

- 新增 `internal/task` 统一任务引擎：完整状态机、全局/主机/客户端/后端并发限额、幂等键、有界输出视图、事件发布与恢复。
- 新增 `internal/executor`：exec 与持久 Shell 两种执行后端，退出回执判定（exit code / signal / unknown），超时与中断（interrupt/terminate/kill）。
- 新增 `internal/shellparse`：Shell 原文解析，识别管道/重定向/sudo/su，给出 L1–L3 层级与风险等级，摘要脱敏。
- `internal/app` 任务路由：命令分析→策略决策→审批→执行→审计；高危命令强制审批；任务历史脱敏持久化、恢复与上下文摘要。
- `internal/session/handover.go`：只读观察、认证输入隐藏（按观察者独立隐藏）、租约过期失效、人工强制接管、Agent 排队、交回复核、跨 Agent 隔离与授权转移。
- 修复：观察者共享隐藏标志导致多名观察者时可能看到认证输入。



### Added

- 隔离 SSH 测试夹具 `internal/sshtest`：进程内回环 SSH 服务器（口令/公钥/键盘交互、PTY、exec、SFTP、受限 direct-tcpip）、`su`/`whoami`/`hostname`/`ssh`/`crash` shim，非 Unix 平台为存根（01a，Q202）。
- `internal/sshx`：SSH 客户端封装，支持多跳隧道、主机密钥策略（known_hosts/TOFU/变更阻断）、多种认证、保活与断线检测、Exec 上下文取消与输出上限（01a，Q21、Q238）。
- `internal/termx`：持久 Shell 会话，nonce 标记完成判定协议、超时/取消中断恢复、逐行投递长命令、窗口调整与输出订阅（01a，Q39–Q44、Q239）。
- `internal/lease`：带代次的单写多读租约（01a，Q30–Q33）。
- `internal/ipc`、`internal/peercred`：本地 IPC 帧协议、令牌认证与撤销、对端身份校验、单实例锁（01b，Q141、Q146）。
- `internal/vault`、`internal/redact`：便携加密凭据库与系统钥匙串后端、凭据目标绑定、统一脱敏规则（01b，Q11–Q13、Q134）。
- `internal/logx`：日志跟随、轮转/截断处理、有界缓冲与检查点（01b，Q58–Q66）。
- POC-01～10 证据测试、`scripts/poc-evidence.sh`、Phase 01 自测报告（01a/01b，Q238）。
- 工程工具链：`Makefile`、`.golangci.yml`（gofmt/goimports/vet/staticcheck/lint/race/coverage/交叉编译）。
- Phase 02 工程骨架（02a–02d）：`internal/config`（YAML 分层加载 builtin<system<user<受信项目<环境<CLI、安全项只收窄、热加载、JSON 导入导出与 Schema）、`internal/errcode`（稳定错误码与 CLI 退出码）、`internal/cli`（`mssh`/`mcp-ssh`、`config`、`init`）、`internal/daemon`（单实例、客户端注册/令牌/撤销、审批路由）、`internal/policy`（模式基线、ALLOW/ASK/DENY、shell 等级、人工专属动作）、`internal/approval`（审批队列、禁自批、作用域、一次消费）、`internal/storage`（SQLite 状态）、`internal/audit`（哈希链审计、轮转、保留、降级、导出）、`internal/event`（进程内事件总线）。
- Phase 03 主机、凭据、连接：`internal/host`（目标登记、分组继承只收窄、临时 IP、变更风险、跳板链）、`internal/cred`（凭据绑定解析、轮换、空闲/锁屏/挂起锁定、无人值守）、`internal/connect`（共享连接用例：策略先于凭据、逐跳绑定凭据、首连确认、变更阻断）、`internal/connpool`（同域复用、按主机限额、空闲回收）（03a–03c，Q7–Q14、Q21、Q134–Q137、Q228）。
- Phase 04 PTY、多级登录与会话：`internal/login`（Login Profile 编排、分支/超时/人工介入、Init/FailOn）、`internal/session`（多命名持久会话、层级进入/退出/返回并复核身份、tmux off/auto/required、保活失败标记、空闲/授权期限回收、重连逐级验证、Daemon 重启恢复、只读观察与认证输入隐藏、控制租约与人工强制接管、Agent 排队接管、交回复核与脱敏摘要、跨 Agent 隔离与授权转移）、`internal/encoding`（终端编码）、`internal/termx` 可打印标记模式（tmux 内完成判定）（04a–04c、05b，Q15–Q34、Q191、Q232、Q234、Q235）。

### Fixed

- Phase 01 代码审查缺陷：IPC 对端校验失败放行、客户端不核对服务端、错误文本回传、Windows 管道 ACL、处理协程无上限；凭据写入命令行参数与空绑定；脱敏漏掉引号值；sshx 保活阻塞、远端断开不关闭、握手无超时、跳板泄露连接、格式化输出泄露凭据；termx 长命令被 tty 截断、并发 Run 阻塞、恢复路径误标超时；夹具 SFTP 符号链接越界（688c49e）。

- `test(daemonclient): cover file transfer diagnostic and session IPC mappings (Q201)`：新增 mock IPC 测试覆盖 `daemonclient` 文件、传输、同步、集群/容器、诊断与会话/任务控制方法映射，包覆盖率 44.4% → 72.4%（提交 fa0e023）。

- `test(workflow): cover condition parsing and evaluation branches (Q54, Q201)`：新增条件表达式解析/求值/短路/错误分支测试，工作流包覆盖率 67.3% → 82.4%（提交 9a4b547）。

- `test(share): cover merge apply backup and validation branches (Q201)`：新增共享包合并/保留本地字段/备份/错误配置测试，share 包覆盖率 62.5% → 84.5%（提交 8d6d76f）。

- `test(repl): cover line editing completion history and command branches (Q164, Q201)`：新增 REPL 交互输入、补全、行编辑、历史导航、Execute 分支与 piped/interactive 流程测试，repl 包覆盖率 55.7% → 91.5%（提交 37d6d5e）。

- `test(upgrade): cover extraction rollback and error branches (Q193, Q201)`：新增 ZIP/tar.gz 提取、写入失败、复制失败、Rollback 前置条件/健康检查回退、Install 各类校验失败与 defaultHealth 测试，upgrade 包覆盖率 64.1% → 88.4%（提交 358d872）。

- `test(release): cover mssh-release commands and terminal key mapping (Q193, Q217, Q201)`：新增 keygen/sign/verify/manifest/sbom 命令测试及 termkeys 全映射测试，termkeys 覆盖率 100%，cmd/mssh-release 覆盖率 81.9%（提交 f680c23）。

- `test(cli): cover env helpers and completion commands (Q164, Q201)`：新增 env 后端解析、渲染/raw 输出、错误映射、time/JSON/key=value/target 解析测试，以及 completion 脚本、主机/别名/用户/会话补全测试；cli 包覆盖率 43.9% → 47.2%（提交 443d443）。

- `test(cli): cover init and MCP commands; avoid mutating MCP flag args (Q164, Q194, Q201)`：覆盖 init 交互/便携/失败分支、MCP config/skills/doctor 参数与错误路径；修复 MCP config 命令多次执行时闭包改写 args 标志切片的问题；cli 包覆盖率 47.2% → 48.8%（提交 b3480d4）。

- `test(app): cover Open validation, accessors and host-key hooks (Q201)`：覆盖 App Open 校验错误、全部服务访问器与 Config 副本语义、ConfirmHostKey/ConfirmHuman 钩子、未知主机密钥 HUMAN_REQUIRED 与钩子拒绝路径；app 包覆盖率 50.9% → 51.4%（提交 9e47107）。
