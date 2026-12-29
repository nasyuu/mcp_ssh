# Q201 覆盖率补强报告（feature/cov-app2）

## 1. 范围与基线

- 分支：`feature/cov-app2`（worktree `/Users/nasyuu/Code/mcp_ssh-wt/cov-app2`），从 `git@github.com:nasyuu/mcp_ssh.git` 最新 `main`（`5aac58d`，包含 `12da72b`）切出。
- 负责域：`internal/app` 内 `containers*.go`、`forward.go`、`services.go`、`workflows.go`、`batch.go`、`commands.go`、`diagnostics.go`、`log_query.go`、`tasks.go`、`emergency.go` 等；`cluster.go`、`credentials.go`、`hosts/hostchange.go`、`audit.go`、`plan.go`、`session.go`、`files*.go`、`transfer*.go` 由并行的 cov-app 负责，本分支未修改这些文件及既有测试。
- 基线复测：在临时 worktree 检出基线提交 `5aac58d` 执行
  `go test -count=1 -coverprofile=/tmp/app2_base.cov ./internal/app`，exit 0，内部 `internal/app` 为 **4076/6046 = 67.4%**（任务给出的历史基线为 67.2%，差异来自 `go tool cover` 口径/代码快照）。
- 最终复测：本分支执行
  `go test -count=1 -coverprofile=/tmp/app2.cov ./internal/app`，exit 0，**4563/6049 = 75.4%**，相对基线复测提升 **+8.0pp**、多覆盖 **487 条语句**（语句分母 +3 来自缺陷修复新增分支）。
- 全程只使用 `t.TempDir`、`httptest`/本地回环、`internal/sshtest` 隔离夹具；未连接真实主机、真实私有资料/私钥，未做回放。除新增测试与 1 处真实缺陷最小修复外未改产品代码；未修改共享的 progress/remaining/traceability/current-status/handover 文档。

## 2. 总体结果

| 口径 | 覆盖率 | 覆盖/语句 |
|---|---|---|
| 基线（`5aac58d`，复测） | 67.4% | 4076/6046 |
| 最终（`feature/cov-app2`，含新增测试与缺陷修复） | **75.4%** | 4563/6049 |
| 变化 | **+8.0pp** | +487 条语句 |

与 cov-app 合计达到 85% 的验收目标需由主控合并两条分支后统一验收；本分支自身覆盖率为 75.4%。

本分支负责域的分文件结果（`go tool cover` 语句口径）：

| 文件 | 覆盖率 | 覆盖/语句 |
|---|---|---|
| `internal/app/log_query.go` | 100.0% | 59/59 |
| `internal/app/emergency.go` | 93.8% | 60/64 |
| `internal/app/diagnostics.go` | 90.1% | 438/486 |
| `internal/app/batch.go` | 89.0% | 65/73 |
| `internal/app/services.go` | 88.8% | 119/134 |
| `internal/app/commands.go` | 87.6% | 113/129 |
| `internal/app/workflows.go` | 87.0% | 147/169 |
| `internal/app/container_shells.go` | 87.4% | 104/119 |
| `internal/app/containers.go` | 84.9% | 355/418 |
| `internal/app/tasks.go` | 84.8% | 89/105 |
| `internal/app/containers_native.go` | 84.7% | 72/85 |
| `internal/app/containers_native_write.go` | 84.1% | 58/69 |
| `internal/app/forward.go` | 70.9% | 205/289 |
| `internal/app/container_shell_runner.go` | 42.1% | 40/95 |

## 3. 新增测试文件与清单

所有新增文件均位于 `internal/app`，命名为 `coverage_app2_<topic>_test.go`；测试函数均以 `TestCovApp2` 开头，新增 helper 均以 `covApp2` 前缀（`covApp2CommandsApp`、`covApp2Approve`、`covApp2ContainerApp`、`covApp2ContainerAppWithConfig`、`covApp2DiagnosticsApp`、`covApp2DialEcho`、`covApp2EchoListener`、`covApp2KubectlApp`、`covApp2SendInput`、`covApp2WaitStatus`、`covApp2WorkflowApp`）。未修改任何既有测试文件。

- `internal/app/coverage_app2_containers_test.go`（5 个测试函数）
  - `TestCovApp2ContainersImagesAndCompose`、`TestCovApp2ContainersLifecycleActions`、`TestCovApp2ContainersNoRuntime`、`TestCovApp2ContainersExecContext`、`TestCovApp2ContainersErrorClassification`
  - 覆盖容器镜像/Compose、生命周期动作、无运行时错误、exec 上下文与错误分类。
- `internal/app/coverage_app2_forward_test.go`（5 个测试函数）
  - `TestCovApp2ForwardDisabled`、`TestCovApp2ForwardExecuteValidation`、`TestCovApp2ForwardKubernetesFailures`、`TestCovApp2ForwardLocalTunnelTraffic`、`TestCovApp2ForwardRemoteHostTunnel`
  - 覆盖禁用分支、校验错误、Kubernetes 失败路径、本地回环隧道流量与远端主机隧道（隔离 ssh 夹具）。
- `internal/app/coverage_app2_services_test.go`（5 个测试函数）
  - `TestCovApp2ServicesListAndValidation`、`TestCovApp2ServicesLocalProcess`、`TestCovApp2ServicesRemoteHost`、`TestCovApp2ServicesKubernetes`、`TestCovApp2ServicesContainer`
  - 覆盖服务清单/校验、本地进程 start/stop/restart/status/logs、远端主机、Kubernetes workload status/restart（发现缺陷，见第 4 节）、容器服务。
- `internal/app/coverage_app2_diagnostics_test.go`（3 个测试函数）
  - `TestCovApp2DiagnosticsInspect`、`TestCovApp2DiagnosticsLogQuery`、`TestCovApp2DiagnosticsDiagnose`
  - 通过 ssh 夹具与 `app.log` 覆盖 Inspect/LogQuery/Diagnose 主路径及分页错误处理。
- `internal/app/coverage_app2_workflows_test.go`（2 个测试函数）
  - `TestCovApp2WorkflowActions`、`TestCovApp2WorkflowExecFailure`
  - 覆盖 workflow 定义/参数/步骤、值解析、计划与运行、exec/container/cluster 动作以及 exec 失败路径。
- `internal/app/coverage_app2_commands_test.go`（2 个测试函数）
  - `TestCovApp2CommandValidation`、`TestCovApp2CommandConfirmationPaths`
  - 覆盖命令参数/主机/只读/未知参数校验、确认回调失败、approval 排队/复用/同意执行。
- `internal/app/coverage_app2_batch_test.go`（2 个测试函数）
  - `TestCovApp2BatchRejectsInvalidRequests`、`TestCovApp2BatchPlanRejectsEmptySelector`
  - 覆盖批次无效请求、空选择器与各类边界参数校验。
- `internal/app/coverage_app2_batch_internal_test.go`（2 个测试函数，`package app`）
  - `TestCovApp2BatchOutcomeStatus`、`TestCovApp2BatchIsPolicyError`
  - 覆盖批次状态归一与策略错误判定。
- `internal/app/coverage_app2_tasks_test.go`（2 个测试函数）
  - `TestCovApp2TaskExecutorDirect`、`TestCovApp2TaskInputAndInterrupt`
  - 覆盖 `NewTaskExecutor` 的 exec/shell/transfer 后端、`SendInput`/`SendSecret`/`Interrupt` 未知任务、shell 输入与秘密输入脱敏、exec 任务取消。
- `internal/app/coverage_app2_logquery_internal_test.go`（3 个测试函数，`package app`）
  - `TestCovApp2LogQueryRedaction`、`TestCovApp2SensitiveQueryField`、`TestCovApp2ClassifyQueryError`
  - 覆盖日志查询结果脱敏（文本字段、敏感字段、嵌套 map/list、行字段）、敏感字段判定与查询错误分类。

合计新增 10 个测试文件、32 个顶层测试函数、约 2043 行测试代码。

## 4. 发现并修复的缺陷

1. **Kubernetes 服务 `status` 与 `restart` 未把 workload 的 kind/name 传给 cluster 模块**（`internal/app/services.go`，修复提交 `c65e37b`）
   - 现象：`ServiceExecute` 的 Kubernetes 分支对 `restart`/`rollout.status` 从 `req.WorkloadKind`/`req.WorkloadName` 读取工作负载，但随后只把 replicas 写入 `cluster.Request`，没有设置 `Kind`/`Name`，导致请求被 cluster 层以 `INVALID_ARGUMENT: kind and name are required` 拒绝。复现方式：暂时回退该修复后运行 `TestCovApp2ServicesKubernetes`，输出即上述错误；恢复修复后通过。
   - 修复：在 `executeKubernetesService` 中对 `restart` 与 `rollout.status` 补写 `req.Kind = cr.WorkloadKind`、`req.Name = cr.WorkloadName`，随后调用 `Cluster().Execute`。
   - 验证：`go test -count=1 -run 'TestCovApp2Service' ./internal/app` 通过。

## 5. 验证

- `go test -count=1 -coverprofile=/tmp/app2.cov ./internal/app`：**PASS**（约 135s），`ok mssh/internal/app 134.689s coverage: 75.4% of statements`；`go tool cover -func` 总计 `75.4%`；profile 统计 `4563/6049`。
- `gofmt -l internal/app/coverage_app2_*.go`：无输出（通过）。
- `go vet ./internal/app/...`：通过。
- `staticcheck ./internal/app/...`：通过（exit 0）。
- `golangci-lint run ./internal/app/...`：`0 issues.`（exit 0）。
- 修复回退验证：先确认 `TestCovApp2ServicesKubernetes` 在旧实现下失败，再确认修复后通过；测试提交不包含该缺陷修复，缺陷修复单独提交 `c65e37b`。

## 6. 剩余缺口

本分支负责域中仍未完全覆盖的主要部分：

- `internal/app/container_shell_runner.go` 42.1%（40/95）：交互式容器壳运行的更多 IO/关闭/调整尺寸错误分支。
- `internal/app/forward.go` 70.9%（205/289）：`startPortForward` 仅 40.7%，`clientOf` 50%，转发取消/所有权/确认与更多失败分支仍需补测。
- `internal/app/tasks.go` 84.8%（89/105）：`SendInput` 77.8%、`Interrupt` 71.4%、`SubmitTask` 73.5%、`DialTask` 75.0%、`SessionShell` 66.7%，主要是错误分支与未知任务状态分支。
- `internal/app/containers.go` 84.9%、`containers_native.go` 84.7%、`containers_native_write.go` 84.1%：`NativeContainerAction` 68.2%、`ImageLoad` 68.8%、`ContainerCreate` 70.0%、`ContainerStatsSeries` 64.3%、`NativeContainerLogs` 71.4%，以及 `Probe` 53.3%、`StartShell` 64.5% 等运行时探测/启动错误分支。
- `internal/app/workflows.go` 87.0%：`resolveWorkflowValues` 66.7% 及剩余错误路径。
- `internal/app/commands.go` 87.6%：确认/审批及参数解析剩余错误分支。
- `internal/app/services.go` 88.8%：部分本地/容器/远端服务错误分支。
- `internal/app/diagnostics.go` 90.1%：`Captures`/`ReadArchiveRange`/`ReadRange` 等归档/区间读取分支，以及部分 watch/capture 深层路径。
- `internal/app/log_query.go` 100%、`emergency.go` 93.8%、`batch.go` 89.0% 已较高，仅剩零散错误分支。

本分支的新增测试均按 `coverage_app2_` 命名与 `TestCovApp2` 前缀隔离，便于主控与 cov-app 分支合并后统一复跑全仓 Q201 验收。
