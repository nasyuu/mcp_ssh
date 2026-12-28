# 待验证事项

产品范围已确认。以下技术细节不应被当作已有保证。

|事项|关闭条件|责任任务|
|---|---|---|
|交互式命令结束判定及可信身份|多 Shell 和提示符干扰下可复现，无法证明时降级|01a|
|同操作系统账号的客户端身份与人工管理入口|逐平台验证可信交互、撤权、系统隔离限制|01b、02b|
|Go 版本、库许可、CGO、终端与安全存储兼容性|提交版本矩阵、离线构建和二进制体积测量|01b、13a|
|MCP 协议版本、可选扩展及工具数量|客户端逐版本实测，标注不支持项|06a、14c|
|原生 API、Pod 及多层传输限制|列出运行时、传输工具及权限能力，验证受控降级|08b、10a|
|平台最低版本和性能预算|保留基准环境、原始测量和调整依据|14a、14b|
|正式发行与名称|处理已有 mssh 冲突，公开许可证、签名归属及远程发布另行决策|13b|

候选依赖包括 Cobra、Bubble Tea/Lip Gloss、MCP Go SDK、x/crypto/ssh、pkg/sftp、modernc.org/sqlite、保留注释的 YAML 库、client-go、Docker SDK、slog、GoReleaser。优先标准库与官方 SDK，未锁版。

## Phase 01 结论与遗留（2026-12-29）

|事项|当前结论|后续|
|---|---|---|
|交互式命令结束判定（Q39–Q44）|nonce 标记 + 中断探测在本机夹具可复现；无法取得回执时标 `Unknown`，不猜成功|05a 沿用，14b 在更多 Shell（zsh、受限 Shell、`stty -echo`）复测|
|readline 对大量预输入的丢弃|长命令按 ≤400 字节单引号分块、逐行投递并等待回显静止后解决；6000 字节命令可完整执行|13a 在 Linux 真实 tty 复核|
|Windows/Linux 运行时（IPC 对端身份、命名管道、钥匙串后端）|仅 `GOOS=windows/linux` 编译与 vet 通过，NOT VERIFIED|13a 在目标平台复跑 POC-05/10|
|真实系统钥匙串|解析与编码有单元测试；真实写入仅在 `MSSH_TEST_KEYCHAIN=1` 时执行，本机未运行；macOS 写入改用 `security -i` 经 stdin|13a 复核目标 macOS 版本的 stdin 交互模式|
|MCP Tasks 扩展|官方 Go SDK v1.9.1 无 `tasks/*`，POC-07 用原始 JSON-RPC 验证可行|06c 自行实现可选扩展|
|真实多 uid / sshd / su / 容器内层级|夹具两层为同一 OS uid，层级由所有者检查与 shim 身份区分|08b、14a 用隔离容器补测|
|POC-06 偶发失败|一次并行全量运行失败，31 次复跑未复现，完整日志保留|14a 全量回归时关注|
|依赖锁定|x/crypto、pkg/sftp、go-sdk、jsonschema-go、creack/pty 已锁版；YAML、SQLite、Cobra、TUI 库待 02a 选型|02a|
