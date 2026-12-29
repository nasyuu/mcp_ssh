# 待验证事项

2026-12-30 更新：3497bad 独立验收 Q201 已达标（语句 89.6%、估算行 90.3%），14d 隔离夹具签收；下方 2026-12-29 表为历史。最终合并 10a97db 的本轮复验受沙箱回环/IPC 限制，D16 待独立复验，真实平台、72h、Q216–Q218、正式签名等仍未验证。见 [最终合并复验](../reports/phase-14/final-merge-10a97db.md)。
Q215 普通文件分段和短时输入已复测，压缩源与单次查询仍需单独验证内存上限，远端需检查 stat、dd 兼容性。[监听复测](../reports/phase-14/watch.md)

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

## Phase 14 结论与遗留（2026-12-29）

|事项|当前结论|后续|
|---|---|---|
|Q201 覆盖率门槛|Go 语句覆盖率 25894/35785=72.4%，总体仍未达 85%；policy（100.0%）、config（91.0%）、TUI（89.5%）本轮已达标，session/files/transfer/log/sshx/mcpserver/cli/container/cluster/daemonclient/repl 等仍有缺口；`internal/cluster` 已补测至 67.7%；本轮补 `internal/errcode`（100.0%）与 `internal/app` 诊断门面（app 60.6%，diagnostics.go 3.4%→63.7%，emergency.go 0%→93.8%，adapters.go 92.8%，authorize.go 67.5%→79.8%，提交 f229c37、6e59619、2b3b28a、07d4f40、2be8bea）|优先补 `internal/cli`、`internal/app`、`internal/daemonclient`、`internal/files`、`internal/repl`、`internal/session` 的表驱动/契约/按键流测试；不得调低门槛后宣称达标|
|Q133 急停/撤销联动|已实现（619647f、bc0e715）：紧急停、客户端撤权、租约/会话吊销、unknown/unconfirmed 列表、API/CLI；客户端显式暂停/恢复与 IPC 断连自动暂停（重连仅清除自动暂停）；运行中任务的远程挂起无通用原语，文档已说明保持运行|独立验收确认运行中任务“暂停”语义是否满足 Q133；如需强制停止应使用 client.revoke/emergency stop|
|Q212 连续 72h 稳定性|未执行，无 CPU/RSS/goroutine/句柄/连接趋势数据（NOT VERIFIED）|在隔离 Linux 环境运行 72h 周期负载并归档曲线；另选时可保留长时 CI 任务|
|Q213 资源/启动/延迟校准|仅 3 项微基准（redact、logsource parse、task ring append）；未测量 Daemon RSS/CPU、CLI/Daemon 启动、MCP 本地 P95（NOT VERIFIED）|固定构建/硬件/数据集，每场景 ≥100 样本报告中位数与 P95；对照测试计划初始目标校准并留痕|
|Q214 并发基准|未执行 1,000 主机、50 同连、100 Shell、30 并发命令、10 MCP 客户端、20 监听、5 传输等负载（NOT VERIFIED）|建立隔离压测夹具分别及混合施压，记录排队/限流/资源|
|Q215 大数据与恢复规模|未执行 20GB 文件/日志、10,000 文件目录、百万记录、合计 10MB/s 输入与中断恢复（NOT VERIFIED）|准备隔离大文件/日志生成器，验证限额、游标、背压与校验|
|Q216 六客户端原生兼容|仅本机 MCP 配置生成（7 客户端）与协议/CLI 测试；Codex、内部 Agent 等原生完整核心场景未执行（NOT VERIFIED）|逐客户端固定版本复跑登录、查询、Capture、Diff、Pod 诊断、上传、重启、拒绝与恢复|
|Q217–Q218 Agent 模型评测|未执行 ≥50 条自然语言用例及预设/输出模式/上下文消耗/调用次数对比（NOT VERIFIED）|固定模型/客户端/预设/Schema/Skills/夹具版本，按测试计划统计正确率、越权与泄露；区分模型/Skill/Schema/执行错误|
|真实平台/环境|真实 Linux/Windows 原生运行、多 Shell、系统钥匙串、用户级服务注册、真实容器 daemon、真实 K8s/Helm/Kustomize 集群、正式签名私钥、在线发布服务器均 NOT VERIFIED|在对应隔离环境复跑 POC/验收套件并记录证据；签名与远程发布另获授权|
|已知功能缺口|Q100 容器本地原生 API、SCP/rsync/容器传输通道、Q89 直传另行授权、多跳逐跳能力|按需求优先级补齐实现、测试与追踪后再提交独立验收；不在本报告中标记完成（Q103 持久容器 Shell 已补强待验收，真实 runtime 未验证；Q38 已实现待验收，提交 2c9ec3f；Q92 文件接口已补强待验收，提交 9eeec29、fb24cef；Q89 一对多/多对一已补强待验收，提交 e20ee4f）|
|独立验收|14d 未开始，Q221/Q222/Q224 待独立验收 Agent 签收|按 `docs/reports/phase-14/README.md` 第 10 节复跑并更新 `docs/tasks/progress.md`|

- 2026-12-29 验收回归观察：`make acceptance` 在并行负载下曾出现 `internal/task TestTimeoutStopsTaskWhenConfirmed` 与 `internal/daemon/api TestSessionTaskAndHandoverFlow` 单次失败，直接复跑及随后整套复跑均通过；需在 14d 独立验收中持续观察计时稳定性。
