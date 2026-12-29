# 本地容器原生 API 与远端容器标准输入（剩余计划 18–20）

角色：Agent 4 容器管理。工作区 `/Users/nasyuu/Code/mcp_ssh-wt/container-native-api`，分支 `feature/container-native-api`，起点 `2df1fa1`。只使用本任务 Worktree 内的隔离夹具、模拟 Unix 套接字、假运行时与隔离 SSH 环境，不接触真实容器引擎、真实主机或凭据。

## 18 本地容器原生 API 只读适配（Q100、Q140）

### 行为

- 新增配置项 `container.native_socket`（必须为绝对路径），只接受本地引擎 Unix 套接字，不读取 `DOCKER_HOST` 等环境变量，不自动扩大权限。
- 新增独立策略动作 `container_native.read`（配置模式为 `domain.verb`，故采用下划线域名）与 `container_native.write`，默认全部模式拒绝。普通 `container.read`、`image.read` 或 `log.read` 授权不会授予原生 API 权限。
- 新增 `internal/container/native.go`：仅通过配置的 Unix 套接字访问本地 Docker 兼容引擎 API（`/version`、`/info`、容器列表/检查/日志、网络列表、镜像列表/检查/历史）。不复制任何远端集群凭据。
- 新增 `internal/app/containers_native.go`：`NativeProbe`、`NativeContainerList`、`NativeContainerInspect`、`NativeContainerLogs`、`NativeNetworks`、`NativeImages`、`NativeImageInspect`、`NativeImageHistory`。始终先按 `container_native.read` 独立授权，再检查配置套接字；只允许本机（`local`/`localhost`/空），远端主机名直接拒绝且不拨号；失败不回落 CLI。
- 错误映射：未配置套接字/套接字不存在 → `CAPABILITY_UNAVAILABLE`；权限不足 → `PERMISSION_DENIED`；连接被拒绝 → `UNAVAILABLE`；引擎 404 → `NOT_FOUND`；引擎 401/403 → `PERMISSION_DENIED`；取消原样返回；超时 → `COMMAND_TIMEOUT`。
- 结果脱敏：容器标签/命令/环境变量、日志、网络标签、镜像环境变量与构建历史均经过现有脱敏器；`TOKEN=secret`、`topsecret`、`label secret` 等哨兵不外出。
- 入口：`wire.ContainerRequest` 新增向后兼容字段 `transport`（缺省或 `cli` 走原 CLI 路径；`native` 走原生只读适配；未知值 `INVALID_ARGUMENT`）。CLI 各容器/镜像/Compose 子命令新增 `--transport`；MCP 容器工具新增 `transport` 参数；daemon 的 `container.execute` 在既有 switch 前分流。既有 CLI 路径行为不变。

### 变更文件

- 新增：`internal/container/native.go`、`internal/app/containers_native.go`、`internal/daemon/api/containers_native.go`
- 新增测试：`internal/container/native_test.go`、`internal/config/container_native_test.go`、`internal/policy/native_test.go`、`internal/app/containers_native_test.go`、`internal/daemon/api/containers_native_test.go`、`internal/cli/container_native_test.go`、`internal/mcpserver/containers_native_test.go`
- 修改：`internal/config/config.go`（`ContainerSettings.NativeSocket` 与校验）、`internal/container/container.go`（抽出 `buildInspect` 共享映射）、`internal/policy/policy.go`（新动作与基线）、`internal/wire/wire.go`（`Transport` 字段）、`internal/daemon/api/containers.go`（transport 分流）、`internal/cli/cmd_container.go`（`--transport`；镜像/Compose 子树补齐共享标志）、`internal/mcpserver/containers.go`（`transport` 参数与说明）

### 失败复现与复测

- 失败复现：首次运行 `go test ./internal/app/ -run 'TestNativeRead'` 编译失败（`*app.Containers` 无 `NativeProbe` 等方法），随后新增 `NativeProbe` 等方法后通过。原生客户端测试 `TestNativeDialAndConfigurationFailures` 最初因测试临时目录过长导致 macOS Unix 套接字路径超限（`EINVAL` 被归为 `UNAVAILABLE`），改用短临时目录后通过；产品代码未放宽错误分类。
- 复测命令（在 Worktree 内）：
  - `go test ./internal/container/ ./internal/config/ ./internal/policy/ ./internal/app/ ./internal/daemon/api/ ./internal/cli/ ./internal/mcpserver/ ./internal/wire/` —— 全部通过。
  - `go test -race ./internal/container/ ./internal/config/ ./internal/policy/ ./internal/app/ ./internal/daemon/api/ ./internal/cli/ ./internal/mcpserver/ ./internal/wire/` —— 全部通过（首次全量 app race 出现一次未复现失败，重跑两次通过）。
  - `go vet ./internal/container/ ./internal/config/ ./internal/policy/ ./internal/app/ ./internal/daemon/api/ ./internal/cli/ ./internal/mcpserver/ ./internal/wire/` —— 通过。
  - `staticcheck` 同包集合 —— 通过（修复未使用的测试辅助函数）。
  - `golangci-lint run` 同包集合 —— `0 issues`（修复了测试中未使用参数、gofmt 与可疑 `filepath.Join`）。

### 证据路径

- 原生客户端行为：`internal/container/native_test.go`（模拟 Unix 套接字覆盖探测、查询、二进制/多路复用日志、不匹配响应、取消、超时、连接失败、权限不足、不可用、请求方法约束）
- 配置与策略：`internal/config/container_native_test.go`、`internal/policy/native_test.go`
- 应用层独立授权、不可用、权限不足、连接失败、远端拒绝、脱敏与不回落 CLI：`internal/app/containers_native_test.go`
- daemon 路由（`transport`、拒绝、未知值、原生写动作暂不支持）：`internal/daemon/api/containers_native_test.go`
- CLI 与 MCP 参数传递：`internal/cli/container_native_test.go`、`internal/mcpserver/containers_native_test.go`

## 19 本地原生 API 变更操作（Q100、Q140）

### 行为

- 新增 `internal/container/native_write.go`：通过同一配置 Unix 套接字实现引擎 API 变更操作，始终以 `native` 传输、不读取 `DOCKER_HOST`、不回落 CLI。
  - `Create`（`POST /containers/create`，对齐 CLI `create`：忽略 `--rm`/`detach`）、`Run`（create+start，仅支持分离模式；显式 `detach=false` 在任何请求前返回 `CAPABILITY_UNAVAILABLE`）。
  - 生命周期：`Start`、`Stop`（`t` 仅 >0 时携带）、`Kill`（默认 `SIGKILL`）、`Pause`、`Unpause`、`Restart`、`Rename`、`Remove`（`force=1`、`v=1`）。
  - 请求体与 CLI 对齐：`Cmd`/`Entrypoint`/`Env`/`Labels`/`User`/`WorkingDir`/`Hostname`/`Tty`/`OpenStdin`，`HostConfig.NetworkMode`/`RestartPolicy`/`Memory`/`NanoCpus`/`Privileged`/`ReadonlyRootfs`/`AutoRemove`/`Mounts`/`PortBindings`；挂载类型缺省规则（无 source→tmpfs、绝对 source→bind、否则 volume）与 CLI 一致；标签裸 KEY 值为空；端口键 `<port>/<proto>`；`Run` 保留 `AutoRemove`，`Create` 不设置。
  - 校验与 CLI 共用 `validateRunRequest`；非法容器引用/名称/动作/挂载返回 `INVALID_ARGUMENT`；引擎 404→`NOT_FOUND`、401/403→`PERMISSION_DENIED`、4xx→`INVALID_ARGUMENT`、5xx→`UNAVAILABLE`；取消原样返回、超时→`COMMAND_TIMEOUT`；套接字不可用/权限/连接拒绝映射同任务 18。
  - `internal/container/native.go` 抽出 `do(ctx, method, path, query, payload)`，`get` 委托之；非 GET 带 JSON 请求体的请求设置 `Content-Type: application/json`。
- 新增 `internal/app/containers_native_write.go`：`NativeContainerRun`、`NativeContainerCreate`、`NativeContainerAction`。
  - 写操作独立授权 `container_native.write`；普通 `container.write` 授权不授予原生写权限；远端主机（非 `local`/`localhost`/空）在授权和拨号前以 `INVALID_ARGUMENT` 拒绝。
  - `privileged`、敏感挂载（`container.SensitiveMount`）与类密钥环境变量（`container.SensitiveEnv`）仍需独立 `container.privileged` 授权，语义与 CLI 路径一致（run/create 均先检查）；拒绝时不产生任何引擎请求，也不回落 CLI。
  - 每个动作按资源单独授权：run/create 以 `name:image` 为资源、`operation` 分别为 `run`/`create` 并附 `transport=native`；生命周期以容器 id（rename 为 `id->新名`）及 `operation=<op>`；审计记录复用现有 authorize/审批链。
  - ask 模式返回 `ApprovalRequiredError` 且零引擎请求；人工批准后携带同一 `approval_id` 重试执行成功并写入审计。
- 策略基线：为 `container.privileged` 增加空基线（默认全部模式拒绝、仅显式 allow 规则可授予），与策略注释和 MCP 工具说明一致；此前该动作缺少基线条目导致显式规则也无法生效。
- daemon `containerNativeExecute` 增加 `container.run`、`container.create`、`container.start/stop/kill/pause/unpause/restart/rename/remove` 路由，分别调用原生写方法；`req.Run` 缺失时返回 `INVALID_ARGUMENT`。CLI/MCP 写入命令已携带 `transport`，本次仅更新帮助文案为“local engine API（本机）”，默认路径仍为 CLI。
- 退出状态对照：原生写错误与 CLI 路径在同等输入（缺少镜像、不支持的动作）下返回相同的错误码与 `errcode.ExitCode`（新增测试）。

### 变更文件

- 新增：`internal/container/native_write.go`、`internal/app/containers_native_write.go`
- 新增测试：`internal/container/native_write_test.go`、`internal/app/containers_native_write_test.go`
- 修改：`internal/container/native.go`（`do` 请求辅助）、`internal/policy/policy.go`（`ActionContainerPrivileged` 空基线）、`internal/policy/native_test.go`、`internal/app/containers_native_test.go`（假引擎支持写端点并记录方法）、`internal/daemon/api/containers_native.go`、`internal/daemon/api/containers_native_test.go`、`internal/cli/cmd_container.go`（帮助文案）、`internal/cli/container_native_test.go`、`internal/mcpserver/containers.go`（帮助文案）、`internal/mcpserver/containers_native_test.go`

### 失败复现与复测

- 失败复现：新增 `TestNativeWrite*` 后运行 `go test ./internal/app/ -run 'TestNativeWrite'` 编译失败（`*app.Containers` 无 `NativeContainerRun`/`NativeContainerCreate`/`NativeContainerAction`）；补齐 app 方法后，测试先报 `container.privileged` 为 `unknown action`（策略基线缺失，显式规则不生效），补 `ActionContainerPrivileged: {}` 后通过；审计断言由 `allow` 调整为实际的审批记录 `approved`。
- 复测命令（在 Worktree 内）：
  - `go test ./internal/container/ ./internal/app/ ./internal/policy/ ./internal/daemon/api/ ./internal/cli/ ./internal/mcpserver/ -count=1` —— 全部通过。
  - `go test -race ./internal/container/ ./internal/policy/ ./internal/daemon/api/ ./internal/app/ ./internal/cli/ ./internal/mcpserver/ -count=1` —— 全部通过。
  - `go vet ./internal/container/ ./internal/app/ ./internal/policy/ ./internal/daemon/api/ ./internal/cli/ ./internal/mcpserver/` —— 通过。
  - `staticcheck` 同包集合 —— 通过；`golangci-lint run` 同包集合 —— `0 issues`（修复未使用参数与导出方法注释）。

### 证据路径

- 引擎请求构造/生命周期/校验/错误：`internal/container/native_write_test.go`
- 应用层独立授权、敏感挂载/权限扩大拒绝、本地限定、逐动作审批与审计、取消与错误码、CLI 退出状态对照：`internal/app/containers_native_write_test.go`
- 策略默认拒绝与显式授予：`internal/policy/native_test.go`（`TestContainerPrivilegedNeedsExplicitGrant`）
- daemon 原生写路由与拒绝：`internal/daemon/api/containers_native_test.go`（`TestContainerNativeWriteRouting`）
- CLI/MCP 写命令 `transport` 透传：`internal/cli/container_native_test.go`、`internal/mcpserver/containers_native_test.go`

## 20 远端容器命令标准输入（Q102、Q103）

### 行为

- 远端容器命令（`sshRunner.Run`）不再拒绝标准输入：`stdin` 非空时通过 `sshx.WithInput` 写入 SSH 通道标准输入并在最后一个字节后关闭，远端命令因此观察到 EOF；本地 `osRunner` 原有行为保持不变。
- `Containers.ContainerExec` 在上下文到期时返回 `COMMAND_TIMEOUT`（保留 `context.DeadlineExceeded` 原因），在上下文被取消时返回 `UNAVAILABLE`（保留 `context.Canceled` 原因）；其余错误仍由 `classifyContainerError` 分类，远端命令非零退出仍作为执行回执（`ExitCode`/`Stdout`/`Stderr`）返回而不是传输错误。
- 输出仍经 `Redactor().Text` 脱敏；二进制标准输入按原始字节传输，不进行 UTF-8 转换。空输入不添加 `-i`，远端命令立即获得 EOF。
- 持久 Shell 路径未改动，既有 `TestContainerShellFacadeLifecycleAndHandover`、`TestContainerShellFacadeErrorsAndShutdown`、`TestOSRunnerStartShellTTYAndPipes`、`TestContainerOpenShellRealProcess` 回归通过。
- CLI `container exec` 新增输入选项以对齐 `container shell input`：`--text` 字面输入、`--base64` 二进制安全输入、`--stdin` 从客户端标准输入读取；`--base64` 优先于其余选项，`--stdin` 优先于 `--text`；缺省不带任何输入选项时保持原有“不发送标准输入”的行为；非法 base64 在本地返回 `INVALID_ARGUMENT`。
- MCP `container.exec` 的 `exec.input`（JSON base64）已可携带二进制输入，补充回归测试确认其到达后端请求；daemon 与 wire 已透传 `ExecOptions.Input`，未改动。

### 变更文件

- 修改：`internal/app/containers.go`（`sshRunner.Run` 支持 stdin、`ContainerExec` 取消/超时错误码映射）、`internal/cli/cmd_container.go`（`container exec` 的 `--text`/`--base64`/`--stdin` 选项）
- 新增测试：`internal/app/containers_remote_stdin_test.go`、`internal/cli/container_exec_stdin_test.go`、`internal/mcpserver/container_exec_input_test.go`

### 失败复现与复测

- 失败复现（实现前）：`go test ./internal/app/ -run 'TestRemoteContainerExec' -count=1` 失败——`remote exec stdin: UNAVAILABLE: container runtime unavailable: CAPABILITY_UNAVAILABLE: stdin is not supported for remote container commands`，取消/并发用例同样因该拒绝失败；`go test ./internal/cli/ -run 'TestContainerExecCLIInput' -count=1` 失败——`INVALID_ARGUMENT: unknown flag: --text`。
- 实现后首次复测：仅 `TestRemoteContainerExecReceiptAndRedaction` 失败，原因是隔离 SSH 夹具（`internal/sshtest/sshtest.go:667-669`）把子进程 stdout 与 stderr 接到同一 SSH 通道，非零退出的诊断出现在 `Stdout` 而非 `Stderr`；断言相应改为接受任一输出流包含诊断（仍要求 `ExitCode == 7`），未降低对退出回执的要求。其余三个用例通过。
- 复测命令（在 Worktree 内）：
  - `go test ./internal/app/ -run 'TestRemoteContainerExec' -count=1` —— 通过。
  - `go test ./internal/app/ -count=1` —— 通过（含持久 Shell 回归）。
  - `go test ./internal/container/ -count=1` —— 通过。
  - `go test -race ./internal/app/ ./internal/cli/ ./internal/mcpserver/ -count=1` —— 全部通过。
  - `go vet ./internal/app/ ./internal/cli/ ./internal/mcpserver/ ./internal/container/` —— 通过；`staticcheck` 同包集合 —— 通过；`golangci-lint run` 同包集合 —— `0 issues`。

### 证据路径

- 远端标准输入端到端（二进制含 NUL/非法 UTF-8、多包、`-i`、EOF、空输入、非零退出回执、脱敏、取消、超时、并发隔离）：`internal/app/containers_remote_stdin_test.go`
- 隔离夹具说明：`internal/sshtest/sshtest.go` 非 PTY exec 将 stdout/stderr 合并到同一通道，stdin 经 OS 管道转发给子进程。
- CLI 输入选项：`internal/cli/container_exec_stdin_test.go`
- MCP `exec.input` 二进制透传：`internal/mcpserver/container_exec_input_test.go`
- 既有持久 Shell 回归：`internal/app/container_shells_test.go`、`internal/app/container_shell_runner_test.go`
