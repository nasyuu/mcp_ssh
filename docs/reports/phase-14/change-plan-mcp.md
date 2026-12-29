# 14–17 变更计划、审计查询与主机导入报告

范围：剩余计划 14–17（Q97、Q131、Q144、Q145、Q150、Q7–Q9）。所有测试仅使用合成数据与隔离夹具，不连接真实主机、不读取个人配置。

## 已完成行为

### 14 可取消的变更计划（Q97、Q131）
- 新包 `internal/changeplan` 实现可查询、执行、取消的变更计划：冻结操作范围、参数、配置版本与审批绑定；执行和取消并发竞争只有一个终态；过期计划返回 `PLAN_EXPIRED`，重复请求或终态冲突返回 `PLAN_CONFLICT`。
- `internal/app/plan.go` 提供同步差异预览、计划创建/查询/列表/执行/取消；执行前复核策略权限、配置修订与绑定计划内容的审批。

### 15 mssh_plan（Q97、Q150）
- `mssh_plan` 的 `create/get/list/apply/cancel` 共用同一计划；`kind=sync`；验证过期、越权、重复请求与审批复用。
- 补齐 Schema、错误码、Daemon IPC 路由、daemonclient、CLI `mssh plan create|show|list|apply|cancel`、预设（full/deployment）与权限测试。

### 16 mssh_audit（Q144、Q145、Q150）
- 审计查询按客户端权限与时间、主机、任务、会话、审批、计划、关联等条件分页：人类客户端可查授权范围内全部记录，非人类只能查自己产生的记录，筛选他人客户端直接拒绝并记录拒绝事件。
- 结果再次脱敏，不包含序号、哈希链、文件路径或导出格式；不提供导出原始审计库的动作，本地 `mssh audit export/verify` 保持人工本机命令。
- CLI `mssh audit query`、Schema、错误码、IPC、daemonclient、预设与权限测试已补齐。

### 17 主机导入与增删改（Q7–Q9、Q150）
- `internal/app/hostchange.go`：请求分类 `import/add/update/delete`，预览生成差异、配置修订与预览哈希；应用时要求可信人工审批绑定到预览、目标路径与哈希，复核策略 `host.write`/`host.delete`、审批决策与配置修订，再写入托管目录。配置自预览后变化返回 `CONFIG_CONFLICT`；只存在于外部配置层的主机不被覆盖，同样返回冲突。写入使用隔离的原子写入与热加载，失败回滚。
- `internal/wire/hostchange.go`、`internal/daemon/api/hostchange.go`、`internal/wire/wire.go`、`internal/daemonclient/hostchange.go`：新增 `host.preview`、`host.apply` 路由与客户端方法；错误码补充 `CONFIG_CONFLICT` 等；`internal/errcode/errcode.go` 增加相应用例。
- `internal/policy/policy.go`：新增 `host.write` 空基线（任何模式默认拒绝，需显式规则授权）；`host.delete` 沿用既有基线（debug 需要人工审批、operations 默认拒绝）。调用者身份经 Daemon 绑定，不允许通过输入参数提权（Q9）。
- `internal/cli/cmd_hostchange.go`、`internal/cli/cmd_core.go`：`mssh host import|add|update|delete`，首次只显示差异与审批提示；带 `--approval-id --hash --revision` 才应用；严格 YAML 拒绝未知字段与多余文档。
- `internal/mcpserver/inventory.go`、`internal/mcpserver/hostchange.go`：扩展 `mssh_host` 的 `import/add/update/delete` 动作，保留只读 `list/group`；Schema 严格限定动作、参数形状与主机字段，未知字段、错误参数组合在到达后端前被拒；`host`/`hosts` 对象 Schema 与 `config.Host` 对齐，`approval_id` 触发应用。未新增额外工具，工具总数不变。

## 验证与证据

提交（feature/change-plan-mcp）：
- `79144a6` feat(plan): add cancellable change plans and sync plan service (14 Q97 Q131)
- `e72d619` feat(plan): expose mssh_plan over IPC, MCP and CLI (15 Q97 Q150)
- `305e9ab` feat(app): add scoped audit query for MCP and CLI (16 Q144 Q145 Q150)
- 本报告随第 17 项提交（feat(host): add managed host import and CRUD with approval ... (17 Q7 Q9 Q150)）。

第 14–16 项相关包测试与 race 已在各自提交前通过。第 17 项：

- 失败复现：首次运行 `go test ./internal/mcpserver/ -run TestHostChangeMCP` 失败——`mssh_host` 参数结构缺少 JSON tag，`approval_id` 被严格解析拒绝；`mssh_host` 不在 debug 预设。修复后通过。`golangci-lint run` 首次报告 `internal/app/hostchange.go:172` 未使用参数与 `internal/policy/policy.go:157` gofmt -s 简化问题；已修复并复跑 0 issues。
- 复测命令与结果：
  - `go test ./internal/app/ ./internal/policy/ ./internal/cli/ ./internal/daemon/api/ ./internal/mcpserver/ ./internal/daemonclient/ ./internal/wire/`：全部 PASS（app 30.3s、policy 0.3s、cli 1.6s、daemon/api 4.4s、mcpserver 4.1s、daemonclient 1.0s）。
  - `go test -race ./internal/app/ ./internal/policy/ ./internal/cli/ ./internal/daemon/api/ ./internal/mcpserver/ ./internal/daemonclient/`：全部 PASS（app 57.2s、policy 1.3s、cli 3.2s、daemon/api 21.9s、mcpserver 7.5s、daemonclient 3.1s）。
  - `go vet` 相关包：通过。
  - `staticcheck` 相关包：通过。
  - `golangci-lint run` 相关包：`0 issues`。
  - 全仓 `go test ./...`：首次运行仅 `internal/event` 的既有并发测试 `TestConcurrent_PublishersAndSubscribers` 偶发失败（报告 `subscriber 0: 1429 delivered + 170 dropped, want 1600` 与 `seq 1600 neither delivered nor reported dropped`，与本次改动无关）；该测试单独重跑 3 次均通过，随后全仓 `go test ./...` 通过（EXIT:0）。全仓 `go vet ./...` 通过（EXIT:0）。
- 文档与接口文档：`docs/protocol/mcp-tools.md` 更新 `mssh_host` 行；`docs/protocol/cli-reference.md` 新增第 17 节命令说明。

## 接口兼容性
- 仅增量修改共享入口：`internal/app/app.go`（构造参数）、`internal/wire/wire.go`（路由/接口）、`internal/daemon/api/api.go`（路由注册）、`internal/mcpserver/inventory.go`（扩展既有工具动作与 Schema）、`internal/cli/cmd_core.go`（注册 host 子命令）、`internal/errcode/errcode.go`（新增错误码）、`internal/policy/policy.go`（新增动作基线）。
- 既有 `mssh_host` 只读 `list/group` 行为与参数保持兼容；未新增 MCP 工具，不改变 23 项目录契约（mssh_host 为既有扩展工具）。
- 新增 `host.write` 无默认授权（需显式规则）；`host.delete` 保持既有按模式基线，不扩大既有默认权限，也不新增 MCP 工具。

## 未完成 / 未验证项与原因
- 全仓 `go test ./...`、`go vet ./...` 结果在最终汇报中补充；未运行全仓 `-race` 与全仓 lint（范围外，时间允许时补）。
- 主机写入仅覆盖本地配置文件中可热加载的托管目录；远端/真实主机写入与跨进程配置锁不在本任务范围。

## 共享表建议行
- `docs/tasks/progress.md`：17 主机导入与增删改 → 待验收；证据 `docs/reports/phase-14/change-plan-mcp.md`；对应测试 `internal/app/hostchange_test.go`、`internal/mcpserver/hostchange_test.go`、`internal/cli/cmd_hostchange_test.go`、`internal/daemon/api/hostchange_test.go`。
- `docs/plans/remaining-v1.md`：17 标记完成（待主控合并）；14–16 已由主控合并。
- `docs/requirements/traceability.md`：Q7–Q9、Q150 → 17；Q97、Q131 → 14/15；Q144、Q145 → 16。
- `docs/project/current-status.md` / `handover.md`：记录主机变更经预览→可信人工审批→版本复核→应用闭环，host.write 默认无基线授权、host.delete 沿用既有基线，MCP `mssh_host` 支持 import/add/update/delete。
