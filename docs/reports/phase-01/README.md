# Phase 01 原型验证报告（开发者自测）

- 分支 `feat/phase-01-poc`，基于 `main` 的 Phase 0 文档基线；提交记录见 `git log --oneline main..feat/phase-01-poc`。
- 环境：macOS 27.3（Darwin 27.3.0，arm64），Go 1.27.5 darwin/arm64，golangci-lint 2.16.0，staticcheck（`go install`），tmux 3.8a（brew，仅用于 POC-08）。ssh-keygen/sshd/expect 为系统自带，本阶段未使用真实 sshd。
- 原型全部针对进程内隔离 SSH 夹具 `internal/sshtest`：回环地址、临时目录、一次性用户 `ops`/`appuser`，不使用任何真实主机、个人配置或凭据。退出后临时目录、端口和子进程由夹具 `Cleanup` 释放，见"清理核对"。
- 证据：`scripts/poc-evidence.sh` 运行全部 POC 测试（`-race`）并生成 [poc-evidence.tsv](poc-evidence.tsv)（106 行，逐项 PASS/NOT VERIFIED）与完整日志 `poc-evidence.log`。各项测试均可用 `go test -race -run 'TestPOC0N' -v ./internal/<pkg>/` 复现。
- 工程检查（本机）：`gofmt`、`goimports -local mssh`、`go vet ./...`、`staticcheck ./...`、`golangci-lint run`（0 issues）、`go test -race -count=1 ./...` 全部通过；`CGO_ENABLED=0 go build ./...`、`GOOS=windows`/`GOOS=linux` 的 `go build`/`go vet` 通过（夹具在非 Unix 平台为存根，相关测试自动跳过）。
- 结论含义：通过＝在本机夹具上按预期复现；受限＝核心结论成立但有明确环境限制；未验证＝缺少平台或外部依赖，不伪造结果。开发者只标记"待验收"，最终判断由独立验收者给出。

## 工作包与状态

|工作包|AT|状态|说明|
|---|---|---|---|
|01a 首条 SSH 链路|AT-200、AT-202、AT-239|待验收|POC-01～04 通过；TDD 过程见各包 `_test.go` 与提交历史|
|01b 可行性与依赖评审|AT-187、AT-238|待验收|POC-05～10 通过或受限；依赖评审见下文；独立代码审查发现的 40 余项缺陷已修复并补测（见"代码审查与修复"）|

## 结论总览

|POC|结论|影响 Q|主要证据|
|---|---|---|---|
|01 PTY|通过|Q20、Q22、Q24、Q238|`internal/termx/poc_test.go` TestPOC01_PersistentShells|
|02 完成判定|通过|Q39–Q44、Q238|TestPOC02_CompletionTruthTable（真值表 10 行）|
|03 多级登录|通过|Q15–Q19、Q238–Q239|TestPOC03_MultiLevelLogin|
|04 接管|通过|Q30–Q33、Q238–Q239|`internal/lease` 测试 + TestPOC04_\*|
|05 IPC|受限（Windows/Linux 仅编译验证）|Q141、Q146、Q238|`internal/ipc` TestPOC05_\*|
|06 传输|通过（同 OS uid 的层级由所有者检查区分）|Q81、Q84、Q95、Q238|`internal/filex/poc06_test.go`|
|07 MCP|通过|Q51、Q160–Q161、Q238|`internal/mcpserver/poc07_test.go`|
|08 恢复|通过|Q27–Q28、Q238|`internal/session/poc08_test.go`（含 tmux）|
|09 日志|通过|Q58–Q66、Q238|`internal/logx` TestPOC09_\*|
|10 凭据|受限（真实系统钥匙串未在本机运行）|Q11–Q13、Q134、Q238|`internal/vault` TestPOC10_\*、`internal/redact`|

## 逐项结论

### POC-01 PTY

- 复现：`go test -race -run TestPOC01_PersistentShells -v ./internal/termx/`。
- 步骤：同一 SSH 连接打开两个持久 Shell；各自 `cd` 到不同目录并 `stty size` 核对窗口尺寸；关闭其中一个后另一个继续执行命令。
- 结果：目录、窗口尺寸互相独立；关闭后 `Done` 触发、读协程退出；另一会话不受影响。
- 影响 Q：Q20、Q22、Q24。下一步：会话池（04b）按连接复用规则实现。

### POC-02 完成判定

- 复现：`go test -race -run TestPOC02_CompletionTruthTable -v ./internal/termx/`。
- 方法：持久 Shell 内每条命令用 `eval "$(printf '%s' '<分块>'…)"` 包装（单引号分块、反斜杠续行，每行 ≤400 字节，逐行投递并等待回显静止，规避 tty 行长限制与 readline 对大量预输入的丢弃），前后各输出含随机 nonce 的 `RS` 标记；只有 nonce 匹配的结束标记才算完成。
- 真值表：退出 0、非零、多行、stderr+管道、提示符相似文本、伪造结束标记、`sleep` 超时、读 stdin 的命令、吞掉结束标记的命令、登录 Shell 退出、回执前断线。
- 结果：成功/失败只由匹配标记判定；相似文本与伪造标记不会误判；超时和取消在中断探测后给出真实退出码（通常 130）或 `Unknown`；断线标 `Unknown`，不误报成功。
- 影响 Q：Q39–Q44。下一步：任务引擎（05a）沿用该协议，并在 Exec 路径直接使用退出码。

### POC-03 多级登录

- 复现：`go test -race -run TestPOC03_MultiLevelLogin -v ./internal/termx/`。
- 步骤：经跳板 `direct-tcpip` 到目标；`su appuser` 输入口令和验证码；逐层 `whoami`/`pwd` 核对；交互式二次 SSH（真实 `ssh` 客户端经夹具 shim）；退出层级回到 `ops`；身份不明时（`su` 未完成）不执行写入。
- 结果：每层身份与预期一致；口令/验证码不出现在输出缓冲（脱敏）；交互路径与隧道路径都可接回；身份门禁阻止未验证身份下的命令。
- 影响 Q：Q15–Q19、Q239。下一步：Login Profile（04a）在 termx 之上实现参数化、超时与人工介入。

### POC-04 接管

- 复现：`go test -race -run 'TestPOC04' -v ./internal/termx/ ./internal/lease/`。
- 结果：租约保证唯一写入者；并发抢写只有一个成功；过期后按代次回收；强制接管使旧代次失效且运行中命令继续；交接摘要脱敏；持有者断开后输入不会到达终端（写入前校验代次）。
- 影响 Q：Q30–Q33。下一步：会话管理（04c）把租约接入多客户端与 Agent 接管队列。

### POC-05 IPC

- 复现：`go test -race -run 'TestPOC05' -v ./internal/ipc/ ./internal/peercred/`。
- 步骤：两个客户端同时连接；版本冲突；令牌撤销；重连；单实例锁；对端身份。
- 结果：单实例（内核锁+pid）、令牌认证与撤销、版本协商、帧长度限制、事件订阅均符合协议文档；客户端在发送 hello 前核验对端 uid 与套接字所有者，服务端对端校验失败即拒绝（fail-closed）；处理协程有上限并在关闭时等待，单次调用超时不影响共享连接；处理函数错误文本不会回传客户端。
- 限制：Windows 命名管道与 Linux SO_PEERCRED 仅通过 `GOOS=windows/linux` 编译检查，未在目标平台运行（NOT VERIFIED）。
- 影响 Q：Q141、Q146。下一步：02b 实现正式 Daemon/客户端认证与撤销；13a 在目标平台验证。

### POC-06 传输

- 复现：`go test -race -run TestPOC06_TransferChannel -v ./internal/filex/`。
- 结果：SFTP 通道绑定身份与授权根目录；越界路径在发起远端调用前拒绝；目录所有者与身份不符拒绝；`su` 后按新身份开通道只能写新用户目录；无通道/无 SFTP 子系统能力时明确报错。
- 限制：夹具的两层登录是同一 OS uid，层级差异由所有者检查证明；真实多 uid 环境在 08b 用隔离容器补测。
- 影响 Q：Q81、Q84、Q95。下一步：08b 实现分块、校验、续传与限速。

### POC-07 MCP

- 复现：`go test -race -run TestPOC07_MCPStdioInterrupt -v ./internal/mcpserver/`。
- 步骤：Daemon 进程持有会话与任务；stdio MCP 服务进程仅作为 IPC 客户端；任务运行中关闭 MCP 会话；新会话用同一幂等键再调用并轮询任务；用支持 Tasks 扩展的原始 JSON-RPC 服务再查一次。
- 结果：任务不随 MCP 会话中断；同键请求返回原任务且命令只执行一次（计数=1）；无 Tasks 扩展时通过工具轮询取得完整结果；`tasks/get` 可用（官方 Go SDK v1.9.1 尚未实现 Tasks 扩展，需自行处理 `tasks/*` 方法）。
- 影响 Q：Q51、Q160–Q161。下一步：06a/06c 实现正式工具与可选 Tasks 扩展。

### POC-08 恢复

- 复现：`go test -race -run TestPOC08_Recovery -v ./internal/session/`。
- 结果：客户端断开时会话继续；重新接回能恢复历史与最后一次结果；新会话与接回会话可区分；tmux `required` 模式无 tmux 时明确失败；在 tmux 内运行的命令跨 SSH 断连只执行一次，重连后 `capture-pane` 可见结果。tmux 使用私有 socket 目录（`/tmp/mssh-tmux-*`），测试结束杀死服务并删除目录，不触碰用户 tmux。
- 影响 Q：Q27–Q28。下一步：04c 把 tmux 模式（off/auto/required）接入会话建立流程。

### POC-09 日志

- 复现：`go test -race -run 'TestPOC09' -v ./internal/logx/`。
- 结果：滚动（按文件身份）、截断、重连、慢消费者丢最旧并报告缺口、暂停/继续、检查点恢复、无 goroutine 泄漏。
- 影响 Q：Q58–Q66。下一步：07a/07b 加入解析、时区与多节点合并。

### POC-10 凭据

- 复现：`go test -race -run 'TestPOC10' -v ./internal/vault/ ./internal/redact/`。
- 结果：便携库 AES-256-GCM+Argon2id，错误口令、篡改文件、空口令均拒绝；凭据与目标/用户/阶段绑定，未绑定读取拒绝；锁定后拒绝操作、重启后持久；密文、元数据、日志与格式化输出均不含秘密；系统钥匙串后端（macOS `security` 经 stdin 交互模式写入、秘密不出现在命令行参数，Linux `secret-tool`，Windows 凭据管理器）的解析与编码经单元测试；已有 `vault.enc` 时自动选择便携库。
- 限制：真实系统钥匙串仅在 `MSSH_TEST_KEYCHAIN=1` 时运行，本机未执行（NOT VERIFIED）；Linux 无法列出条目；Windows 2560 字节限制。
- 影响 Q：Q11–Q13、Q134。下一步：03b 接入锁定、空闲锁库与凭据引用；13a 在目标平台验证钥匙串后端。

## 依赖评审（AT-187）

|依赖|版本|许可|CGO|用途|平台|结论|
|---|---|---|---|---|---|---|
|golang.org/x/crypto|v0.62.0|BSD-3|无|SSH 协议、Argon2id|全平台|采用|
|golang.org/x/sys / x/term / x/text|v0.51.0 / v0.49.0 / v0.45.0|BSD-3|无|平台调用、终端、编码|全平台|采用|
|github.com/creack/pty|v1.1.24|MIT|无|夹具本地 PTY|Unix（Windows 存根）|采用（夹具及本地终端）|
|github.com/pkg/sftp|v1.13.13|BSD-2|无|SFTP 客户端/服务端|全平台|采用|
|github.com/modelcontextprotocol/go-sdk|v1.9.1|Apache-2.0（过渡自 MIT）|无|MCP 服务端/客户端|全平台|采用；Tasks 扩展需自行实现|
|github.com/google/jsonschema-go|v0.4.3|MIT|无|工具输入校验（SDK 依赖）|全平台|接受|

- 未引入：client-go、Docker SDK（按 Q112 远端 CLI 优先，避免体积与 CGO 风险）；YAML 库待 02a 配置模块时选型（候选 gopkg.in/yaml.v3，MIT/Apache-2.0）。
- 替代方案：若官方 MCP SDK 后续支持 Tasks 扩展，06c 可切换；若 `security` CLI 的 stdin 交互模式在目标 macOS 版本不可用，退回带权限收紧的便携库并记录限制。
- CGO：全部依赖纯 Go，`CGO_ENABLED=0` 构建通过；Windows 构建仅编译验证。

## 清理核对

- 测试结束核对：`/var/folders/.../T` 条目数在运行前后一致（夹具使用 `t.TempDir()`），无残留 `sshtest`/测试进程，夹具监听端口随 `Server.Close` 释放；IPC 测试在 macOS 使用短路径临时目录并在 `Cleanup` 删除；tmux 服务在测试结束时 `kill-server` 并删除私有 socket 目录。
- 真实环境：未读取用户 SSH 配置、known_hosts、密钥或 tmux 服务；未访问公司网络。

## 代码审查与修复

独立审查（只读子 Agent）对 `internal/{ipc,peercred,logx,vault,redact,sshx,sshtest,termx,lease}` 提出的缺陷按"安全、并发、正确性、测试诚实性"分类处理，全部由主 Agent 复核差异并补测；提交 `688c49e`。

|类别|主要发现|处理|
|---|---|---|
|安全|macOS `security -w` 使密文出现在进程参数；`key=value` 脱敏规则漏掉含空格的引号值；Windows 命名管道缺少 DACL 且可被抢注；IPC 对端校验失败时放行；IPC 客户端不核对服务端身份；处理函数错误文本原样回传；凭据允许空绑定；`BackendAuto` 忽略已有便携库；sshx 结构体格式化输出泄露凭据|改为 `security -i` 经 stdin 写入；脱敏支持引号值；管道名按用户 SID 命名并限制 ACL；服务端 fail-closed、客户端先验对端再发 hello；错误文本通用化；`Put` 要求目标与用户非空；优先打开已有便携库；`String/GoString/LogValue` 脱敏|
|并发|sshx 保活探测阻塞且无 TCP 保活、远端断开不关闭 `Done`；IPC 单次调用上下文会关闭共享连接、处理协程无上限；Windows 单实例锁竞争；lease 返回内部指针、观察者在持锁时回调|保活探测按窗口计时并关闭连接；`client.Wait` 触发 `ErrConnectionLost`；每次写操作独立超时；处理协程上限 256 与优雅关闭；Windows 用 `LockFileEx`；lease 全部返回副本，观察者在锁外通知|
|正确性|termx 长命令被 tty 截断、readline 丢弃预输入；并发 `Run` 阻塞而非报忙；中断恢复后误标 `TimedOut`；sshx `Exec` 不响应上下文、握手未用超时、跳板失败泄露连接、退出码与信号混淆；夹具 SFTP 符号链接可越界、非 Unix 平台无法编译|单引号分块逐行投递；`TryLock` 报 `ErrBusy`；恢复路径不置超时/取消标志；`Exec` 支持 ctx 取消与输出上限；握手/保活截止时间；`HopError` 并关闭前序跳板；`Signaled` 时退出码为空；夹具 SFTP 改用 `os.Root`，非 Unix 平台提供存根|
|测试诚实性|部分断言无效或绕过租约；凭据 argv 检查依赖真实钥匙串；缺少取消/退出/格式化脱敏测试|修正断言，通过 `WithWrite` 验证；新增 termx、sshx、ipc、vault、redact、logx 回归测试；未执行的平台运行时一律标注 NOT VERIFIED|

## 风险与下一步

- Windows 与 Linux 运行时未验证（13a 在目标平台复跑 POC-05/10）。
- 真实多 uid、真实 sshd、真实 su 与 tmux 嵌套场景在 08b/14a 用容器补测。
- 代码审查发现的缺陷已在本阶段修复并补测（见 CHANGELOG 与提交记录）；剩余限制记录于 [open-questions](../../project/open-questions.md)。
