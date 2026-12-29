# 系统钥匙串写入验证报告（任务 24，Q134、Q143）

## 范围与结论

本任务补齐系统钥匙串后端的凭据新增、轮换、删除，并把“操作者验证”作为写入前置条件。操作者验证由操作系统拥有的交互完成（macOS 管理员授权弹窗、Linux polkit 授权代理、Windows 计划中的凭据提示），不接受“提交一个非空口令”作为身份证明。

- 系统钥匙串的新增、轮换、删除在验证完成前不触碰后端；取消、无法验证、验证失败一律拒绝，不写入、不删除。
- 删除时先验证、再报告活动配置引用冲突；冲突计数在验证之后才返回。
- MCP 客户端不能调用 `credential.add/rotate/delete/credential.backend`，也不接收任何原始凭据参数；这些方法仅人工 CLI 可用。CLI 仍是秘密的唯一入口（交互式终端隐藏输入）。
- 系统钥匙串后端拒绝非空 vault 口令（`INVALID_ARGUMENT`），不把口令当作身份证明，也不静默忽略。
- 所有测试只用隔离凭据库、模拟后端与合成数据；未访问个人真实钥匙串，`MSSH_TEST_KEYCHAIN` 未设置。

## 行为与错误码

| 情况 | 结果 | 稳定错误码 |
| --- | --- | --- |
| 操作者确认成功（新增/轮换/删除） | 执行一次后端写入或删除 | 成功 |
| 操作者取消（macOS -128 / Linux exit 126） | 拒绝，后端 0 调用，原值保留 | `PERMISSION_DENIED` |
| 无法弹出验证（无 osascript/pkexec、无 polkit 代理、Windows 未实现） | 拒绝 | `UNAVAILABLE` |
| 验证失败（其他非零退出） | 拒绝 | `AUTH_FAILED` |
| 系统钥匙串提交非空库主口令 | 拒绝，不询问操作者 | `INVALID_ARGUMENT` |
| 重复新增同绑定或同名同类型 | 拒绝，不覆盖 | `FILE_CONFLICT` |
| 删除仍被活动配置引用的凭据（验证通过后） | 拒绝并给出引用数量 | `FILE_CONFLICT` |
| 轮换/删除不存在的绑定 | 拒绝 | `NOT_FOUND` |
| 引用不匹配已存绑定 | 拒绝 | `PERMISSION_DENIED` |
| 无效引用、缺少删除确认 | 拒绝，不询问操作者 | `INVALID_ARGUMENT` |

实现要点：

- `internal/vault/operator.go`：导出 `OperatorVerifier`、`OperatorRequest`（只含动作和引用元数据，不含秘密或口令）、`OperatorAction` 与错误 `ErrOperatorCancelled/ErrOperatorUnavailable/ErrOperatorFailed/ErrInvalidOperator`。
- `internal/vault/operator_darwin.go`：固定脚本 `/usr/bin/osascript -e 'do shell script "/usr/bin/true" with administrator privileges'`，不插值任何引用字段。
- `internal/vault/operator_linux.go`：`/usr/bin/pkexec --disable-internal-agent /bin/true`，按退出码 126 和 stderr 标记区分取消、无代理与失败。
- `internal/vault/operator_windows.go`：未实现，始终返回 `ErrOperatorUnavailable`（fail-closed）。
- `internal/vault/keychain.go`：`KeychainStore.Add/Rotate/Remove` 在 `changeMu` 内串行执行“验证→存在性检查→写入/删除”；`WithKeychainOperator` 可注入验证器，测试不触发真实弹窗。Windows/Secret Service 列表缺失时新增仍先精确查询账户防重复。
- `internal/app/credentials.go`：`credentialChanges` 适配文件库和系统钥匙串；新增 `App.CredentialBackend()` 与只读路由 `credential.backend`（人工客户端专用）。
- `internal/cli/credential.go`：后端为 `system` 时不提示库主口令；旧 Daemon 缺少 `credential.backend` 时回退文件库流程。非交互终端在任何 Daemon 交互或操作者弹窗前被拒绝（`cred.RequireTerminal`）。
- `docs/usage.md`：更新系统钥匙串写入和 Windows 未实现的说明。

## 实测矩阵

| 平台 | 代码路径 | 模拟/隔离验证 | 真实操作系统提示 | 未验证项 |
| --- | --- | --- | --- | --- |
| macOS | `osascriptOperator`、`securityBackend` | 通过：`go test`/`-race` 覆盖操作者取消(-128)、缺失工具、失败、拒绝插值、API 端到端拒绝/成功；`GOOS=linux/windows` 与 darwin 本机构建通过 | 未做：为避免访问个人真实钥匙串和触发系统弹窗，未运行 `MSSH_TEST_KEYCHAIN=1`，也未执行真实 osascript 授权 | 真实管理员弹窗的人工体验、真实 Keychain 写入后的读取/删除 |
| Linux | `pkexecOperator`、`secretToolBackend` | 通过：交叉编译 `GOOS=linux go build ./...` 与 `pkexec` 假执行器单测（126 取消、No authentication agent 不可用、Not authorized 失败）；API 端到端模拟验证 | 未做：本机为 macOS，未在 Linux 桌面/无头环境执行 pkexec 与 Secret Service | 真实 polkit 弹窗、真实 Secret Service 写入/删除、无桌面会话行为 |
| Windows | `windowsOperator`、`windowsBackend` | 通过：交叉编译 `GOOS=windows go build ./...`，`withKeychainOperator` 注入测试 | 不可用：操作者验证未实现，一律拒绝 | Windows Credential Manager 操作者验证与真实写入留待后续任务 |

说明：`securityBackend`/`secretToolBackend` 与平台工具交互的单元测试使用假 runner，未调用系统工具；真实平台后端仅在本机 darwin 编译通过。

## 测试与命令

- 新增/更新测试：`internal/vault/operator_test.go`、`operator_darwin_test.go`、`operator_linux_test.go`、`keychain_changes_test.go`、`internal/cli/credential_backend_internal_test.go`、`internal/daemon/api/credential_keychain_test.go`。
- 复测命令与结果：
  - `go test ./internal/vault/ ./internal/app/ ./internal/cred/ ./internal/cli/ ./internal/daemon/api/`：通过。
  - `go test -race ./internal/vault/ ./internal/app/ ./internal/cred/ ./internal/cli/ ./internal/daemon/api/`：通过。
  - `go vet`、`staticcheck`、`golangci-lint run` 上述包：0 issues。
  - `go test ./...`：全仓通过（仅列出无测试文件包）。
  - `GOOS=linux GOARCH=amd64 go build ./...`、`GOOS=windows GOARCH=amd64 go build ./...`：通过。

## 兼容性

- `app.Options` 新增可选字段 `Vault vault.Store`（nil 时按配置打开），保持向后兼容；用于测试/嵌入方注入系统钥匙串。
- 新增 `credential.backend` 只读路由；旧 CLI 对新 Daemon 向后兼容（旧 CLI 仍按文件库流程请口令，对新系统钥匙串会得到明确的 `INVALID_ARGUMENT` 提示）。
- 系统钥匙串写操作此前不存在，故不存在被破坏的既有行为；文件库流程不变。
- 未改变进度、计划、状态、交接单和追踪表，由主控合并。
