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
