# Q201 覆盖补强报告：vault / session / approval

- 基线提交：`266d8d52653379e702f2b636cff0a7974a9ca265`（requirements 的 Q201/AT-201：全仓语句覆盖率 ≥85%，各模块按 Q201 目标达标）
- 分支：`feature/cov-vault-session`
- 口径：`go test -coverprofile` 语句覆盖率，统计范围 `internal/vault`、`internal/session`、`internal/approval`；所有新增测试使用隔离夹具（`t.TempDir`、注入内存 / 故障 backend、`internal/sshtest`），不连接真实主机，不访问真实系统钥匙串，不使用私钥、公司资料或未脱敏回放。
- 约束：只新增 `coverage_<pkg>_<topic>_test.go`，未修改既有测试文件；共享表（progress/remaining/traceability/current-status/handover）未改动。

## 覆盖率

| 包 | 基线 | 目标 | 最终 | 与目标差 | 变化 |
| --- | --- | --- | --- | --- | --- |
| `internal/vault` | 86.3% | 95% | **96.3%** | +1.3pp | +10.0pp |
| `internal/session` | 86.4% | 90% | **90.6%** | +0.6pp | +4.2pp |
| `internal/approval` | 81.9% | 95% | **99.0%** | +4.0pp | +17.1pp |

最终数字由以下命令在本分支复跑得到：

```sh
go test -count=1 -coverprofile=/tmp/vs.cov ./internal/vault ./internal/session ./internal/approval
go tool cover -func=/tmp/vs-vault.cov | tail -1     # 96.3%
go tool cover -func=/tmp/vs-session.cov | tail -1   # 90.6%
go tool cover -func=/tmp/vs-approval.cov | tail -1  # 99.0%
```

## 新增测试清单

### internal/vault

- `internal/vault/coverage_vault_filestore_test.go`
  - `TestCoverageFileStoreOpenFailures`：主口令校验失败、损坏头部/文件打开失败、重复 Unlock 与 Lock 后保存等打开分支。
  - `TestCoverageFileStoreUnlockSaveFailureCreatesLater`：错误主口令不解锁，之后正确主口令可解锁并写入。
  - `TestCoverageFileStoreDecodeBodyRejectsCorruptBody`：解密后载荷损坏、JSON 非法、条目校验失败。
  - `TestCoverageFileStoreSaveFailureRollsBack`：保存落盘失败时回滚内存与文件。
  - `TestCoverageFileStoreRemoveSaveFailureRestoresEntry`：删除后保存失败恢复条目。
  - `TestCoverageFileStoreRemainingMethods`：删除/重命名引用绑定、List、Close、Lock 等剩余分支。
- `internal/vault/coverage_vault_keychain_test.go`（全部注入内存 `KeychainBackend`，不触达真实钥匙串）
  - `TestCoverageKeychainOptionsAndState`：选项校验、未解锁、可用性判断、DefaultService 等。
  - `TestCoverageKeychainBackendErrorsAndUnbound`：backend Put/Get/Delete/List 错误、未绑定条目、加密载荷损坏。
  - `TestCoverageKeychainAddBranches`：Add 的名称/账号/类型校验、backend 失败、已存在冲突、并发锁。
  - `TestCoverageKeychainRotateBranches`：Rotate 主口令校验、同口令拒绝、旧条目重加密失败回滚、成功轮换。
  - `TestCoverageKeychainRemoveBranches`：Remove 不存在/无引用/绑定校验/backend 失败与保存失败回滚。
  - `TestCoverageKeychainListBranches`：List 元数据与 backend 错误路径。
- `internal/vault/coverage_vault_tools_test.go`
  - `TestCoverageSecurityBackendFailureBranches`：security 命令注入字符校验、Get/Delete/List 失败、checkRun 组合分支。
  - `TestCoverageToolMessageAndSecurityParsing`：工具错误消息截断/控制字符清理、命令拆分、dump 属性解析转义。
  - `TestCoverageSecretToolAvailable`：secret-tool 存在性与 PATH 判断一致。
  - `TestCoverageOperatorFuncAndClassification`：OperatorVerifierFunc 成功/拒绝、operatorFailure 对取消/超时/空 stderr 的分类。
  - `TestCoverageVaultOpenAndAccountParsing`：refFromAccount 非法 kind/字段、Open 取消上下文/未知 backend/空 backend、openAuto 目录为空与回退文件库、validateService 长度/控制符/空/分隔符/合法值。
- `internal/vault/coverage_vault_osascript_darwin_test.go`（`//go:build darwin`）
  - `TestCoverageOsascriptOperatorCanceledContext`：已取消上下文不会启动 osascript（runner 为假实现）。
  - `TestCoverageDarwinSystemBackend`：仅构造默认 macOS backend 结构体，不调用 security。

### internal/session

- `internal/session/coverage_session_control_handover_test.go`
  - `TestCoverageManagerValidationAndAttachBranches`：无 Connect、负 TTL、未知主机、客户端上限/循环统计、Attach 不存在/Viewer 回退/租约冲突/已关闭、Detach nil、EnterLayer 非法 kind/空 user/凭据缺失/权限审批拒绝/无 resolver、ExitLayer 基层、ReturnTo 越界与当前层、关闭后各入口 ErrNotReady。
  - `TestCoverageControlLeaseAndHandoverBranches`：无租约 Lease/Write、控制入口缺失会话、跨客户端 Acquire/Observe/Request、owner 直接获取与续租、排队/取消/权限、人工强制接管、释放后队列授予与所有权转移、HandBack 非持有者/无权限/无授权器/授权器拒绝、AcceptHandover 报告不存在/接收者不匹配/重复接受、Observe/ControlRequests/HandoverReports 缺失会话。
  - `TestCoverageHandoverExpiryAndPausedRefusal`：排队请求过期不被授予、转移报价过期拒绝、跨 agent 授权通过后成功、顶层身份与实时不一致时 HandBack 拒绝并记录 pending 报告、关闭会话拒绝 RequestControl/HandBack。
  - `TestCoverageControlErrorsAndObservationRedaction`：旧 epoch 写入被拒、暂停时 Write/Resize 被拒、Observe 的 Recent 经 Redact 脱敏、关闭后 Write/Resize 过期错误。

### internal/approval

- `internal/approval/coverage_approval_state_test.go`
  - `TestCoverageApprovalStatusValidAndClock`、`TestCoverageApprovalCancelPaths`、`TestCoverageApprovalRevokeApprovedAndErrors`、`TestCoverageApprovalDecideInputAndStoreErrors`、`TestCoverageApprovalExpireStoreErrors`、`TestCoverageApprovalConsumeEdges`、`TestCoverageApprovalMemoryStoreEdges`、`TestCoverageApprovalServiceStoreErrorsAndOrdering`、`TestCoverageApprovalWaitReturnsDecidedImmediately`、`TestCoverageApprovalConcurrentDecisions`：状态合法性、取消、revoke、decide 输入与存储错误、过期与存储错误、consume 边界、MemoryStore 边界、排序与错误传播、Wait 已决定立即返回、并发决定。
- `internal/approval/coverage_approval_revoke_test.go`
  - `TestCoverageApprovalRevokeApprovedItem`：缺陷回归，已批准条目可被撤销。
- `internal/approval/coverage_approval_expire_notify_test.go`
  - `TestCoverageApprovalExpireNotifiesWaiterWhenListFails`：缺陷回归，过期后 List 失败仍释放等待者。

## 发现并修复的缺陷

1. **approval：已批准条目无法撤销**（提交 `53edafb`，`internal/approval/approval.go` `MemoryStore.Decide`）。原实现只允许 pending 条目迁移状态，`approved → revoked` 被 `ErrNotPending` 拒绝，与 Service 的撤销流程及 Store 契约（除撤销已批准条目外拒绝非 pending 决定）不一致。我先写了失败测试 `TestCoverageApprovalRevokeApprovedItem`，再最小修改为允许 `StatusApproved → StatusRevoked`。后续 `8a5ce34` 按 golangci-lint 的 QF1001 建议把条件化简为等价写法。
2. **approval：过期后列表失败导致等待者不释放**（提交 `1a1ba63`，`internal/approval/approval.go` `Service.Expire`）。当 `store.List` 在已把部分条目标记过期后返回错误时，`Expire` 提前返回且不通知等待者，`Wait` 可能在条目已过期后仍阻塞到上下文结束。新增 `notifyExpiredWaiters`：逐一按订阅 id 查询条目，非 pending 即通知；回归测试 `TestCoverageApprovalExpireNotifiesWaiterWhenListFails` 先复现失败再修复。

vault 与 session 未发现需要修改生产代码的缺陷，仅补充测试。

## 验证

- `go test -count=1 -coverprofile=/tmp/vs.cov ./internal/vault ./internal/session ./internal/approval`：三包全部 `ok`。
- `gofmt -l internal/vault internal/session internal/approval`：无输出。
- `go vet ./internal/vault ./internal/session ./internal/approval`：通过。
- `staticcheck ./internal/vault ./internal/session ./internal/approval`：无问题。
- `golangci-lint run ./internal/vault/... ./internal/session/... ./internal/approval/...`：`0 issues`。
- 测试隔离：vault 的 keychain 用例只使用文件内定义的内存/故障 `KeychainBackend`；`TestCoverageDarwinSystemBackend` 只实例化结构体；session 用例使用 `sshtest` 进程内 SSH 服务器与临时目录；未访问真实主机、真实系统钥匙串、私钥或公司资料。

## 剩余缺口

目标已全部达到，仍保留以下未覆盖分支（均为防御性错误路径或平台特定路径，不影响目标）：

- `internal/vault`：`filestore.go` 的 `derive`（61.5%）、`newHeader`（75.0%）、`Unlock`（92.3%）、`verifyLocked`（88.9%）、`saveLocked`（69.2%）中随机数、序列化、写入/同步/关闭/CreateTemp 失败的难注入分支；`keychain.go OpenKeychainStore` 默认真实 backend 分支；`keychain_system.go newSystemBackend` 的非 darwin 回退；`vault.go Open` 的系统 backend 不可用分支（macOS 上 `/usr/bin/security` 存在，无法稳定构造不可用场景）。
- `internal/session`：`handover.go` 的 `newRequestID` 随机数失败回退、`canAccessLocked` 已接受转移但 `To` 与 owner 不一致的不可达组合、`HandBack` 的 lease.Release 失败与 `AcceptHandover` 的 lease.Acquire 失败等锁内错误；`manager.go` 的 `loginStep`（37.5%）、`probeUntil`（50.0%）、`openShell`/`startTMUX` tmux 启动失败、`verify` 探测失败/输出不完整、`sameHost` 仅地址相同分支、`Reconnect`/`Recover`/`Save`/`List` 的故障注入分支；`control.go` 等待租约释放的 AcquireControl 失败分支；`file_read.go`、`layer_edit.go`、`layer_file.go`、`layer_fs.go` 的权限/IO 错误分支；`holder.go` 关闭/探测错误分支。
- `internal/approval`：`notifyExpiredWaiters` 90.0%（store.Get 失败时跳过通知）、`newID` 75.0%（随机数失败回退）。
