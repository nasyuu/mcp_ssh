# 传输协议与任务专项报告（Agent 2：transfer-protocols）

- 负责范围：剩余计划 09–13；需求 Q85、Q87、Q88、Q89、Q91、Q94、Q96；验收项 AT-85、AT-87、AT-88、AT-89、AT-91、AT-94、AT-96。
- 工作区：`/Users/nasyuu/Code/mcp_ssh-wt/transfer-protocols`；分支：`feature/transfer-protocols`；起点：`2df1fa1`。
- 实现提交：`a602c92`（09）、`1bb0af0`（10）、`0c2ec66`（11）、`06bb18f`（12）、`87220be`（13）。
- 约束：仅用 `internal/sshtest` 等隔离夹具与合成数据，未连接真实主机、未使用真实凭据；未修改共享进度表（progress/remaining/current-status/handover/traceability）。

## 09 逐跳传输能力选择（Q85、Q91，AT-85、AT-91）

**目标**：每一跳都按授权目标核对传输能力与策略，保留 SFTP 优先与 Exec 流兜底；某跳无可用通道或未授权时在写入前停止。

**行为**
- 路由校验（`internal/app/transfer_route.go`）：连接实际路径与已授权主机链逐跳比对主机、端口、用户；不一致返回 `CAPABILITY_UNAVAILABLE`，不继续传输。
- 跳板授权：传输拨号前对 `resolved.Hops` 中每个跳板单独按 `session.open` 授权（subject 标注 `operation=transfer-hop` 与 `hop=i/total`）；跳板拒绝则整体 `PERMISSION_DENIED`。
- 通道选择：最终跳仍 SFTP 优先；SFTP 不可用时以 Exec 流探测（`true`）；两者都不可用返回 `CAPABILITY_UNAVAILABLE: no authorised transfer channel at hop N (host)`，不创建目标。
- 夹具：`internal/sshtest` 增加 `DisableForwarding`；非 PTY exec 的 stderr 经 SSH extended data 返回，避免 ExecFS 的哨兵错误混入 stdout；SFTP 写入在同步模式无 fsync 扩展时仍计算摘要并容忍只读回显不可用，避免合法下载误报冲突。

**测试证据**（`internal/app/transfer_route_test.go`）
- `TestTransferRoutesVerifyEachHopChannel` 子用例：`sftp preferred across jump`、`exec fallback when node no SFTP`、`no channel stops before writing`、`relay without forwarding stops`、`unauthorised jump hop`。
- 复测命令：`go test ./internal/app ./internal/files ./internal/sshtest -count=1`、`go test -race ./internal/app ./internal/files ./internal/sshtest -count=1`、`go vet`、`staticcheck`、`golangci-lint` 均通过（提交时记录）。

**接口兼容性**：内部新增函数与夹具选项；未改变已有传输协议默认行为（仍 SFTP 优先 / Exec 兜底）。

## 10 SCP 双向传输（Q85、Q87，AT-85、AT-87）

**目标**：显式 SCP 通道，支持上传/下载（双向），覆盖文件名引用、取消清理、校验及失败保留原文件。

**行为**
- 新增 `internal/scp` 包：纯 Go 的 SCP 协议帧编解码（C/D/T/0 消息、文件名 C 字符串校验，拒绝绝对路径、`..` 与控制字符，避免路径逃逸）与基于 Exec 会话的 runner；新文件优先，旧端可回退不带 `-O` 的调用。
- `app.TransferCopy` 的 `protocol: "scp"` 走 `transferSCP`：元数据经 ExecFS、数据经同名连接的 SCP 会话；预先校验文件名引用，写入先落到目标目录临时文件，读回/流式 SHA-256 校验后改名；失败或取消在 detached context 中删除临时文件，原目标不被覆盖；校验和不匹配返回 `FILE_CONFLICT`。
- SCP 明确拒绝 `resume`、`async`、`max_bytes`、会话/容器/Pod 目标（`CAPABILITY_UNAVAILABLE`），不静默降级；wire/daemon/MCP/CLI 的 `protocol` 字段已透传 `scp`。
- `internal/files.WriteOptions` 增加 `Size`/`HasSize`，SCP 在发送数据前声明长度；SFTP 写入同步摘要与 fsync 容忍逻辑同一提交。

**测试证据**（`internal/scp/protocol_test.go`、`internal/scp/fs_test.go`、`internal/app/transfer_scp_test.go`）
- 覆盖协议编解码与恶意文件名拒绝、上传/下载往返、取消清理、摘要不符拒绝、失败保留原文件、异步/续传/会话目标的显式拒绝与脱敏错误。
- 提交前复测：`go test ./internal/scp ./internal/app ./internal/files ./internal/transfer ./internal/wire -count=1`、相关包 `-race`、`go vet`、`staticcheck`、`golangci-lint` 通过。

**接口兼容性**：wire `TransferCopyRequest.Protocol` 新增可选值 `scp`（向后兼容）；新增 `internal/scp` 包；CLI/MCP 描述补充 scp。

## 11 rsync 增量传输（Q85、Q87、Q94，AT-85、AT-87、AT-94）

**目标**：显式 rsync 通道用于同主机（或本机）目录增量同步，覆盖包含排除、无变化、工具缺失、错误退出及路径边界。

**行为**
- 新增 `internal/rsync` 包：`Runner` 接口、`LocalRunner`、错误分类 `ErrToolMissing` 与参数边界校验；远程调用在已授权连接的 Exec 流中执行 `rsync`（不经本地 shell）。
- 新增 `app.TransferSync` 的 rsync 路径（`internal/app/transfer_rsync.go`）：`protocol: "rsync"` 仅允许两端为本地或同一端点（主机/用户/端口相同），跨主机仍走中继通道；先校验两端策略及跳板授权、探测 `rsync` 可用性，路径经 `resolveSyncPath` 做根目录与真实链接校验；包含/排除、镜像/删除开关、dry-run 与既有 mirror 语义一致。
- 无变化时输出空计划/零变更；工具缺失返回 `CAPABILITY_UNAVAILABLE`；rsync 非零退出保留错误码与截断后的 stderr；路径越界（相对路径、`..`、根外符号链接）在调用前拒绝。
- wire/daemon/MCP/CLI 的 sync `protocol` 字段接入 `rsync`，默认仍为 `native`。

**测试证据**（`internal/rsync/rsync_test.go`、`internal/app/transfer_rsync_test.go`、`internal/cli/sync_protocol_test.go`、`internal/daemon/api/transfer_test.go`、`internal/mcpserver/transfer_sync_test.go`）
- 覆盖 include/exclude、无变化、工具缺失、非零退出、路径边界、跨主机拒绝、协议透传与默认 native 不变。
- 提交前复测：相关包 `go test`、`-race`、`go vet`、`staticcheck`、`golangci-lint` 通过。

**接口兼容性**：`SyncRequest.Protocol` 新增 `rsync` 可选值；默认行为不变。

## 12 另授权远端直传（Q89、Q91、Q96，AT-89、AT-91、AT-96）

**目标**：默认仍由 Daemon 流式中继；远端直传走独立授权动作，两端分别判定，禁止把用户凭据复制到远端，拒绝或断线后不自动重放。

**行为**
- 新策略动作 `file.direct_transfer`（`internal/policy/policy.go`）：与 `file.transfer` 分离；基线 debug/operations 为 `Ask`，自动化模式拒绝。源端与目的端各自用 `ActionDirectTransfer` 做一次策略判定；源端拒绝直接失败；目的端拒绝即便源端已批准也失败（`internal/app/authorize.go` 新增匹配 `granted` 检查，放行仅覆盖同 action/target/client 的已批准 ASK）。源端 ASK 经人类确认或一次性审批通过后，通过 `GrantContext` 覆盖目的端 ASK；源端仅 Allow 时目的端仍需自己的审批。
- 新传输通道 `protocol: "direct"`（`internal/app/transfer_direct.go`）：仅同步单文件；拒绝 resume、retry、async、max_bytes、本地端点、同主机、会话/容器/Pod 目标、带跳板的目的端（`CAPABILITY_UNAVAILABLE`），未知协议仍 `INVALID_ARGUMENT`。源端可经跳板，目的端必须直连可达；两端连接均使用 `connect.DialFresh`（不复用会话池，专用于转发 agent 通道并在释放时关闭）。
- 凭据不落远端：目的端 `private_key` 从 vault 读取并仅在 Daemon 进程内存解析为签名器（可选 `key_passphrase` 独立读取，解析后清零）；通过 `agent.ForwardToAgent` + `agent.RequestAgentForwarding` 在源端会话上以内存 agent 转发，目的端公钥写入源端临时目录（与固定 host key 的临时 known_hosts 一起，`trap` 清理）；源端 rsync 通过 `ssh -e` 使用转发 agent 认证，且只信任目的端已校验 host key。未向任何远端复制私钥或密码。
- 校验与失败清理：先对源文件记 SHA-256，再在目的端目录写 `.mssh-direct-<random>.partial`；传输后复核源摘要未变、目的暂存文件大小与 SHA-256 匹配；`PreserveMode`/`PreserveTime` 仅作用于暂存文件；非覆盖模式用远端 `ln` 原子发布（并发同目标时恰一个成功，另一个 `FILE_CONFLICT`），覆盖模式用 `rename`；任何失败或取消在 detached context 中删除暂存文件，不替换既有目标；断线/非零退出只报错，不重试不重放。
- 资源：`connect.DialFresh` 不共享连接池，不把 agent 通道处理器泄漏到其他请求；`internal/sshtest` 增加模拟 agent 转发（短路径 unix socket 经系统临时目录符号链接，避免 BSD 路径长度限制，会话结束清理），用于隔离测试。
- wire/daemon/CLI/MCP 的 `protocol` 可选值补充 `direct`（仅 copy；schema/help 描述更新）；无新增 wire 字段。

**失败复现（TDD）**：先写 `internal/app/transfer_direct_test.go`，在未实现时首跑 `TestDirectTransferNeedsOwnApprovalAndUsesForwardedAgent` 失败：`first direct call error = INVALID_ARGUMENT: unknown transfer protocol "direct", want approval required`；随后实现使全部直传用例通过。

**测试证据**（`internal/app/transfer_direct_test.go`）
- `TestDirectTransferNeedsOwnApprovalAndUsesForwardedAgent`：独立审批、批准后转发 agent 成功、SHA/内容/0640 校验、审批重放拒绝、无凭据泄漏（扫描私钥头/密钥体/源密码）、agent socket 与暂存文件清理。
- `TestDirectTransferAuthorisesEachEndpointSeparately`：目的端拒绝在源端审批后仍最终失败且只确认一次；源端拒绝零确认。
- `TestDirectTransferRejectsUnsupportedRequests`：本地源、同主机、会话/容器/Pod、resume、retry、async、max_bytes 均在零确认、零写入前 `CAPABILITY_UNAVAILABLE`。
- `TestDirectTransferKeepsExistingDestinationAndCleansStaging`：非覆盖保留既有文件、覆盖保留模式/时间、无暂存残留。
- `TestDirectTransferFailureCleansStagingWithoutReplay`：rsync 退出 23 仅调用一次、不重放、清理暂存与 agent 目录。
- `TestDirectTransferSourceChangeIsRefused`：源变更在发布前 `FILE_CONFLICT`。
- `TestDirectTransferCancelCleansStagingWithoutReplay`：取消返回 `context.Canceled`、仅调用一次、清理暂存、不写目标。
- `TestDirectTransferConcurrentCopies`：不同目标并发成功；同目标无覆盖并发恰一成功一冲突、内容完整、无残留。
- 复测命令：`go test ./internal/app ./internal/sshtest ./internal/policy ./internal/connect ./internal/mcpserver ./internal/cli ./internal/daemon/api -count=1 -timeout 600s` 全部 `ok`；`go vet`、`staticcheck`、`golangci-lint` 0 issues；相关包 `go test -race` 通过（`app` 62.8s、`sshtest` 2.4s、`policy` 1.3s、`connect` 28.7s、`mcpserver` 7.0s、`cli` 3.5s、`daemon/api` 14.8s，全部 `ok`，进程退出码 0）。

**接口兼容性**：仅新增可选 `protocol: "direct"` 与独立策略动作 `file.direct_transfer`；默认 relay（SFTP/Exec）行为不变；策略动作分离属于安全边界新增，需在共享 traceability 注明，不修改既有 Q 语义。

**已知边界**：直传当前仅支持两个远端主机间的单文件同步复制，不支持本地↔远端直传、目录/多文件、续传、异步任务或带跳板的目的端；rsync 需在源端与目的端可用、ssh 客户端需在源端可用；目的端必须配置可从 vault 绑定的 `private_key`（及必要的 `key_passphrase`）。包含/排除等目录语义仍由 rsync 同主机同步通道承担。

## 13 通用任务查询传输作业（Q88，AT-88）

**目标**：复用已有异步 Job，将传输作业投影到通用任务查询，统一进度、取消、失败与未知状态，防止通过任务入口重复执行。

**行为**
- 通用任务接口新增 transfer 后端投影（`internal/daemon/api/tasks_transfer.go`）：
  - `transfer.Job` 以只读方式映射为 `wire.TaskInfo`，`Backend="transfer"`、`Command=job.Kind`；状态统一为 `pending/running/paused/succeeded/failed/cancelled`，未知或未来状态为 `unknown`，`RemoteState` 保持 `unknown`（不臆测远端状态）。
  - 进度统一到 `wire.TaskProgress`（Kind、Label、Source、Destination、Bytes、Total、Percent、SpeedBPS、ETASeconds、SHA256、Resumable、Pausable），进度百分比限制在 0–100；沿用 Job 的 StartedAt/FinishedAt/Error。
  - `get/list/output/cancel/wait` 等任务查询/控制路径覆盖 transfer job；`cancel` 复用 `App.CancelTransferJob`，已取消作业幂等返回；`wait` 复用 `App.WaitTransferJob`，上下文取消/超时保留错误语义，终态或暂停返回；`output` 对终态返回空且 `Done=true`，未终态 `Done=false`。
  - 所有权与防重放：所有任务入口在返回前检查 `job.OwnedBy(ctx)`（按调用者 context 中的注册客户端），不属于本客户端或不存在一律视为未找到；传输任务只做查询/控制，不提供通过任务接口重新提交/重跑的命令，取消也只对当前注册客户端可见的 job 生效，避免重复执行。
- `internal/transfer/manager.go` 为 Job 增加归属字段供 `OwnedBy` 判定；`internal/app/transfer.go` 增加 `WaitTransferJob`；`internal/mcpserver/server.go` 在任务元数据中补充 transfer 进度字段描述。
- MCP `mssh_task` 与 CLI/TUI 的通用任务查询通过 daemon task 路由获得统一视图，无需各自理解传输 Job 细节。

**测试证据**
- `internal/daemon/api/tasks_transfer_test.go`、`tasks_transfer_internal_test.go`：映射全部状态（含未知→unknown）、进度 0–100 与字段、所有权隔离、get/list/output/cancel/wait、取消幂等、不存在/他人作业视为未找到、wait 上下文错误语义、终态输出 done、MCP 元数据。
- `internal/mcpserver/task_transfer_meta_test.go`：通用任务结果中的 transfer 进度字段与描述。
- 复测命令：相关包 `go test`、`-race`、`go vet`、`staticcheck`、`golangci-lint` 通过（提交 `87220be`）。

**接口兼容性**：`wire.TaskInfo` 新增可选 `Progress` 字段与 `TaskProgress` 类型（向后兼容）；既有任务后端状态语义不变；transfer job 对象字段仅增不改。

## 失败复现与复测汇总

| 阶段 | 失败复现（实现前） | 复测结果 |
|---|---|---|
| 09 | 逐跳无通道/未授权跳板用例在实现前失败于缺少逐跳授权与通道探测 | `go test ./internal/app ./internal/files ./internal/sshtest` 通过；`-race`/vet/staticcheck/lint 通过 |
| 10 | SCP 协议/往返/取消/校验用例实现前编译失败（包缺失）；实现后恶意文件名、校验失败、取消清理等均通过 | 相关包 `go test` 及 `-race`/vet/staticcheck/lint 通过 |
| 11 | rsync 用例实现前编译失败；实现后 include/exclude、无变化、工具缺失、错误退出、路径边界通过 | 相关包 `go test` 及 `-race`/vet/staticcheck/lint 通过 |
| 12 | `TestDirectTransferNeedsOwnApprovalAndUsesForwardedAgent`：`CAPABILITY_UNAVAILABLE: ... unknown transfer protocol "direct"`（见上） | `go test ./internal/app -run TestDirectTransfer -count=1` 通过（3.9s）；相关包全量 `go test` 通过；`-race`/vet/staticcheck/lint 通过 |
| 13 | 通用任务查询对 transfer job 未投影/无所有权检查用例实现前失败 | 相关包 `go test` 通过；`-race`/vet/lint 通过（提交 `87220be`） |

## 共享文件待合并建议（由主控维护，本分支未修改）

- `docs/plans/remaining-v1.md`：09–13 标记完成/待验收；12 保留“默认中继、直传独立授权、不复制凭据、拒绝与断线不重放”的说明，并注明直传仅远程主机间单文件同步。
- `docs/requirements/traceability.md`：
  - Q85：补充 SCP（`internal/scp`、`TestSCP*`）与 rsync（`internal/rsync`、`TestRsync*`）证据；`internal/app/transfer_scp_test.go`、`transfer_rsync_test.go`、`transfer_route_test.go`。
  - Q87：补充 SCP 取消清理、摘要校验、失败保留原文件与直传暂存清理、源变更拒绝证据（`TestDirectTransfer*`）。
  - Q88：补充通用任务查询投影 transfer job 证据（`internal/daemon/api/tasks_transfer_test.go`、`internal/mcpserver/task_transfer_meta_test.go`）。
  - Q89：补充 `file.direct_transfer` 独立授权、`protocol: "direct"`、`connect.DialFresh`、内存 agent 转发、原子发布与并发测试证据；不再写“直传未实现”。
  - Q91：补充逐跳能力/授权验证（`TestTransferRoutesVerifyEachHopChannel`）与直传两端授权证据。
  - Q94：补充 rsync 同主机增量同步、include/exclude、dry-run、工具缺失与路径边界证据。
  - Q96：补充直传不复制凭据（私钥/密码扫描）与双端授权证据。
- `docs/tasks/progress.md` / `docs/project/current-status.md` / `docs/project/handover.md`：记录 Agent 2 完成 09–13（提交见本报告顶部）；下一项建议独立验收者按 Q85/87/88/89/91/94/96 复跑相关包；遗留风险见下。

## 遗留/未验证风险

- 未进行真实 sshd/跨主机环境验证；所有证据来自隔离 `sshtest` 夹具与合成文件。真实环境中 rsync/ssh 版本差异（如远端 shell 对含空格路径的转义）未覆盖。
- 直传暂存文件依赖目的端文件系统支持硬链接完成无覆盖原子发布；不支持硬链接的文件系统需另行设计。
- 直传失败不重试；断线后源端 rsync 进程是否被远端 shell 及时终止取决于远端 sshd/系统行为，已通过 SIGTERM+关闭会话并在夹具验证，未在真实 sshd 实测。
- 远端 Agent 转发依赖目的端 sshd 允许 `AllowAgentForwarding`，且源端需有 `ssh`/`rsync` 命令；这些前提需在运维文档/部署检查中说明。
- 共享进度与追踪表尚未合入（按任务约束由主控统一维护）；最终以独立验收者复跑为准。
