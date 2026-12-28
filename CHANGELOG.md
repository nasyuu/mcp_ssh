# 更新日志

遵循 Keep a Changelog 与 SemVer；条目引用任务与 Q 编号。

## [Unreleased]

### Added

- 隔离 SSH 测试夹具 `internal/sshtest`：进程内回环 SSH 服务器（口令/公钥/键盘交互、PTY、exec、SFTP、受限 direct-tcpip）、`su`/`whoami`/`hostname`/`ssh`/`crash` shim，非 Unix 平台为存根（01a，Q202）。
- `internal/sshx`：SSH 客户端封装，支持多跳隧道、主机密钥策略（known_hosts/TOFU/变更阻断）、多种认证、保活与断线检测、Exec 上下文取消与输出上限（01a，Q21、Q238）。
- `internal/termx`：持久 Shell 会话，nonce 标记完成判定协议、超时/取消中断恢复、逐行投递长命令、窗口调整与输出订阅（01a，Q39–Q44、Q239）。
- `internal/lease`：带代次的单写多读租约（01a，Q30–Q33）。
- `internal/ipc`、`internal/peercred`：本地 IPC 帧协议、令牌认证与撤销、对端身份校验、单实例锁（01b，Q141、Q146）。
- `internal/vault`、`internal/redact`：便携加密凭据库与系统钥匙串后端、凭据目标绑定、统一脱敏规则（01b，Q11–Q13、Q134）。
- `internal/logx`：日志跟随、轮转/截断处理、有界缓冲与检查点（01b，Q58–Q66）。
- POC-01～10 证据测试、`scripts/poc-evidence.sh`、Phase 01 自测报告（01a/01b，Q238）。
- 工程工具链：`Makefile`、`.golangci.yml`（gofmt/goimports/vet/staticcheck/lint/race/coverage/交叉编译）。
- Phase 02 工程骨架（02a–02d）：`internal/config`（YAML 分层加载 builtin<system<user<受信项目<环境<CLI、安全项只收窄、热加载、JSON 导入导出与 Schema）、`internal/errcode`（稳定错误码与 CLI 退出码）、`internal/cli`（`mssh`/`mcp-ssh`、`config`、`init`）、`internal/daemon`（单实例、客户端注册/令牌/撤销、审批路由）、`internal/policy`（模式基线、ALLOW/ASK/DENY、shell 等级、人工专属动作）、`internal/approval`（审批队列、禁自批、作用域、一次消费）、`internal/storage`（SQLite 状态）、`internal/audit`（哈希链审计、轮转、保留、降级、导出）、`internal/event`（进程内事件总线）。
- Phase 03 主机、凭据、连接：`internal/host`（目标登记、分组继承只收窄、临时 IP、变更风险、跳板链）、`internal/cred`（凭据绑定解析、轮换、空闲/锁屏/挂起锁定、无人值守）、`internal/connect`（共享连接用例：策略先于凭据、逐跳绑定凭据、首连确认、变更阻断）、`internal/connpool`（同域复用、按主机限额、空闲回收）（03a–03c，Q7–Q14、Q21、Q134–Q137、Q228）。
- Phase 04 PTY、多级登录与会话：`internal/login`（Login Profile 编排、分支/超时/人工介入、Init/FailOn）、`internal/session`（多命名持久会话、层级进入/退出/返回并复核身份、tmux off/auto/required、保活失败标记、空闲/授权期限回收、重连逐级验证、Daemon 重启恢复、只读观察与认证输入隐藏、控制租约与人工强制接管、Agent 排队接管、交回复核与脱敏摘要、跨 Agent 隔离与授权转移）、`internal/encoding`（终端编码）、`internal/termx` 可打印标记模式（tmux 内完成判定）（04a–04c、05b，Q15–Q34、Q191、Q232、Q234、Q235）。

### Fixed

- Phase 01 代码审查缺陷：IPC 对端校验失败放行、客户端不核对服务端、错误文本回传、Windows 管道 ACL、处理协程无上限；凭据写入命令行参数与空绑定；脱敏漏掉引号值；sshx 保活阻塞、远端断开不关闭、握手无超时、跳板泄露连接、格式化输出泄露凭据；termx 长命令被 tty 截断、并发 Run 阻塞、恢复路径误标超时；夹具 SFTP 符号链接越界（688c49e）。
