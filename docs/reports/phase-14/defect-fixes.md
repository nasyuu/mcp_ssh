# Phase 14 独立验收缺陷修复报告（D2–D5）

- 日期：2026-12-29
- 分支：`feature/defect-fixes`（基线 `main` `a946d86`，已含 `internal/termx` 文件探针去噪）
- 范围：独立验收报告 `independent-acceptance-cbcddb8.md` 的 D2、D3、D4、D5；不涉及 D1（Q201 覆盖率）、D6 或共享表。
- 原则：TDD（先可观察失败，再最小实现）；仅使用隔离夹具，不连接真实主机。

## 结论速览

| 缺陷 | 级别 | 本次结论 | 说明 |
| --- | --- | --- | --- |
| D2 登录/身份验证在并发负载下间歇失败 | P2 | **已修复噪声根因；残留 1 次极端叠加负载下的 whoami 探针完成超时（未定位）** | 身份探针输出去除 bash setpgid 诊断；验收同级的负载下 login 80/80 通过；但在全仓 `go test ./...` 并行叠加时观察到 1 次 `termx: command completion could not be established`，详见“残留风险” |
| D3 会话层绑定/租约/文件校验误拒 | P2 | **已修复** | `session.verify` 的复合身份探针同样去除行间/前导噪声；文件探针沿用 a946d86 前导去噪；负载下未再复现 |
| D4 取消异步上传清理不完整 | P2 | **已修复** | 根因是取消清理前的身份复核被噪声误拒并 `fail-closed`；探针修复后清理完整，无 `.mssh-part-*` 残留 |
| D5 事件并发测试记账/时序缺陷 | P3 | **已修复（仅测试）** | `waitForAccounting` 按真实事件数而非含 gap marker 的总数等待；产品事件总线未改 |

## 一、现象与根因

### 1. 身份探针噪声（D2/D3/D4 的共同根因）

`a946d86` 之前发现：隔离夹具的交互 shell 在负载下由 bash 作业控制打印

```text
sh: child setpgid (40129 to 40129): Operation not permitted
```

该噪声会混入命令输出。`a946d86` 在 `internal/termx` 的 `RunFileProbe` 路径剥离**前导**噪声，用于 `LayerFileMeta`/层文件探针，因而缓解了 D3 中的 `PERMISSION_DENIED:`（空消息）、`unexpected layer response` 等表现。

但身份验证探针走的是普通 `Shell.Run`：

- `internal/login/login.go` 的 `probe`：`DEFAULT_PROBE_TIMEOUT` 内执行 `whoami; hostname; pwd`；
- `internal/session/manager.go` 的 `verify`：同样执行 `whoami; hostname; pwd`。

由多条外部命令（`whoami`、`hostname`）组成的探针输出中，噪声不仅出现在最前，还可能在两行真实输出之间（行间）。实测负载下 1200 次复合探针中 3 次含噪声，样本：

```text
ops
sh: child setpgid (40129 to 40129): Operation not permitted
node-a
/private/var/folders/.../home/ops
```

去前导无法覆盖行间噪声，导致严格探针按行解析时得到错误的用户/主机或无法解析，表现为：

- 登录：`login: identity verification failed: step 0 (su): the identity is unknown after the step`（D2）；
- 会话层：`PERMISSION_DENIED: session does not match the verified layer`、空消息 `PERMISSION_DENIED:`（D3）；
- 取消清理：异步上传取消前会通过同一身份复核，复核因噪声失败后按设计保留 part 并标记 `cleanup incomplete true`，残留 `*.mssh-part-*`（D4）。

因此 D4 **不是**取消流程本身遗漏删除，而是清理路径上 identity guard 的探针解析被噪声误拒（fail-closed，安全行为保留）。修复点放在噪声剥离而不是放宽 WithLoginFiles 的实时校验（`cancel-revoked` 场景仍要求撤权后不清理/不越权）。

### 2. D5 测试记账/时序缺陷

`internal/event` 的 `TestConcurrent_PublishersAndSubscribers` 中：

- `collector.len()` 把 `KindGap` 标记事件也计入已投递总数；
- `waitForAccounting` 用 `c.len()+Dropped >= total` 提前结束等待；
- 随后 `Close` 会放弃仍在队列/缓冲中的真实事件且不计入 `Dropped`，最终断言按真实事件拆分导致不守恒。

基线在负载下复现（`event.test -count=200`）：

```text
--- FAIL: TestConcurrent_PublishersAndSubscribers (0.01s)
    concurrent_test.go:114: subscriber 0: 1567 delivered + 31 dropped, want 1600
    concurrent_test.go:133: seq 1599 neither delivered nor reported dropped
```

产品事件总线无缺陷：每个事件要么投递要么计入 `Dropped`，gap marker 是额外记录。

## 二、修复内容

| 文件 | 变更 |
| --- | --- |
| `internal/termx/probe_noise.go` | 新增 `stripChildSetpgidNoiseLines`：在严格探针模式下移除输出中所有完整的 setpgid 诊断行（保留未终止的最后一行），覆盖前导与行间位置；原 `stripChildSetpgidNoise` 保留供 `RunFileProbe` 仅前导去噪 |
| `internal/termx/termx.go` | `Shell.Run` 返回输出前对 `StripProbeNoise` 调用全行过滤；普通 `Run` 输出保持原样 |
| `internal/login/login.go` | `probe` 的 `termx.RunOptions` 开启 `StripProbeNoise: true` |
| `internal/session/manager.go` | `verify` 的身份探针开启 `StripProbeNoise: true` |
| `internal/event/concurrent_test.go` | 新增 `collector.realLen()`（排除 `KindGap`）；`waitForAccounting` 用 `realLen()+Dropped()` 判断；删除不再使用的 `len()`；最终断言仍严格检查真实事件守恒与 gap marker 对应关系 |
| `internal/termx/probe_noise_test.go` | 增加行间噪声在严格探针下被剥离、普通 Run 保留原样的测试；既有“去前导”测试更新/保留 |
| `internal/login/login_run_test.go` | `TestVerifyLayerStripsLeadingProbeNoise` 断言三次层探针均带 `StripProbeNoise` 且超时正确 |
| `internal/app/session_identity_noise_test.go` | **新增确定性回归** `TestSessionIdentityProbeIgnoresInterleavedSetpgidNoise`：用 shell 函数在 `whoami`/`hostname` 前打印同名诊断，验证登录会话身份探针、同步上传（受 WithLoginFiles 保护）与异步上传取消清理完整、无残留 part |

不修改共享表、`current-status.md`、`handover.md`、`progress.md`、`remaining-v1.md`、`traceability.md`；不改变外部行为或安全边界。

## 三、失败复现（修复前/基线）

负载构造：后台持续运行基线 `/tmp/df-ev/load.sh`（3 组 `app.test` 定向 + `login.test` MFA + `session.test` 全包循环），日志 `/tmp/df-ev/load-*.log`；系统 10 CPU，负载均值约 6。日志保存于 `/tmp/df-ev/`（本机临时目录，不提交）。

| 缺陷 | 基线命令 | 结果 |
| --- | --- | --- |
| D5 | `cd /tmp/df-ev && ./event.test -test.run '^TestConcurrent_PublishersAndSubscribers$' -test.count=200 -test.timeout=600s`（负载中） | **FAIL**：`subscriber 0: 1567 delivered + 31 dropped, want 1600`、`seq 1599 neither delivered nor reported dropped`（同验收报告 load2 特征） |
| D2 | `/tmp/df-ev/base-login-mfa2.log`（`login.test -run '^TestRunSwitchesUserWithPasswordAndMFA$' -count=80`，负载中） | 自测 80 次通过；但独立验收 load2 明确记录 `login: identity verification failed: step 0 (su): the identity is unknown after the step`（见 `independent-acceptance-cbcddb8.md`），修复前逻辑未剥离该探针噪声 |
| D3 | `cd /tmp/df-ev && ./app.test -test.run 'TestSwitchedSessionLayerBinding|TestSwitchedSessionLayerRelay|TestSwitchedSessionLayerDigest|TestSwitchedSessionTransferAsyncCleanup|TestSessionAsyncUploadLeaseEpoch|TestNewSessionAppliesLoginProfile' -test.count=10`（负载中） | **FAIL**：`TestSwitchedSessionTransferAsyncCleanup/corrupt` 报 `Error:FILE_CONFLICT: ... switched layer content changed`（见下方残留风险，独立于 D2–D5 的探针噪声表现） |
| D3/D4 | `cd /tmp/df-ev && ./app.test -test.run '^TestSessionAsyncUploadLeaseEpoch$' -test.count=40`（负载中） | **FAIL 多个子测试**：`valid` 的 `resume: ... Error:PERMISSION_DENIED:`、`cancel-revoked` 的 `submit: PERMISSION_DENIED:` 等；验收 load2 另有 `cancel-running` 的 `cleanup incomplete true` 残留 part |
| D4 | 验收 load2 日志 `load2/uploadlease.txt` | `cancelled ... cleanup incomplete true`，残留 `.../cancel-running.mssh-part-ef885a1709dd` |

确定性红测证据：临时移除 `internal/session/manager.go` 的 `StripProbeNoise: true` 后运行新回归 `TestSessionIdentityProbeIgnoresInterleavedSetpgidNoise`，失败：

```text
session_identity_noise_test.go:67: sync upload guarded by identity probe: PERMISSION_DENIED:
```

恢复后该测试通过，证明测试能捕获该噪声根因且清理断言覆盖 D4 路径。

## 四、修复后复测（均处于上述并发后台负载中）

| 项目 | 命令（worktree 根） | 结果 |
| --- | --- | --- |
| 回归红→绿 | 新回归测试单独运行 | 去掉探针去噪时 FAIL（`PERMISSION_DENIED:`）；恢复后 PASS（约 0.61s） |
| D4 上传租约取消 | `go test -c -o /tmp/df-ev/fix2-app.test ./internal/app` 后 `cd /tmp/df-ev && ./fix2-app.test -test.run '^TestSessionAsyncUploadLeaseEpoch$' -test.count=40 -test.timeout=900s` | **PASS，40/40，EXIT=0，0 FAIL**（`/tmp/df-ev/fix2-upload40.log`；含 `cancel-running`、`cancel-revoked`、`valid`、`corrupt` 等子测试，未出现 `cleanup incomplete`） |
| D2 登录 MFA | `go test -c -o /tmp/df-ev/final-login.test ./internal/login` 后 `./final-login.test -test.run '^TestRunSwitchesUserWithPasswordAndMFA$' -test.count=80 -test.timeout=900s` | **PASS，80/80，EXIT=0**（`/tmp/df-ev/final-login80.log`） |
| D5 事件并发 | `go test -c -o /tmp/df-ev/final-event.test ./internal/event` 后 `./final-event.test -test.run '^TestConcurrent_PublishersAndSubscribers$' -test.count=500 -test.timeout=600s` | **PASS，500/500，EXIT=0**（`/tmp/df-ev/final-event500.log`） |
| D3/D4 定向组合 | `go test -c -o /tmp/df-ev/fix3-app.test ./internal/app` 后 `./fix3-app.test -test.run '^(TestNewSessionAppliesLoginProfile|TestSwitchedSessionEdit|TestSwitchedSessionEditApprovalBoundToDigest|TestSwitchedSessionStructuredEdit|TestSwitchedSessionTransferAsyncCleanup|TestSwitchedSessionTransferSync|TestSessionAsyncRelay|TestSwitchedSessionTransferAsyncPauseResume)$' -test.count=10 -test.timeout=1500s` | **8 项×10 次中 1 次失败（EXIT=1）**：`TestSwitchedSessionTransferAsyncCleanup/revoked` 在 setup 登录时失败 `AUTH_FAILED: login verification failed: step 0 (su): login: identity verification failed: whoami probe: termx: command completion could not be established`；该次失败与全仓 `go test ./...` 并行编译/测试重叠（22:57:07–22:57:30）。其余 79 项次（含 cancel/corrupt 清理、编辑摘要绑定、relay、暂停恢复、登录资料）全部通过。随后单独复跑 revoked 场景 `./fix3-app.test -test.run '^TestSwitchedSessionTransferAsyncCleanup/revoked$' -test.count=10` → **PASS，10/10，EXIT=0**（`/tmp/df-ev/fix3-revoked10.log`） |
| 受影响包 | `go test ./internal/termx ./internal/login ./internal/session ./internal/event` | 全部 `ok`（23.1s / 10.1s / 12.7s / 0.4s） |
| app 整包 | `go test ./internal/app` | `ok mssh/internal/app 118.341s` |
| 静态检查 | `gofmt -l`（改动目录）、`go vet ./...`、`staticcheck ./...` | 全部通过；期间发现原测试 `collector.len` 未使用（U1000），已删除后复跑 `staticcheck ./...` 通过 |
| 全仓测试 | `go test ./...` | 全部 `ok` / `EXIT=0`（`/tmp/df-ev/full-gotest.log`；与上面的极端叠加负载同一时段运行） |

说明：D2–D4 的原失败均为 fail-closed 拒绝，未出现越权放行；D4 修复后 part 文件在取消后被完整删除（`partialPaths` 为空、`Error` 不含 `cleanup incomplete`）。D3 中 `RunFileProbe` 去前导噪声对 LayerFS 脚本足够，因为脚本只在末尾 `printf` 输出、多命令噪声位于最终输出前；身份复合探针则会逐条输出真实行，必须全行过滤。

## 五、残留风险与范围外观察

1. **D2 残留：极端叠加负载下 1 次 `whoami` 探针 15s 未完成（未解决/未定位）**：在上述 8 项×10 次定向复测中，`TestSwitchedSessionTransferAsyncCleanup/revoked`（setupSwitchedEdit 触发 `NewSession(LoginProfile:"app")` 的 su 层身份复核）出现 `whoami probe: termx: command completion could not be established`，耗时约 22s（15s Run 超时 + 约 7s interrupt 恢复）。该时段同时运行全仓 `go test ./...`（并行编译并运行所有包测试）与 9 个持续负载循环，系统负载峰值高于验收 load2 条件；恢复后单独负载复跑 revoked 10/10 通过，7 个其他定向测试各 10 次均通过。未见 setpgid 噪声参与该次失败（去噪在命令完成后才执行）。可能原因是极端资源争用导致 PTY/终端 shell 就绪超过超时，或 su 后 shell 启动时序；本次未改动 `loginPrompts`/超时/重试逻辑（不能通过简单增大超时来掩盖根因），故如实记为残留风险。若验收要求消灭该路径，建议在 `Termx` 记录命令未完成时的最后输出/进程状态并在可控 CPU 负载下复现定位。
2. **`TestSwitchedSessionTransferAsyncCleanup/corrupt` 既有竞态（P3，范围外）**：负载下基线曾失败 `resume after corrupt prefix: ... Bytes:32768 Total:65536 ... FILE_CONFLICT: switched layer content changed`。原因推测：暂停时写入调用仍阻塞在带限速的 reader 上（持有本地已写字节数 32768），测试立即用 `os.WriteFile` 把 part 覆盖为 14 字节 `invalid-prefix` 后调用 Resume，下一块 append 的层脚本校验 `[ "$(bytes "$p")" = "$before" ] || exit 45` 失败。这是既有测试时序/暂停语义问题，与 D2–D5 的探针去噪/取消清理无直接关系；本次未修改以保持范围。本次负载复测中 corrupt 场景（在 8 项×10 次与 revoked 10 次复跑里共 20 次）均未复现。若必要建议后续单独把该用例改为在暂停确认“无在途写”后破坏 part，或在 Resume 前重新建立层内写入基准。
3. 普通 `Shell.Run`（非严格探针）输出中的 setpgid 诊断保持原样，以免改变用户命令输出语义；只有显式 `StripProbeNoise` 的身份/层探针剥离该噪声。
4. 负载复测依赖 `/tmp/df-ev/load.sh` 与本机临时测试二进制，未纳入版本库；验收方可在干净检出上按上述命令自行构造负载（多进程并发 `go test`）复跑。
5. 未验证项：真实平台/真实主机场景（Q218 等）不在本任务范围；D1（Q201 覆盖率）与 D6 未处理。

## 六、给主控的共享表更新建议

- `docs/tasks/progress.md`：14d/修复记录可写“D2（噪声根因）、D3、D4、D5 已由 `feature/defect-fixes` 修复并负载复测；D2 残留极端叠加负载下 1 次 whoami 探针完成超时待复验；D1/Q201 另由其他任务处理”；待独立验收复签。
- `docs/plans/remaining-v1.md`：08.3 Q90/Q96 稳定性行注明“探针噪声导致的身份/层误拒已修复（D2–D4），事件并发测试记账已修复（D5）”；保留“真实环境 NOT VERIFIED”。
- `docs/project/current-status.md` / `handover.md`：补充修复分支与提交、复测命令结果、残留 `corrupt` 既有竞态与范围外说明；不修改发布结论本身。
- 验收报告缺陷表可更新 D3/D4 为“开发已修复（待复验）”，D2 为“噪声根因已修复（待复验），残留极端叠加负载下 1 次探针完成超时”，D5 为“测试缺陷已修复（待复验）”。
