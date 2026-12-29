# 工作包进度

|工作包|负责人|状态|代码提交与证据|
|---|---|---|---|
|[00a 产品范围](phase-00.md#t00a)|文档协作者|文档待复核|—|
|[00b 交接基线](phase-00.md#t00b)|文档协作者|文档待复核|—|
|[01a 首条 SSH 链路](phase-01.md#t01a)|lead|待验收|分支 `feat/phase-01-poc`，提交 77bd513、813479c、688c49e；`internal/sshtest`、`internal/sshx`、`internal/termx`、`internal/lease`；POC-01～04 证据 `docs/reports/phase-01/poc-evidence.tsv`，报告 `docs/reports/phase-01/README.md`|
|[01b 可行性与依赖评审](phase-01.md#t01b)|lead|待验收|提交 77bd513、3bd7408、eab7772、7f230da、688c49e；`internal/{ipc,peercred,logx,vault,redact,filex,session,mcpserver}`；POC-05～10（Windows/Linux 运行时、真实钥匙串 NOT VERIFIED）；依赖评审见报告|
|[02a 工程及配置](phase-02.md#t02a)|lead|待验收|dc2c4b9；`internal/config`（loader/manager/schema，15 测试）、`internal/errcode`、`internal/cli`（`config show/export/import/schema/validate/sources`、`init --non-interactive --portable`，13 测试）；Q198 打包签名留 Phase 13|
|[02b Daemon 与 IPC](phase-02.md#t02b)|lead|待验收|dc2c4b9；`internal/daemon`（单实例、客户端注册/撤销、approval 路由、daemon.status/stop，7 测试）、`internal/ipc`（45 测试）；会话恢复随 Phase 04|
|[02c 授权与上下文](phase-02.md#t02c)|lead|待验收|dc2c4b9；`internal/policy`（模式基线、ALLOW/ASK/DENY、shell 等级、人工专属动作，9 测试）、`internal/approval`（队列、禁自批、作用域、消费一次，7 测试）|
|[02d 持久化与审计](phase-02.md#t02d)|lead|待验收|7617f5d、ca73731；`internal/audit`（哈希链、轮转、保留、降级、导出，36 测试）、`internal/storage`（SQLite 迁移/客户端/审批/KV，29 测试）、`internal/event`（40 测试）|
|[03a 主机与目标](phase-03.md#t03a)|lead|待验收|7a7d482；`internal/host`（名称/别名/IP/CIDR、临时 IP、组继承只收窄、变更风险，10 测试）|
|[03b 凭据与锁定](phase-03.md#t03b)|lead|待验收|ca73731；`internal/cred`（绑定解析、轮换、空闲锁定、无人值守，8 测试）；系统钥匙串 Linux/Windows NOT VERIFIED|
|[03c 传输连接](phase-03.md#t03c)|lead|待验收|a33e7e0；`internal/connect`（策略先于凭据、逐跳绑定凭据、首连确认、变更阻断、连接池复用，9 测试）、`internal/connpool`（5 测试）、`internal/sshx` 懒加载密钥|
|[04a 登录编排](phase-04.md#t04a)|login/lead|待验收|9c78d9c；`internal/login`（Login Profile 步骤 ssh/su/sudo/expect/wait/manual、分支与超时策略、Init/FailOn 条件、人工介入、切用户前审批、身份不明拒绝继续，31 测试）；真实 sudo 提示与慢链路时序 NOT VERIFIED|
|[04b 终端和层级](phase-04.md#t04b)|lead|待验收|9c78d9c、f878bbc；`internal/session`（多命名会话、Attach/观察、层级进入/退出/返回并复核身份、tmux off/auto/required、记录持久化与恢复为 interrupted，14 测试）、`internal/encoding`（UTF-8/GBK/GB2312/GB18030/Big5/Latin-1，14 测试）、`internal/termx` 可打印标记模式（tmux 内完成判定）；控制键/方向键/读屏由 CLI/TUI 阶段接入|
|[04c 保活与恢复](phase-04.md#t04c)|lead|待验收|9c78d9c；会话保活失败标记 reconnecting、空闲/授权期限回收（固定与运行中豁免）、重连逐级验证并分别报告 L1–L4、空闲锁定复用 `internal/cred`|
|[05a 任务执行](phase-05.md#t05a)|lead+taskengine|待验收|1de79de、bd03ee7、9b3113b、b484a10；`internal/task`（状态机、限额、幂等键、输出游标、恢复）、`internal/executor`（exec 与持久 Shell 后端、回执判定、中断/终止/强杀）、`internal/shellparse`（命令风险/层级/提权分析）、`internal/app/tasks.go`（策略→审批→任务→审计）；stdin/PTY 任务（Q38/Q41）待办|
|[05b 交互与交接](phase-05.md#t05b)|lead|待验收|f878bbc、4a19c63；`internal/session/handover.go`（只读观察与认证输入隐藏、租约过期失效、人工强制接管保留运行中命令、Agent 排队/超时/取消、交回复核与脱敏摘要、跨 Agent 隔离与授权转移，7 测试）；控制键/方向键/resize 经 MCP 终端工具接入|
|[05c 历史与增量](phase-05.md#t05c)|lead|待验收|966d9c9；任务历史持久化（脱敏、tmp+rename）、`App.Recover`（未完成任务标记 unknown）、`App.Follow` 增量输出、`App.ContextSummary` 无模型摘要|
|[05d 审批与撤销](phase-05.md#t05d)|lead|待验收|f754741；`internal/app` 授权门：ALLOW/ASK/DENY→审批队列（人工确认、一次性消费、plan hash）、审计记录、提权步骤前置授权、转移授权|
|[06a MCP 基础](phase-06.md#t06a)|lead|待验收|4a19c63、3c34fcc；`internal/wire`（共享 JSON 结构）、`internal/mcpserver`（8 核心工具、8 预设、strict schema、统一结果/错误码信封，13 测试含 stdio POC-07）、`internal/daemon/api`（session/terminal/task/handover/events/approval API，4 测试含租约接管、重连保活、Agent 提权审批）；MCP Tasks 扩展/Resources 留 06c|
|[06b 客户端与工具集](phase-06.md#t06b)|lead|待验收|9499313；`internal/daemonclient`（持久注册凭据 0600、稳定错误映射、wire.Backend 全量调用，e2e 测试）、`internal/mcpconfig`（7 客户端配置生成，3 测试）、`internal/skills`（6 个内置 Skills，测试通过）、`internal/doctor`（协议/权限/工具/凭据/登录路径 + 显式远程探测，7 测试）、CLI `daemon run/status/unlock/lock/stop`、`mcp serve/config`、`doctor`；16 扩展工具随领域阶段补齐|
|[06c 异步与可选传输](phase-06.md#t06c)|lead|待验收|72aff97；`internal/mcpserver`：experimental tasks 能力与 tasks/get|list|cancel|result、mssh://hosts / sessions / tasks output Resources（每读经 Backend 复核）、事件订阅推送 resources/updated、任务等待 notifications/progress、可选 Streamable HTTP（默认关、独立 Bearer、非回环强制 TLS、仅 /mcp）；测试 TestTasksExtensionNegotiationAndMethods、TestResourcesAreReadThroughTheBackendPerCall、TestResourceSubscriptionsPushUpdatesFromEvents、TestTaskWaitEmitsProgressNotifications、TestHTTPTransportIsOptInAndTokenProtected、TestSubscribeRejectsUnavailableResource|
|[07a 日志定位解析](phase-07.md#t07a)|lead|待验收|346a469；`internal/logsource`（文本/JSONL/Java/Nginx/Syslog/Python/自定义正则解析、多行堆栈、时区与时间过滤、关键词/正则/级别/排除/AND-OR/JSON 字段/行范围过滤、物理行与事件读取、轮转/压缩/系统/容器/命令源与有界发现，`TestParse*`/`TestFilter`/`TestSourceDiscoveryProfilesAndOpen`/`TestCommandSourcesAndLocators`）；配置 `LogProfile` 校验与继承（`internal/config/logprofile_test.go`）|
|[07b 监听与检查点](phase-07.md#t07b)|lead|待验收|85eaf79；`internal/logwatch`（Daemon 独立 Watch 启停/暂停/继续/增量读、文件身份+偏移检查点、轮转/截断/重建/归档/重连/Pod 替换的重复与缺口、关键词/阈值/静默触发器仅通知、有界缓冲与背压，`TestIncrementalReadFilterAndCheckpoint` 等 9 测试）；监听经 `internal/app/diagnostics.go` 与 daemon API `log.watch` 暴露|
|[07c 联调采集](phase-07.md#t07c)|lead|待验收|`internal/inspect`（磁盘/CPU/内存/进程/端口/服务/负载探测，失败保留原文）、`internal/diagnosis`（多节点时序合并/分组与时钟偏差标注、Trace/Span/Request/Session/业务 ID 关联、异常聚类、时间段/主机/环境/检查点/任务比较与忽略字段）、`internal/capture`（来源/标记/窗口/任务组织、ZIP/tar.gz/JSON/Markdown 诊断包、缺口清单、脱敏且只落本地）、`internal/simulator`（请求/日志/异常/配置/交互安装可重放场景）；`internal/app/diagnostics.go` 集成 app 门面与策略/审批/审计；`internal/wire`、`internal/daemon/api`、`internal/daemonclient`、`internal/mcpserver`（`mssh_log`/`mssh_capture`/`mssh_diagnose` 工具与预设）；`TestCaptureExportFormatsRedactionAndGaps`、`TestReplayFlowCaptureRedactsAndCorrelates`、`TestCollectParsesLinuxEvidence`、`TestBuiltinAndMaterialize` 等|
|[08a 文件编辑](phase-08.md#t08a)|lead|待验收|`internal/files`（LocalFS/SFTPFS、路径根与真实链接检查、读取/预览/搜索/编辑操作、结构化 JSON/YAML/TOML/INI/Properties/XML/env 编辑、原子写与备份历史、Diff/掩码）与 `internal/app.Files` 门面（策略 `file.read`/`file.write`/`file.delete`/`file.transfer`、审批、脱敏、限额）；`wire`/daemon API `file.*`/daemonclient/MCP `mssh_file`；测试 `internal/files`（22 项全部通过）、`internal/app` `TestTransfer*`/`TestSync*`、`internal/daemon/api` `TestSessionTaskAndHandoverFlow`、`TestTransferRemoteToLocalOverSFTP`、`TestTransferAndSyncRoutes`|
|[08b 传输](phase-08.md#t08b)|lead|待验收|`internal/transfer`（SFTP 流式 copy、重试/限速/空间检查/续传前缀复核/SHA-256/临时文件与完成后改名、tar/tar.gz/tar.bz2/tar.xz/zip 打包解包与路径越界/链接检查、可选 7z 解包、暂停/续传/进度 Estimator）；异步作业 `transfer.Manager`（字节/速度/ETA/校验、暂停/继续/取消/声明可续传）；`internal/app.Transfer*`、`wire`/daemon API `transfer.*`、daemonclient、MCP `mssh_transfer`；测试 `internal/transfer`（18 项通过）、`internal/app` `TestTransfer*`、daemon/api `TestTransferRemoteToLocalOverSFTP` 与 `TestTransferAndSyncRoutes` 通过。限制：SCP/rsync/容器通道未实现；一对多/多对一与逐跳能力验证未实现（单源单目标 SFTP 中转）|
|[08c 同步与计划](phase-08.md#t08c)|lead|待验收|`internal/mirror`（目录比较、增量、include/exclude、recursive、dry-run、mirror 删除默认关闭、链接策略 skip/reject/follow、计划预览与执行前复核 `ErrStalePlan`）；`internal/app.SyncPreview/Apply/Execute`、`wire`/daemon API `sync.*`、daemonclient、MCP `mssh_transfer` sync 动作；测试 `internal/mirror`（5 项通过）、`internal/app` `TestSync*`、`internal/daemon/api` `TestTransferAndSyncRoutes` 通过|
|[09a 运行时适配](phase-09.md#t09a)|lead|待验收（部分，缺口见备注）|`internal/container`（Docker/Podman/nerdctl 兼容 CLI 适配、Compose 探测、按需检测与缓存、参数数组校验、敏感挂载/特权/Secret 环境识别、Inspect/Stats/Logs/Exec/生命周期、挂载/网络/端口/镜像/参数/脱敏展示）、`internal/container/image.go`/`compose.go`、`internal/app/containers.go`（策略 `container.read/write/exec/privileged`、image/compose 动作、本地进程与远端 SSH CLI Runner、脱敏与错误映射）、`internal/wire.ContainerRequest`、daemon API `container.execute`、daemonclient、MCP `mssh_container`（container/deployment/full 预设）。测试：`internal/container`（`go test ./internal/container/` 6 项通过）、`internal/app.TestContainersFacadeLocalRuntime`、`internal/daemon/api.TestContainerRouteEndToEnd`、`internal/mcpserver.TestContainerToolFlattensRunAndDispatches` 通过；`go test ./...`、`go vet ./...` 通过。缺口：Q103 持久容器 Shell/交接层级、Q104 进程列表与采样序列、Q105 挂载反查与网络列举、Q100 本地原生 API 独立授权、Q98 K8s/K3s/RKE2/OpenShift 探测（归 Phase 10）|
|[09b 镜像与 Compose](phase-09.md#t09b)|lead|待验收|`internal/container/image.go`（images/inspect/history/tag/pull/push/remove/save/load/digest compare）、`compose.go`（ls/config/validate/DependencyOrder/up/down/restart/stop/logs，down 永不删除卷）、`internal/app/containers.go` ImageAction/ImageSave/ImageLoad/Compose* 门面策略与脱敏、wire/daemon API/daemonclient/MCP 动作。测试：`internal/container`（`TestLifecycleImageAndComposeArgs` 等）、`internal/app.TestContainersFacadeLocalRuntime`（Compose 配置依赖顺序与 up、镜像查询/摘要）、`TestContainerToolFlattensRunAndDispatches`、`TestContainerRouteEndToEnd` 通过；镜像离线导入导出仅验证本地路径与远端路径加载，离线分发网络传输未端到端验证|
|[10a 集群定位](phase-10.md#t10a)|待分派|计划中|—|
|[10b 部署与配置](phase-10.md#t10b)|待分派|计划中|—|
|[10c 诊断与巡检](phase-10.md#t10c)|待分派|计划中|—|
|[10d 端口转发](phase-10.md#t10d)|待分派|计划中|—|
|[11a 批量编排](phase-11.md#t11a)|待分派|计划中|—|
|[11b 服务与工作流](phase-11.md#t11b)|待分派|计划中|—|
|[12a CLI 与审计](phase-12.md#t12a)|待分派|计划中|—|
|[12b TUI、REPL 与交付模板](phase-12.md#t12b)|待分派|计划中|—|
|[13a 多平台发行](phase-13.md#t13a)|待分派|计划中|—|
|[13b 迁移与回退](phase-13.md#t13b)|待分派|计划中|—|
|[14a 功能与安全回归](phase-14.md#t14a)|待分派|计划中|—|
|[14b 故障与性能](phase-14.md#t14b)|待分派|计划中|—|
|[14c 客户端与模型评测](phase-14.md#t14c)|待分派|计划中|—|
|[14d 独立验收](phase-14.md#t14d)|待分派|计划中|—|
