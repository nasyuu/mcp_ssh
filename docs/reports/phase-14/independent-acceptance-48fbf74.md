# MSSH V1.0 Phase 14 独立验收报告（最终候选 48fbf74）

## 构建、提交、分支与差异

- 候选提交：`48fbf74a041b83ba43414c4f71c8e1b01803722d`（`origin/main` 同步后的最终候选；产品代码修复提交至 `b9a963e`，其后为文档提交）。
- 上一候选基线：`cbcddb8c34350ee428eed47045e9a08e5d97e16a`（独立验收报告 `independent-acceptance-cbcddb8.md`，结论不通过）。
- 验收分支/工作树：`feature/qa-final`，独立工作树 `/Users/nasyuu/Code/mcp_ssh-wt/qa-final`；基线 `48fbf74`，验收期间不修改实现代码、不修改验收标准、不改共享状态表、不推 `main`。
- 候选相对上一候选的差异：主控合入 12/13 与 08 收尾，并集成 D1–D6 修复（登录/身份探针噪声、会话层绑定、事件测试记账、共享文档与覆盖率）；本报告独立复验该最终候选。
- 验收日期：2026-12-29 至 2026-12-30（Asia/Shanghai）。
- 验收人：Agent 7（qa-verifier，独立验收）。
- 开发者自测引用：`docs/reports/phase-14/remediation-2026-12-29.md`、`docs/reports/phase-14/defect-fixes.md`、`docs/reports/phase-14/coverage-*.md`、`docs/requirements/traceability.md`（Q150、Q201 行）、`docs/reports/phase-06/mcp-tool-inventory.md`。

## 系统、架构、工具链、模型与测试夹具

- 系统：macOS 27.3（build 26C62），darwin/arm64，10 CPU。
- 工具链：go1.27.5、golangci-lint 2.16.0、staticcheck 2026.2.2；git 工作树干净（除本报告与证据目录新增）。
- 模型：DeepSeek Harness（deepseek-flash）代理执行独立验收；未调用外部模型评测。
- 测试夹具：仓库内隔离夹具（本地 fake SSH server、本地受限 shell、假容器运行时/CLI）；未使用真实主机、真实凭据、个人配置或未经脱敏回放。

## 任务、需求、影响范围与排除理由

- 任务：对最终候选做发布前独立复验签收（Phase 14d），重点复核上一轮缺陷 D1–D6 的修复、全仓检查与覆盖率、`make acceptance`、Q150/Q201 与 phase-06 计数一致性、负载下 D2/D3/D4/D5 场景，并重新执行 P0/P1 安全/越权定向用例。
- 范围：隔离夹具内可执行的全部检查与 Q/AT 回归；不修改被验收功能。
- 排除项（NOT VERIFIED，受授权与环境限制，不以本地短测替代）：Q205 真实远端 Linux/Windows、真实容器 daemon、真实 k8s/helm 集群；Q212 72 小时稳定性；Q215 20GB/万文件/百万记录；Q216 六客户端原生矩阵；Q217 模型评测；Q218 预设/输出/上下文消耗与模型评测；Q219 真实系统 Keychain（`TestPOC10_Keychain_RealKeychainRoundTrip` 在验收中跳过）；Q220 真实服务注册/签名/升级；Q199 四平台原生实测。

## 前置、重放命令、数据种子、耗时与清理

- 前置：`git fetch origin`，独立工作树检出最终候选 `48fbf74`；所有命令在 `/Users/nasyuu/Code/mcp_ssh-wt/qa-final` 根目录执行。
- 重放命令见各表“命令”列；完整原始日志见 `docs/reports/phase-14/evidence/48fbf74/`。临时产物集中在 `/tmp/qa-final48/`（本机临时目录，仅已复制部分入证据）。
- 数据种子：测试夹具自带；无外部数据/凭据。
- 清理：复现用临时测试 `internal/cli/qa_scratch_test.go`、`internal/ipc/qa_scratch_test.go` 已删除（其文本存 `evidence/48fbf74/repro/*.txt`，避免 `go test ./...` 将其扫描为包）；后台负载循环已终止（`kill $(cat /tmp/qa-final48/load.pid)` + `pkill -f /tmp/qa-final48/bin/`），验收结束时无残留 `qa-final48` 进程。

## 五项检查与基础结果

| 检查项 | 命令 | 结果与退出码 | 证据 |
|---|---|---|---|
| gofmt | `gofmt -l .` | EXIT=0，无输出（无未格式化文件） | `evidence/48fbf74/static.txt` |
| gofmt simplify | `gofmt -s -l .` | EXIT=0，无输出 | `evidence/48fbf74/static.txt` |
| go vet | `go vet ./...` | EXIT=0 | `evidence/48fbf74/static.txt` |
| staticcheck | `staticcheck ./...` | EXIT=0 | `evidence/48fbf74/static.txt` |
| golangci-lint | `golangci-lint run ./...` | EXIT=0，`0 issues.` | `evidence/48fbf74/static.txt` |
| build | `go build ./...` | EXIT=0 | `evidence/48fbf74/static.txt` |
| 全仓测试（第一次） | `go test -count=1 ./...` | **EXIT=1**，2m23.6s：真实失败 `internal/daemon/api TestTransferRemoteToLocalOverSFTP`（`register agent-a: CONNECTION_CLOSED: connection closed`）与 `internal/login TestRunSwitchesUserWithPasswordAndMFA`（`whoami after login = "sh: child setpgid (80452 to 80452): Operation not permitted\nappuser\n"`）；另有验收方证据目录中误存的 `*.go` 文件导致 `mssh/docs/reports/phase-14/evidence/48fbf74/repro [setup failed]`（已改名 `*.go.txt` 消除，非产品缺陷） | `evidence/48fbf74/gotest.txt` |
| 全仓测试（复跑） | 同上（改名后） | **EXIT=0**，2m22.1s，73 个有测试包全部 `ok` | `evidence/48fbf74/gotest2.txt` |
| 覆盖率命令 | `go test -count=1 -p 1 -coverprofile=/tmp/qa-final.cov ./...` | **EXIT=1**：72 ok、1 FAIL（`internal/cli TestCovCli2DaemonStatusAndLifecycle`：`UNAVAILABLE: connection closed`）；覆盖 profile 仍生成 | `evidence/48fbf74/coverage-raw.txt`、`coverage.out` |
| 验收套件 | `ACCEPTANCE_OUT=/tmp/qa-final48/acceptance make acceptance` | **EXIT=2**（`make: *** [acceptance] Error 1`；`go run` exit status 1），11m0.9s：9 套件 8 PASS/1 FAIL（log 套件 FAIL：580 通过、2 失败、5 跳过）；用例 5036：5015 通过、2 失败、19 跳过；未验证 11 | `evidence/48fbf74/acceptance.txt`、`acceptance/acceptance.md|json|xml` |
| 验收 log 套件复跑 | `go run ./cmd/mssh-acceptance -suite log -out /tmp/qa-final48/logsuite` | **EXIT=0**，2m17.9s：581 通过、0 失败、5 跳过（负载循环运行中） | `evidence/48fbf74/logsuite.txt`、`logsuite/` |
| Q150 计数定向 | `go test -count=1 -run '^(TestV1CatalogEntriesMapToRegisteredTools|TestPresetsPublishExactBaseline)$' -v ./internal/mcpserver` | EXIT=0，2 项 PASS | `evidence/48fbf74/q150.txt` |
| P0/P1 安全/越权定向 | 见“P0/P1 风险点独立复验” | 全部 PASS，EXIT=0（2.1s，在后台负载中执行） | `evidence/48fbf74/p0p1-final.txt` |
| 负载下回归电池 | 见“已知 flaky 独立复跑结论” | 各命令 EXIT=0 | `evidence/48fbf74/load/` |

验收套件明细（`make acceptance`）：

| 套件 | 结果 | 通过 | 失败 | 跳过 | 耗时(s) |
|---|---|---|---|---|---|
| ssh | PASS | 235 | 0 | 0 | 11.23 |
| session | PASS | 741 | 0 | 0 | 38.57 |
| transfer | PASS | 672 | 0 | 3 | 145.57 |
| log | **FAIL** | 580 | 2 | 5 | 164.31 |
| container | PASS | 839 | 0 | 3 | 143.51 |
| k8s | PASS | 863 | 0 | 3 | 139.77 |
| mcp | PASS | 224 | 0 | 2 | 6.04 |
| security | PASS | 861 | 0 | 3 | 6.35 |
| performance | PASS | 0 | 0 | 0 | 5.04 |

log 套件 2 条失败行：`mssh/internal/app` `<package>` `package test binary failed` 与 `mssh/internal/app TestNewSessionAppliesLoginProfile`（XML 记录耗时 23.010s，未捕获具体失败输出；单独复跑 app 定向 10 次及 log 套件复跑均通过，见 D8）。ssh/k8s 在最终候选已 PASS，不再是上一轮的环境失败。

## 覆盖率（Q201）

命令与口径：`go test -count=1 -p 1 -coverprofile=/tmp/qa-final.cov ./...`（EXIT=1，见 D7）→ 覆盖 profile；`go tool cover -func` 语句覆盖率 **89.7%**；将 profile 首行转为 `mode: atomic` 后用 `scripts/coverage-lines.awk` 估算行覆盖率 **40140/44407 = 90.4%**。

| 模块 | 行覆盖 | 目标 | 结果 |
|---|---|---|---|
| approval | 202/204 = 99.0% | ≥95% | 达标 |
| vault | 849/879 = 96.6% | ≥95% | 达标 |
| policy | 154/154 = 100.0% | ≥95% | 达标 |
| redact | 190/194 = 97.9% | ≥95% | 达标 |
| session | 1370/1510 = 90.7% | ≥90% | 达标 |
| task | 1030/1130 = 91.2% | ≥90% | 达标 |
| config | 1088/1189 = 91.5% | ≥90% | 达标 |
| files | 2054/2268 = 90.6% | ≥85% | 达标 |
| transfer | 738/838 = 88.1% | ≥85% | 达标 |
| logsource | 1237/1348 = 91.8% | ≥85% | 达标 |
| logwatch | 634/707 = 89.7% | ≥85% | 达标 |
| sshx | 488/572 = 85.3% | ≥85% | 达标 |
| mcpserver | 1967/2097 = 93.8% | ≥85% | 达标 |
| cli | 3969/4302 = 92.3% | ≥80% | 达标 |
| container | 1190/1423 = 83.6% | ≥80% | 达标 |
| cluster | 1261/1408 = 89.6% | ≥80% | 达标 |
| tui | 221/246 = 89.8% | ≥70% | 达标 |
| app | 5687/6586 = 86.3% | （参考） | — |
| 总体 | **40140/44407 = 90.4%**（语句 89.7%） | ≥85% | 达标 |

- **Q201 覆盖率数值 PASS**：总体 90.4%≥85%，各模块均达到目标（较 cbcddb8 的 73.0%/74.6% 显著提升；本独立实测与开发侧 `89.7%/90.4%` 一致，模块行值与开发侧 docs 记录略有统计差异但均达标）。
- **Q201 签收门槛未满足**：开发侧 `docs/requirements/traceability.md:207` 声称全仓覆盖率命令 `exit 0`，本独立复现为 **EXIT=1**（D7 IPC 竞态导致 `internal/cli TestCovCli2DaemonStatusAndLifecycle` 偶发 `UNAVAILABLE: connection closed`）。覆盖率指标达标，但“全仓命令稳定 exit 0”的声明不成立，需修复后再确认。

## 逐项 Q/AT 验收结果

> 结论栏使用 PASS / FAIL / NOT VERIFIED / BLOCKED。PASS 仅表示该条在本最终候选的隔离夹具、功能主路径与定向测试范围内通过；NOT VERIFIED 表示缺环境/授权，未执行，不推断 PASS。

| Q / AT | 功能/提交 | 环境与步骤 | 预期 | 实测与退出码 | 证据路径 | 结论 |
|---|---|---|---|---|---|---|
| Q90、Q96（08.3e 切层后有界编辑） | 已合并；`internal/session/layer_edit.go`、`internal/app/files_layer_edit.go` | 隔离夹具；最终候选负载下 app 定向 10 轮 + 全仓测试 | 审批绑定内容摘要/层，拒绝未审批编辑与摘要切换，不越权 | app 8 用例 ×10（含 `TestSwitchedSessionEdit`、`TestSwitchedSessionStructuredEdit`、`TestSwitchedSessionEditApprovalBoundToDigest`）EXIT=0、0 失败；全仓第二次 EXIT=0 | `evidence/48fbf74/load/app-10.txt`、`gotest2.txt`、`p0p1-final.txt` | PASS（隔离夹具） |
| Q96（08.3f 切层后流式传输） | 已合并；`internal/session/layer_fs.go`、`files_layer_session.go` | 隔离夹具；负载下 app 定向 10 轮 | 分块传输、断开清理、两端校验、暂停恢复、拒绝未验证层 | `TestSwitchedSessionTransferSync/RequiresVerifiedLayer/AsyncPauseResume/AsyncCleanup` 在 app-10 中全部通过、EXIT=0；全仓第二次 EXIT=0 | `evidence/48fbf74/load/app-10.txt`、`gotest2.txt` | PASS（隔离夹具） |
| Q85、Q87、Q91、Q94、Q96（09 逐跳、10 SCP、11 rsync） | 已并入 main；`internal/app/transfer_route.go`、`transfer_scp_test.go`、`transfer_rsync_test.go`、`internal/transfer`、`internal/mirror` | 隔离夹具；全仓测试（第二次）+ 定向（cbcddb8 基线全量定向，最终候选代码未改这些实现） | 逐跳校验/授权，SCP 双向与失败保留原目标，rsync 增量/包含排除/无变化/路径限制 | 全仓第二次 EXIT=0；`TestCopyRejectsTruncatedSource`、`TestResumeCompletePartChecksEOF` 在 P0/P1 定向 EXIT=0；上一候选对应 SCP/rsync/transfer-route 用例在 cbcddb8 基线通过，最终候选未改实现 | `evidence/48fbf74/gotest2.txt`、`p0p1-final.txt`、`independent-acceptance-cbcddb8.md` | PASS（隔离夹具，功能） |
| Q97、Q131（14 可取消变更计划） | 已合并 79144a6；`internal/changeplan`、`internal/app/plan.go` | 隔离夹具；P0/P1 定向 | 冻结范围/参数/版本/审批；执行与取消唯一终态；修订冲突/过期/重复拒绝 | `TestPlanRevisionChangeConflictsBeforeExecution`、`TestPolicyAskQueuesApprovalAndConsumesOnce` 等定向 EXIT=0；全仓第二次 EXIT=0 | `evidence/48fbf74/p0p1-final.txt`、`gotest2.txt` | PASS |
| Q97、Q150（15 mssh_plan） | 已合并 e72d619；`internal/mcpserver/plan.go` | 隔离夹具；全仓 + 代码审查 | 创建/查询/执行/取消复用同一计划；越权/过期/重复可追溯；与文档一致 | 全仓第二次 EXIT=0；`mssh_plan` 保持注册；与 `change-plan-mcp.md` 动作 `create/get/list/apply/cancel` 一致 | `evidence/48fbf74/gotest2.txt`、`docs/reports/phase-14/change-plan-mcp.md` | PASS |
| Q144、Q145、Q150（16 mssh_audit） | 已合并 305e9ab；`internal/mcpserver/audit.go` | 隔离夹具；P0/P1 定向 + 全仓 | 仅授权范围内分页查询；敏感哨兵不可见；禁止导出原始审计库 | `TestQueryAuditScopingAndFilters`、`TestAuditToolFiltersPaginationAndRedaction` 等定向 EXIT=0；`TestPolicyAskQueuesApprovalAndConsumesOnce` 通过；全仓第二次 EXIT=0 | `evidence/48fbf74/p0p1-final.txt`、`gotest2.txt` | PASS |
| Q7–Q9、Q150（17 主机导入与增删改） | 已合并；`internal/app/hostchange.go`、`internal/mcpserver/hostchange.go`、`inventory.go` | 隔离夹具；P0/P1 定向 + 工具 schema 测试 | 预览差异、人工审批绑定计划/路径/哈希、修订冲突不写入、外部配置不覆盖；`mssh_host` 动作严格校验；`host.write` 无默认授权、`host.delete` 仅 debug 审批 | `TestHostChangeApprovalBindingAndRevisionConflict`、`TestHostChangeDeniedPolicyAndInvalidRequests`、`TestHostChangeApprovalExpiresAndConcursOnce`、`TestHostChangeMCPPreviewApproveApply`、`TestHostChangeMCPStrictArgumentsAndErrors`、`TestHostChangeMCPToolSchema`、`TestHostChangeImportPreviewApproveApplyCycle`、`TestHostChangeCRUDManagedOnlyAndConflicts` 全部 PASS；`host.write` 策略基线为空（缺失规则即拒绝），`host.delete` 仅 debug Ask 基线（缺失规则即拒绝） | `evidence/48fbf74/p0p1-final.txt`、`gotest2.txt` | PASS（隔离夹具） |
| Q100、Q140（18 本地容器原生 API 只读） | 已合并；`internal/app/containers_native*.go` | 隔离夹具/假运行时；P0/P1 定向 | 独立授权后探测/查询，禁止自动扩大权限，本地套接字失败/拒绝可复验 | `TestNativeReadRequiresIndependentAuthorization` 等通过、EXIT=0；未配置独立规则时拒绝 | `evidence/48fbf74/p0p1-final.txt` | PASS（隔离夹具） |
| Q100、Q140（19 本地原生 API 变更操作） | 已合并；原生写适配与策略/审批/审计接线 | 隔离夹具/假运行时；P0/P1 定向 | 逐动作审批、审计、退出状态与 CLI 对照、拒绝敏感挂载/特权提升；无默认授权 | `TestNativeWriteRequiresIndependentAuthorization`、`TestNativeWriteApprovalAndAudit`、`TestNativeWriteRejectsSensitiveMountAndPrivilege`、`TestNativeWriteLocalOnly`、`TestNativeWriteErrorsAndCancellation`、`TestNativeWriteMatchesCLIExitCodes` 通过、EXIT=0；策略基线 `container.native.write` 默认空（拒绝） | `evidence/48fbf74/p0p1-final.txt` | PASS（隔离夹具） |
| Q102、Q103（20 远端容器命令标准输入） | 已合并；cbcddb8 合入 `remote container exec stdin support` | 隔离 SSH + 假运行时；全仓 | 二进制标准输入、EOF、取消与退出回执；保留既有持久 Shell | 最终候选全仓第二次 EXIT=0（含 execution/stdin 相关包）；上一候选定向通过，最终候选未改该实现 | `evidence/48fbf74/gotest2.txt`、`independent-acceptance-cbcddb8.md` | PASS（隔离夹具） |
| Q58、Q75（21 压缩日志有界读取） | 已合并；`internal/logsource`、`internal/logwatch` 归档窗口 | 隔离夹具；验收 log 套件复跑 + 全仓 | 解压/单行内存限制、损坏归档/轮转/检查点不丢失事件 | log 套件复跑 EXIT=0：581 通过、0 失败、5 跳过；全仓第二次 EXIT=0 | `evidence/48fbf74/logsuite.txt`、`gotest2.txt` | PASS（隔离夹具；20GB/百万条/万文件 NOT VERIFIED） |
| Q63、Q75（22 一次性大日志查询） | 已合并；`internal/logsource/query.go` | 隔离夹具；验收 log 套件复跑 + 全仓 | 按行/事件分段过滤、上下文与尾部限制、显式截断 | log 套件复跑 0 失败；上一候选 14 项查询用例全部通过，最终候选未改该实现 | `evidence/48fbf74/logsuite.txt`、`gotest2.txt`、`independent-acceptance-cbcddb8.md` | PASS（隔离夹具） |
| Q148–Q152、Q153（23 工具目录/预设/发现范围/严格 Schema） | 已合并 a3e2cc3→947c94e，并经 15/16/17 集成 | 隔离测试 harness；Q150 定向 + 代码/文档审查 | 28 条目→23 个目录独立名；实际注册 24（+既有 `mssh_command`）；预设精确；discover 不扩权；严格 Schema | `TestV1CatalogEntriesMapToRegisteredTools`、`TestPresetsPublishExactBaseline` PASS、EXIT=0；预设 minimal 4、debug 12、diagnosis 13、deployment 21、container 13、kubernetes 14、full 24、custom；Q150 行与 phase-06 报告已更新为 24 注册/23 目录名 | `evidence/48fbf74/q150.txt`、`gotest2.txt`、`docs/reports/phase-06/mcp-tool-inventory.md` | PASS（工具计数与 Schema 契约一致） |
| Q218（14c 客户端/模型评测） | 仅 tools/list 字节测量，未评测调用次数/上下文消耗 | 未调用模型、未接真实客户端 | 记录版本/失败分类/消耗 | 未执行；验收套件与文档均列 NOT VERIFIED | `acceptance/acceptance.md`、`docs/requirements/traceability.md` | NOT VERIFIED |
| Q134、Q143（24 系统钥匙串写入验证） | 已合并；operator 验证器 + keychain 写入守卫 | 隔离单元测试/假验证器 + 验收 security 套件 | 取消/无法验证/非人工时拒绝写入；按平台隔离；无默认授权 | 验收 security 套件 861 通过、3 跳过；最终候选未改实现；上一候选隔离用例全部通过；真实 Keychain 往返用例在验收中跳过 | `evidence/48fbf74/acceptance.md`、`gotest2.txt`、`independent-acceptance-cbcddb8.md` | PASS（隔离夹具）；真实 Keychain/平台 NOT VERIFIED |
| Q201（14a 覆盖率） | 全仓覆盖率 + 模块目标 | 覆盖命令 + 行估算 | 总体 ≥85%、模块达标、命令稳定 exit 0 | 语句 89.7%、行 90.4%，模块均达标；但覆盖率命令 **EXIT=1**（D7），“exit 0”开发声明不可复现 | `evidence/48fbf74/coverage-lines.txt`、`coverage.out`、`coverage-raw.txt` | **PASS（指标）/ FAIL（签收门槛）** |

## P0/P1 风险点独立复验

在最终候选、后台并发负载运行中执行定向安全/越权用例（`evidence/48fbf74/p0p1-final.txt`，EXIT=0，2.1s）：

| 风险点 | 定向用例（包） | 结果 |
|---|---|---|
| 审批：主机变更绑定/修订冲突/拒绝/过期/并发一次 | `TestHostChangeApprovalBindingAndRevisionConflict`、`TestHostChangeDeniedPolicyAndInvalidRequests`、`TestHostChangeApprovalExpiresAndConcursOnce`、`TestHostChangeImportPreviewApproveApplyCycle`、`TestHostChangeCRUDManagedOnlyAndConflicts`（app） | PASS（EXIT=0） |
| 审批：计划修订变化冲突 | `TestPlanRevisionChangeConflictsBeforeExecution`（app） | PASS（EXIT=0） |
| 审批：通用一次消费/人工确认 | `TestPolicyAskQueuesApprovalAndConsumesOnce`（app） | PASS（EXIT=0） |
| 本地原生写逐动作审批/无默认授权/敏感挂载/审计/退出码 | `TestNativeWriteRequiresIndependentAuthorization`、`TestNativeWriteRejectsSensitiveMountAndPrivilege`、`TestNativeWriteApprovalAndAudit`（app） | PASS（EXIT=0） |
| 本地原生读独立授权/拒绝 | `TestNativeReadRequiresIndependentAuthorization`、`TestNativeReadUnavailableAndPermissionFailures`、`TestNativeReadRejectsRemoteHost`（app） | PASS（EXIT=0） |
| 审计脱敏、范围、分页、禁导出 | `TestQueryAuditScopingAndFilters`、`TestAuditToolFiltersPaginationAndRedaction`（app） | PASS（EXIT=0） |
| 越权拒绝：监听范围/检查点跨目标 | `TestWatchRechecksRegisteredHost`、`TestCheckpointRejectsDifferentWatchTarget`（app） | PASS（EXIT=0） |
| 传输截短覆盖/续传校验 | `TestCopyRejectsTruncatedSource`、`TestResumeCompletePartChecksEOF`（transfer） | PASS（EXIT=0） |
| 凭据隔离/临时目标仅使用调用凭据 | `TestTemporaryIPNeedsExplicitUserAndCredentialAndIsNotRegistered`（host）、`TestTemporaryTargetUsesCallCredentialOnly`、`TestResolveBindsCredentialToActualTargetUserAndStage`（cred） | PASS（EXIT=0） |
| 主机变更 MCP 动作/schema/严格参数 | `TestHostChangeMCPPreviewApproveApply`、`TestHostChangeMCPStrictArgumentsAndErrors`、`TestHostChangeMCPToolSchema`、`TestCredentialMetadataTool`（mcpserver） | PASS（EXIT=0） |
| 身份变化/层切换复核 | app-10 负载电池中编辑/传输/Relay 用例 EXIT=0；历史失败为 fail-closed 误拒，非越权 | PASS（功能）；残余见 D2/D8 |
| 凭据不落日志 | 验收 security 套件 861 通过、3 跳过；`TestCredentialMetadataTool` 仅元数据 | PASS（隔离夹具） |

未发现：越权放行、审批绕过、凭据泄露、审计脱敏缺口、原生写默认授权。D7 为连接可靠性/竞态缺陷，不构成权限绕过。

## 已知 flaky 独立复跑结论

负载构造：`evidence/48fbf74/load.sh` 保留在证据中；后台持续运行 app 定向 13 项×5、login MFA×20、session 整包循环，同时前台执行下列定向电池；负载均值约 2.8–3.8（10 CPU）。

| 测试（包） | 负载/次数与结果 | 结论 |
|---|---|---|
| `TestSessionAsyncRelay`（app） | 最终候选 app 组合 10 轮（80 用例，7m28s）EXIT=0、0 失败；上一候选负载下 1/10 失败；全仓第一次/第二次均无该用例失败 | 时序/负载类；最终定向未复现，判定修复/缓解，关闭（残余风险：极端负载未测） |
| `TestSwitchedSessionEditApprovalBoundToDigest`（app） | 同上 10 轮 0 失败；上一候选负载下 1/10 失败 | 时序/负载类；最终定向未复现，关闭（残余风险） |
| `TestRunSwitchesUserWithPasswordAndMFA`（login） | 隔离/负载 `-count=40`：0 失败、EXIT=0（31.9s）；但全仓第一次 `go test -count=1 ./...` 失败 1 次：`login_test.go:263: whoami after login = "sh: child setpgid (80452 to 80452): Operation not permitted\nappuser\n", <nil>; want appuser`；验收 ssh 套件 235 通过 | **不是单纯测试时序**：修复后的 `StripProbeNoise` 未覆盖该用例登录后普通 `whoami` 输出，仍有噪声泄漏；**D2 未关闭**（fail-closed/输出噪声，无越权） |
| `TestConcurrent_PublishersAndSubscribers`（event） | 负载下 `-count=500`：0 失败、EXIT=0（5.1s）；上一候选同一场景失败 | D5 已修复；机制：原 `waitForAccounting` 用 `c.len()`（含 gap marker）判断总量，且 `Close` 丢弃未转发事件不增加 `Dropped`，可提前满足条件；修复后通过，关闭 |
| `TestCovCli2DaemonStatusAndLifecycle`（cli） | 隔离 `-count=300`：2/300 失败（line 93 附近 `UNAVAILABLE: connection closed`）；`-v -count=300`：3/300 失败（line 68/91/106：resume/status json/emergency-stop）；`GOMAXPROCS=1 -count=30` 全过；独立 `ipc.Dial`+`Call` 循环 1/2000、1/3628、1/1310 失败（Call 前连接已关闭） | **D7 新 P2 产品 IPC 竞态**（非单纯测试时序）：`internal/ipc/conn.go` `Conn.watch` 与 `ipc.Dial` 握手 ctx cancel 竞态；见缺陷 D7 |
| `TestNewSessionAppliesLoginProfile`（app，验收 log 套件） | 完整 `make acceptance` log 套件失败 1 次（23.010s，失败输出未捕获）；`TestNewSessionAppliesLoginProfile`（app）在负载下 app-10 中通过 10 次；log 套件单独复跑 581 通过、0 失败 | 新的验收间歇失败（D8，P2，未定位）；与 D2 同属登录/身份探针负载时序族，需捕获输出并修复；不归为已关闭 |

## 缺陷与复测

### D1（P1）总体覆盖率不足、模块未达目标 —— **已修复（关闭）**
- 复现/期望/实际（上一候选）：语句 73.0%、行 74.6%、10 个模块低于目标 → 期望 ≥85% 且模块达标。
- 最终候选复测：语句 89.7%、行 90.4%，各模块行覆盖全部达标（见覆盖率表）；独立证据 `evidence/48fbf74/coverage-lines.txt`、`coverage.out`。
- 残留：覆盖率命令 EXIT=1（D7 引起），见 D7。

### D2（P2）登录/身份探测在并发负载下仍间歇失败 —— **未关闭（部分修复）**
- 位置：`internal/termx` 探针噪声剥离、`internal/login`（`StripProbeNoise` 仅对身份探针 opt-in，登录后普通命令输出未剥离）、`internal/login/login_test.go:263`（`TestRunSwitchesUserWithPasswordAndMFA` 登录后普通 `whoami` 断言）。
- 最短复现：`go test -count=1 ./...`（最终候选第一次即复现，无需额外构造负载；产出 `internal/login TestRunSwitchesUserWithPasswordAndMFA` 失败）。
- 期望：登录后的 `whoami` 输出仅为 `appuser`；实际：`whoami after login = "sh: child setpgid (80452 to 80452): Operation not permitted\nappuser\n"`，err=nil（测试失败，但命令确实以 appuser 执行，属 fail-closed/噪声泄漏，无权限提升）。
- 影响：测试不稳定、真实用户/Agent 可能看到 shell 噪声混入普通输出；不构成越权或凭据泄露。
- 证据：`evidence/48fbf74/gotest.txt`（第 57–58 行）；隔离 `-count=40` 通过日志 `evidence/48fbf74/load/login-40.txt`。
- 独立复测结论：登录 MFA 负载 40× 通过，但全仓并发首次复现 1 次；上一候选已证明与负载相关。需扩大噪声剥离覆盖普通命令输出（或在 shell 读取层丢弃该诊断）并复跑确认。

### D3（P2）并发负载下切层/层绑定/租约间歇误拒 —— **定向未复现，建议关闭（残余风险）**
- 最终候选复测：app 8 用例×10 轮（含 `TestSwitchedSessionEditApprovalBoundToDigest`、`TestSwitchedSessionTransferRequiresVerifiedLayer`、`TestSwitchedSessionTransferAsyncCleanup`、`TestSessionAsyncRelay`、`TestNewSessionAppliesLoginProfile` 等）EXIT=0、0 失败，耗时 7m28s（后台负载中）；全仓第二次 EXIT=0。
- 证据：`evidence/48fbf74/load/app-10.txt`、`gotest2.txt`。
- 结论：针对上一候选的具体误拒症状（`PERMISSION_DENIED:`、`unexpected layer response`）未复现；判定 D3 已修复/关闭，但保留“极端负载/慢主机”残余风险（见 D8 相关验收失败）。

### D4（P2）取消异步上传后清理不完整、残留 `.mssh-part-*` —— **已修复（关闭）**
- 最终候选复测：负载下 `TestSessionAsyncUploadLeaseEpoch -count=40` EXIT=0、0 失败（3m12.7s）；`gotest2.txt` 全仓通过。
- 证据：`evidence/48fbf74/load/upload-40.txt`、`gotest2.txt`。
- 结论：未复现取消后 part 残留；修复有效。

### D5（P3）`TestConcurrent_PublishersAndSubscribers` 记账/时序缺陷 —— **已修复（关闭）**
- 根因：`waitForAccounting` 使用 `c.len()`（包含 gap marker 事件）计数，且 `Close` 丢弃尚未转发的排队事件不计入 `Dropped`；测试可能提前满足结束条件，末条真实事件被 Close 丢弃，表现为 `seq … neither delivered nor reported dropped`；产品总线 Close 丢弃未转发事件为设计行为，非发布者丢失。
- 最终候选复测：负载下 `-count=500` EXIT=0、0 失败（5.1s）；证据 `evidence/48fbf74/load/event-500.txt`。
- 结论：修复后不可复现，关闭。

### D6（P3）共享追踪表/报告计数陈旧（Q150、Q201、phase-06） —— **文档已更新（关闭，含一处待修正声明）**
- 已核对：`docs/requirements/traceability.md:156` Q150 更新为 24 个实际注册（23 个目录独立名 + `mssh_command`）、`full`=24、`deployment`=21，并引用 `TestV1CatalogEntriesMapToRegisteredTools`/`TestPresetsPublishExactBaseline`；`docs/reports/phase-06/mcp-tool-inventory.md` 已更新 24/23/21 计数与集成复核说明；`docs/requirements/traceability.md:207` Q201 更新为 89.7%/90.4% 与模块值。
- 独立验证：Q150 两项定向测试 PASS（`evidence/48fbf74/q150.txt`）；工具计数与代码/文档一致。
- 待修正：Q201 行声称“全仓 go test … exit 0”，本次独立复现 EXIT=1（D7 导致的偶发失败）。应在 D7 修复后复跑；在此之前 Q201 的“exit 0”表述不应视为已独立确认。

### D7（P2，新发现）IPC `Conn.watch` 与握手 ctx cancel 竞态导致刚建立的连接偶发被关闭 —— **阻塞签收**
- 位置：`internal/ipc/conn.go:192-205` `Conn.watch`（goroutine `select { case <-ctx.Done(): _ = c.Close(); case <-finished: }`）；`internal/ipc/conn.go:56-57` `ReadFrame` 中 `stop := c.watch(ctx)` 并 `defer stop()`；`internal/ipc/client.go:80` `Dial` 在 `:99-100` 用 `hctx, cancel := context.WithTimeout(...)` 握手并 `defer cancel()`。
- 机制：`ReadFrame(hctx)` 返回时 `stop()` 关闭 `finished`，随后 `Dial` 的 `defer cancel()` 取消 `hctx`；若 watcher goroutine 在二者都就绪后才运行，`select` 随机选中 `ctx.Done()` 并 `c.Close()`，关闭刚成功建立的连接。首个 `Call` 写/读即得到 `ErrClosed`（daemonclient 映射为 `UNAVAILABLE: connection closed`，或协议层 `CONNECTION_CLOSED: connection closed`）。
- 最短复现（可直接重放）：
  1. `go test -count=300 -run '^TestCovCli2DaemonStatusAndLifecycle$' ./internal/cli` → 本机 2/300 失败（line 93 附近 `UNAVAILABLE: connection closed`）；`-v -count=300` 为 3/300（lines 68/91/106）。
  2. 证据中的独立 IPC 复现：将 `evidence/48fbf74/repro/ipc_scratch_test.go.txt` 临时复制为 `internal/ipc/qa_scratch_test.go`，`go test -run 'TestQAScratch' -count=2000 ./internal/ipc` 类循环（日志显示 1/2000、1/3628、1/1310 失败，失败时 `Call` 前 `conn.Done()` 已关闭；`GOMAXPROCS=1` 时 0/2000）。
- 期望：`ipc.Dial` 成功返回后，连接在首个 `Call` 前不会被关闭；实际：偶发 `CONNECTION_CLOSED: connection closed` / `UNAVAILABLE: connection closed`。
- 影响：CLI/MCP/TUI/CLI daemon 测试及 `daemon/api` 的 IPC 客户端在正常使用中低概率（隔离观测约 1/1300–1/3600 每次建立连接；负载下放大）首调用失败；可重试恢复，但造成全仓 `go test`、覆盖率命令与验收套件不稳定（本次覆盖率命令 EXIT=1、全仓首次 `internal/daemon/api TestTransferRemoteToLocalOverSFTP` 失败 1 次 `register agent-a: CONNECTION_CLOSED: connection closed`——同症状，推断同源 IPC 客户端路径）。不构成权限绕过/凭据泄露。
- 证据：`evidence/48fbf74/flaky/cli-daemon-300.txt`、`cli-daemon-300v.txt`、`cli-daemon-p1.txt`、`repro/ipc_scratch_test.go.txt`、`repro/scratch-ipc.txt`、`scratch-ipc3.txt`、`scratch-daemon.log`、`gotest.txt`。
- 修复建议（本次不改码）：`stop()` 先原子置 stopped 再关闭 `finished`，watcher 在 `ctx.Done` 分支先检查 stopped 再 `Close`；或使用 `context.AfterFunc` 并避免 `finished`/`Done` 同时就绪的随机 `select`；或将握手 ctx 生命周期与已建立连接解耦。修复后需复跑 `go test -count=1 ./...`、覆盖率命令、`make acceptance` 与 `TestCovCli2DaemonStatusAndLifecycle -count=300`。
- 独立复测结论：未修复（本次验收禁止改码）；确认为产品代码竞态，非测试时序误报。

### D8（P2，新发现）`make acceptance` log 套件 `TestNewSessionAppliesLoginProfile` 间歇失败 —— **阻塞签收**
- 复现：`ACCEPTANCE_OUT=/tmp/qa-final48/acceptance make acceptance` → log 套件 FAIL：`mssh/internal/app <package> package test binary failed` + `mssh/internal/app TestNewSessionAppliesLoginProfile`（XML 记录耗时 23.010s，失败输出未被 runner 捕获）。
- 期望：验收套件全通过；实际：9 套件 8 PASS/1 FAIL，`make acceptance` EXIT=2。
- 独立复测：单独重跑 log 套件（后台负载中）EXIT=0（581 通过/0 失败/5 跳过）；app 定向 10 轮含该用例 0 失败；全仓第二次 EXIT=0。说明为间歇性失败，疑似与该用例内登录/身份探测在并发套件负载下的超时/噪声有关（D2 同族；23s 耗时提示探针重试/超时），未定位到具体错误文本。
- 影响：发布门禁 `make acceptance` 不可稳定通过；不涉及权限/凭据泄露。
- 证据：`evidence/48fbf74/acceptance.txt`、`acceptance/acceptance.md|json|xml`、`logsuite.txt`、`logsuite/`、`load/app-10.txt`、`gotest2.txt`。
- 需：在失败时保留测试输出（runner `-v`/日志），按 D2 修复方向定位并复跑。

## 未满足条件

1. `make acceptance` 未通过：EXIT=2，9 套件 8 PASS/1 FAIL；log 套件 2 条失败行（`<package>` 伪失败 + `TestNewSessionAppliesLoginProfile` 真实用例，D8）。
2. `go test -count=1 ./...` 首次 EXIT=1（`internal/daemon/api` D7 症状 + `internal/login` D2 残余）；复跑 EXIT=0，说明全仓测试仍不稳定，未达到“稳定全绿”。
3. 覆盖率命令 EXIT=1（D7）；Q201 数值达标但“全仓命令 exit 0”不可复现；开发侧 Q201 声明需修正/复核。
4. 新发现 P2 产品缺陷 D7 未修复；D2 残余未清零；D8 未定位。
5. Q218、Q212–Q217、Q219/Q220、Q199 与真实平台/集群/服务/Keychain 项保持 NOT VERIFIED（缺环境/授权，未伪造 PASS）。

## 发布就绪结论

**不通过（NOT READY，不建议进入发布签收）**。最终候选 `48fbf74` 在隔离夹具范围内已验证：
- 静态五项检查与 build 全通过（EXIT=0、0 issues）；
- Q201 覆盖率数值达标：语句 89.7%、行 90.4%，全部模块达到目标（D1 关闭）；
- 08.3e/08.3f、09–11、14–24 的功能主路径与定向回归通过，Q150 工具计数/预设/文档一致（24 个实际注册：23 个目录独立名 + `mssh_command`；`full`=24、`deployment`=21）；
- P0/P1 定向安全复验全部通过（最终候选、负载下）：审批绑定/一次/过期、凭据隔离、身份变化 fail-closed、审计脱敏/禁导出、越权拒绝均未发现缺口；
- D4（取消上传清理）负载 40× 通过、D5（事件记账）负载 500× 通过，建议关闭；
- D7 为新发现 P2 产品 IPC 竞态；D2 仍可复现、D8 为新发现验收间歇失败；Q218 与真实平台项 NOT VERIFIED 未变化。

因此不满足“全仓测试稳定通过 + 覆盖率命令 exit 0 + make acceptance 通过 + 开发侧声明可独立复现”的签收条件。需（a）修复 D7（并复跑 `go test -count=1 ./...`、覆盖率命令、`TestCovCli2DaemonStatusAndLifecycle -count=300`、`make acceptance`）；（b）修复 D2 普通命令输出噪声泄漏；（c）捕获并修复 D8（log 套件 app 用例间歇失败）；（d）按流程评估 Q218 与真实环境 NOT VERIFIED 对发布的残余风险，或取得明确发布豁免；之后重新独立复验并签收。**Phase 14d 结论：不通过。**

## 残余风险

- D7 在真实低负载环境下仍可能以约 1/1300–1/3600 每次连接的概率触发，导致 CLI/daemon 首次请求 `UNAVAILABLE: connection closed`；重试可恢复，但影响用户感知和自动化稳定性。
- D2/D8 为负载相关 fail-closed/探针噪声/超时，慢主机、高并发或 CI 资源争用时可能放大；当前未定位 D8 的具体失败文本。
- 20GB/百万条/万文件、72 小时稳定性、六客户端、真实 Keychain、真实远端/容器 daemon/k8s 集群均非本次可验证范围（NOT VERIFIED）。
- 隔离夹具仅模拟 SSH/本地 shell/假运行时；真实 OpenSSH、网络抖动、跨平台差异未覆盖。
- 工具链/环境：macOS arm64 单平台；Linux/Windows 原生未实测。

## 证据路径

均位于 `docs/reports/phase-14/evidence/48fbf74/`：

- 静态：`static.txt`
- 全仓测试：`gotest.txt`（首次 EXIT=1）、`gotest2.txt`（复跑 EXIT=0）
- 覆盖率：`coverage.out`、`coverage-raw.txt`、`coverage-lines.txt`
- 验收：`acceptance.txt`、`acceptance/acceptance.md`、`acceptance/acceptance.json`、`acceptance/acceptance.xml`；log 套件复跑：`logsuite.txt`、`logsuite/`
- 定向：`q150.txt`、`p0p1-final.txt`
- 负载：`load.sh`、`load/app-10.txt`、`load/upload-40.txt`、`load/login-40.txt`、`load/event-500.txt`、`load/*.log`
- D7 复现：`flaky/cli-daemon-300.txt`、`flaky/cli-daemon-300v.txt`、`flaky/cli-daemon-p1.txt`、`repro/cli_scratch_test.go.txt`、`repro/ipc_scratch_test.go.txt`、`repro/scratch-*.txt`、`repro/scratch-daemon.log`、`repro/scratch-ipc-server.log`
- 上一候选报告：`docs/reports/phase-14/independent-acceptance-cbcddb8.md`

## 附录：供主控参考的共享表建议更新行（本次未修改共享状态表）

- `docs/requirements/traceability.md:156`（Q150）：结论由“待验收”更新为“独立验收 PASS（最终候选 48fbf74）：实际注册 24 = 23 个目录独立名 + `mssh_command`，`full`=24、`deployment`=21；`TestV1CatalogEntriesMapToRegisteredTools`/`TestPresetsPublishExactBaseline` 通过；phase-06 报告已一致”。
- `docs/requirements/traceability.md:207`（Q201）：更新为“最终候选 48fbf74 独立复验：语句 89.7%、估算行 90.4%，各模块达标；但独立全仓覆盖率命令 EXIT=1（D7：internal/cli TestCovCli2DaemonStatusAndLifecycle 偶发 UNAVAILABLE: connection closed），且 make acceptance log 套件失败（D8）；Q201 数值达标但签收门槛未确认，14d 不通过”。
- `docs/tasks/progress.md`（14d）新增一行：`|14d 独立验收最终候选|独立验收 Agent|不通过（最终候选 48fbf74）| 报告 docs/reports/phase-14/independent-acceptance-48fbf74.md 与 evidence/48fbf74/：静态通过；全仓 go test 首次 EXIT=1（D7、D2）复跑 EXIT=0；覆盖率语句 89.7%/行 90.4% 达标但命令 EXIT=1；make acceptance 8/9 套件（log FAIL：TestNewSessionAppliesLoginProfile，D8）；新发现 D7 P2 IPC 竞态、D2 残余；Q218/真实平台/集群/Keychain NOT VERIFIED|`
- `docs/plans/remaining-v1.md` 14d 行：建议标注“最终候选 48fbf74 独立复验不通过，待修复 D7/D2/D8（或取得发布豁免）后复验；08.3e/08.3f、09–11、14–24 功能与 Q150/覆盖率数值已复核通过”。
- Q218：保持 NOT VERIFIED；Q212–Q217、Q219/Q220、Q199 与真实平台项保持 NOT VERIFIED。

**声明**：本报告仅基于最终候选 `48fbf74` 的隔离夹具复验；未使用真实主机/凭据/个人配置，未修改实现代码与验收标准，未更新共享状态表，未推送 `main`。缺环境项均记 NOT VERIFIED，未伪造 PASS。
