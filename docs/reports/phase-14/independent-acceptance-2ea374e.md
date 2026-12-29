# MSSH V1.0 Phase 14 独立验收报告（修复候选 2ea374e）

- 候选提交：`2ea374e66cf4f809d4a701050309ea3f0dcfa478`（main HEAD；代码修复 `563b909` D10、`c36fd10` D11、`26ae22f` D12；其后为文档提交 `2ea374e`）
- 独立工作树/分支：`/Users/nasyuu/Code/mcp_ssh-wt/qa-c36fd10`，`feature/qa-2ea374e`（基于 2ea374e；不修改实现代码、不修改测试代码、不修改验收标准与共享状态表、不推送 main；仅新增本报告与 `docs/reports/phase-14/evidence/2ea374e/`）
- 日期：2026-12-30；验收人：Agent 7 独立验收（qa-verifier）
- 开发者自测引用：`docs/reports/phase-14/remediation-48fbf74-followup.md` 第六节（D10/D11/D12）、`docs/reports/phase-14/independent-acceptance-b6d133b.md`（D9 发现与其余门禁）、`docs/requirements/traceability.md` Q150（:156）/Q201（:207）、`docs/testing/test-plan.md`（:19 覆盖目标）
- 环境：macOS 27.3 build 26C62，darwin/arm64，10 CPU；go1.27.5；golangci-lint 2.16.0；staticcheck 2026.2.2；模型 deepseek-flash；全部为仓库内隔离夹具（回环 SSH、临时文件库、假容器/K8s 后端），无真实主机、真实凭据或个人配置

## 结论

**不通过（NOT READY，Phase 14d 暂不能签收）。** 本轮唯一阻断项为新增缺陷 **D13（P1，Q201 覆盖率模块目标未达）**：覆盖率命令 EXIT=0，总体语句覆盖 **89.7%**、估算行覆盖 **40179/44441 = 90.4%** 均达标，各模块除 `internal/sshx` 外均达标；但 **sshx 语句覆盖率 83.6%、估算行 483/577 = 83.7%，低于 `docs/testing/test-plan.md:19` 规定的“SSH 管理 ≥85%”模块目标**（b6d133b 复验时为 85.2%/85.3%，本次 563b909/c36fd10/26ae22f 在 `internal/sshx/sshx.go` 的 Signal/StartExec/Dial 改动使其降至目标线下）。Q201 因此 **NOT MET**，按验收标准不能签收。

其余门禁全部通过：静态检查全过；全仓普通 `go test -count=1 ./...` EXIT=0（73 包 ok）；全仓 `go test -race -count=1 ./...` **连续三轮 EXIT=0（73 包 ok、0 DATA RACE）**；`make acceptance` **9/9 套件 PASS、0 失败、EXIT=0**（5039 用例：5020 过、0 败、19 跳；11 项环境受限 NOT VERIFIED）；**D9、D10、D11、D12 均经定向与全仓复跑确认关闭**；D8/D2 定向回归、POC03×30、身份门禁、P0/P1 安全定向与 Q150 均通过；未发现审批绕过、凭据泄露、越权放行或审计脱敏缺口。若补足 `internal/sshx` 覆盖并使 Q201 模块目标达标，本报告其余结论支持签收。

## 任务、范围与排除

- 任务：在固定候选 `2ea374e` 上独立复验 Phase 14d 门禁、D9（测试 buffer 数据竞争）、D10（switched session 下载身份探针）、D11（executor 中断超时）、D12（池化连接被拨号 ctx 关闭）修复与登记；并复核 08.3e/08.3f、09–11、14–24 的 Q/AT（重点 17 `mssh_host` 动作/schema、15 `mssh_plan`、16 `mssh_audit`、19 原生写逐动作审批、23 工具目录 24 注册 = 23 目录独立名 + `mssh_command`、Q218 与真实环境项）。
- 范围：本地隔离夹具与固定提交 2ea374e；不实现被验收功能，不改实现/测试代码、验收标准和共享状态表。
- 排除：真实远端 Linux/多 Shell/跳板矩阵、原生 Windows/Linux 服务、真实 Keychain、真实容器/K8s 集群、72 小时连续运行、模型评测与正式签名/在线发布，均因环境缺失记 NOT VERIFIED（见 acceptance 报告 11 项）。

## 前置、重放与清理

- 前置：`git fetch origin` 后确认 main HEAD = `2ea374e66cf4f809d4a701050309ea3f0dcfa478`；新建独立 worktree/branch，工作树干净；`git diff b6d133b..2ea374e` 复核显示实现代码变更仅 `internal/login/login.go`、`internal/sshx/sshx.go`，其余为回归测试与文档/验收报告。
- 全部命令在 `/tmp/qa-2ea/` 留存原始输出并复制到证据目录；耗时来自 `/usr/bin/time` 或测试自身 `real`；复验期间本机另有主控全仓 race 进程并行运行（带载条件）。
- 清理：`make acceptance` 与定向测试使用 `t.TempDir()`/独立回环端口并结束关闭；验收结束无遗留 `go test` 进程。
- 重放命令：
  - `gofmt -l .`；`gofmt -s -l .`；`go vet ./...`；`staticcheck ./...`；`golangci-lint run ./...`；`go build ./...`
  - `go test -count=1 ./...`
  - `go test -race -count=1 ./...`（连续 3 轮）
  - `ACCEPTANCE_OUT=/tmp/qa-2ea/acceptance make acceptance`
  - `go test -count=1 -p 1 -coverprofile=/tmp/qa-2ea/coverage.out ./...`；`go tool cover -func=/tmp/qa-2ea/coverage.out`；将 profile 首行改为 `mode: atomic` 后 `awk -f scripts/coverage-lines.awk` 计算估算行覆盖
  - D9–D12、D8/D2、P0/P1 定向命令见下文表格与证据日志文件名

## 基础门禁

| 检查 | 环境 | 命令 | 预期 | 实测与退出码 | 证据 |
|---|---|---|---|---|---|
| 格式 | 隔离 worktree | `gofmt -l .`；`gofmt -s -l .` | 无输出 | 无输出，EXIT=0 | `static.txt` |
| vet/staticcheck/lint/build | 同上 | `go vet ./...`；`staticcheck ./...`；`golangci-lint run ./...`；`go build ./...` | 0 issues / 成功 | 全过，`0 issues.`，EXIT=0 | `static.txt` |
| 全仓普通测试 | 同上 | `go test -count=1 ./...` | 全 ok | EXIT=0，73 包 ok、0 FAIL，real 138.39s | `gotest.txt` |
| 全仓竞态测试（3 轮） | 同上（带并行负载） | `go test -race -count=1 ./...` ×3 | 全 ok、无 DATA RACE | **三轮均 EXIT=0，73 包 ok、0 FAIL、0 DATA RACE**；real 191.65s / 184.49s / 187.24s | `gorace1.txt`、`gorace2.txt`、`gorace3.txt` |
| 覆盖率命令 | 同上 | 见上 | 全 ok | EXIT=0，73 包 ok、0 FAIL；语句总 89.7%、估算行 40179/44441=90.4%；**sshx 模块 83.6%/83.7% 未达 85** | `coverage-raw.txt`、`coverage.out`、`coverage-func.txt`、`coverage-lines.txt` |
| 验收套件 | 同上 | `ACCEPTANCE_OUT=/tmp/qa-2ea/acceptance make acceptance` | 全 PASS | EXIT=0，9/9 套件 PASS；5039 用例（5020 过、0 败、19 跳）；11 项 NOT VERIFIED | `acceptance.txt`、`acceptance/` |

### 验收套件明细（独立复跑）

| 套件 | 状态 | 通过 | 失败 | 跳过 |
|---|---|---|---|---|
| ssh | PASS | 238 | 0 | 0 |
| session | PASS | 742 | 0 | 0 |
| transfer | PASS | 672 | 0 | 3 |
| log | PASS | 581 | 0 | 5 |
| container | PASS | 839 | 0 | 3 |
| k8s | PASS | 863 | 0 | 3 |
| mcp | PASS | 224 | 0 | 2 |
| security | PASS | 861 | 0 | 3 |
| performance | PASS | 0 | 0 | 0 |

（`acceptance/acceptance.md` 标题为“开发自测”，但由本次独立 `make acceptance` 在候选 2ea374e 上生成，提交/分支与证据一致；`make acceptance` EXIT=0。）

### 覆盖率（Q201）

- 总体：语句覆盖 **89.7%**（目标 85%）、估算行覆盖 **40179/44441 = 90.4%**（目标 85%），覆盖率命令 EXIT=0、73 包 ok。
- 分模块语句覆盖（`go test` coverage 输出）：approval 99.0（≥95）、vault 96.3（≥95）、redact 97.4（≥95）、policy 100.0（≥95）；session 90.6（≥90）、task 90.8（≥90）、config 91.0（≥90）；files 90.5（≥85）、transfer 87.8（≥85）、logsource 91.5（≥85）、logwatch 90.0（≥85）、mcpserver 89.0（≥85）；**sshx 83.6（<85，未达标）**；cli 91.8（≥80）、container 81.3（≥80）、cluster 89.3（≥80）；tui 89.5（≥70）；app 85.2。
- 估算行（`scripts/coverage-lines.awk`）：total 40179/44441 = 90.4%；**`mssh/internal/sshx 483/577 = 83.7%`（<85，未达标）**；其余模块均达标（app 86.3、cli 92.6、container 83.6、cluster 89.6、mcpserver 93.8、files 90.6、transfer 88.1、logsource 91.8、logwatch 89.7、session 90.7、approval 99.0、vault 96.6、redact 97.9、policy 100.0、tui 89.8）。
- 对照：b6d133b 时 sshx 为语句 85.2%、估算行 488/572=85.3%，本次降至 83.6%/83.7%，是 2ea374e 新增/改动 sshx 代码（`started` 等待、`Signal` 分支、`Dial` 生命周期）带来的覆盖缺口。低覆盖函数（`coverage-func.txt`）：`finishExec` 61.9%、`loadSigner` 65.4%、`buildAuthMethods` 66.0%、`Stop` 70.0%、`WriteInput` 72.7%、`Signal` 73.7%、`dialHop` 74.1%、`StartExec` 82.7%。Q201 模块目标未达 → 登记 **D13（P1）**。

## Q/AT 复核

环境均为隔离夹具；候选 2ea374e 相对 b6d133b 未改动 08.3–24 的业务实现（仅 login/sshx 时序与连接生命周期修复及文档），前轮 cbcddb8/48fbf74/b6d133b 已审的实现与 schema（`mssh_host` 动作/schema、`mssh_plan`、`mssh_audit`、原生写逐动作审批与无默认授权、工具目录 23+1）在本轮以全仓测试、acceptance、P0/P1 与 Q150 定向复核。

| Q / AT | 环境 | 步骤 | 预期 | 实测与退出码 | 证据 | 结论 |
|---|---|---|---|---|---|---|
| Q90、Q96（08.3e 切层后有界编辑） | 隔离 | 全仓测试、acceptance session、P0/P1 定向 | 审批绑定摘要/用户/层，拒绝未审批编辑 | 全仓 EXIT=0；acceptance session 742/0；`TestSwitchedSessionEdit` 等定向 PASS | `gotest.txt`、`acceptance/`、`p0p1.txt` | PASS |
| Q96（08.3f 切层后流式传输） | 隔离 | 全仓测试、acceptance transfer、D10 定向 | 分块/清理/两端校验/暂停恢复/未验证层拒绝 | acceptance transfer 672/0/3；`TestSwitchedSessionTransferAsyncPauseResume -race -count=10` 20/20 PASS；全仓含 race×3 PASS | `acceptance/`、`d10-pause-race10.txt`、`gotest.txt` | PASS |
| Q85、Q87、Q91、Q94、Q96（09–11） | 隔离 | 全仓测试、acceptance transfer/log、P0/P1 定向 | 传输完整性、断点续传、日志/监听一致性 | 全仓 EXIT=0；transfer 672、log 581 全过；截断源/续传 EOF 定向 PASS | `gotest.txt`、`acceptance/`、`p0p1.txt` | PASS |
| Q97、Q131（14 审批/计划基础） | 隔离 | P0/P1 定向（失败关闭、单次消费、策略拒绝、修订冲突） | 风险命令需审批、绑定计划/摘要、拒绝即不执行 | app 17 项定向 PASS（`p0p1.txt`），全仓/race/acceptance PASS | `p0p1.txt`、`gotest.txt` | PASS |
| Q97、Q150（15 `mssh_plan`） | 隔离 | 工具注册/schema、计划修订冲突、审批后执行 | 计划-审批-执行绑定，修订变化不执行 | `TestPlanRevisionChangeConflictsBeforeExecution` PASS；`full` 含 `mssh_plan`；Q150 定向 PASS | `p0p1.txt`、`q150.txt`、`gotest.txt` | PASS |
| Q144、Q145、Q150（16 `mssh_audit`） | 隔离 | 审计查询范围/过滤/分页/脱敏/导出拒绝、工具注册 | 按范围重新脱敏、隐藏链字段、拒绝导出与非法参数 | `TestQueryAuditScopingAndFilters`、`TestAuditToolFiltersPaginationAndRedaction` PASS；`mssh_audit` 已注册 | `p0p1.txt`、`q150.txt`、`gotest.txt` | PASS |
| Q7–Q9、Q150（17 `mssh_host`） | 隔离 | P0/P1 定向 + MCP 工具/schema + 策略 | 临时凭据仅本次调用；动作枚举/参数严格；写无默认授权、删除按模式基线；预览/审批/修订冲突 | `TestHostChange*`、临时 IP、凭据模板/元数据、`TestHostChangeMCP*` 定向 PASS（`p0p1.txt`）；`mssh_host` 注册于 full（24） | `p0p1.txt`、`q150.txt`、`gotest.txt` | PASS |
| Q100、Q140（18 原生读） | 隔离 | 原生读定向、身份门禁 | 仅只读、受策略与身份约束，不越权 | `TestNativeRead*` 3 项 + `TestLayersVerifyAndUnknownIdentityPausesWrites`（session，`-race`）PASS | `p0p1.txt`、`identity-gate.txt` | PASS |
| Q100、Q140（19 原生写） | 隔离 | 逐动作审批、无默认授权、取消/错误/CLI 退出码定向 | 每个写动作独立审批、不凭默认授权、失败关闭 | `TestNativeWrite*` 6 项 PASS，全仓/acceptance PASS | `p0p1.txt`、`gotest.txt`、`acceptance/` | PASS |
| Q102、Q103（20 容器 stdin/持久 Shell） | 隔离 | acceptance container、全仓测试 | 远端容器 stdin 与 shell 能力符合文档 | acceptance container 839/0/3；全仓 PASS（前轮已审实现） | `acceptance/`、`gotest.txt` | PASS |
| Q58、Q75（21 压缩日志/有界读取） | 隔离 | acceptance log、全仓测试 | 压缩/轮转/系统/容器源统一查询，本地有界缓冲与背压 | acceptance log 581/0/5；全仓 logsource/logwatch PASS | `acceptance/`、`gotest.txt` | PASS |
| Q63、Q75（22 单次查询/行与事件语义） | 隔离 | acceptance log、全仓测试 | 行模式分页独立、上下文不跨源、字节预算可续 | acceptance log 581/0/5；全仓查询测试 PASS | `acceptance/`、`gotest.txt` | PASS |
| Q148–Q153、Q218（23 工具目录/预设/schema） | 隔离 | 目录映射与预设精确基线测试、acceptance mcp、文档审查 | 23 个独立工具名 + 既有 `mssh_command` = 24 注册；预设 exact baseline；discover 不扩权；Q218 需模型评测环境 | `TestV1CatalogEntriesMapToRegisteredTools`、`TestPresetsPublishExactBaseline` PASS（0.418s，EXIT=0）；full=24、deployment=21；acceptance mcp 224/0/2 | `q150.txt`、`acceptance/` | Q148–Q153 PASS；Q218 NOT VERIFIED |
| Q134、Q143（24 钥匙串/凭据写入） | 隔离 | acceptance security、全仓测试 | 文件凭据库写入/轮换/绑定；系统钥匙串需真实环境 | acceptance security 861/0/3；隔离凭据/模板测试 PASS；真实 Keychain 用例跳过 | `acceptance/`、`gotest.txt` | 隔离 PASS；真实 Keychain NOT VERIFIED |
| Q201（覆盖率 85%/模块目标） | 隔离 | 覆盖率命令 + 语句/行统计 | 总体 ≥85%、各模块达标 | 命令 EXIT=0；总语句 89.7%、行 90.4%；**sshx 83.6%/83.7% < 85**，其余模块达标 | `coverage-raw.txt`、`coverage-lines.txt`、`coverage-func.txt`、`coverage.out` | **FAIL（D13）** |
| Q205×2、Q209、Q212、Q215、Q216、Q217、Q218、Q219、Q220、Q199 | 环境受限 | acceptance 报告未验证项 | 真实平台/权限/发布能力 | 均 NOT VERIFIED，不计通过 | `acceptance/acceptance.md` | NOT VERIFIED |

### D9–D12 修复独立复验

| 项 | 步骤 | 预期 | 实测与退出码 | 证据 | 结论 |
|---|---|---|---|---|---|
| D9 测试 buffer 数据竞争（2e41494，`covCli2SyncBuffer`） | `TestCovCli2DaemonRunForegroundAndLogFile -race -count=300`；`TestConnWatchStopWinsOverLaterCancel -race -count=20`；全仓普通/race×3/验收/覆盖率 | 无 DATA RACE、无 `connection closed` 抖动 | cli 300 次 ok 11.179s EXIT=0；ipc 单元 ok 1.594s EXIT=0；全仓 race 三轮 0 DATA RACE；普通/验收/覆盖率 EXIT=0 | `d9-cli-race300.txt`、`d9-ipc-unit.txt`、`gorace1-3.txt` | PASS（D9 关闭） |
| D10 登录提示判定（563b909，等待真实凭据提示） | 全仓 race×3；`TestSwitchedSessionTransferAsyncPauseResume -race -count=10`；app 整包 race；`TestLoginPromptsWaitForDelayedCredentialAndShell`/`TestRunSkipVerify -race -count=5`；`TestRunSwitchesUserWithPasswordAndMFA -race -count=20` | 不再出现 user "ops" vs "appuser" 与登录探针失败 | 全仓 race 三轮 EXIT=0；pause/resume 20 子测试 PASS（221.524s）；app 整包 race EXIT=0（179.787s）；login prompt 回归 PASS（17.607s）；MFA×20 PASS（17.740s） | `gorace1-3.txt`、`d10-pause-race10.txt`、`app-race.txt`、`d10-login-prompt-race5.txt`、`d8-login-mfa-race20.txt` | PASS（D10 关闭） |
| D11 exec 信号 started 门控（c36fd10） | `TestExecExecutorInterruptThroughEngine -race -count=20`；executor 整包 race×5；`TestStartExecSignalStopsTheCommand`/`TestStartExecImmediateSignalIsDelivered -race -count=20`；全仓 race×3 | 取消不再 10s 超时，即时信号不丢失 | interrupt×20 PASS 1.767s；executor 整包 race×5 PASS 33.080s；sshx 信号/即时信号/Dial 回归 race×20 PASS 12.192s；全仓 race 三轮 PASS | `d11-interrupt-race20.txt`、`d11-exec-pkg-race5.txt`、`d12-sshx-signal-dial-race20.txt`、`gorace1-3.txt` | PASS（D11 关闭） |
| D12 拨号 ctx 与连接生命周期解耦（26ae22f） | `TestBatchAndWorkflowAPIRoutes -race -count=20`；`TestDialContextCancellationAfterConnectKeepsConn -race -count=20`；全仓 race×3；普通/验收 | 池化连接不被首个请求 ctx 关闭，下一步不出现 EOF/closed | api race×20 PASS 7.893s；sshx dial/信号回归 race×20 PASS 12.192s；全仓 race 三轮 PASS；普通 go test EXIT=0；acceptance 9/9 | `d12-api-race20.txt`、`d12-sshx-signal-dial-race20.txt`、`gorace1-3.txt`、`acceptance/` | PASS（D12 关闭） |

### D8/D2 定向回归与已知 flaky

| 测试 | 本轮步骤 | 结果 | 判读 |
|---|---|---|---|
| `internal/login TestRunSwitchesUserWithPasswordAndMFA`（D8 家族） | `-race -count=20`；全仓普通/race×3；acceptance ssh/log | ok 17.740s，EXIT=0；全仓/验收全过 | 不再复现；D8 保持关闭（残余观察项） |
| `internal/app TestNewSessionAppliesLoginProfile`（D8 家族） | `-race -count=10`；全仓/acceptance | ok 11.449s，EXIT=0；全仓/验收全过 | 不再复现 |
| `internal/termx` 噪声恢复/去噪（D2/D8） | `TestRunStateAcceptsRecoveryEndMarkerWithoutStartMarker -race -count=50`；setpgid 噪声 2 项 `-race -count=5`；`TestPOC03_MultiLevelLogin -race -count=30` | 全部 EXIT=0（1.407s / 1.673s / 160.745s） | 通过 |
| `internal/app` 身份探针噪声（D2 家族） | `TestSessionIdentityProbeIgnoresInterleavedSetpgidNoise -race -count=3`；身份门禁 `-race` | EXIT=0（4.220s / 1.853s） | 通过 |
| `internal/app TestSessionAsyncRelay` | 全仓普通/race×3、acceptance session | 均 PASS，未复现 | 残余观察项，非阻断 |
| `internal/app TestSwitchedSessionEditApprovalBoundToDigest` | 全仓普通/race×3、acceptance session | 均 PASS，未复现 | 残余观察项，非阻断 |
| `internal/event TestConcurrent_PublishersAndSubscribers` | 全仓普通/race×3、acceptance log、前轮 b6 `-count=500` | 均 PASS（前轮 500 次 PASS） | 残余观察项；D5 保持关闭 |
| `TestSwitchedSessionTransferAsyncPauseResume`（D10 症状） | 见 D10 行 | 20/20 PASS；全仓 race×3 PASS | D10 关闭 |
| `TestExecExecutorInterruptThroughEngine`、`TestBatchAndWorkflowAPIRoutes`（D11/D12 症状） | 见 D11/D12 行 | 定向与全仓 race×3 均 PASS | D11/D12 关闭 |

### P0/P1 风险点复验

| 风险点 | 用例 | 结果 | 证据 |
|---|---|---|---|
| 审批绑定/单次/过期/修订冲突 | PlanRevision、HostChangeApprovalBinding/Expiry/Revision、NativeWrite 审批/独立授权/错误取消/CLI 退出码 | 全部 PASS，EXIT=0 | `p0p1.txt` |
| 凭据最小化与模板 | 临时目标仅本次调用凭证、凭证元数据工具、模板 | 全部 PASS，EXIT=0 | `p0p1.txt` |
| 身份变化/切层失败关闭 | POC03 多层登录、未知身份暂停写、身份噪声恢复、未知层拒绝、身份门禁 | 全部 PASS（含 `-race`），EXIT=0 | `p0p1.txt`、`poc03.txt`、`identity-gate.txt`、`d2-app-identity-race3.txt` |
| 审计脱敏/范围/过滤 | `TestQueryAuditScopingAndFilters`、`TestAuditToolFiltersPaginationAndRedaction` | 全部 PASS，EXIT=0 | `p0p1.txt` |
| 越权拒绝 | Watch/Checkpoint 越权、HostChange 拒绝、NativeRead 授权、截断源与续传 EOF、传输截断 | 全部 PASS，EXIT=0 | `p0p1.txt` |

未发现新的产品 P0/P1/P2（除 D13 为覆盖率门禁缺口，非运行时安全缺陷）；观察到的失败/拒绝均为 fail-closed，无越权成功。

## 缺陷与复测

### D13（P1，本轮新增，开放，阻断签收）Q201 `internal/sshx` 模块覆盖率低于 85%

- 位置/范围：`internal/sshx`（`internal/sshx/sshx.go`；本次 563b909/c36fd10/26ae22f 在 `Dial`（:315）、`StartExec`（:892）、`Signal`（:1022）、`finishExec`（:1130）等路径新增/改动 `started` 等待、Signal 分支与连接生命周期逻辑）。
- 最短复现：`cd <worktree> && go test -count=1 -p 1 -coverprofile=/tmp/qa-2ea/coverage.out ./...`（命令 EXIT=0、73 包 ok）后，`grep 'internal/sshx' coverage-raw.txt` → `ok mssh/internal/sshx 9.251s coverage: 83.6% of statements`；将 profile 首行改为 `mode: atomic` 后 `awk -f scripts/coverage-lines.awk` → `mssh/internal/sshx 483/577 83.7%`（`total 40179/44441 90.4%`）。
- 期望：按 `docs/testing/test-plan.md:19`，SSH 管理模块 ≥85%（行/语句报告分列并均需达标）；Q201 模块目标达标、14d 方可签收。
- 实际：sshx 语句 83.6%、估算行 83.7%，两项均低于 85%；对比 b6d133b 的 85.2%/85.3% 回退约 1.6 个百分点。低覆盖函数：`finishExec` 61.9%、`loadSigner` 65.4%、`buildAuthMethods` 66.0%、`Stop` 70.0%、`WriteInput` 72.7%、`Signal` 73.7%、`dialHop` 74.1%、`StartExec` 82.7%。
- 影响：Q201 未达成 → 14d/发布签收门禁失败（唯一阻断项）；不影响运行时行为，普通测试、全仓 race×3、验收 9/9 与 D9–D12 定向均通过。
- 修复建议：为 sshx 新增/改动的 `started` 等待路径（`finished`、超时分支）、`Signal` 的 `started`/`finished`/超时分支、`Dial` ctx 取消后连接保活及 Signal/StartExec 错误路径补单测（可复用 `internal/sshx/sshx_test.go` 夹具），使 sshx 语句与估算行均 ≥85%，随后由独立验收复跑 Q201、全仓 race 与 acceptance。本轮未改实现/测试代码。
- 证据：`docs/reports/phase-14/evidence/2ea374e/coverage-raw.txt`、`coverage-lines.txt`、`coverage-func.txt`、`coverage.out`。
- 状态：开放，待开发补测/主控确认统计口径后由独立验收复验。

### D1–D12 状态（2ea374e 复验）

| 缺陷 | 前轮严重度/位置 | 本轮复验结果 | 状态 |
|---|---|---|---|
| D1 总体覆盖率未达 85% | P1，`independent-acceptance-cbcddb8.md` | 总语句 89.7%、行 90.4% 达标（但模块 sshx 未达 → 转 D13） | 关闭 |
| D2 负载下登录/身份验证间歇失败（setpgid 噪声/普通输出去噪） | P2，`internal/termx`/`internal/login`/`internal/session` | termx 噪声定向、app 身份噪声、login×20、POC03×30、全仓/验收均通过 | 关闭 |
| D3 负载下会话层/租约身份验证误拒 | P2，`internal/session`/`internal/app` | 全仓 race×3、app 整包 race、acceptance 通过，未复现 | 关闭 |
| D4 取消异步上传清理残留 `.mssh-part` | P2，`internal/app` 文件传输 | 全仓/race/验收通过，未复现 | 关闭 |
| D5 event 测试 gap marker 记账 | P3，`internal/event/concurrent_test.go` | 全仓/race/验收通过；前轮 `-count=500` 通过 | 关闭 |
| D6 追踪表/报告计数陈旧 | P3，`traceability.md`、phase-06 报告 | Q150/phase-06 已为 24=23+`mssh_command`、full=24；Q201 待按本报告更新 | 关闭（留共享表更新建议） |
| D7 `Conn.watch` ctx 到期关闭新 IPC 连接 | P2，`internal/ipc/conn.go`（6cd2a42） | ipc 单元 race×20 PASS；cli 300 次 PASS；全仓/验收 PASS | 关闭 |
| D8 身份探针 wrapper 行被嵌套 shell 冲刷 | P2，`internal/termx`/`internal/login`/`internal/session`（6cd2a42） | termx 单元 race×50、login MFA race×20、app profile race×10、POC03×30、身份门禁 PASS | 关闭 |
| D9 全仓 `-race` 测试代码数据竞争 | P2，`internal/cli/coverage_cli2_daemon_test.go`（2e41494） | `-race -count=300` PASS、全仓 race×3 PASS、0 DATA RACE | 关闭 |
| D10 switched session 下载身份探针 user="ops" 期望 "appuser" | P2，`internal/login/login.go`（563b909） | pause/resume race×10（20 子测试）、app 整包 race、login 定向、全仓 race×3 均 PASS | 关闭 |
| D11 executor 中断 Engine.Cancel 10s 超时 | P2，`internal/sshx/sshx.go`（c36fd10） | interrupt race×20、executor 整包 race×5、sshx 信号回归、全仓 race×3 均 PASS | 关闭 |
| D12 池化连接被拨号 ctx 关闭导致 EOF/closed | P2，`internal/sshx/sshx.go`（26ae22f） | api race×20、sshx dial/信号回归、全仓 race×3、普通/验收 PASS | 关闭 |
| **D13 sshx 模块覆盖率 <85（Q201）** | **P1（本轮新增）** | 见上 | **开放** |

D10/D11 发现轮（394f78e）的全仓 race 失败证据留存于 `docs/reports/phase-14/evidence/2ea374e/history-394f78e/`（`gorace.txt` 为 D10，`gorace2.txt`/`gorace3.txt` 为 D11；`pause-race20.txt`/`interrupt-race20.txt` 为当时定向通过），修复后 2ea374e 的复验证据见主目录。

## 未满足条件

1. **Q201 模块目标未达（D13）**：`internal/sshx` 语句 83.6%、估算行 83.7% < 85% 目标 → Q201 NOT MET，14d 不能签收。
2. Q218 与验收报告 11 项环境受限项（Q205×2、Q209、Q212、Q215、Q216、Q217、Q218、Q219、Q220、Q199）仍为 NOT VERIFIED，不得记为通过。

## 残余风险

- sshx 覆盖缺口集中在本次修复新增的 `started`/`Signal`/`Dial` 分支；虽全仓 race 三轮、定向多轮与验收均通过，但新增时序逻辑依赖 prompt 安静窗口、`sess.Start` 完成信号和连接生命周期约定，在真实慢网络/多 Shell/跳板场景下仍需真机矩阵确认（本轮环境未覆盖，NOT VERIFIED）。
- D10/D11/D12 属负载敏感的时序修复，本轮仅在单机 10 CPU、带并行主控 race 负载下验证；极端负载/真实环境复现概率无法量化，建议保留为发布后观察项。
- 真实平台未覆盖：原生 Windows/Linux 服务、真实 Keychain、真实容器/K8s、真实远端 Linux/多 Shell/跳板矩阵、72 小时稳定性、模型评测、正式签名与在线发布（NOT VERIFIED）。本地隔离结果不能推断这些环境。
- `traceability.md` Q201 行当前仍记录 b6d133b PASS（sshx 85.2）；2ea374e 已降至 83.6/83.7（D13），需主控按本报告更新，避免发布决策误用旧结论。
- `acceptance/acceptance.md` 由工具固定生成标题“开发自测”，但内容为本次独立复跑在候选 2ea374e 上的结果；不改变独立结论。

## 通过/失败/阻塞/未通过统计与证据路径

- 基础门禁：静态 6 项（gofmt、gofmt -s、vet、staticcheck、lint、build）全过；全仓普通 `go test` EXIT=0（73 包 ok）；全仓 `-race` 连续 3 轮 EXIT=0（73 包 ok、0 DATA RACE）；`make acceptance` EXIT=0、9/9 套件 PASS、5039 用例（5020 过、0 败、19 跳）、11 项 NOT VERIFIED；覆盖率命令 EXIT=0（总语句 89.7%、行 90.4%，sshx 模块 FAIL）。
- Q/AT：08.3e/08.3f、09–11、14–24 的 Q/AT（除 Q218 与真实 Keychain 部分）PASS；Q201 FAIL（D13：sshx<85）；Q218 与 11 项环境受限 NOT VERIFIED；无 BLOCKED。
- 缺陷：D1–D12 关闭；**D13 P1 开放（唯一阻断签收）**；无产品代码 P0/P1/P2 运行时缺陷（D13 为覆盖率门禁）。
- 证据根目录：`docs/reports/phase-14/evidence/2ea374e/`（`static.txt`、`gotest.txt`、`gorace1-3.txt`、`coverage-raw.txt`、`coverage.out`、`coverage-func.txt`、`coverage-lines.txt`、`acceptance.txt`、`acceptance/`、`d9-cli-race300.txt`、`d9-ipc-unit.txt`、`d10-pause-race10.txt`、`app-race.txt`、`d10-login-prompt-race5.txt`、`d11-interrupt-race20.txt`、`d11-exec-pkg-race5.txt`、`d12-api-race20.txt`、`d12-sshx-signal-dial-race20.txt`、`d8-login-mfa-race20.txt`、`d8-app-profile-race10.txt`、`d8-termx-unit.txt`、`d2-termx-race5.txt`、`d2-app-identity-race3.txt`、`identity-gate.txt`、`poc03.txt`、`q150.txt`、`p0p1.txt`、`history-394f78e/`）；原始日志同时在 `/tmp/qa-2ea/`（历史 394f78e 在 `/tmp/qa-394/`）。
- 主控共享状态表建议更新行（本报告不修改共享表）：
  - `docs/requirements/traceability.md` Q150 行：独立验收 PASS（2ea374e）：24 注册 = 23 目录独立名 + 既有 `mssh_command`；full=24、deployment=21；`TestV1CatalogEntriesMapToRegisteredTools`/`TestPresetsPublishExactBaseline` 通过；Q218 NOT VERIFIED。
  - `docs/requirements/traceability.md` Q201 行：独立验收 2ea374e **NOT MET（模块）**：覆盖率命令 EXIT=0，总语句 89.7%、估算行 40179/44441=90.4% 达标；`internal/sshx` 语句 83.6%、估算行 483/577=83.7% < 85% 目标（D13，P1），其余模块达标；D9–D12 已关闭；需补 sshx 覆盖后复验。
  - `docs/tasks/progress.md` 14d 行：独立验收 2ea374e **NOT READY**；唯一阻断 D13（Q201 sshx 83.6%/83.7%<85%）；静态全过、普通 go test 73 包 ok、全仓 race×3 EXIT=0（0 DATA RACE）、`make acceptance` 9/9 PASS（5039 用例：5020 过/0 败/19 跳）、D9–D12 与 D8/D2/P0-P1 定向通过；D1–D12 关闭；Q218 及环境项 NOT VERIFIED；证据 `docs/reports/phase-14/evidence/2ea374e/`。
  - `docs/plans/remaining-v1.md` 14d/相关行：2ea374e 复验除 Q201 sshx 模块覆盖外全部门禁通过；待补 `internal/sshx` 测试后复验签收；Q218/真实平台仍 NOT VERIFIED。

## 声明

本报告仅基于隔离夹具与固定候选 `2ea374e` 的独立复跑结果；未在真实主机/凭据/生产环境执行，未修改实现代码、测试代码、验收标准与共享状态表，未推送 main，未授予发布。D13 修复（sshx 覆盖达标）并由独立验收复跑 Q201 与全仓 race/acceptance 通过前，不能判定 14d 通过或可正式发布。证据目录中为脱敏的本地测试输出。
