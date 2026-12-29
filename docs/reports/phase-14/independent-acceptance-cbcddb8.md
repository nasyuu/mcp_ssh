# MSSH V1.0 Phase 14 独立验收报告（基线候选 cbcddb8）

> 本报告为独立验收 Agent 7 在基线候选提交上的正式复验记录。主控已说明最终候选还将合入 12/13 与 08 收尾测试；最终候选须在本基线复验基础上重新同步并复跑关键项。验收期间主控通知 main 已推进到 `d6a1961`（新增 12 直传、08 收尾、sshtest flake 修复，均待验收），超出本固定候选 cbcddb8 的范围，本报告未复验 d6a1961，保持固定候选报告。

## 构建、提交、分支与差异

- 候选提交：`cbcddb8c34350ee428eed47045e9a08e5d97e16a`（main 当前基线，`merge: remote container exec stdin support (20 Q102 Q103)`）
- 独立 Worktree：`/Users/nasyuu/Code/mcp_ssh-wt/qa-acceptance`
- 分支：`qa/v1-acceptance`（基于 cbcddb8）
- 差异：无实现代码、无验收标准修改；工作区仅新增本报告与 `docs/reports/phase-14/evidence/cbcddb8/` 证据文件。未推送远端，未修改 `traceability.md`、`progress.md` 等共享状态表。
- 构建：`go build ./...` EXIT=0。

## 日期、验收人与开发者自测引用

- 验收日期：2026-12-29（Asia/Shanghai）。
- 验收人：Agent 7（独立验收，qa-verifier）。
- 开发者自测引用：`docs/reports/phase-14/README.md`（d4eb21f：9/9 套件 PASS、1737 pass、0 fail、13 skip；行估算 74.2%、语句 72.8%；11 项未验证），以及各功能报告（`docs/reports/phase-14/change-plan-mcp.md`、`docs/reports/phase-06/mcp-tool-inventory.md`、`docs/reports/phase-08/session-files.md` 等）。

## 系统、架构、工具链、模型与测试夹具

- 系统/架构：macOS 27.3（build 26C62），Darwin arm64，10 CPU。
- 工具链：Go `go1.27.5`；golangci-lint `2.16.0`（go1.27.5, 2026-12-09）；staticcheck `2026.2.2 (0.8.2)`；模块 `mssh`（go 1.27.5）。
- 模型：本验收未调用模型，全部为本地工具与隔离测试。
- 夹具：仅使用仓库既有隔离夹具（临时目录、内存后端、本地测试 SSH 服务器、假容器运行时、mcpserver 内存传输 harness、合成审计数据）。未使用真实主机、真实凭据、个人配置、真实钥匙串条目或公网服务。

## 任务、需求、影响范围与排除理由

- 任务：Phase 14 独立复验与 14d 结论；逐项复核已合并的剩余开发功能 08.3e/08.3f、09、10、11、14–24 对应 Q/AT，复验 P0/P1 风险点与已知 flaky，输出发布就绪结论与缺陷。
- 覆盖 Q/AT：Q7–Q9、Q58/Q63、Q75、Q85/Q87/Q91/Q94/Q96、Q97/Q131、Q100/Q140、Q102/Q103、Q134/Q143、Q144/Q145/Q150、Q148–Q153、Q201、Q218。
- 排除项（不在本次授权范围，记 NOT VERIFIED）：真实主机/凭据/平台交互（Q205、Q209 等）、真实集群/服务、六架构与六客户端、模型评测 Q218、72 小时连续与 1,000 主机规模化压测（Q212–Q215、Q216 等）。测试计划中的大规模/真实环境用例在验收中按设计跳过，不能以本地短测替代。
- 约束：不实现被验收功能、不修改验收标准、不推送远端、不更新共享状态表。

## 前置、重放命令、数据种子、耗时与清理

- 前置：worktree 在 cbcddb8 干净检出，Go 工具链与 lint 工具可用。
- 重放命令：
  - `gofmt -l .`；`gofmt -s -l .`
  - `go vet ./...`；`staticcheck ./...`；`golangci-lint run ./...`
  - `go build ./...`
  - `go test -count=1 ./...`
  - `go test -race -count=1 ./...`
  - `make acceptance`
  - `go test -count=1 -coverprofile=/tmp/qa-cbcddb8/coverage.out -covermode=atomic ./...`，再用 `awk -f scripts/coverage-lines.awk` 计算行估算
  - P0/P1 定向集合（见下）及 flaky 隔离/负载批次（见下）
- 数据种子：全部由测试自行生成（临时目录/合成数据），无外部种子、无真实资料。
- 耗时：`go test ./...` 1m46s；`go test -race ./...` 2m22s；`make acceptance` 7m34s；静态检查均在秒级；flaky 批次各约 15s–2min。
- 清理：测试临时目录由 `t.TempDir` 自动清理；未修改宿主配置/远端；证据从 `/tmp/qa-cbcddb8/` 复制到仓库证据目录，原始命令输出保留在证据文件中。

## 五项检查与基础结果

| 检查 | 命令与结果 | 证据 |
|---|---|---|
| 格式 | `gofmt -l .`：无输出，EXIT=0；`gofmt -s -l .`：无输出，EXIT=0 | `evidence/cbcddb8/static.txt` |
| 静态检查 | `go vet ./...` EXIT=0；`staticcheck ./...` EXIT=0；`golangci-lint run ./...` 输出 `0 issues.` EXIT=0 | `evidence/cbcddb8/static.txt` |
| 构建 | `go build ./...` EXIT=0 | 本报告记录 |
| 全仓测试 | `go test -count=1 ./...` EXIT=0，70 包 ok、4 包无测试文件，1m46s | `evidence/cbcddb8/gotest.txt` |
| 全仓 race | `go test -race -count=1 ./...` EXIT=0，70 包 ok，2m22s | `evidence/cbcddb8/gorace.txt` |
| 验收套件 | `make acceptance` EXIT=2；9 套件 7 PASS / 2 FAIL（ssh、k8s）；用例 2540，通过 2516，失败 5，跳过 19，未验证 11 | `evidence/cbcddb8/acceptance.txt`、`acceptance.md` |
| 覆盖率（项目口径） | `go tool cover` 语句 73.0%；行估算 `total 32685/43841 = 74.6%`；总体目标 85% **未达标** | `evidence/cbcddb8/coverage.out`、`coverage-lines.txt`、`coverage-raw.txt` |

`make acceptance` 失败项（摘要）：

- `internal/ssh`（ssh 套件）失败 2 行：`internal/login` `<package>` 包级伪失败 + `TestRunSwitchesUserWithPasswordAndMFA`。
- `internal/app`（k8s 套件）失败 3 行：`internal/app` `<package>` 包级伪失败 + `TestSessionAsyncUploadLeaseEpoch` 父用例 + `TestSessionAsyncUploadLeaseEpoch/cancel-running` 子用例。
- 合计 5 条失败行 = 2 个真实用例失败（login、uploadlease-cancel）+ 1 个父用例行 + 2 个包级伪失败行。
- 其余套件：session、transfer、log、container、mcp、security、performance 通过；performance 用例数为 0（无真实环境/压测）。
- 跳过 19 项包括：`TestForwardKubernetesPodPortForward`（多套件）、`TestCompareTenThousandFiles`、`TestInterruptedCopy20GB`、`TestMillionRotatedRecords`、`TestSingleFile20GB`、`TestTwentyConcurrentWatches`、`TestWatchInput10MBps`、`TestPOC07_*`、`TestPOC10_Keychain_RealKeychainRoundTrip`。均属真实环境/大规模/平台项。

### 覆盖率模块核对（低于模块目标者）

| 模块 | 行估算（命中/总数） | 覆盖率 | 目标 | 结论 |
|---|---|---|---|---|
| approval | 158/193 | 81.9% | 95% | 未达标 |
| vault | 734/879 | 83.5% | 95% | 未达标 |
| session | 788/1510 | 52.2% | 90% | 未达标 |
| files | 1345/2228 | 60.4% | 85% | 未达标 |
| transfer | 568/837 | 67.9% | 85% | 未达标 |
| logsource | 1045/1348 | 77.5% | 85% | 未达标 |
| logwatch | 584/707 | 82.6% | 85% | 未达标 |
| sshx | 466/572 | 81.5% | 85% | 未达标 |
| cli | 2698/4302 | 62.7% | 80% | 未达标 |
| cluster | 962/1408 | 68.3% | 80% | 未达标 |

达标模块（供对照）：policy 100%（154/154，目标 95%）、redact 97.9%（190/194，95%）、task 91.2%（1030/1130，90%）、config 91.5%（1088/1189，90%）、mcpserver 86.3%（1809/2095，85%）、container 83.6%（1190/1423，80%）、tui 89.8%（221/246，70%）。总体 73.0% 语句 / 74.6% 行估算，均低于 85%。

## 逐项 Q/AT 验收结果

> 结论栏使用 PASS / FAIL / NOT VERIFIED / BLOCKED。**PASS 仅表示该 Q/AT 在本基线的功能、主路径测试与代码审查范围内通过**；整体发布判定见文末（不通过）。存在负载下间歇失败的条目在结论后标注对应缺陷。

| Q / AT | 功能/提交 | 环境与步骤 | 预期 | 实测与退出码 | 证据路径 | 结论 |
|---|---|---|---|---|---|---|
| Q90、Q96（08.3e 切层后有界编辑） | 已合并 c65b433→8a9e28f；`internal/session/layer_edit.go`、`internal/app/files_layer_edit.go` | 隔离夹具；全仓测试 + P0/P1 定向 + 负载复跑 | 审批范围绑定内容摘要/用户/层，替换前复核属主，拒绝未审批编辑与摘要切换 | `go test ./...` EXIT=0；`TestSwitchedSessionEdit`、`TestSwitchedSessionStructuredEdit`、`TestSwitchedSessionEditApprovalBoundToDigest` 通过；摘要绑定用例隔离 20× 通过，但并发负载下 1/10 失败（`PERMISSION_DENIED:`、`unexpected layer response`） | `evidence/cbcddb8/gotest.txt`、`flaky/app-digest-10.txt`、`flaky2/digest-v20.txt`、`load2/digest.txt` | PASS（功能），稳定性见 D3 |
| Q96（08.3f 切层后流式传输） | 已合并 2ef04ea→a30a983；`internal/session/layer_fs.go`、`internal/app/files_layer_session.go`、`files_session_layer_transfer_test.go` | 隔离夹具；全仓测试；负载下 app 整包复跑 | 二进制分块、断开清理、两端校验、暂停恢复、通道不可用时拒绝 | `TestSwitchedSessionTransferSync/RequiresVerifiedLayer/AsyncPauseResume/AsyncCleanup` 通过；但 `go test -count=1 ./internal/app` 并发负载下 `TestSwitchedSessionTransferAsyncCleanup/cancel` 失败：`PERMISSION_DENIED: session does not match the verified layer` | `evidence/cbcddb8/gotest.txt`、`load/appfull.txt` | PASS（功能），稳定性见 D3 |
| Q85、Q87、Q91、Q94、Q96（09 逐跳、10 SCP、11 rsync） | 已并入 main；`internal/app/transfer_route.go`、`transfer_scp_test.go`、`transfer_rsync_test.go`、`internal/transfer`、`internal/mirror` | 隔离夹具；全仓测试 | 逐跳校验身份/授权通道，SFTP 优先 + Exec 流兜底；SCP 双向与失败保留原目标；rsync 增量/差异/包含排除/无变化/路径限制 | 全仓 EXIT=0；`TestTransferRoutesVerifyEachHopChannel`、`TestTransferSCPUploadDownloadWithAwkwardNames`、`TestTransferSCPOverJumpAndDeniedHop`、`TestTransferSCPCancelCleansStageAndKeepsOriginal`、`TestTransferSCPFailureKeepsOriginal`、`TestTransferSCPRejectsResumeAsyncAndSession`、`TestSyncRsyncLocalIncludeExcludeNoChangeAndDelete`、`TestSyncRsyncRemoteSameHostPreviewExecute`、`TestSyncRsyncRemoteRespectsRootsAndRequiresAbsolutePath`、`TestSyncRsyncRejectsUnsupportedRequests` 及 mirror 4 项通过 | `evidence/cbcddb8/gotest.txt`、`evidence/cbcddb8/p0p1/transfer-truncation.txt` | PASS |
| Q97、Q131（14 可取消变更计划） | 已合并 79144a6；`internal/changeplan`、`internal/app/plan.go` | 隔离夹具；全仓测试 + 定向 | 冻结范围/参数/版本/审批；执行与取消仅一个终态；修订变化冲突；过期/重复请求拒绝 | `go test ./...` EXIT=0；`TestPlanRevisionChangeConflictsBeforeExecution`、`TestPlanSyncCreateApproveApplyAndRejectReuse`、`TestPlanDeniedApprovalAndCancelPending`、`TestPlanExpiresAndReportsExpired`、`TestPlanConcurrentApplyOnlyOneRuns`、`TestPlanInvalidRequests` 通过 | `evidence/cbcddb8/gotest.txt`、`evidence/cbcddb8/p0p1/plan-approval.txt` | PASS |
| Q97、Q150（15 mssh_plan） | 已合并 e72d619；`internal/mcpserver/plan.go` | 隔离夹具；全仓测试 | 创建/查询/执行/取消复用同一计划；越权、过期、重复可追溯；与文档一致 | `TestPlanToolCreateQueryApplyCancel`、`TestPlanToolValidationAndErrorPassthrough` 通过；文档 `change-plan-mcp.md` 与代码动作 `create/get/list/apply/cancel`、`kind=sync` 一致 | `evidence/cbcddb8/gotest.txt`、`docs/reports/phase-14/change-plan-mcp.md` | PASS |
| Q144、Q145、Q150（16 mssh_audit） | 已合并 305e9ab；`internal/mcpserver/audit.go` | 隔离夹具；全仓测试 + 定向 | 仅授权范围内按时间/主机/任务等分页；敏感哨兵不可见；禁止导出原始审计库 | `TestAuditToolPresetsAndScope`、`TestAuditToolFiltersPaginationAndRedaction`、`TestAuditToolRejectsExportAndInvalidArguments`、`TestQueryAuditScopingAndFilters`、`TestQueryReappliesRedactionAndHidesChainFields` 通过；代码无导出动作，结果重脱敏、隐藏序号/哈希链/路径 | `evidence/cbcddb8/gotest.txt`、`evidence/cbcddb8/p0p1/audit-redaction.txt` | PASS |
| Q7–Q9、Q150（17 主机导入与增删改） | 已合并（feature/change-plan-mcp 第 17 项）；`internal/app/hostchange.go`、`internal/mcpserver/hostchange.go`、`inventory.go`、CLI/daemon | 隔离夹具；全仓测试 + 定向 + 工具 schema 检查 | 预览差异、人工审批绑定计划/路径/哈希、修订冲突不写入、外部配置不覆盖；`mssh_host` 新增 import/add/update/delete 动作严格校验；`host.write` 无默认授权、`host.delete` 沿用模式基线 | 全仓 EXIT=0；`TestHostChange*`/`TestHostCLI*` 共 13 项（app 5、MCP 3、daemon 路由 2、CLI 3）全通过；Schema `action` 枚举 `list/group/import/add/update/delete`，`host/hosts` 为严格对象、未知字段拒绝；工具总数不变（见 Q148–152 行）；`policy` 中 `host.write` 基线为空（默认拒绝），`host.delete` 仅有 debug `Ask` 基线，缺失规则即拒绝 | `evidence/cbcddb8/gotest.txt`、`evidence/cbcddb8/p0p1/hostchange-approval.txt`、`docs/reports/phase-14/change-plan-mcp.md` | PASS（共享文档陈旧见 D6） |
| Q100、Q140（18 本地容器原生 API 只读） | 已合并；`internal/app/containers_native*.go`（原生适配） | 隔离夹具/假运行时；全仓测试 + 定向 | 独立授权后探测/查询，禁止自动扩大权限，本地套接字失败/拒绝可复验 | `TestNativeReadRequiresIndependentAuthorization`、`TestNativeReadUnavailableAndPermissionFailures`、`TestNativeReadRejectsRemoteHost` 通过（未配置独立授权时拒绝） | `evidence/cbcddb8/gotest.txt`、`evidence/cbcddb8/p0p1/native-read-auth.txt` | PASS |
| Q100、Q140（19 本地原生 API 变更操作） | 已合并；原生写适配与策略/审批/审计接线 | 隔离夹具/假运行时；全仓测试 + 定向 | 逐动作审批、审计、退出状态与 CLI 对照、拒绝敏感挂载/特权提升；无默认授权 | `TestNativeWriteRequiresIndependentAuthorization`、`TestNativeWriteRejectsSensitiveMountAndPrivilege`、`TestNativeWriteLocalOnly`、`TestNativeWriteApprovalAndAudit`、`TestNativeWriteErrorsAndCancellation`、`TestNativeWriteMatchesCLIExitCodes` 通过；策略基线 `container.native.write` 默认空（拒绝），未配置独立规则时无法执行 | `evidence/cbcddb8/gotest.txt`、`evidence/cbcddb8/p0p1/native-write-approval.txt` | PASS |
| Q102、Q103（20 远端容器命令标准输入） | 已合并；`merge: remote container exec stdin support`（cbcddb8） | 隔离 SSH + 假运行时；全仓测试 | 二进制标准输入、EOF、取消与退出回执；保留既有持久 Shell | `TestRemoteContainerExecStdin`、`TestRemoteContainerExecConcurrentStdin` 通过；`TestExecStdinAndPTY`、`TestExecExecutorStdinPTYAndEncoding` 通过；全仓 EXIT=0 | `evidence/cbcddb8/gotest.txt` | PASS |
| Q58、Q75（21 压缩日志有界读取） | 已合并；`internal/logsource`、`internal/logwatch` 归档窗口 | 隔离夹具；全仓测试 | 解压/单行内存限制、损坏归档/轮转/检查点可恢复、不重复事件 | `TestFileOpenerReadArchiveRangeBounded`、`TestFileOpenerReadArchiveRangeRejectsCorruptArchive`、`TestParseBoundedLongLineMemoryAndFlag`、`TestParseMarksTruncatedLinesInEvents`、`TestCommandOpenerReadArchiveRangeCommand`、`TestFileOpenerArchiveRangeHonorsContext`、`TestCommandOpenerReadArchiveRange*`、`TestCompressedWindow*` 7 项通过 | `evidence/cbcddb8/gotest.txt` | PASS（大规模 20GB/百万条/万文件跳过，见 NOT VERIFIED） |
| Q63、Q75（22 一次性大日志查询） | 已合并；`internal/logsource/query.go` | 隔离夹具；全仓测试 | 按行/事件分段过滤、上下文与尾部限制、显式截断不静默丢尾 | `TestQueryEventsPreservesMultilineAndContext`、`TestQueryLineModePaginatesIndependently`、`TestQueryLineModeContextAndUnicode`、`TestQueryEventPaginationNoDuplicates`、`TestQueryTailAndLegacyMaxEvents`、`TestQueryPagedTail`、`TestQueryDefaultLimitIsExplicit`、`TestQueryByteBudgetStopsAndResumes`、`TestQueryContextDoesNotCrossSources`、`TestQueryCanceledAndTimedOut`、`TestQueryRejectsInvalidOptions`、`TestQueryCompressedCrossesDecompressedLineWindows`、`TestQueryPlainFileCrossesByteWindow`、`TestQuerySurfacesParserTruncation` 通过 | `evidence/cbcddb8/gotest.txt` | PASS |
| Q148–Q152（23 工具目录/预设/发现范围） | 已合并 a3e2cc3→947c94e，并经 15/16/17 集成 | 隔离测试 harness；全仓测试 + 代码/测试审查 | 12 核心 + 16 扩展 = 28 条目映射 23 个独立工具名，无重复注册；预设精确基线；discover 仅暴露当前预设且不扩权 | `TestV1CatalogEntriesMapToRegisteredTools`（core=12、extensions=16、23 个独立名 + 文档既有额外 `mssh_command` = 24 个实际注册）、`TestPresetsPublishExactBaseline` 通过；预设数量：minimal 4、debug 12、diagnosis 13、deployment 21、container 13、kubernetes 14、full 24、custom 显式名单；`Discover` 范围测试通过 | `evidence/cbcddb8/gotest.txt`、`docs/reports/phase-06/mcp-tool-inventory.md` | PASS（文档计数陈旧见 D6） |
| Q153（23 严格 Schema） | 同上 | 隔离测试 harness；全仓测试 | 严格 object/`additionalProperties:false`、`action` 必填且有非空去重枚举、属性有类型与描述、数组有 items、未知参数拒绝 | `TestCatalogSchemasAreStrict`、`TestArgumentsAreValidatedStrictly`（含 `TestHostChangeMCPStrictArgumentsAndErrors`、`TestHostChangeMCPToolSchema`）通过；hostchange 未知参数/多余组合在到达后端前返回 INVALID_ARGUMENT | `evidence/cbcddb8/gotest.txt` | PASS |
| Q218（14c 客户端/模型评测） | 开发自测仅 tools/list 字节测量 | 未执行调用次数对比/上下文消耗/模型评测 | 按测试计划记录版本、失败分类及消耗 | 未验证；本验收未调用模型、未接真实客户端 | `docs/reports/phase-14/README.md`、`docs/requirements/traceability.md` | NOT VERIFIED |
| Q134、Q143（24 系统钥匙串写入验证） | 已合并；operator 验证器 + keychain 写入守卫 | 隔离单元测试/假验证器；全仓测试 | 系统交互验证操作者，取消/无法验证/非人工时拒绝写入；按平台隔离复验 | `TestKeychainCredentialChangesRequireOperatorConfirmation`、`TestKeychainChangeRefusedWhenOperatorDoesNotConfirm`、`TestKeychainRemoveRefusedBeforeConflictReport`、`TestKeychainAddRotateRemoveWithConfirmation`、`TestKeychainChangeChecksBeforePrompting`、`TestKeychainAddConcurrentSerialized`、`TestOperatorFailureClassification`、`TestNilOperatorVerifierFuncRefuses`、`TestOsascriptOperatorPromptsAndRefuses`、`TestPkexecOperatorPromptsAndRefuses` 通过；Windows 无验证器时 fail-closed；真实 Keychain 往返 `TestPOC10_Keychain_RealKeychainRoundTrip` 在验收中跳过 | `evidence/cbcddb8/gotest.txt`、`evidence/cbcddb8/acceptance.txt` | PASS（隔离夹具）；真实平台交互 NOT VERIFIED |
| Q201（14a 覆盖率） | 全仓覆盖率 | 项目覆盖口径 + 模块目标 | 总体 85% 且模块达标 | 语句 73.0%、行估算 74.6%；10 个模块低于目标（见上表） | `evidence/cbcddb8/coverage-lines.txt` | FAIL |

## P0/P1 风险点独立复验

全部使用隔离夹具定向复跑（证据目录 `evidence/cbcddb8/p0p1/`，7 组均 EXIT=0）：

| 风险点 | 定向用例 | 结果 |
|---|---|---|
| 传输截短覆盖 / 续传校验 | `TestCopyRejectsTruncatedSource`、`TestResumeCompletePartChecksEOF` | PASS（EXIT=0） |
| Watch 越权与检查点跨目标 | `TestWatchRechecksRegisteredHost`、`TestCheckpointRejectsDifferentWatchTarget` | PASS（EXIT=0） |
| 主机变更审批、修订冲突、拒绝、过期、并发一次 | `TestHostChangeApprovalBindingAndRevisionConflict`、`TestHostChangeDeniedPolicyAndInvalidRequests`、`TestHostChangeApprovalExpiresAndConcursOnce` | PASS（EXIT=0） |
| 计划修订变化冲突 | `TestPlanRevisionChangeConflictsBeforeExecution` | PASS（EXIT=0） |
| 本地原生写逐动作审批/无默认授权/敏感挂载/审计/退出码 | `TestNativeWriteRequiresIndependentAuthorization`、`TestNativeWriteRejectsSensitiveMountAndPrivilege`、`TestNativeWriteApprovalAndAudit` 等 | PASS（EXIT=0） |
| 本地原生读独立授权与拒绝 | `TestNativeReadRequiresIndependentAuthorization` 等 | PASS（EXIT=0） |
| 审计脱敏、范围、分页、禁导出 | `TestQueryAuditScopingAndFilters`、`TestQueryReappliesRedactionAndHidesChainFields`、`TestAuditToolPresetsAndScope`、`TestAuditToolFiltersPaginationAndRedaction`、`TestAuditToolRejectsExportAndInvalidArguments` | PASS（EXIT=0） |
| 凭据隔离/不落日志 | `make acceptance` security 套件 517 通过；全仓 `TestTemporaryTargetUsesCallCredentialOnly`、`TestPOC10_Keychain_NoSecretInLogsOrFormatting`、`TestPOC10_Keychain_SecretToolBackendRoundTrip 通过`；`mssh_credential_list` 仅返回元数据 | PASS（EXIT=0） |
| 身份变化/层切换复核 | `TestSwitchedSessionEdit`、`TestSwitchedSessionStructuredEdit`、`TestSwitchedSessionTransferRequiresVerifiedLayer`、`TestFileProbeOutputIsNotReplayed` 通过；负载下身份探针误拒见 D2/D3 | PASS（功能）；失败为 fail-closed，非越权 |

结论：在本基线、隔离夹具范围内未发现审批绕过、凭据泄露、越权放行或审计脱敏缺口；负载下观察到的身份/层绑定失败均为 fail-closed（拒绝/报错），不是越权成功。但存在可复现的可用性/清理缺陷（D2–D4），见下。

## 已知 flaky 独立复跑结论

| 用例 | 隔离复跑 | 并发负载复跑 | 结论 |
|---|---|---|---|
| `internal/event` `TestConcurrent_PublishersAndSubscribers` | `-count=200` 全通过（2.25s） | load2（与其他 app/login 测试并发）：`-count=200` 6 次失败，如 `subscriber 0: 1570 delivered + 25 dropped, want 1600`、`seq 1596 neither delivered nor reported dropped` | **测试时序/记账缺陷（P3，D5）**：`waitForAccounting` 的 `c.len()` 把 gap marker 事件也计入，而最终断言按真实事件拆分；满足等待条件后 `Close` 放弃仍在队列/缓冲中的真实事件且不计入 Dropped，导致计数不守恒。不是产品越权或数据损坏；需修测试记账或明确 Close 语义 |
| `internal/login` `TestRunSwitchesUserWithPasswordAndMFA` | `-count=20` 全通过（15.5s） | load2：`-count=20` 1 次失败（0.67s）：`login: identity verification failed: step 0 (su): the identity is unknown after the step`；`make acceptance` ssh 套件亦失败 | **可复现的产品可靠性缺陷（P2，D2）**：并发负载下身份验证探针（termx 命令完成/输出解析）间歇失败，登录 fail-closed；非纯测试时序 |
| `internal/app` `TestSessionAsyncRelay` | `-count=20 -v` 全通过 | 首次隔离批次 `-count=10` 1 次失败：`resume: ... PERMISSION_DENIED:` 并报 `open <tmp>/home/ops/valid: no such file or directory`；随后在 appfull 并发负载下 `-count=10` 全通过 | **负载敏感的产品校验路径缺陷（P2，D3）**：会话层/登录文件校验返回 `PERMISSION_DENIED:`（`errcode.CodePermissionDenied` 空消息），fail-closed；未在 load2 再次触发，但日志确证来自产品校验而非测试断言 |
| `internal/app` `TestSwitchedSessionEditApprovalBoundToDigest` | `-count=20 -v` 全通过 | 首次批次 `-count=10` 1 次失败：`edit without approval: UNAVAILABLE: unexpected layer response`；load2 `-count=10` 全通过 | **同 D3（P2）**：层文件探测输出解析失败（`LayerFileMeta` 既非 missing 也非 exists mode size），负载敏感；审批摘要绑定功能本身定向通过 |
| `internal/app` `TestSessionAsyncUploadLeaseEpoch` | acceptance 定向 6/6 子测试通过；`-count=20 -v` 全通过 | `make acceptance` k8s 套件 1 次失败 `/cancel-running`；load2 `-count=10` 1 次失败 `cancel-running`：作业 `cancelled` 但 `cleanup incomplete true`，残留 `.../cancel-running.mssh-part-ef885a1709dd` | **可复现的取消清理缺陷（P2，D4）**；首次批次另有 submit 子测试返回 `PERMISSION_DENIED:`（D3） |
| 额外发现：`internal/login` `TestNewSessionAppliesLoginProfile`（app 整包） | 全仓 `go test ./...` 通过 | appfull（`go test -count=1 ./internal/app` 并发负载）失败：`AUTH_FAILED: login verification failed: login: identity verification failed: step 0 (su): the identity is unknown after the step` | **同 D2（P2）** |
| 额外发现：`internal/app` `TestSwitchedSessionTransferAsyncCleanup/cancel` | 全仓 `go test ./...` 通过 | appfull 并发负载失败：`job ended before pause: ... Status:failed Error:PERMISSION_DENIED: session does not match the verified layer` | **同 D3（P2）** |

负载条件说明：load2 与 `appfull`（`go test -count=1 ./internal/app`）并行运行时，另观察到其他 Agent 的 `app.test` 进程；负载均值约 2.3，10 CPU。并发负载复跑用于复现开发侧已知的“整包并行负载” flaky；隔离 `-count=20/200` 通过不能否定负载下的失败。上述失败均被记录并复现，因此判定主要不是纯测试时序（D5 除外），而是负载下 fail-closed 的产品可靠性/清理缺陷。

## 缺陷清单

### D1（P1）总体覆盖率未达 85%，多个模块低于模块目标
- 严重度：P1（发布门禁未满足）。
- 复现：`go test -count=1 -coverprofile=/tmp/qa-cbcddb8/coverage.out -covermode=atomic ./...`，`go tool cover -func` / `awk -f scripts/coverage-lines.awk`。
- 期望：总体 ≥85%，模块达到测试计划目标。
- 实际：语句 73.0%、行估算 74.6%（32685/43841）；approval 81.9%（目标 95%）、vault 83.5%（95%）、session 52.2%（90%）、files 60.4%（85%）、transfer 67.9%（85%）、logsource 77.5%（85%）、logwatch 82.6%（85%）、sshx 81.5%（85%）、cli 62.7%（80%）、cluster 68.3%（80%）。
- 影响：未覆盖分支（尤其 session/files/transfer/cli）缺少回归保护；Q201 明确未达成，阻断 14d 通过。
- 证据：`evidence/cbcddb8/coverage-lines.txt`、`coverage.out`、`coverage-raw.txt`。
- 复测：待开发补测后由独立验收复跑；本次未修改实现。

### D2（P2）并发负载下登录/身份验证间歇失败（fail-closed）
- 严重度：P2（可用性/可靠性；未发现越权，失败为拒绝）。
- 复现：在 worktree 内并发运行 `go test -count=20 -run '^TestRunSwitchesUserWithPasswordAndMFA$' ./internal/login` 与 `go test -count=1 ./internal/app`（或其他 app/login 测试负载）；负载下一次失败，或 `go test -count=1 ./internal/app` 失败 `TestNewSessionAppliesLoginProfile`。
- 期望：合成夹具下登录身份验证稳定通过。
- 实际：`login: identity verification failed: step 0 (su): the identity is unknown after the step`；app 整包报 `AUTH_FAILED: ... identity verification failed: step 0 (su): ...`。隔离 20/20 通过，负载 1/20 失败，验收 ssh 套件 1 次失败。
- 影响：合法登录/会话创建在并发负载下被误拒；用户需重试。疑似与 termx 命令完成探测/输出解析竞态有关（历史日志 `termx: command completion could not be established`，`internal/termx/termx.go:53`；`internal/login/login.go:280` 探针）。需开发定位根因并修复。
- 证据：`evidence/cbcddb8/load2/login.txt`、`evidence/cbcddb8/load/appfull.txt`、`evidence/cbcddb8/acceptance.txt`、`evidence/cbcddb8/flaky2/`。
- 复测：待修复；隔离复跑 20× 通过、负载 1/20 失败。

### D3（P2）并发负载下会话层绑定/租约/文件校验间歇误拒（fail-closed）
- 严重度：P2（可用性/可靠性；未发现越权）。
- 复现：并发负载下运行 `go test -count=1 ./internal/app`，或分别运行 `go test -count=10 -run '^TestSessionAsyncRelay$' ./internal/app`、`go test -count=10 -run '^TestSwitchedSessionEditApprovalBoundToDigest$' ./internal/app`（负载下各观察到 1/10 失败）。
- 期望：已验证层/租约/摘要绑定的会话操作稳定通过；失败时给出明确原因。
- 实际：间歇出现 `PERMISSION_DENIED:`（空消息哨兵）、`open .../home/ops/valid: no such file or directory`、`unexpected layer response`、`session does not match the verified layer`。隔离 20× 通过；负载下 relay/digest 各 1/10 失败一次，app 整包 cleanup/cancel 失败。
- 影响：合法文件读写/编辑/传输在负载下被误拒或返回“文件不存在/层响应异常”；fail-closed 保护正确触发但可用性受影响。疑似 termx 探针（`whoami; hostname; pwd`）输出解析/超时在并发下不稳定（`internal/session/manager.go:558`、`internal/session/file_read.go`、`internal/session/layer_edit.go:159`）。
- 证据：`evidence/cbcddb8/flaky/app-relay-10.txt`、`evidence/cbcddb8/flaky/app-digest-10.txt`、`evidence/cbcddb8/load/appfull.txt`。
- 复测：待修复；隔离 20× 通过、负载间歇失败。

### D4（P2）取消异步上传后清理不完整、残留 `.mssh-part-*` 文件
- 严重度：P2（清理/资源残留，可能影响后续续传）。
- 复现：`go test -count=10 -run '^TestSessionAsyncUploadLeaseEpoch$' ./internal/app` 与 app/login 测试并发负载；或 `make acceptance`（k8s 套件）复现 `/cancel-running`。
- 期望：`CancelTransferJob` 后作业进入 cancelled 终态并清理暂存分片，目标目录不残留 part 文件。
- 实际：`running cancellation: { job-1 copy ... cancelled 65536 131072 ... cleanup incomplete true false ...}`，残留 `.../home/ops/cancel-running.mssh-part-ef885a1709dd`；测试在 `files_session_test.go:305` 失败。隔离 6/6 通过、`-count=20` 通过；负载 1/10 失败，验收 1 次失败。
- 影响：远端/本地残留临时文件，占用空间并可能干扰重试/续传语义。
- 证据：`evidence/cbcddb8/load2/uploadlease.txt`、`evidence/cbcddb8/acceptance.txt`。
- 复测：待修复。

### D5（P3）`TestConcurrent_PublishersAndSubscribers` 记账/时序缺陷
- 严重度：P3（测试/CI 稳定性；非产品越权/数据损坏）。
- 复现：与其他 app/login 测试并发负载运行 `go test -count=200 -run '^TestConcurrent_PublishersAndSubscribers$' ./internal/event`；隔离 200× 通过。
- 期望：最终 `delivered(real) + dropped == total`，每个序号要么送达要么被计为 dropped。
- 实际：负载下 6/200 失败，如 `1570 delivered + 25 dropped, want 1600`、`seq 1596 neither delivered nor reported dropped`、`1486 delivered + 113 dropped`、`seq 1600 neither reported dropped` 等。
- 影响：CI/验收噪声；不涉及权限。根因：`waitForAccounting` 的 `c.len()` 计入 `KindGap` 标记事件，最终 `split` 只数真实事件；满足条件后 `Close` 放弃队列/缓冲中真实事件且未增加 Dropped。需修测试（只统计真实送达或调整 Close 语义），建议开发补齐说明。
- 证据：`evidence/cbcddb8/load2/event.txt`、`evidence/cbcddb8/flaky/event-concurrent-200.txt`。
- 复测：待测试修复。

### D6（P3）共享追踪表与报告计数陈旧、与实际注册/功能不一致
- 严重度：P3（文档/验收口径；无运行时影响）。
- 实际与期望不一致：
  - `docs/reports/phase-06/mcp-tool-inventory.md`：写“当前实际注册 22 个工具”“mssh_plan、mssh_audit 与 mssh_host 写操作等待集成/复测”；当前代码 full 预设 24 个（23 个目录独立名 + 既有 `mssh_command`），host 写动作 4 个已接入且 schema 已含。
  - `internal/mcpserver/catalog_inventory_test.go` 的目录表 `mssh_host` 仅列 `list/group` 动作，而 schema 动作枚举为 6 个（`import/add/update/delete` 未列入目录条目；契约测试只校验“目录条目 ⊆ 实际枚举”，反向未覆盖）。不影响 28 条目→23 独立名与“未新增工具”的契约，但审计时易误读。
  - `docs/requirements/traceability.md`：Q8 仍写“写操作仍待实现”；Q85 写“SCP/rsync 仍未实现”；Q91 写“多跳逐跳能力声明未实现”；Q97 仅旧 SyncPreview 证据；Q100 写“本地原生 API 独立授权未实现”；Q150 写“16 个扩展工具…未完成”；Q201 仅旧 74.2%/72.8%；Q218 未验证；Q221/222/224 待独立验收。与已合并实现/本报告结果不一致。
  - 主控统一维护共享表；本报告不直接修改，建议更新行见文末附录。
- 影响：验收/审计依据陈旧，可能误判完成度；不改变代码行为。
- 证据：上述文档与 `docs/reports/phase-14/change-plan-mcp.md` 对照；`internal/mcpserver/inventory.go`、`server.go`、`catalog_inventory_test.go`。
- 复测：主控更新文档后核对。

## 未满足条件

1. `make acceptance` 未通过（EXIT=2，ssh/k8s 两套件 FAIL；5 条失败行：2 个真实用例失败 + 2 个包级伪失败 + 1 个父用例行）。
2. Q201 覆盖率未达总体 85%（语句 73.0%、行 74.6%），且 10 个模块低于模块目标。
3. 并发负载下可复现 P2 缺陷：D2（登录/身份验证失败）、D3（会话层绑定/租约校验误拒）、D4（取消上传清理残留）；D5 测试记账缺陷。
4. Q218 NOT VERIFIED；真实平台/权限、真实 Keychain 交互、真实主机/集群/服务、72 小时与规模化压测均 NOT VERIFIED（受任务约束且本次无环境/凭据）。
5. 开发自测报告 9/9 通过、0 失败，但独立 `make acceptance` 为 7/9、5 失败；两方结果不一致，需在最终候选复跑并定位负载敏感项（D2–D4）。
6. 共享追踪表/部分报告计数陈旧（D6），不能作为 14d 最终签收依据。
7. 最终候选尚未通知；12/13 与 08 收尾测试合入后尚未复跑。

## 发布就绪结论

**不通过（NOT READY）**。本候选 cbcddb8 在隔离夹具范围内的 08.3e/08.3f、09–11、14–24 功能主路径测试通过，P0/P1 定向安全用例全部通过，未发现越权放行、审批绕过、凭据泄露或审计脱敏缺口；但验收套件失败、Q201 覆盖率未达标、并发负载下可复现 P2 可靠性/清理缺陷、Q218 与真实平台/环境项未验证，且最终候选尚未合并复核，不能判定为可发布或 14d 通过。需在最终候选上修复/清零 D1–D5（或对 D1 取得明确的发布豁免且补测）、完成 Q218 与真实环境验证或明确记 NOT VERIFIED 的发布影响、复跑全部检查后重新独立签收。

## 残余风险

- termx 命令完成/探针输出解析的并发竞态（D2/D3）可能影响真实并发使用；当前失败为 fail-closed，但会误拒合法操作、降低可用性；根因尚未由开发确认，本次只做独立验收未改代码。
- D4 取消残留 part 文件可能造成远端磁盘残留与续传/清理语义混淆。
- 真实平台（macOS Keychain 真实交互、Windows 无验证器/权限边界、Linux pkexec、真实桌面交互）未验证；隔离测试只能证明 fail-closed 逻辑。
- Q218 工具上下文消耗/调用次数与模型客户端评测未做；工具数量口径（23 目录名/24 注册/full 24）解释不一致可能导致验收误读。
- 大规模日志（20GB/百万条/万文件）、K8s port-forward、POC07 helper、POC10 真实 Keychain roundtrip 在验收套件中跳过；本地短测不能替代真实/规模环境。
- 覆盖率低的模块（session 52.2%、files 60.4%、transfer 67.9%、cli 62.7%）缺少分支级回归保护，后续修改易引入回归。
- 最终候选将合入 12/13 与 08 收尾测试，可能与基线存在差异；本报告结论仅对 cbcddb8 基线负责，最终候选须复跑关键项并重新签收。

## 证据路径

- 验收汇总与报告：`evidence/cbcddb8/acceptance.txt`、`evidence/cbcddb8/acceptance.md`
- 静态检查：`evidence/cbcddb8/static.txt`
- 全仓测试/竞态：`evidence/cbcddb8/gotest.txt`、`evidence/cbcddb8/gorace.txt`
- 覆盖率：`evidence/cbcddb8/coverage.out`、`coverage-lines.txt`、`coverage-raw.txt`
- P0/P1 定向：`evidence/cbcddb8/p0p1/{transfer-truncation,watch-scope,hostchange-approval,plan-approval,native-write-approval,native-read-auth,audit-redaction}.txt`
- flaky 隔离/负载：`evidence/cbcddb8/flaky/{login-mfa-20,event-concurrent-200,app-relay-10,app-digest-10,app-uploadlease-10}.txt`、`evidence/cbcddb8/flaky2/{relay-v20,digest-v20,uploadlease-v20}.txt`
- 并发负载：`evidence/cbcddb8/load/{appfull,relay,event}.txt`、`evidence/cbcddb8/load2/{digest,event,login,uploadlease}.txt`
- 原始临时目录（未纳入仓库）：`/tmp/qa-cbcddb8/`

## 附录：供主控参考的共享表建议更新行（未修改共享表）

- `docs/requirements/traceability.md`
  - Q7/Q8/Q9：结论更新为“17 已合并；独立验收 PASS（隔离夹具）”，证据本报告与 `docs/reports/phase-14/change-plan-mcp.md`；删除 Q8“写操作仍待实现”旧注，注明 `mssh_host` 已支持 `import/add/update/delete`，`host.write` 无默认授权、`host.delete` debug 审批。
  - Q85：删除“SCP/rsync 仍未实现”；改为 SCP（10）与 rsync（11）已合并，证据 `transfer_scp_test.go`、`transfer_rsync_test.go`、本报告。
  - Q91：改为逐跳身份/授权校验已实现（`verifyTransferRoute`、`authorizeTransferHops`、`TestTransferRoutesVerifyEachHopChannel`、`TestTransferSCPOverJumpAndDeniedHop`）；删除“多跳逐跳能力声明未实现”。
  - Q97/Q131：更新为 14/15 已合并、独立验收 PASS；证据 `change-plan-mcp.md`、本报告。
  - Q100/Q140：更新为 18/19 已合并、独立验收 PASS（隔离夹具），原生读写均独立授权且写操作逐动作审批、无默认授权；真实平台交互未验证另记。
  - Q134/Q143：更新为 24 已合并、隔离夹具 PASS；真实 Keychain/平台交互 NOT VERIFIED。
  - Q150：删除“16 个扩展工具（未完成）”；改为 23 个目录独立名 + 既有 `mssh_command` = 24 个实际注册，预设 exact baseline 通过；Q218 仍未验证；修正 phase-06 报告中的 22/23 旧计数为 24（见 D6）。
  - Q148–Q153：更新为 23 已合并、独立验收 PASS；Q218 保持 NOT VERIFIED。
  - Q201：更新为“未达成（NOT MET）：语句 73.0%、行估算 74.6%（32685/43841），低于总体 85%；模块缺口：approval/vault/session/files/transfer/logsource/logwatch/sshx/cli/cluster”，证据 `evidence/cbcddb8/coverage-lines.txt`。
  - Q218：保持“未验证（NOT VERIFIED）”。
  - Q221/Q222/Q224：14d 独立验收结论“不通过（NOT READY）”，未满足条件 D1–D6；不能签收。
- `docs/tasks/progress.md`（14d）：登记“独立验收不通过；候选 cbcddb8；报告 `docs/reports/phase-14/independent-acceptance-cbcddb8.md`；缺陷 D1 P1、D2–D4 P2、D5–D6 P3；Q201 未达标、Q218/真实环境 NOT VERIFIED；最终候选待合入 12/13 与 08 收尾后复核”。
- `docs/plans/remaining-v1.md`：08.3e/08.3f、09–11、14–24 各行的“待验收”可更新为“独立验收功能 PASS（隔离夹具）/稳定性待 D2–D4 修复”；23 行注明 full 实际 24 注册（23 目录名 + mssh_command）；14d 行保持待最终候选签收。

---

**声明**：本报告仅基于候选 submission cbcddb8 的隔离夹具复验；未使用真实主机/凭据/个人配置，未修改实现代码与验收标准，未更新共享状态表，未推送远端。缺环境项均记 NOT VERIFIED，未伪造 PASS。
