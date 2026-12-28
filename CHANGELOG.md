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

### Fixed

- Phase 01 代码审查缺陷：IPC 对端校验失败放行、客户端不核对服务端、错误文本回传、Windows 管道 ACL、处理协程无上限；凭据写入命令行参数与空绑定；脱敏漏掉引号值；sshx 保活阻塞、远端断开不关闭、握手无超时、跳板泄露连接、格式化输出泄露凭据；termx 长命令被 tty 截断、并发 Run 阻塞、恢复路径误标超时；夹具 SFTP 符号链接越界（688c49e）。
