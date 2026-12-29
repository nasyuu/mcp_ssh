# Phase 14 开发交付报告（全量测试、缺陷修复与发布准备）

- 分支：`feat/phase-01-poc`
- 环境：macOS darwin/arm64，Go 1.27.5，隔离回环夹具（`internal/sshtest`、假 CLI Runner、httptest）
- 原则：本报告只记录可复现的本机自测结果；开发者标记为“待验收”，最终结论由独立验收 Agent 复核后填写。
- 生成时间：2026-12-29
- Commit: d4eb21f 基线，后续补强（按时间）2c9ec3f、afb2ece、9eeec29、fb24cef、d8427c7、e6ecf82、b8e5982、d82bc7b、aba3da6、54b0c37、619647f、bc0e715、e20ee4f、243efb0、f766e70、fa0e023、9a4b547、8d6d76f、37d6d5e、358d872、f680c23（本报告、验收与 coverage.txt 在补强后更新）

## 1. 交付摘要

| 工作包 | 状态 | 说明 |
|---|---|---|
| 14a 功能与安全回归 | 待验收（部分） | 七套功能/安全验收套件全部执行通过；覆盖率 Q201 总体未达 85% 目标（72.4%，policy/config/TUI 分模块目标已达成）；真实远端主机、原生 Windows/Linux 运行与真实集群未验证 |
| 14b 故障与性能 | 待验收（部分） | 故障注入与不可误报由单元/集成/验收用例覆盖；性能基准仅 3 项有采样；72h 稳定性 Q212 与大数据 Q215 未执行 |
| 14c 客户端与模型评测 | 待验收（部分） | 客户端兼容矩阵仅本机配置生成与 CLI 测试；≥50 条模型评测 Q217/Q218 未执行 |
| 14d 独立验收 | 未开始 | 等待独立验收 Agent 逐项复核并签收 |

本轮交付物：完整 Go 源码（模块化单体）、可运行 `mssh`/`mcp-ssh`/`mssh-release`/`mssh-acceptance`、六平台构建脚本与校验（`dist/` 由 `scripts/release.sh` 生成）、自动化测试、使用文档与 MCP 示例（`examples/mcp/`）、六套内置 Skills（`mssh mcp skills`）、需求追踪矩阵（`docs/requirements/traceability.md`，Q1–Q249）、覆盖率与性能证据、本报告、独立验收交接说明。

## 2. 统一入口与测试环境

```sh
make build                # go build ./...
make test                 # go test ./...
make test-race            # go test -race ./...
make check                # gofmt + go vet + golangci-lint + test
make acceptance           # 全量验收，输出 Markdown/JSON/JUnit XML
make test-ssh|test-session|test-transfer|test-log|test-container|test-k8s|test-mcp|test-security|test-performance
make coverage-report      # 语句覆盖率 → docs/reports/phase-14/coverage.txt
make release              # 交叉编译六平台+打包校验（scripts/release.sh）
```

- 验收运行器：`cmd/mssh-acceptance`，调用 `go test -json` 按套件过滤并输出 `docs/reports/phase-14/acceptance/acceptance.{md,json,xml}`。JSON/JUnit 均保留 `SKIP` 与 `UNVERIFIED`（环境限制项独立列出，不计入通过）。
- 测试只使用隔离夹具：进程内 SSH 服务器（Unix）、临时目录、SQLite 临时库、假容器/Podman/Docker Runner、假 kubectl/helm/kustomize Runner、本地 loopback 与 httptest。禁止真实主机、真实凭据与真实生产集群。
- 环境限制项：真实 Linux/Windows 主机与多 Shell 矩阵、真实系统钥匙串、真实容器 daemon、真实 Kubernetes/Helm 集群、正式签名私钥、在线升级服务器与六客户端原生互操作。

## 3. 本轮自测执行结果（2026-12-29）

命令：

```sh
gofmt -l . ; go vet ./... ; golangci-lint run   # 全部 0 issues
go test -count=1 ./...                          # 所有包通过
go test -race -count=1 ./internal/cluster ./internal/transfer ./internal/workflow ./cmd/mssh-acceptance
make acceptance                                 # 9 套件全部 PASS
```

验收汇总（来源 `docs/reports/phase-14/acceptance/acceptance.md`）：

| 套件 | 结果 | 通过 | 失败 | 跳过 |
|---|---|---:|---:|---:|
| ssh | PASS | 141 | 0 | 0 |
| session | PASS | 492 | 0 | 0 |
| transfer | PASS | 104 | 0 | 1 |
| log | PASS | 210 | 0 | 1 |
| container | PASS | 148 | 0 | 3 |
| k8s | PASS | 156 | 0 | 3 |
| mcp | PASS | 56 | 0 | 2 |
| security | PASS | 430 | 0 | 3 |
| performance | PASS（基准采集，无断言用例） | 0 | 0 | 0 |
| **合计** | **9/9 PASS** | **1737** | **0** | **13** |

- 用例总数 1750（通过 1737、失败 0、跳过 13）；环境限制未验证项 11 条，详见验收报告。
- 跳过项均为平台/环境前提不满足（如 Windows 管道、非 Darwin 钥匙串、缺少原生 daemon），未标记 PASS。
- 本轮修复并测试：`internal/cluster` 新增 1150 余行测试（Probe/Context/Namespace、Pod 解析、日志/Exec、Apply/Diff/Patch/Scale/Rollout/Delete/Wait、ConfigMap 编辑/冲突/比较、Secret 元数据、Helm、Kustomize、工作负载检查、失败采集、ConfigMap 引用、Pod 诊断）；伴随修复 Get 缺 metadata 时 panic、重复 `-n` 参数、CheckWorkloads 大小写资源类型、ConfigMap immutable 解析、诊断重复执行 `kubectl top`、Get 空 metadata；`internal/cluster` 覆盖率由 0.0% 提升到 67.7%（`go test -cover` 单包口径）。
- 覆盖补强（e6ecf82、b8e5982）：`internal/policy` 增加规则匹配/时间窗/Shell 权限/策略编译与特权拒绝用例，覆盖率 83.6%→100.0%；`internal/config` 增加 loader/env/CLI 覆盖、YAML Duration 与校验分支用例，覆盖率 83.6%→91.0%，并修复 `Loader.ChangedSince` 对 builtin/env/CLI 合成层来源比较不一致导致每次都判定变化的问题；`internal/tui` 增加全部视图渲染、按键流、操作/审批错误与终端检查用例，覆盖率 48.6%→89.5%。本轮改动包 `-race` 与 `golangci-lint` 通过。
- Q104 容器进程与采样补强（提交 1fb4f16）：`internal/container` 新增 `Processes`（docker/nerdctl `top -eo`、podman 描述符，空结果标记 `Missing`）与有界 `StatsSeries`（1–60 样本、间隔、上下文取消、缺失字段汇总）；应用层对进程 Args 脱敏并新增 `container.processes`/`container.samples`，接入 daemon API、MCP 与 CLI；`internal/container`、`internal/app`、`internal/daemon/api`、`internal/mcpserver`、`internal/cli` 测试与 `-race` 通过，daemon API 端到端断言进程脱敏与采样。
- Q105 挂载与网络补强（提交 d8427c7）：`internal/container` 新增 `MountLookup`（按来源/卷名/目标匹配并汇总容器与挂载，缺失字段/参数校验）与 `Networks`（解析运行时网络列表，缺失 ID/Name/Driver/Scope 记入 `Missing`）；应用层 `ContainerMounts`/`Networks` 走 `container.read` 策略并脱敏，wire/daemon API/MCP/CLI 接入 `mounts.lookup`、`networks.list`、`container mounts/networks`；容器/应用/API/MCP 测试通过，`internal/container` 覆盖率 75.1%（后续 Q103 补强后 78.7%）。
- 覆盖率补强（Q201，授权辅助）：新增 `internal/app/authorize_extra_test.go`，覆盖 ApprovalRequiredError/Subject、authorizeTransfer 人类/策略/默认拒绝分支、GrantContext/PlanGrantContext 匹配、classifyApprovalErr 五类审批错误及 approveDecision 放行/未配置路径；`authorize.go` 67.5%→79.8%、app 包 60.6%（提交 2be8bea）。
- 覆盖率补强（Q201，存储适配器）：新增 `internal/app/adapters_test.go`，覆盖审批存储 Enqueue/Get/Pending/List/Decide(approved/denied/cancelled/revoked/expired)/MarkUsed/Expire 与错误分类，以及客户端存储 Create/ByTokenHash/List/Touch/Revoke/转换函数；`adapters.go` 36.2%→92.8%、app 包 60.1%（提交 07d4f40）。
- 覆盖率补强（Q201，紧急门面）：新增 `internal/app/emergency_facade_test.go`，覆盖 EmergencyStop/ResumeTasks/RevokeClient 与 PauseClient/ResumeClient 显式/断连自动状态转换及零值 App；`emergency.go` 0%→93.8%、app 包 59.2%（提交 2b3b28a）。
- 覆盖率补强（Q201）：`internal/errcode` 41.7% func→100.0% statements（Error/Wrap/RetryableHint/ExitCode/Is 全分支，提交 f229c37）；`internal/app/diagnostics.go` 3.4%→63.7% statements、app 包 57.8%（Capture 本地生命周期、watch 控制/检查点/停启、validate/dial 错误与 runner 适配器测试，提交 6e59619）。
- Q103 容器持久 Shell 补强：`internal/container/shell.go`（PTY/管道、Shell/用户/目录/环境、有界屏幕、输入所有权、交接/强制接管、resize/release/close、退出状态与清理）、`internal/app/container_shells.go`/`container_shell_runner.go`（本地 PTY、远端 SSH 会话、策略/脱敏、应用清理）；wire/daemon API/MCP/CLI 全链路接入，新增 shell/PTY/假 runtime/API/MCP/CLI 测试；`internal/container` 覆盖率 78.7%，全量覆盖率 25894/35785=72.4%。真实 Docker/Podman/nerdctl 与远端 SSH 容器 Shell NOT VERIFIED。
- Q38/Q98 补强（提交 2c9ec3f、afb2ece）：exec 支持 cwd/env/用户/Shell/PTY/stdin/编码/超时并同步 wire/API/MCP/CLI；集群探测识别 k3s/rke2/openshift/kubernetes（基于 API server gitVersion 与 OpenShift API 组），隔离测试通过，真实集群未验证。Q41/Q42 完成判定与交互输入已补强并待验收（提交 d82bc7b、aba3da6）：`task.Spec` 的 InputPattern/CompletePattern/Interactive、`Engine.Input`/`CompletedBy`、exec KeepStdin 与持久 shell 输入、`termx.SendSecret`/session 脱敏、daemon API `task.input`、MCP `mssh_task` action=`input` 与 CLI `task input`/`exec` 参数；隔离 SSH/API/MCP/CLI 测试与测试负载稳定性修复通过（`TestPTYResize`、`TestSessionTaskAndHandoverFlow` 超时加宽）。
- Q92 容器/Pod 文件接口补强（提交 9eeec29、fb24cef）：新增共享 `ExecFS`，容器/Pod 文件经 `internal/app.Files` 统一走 `internal/files` 接口，根目录越界、只读根文件系统与只读卷/挂载、缺工具均显式报错；wire/API/MCP/CLI 接入并通过隔离假 runtime/假 kubectl 测试；真实容器与 K8s 集群未验证。
- Q85/Q91 远程文件通道降级（本轮）：`internal/app/files.go` 的 `openNoAuth` 在 SFTP 子系统不可用时改走 SSH exec 流：通过 `conn.Exec` 的 `sshx.WithInput` 执行经 `container.Quote` 转义的 `sh -c` 文件脚本，复用 `files.NewExec`（同一根目录、只读/授权检查和错误分类），并对输出截断与缺失退出码显式报错；新增 `TestFilesRemoteExecStreamFallbackWhenSFTPUnavailable` 覆盖 SFTP 关闭时的读取、覆盖写入与远端落盘；保留 SFTP 首选；容器/Pod 通道复用 `ExecFS`，新增 `TestFilesContainerTransferCopyRelay` 验证本地→容器→本地中继复制与 SHA-256/字节数；SCP/rsync 与多跳逐跳仍待实现。
- Q89 批量传输补强（提交 e20ee4f）：`internal/app/transfer_batch.go` 新增 `Files.TransferBatch`，支持单源多目标（fan-out，每个目标是完整目标文件路径）与多源单目录（fan-in，按源 basename 合并，拒绝重名），拒绝多对多；先校验全部解析目标并逐一按 `file.transfer` 授权后再串行经 daemon 中转复制，支持覆盖/保留模式与时间/限速/续传/重试/异步 `copy_batch` 作业与累计字节进度；wire `TransferBatchRequest/Result`、daemon API `transfer.copy_batch`、daemonclient、MCP `mssh_transfer` action=`copy_batch`（`source_targets`/`destinations` 数组）与 CLI `transfer batch --source --destination` 已接入；新增 `TestTransferBatchFanOutAndFanIn`、`TestTransferBatchValidationAndAsync`、`TestTransferBatchRoutes`、`TestMCPTransferCopyBatch` 并通过全量测试、改动包 race 与 lint（当时改动的包 `golangci-lint` 0 issues）；`make acceptance` 9/9 PASS（1750 用例），全量覆盖率 25894/35785=72.4%。仍缺 SCP/rsync/容器传输通道、直传另行授权与多跳逐跳能力。
- Q133 撤销与紧急停补强（提交 619647f）：`internal/task.EmergencyStop` 冻结新派发、中断运行中任务、取消排队/等待任务，未确认回执的任务标记 `unknown/unconfirmed`，`StopClient` 仅停止指定客户端任务，`Resume` 恢复派发；`lease.RevokeHolder/RevokeAll` 与 `session.RevokeClient/RevokeAllLeases` 立即撤销写租约；`client.revoke` 关闭 IPC 后停止该客户端任务并返回 `affected_tasks`/`unconfirmed_tasks`；新增人工专属 `daemon.emergency_stop`/`daemon.resume`、CLI `daemon emergency-stop/resume`；隔离 SSH 夹具端到端测试通过。Q133 客户端暂停/断连联动（提交 bc0e715）：人工专属 `client.pause`/`client.resume` API 与 CLI 命令，暂停客户端队列任务并拒绝新提交/输入（运行中任务无远程挂起原语故继续）；IPC 最后会话断开自动暂停并在重连时仅清除自动暂停，显式暂停保持；`internal/task`、`internal/daemon/api` 测试通过。
- 工程工具链：`gofmt`、`go vet`、`golangci-lint` 0 issues；全量 `go test ./...` 通过；改动包 `-race` 通过。

## 4. 需求追踪矩阵

- 完整 249 项追踪位于 [traceability.md](../../requirements/traceability.md)（修复了 Q15–Q34、Q191、Q232、Q234、Q235 等行的损坏表格前缀）。
- Q1–Q198 为各阶段实现条目，状态“待验收”，含实现位置/测试/提交；Phase 14 的 Q199–Q224 由本报告与验收证据支撑，状态与备注已更新。开发自测不等于最终验收。

## 5. 覆盖率报告（Q201）

- 证据：`docs/reports/phase-14/coverage.txt`；命令 `./scripts/coverage.sh`（`go test -count=1 -coverprofile -covermode=atomic ./...`，Go 语句覆盖率口径，不含生成代码/测试文件）。
- 实测总计：**25894/35785 语句 = 72.4%**（详见 `coverage.txt` 末行 total），低于 Q201 总体 85% 目标 → **NOT MET**，不伪造 PASS。
- 分模块达成情况：

| 模块 | Q201 目标 | 实测 | 结论 |
|---|---:|---:|---|
| policy / redact | ≥95% | policy 100.0% / redact 97.4% | 均达标 |
| session / task / config | ≥90% | 73.5% / 90.8% / 91.1% | task、config 达标；session 未达 |
| files / transfer / log / SSH / MCP | ≥85% | 62.8% / 69.5% / logsource 70.6%、logwatch 80.2% / sshx 81.0% / mcpserver 72.6% | 均未达 |
| CLI / container / cluster | ≥80% | 44.0% / 78.7% / 67.7% | 均未达 |
| TUI | ≥70% | 89.5% | 达标 |
| 总体 | ≥85% | 72.4% | 未达 |

- 主要缺口：`internal/cli`、`internal/app`、`internal/daemonclient`、`internal/files`、`internal/repl`、`internal/session`、`internal/cluster`（已从 0 提升至 67.7%）；policy、config、TUI 本轮已补齐至目标以上。补齐路径：为 CLI 命令族与 app 门面补充表驱动测试、daemonclient 契约测试、REPL 按键流测试和文件/传输/会话边界测试。未达标的模块不得作为发布签收通过依据。

## 6. 性能、故障与稳定性（Q210–Q215）

- 已采集基准（`make test-performance` / 验收报告 performance 段）：`BenchmarkRedactText`、`BenchmarkLogsourceParseText`、`BenchmarkTaskRingAppend`，原始结果见 `docs/reports/phase-14/acceptance/acceptance.md`。数据仅为单机微基准，不构成 Q213 资源/启动/延迟初始目标校准。
- Q210 隔离故障注入：由 sshx/session/task/workflow/transfer 等包的隔离失败用例覆盖（超时、断线、取消、恢复），未使用真实网络/主机故障注入环境。
- Q211 执行结果不可误报/不重放：任务状态机与重连/回退用例验证 unknown 不伪造成成功；真实远端场景未验证。
- Q212 连续 72h 稳定性：**NOT VERIFIED**（未执行 72h 连续运行，无资源趋势曲线）。
- Q213 资源/启动/延迟目标校准：**NOT VERIFIED**（未完成 ≥100 样本 P95 与 RSS/CPU 基线测量，未修订门槛）。
- Q214 并发基准（50 连接/100 Shell/30 并发命令/10 MCP 客户端/20 监听/5 传输等）：**NOT VERIFIED**（仅 3 项微基准）。
- Q215 大数据（20GB 文件/日志、10,000 文件目录、百万记录、中断恢复）：**NOT VERIFIED**（仅有小规模隔离用例）。

## 7. 客户端与模型评测（Q216–Q218）

- Q216 客户端兼容矩阵：本机生成 7 客户端 MCP 配置并校验 6 套 Skills 安装；未在真实 Codex/内部 Agent 等六客户端原生环境执行完整核心场景 → **NOT VERIFIED**。
- Q217 ≥50 条自然语言用例/模型评测：未执行 → **NOT VERIFIED**。
- Q218 预设/输出模式/上下文消耗/调用次数对比：未执行 → **NOT VERIFIED**。

## 8. MCP 配置示例与 Agent Skills

- 配置生成：`mssh mcp config <client>`（客户端清单见 `internal/mcpconfig`），示例位于 `examples/mcp/`（Claude Desktop、Codex CLI、Cursor、Generic JSON 等；每个示例只引用占位路径/令牌，无真实凭据）。
- 内置 Skills：`internal/skills` 六套；列出/查看/安装：`mssh mcp skills list|show <name>|install <name> [--dir ...]`。安装只写变更文件并保留既有内容。
- 安全约束：MCP 工具经 `app.Authorize` 与策略/审批门控，输出统一脱敏；HTTP 传输默认关闭，显式开启时需 Bearer 令牌，非回环强制 TLS，仅暴露 `/mcp`。

## 9. 已知问题与未验证清单

1. **Q201 覆盖率未达标**（72.4% < 85%），见第 5 节；这是发布签收的阻塞项之一（质量门槛，不降低目标）。
2. **Q212/Q213/Q214/Q215 稳定性与规模性能未验证**，见第 6 节；需专有运行环境/长时执行器。
3. **Q216–Q218 Agent 模型与六客户端原生评测未验证**，见第 7 节。
4. 真实 Linux/Windows 原生运行、多 Shell 矩阵、系统钥匙串、服务注册、正式签名私钥、在线发布服务器：NOT VERIFIED（macOS 本机隔离夹具无法覆盖）。
5. 真实 Docker/Podman/containerd 守护进程、真实 Kubernetes/Helm/Kustomize 集群部署失败与回滚：NOT VERIFIED（假 Runner 测试已验证参数与编排）。
6. 已知功能缺口（来自任务进度表）：Q100 容器本地原生 API 独立授权；SCP/rsync/容器传输通道与多跳逐跳能力；Q89 一对多/多对一已补强（提交 e20ee4f），直传另行授权路径仍未实现；真实远端服务操作。Q103 容器持久 Shell/交接层级已在提交后补强并标记待验收（`internal/container/shell.go`、`internal/app/container_shells.go`/`container_shell_runner.go`；TTY/管道、输入所有权、交接/人工强制接管、resize/release/close、退出状态与清理；wire/daemon API/MCP/CLI 同步；PTY/假 runtime/API/MCP/CLI 测试通过；真实 Docker/Podman/nerdctl 与远端 SSH 容器 Shell NOT VERIFIED）。Q38 exec stdin/PTY/编码、Q41/Q42 交互输入与完成判定、Q98 集群发行版探测、Q92 容器/Pod 文件接口已补强，提交 2c9ec3f、d82bc7b、aba3da6、afb2ece、9eeec29、fb24cef，真实集群/容器未验证。上述未实现或环境受限能力不能宣称已交付。
7. 原型遗留：`sshtest` 在 Windows 为存根；macOS `security` stdin 交互模式需目标版本复核。

7. **验收运行偶发波动（2026-12-29）**：`make acceptance` 一次运行中 `internal/session` 的 `TestKeepaliveLossMarksSessionReconnecting` 与 `internal/daemon/api` 的 `TestContainerRouteEndToEnd` 出现 package test binary failed，单独重跑与完整重跑均通过；未稳定复现，独立验收需关注并复跑；后续将 `TestPTYResize` 的等待超时从 5s 加宽至 15s（提交 aa1cc48）。

## 10. 独立验收说明

独立验收者请以本报告引用的提交/工作树为准，先读 `docs/requirements/acceptance-criteria.md` 与 `docs/tasks/phase-14.md`，再按以下顺序复核：

1. 重跑 `make check`、`go test ./...`、`go test -race ./...`、`make acceptance`，核对通过/失败/跳过及 JUnit XML 中未验证项；
2. 逐项核对 Q199–Q224：对已标“待验收（部分）”的条目确认未验证范围，不把环境限制项计为 PASS；
3. 针对 Q201 覆盖率缺口与第 9 节功能缺口给出接受/阻断结论；
4. 在真实可用环境补跑 Q205/Q212/Q215/Q216–Q218（若环境仍缺失则记录 NOT VERIFIED）；
5. 在 `docs/tasks/progress.md` 更新 14a–14d 独立结论；未签收前开发状态保持“待验收”，不标记最终通过。
