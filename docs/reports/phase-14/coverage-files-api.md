# 覆盖率补测报告：internal/files 与 internal/daemon/api

- 分支：`feature/cov-files`（自 `266d8d5` 切出的独立 worktree `/Users/nasyuu/Code/mcp_ssh-wt/cov-files`）
- 目标：Q201 / AT-201 全仓语句覆盖率 85% 且各模块达标（口径为 `go test -coverprofile` 的语句覆盖率；`docs/requirements/acceptance-criteria.md` 未单列 Q201/AT-201 条目文本，按任务书与 `docs/reports/phase-14/coverage-extra.md` 执行）
- 约束：仅新增 `coverage_files_*_test.go` / `coverage_api_*_test.go` 等隔离测试文件；不修改既有测试文件；不修改 progress / remaining / traceability / current-status / handover 等共享表；不使用真实主机、公司资料或私钥。

## 1. 结果总览

| 包 | 基线 | 最终 | 目标 | 结论 |
| --- | --- | --- | --- | --- |
| `internal/files` | 69.8%（1564/2241） | **90.5%（2029/2243）** | 85% | PASS |
| `internal/daemon/api` | 78.3%（1128/1440，任务书引用约 77.5%） | **91.3%（1315/1440）** | 85% | PASS |
| `internal/cred`（余力） | 65.8% | **87.7%（128/146）** | 85% | PASS |
| `internal/daemonclient`（余力） | 67.5% | **92.2%（425/461）** | 85% | PASS |

`internal/files` 覆盖语句 +465，提升 20.7 个百分点；`internal/daemon/api` +187，提升 13.0 个百分点。两处缺陷修复新增 2 条语句，故 files 总语句数由 2241 变为 2243。

未补包（如实记录剩余缺口，本任务未改动）：`internal/daemon` 71.4%、`internal/connect` 60.9%、`internal/forward` 63.7%。

## 2. 发现并修复的真实缺陷

每个缺陷均先以失败/崩溃测试复现，再做最小修复并单独提交。

| # | 症状 | 根因与最小修复 | 回归测试 | 提交 |
| --- | --- | --- | --- | --- |
| 1 | 对缺失键下带索引路径（如 `servers[0].host`）做 YAML structured edit 时进程无限递归直至栈溢出 | `internal/files/structured.go` 的 `yamlSet` 在 mapping 中找不到键且当前段带索引时，调用 `yamlSet(nil, segs, value)` 仍传入同一段切片，`nil` 被当作空 mapping 后再次走同一分支。修复：该分支以 `&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}` 作为子节点继续写入，使其按序列追加首个元素 | `TestCoverageStructuredYAMLMissingIndexedKey`（`internal/files/coverage_files_structured_yaml_defect_test.go`） | `37c0a3c` |
| 2 | 带命名空间前缀/声明的 XML 经 structured edit 后前缀与声明被丢弃，重渲染 XML 非法 | XML 节点重写未保留原始命名空间前缀与 xmlns 声明。修复：渲染时使用 `xml.RawToken` 保留前缀与声明 | `TestCoverageStructuredXMLNamespaces`（`internal/files/coverage_files_structured_xml_defect_test.go`） | `6935ba5` |
| 3 | 仅含注释的 YAML 文档经 structured edit 后输出为裸注释，不再是合法文档 | 注释文档需按显式文档节点编码。修复：渲染时对注释型文档输出文档起始标记 | `TestCoverageStructuredYAMLCommentOnlyDocument`（`internal/files/coverage_files_structured_yaml_comment_defect_test.go`） | `7cb698b` |

非产品缺陷观察：`internal/sshtest` 的内存 SFTP 服务未实现 `fsync` 扩展，且对未加保护的 `O_APPEND` 写入返回 `SSH_FX_FAILURE`（`invalid use of WriteAt on file opened with O_APPEND`）。相关分支不作为产品缺陷，测试未覆盖该路径，记为夹具限制。

## 3. 新增测试清单

所有测试均为隔离夹具：`t.TempDir`/短临时目录本地文件系统、`internal/sshtest` 回环 SFTP 内存服务、回环 IPC 与 fake/mock handler，无真实主机或密钥。

### internal/files

| 文件 | 测试函数 | 覆盖重点 | 提交 |
| --- | --- | --- | --- |
| `internal/files/coverage_files_sftp_test.go` | `TestCoverageSFTPConstructionAndErrors`、`TestCoverageSFTPStatReadDirAndOpen`、`TestCoverageSFTPPermissionErrors`、`TestCoverageSFTPGuardAndResume`、`TestCoverageSFTPWriteUnguardedAndVerify`、`TestCoverageSFTPMutations` | SFTP 后端构造/路径校验、Stat/ReadDir/Open、权限与越界、写保护/resume、写入校验、Rename/Remove/Mkdir 等变更分支 | `6986a43` |
| `internal/files/coverage_files_structured_test.go` | `TestCoverageStructuredValidateSyntaxAndPath`、`TestCoverageStructuredJSONHelpers`、`TestCoverageStructuredYAMLHelpers`、`TestCoverageStructuredLineEdits`、`TestCoverageStructuredLineHelpers`、`TestCoverageStructuredXMLHelpers` | structured edit 的语法/路径校验、JSON/YAML/XML 编辑与行编辑辅助分支 | `7e9ada7` |
| `internal/files/coverage_files_edit_test.go` | `TestCoverageApplyEditsValidation`、`TestCoverageEditApplyEditsEmptyOps`、`TestCoverageApplyUnifiedPatchErrors`、`TestCoverageEditFileConflictsAndValidation`、`TestCoverageEditFileModesAndCreation`、`TestCoverageEditFileFaultsAndBackup`、`TestCoverageEditFileRedactionAndChanges` | 各 edit 格式校验、unified patch 错误、原子写/备份/重命名/重读故障、权限模式与创建、敏感字段脱敏与 changes 输出 | `5b0eab6` |
| `internal/files/coverage_files_structured_yaml_defect_test.go` | `TestCoverageStructuredYAMLMissingIndexedKey` | 缺陷 1 回归 | `37c0a3c` |
| `internal/files/coverage_files_structured_xml_defect_test.go` | `TestCoverageStructuredXMLNamespaces` | 缺陷 2 回归 | `6935ba5` |
| `internal/files/coverage_files_structured_yaml_comment_defect_test.go` | `TestCoverageStructuredYAMLCommentOnlyDocument` | 缺陷 3 回归 | `7cb698b` |

### internal/daemon/api

| 文件 | 测试函数 | 覆盖重点 | 提交 |
| --- | --- | --- | --- |
| `internal/daemon/api/coverage_api_helpers_test.go` | `TestCoverageAPIJournalAppendCapAndDropped`、`TestCoverageAPIJournalPage`、`TestCoverageAPIDecodeAndEventInfo`、`TestCoverageAPIToIPCError`、`TestCoverageAPICloneTagsAndApprovalInfo`、`TestCoverageAPITerminalHelpers` | 事件日志追加上限/丢弃计数/分页游标与空洞、严格解码、IPC 错误映射、标签克隆、审批信息、终端辅助 | `9c822ea` |
| `internal/daemon/api/coverage_api_containers_test.go` | `TestCoverageContainerExecuteValidation`、`TestCoverageContainerNativeExecute` | 容器路由参数校验、传输方式分派、原生动作参数/错误分支 | `9c822ea` |
| `internal/daemon/api/coverage_api_routes_test.go` | `TestCoverageAPIRouteDecodeErrors`、`TestCoverageAPIAutomationInvalidRequests`、`TestCoverageAPIRequestValidation`、`TestCoverageAPIHandoverCancel`、`TestCoverageAPIClientPauseResume`、`TestCoverageAPILockReasons` | 各路由参数解码错误响应、自动化请求校验、handover 取消、客户端暂停/恢复、锁/应急停止分支 | `9c822ea` |

### 余力包

| 文件 | 测试函数 | 覆盖重点 | 提交 |
| --- | --- | --- | --- |
| `internal/cred/coverage_cred_errors_test.go` | `TestCoverageCredLockLifecycle`、`TestCoverageCredReferencesAndBindings`、`TestCoverageCredDescribeTextAndSecretInput` | 锁生命周期/错误原因/空闲锁定、引用与绑定解析、描述文本与秘密输入辅助、失败输入/写入器 | `1de2516` |
| `internal/daemonclient/coverage_daemonclient_wire_test.go` | `TestCoverageDaemonClientWireErrorAndSuccessPaths`、`TestCoverageDaemonClientNilAndClosedHelpers`、`TestCoverageDaemonClientCredentialPathValidation`、`TestCoverageDaemonClientNewFailures` | 回环 IPC fake handler 下各 wire 方法的成功/错误映射、nil/已关闭客户端与辅助函数、凭证路径校验、构造失败分支 | `59c4043` |

## 4. 验证记录

最终状态（`1de2516`、`59c4043` 之后）复跑结果：

```
go test -count=1 -coverprofile=/tmp/files.cov ./internal/files ./internal/daemon/api
ok  mssh/internal/files       90.5% of statements
ok  mssh/internal/daemon/api  91.3% of statements

go tool cover -func=/tmp/files_only.cov | tail -1   → total 90.5%
go tool cover -func=/tmp/api_only.cov  | tail -1   → total 91.3%

go test -count=1 -coverprofile=/tmp/cred.cov ./internal/cred                 → ok 87.7%
go test -count=1 -coverprofile=/tmp/dc.cov   ./internal/daemonclient         → ok 92.2%
go tool cover -func=/tmp/cred.cov | tail -1   → total 87.7%
go tool cover -func=/tmp/dc.cov   | tail -1   → total 92.2%
```

静态检查（四个改动包）：

```
gofmt -l internal/files internal/daemon/api internal/cred internal/daemonclient   → 无输出
go vet ./internal/files ./internal/daemon/api ./internal/cred ./internal/daemonclient              → 通过
staticcheck ./internal/files ./internal/daemon/api ./internal/cred ./internal/daemonclient         → 通过
golangci-lint run ./internal/files/... ./internal/daemon/api/... ./internal/cred/... ./internal/daemonclient/... → 0 issues
```

## 5. 剩余缺口

### internal/files（最终 90.5%，剩余未覆盖 214 条语句）

| 文件 | 覆盖 | 未覆盖语句 |
| --- | --- | --- |
| `internal/files/execfs.go` | 167/218（76.6%） | 51 |
| `internal/files/files.go` | 463/506（91.5%） | 43 |
| `internal/files/ops.go` | 55/77（71.4%） | 22 |
| `internal/files/preview.go` | 171/192（89.1%） | 21 |
| `internal/files/history.go` | 77/97（79.4%） | 20 |
| `internal/files/search.go` | 61/79（77.2%） | 18 |
| `internal/files/diff.go` | 157/174（90.2%） | 17 |
| `internal/files/structured.go` | 619/636（97.3%） | 17 |
| `internal/files/edit.go` | 254/257（98.8%） | 3 |
| `internal/files/free_unix.go` | 5/7（71.4%） | 2 |

### internal/daemon/api（最终 91.3%，剩余未覆盖 125 条语句）

| 文件 | 覆盖 | 未覆盖语句 |
| --- | --- | --- |
| `internal/daemon/api/api.go` | 477/534（89.3%） | 57 |
| `internal/daemon/api/tasks.go` | 166/197（84.3%） | 31 |
| `internal/daemon/api/terminal.go` | 172/187（92.0%） | 15 |
| `internal/daemon/api/emergency.go` | 34/40（85.0%） | 6 |
| `internal/daemon/api/plan.go` | 47/51（92.2%） | 4 |
| `internal/daemon/api/transfer.go` | 74/77（96.1%） | 3 |
| `internal/daemon/api/cluster.go` | 14/16（87.5%） | 2 |
| `internal/daemon/api/containers.go` | 93/95（97.9%） | 2 |
| `internal/daemon/api/files.go` | 59/61（96.7%） | 2 |
| `internal/daemon/api/audit.go` | 22/23（95.7%） | 1 |
| `internal/daemon/api/hostchange.go` | 35/36（97.2%） | 1 |
| `internal/daemon/api/tasks_transfer.go` | 32/33（97.0%） | 1 |

### 未补包

`internal/daemon` 71.4%、`internal/connect` 60.9%、`internal/forward` 63.7% 未达到 85%，本任务未改动其测试，建议后续单独补测。

## 6. 提交清单（旧→新）

| 提交 | 说明 |
| --- | --- |
| `37c0a3c` | fix(files): YAML 缺失键下带索引路径的无限递归 |
| `6935ba5` | fix(files): XML structured edit 保留命名空间前缀与声明 |
| `7cb698b` | fix(files): 仅注释 YAML 文档按显式文档编码 |
| `7e9ada7` | test(files): structured edit 各格式、路径与 XML 分支 |
| `5b0eab6` | test(files): apply edits、原子写故障与脱敏 |
| `6986a43` | test(files): 隔离 SFTP 文件系统错误与权限分支 |
| `9c822ea` | test(api): 路由校验、journal 辅助与容器分派 |
| `1de2516` | test(cred): 锁生命周期、绑定与输入辅助 |
| `59c4043` | test(daemonclient): wire 方法错误路径与客户端辅助 |

变更边界：共 12 个文件、+3636/−9 行；其中 11 个为新增测试文件，另 1 个为缺陷修复涉及的 `internal/files/structured.go`；未修改任何既有测试文件，未修改共享进度/交接表。
