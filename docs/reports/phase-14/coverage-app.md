# Phase 14 Q201 覆盖率补强：internal/app

## 范围与基线

- 分支：`feature/cov-app`，基线为 `main`（包含 `266d8d5`）。
- 范围：仅在 `internal/app` 新增隔离测试与修复测试暴露的缺陷；未修改既有测试文件，未修改共享进度表。
- 基线：`internal/app` 语句覆盖率 **67.2%**（独立验收报告口径）。
- 最终：`internal/app` 语句覆盖率 **78.0%**（4720/6052 条语句，`go test` 输出 78.0%，profile 精确值 77.99%）。
- 净提升：约 **+10.8 个百分点**，新增覆盖约 654 条语句。
- 距离 85% 目标仍差约 **425 条语句**（需覆盖到 5145/6052）。

## 新增测试文件

所有新增文件均为 `internal/app/coverage_app_*_test.go`，使用 `internal/sshtest` 夹具、`t.TempDir`、假二进制与独立临时目录，不使用真实主机、私钥或公司资料。

- `coverage_app_cluster_actions_test.go`：未知主机下集群各动作的拒绝路径及未知动作。
- `coverage_app_cluster_helm_install_test.go`：`helm.install` 必须调用 Helm Install 而非 Upgrade（缺陷回归测试）。
- `coverage_app_cluster_internal_test.go`：集群内部转换与错误分类辅助函数。
- `coverage_app_cluster_remote_test.go`：通过 SSH 夹具执行集群 facade 的探测、上下文、读取与失败路径。
- `coverage_app_credentials_internal_test.go`：凭据引用扫描、变更校验与适配器内部路径。
- `coverage_app_credentials_test.go`：凭据变更校验、适配器与引用扫描的公开路径。
- `coverage_app_direct_internal_test.go`：直连传输私钥解析、协议校验与受限目标。
- `coverage_app_direct_paths_test.go`：直连传输空路径、未知主机、源缺失/非普通文件、目标冲突，以及保留时间与限速选项。
- `coverage_app_files_internal_test.go`：文件底层辅助函数、路径与大小边界、历史/编辑辅助。
- `coverage_app_files_ops_test.go`：目录列举、Mkdir 冲突、Move 冲突与缺失路径、跨文件系统拒绝及覆盖移动。
- `coverage_app_files_test.go`：文件 facade 默认模式与读写错误分支。
- `coverage_app_hostchange_internal_test.go`：原子写入、读取托管文件辅助函数的成功与失败清理。
- `coverage_app_internal_helpers_test.go`：内部辅助（计划绑定哈希、会话层计划文件系统等）。
- `coverage_app_plan_internal_test.go`：未初始化计划管理器的稳定不可用错误。
- `coverage_app_plan_validation_test.go`：计划创建的空客户端、缺失同步请求、未知计划类型。
- `coverage_app_rsync_validation_test.go`：rsync 校验错误与本机 rsync 二进制缺失分类。
- `coverage_app_transfer_edge_test.go`：传输边界路径与有界缓冲。
- `coverage_app_transfer_internal_test.go`：传输任务管理器不可用分支。
- `coverage_app_transfer_jobs_test.go`：未知传输任务 ID 的 NotFound 错误。

## 发现并修复的缺陷

1. **helm.install 误调用 Upgrade**（缺陷复现 `3a96df8`，修复 `24f2d3c`）
   - 现象：`helm.install` 路径统一调用了 `HelmClient.Upgrade`，未使用 `HelmClient.Install`，导致首次安装语义错误。
   - 修复：按动作区分，`helm.install` 调用 `Install`，其余保留 `Upgrade`；补充回归测试。
2. **默认 Mkdir 模式不可遍历**（缺陷复现 `dbfa8b0`，修复 `836ab3c`）
   - 现象：未显式指定模式时返回 `0644`，新目录缺少执行/遍历位，所有者无法正常进入或继续 `MkdirAll`。
   - 修复：默认模式改为 `0755`，并同步调整失败测试的期望。
3. **诊断事件 map 未脱敏**（缺陷复现 `9d9c571`，修复 `871914d`）
   - 现象：`diagnosis` 事件的 `[]map[string]any` 未被 `redactAnyMap` 递归处理，敏感值可能进入集群诊断输出。
   - 修复：为 `[]map[string]any` 增加递归脱敏分支，保持既有输出结构不变。

上述修复均先写失败测试、再最小修复，并单独提交；产品代码仅涉及 `internal/app/cluster.go` 与 `internal/app/files.go` 的上述最小改动。

## 验证命令与结果

```text
go test -count=1 -coverprofile=/tmp/app.cov ./internal/app
ok   mssh/internal/app   125.594s   coverage: 78.0% of statements

go tool cover -func=/tmp/app.cov | tail -1
total:                          (statements)            78.0%
```

- `gofmt -l internal/app/coverage_app_*_test.go`：无输出。
- `go vet ./internal/app`：通过。
- `staticcheck ./internal/app`：通过。
- `golangci-lint run ./internal/app`：仅剩 1 项**基线既有**的 `unparam` 告警：
  - `internal/app/hostchange.go:714:48: writeFileAtomic - perm always receives 0o600 (384) (unparam)`。
  - 该函数签名在基线 `main` 已存在且所有调用一直传 `0o600`，非本分支引入；本任务未改动该生产代码。除此之外无告警。
- 最终测试全绿（退出码 0），无跳过或伪造结果。

## 剩余缺口

- 目标 85%，当前 78.0%，仍差约 7.0 个百分点 / 425 条语句。
- 剩余缺口最大的文件（最终 profile，按未覆盖语句数）：
  - `containers.go` 166（60.3%）
  - `forward.go` 155（46.4%）
  - `diagnostics.go` 111（77.2%）
  - `workflows.go` 96（43.2%）
  - `cluster.go` 95（86.2%）
  - `hostchange.go` 63（83.1%）
  - `services.go` 58（55.7%）
  - `transfer_direct.go` 55（78.3%）
  - `container_shell_runner.go` 55（42.1%）
  - `files.go` 49（89.1%）
  - `history.go` 43（80.6%）
  - `tasks.go` 36（65.7%）
  - `transfer.go` 31（90.7%）
  - `plan.go` 30（83.3%）
  - `commands.go` 30（76.7%）
- 说明：`containers/forward/services/workflows/diagnostics/batch/shell/commands/log_query/tasks` 等模块由并行子 Agent 覆盖，本分支只负责上述 app 侧范围；`cluster.go`、`hostchange.go`、`transfer_direct.go` 的剩余部分多为需要真实通道/权限故障注入的防御分支或不可达校验，继续提升需要更大范围的集成夹具或生产重构。
- 本任务未修改 `progress`、`remaining`、`traceability`、`current-status`、`handover` 等共享表，交集由主控合并处理。

## 合并后补充收尾（Q201 最终达标）

合并 `cov-app2` 后 `internal/app` 实测为 5138/6055 = 84.855%，距 85.0% 仅差 9 条语句。本分支快进到合并后的 `main`（`d3d251d`）后，仅新增一个隔离测试文件 [coverage_app_final_branches_test.go](../../../internal/app/coverage_app_final_branches_test.go)，未改动其他 Agent 的既有测试或生产代码：

- `TestAnalyzeSpecPrivilegeWrappersAndTruncate`：`sudo -u root`、`su root`、`su -`、`su <user>` 的权限识别，直接构造非 root/非 login `su` 触发 `escalation` 的 `su` 分支，以及 `truncateRunes` 超长截断。
- `TestApprovalAndClientAdaptersFailOnClosedStore`：关闭临时 `storage.Store` 后 `approvalStore.Pending/List/MarkUsed` 与 `ClientStore.List` 的错误返回，以及撤销不存在的审批时的存储查询错误。
- `TestUnavailableAppAndPrivilegeChecks`：未装配服务时 `NewSession` 与 `QueryAudit` 的 `UNAVAILABLE` 分支、`privilegeApprover` 对 `sudo/root/su` 在无策略引擎时的拒绝分支，以及 `authorizeProfile` 跳过非特权步骤与 `sudo root` 分支。

最终验证：

```text
go test -count=1 -coverprofile=/tmp/app_final.cov ./internal/app
ok   mssh/internal/app   138.946s   coverage: 85.2% of statements

go tool cover -func=/tmp/app_final.cov | tail -1
total:                          (statements)            85.2%
```

profile 精确值为 **5161/6055 = 85.235%**，较合并后的 5138 条新增覆盖 23 条语句，达到 Q201 的 85% 目标。`gofmt -l` 无输出，`go vet ./internal/app` 通过。
