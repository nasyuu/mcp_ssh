# 48fbf74 独立复验后续修复（D7/D2/D8）

- 日期：2026-12-30
- 基线：main `48fbf74`（独立验收报告 `docs/reports/phase-14/independent-acceptance-48fbf74.md`，结论 NOT READY）
- 修复提交：`6cd2a42`、`39d0ec2`；报告与验收证据单独提交
- 目标：关闭独立验收阻断项 D7（IPC watch 取消竞态）、D2（普通命令输出 setpgid 噪声）与 D8（登录/身份探针偶发 `command completion could not be established`）

## 一、缺陷与根因

| 编号 | 现象 | 根因 | 修复 |
| --- | --- | --- | --- |
| D7 | `Conn.watch` 的 ctx 到期会在读操作完成后关闭刚建立的 IPC 连接，CLI/daemon 首调用偶发 `connection closed` | `watch` 的 goroutine 在 `stop()` 关闭 `finished` 后仍可能与已到期的握手 ctx 同时就绪；`defer cancel()` 触发时 `select` 随机选中 `ctx.Done()` 并 `c.Close()` | `internal/ipc/conn.go` 增加 `mu`/`stopped`，`stop()` 先置 `stopped=true` 再关闭 `finished`；watcher 在关闭连接前持锁检查 `!stopped`。新增 `internal/ipc/conn_internal_test.go::TestConnWatchStopWinsOverLaterCancel` |
| D2 | 登录后普通 `whoami` 等输出仍带 `sh: child setpgid (...): Operation not permitted` | 早先修复把去噪改成仅 `RunOptions.StripProbeNoise` 显式开启，普通 `Run` 输出去噪被移除 | `internal/termx/termx.go` 的 `runState.feed` 在结果组装处对所有 `Run`（含 Raw/普通）移除完整噪声行；`StripProbeNoise` 保留但不再决定是否去噪；更新 `probe_noise_test.go` 与 `internal/app/session_identity_noise_test.go`（原始终端流仍验证噪声真实交错，返回结果必须已清理） |
| D8 | 极端负载下登录身份探针偶发等待约 22 秒后失败 `whoami probe: termx: command completion could not be established` | 新启动的嵌套 shell 可能冲刷启动前输入的 wrapper 行，start marker 永不出现；原 `runState.feed` 在看到 start marker 前忽略任何 end marker，导致超时后的恢复探针也不被接受 | `runState.feed` 允许在 start marker 之前接受本 run 的 end marker（含 Printable 模式 echoed 伪 start 场景），此时报告 `NeverStarted=true`、`Unknown=true`、无退出码，不伪装命令已执行；`login.probe` 与 `session.Session.verify` 对 `NeverStarted` 的身份探针重试一次（幂等探针，fail-closed）；新增 `internal/termx/runstate_internal_test.go` |

说明：没有对任意命令做自动重试。若包装行被待认证提示符当作输入吞掉，命令不得被重放；`interrupt` 只把这种情况报告为未知结果，保持 TUI/身份门禁的 fail-closed 语义（POC03 既有测试继续通过）。

## 二、验证证据

- 定向包：`go test -count=1 ./internal/ipc ./internal/termx ./internal/login ./internal/session` 全部通过。
- D7 独立复现命令：`go test -count=300 -run '^TestCovCli2DaemonStatusAndLifecycle$' ./internal/cli` → **exit 0**，`ok mssh/internal/cli 2.087s`。
- D8 定向负载：`go test -count=20 -run '^TestRunSwitchesUserWithPasswordAndMFA$' ./internal/login` → **exit 0**（`ok 16.451s`）；`go test -count=10 -run '^TestNewSessionAppliesLoginProfile$' ./internal/app` → **exit 0**（`ok 8.565s`）。
- 全仓测试：`go test -count=1 ./...` → **exit 0**，73 个包 `ok`，0 FAIL（日志 `/tmp/full_after_fix2.log`；提交 `39d0ec2`）。
- 统一验收：`make acceptance` → **exit 0**，9 套件全部 PASS：ssh 235、session 742、transfer 672、log 581、container 839、k8s 863、mcp 224、security 861、performance 0；失败 0；跳过 19；证据 `docs/reports/phase-14/acceptance/{acceptance.md,acceptance.json,acceptance.xml}`（生成提交 `39d0ec2`）。
- 静态检查（全仓）：`gofmt -l .` 无输出、`go vet ./...` exit 0、`staticcheck ./...` exit 0、`golangci-lint run ./...` → `0 issues.`。
- 既有 P2/P3：D3 未再复现；D4/D5 已在前序修复；D8 的根因路径由恢复探针 + 幂等身份探针重试覆盖。`internal/app` 既有的 `TestSwitchedSessionTransferAsyncCleanup/corrupt` 竞态仍为非阻断残留风险（未在本轮改动）。

## 三、文档与状态修正

- 澄清 Q201 行：开发侧前一轮“全仓 go test exit 0”不是可重复承诺；独立复验在 `48fbf74` 观测到 D7/D2/D8 导致失败。修复后本轮全仓 `go test` 与 `make acceptance` 均 exit 0，仍须独立验收 Agent 复跑签收。
- Q150 工具数保持 24（full=24，deployment=21）、Q201 覆盖率数值保持开发侧 89.7%（语句）/90.4%（估算行）；本轮未改变覆盖率口径。
- Q218 与真实平台/真实集群/Keychain/72h/大规模环境项继续保持 **NOT VERIFIED**，未伪造 PASS。

## 四、待独立验收复验项

请 `qa-verifier` 在当前 main（含本报告与 `ca0d41e` 合并的 QA 报告/证据）复跑：`gofmt`/`go vet`/`staticcheck`/`golangci-lint`、全仓 `go test -count=1 ./...`、`make acceptance`（重点 log/ssh/k8s）、D7 `-count=300` CLI 复现、D8 登录/app 负载与 `TestPoc03`/POC03 身份门禁；若全部通过且无新的 P0/P1，请更新独立验收结论。

## 五、b6d133b 复验后续：D9 测试代码数据竞争

- 复验发现：QA 对 `b6d133b` 运行 `go test -race -count=1 ./...` 时，仅 `internal/cli` 失败：`TestCovCli2DaemonRunForegroundAndLogFile` 中测试轮询未加锁的 `bytes.Buffer.String()`，同时 `newDaemonRunCmd` goroutine 在 `daemon.go:241` 写 stdout（4 个 DATA RACE）。属测试代码数据竞争，非产品实现竞态；该测试来自覆盖率补强提交 `cac9460`。
- 修复（提交 `2e41494`）：`internal/cli/coverage_cli2_daemon_test.go` 增加 `covCli2SyncBuffer`（`sync.Mutex` 保护 `bytes.Buffer` 的 `Write`/`String`），替换 `out`/`errOut`，测试断言方式与语义不变。
- 修复验证：
  - `go test -race -count=10 -run '^TestCovCli2DaemonRunForegroundAndLogFile$' ./internal/cli` → exit 0（ok 2.084s）。
  - `go test -race -count=1 ./internal/cli` → exit 0（ok 4.233s）。
  - `go test -race -count=1 ./...` → exit 0，73 个包 ok，0 DATA RACE（日志 `/tmp/race_full_final.log`）。
  - 全仓静态检查（gofmt/vet/staticcheck/golangci-lint）此前在 `39d0ec2` 全绿，本轮仅测试文件增加同步保护，`gofmt` 已格式化。
- QA `b6d133b` 报告（`docs/reports/phase-14/independent-acceptance-b6d133b.md` 与 `evidence/b6d133b/`）已合并入库：其余门禁、`make acceptance` 9/9 PASS、Q201 覆盖率 PASS、D1–D8 全部关闭、D7/D2/D8 负载定向均通过；唯一阻断 D9 已按上述修复，待 QA 对当前 main 复核全仓 `-race` 与 D9 定向后签收。

## 六、2026-12-30 01:45 追加修复：D10/D11/D12

| 编号 | 现象 | 根因 | 修复与回归 |
| --- | --- | --- | --- |
| D10 | 全仓负载下切换用户登录偶发身份不符/探针超时（测试 `TestSwitchedSessionTransferAsyncPauseResume/download` 报 `identity verification failed: user is "ops", expected "appuser"`） | `loginPrompts` 把命令回显或空白 banner 的输出当作登录完成；在真正 password/MFA 提示到达前返回，后续 whoami wrapper 被 `su` 当作口令读走，探针超时后才重试 | `internal/login/login.go`：仅当出现非空白新输出、且凭据登录步骤已实际收到并回答 password 提示后才按安静窗口判定步骤完成；新增 `internal/login/prompt_race_test.go` 覆盖回显后迟到提示的场景（提交 `563b909`） |
| D11 | 全仓负载下 `TestExecExecutorInterruptThroughEngine` 偶发 `context deadline exceeded`（10s） | `sshx.StartExec` 在 `sess.Run` 期间就发布 session；引擎取消时信号可早于服务端接受 exec 请求到达，被夹具/服务端拒绝后丢失，远端 sleep 不退出 | `internal/sshx/sshx.go` 增加 `ExecProcess.started`，在 `sess.Start` 成功后才关闭；`Signal` 先等待 `started`（受取消宽限/结束通道约束）再发送信号，保持 `ErrClosed` 语义；新增 `internal/sshx/sshx_test.go` 回归（提交 `c36fd10`） |
| D12 | 全仓 `-race` 高并行负载下 workflow 第二步偶发 `UNAUTHORIZED` 外的 `sshx: connection failed: EOF` / `sshx: connection closed`（`TestBatchAndWorkflowAPIRoutes`） | `sshx.Dial` 启动 goroutine 监听调用方 ctx，建立连接后首个请求 ctx 取消（如第一步命令完成/超时）仍会异步 `Conn.Close()`，而连接池已把该连接作为可复用连接保存；下一次 `Acquire` 健康检查与随后 `NewSession` 之间存在关闭竞态 | 删除 `Dial` 中连接建立后按 ctx 关闭连接的 goroutine；ctx 只约束拨号过程，连接生命周期由 `Close`/keepalive/传输丢失决定，池化连接可跨请求复用；新增 `sshx_test.go::TestDialContextCancellationAfterConnectKeepsConn`（提交 `26ae22f`） |

开发侧验证（main 含 `26ae22f`）：`go test -count=1 ./internal/sshx ./internal/connect` 通过；6 个并行进程各 `go test -race -count=20 -run '^TestBatchAndWorkflowAPIRoutes$' ./internal/daemon/api` 共 120 次全部 exit 0（修复前同负载 6 进程中 3 进程失败）。D10/D11 修复后待 qa-verifier 在同一 head 上复验全仓普通测试/race、D9/D10/D11/D12 定向及 `make acceptance`；结论以独立验收报告为准。
