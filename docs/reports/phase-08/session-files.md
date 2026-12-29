# Phase 08 会话文件专项报告（Agent 1：会话文件与身份）

- 工作区：`/Users/nasyuu/Code/mcp_ssh-wt/session-files`
- 分支：`feature/session-files`
- 范围：08.3e 切层后有界编辑、08.3f 切层后流式传输、08.3 与 08 收尾验证
- 约束：仅合成数据与 `internal/sshtest` 隔离夹具；禁止真实主机、真实凭据与未脱敏回放

## 08.3e 切层后有界编辑（Q90、Q96）

### 行为

- 仅当会话活动层为 `su`/`sudo` 且 `top.User == 请求 user`、`top.IdentityKnown` 为真时，才允许对切换后的层执行 `edit` / `structured_edit`。首层（未切用户的登录层）编辑行为不变。
- 编辑前由 `LayerFileMeta` / `ReadLayerFile` 通过**当前活动层**的前台有界探测读取元数据与原内容；不打开 SFTP，也不回退到 SSH 登录用户。
- 规划阶段复用 `files.EditFile` / `files.StructuredEdit`（内存规划文件系统）：语法校验、结构化变更、Diff、`ExpectedSHA256` 与并发冲突检查与首层一致；备份只在实际授权通过后由 `History.Save` 保存原内容。
- 替换通过单个有界前台探测脚本完成：
  1. 复核 `whoami`、`hostname`、绝对规范路径（`pwd -P`）、目录与文件属主（数值 uid，`stat -c`/`stat -f` 兼容 GNU 与 BSD）；
  2. 备份原内容以 base64 仅出现在本次前台命令中（`RunFileProbe` 输出不进入流历史、回放、订阅者）；脚本以 8 位随机临时同目录文件写入、校验 SHA-256、设置模式；
  3. 紧邻替换前再次复核身份、属主、路径类型与**原始内容 SHA-256**（并发修改则返回 `FILE_CONFLICT`），随后原子 `mv`（替换）或 `ln`（创建，目标已存在则冲突），最终再校验结果 SHA-256；
  4. `trap` 在任意失败路径清理临时文件。
- 审批主题绑定：`session`、`host`、`user`、`layer`、`operation`、`path`、`before_sha256`、`after_sha256`，`PlanHash` 为上述字段（含模式与创建标志）的 SHA-256；审批后文件被并发修改时，消费审批返回 `PERMISSION_DENIED: plan changed since approval`，不覆盖文件。
- 审计、命令历史、审批主题与 Diff 不包含新文件内容；Diff 与结构化变更沿用脱敏器。
- 单文件上限 256 KiB（同时受配置 `MaxWriteBytes` 约束），由前台 shell 输出上限（8 MiB）兜底。
- 失败返回映射：冲突 → `FILE_CONFLICT`；身份/属主/路径/租约/未授权 → `PERMISSION_DENIED`；临时文件或写入校验失败 → `UNAVAILABLE` / `NOT_FOUND`；超限 → `INVALID_ARGUMENT`。

### 接口兼容性

- Daemon：`file.edit`、`file.structured_edit` 请求结构不变，`FileTarget.user` 与 `session` 同时出现时走切换层流程；`FileStructuredEditRequest.path` 修正为文档内点分键路径（此前被误写入文件路径），文件路径取自 `target.path`。
- CLI：`mssh file edit` / `mssh file structured-edit` 支持 `--session` + `--user`；`list`/`stat`/`search` 仍拒绝 `--user`。
- MCP：`mssh_file` 的 `edit`/`structured_edit` 接受 `session` + `user`；新增可选参数 `key_path` 指定文档键路径，省略时保持原行为（使用 `path`）。
- `app.FileStructuredEditRequest` 新增可选字段 `KeyPath`，空值保持旧行为，现有调用方无需修改。
- 新增 `internal/session/layer_edit.go`（`LayerFileMeta`、`WriteLayerFile`、`MaxLayerEditBytes`）与 `internal/app/files_layer_edit.go`（规划文件系统、`editLayer`、`structuredEditLayer`）。

### 失败复现（实现前）

```sh
go test ./internal/app -run 'TestSwitchedSession(Edit|StructuredEdit)' -count=1
# 失败：INVALID_ARGUMENT: a session target requires a remote host and cannot override user or port
```

### 新增测试与覆盖

- `internal/app/files_session_edit_test.go`
  - `TestSwitchedSessionEdit`：成功替换（SHA-256、模式保持、Diff、备份）、拒绝审批不改文件且无临时文件、命令历史/审计无内容与 base64 泄漏、错误层用户拒绝、符号链接路径拒绝、`ExpectedSHA256` 冲突、审批后并发修改冲突且保留并发内容、创建新文件、撤销租约后拒绝且不改文件。
  - `TestSwitchedSessionStructuredEdit`：JSON 键值修改、备份、过期摘要冲突不改文件。
  - `TestSwitchedSessionEditApprovalBoundToDigest`：审批队列主题包含原摘要且不含内容；审批后篡改文件 → `plan changed`；重新申请审批后成功。
- `internal/cli/files_session_edit_test.go`：`edit`/`structured-edit` 接受 `--session --user`，校验 `target.path` 与键路径；`list/stat/search` 仍拒绝 `--user`。
- `internal/mcpserver/files_session_edit_test.go`：`edit`/`structured_edit` 的会话与用户透传、`key_path`、拒绝端口/容器/本地/不支持的删除。

### 命令与结果

```sh
go test ./internal/app -run 'TestSwitchedSession(Edit|StructuredEdit|EditApprovalBoundToDigest)' -count=1   # ok
go test ./internal/files ./internal/session ./internal/cli ./internal/mcpserver ./internal/daemon/... -count=1  # ok
```

## 08.3f 切层后流式传输（Q90、Q96）

### 行为

- 仅当请求目标同时给出 `session` 与 `user`，且该会话当前活动层为 `su`/`sudo`、`IdentityKnown` 为真、`top.User == user` 时，才为传输打开切换层文件系统；否则拒绝，不回退到 SSH 登录用户或 SFTP 登录层。
- 每次打开切换层端点都重新授权（动作 `file.transfer`、`Identity=user`、按层类型给出 `Privilege`，主题绑定 `session/host/user/layer/operation/path`），并固定会话控制租约（`PinLoginLease`，绑定租约 epoch 与 `loginRevision`）。源端与目标端各自校验。
- 新增 `internal/session/layer_fs.go`：实现 `files.FS` 的 `LayerFS`，每次探测前执行 `pin()` 并校验 `whoami`/`hostname`，采用每块一个前台有界探测（`RunFileProbe`，输出不进入终端流、历史、回放和审计）：
  - `Stat`/`OpenRead`：分块 base64 读取（16 KiB 原始字节/块），脚本复核规范绝对路径、普通文件（拒绝符号链接）、属主/目录属主、`wc -c` 字节数与摘要；`Stat` 返回 kind/size/mode/uid/gid。
  - `Write`：分块 base64 写入（16 KiB/块），首块创建同目录私有临时名（0000 起步，成功后设置目标模式）并校验字节数与 SHA-256，后续块以 `Append` 续写并校验累积字节数；`WriteOptions.Append` 要求目标存在并按目标属主校验。
  - `Rename`：替换前复核源/目标身份、属主、规范路径、源摘要与租约，原子 `mv` 后再次校验最终摘要；目标已存在返回 `FILE_CONFLICT`。
  - `Mkdir`/`Remove`/`RealPath` 同样经当前层身份复核与规范路径检查；`Chtimes` 不修改（返回 nil），`Free` 返回不可知。
  - `PrepareResume(ctx,p,offset)`：校验暂存文件存在、属主与目的目录一致、为普通文件且当前大小等于已校验前缀 `offset`，否则返回冲突，确保恢复只追加在已校验前缀之后。
- 异步传输复用既有 `transfer.Job`：`transferCopyAsync` 在提交前对每个会话端点固定租约并预授权，`open` 回调在开始/恢复前重新复核；作业使用隔离私有暂存名（`IsolateResume`），默认模式 0600（除非 `PreserveMode`），保留源端到发布步骤的租约检查（`sessionSource` → `checkedDestination`），取消/清理动作同样经当前层验证。
- `transfer.Manager` 的作业生命周期：暂停/恢复/取消/进度查询沿用既有接口；恢复时重新打开文件系统并复核前缀摘要；断线、切层退出、重入、撤权后旧作业的租约 pin 失效，恢复或清理都不会借用新身份；失败作业不发布目标文件。
- 单块写探测参数通过 `layerFSArgs` 传入（允许至 256 KiB，仅用于 base64 分块，不接受控制字符），复用 08.3e 的最小字面量参数限制保持不变。
- 传输数据不进入命令历史、终端回放、审计或作业标签；作业仅记录源/目标描述与字节/摘要。

### 接口兼容性

- Daemon：`transfer.copy` 请求结构不变；源/目标 `FileTarget` 可在 `session` 之外携带与已切换层一致的 `user`。同步会话传输仍拒绝 `resume`（`session resume unavailable`），异步作业自动续传。
- CLI：`upload`/`download`/`transfer copy` 的 `--session*` 目标允许同时提供 `--user`；`file list/stat/search` 仍拒绝 `--user`；端口、容器、Pod、本地会话目标仍拒绝。
- MCP：`mssh_transfer` 的 `copy` 对 `session`/`to_session` 目标允许 `user`/`to_user`；其余动作与覆盖参数校验不变。
- `transfer.Options` 与 `files.WriteOptions` 的新增字段来自 main 已合入的 SCP 协议改动，本任务仅适配 `LayerFS.Write` 接受 `Size`/`HasSize`（忽略，按流式写）。
- 主接口合并：已合并 `origin/main`（c726249，含 09/10/14/15/16/18/21/22/23/24），冲突以 main 的 `WriteOptions`、`transfer` 路由与 `FileStructuredEditRequest.KeyPath` 为准。

### 新增测试与覆盖

- `internal/app/files_session_layer_transfer_test.go`
  - `TestSwitchedSessionTransferSync`：切层上传（保留 0640 模式、SHA-256/字节）、切层下载、两个切层会话间中继；命令历史 `Recent()`、终端输出、审计导出均不含合成文件内容或 base64。
  - `TestSwitchedSessionTransferRequiresVerifiedLayer`：错误用户拒绝且不写文件；会话目标与登录层混用/缺少已切换层时拒绝且无回退；中继两端分别校验；符号链接目标拒绝；撤销租约后拒绝。
  - `TestSwitchedSessionTransferAsyncPauseResume`：64 KiB 合成二进制（含 NUL/ESC）切层上传与下载的异步进度、暂停、恢复、私有暂存、最终 SHA-256 与两端状态；`pause` 后进度在受限速率下稳定。
  - `TestSwitchedSessionTransferAsyncCleanup`：取消后目标不发布且私有暂存被清理；恢复前前缀被破坏 → 拒绝/冲突并清理；租约撤销后旧作业恢复失败、不发布、保留私有暂存（与首层会话异步作业语义一致）。
- `internal/cli/files_session_layer_transfer_test.go`：`upload`/`download`/`transfer copy` 透传 `--user` 与 `--session*`、`--async/--resume/--rate-limit/--approval`；拒绝端口/容器/空白会话/本地会话。
- `internal/mcpserver/files_session_layer_transfer_test.go`：`mssh_transfer` `copy` 的 `session`+`user`、`to_session`+`to_user`、本地下载组合；拒绝端口、容器、本地主机、缺主机、空白会话。
- `internal/app/files_session_closeout_test.go`（08.3 收尾，Q90/Q96）
  - `TestSwitchedSessionCloseoutLayerExit`：`su` 后切回登录层，旧切换用户读/传均拒绝且不写文件，未回退到登录层；显式登录层预览仍可用（不借用身份）；重新 `su` 后恢复；审批确认期间退出层导致替换被拒绝、原文件与目录无临时文件泄漏。
  - `TestSwitchedSessionCloseoutReconnect`：切层异步上传中断线 → 作业失败不发布；`Reconnect` 报告更深层丢失且不重放（层只剩登录层）；此后切层读/写/传均拒绝不落盘；显式登录层传输仍可用；旧失败作业恢复不借用新身份且不发布；重新 `su` 后新传输端到端校验；重新进入后错误目标用户的中继仍被拒绝且不写目标。
  - `TestSwitchedSessionCloseoutCancel`：限速同步切层传输中途取消 → 返回错误、目标不发布、同目录无残留暂存；取消后层仍可用于新的二进制传输。

### 失败复现与修复记录

- 失败 1：`go test ./internal/app -run 'TestSwitchedSessionTransfer' -count=1`（实现前）→ `INVALID_ARGUMENT: a session target requires a remote host and cannot override user or port`（会话目标携带 user 被统一拒绝）。
- 失败 2：首轮实现后上传报 `FILE_CONFLICT`（exit 48）：macOS BSD `wc -c` 输出前导空格导致脚本字符串比较失败；改用 `wc -c | tr -d ' '` 归一化。
- 失败 3：16 KiB 写分块被 `layerArgs` 的 4096 字节单参数上限拒绝 → 新增 `layerFSArgs` 仅放宽分块 base64 参数。
- 失败 4：64 KiB 上传按 2 KiB 分块需 32 次探测、每次约 0.3–0.6 s，叠加上下限速后接近 30 s 默认租约 TTL 而被撤销 → 写分块调整为 16 KiB（每次探测携带约 22 KiB base64 参数），测试通过且保留租约/身份变化保护。
- 失败 5（08.3 收尾测试初版）：登录层会话目标误用真实绝对路径（会话 SFTP 视图以登录用户 home 为根）→ 改用相对 home 的会话路径 `/closeout-*`；删除夹具中同 uid 无法区分的跨用户断言。最终通过。

### 命令与结果

```sh
go test ./internal/app -run 'TestSwitchedSessionTransfer' -count=1 -v            # PASS（Sync/RequiresVerifiedLayer/AsyncPauseResume/AsyncCleanup）
go test ./internal/app -run 'TestSwitchedSessionCloseout' -count=1 -v           # PASS（LayerExit/Reconnect/Cancel）
go test ./internal/cli -run 'TestSessionLayerTransferCommands' -count=1 -v       # PASS
go test ./internal/mcpserver -run 'TestMCPSessionLayerTransferTargets' -count=1 -v  # PASS
```

## 夹具 job control 噪声 flake 修复（Q90、Q96）

- 症状：整包并行负载下 `TestSessionEditRequiresLoginLease`（`LayerFileMeta` 校验）与 `TestSwitchedSessionTransferAsyncPauseResume` 偶发失败，失败探针输出中夹带 `sh: child setpgid (<pid> to <pid>): Operation not permitted`（首次捕获于本地临时日志 `/tmp/mssh-sessionfiles/load2/run3.log`）。
- 根因：macOS 上 `/bin/sh` 是 bash 3.2；job control 开启时父进程与子进程并发调用 `setpgid`，子进程偶尔收到 EPERM 并在 exec 前把诊断写到终端（最终进程组仍正确）。交互 shell 的 ENV rc 中 `set +m` 会被 bash 3.2 在 startup files 结束后还原（`$-` 不含 `m` 但 job_control 仍开）。诊断领先于探针真实输出，污染 `LayerFileMeta`/`LayerFS` 的严格解析（`PERMISSION_DENIED` 或 `unexpected switched layer ... response`）。
- 尝试与回退：`4970451`/`4a98012` 尝试通过 ENV rc 与 `PROMPT_COMMAND='set +m'` 真正关闭夹具 job control；虽消除了诊断，但破坏了依赖 job control 的 Ctrl-C 中断恢复（`termx`、`executor` 中断测试稳定失败），已在 `7788f2e` 回退夹具语义。
- 初步修复（`e363103`）：`internal/termx/probe_noise.go` 新增 `stripChildSetpgidNoise`，起初只在 `RunFileProbe` 剥离响应开头完整匹配 `^<shell>: child setpgid (<n> to <n>): Operation not permitted$` 的行。整包复跑仍失败：`TestSwitchedSessionTransferAsyncCleanup/revoked`（诊断夹在探针响应中间导致误报 `FILE_CONFLICT: file changed concurrently`）与 `TestCrossHostSessionRelay/switch`（普通 `Run` 的身份输出被诊断污染，`identity is "sh: child setpgid ..."`）。教训：诊断可出现在任意输出行之前，且影响所有 `Run` 而不只文件探针。
- 最终修复（`90028b9`）：`stripChildSetpgidNoise` 改为逐行扫描整个输出，删除任意位置完整匹配诊断正则的行（保留 CRLF、末尾未换行行和其他行），在 `runState` 结果组装时统一应用（`internal/termx/termx.go`，普通 `Run` 与 `RunFileProbe` 共用），不再依赖探针专用剥离；`internal/termx/probe_noise_test.go` 覆盖开头/中间探针噪声、普通 `Run` 输出末尾噪声以及相似但不匹配的行不误删。
- 验证：`go test ./internal/termx ./internal/executor -count=1` 通过（含先前失败的中断/并发/超时用例）；`TestCrossHostSessionRelay`、`TestSwitchedSessionTransferAsyncCleanup` 重跑通过；4 并发 × `-count=2` 的 `TestSwitchedSessionTransferAsyncCleanup`、`TestSwitchedSessionTransferAsyncPauseResume`、`TestCrossHostSessionRelay`、`TestSessionEditRequiresLoginLease`、`TestSwitchedSessionEditApprovalBoundToDigest` 全部通过；`go vet ./internal/termx/...`、`go test -race ./internal/termx -run ... -count=1`、`staticcheck ./internal/termx/...`、`golangci-lint run ./internal/termx/...` 通过；全仓 `go test ./...` 结果见交付记录。
