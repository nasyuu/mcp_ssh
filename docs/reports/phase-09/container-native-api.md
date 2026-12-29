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
