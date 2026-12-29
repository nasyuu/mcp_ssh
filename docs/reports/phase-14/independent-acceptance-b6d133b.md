# MSSH V1.0 Phase 14 独立验收报告（修复候选 b6d133b）

- 候选提交：`b6d133baacf778a8178b019563e30f4d96b6e52f`（main；代码修复 `6cd2a42`：D7/D2/D8；测试夹具 `39d0ec2`；其后为文档/QA 报告提交）
- 独立工作树/分支：`/Users/nasyuu/Code/mcp_ssh-wt/qa-b6d133b`，`feature/qa-b6d133b`（基于 b6d133b；不修改实现代码、不修改验收标准、不修改共享状态表、不推送 main；仅新增本报告与 `docs/reports/phase-14/evidence/b6d133b/`）
- 日期：2026-12-30；验收人：Agent 7 独立验收（qa-verifier）
- 开发者自测引用：`docs/reports/phase-14/remediation-48fbf74-followup.md`、`docs/requirements/traceability.md` Q150（:156）/Q201（:207）更新、`docs/reports/phase-06/mcp-tool-inventory.md`、`docs/reports/phase-14/acceptance/acceptance.md`（开发自测）
- 环境：macOS 27.3 build 26C62，darwin/arm64，10 CPU；go1.27.5；golangci-lint 2.16.0；staticcheck 2026.2.2；模型 deepseek-flash；全部为仓库内隔离夹具（回环 SSH、临时文件库、假容器/K8s 后端），无真实主机、真实凭据或个人配置

## 结论

**不通过（NOT READY，Phase 14d 尚不能签收）。** 唯一阻断项为新增缺陷 D9（P2，测试代码数据竞争）：全仓 `go test -race -count=1 ./...` **EXIT=1**，仅 `internal/cli` 的 `TestCovCli2DaemonRunForegroundAndLogFile` 失败（`race detected during execution of test`），其余 72 个包通过。该竞争位于 QA 覆盖率测试（cac9460）对未加锁 `bytes.Buffer` 的并发读写，不是实现代码竞态，也不影响普通测试与验收；但 `CONTRIBUTING.md:9` 与本轮门禁均要求全仓 `-race`，因此当前候选不满足签收条件。

其余门禁全部满足：静态检查全过；`go test -count=1 ./...` 73 包 ok、EXIT=0；覆盖率命令 EXIT=0，Q201 达标（语句 89.7%、估算行 40177/44433=90.4%，各模块均达目标）；`make acceptance` 9/9 套件 PASS、0 失败、EXIT=0；D7/D2/D8 修复已独立验证；D1–D8 全部关闭；P0/P1 安全定向与负载下复跑全过，未发现审批绕过、凭据泄露、越权放行或审计脱敏缺口。若修复 D9 并使全仓 `-race` 通过，本报告其余结论支持签收。

## 任务、范围与排除

- 任务：在最终候选 `b6d133b` 上独立复验 Phase 14d 全部门禁与 08.3e/08.3f、09–11、14–24 的 Q/AT，重点核对 D7（IPC `conn.watch` 取消竞争）、D2（普通输出 setpgid 噪声）、D8（身份探针 wrapper 行丢失）修复及 D1–D8 状态；复核 17 `mssh_host` 契约、15 `mssh_plan`、16 `mssh_audit`、19 原生写逐动作审批、23 工具目录数量。
- 范围：本地隔离夹具与上述固定提交；不实现被验收功能、不改实现/测试代码、不改验收标准与共享状态表。
- 排除：真实远端 Linux/多 Shell/跳板矩阵、原生 Windows/Linux 服务、真实 Keychain、真实容器/K8s 集群、正式签名与在线发布，均因环境缺失记 NOT VERIFIED（见验收报告未验证 11 项），不计通过。

## 前置、重放与清理

- 前置：`git fetch origin`；worktree 干净且在 `b6d133b`；提交固定；隔离夹具由测试自行创建于临时目录。
- 全部命令在 `/tmp/qa-b6/` 下留存原始输出并复制到证据目录；耗时来自 `/usr/bin/time` 或测试自身 `real`。
- 清理：`make acceptance` 与定向测试用例均用 `t.TempDir()`/独立回环端口并在结束时关闭；后台负载脚本（`load.sh`、`d8.sh`、`cleanup.sh`）均 `wait` 完成后退出；验收结束无遗留 go test 进程。
- 重放命令：
  - `gofmt -l .`；`gofmt -s -l .`；`go vet ./...`；`staticcheck ./...`；`golangci-lint run ./...`；`go build ./...`
  - `go test -count=1 ./...`
  - `go test -race -count=1 ./...`
  - `go test -count=1 -p 1 -coverprofile=/tmp/qa-b6/coverage.out ./...`；`go tool cover -func=/tmp/qa-b6/coverage.out`；将 `coverage.out` 首行改为 `mode: atomic` 后 `awk -f scripts/coverage-lines.awk` 计算估算行覆盖
  - `ACCEPTANCE_OUT=/tmp/qa-b6/acceptance make acceptance`
  - `go test -count=300 -run '^TestCovCli2DaemonStatusAndLifecycle$' ./internal/cli`
  - D2/D7/D8/POC03/身份门禁定向见下文表格与证据日志

## 基础门禁

| 检查 | 环境 | 命令 | 预期 | 实测与退出码 | 证据 |
|---|---|---|---|---|---|
| 格式 | 隔离 worktree | `gofmt -l .`；`gofmt -s -l .` | 无输出 | 无输出，EXIT=0 | `static.txt` |
| vet/staticcheck/lint/build | 同上 | `go vet ./...`；`staticcheck ./...`；`golangci-lint run ./...`；`go build ./...` | 0 issues / 成功 | 全过，`0 issues.`，EXIT=0 | `static.txt` |
| 全仓普通测试 | 同上 | `go test -count=1 ./...` | 全 ok | EXIT=0，73 ok、0 FAIL，real 140.65s | `gotest.txt` |
| 全仓竞态测试 | 同上 | `go test -race -count=1 ./...` | 全 ok | **EXIT=1**：72 ok，`internal/cli` FAIL（`TestCovCli2DaemonRunForegroundAndLogFile` DATA RACE ×4），real 204.48s | `gorace.txt` |
| 覆盖率命令 | 同上 | 见上 | 全 ok | EXIT=0，73 ok、0 FAIL，312.87s；语句 89.7%，估算行 40177/44433=90.4% | `coverage-raw.txt`、`coverage.out`、`coverage-func.txt`、`coverage-lines.txt` |
| 验收套件 | 同上 | `ACCEPTANCE_OUT=/tmp/qa-b6/acceptance make acceptance` | 全 PASS | EXIT=0，real 628.83s；9/9 套件 PASS；5036 用例（5017 过、0 败、19 跳）；11 环境受限 NOT VERIFIED | `acceptance.txt`、`acceptance/` |

### 验收套件明细（独立复跑）

| 套件 | 状态 | 通过 | 失败 | 跳过 |
|---|---|---|---|---|
| ssh | PASS | 235 | 0 | 0 |
| session | PASS | 742 | 0 | 0 |
| transfer | PASS | 672 | 0 | 3 |
| log | PASS | 581 | 0 | 5 |
| container | PASS | 839 | 0 | 3 |
| k8s | PASS | 863 | 0 | 3 |
| mcp | PASS | 224 | 0 | 2 |
| security | PASS | 861 | 0 | 3 |
| performance | PASS | 0 | 0 | 0 |

（`acceptance/acceptance.md` 标题为“开发自测”，但由本次独立 `make acceptance` 生成，提交/分支与固定候选一致；`make acceptance` 返回 EXIT=0。）

### 覆盖率（Q201）

- 总体语句覆盖 **89.7%**（目标 85%）；估算行覆盖 **40177/44433 = 90.4%**（目标 85%）；覆盖率命令 EXIT=0。
- 分模块语句覆盖（`go test` coverage 输出）：approval 99.0（≥95）、vault 96.3（≥95）、redact 97.4（≥95）、policy 100.0（≥95）；session 90.6（≥90）、task 90.8（≥90）、config 91.0（≥90）；files 90.5（≥85）、transfer 87.8（≥85）、logsource 91.5（≥85）、logwatch 90.0（≥85）、sshx 85.2（≥85）、mcpserver 89.0（≥85）；cli 91.8（≥80）、container 81.3（≥80）、cluster 89.3（≥80）；tui 89.5（≥70）。全部达标。
- 与 `traceability.md:207` 对照：总体与各模块数值一致，唯文档 cli 模块为 89.4（较早快照），本次实测 91.8；两者均高于 80 目标，属文档注记（P3），建议主控更新。

## Q/AT 复核

环境均为隔离夹具；每项均复核实现提交/文档/测试与证据一致性（前一轮已审代码：`mssh_host` 动作/schema、`mssh_plan`、`mssh_audit`、原生写逐动作审批、工具目录 24 注册=23 目录名+既有 `mssh_command`、full=24/deployment=21、无默认授权）。

| Q / AT | 环境 | 步骤 | 预期 | 实测与退出码 | 证据 | 结论 |
|---|---|---|---|---|---|---|
| Q90、Q96（08.3e 切层后有界编辑） | 隔离 | 全仓测试、acceptance session、P0/P1 定向、app 负载 | 审批范围绑定摘要/用户/层，替换前复核属主，拒绝未审批编辑 | `TestSwitchedSessionEdit`、`StructuredEdit`、`EditApprovalBoundToDigest` 等通过（定向与负载日志），acceptance session 742/0 | `acceptance/acceptance.md`、`p0p1-final.txt`、`gotest.txt`、`load/app-10.txt` | PASS |
| Q96（08.3f 切层后流式传输） | 隔离 | acceptance transfer、负载下 async cleanup | 分块/清理/两端校验/暂停恢复/未验证层拒绝 | acceptance transfer 672/0/3；负载下 `TestSwitchedSessionTransferAsyncCleanup -count=10` 10/10 PASS（280.756s，EXIT=0） | `acceptance/acceptance.md`、`load/cleanup/cleanup-10.txt`、`gotest.txt` | PASS |
| Q85、Q87、Q91、Q94、Q96（09–11） | 隔离 | 全仓测试、acceptance transfer/log、截断/续传定向 | 传输完整性校验、断点续传、日志/监听能力一致 | 全仓 EXIT=0；transfer 672、log 581 全过；截断源/续传 EOF 定向 PASS（0.134s） | `gotest.txt`、`acceptance/acceptance.md`、`p0p1-final.txt` | PASS |
| Q97、Q131（14 审批/计划基础） | 隔离 | P0/P1 定向（失败关闭、单次消费、策略拒绝、修订冲突） | 风险命令需审批、绑定计划/摘要、拒绝即不执行 | 定向 app 19 项全部 PASS（负载中 1.585s，EXIT=0） | `p0p1-final.txt`、`gotest.txt` | PASS |
| Q97、Q150（15 `mssh_plan`） | 隔离 | 工具注册/schema、计划修订冲突、审批后执行 | 计划-审批-执行绑定，修订变化不执行 | `TestPlanRevisionChangeConflictsBeforeExecution` 及 schema/契约测试 PASS；工具已注册且 full 预设含 `mssh_plan` | `p0p1-final.txt`、`q150.txt`、`gotest.txt` | PASS |
| Q144、Q145、Q150（16 `mssh_audit`） | 隔离 | 审计查询范围/过滤/分页/脱敏/导出拒绝、工具注册 | 查询按范围重新脱敏、隐藏链字段、拒绝导出与非法参数 | `QueryAuditScopingAndFilters` 等 PASS；`TestAuditToolFiltersPaginationAndRedaction` 等 PASS；`mssh_audit` 已注册 | `p0p1-final.txt`、`q150.txt`、`gotest.txt` | PASS |
| Q7–Q9、Q150（17 `mssh_host` 导入/增/改/删） | 隔离 | P0/P1 定向 + MCP 工具/schema + 策略 | 临时目标凭证仅限本次调用；动作枚举/参数严格；写无默认授权、删除按模式基线；预览/审批/修订冲突 | `TestHostChange*`、`TestTemporaryIPNeedsExplicitUserAndCredentialAndIsNotRegistered`、凭证模板/元数据定向全部 PASS（EXIT=0）；`mssh_host` 已注册 | `p0p1-final.txt`、`q150.txt`、`gotest.txt` | PASS |
| Q100、Q140（18 原生读） | 隔离 | 原生读定向、权限/身份门禁 | 仅只读、受策略与身份约束，不越权 | `TestNativeRead*` 等定向 PASS（EXIT=0）；身份门禁 `TestLayersVerifyAndUnknownIdentityPausesWrites` PASS | `p0p1-final.txt`、`identity-gate.txt` | PASS |
| Q100、Q140（19 原生写） | 隔离 | 逐动作审批、无默认授权、取消/错误/CLI 退出码定向 | 每个写动作独立审批、不凭默认授权、失败关闭 | `TestNativeWrite*` 6 项（含独立授权、敏感挂载、本地、审批审计、错误取消、CLI 退出码）PASS（EXIT=0） | `p0p1-final.txt`、`gotest.txt` | PASS |
| Q102、Q103（20 容器 stdin/持久 Shell） | 隔离 | acceptance container、全仓测试、远端 SFTP 定向 | 远端容器 stdin 与 shell 能力符合文档 | acceptance container 839/0/3；`TestTransferRemoteToLocalOverSFTP` 等 PASS | `acceptance/acceptance.md`、`gotest.txt`、`p0p1-final.txt` | PASS |
| Q58、Q75（21 压缩日志/有界读取） | 隔离 | acceptance log、全仓测试、负载 | 压缩/轮转/系统/容器源统一查询，本地有界缓冲与背压 | acceptance log 581/0/5；全仓 logsource/logwatch 测试通过 | `acceptance/acceptance.md`、`gotest.txt` | PASS |
| Q63、Q75（22 单次查询/行与事件语义） | 隔离 | acceptance log、全仓测试 | 行模式分页独立、上下文不跨源、字节预算可续 | acceptance log 581/0/5；全仓查询测试通过 | `acceptance/acceptance.md`、`gotest.txt` | PASS |
| Q148–Q153、Q218（23 工具目录/预设/发现范围/schema） | 隔离 | 目录映射与预设精确基线测试、acceptance mcp、文档审查 | 23 个独立工具名 + 既有 `mssh_command` = 24 注册；预设 exact baseline；discover 不扩权；Q218 需环境 | `TestV1CatalogEntriesMapToRegisteredTools`、`TestPresetsPublishExactBaseline` PASS（0.495s，EXIT=0）；full=24、deployment=21；acceptance mcp 224/0/2；Q218 NOT VERIFIED | `q150.txt`、`acceptance/acceptance.md`、`gotest.txt` | Q148–Q153 PASS；Q218 NOT VERIFIED |
| Q134、Q143（24 钥匙串/凭据写入） | 隔离 | acceptance security、全仓测试 | 文件库凭据写入/轮换、绑定校验；系统钥匙串需真实环境 | acceptance security 861/0/3；隔离凭据/模板测试通过；真实 Keychain 用例跳过（NOT VERIFIED） | `acceptance/acceptance.md`、`gotest.txt` | 隔离 PASS；真实 Keychain NOT VERIFIED |
| Q201（覆盖率 85%/模块目标） | 隔离 | 覆盖率命令 + 语句/行统计 | 总体 ≥85%、模块达标 | 命令 EXIT=0；语句 89.7%、行 90.4%，各模块达标 | `coverage-func.txt`、`coverage-lines.txt`、`coverage.out` | PASS |
| Q205×2、Q209、Q212、Q215、Q216、Q217、Q218、Q219、Q220、Q199 | 环境受限 | acceptance 报告未验证项 | 真实平台/权限/发布能力 | 均 NOT VERIFIED，不计通过 | `acceptance/acceptance.md` | NOT VERIFIED |

### D7/D2/D8 修复独立复验

| 项 | 步骤 | 预期 | 实测与退出码 | 证据 | 结论 |
|---|---|---|---|---|---|
| D7 全仓/定向 | `-run '^TestCovCli2DaemonStatusAndLifecycle$' -count=300 ./internal/cli`；后台负载下同命令；`TestConnWatchStopWinsOverLaterCancel -count=20`；全仓普通/验收/覆盖率 | 无 `connection closed` 抖动，取消到期不关闭新连接 | 裸跑 ok 2.158s；负载下 ok 1.949s；单元回归 ok 0.355s；全仓普通、覆盖率、acceptance 均通过 | `d7-cli300.txt`、`d7-unit.txt`、`gotest.txt`、`acceptance/acceptance.md` | PASS（D7 关闭） |
| D2 普通输出去噪 | `TestRunFileProbeIgnoresLeadingChildSetpgidNoise`/`TestRunStripsLeadingSetpgidNoiseForStrictProbes` -count=5 -v；`TestSessionIdentityProbeIgnoresInterleavedSetpgidNoise` -count=3；acceptance ssh/log | 普通 Run 输出剥离完整 setpgid 行、保留非诊断文本；身份探针不被误拒 | 定向 ok 0.553s / 2.104s；全仓、acceptance ssh 235 与 log 581 全过 | `d2-termx.txt`、`d2-app.txt`、`acceptance/acceptance.md` | PASS（D2 关闭） |
| D8 身份探针 wrapper 行 | `TestRunStateAcceptsRecoveryEndMarkerWithoutStartMarker -count=50`；`TestRunSwitchesUserWithPasswordAndMFA -count=20`；`TestNewSessionAppliesLoginProfile -count=10`；负载组（login×20 + app×10 + event×500 + POC03×5）；`TestPOC03_MultiLevelLogin`；身份门禁 | 探针 start 丢失时以恢复 end marker 判定 NeverStarted 并仅对幂等身份探测重试一次，不自动重试任意命令 | 单元 ok 0.351s；login×20 ok 16.137s；app×10 ok 8.180s；负载组全部 EXIT=0（app 8.444s、login 16.844s、event 4.904s、POC03 27.464s）；POC03 5.594s；身份门禁 0.692s；acceptance 全过 | `d8-unit.txt`、`d8-login20.txt`、`d8-app10.txt`、`load/d8/`、`poc03.txt`、`identity-gate.txt` | PASS（D8 关闭） |

### P0/P1 风险点复验（负载下）

| 风险点 | 用例 | 结果 | 证据 |
|---|---|---|---|
| 审批绑定/单次/过期/修订冲突 | PlanRevision、HostChangeApprovalBinding/Expiry/Revision、PolicyAsk、NativeWrite 审批/独立授权/错误取消/CLI 退出码 | 全部 PASS，EXIT=0 | `p0p1-final.txt` |
| 凭据最小化与模板 | 临时目标仅本次调用凭证、凭证元数据工具、模板 | 全部 PASS，EXIT=0 | `p0p1-final.txt` |
| 身份变化/切层失败关闭 | POC03 多层登录、未知身份暂停写、身份噪声恢复、未知层拒绝 | 全部 PASS（含负载），EXIT=0 | `p0p1-final.txt`、`poc03.txt`、`identity-gate.txt`、`load/cleanup/cleanup-10.txt` |
| 审计脱敏/范围/过滤 | QueryAuditScopingAndFilters、AuditToolFiltersPaginationAndRedaction | 全部 PASS，EXIT=0 | `p0p1-final.txt` |
| 越权拒绝 | Watch/Checkpoint 越权、HostChange 拒绝、NativeRead 授权、截断源与续传 EOF、传输截断 | 全部 PASS，EXIT=0 | `p0p1-final.txt` |

未发现新的产品 P0/P1（或 P2）问题；观察到的失败/拒绝均为 fail-closed，无越权成功。

### 已知 flaky 与负载

| 测试 | 裸跑 | 负载/并发复跑 | 判读 |
|---|---|---|---|
| `internal/app TestSessionAsyncRelay` | 全仓与 acceptance 通过；合并 app 负载电池中通过 7 次 | 合并 app 电池、cleanup 负载组均无失败 | 不再复现；前轮 D2/D3/D8 修复后负载下未失败；保留为残余风险观察项，非阻断 |
| `internal/app TestSwitchedSessionEditApprovalBoundToDigest` | 全仓通过；合并 app 电池通过 8 次 | 无失败 | 不再复现；残余风险观察项 |
| `internal/login TestRunSwitchesUserWithPasswordAndMFA` | -count=20 ok 16.137s | 负载组 -count=20 ok 16.010s / 16.844s | D2 关闭；不复现 |
| `internal/event TestConcurrent_PublishersAndSubscribers` | -count=500 ok（裸跑/负载均 EXIT=0） | 负载组 -count=500 ok 4.904s/5.350s | D5 关闭；不复现 |
| `internal/app TestSwitchedSessionTransferAsyncCleanup`（含 corrupt） | acceptance/全仓通过 | 负载下 -count=10 全部 PASS（280.756s） | D3 已知残余不复现；P3 观察项 |

负载说明（非产品缺陷，记录供复现参考）：`load.sh` 并发运行 11 项 app 测试 ×10、login MFA ×20、event ×500、POC03 ×5 时，合并 app 电池**超过 go test 默认 10m 超时**（`panic: test timed out after 10m0s`，EXIT=1；已完成 84 个顶层 PASS、0 个 FAIL，中断于 `TestSwitchedSessionTransferAsyncCleanup/corrupt` 12s 处），日志 `load/app-10.txt`。将其中在跑的 cleanup 测试单独在同等负载下重跑 `-count=10 -timeout 15m` 为 10/10 PASS（EXIT=0，280.756s，`load/cleanup/cleanup-10.txt`）；D8 的 app×10 在负载组中 8.444s PASS。判读为负载电池规模与默认超时所致，不是断言失败或产品挂死；复现大电池应显式 `-timeout` 或分批。

## 缺陷与复测

### D9（P2，本轮新增，开放，阻断签收）全仓 `-race` 因测试代码数据竞争失败

- 位置：`internal/cli/coverage_cli2_daemon_test.go:159`（测试 goroutine 轮询 `out.String()`）与 `internal/cli/daemon.go:241`（`newDaemonRunCmd` 的 goroutine `fmt.Fprintln(stdout, "mssh daemon listening on", d.Addr())`）；测试把同一个未加锁的 `bytes.Buffer` 既作为 stdout 写入又在主测试 goroutine 并发读取（`cmd.SetOut(&out)`、`--out &out`），`errOut` 同类。测试文件来自 QA 覆盖率提交 `cac9460`（非 `6cd2a42`）。
- 最短复现：`go test -race -count=1 ./internal/cli`（或全仓 `go test -race -count=1 ./...`）→ `--- FAIL: TestCovCli2DaemonRunForegroundAndLogFile`、`testing.go:1867: race detected during execution of test`，4 个 `WARNING: DATA RACE`（`bytes.Buffer.Write/.grow` vs `bytes.Buffer.String`），EXIT=1。证据 `docs/reports/phase-14/evidence/b6d133b/gorace.txt`。
- 期望：按 `CONTRIBUTING.md:9` 全仓 `go test -race ./...` 通过。
- 实际：72 包 ok，`internal/cli` FAIL（real 204.48s），全仓 EXIT=1。
- 影响：阻断 `-race` 门禁/CI 发布检查；不涉及实现代码竞态，普通 `go test ./...`、覆盖率命令、`make acceptance` 均通过（EXIT=0），不改变 D7/D8 产品修复的验证结论。
- 修复建议：把该测试的 stdout 断言改为线程安全方式（互斥保护的 buffer、或通过日志文件/安全 channel 判断 listening 后再读取；避免无锁 `bytes.Buffer` 跨 goroutine 读写），修复后须重跑全仓 `-race` 与 `-count=300` 定向。本轮未改任何实现/测试代码。
- 状态：开放，待开发/QA 修复后由独立验收重跑。

### D1–D8 状态（b6d133b 复验）

| 缺陷 | 前轮严重度/位置 | 本轮复验结果 | 状态 |
|---|---|---|---|
| D1 总体覆盖率未达 85% | P1，`docs/reports/phase-14/independent-acceptance-cbcddb8.md` | 覆盖率命令 EXIT=0；语句 89.7%、行 90.4%，模块全达标 | 关闭 |
| D2 负载下登录/身份验证间歇失败（setpgid 噪声、普通输出去噪） | P2，`internal/termx`/`internal/login`/`internal/session` | setpgid 去噪定向通过；login×20（裸跑+负载）、acceptance 全过 | 关闭 |
| D3 负载下会话层/租约身份验证误拒 | P2，`internal/session`/`internal/app` | 负载下 cleanup×10 10/10 PASS、POC03×5、D8 负载组全过；app 合并电池 0 FAIL | 关闭 |
| D4 取消异步上传清理残留 `.mssh-part` | P2，`internal/app` 文件传输 | 全仓/acceptance 通过；合并负载电池中 AsyncUploadLeaseEpoch 各轮通过、无失败 | 关闭 |
| D5 event 测试 gap marker 记账 | P3，`internal/event/concurrent_test.go` | `-count=500` 裸跑与负载均 PASS（4.904s/5.350s） | 关闭 |
| D6 追踪表/报告计数陈旧 | P3，`traceability.md`、phase-06 报告 | Q150/phase-06 已更新为 24=23+`mssh_command`、full=24；Q201 行 cli 历史快照 89.4 vs 实测 91.8 仍偏低（P3 注记，建议主控更新） | 关闭（留 P3 文档注记） |
| D7 `Conn.watch` ctx 到期关闭新 IPC 连接 | P2，`internal/ipc/conn.go` | 修复 `6cd2a42`；`-count=300` 裸跑 2.158s、负载 1.949s、单元回归 ×20 通过；全仓普通/覆盖率/验收通过 | 关闭 |
| D8 身份探针 wrapper 行被嵌套 shell 冲刷 | P2，`internal/termx`/`internal/login`/`internal/session` | 修复 `6cd2a42`（NeverStarted 恢复 + 幂等身份探针单次重试）；login×20/app×10 裸跑与负载通过；POC03/身份门禁通过 | 关闭 |
| D9 全仓 `-race` 测试代码数据竞争 | P2（本轮新增） | 见上 | **开放** |

## 未满足条件

1. D9 未修复：全仓 `go test -race -count=1 ./...` EXIT=1（`internal/cli` FAIL）。这是当前唯一阻断门禁的失败。
2. Q218 与验收报告 11 项环境受限项仍为 NOT VERIFIED（Q205×2、Q209、Q212、Q215、Q216、Q217、Q218、Q219、Q220、Q199），不得记为通过。

## 残余风险

- `-race` 门禁在 D9 修复前不通过；修复后仍需复跑全仓 `-race` 与验收，避免只是消除当前失败而留下同类无锁 buffer 测试。
- 真实平台未覆盖：原生 Windows/Linux 服务、真实 Keychain、真实容器/K8s、真实远端 Linux/多 Shell/跳板矩阵、正式签名与在线发布（NOT VERIFIED）。本地隔离结果不能推断这些环境。
- 高并发负载下合并 11 项 app 电池会超过 go test 默认 10m 超时（84 PASS/0 FAIL 后被超时中断）；非断言失败但复现需显式 `-timeout` 或拆分，且 app/login/event 的极端负载稳定性仅在本机 10 CPU 下观察。
- 前轮记录的负载敏感残余观察项（AsyncRelay/EditApprovalBoundToDigest/corrupt）本轮未复现，但仍作为残余风险保留。
- `traceability.md` Q201 行 cli 模块数值 89.4 与实测 91.8 不一致（P3 文档注记），以及共享状态表/remaining-v1 14d/Q150 结论仍待主控更新。

## 通过/失败/阻塞/未通过统计与证据路径

- 基础门禁 10 项：9 通过、1 失败（全仓 `-race`）；静态 5 项+build 全过；`go test ./...`、覆盖率、acceptance 全过。
- 验收套件：9/9 PASS；用例 5036（5017 通过、0 失败、19 跳过）；环境受限未验证 11 项（不计通过）。
- Q/AT：08.3e/08.3f、09–11、14–24（除 Q218 与真实 Keychain 部分）PASS；Q201 PASS；Q218 及环境受限项 NOT VERIFIED；无 BLOCKED（除 D9 外无阻塞）。
- 缺陷：D1–D8 关闭；D9 P2 开放（阻断签收）；无产品代码 P0/P1/P2 缺陷。
- 证据根目录：`docs/reports/phase-14/evidence/b6d133b/`（`static.txt`、`gotest.txt`、`gorace.txt`、`coverage-raw.txt`、`coverage.out`、`coverage-func.txt`、`coverage-lines.txt`、`acceptance.txt`、`acceptance/`、`d7-*.txt`、`d2-*.txt`、`d8-*.txt`、`q150.txt`、`poc03.txt`、`identity-gate.txt`、`p0p1-final.txt`、`load/`）；原始日志同时在 `/tmp/qa-b6/`。
- 主控共享状态表建议更新行（本报告不修改共享表）：
  - `docs/requirements/traceability.md` Q150 行：独立验收 PASS（b6d133b）：24 注册 = 23 目录独立名 + 既有 `mssh_command`；full=24、deployment=21；`TestV1CatalogEntriesMapToRegisteredTools`/`TestPresetsPublishExactBaseline` 通过；Q218 NOT VERIFIED。
  - `docs/requirements/traceability.md` Q201 行：独立复验（b6d133b）覆盖率命令 EXIT=0，语句 89.7%、估算行 40177/44433=90.4%，模块达标（cli 实测 91.8，文档快照 89.4 待更新）；14d 仍因 D9（`-race` 测试数据竞争）待修复后签收。
  - `docs/tasks/progress.md` 14d 行：独立验收 b6d133b **NOT READY**；唯一阻断 D9 P2（`internal/cli/coverage_cli2_daemon_test.go:159`/`daemon.go:241` 测试 buffer 数据竞争，`go test -race ./...` EXIT=1）；其余静态/普通测试/覆盖率/acceptance(9/9、5036 用例 0 失败)/D7/D2/D8/P0-P1 定向通过；D1–D8 关闭；证据 `docs/reports/phase-14/evidence/b6d133b/`。
  - `docs/plans/remaining-v1.md` 14d/相关行：b6d133b 复验除全仓 `-race` 外通过；待 D9 修复后复核签收；Q218/真实平台 NOT VERIFIED 保持。

## 声明

本报告仅基于隔离夹具与固定候选 `b6d133b` 的独立复跑结果；未在真实主机/凭据/生产环境执行，未修改实现代码、测试代码、验收标准与共享状态表，未推送 main，未授予发布。D9 修复并由独立验收复跑全仓 `go test -race -count=1 ./...` 通过前，不能判定 14d 通过或可正式发布。证据目录中为脱敏的本地测试输出。
