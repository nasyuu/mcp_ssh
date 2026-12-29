# 需求追踪矩阵

编号沿用 Q。每条决策为同号 AT 的预期，验证步骤见主任务及测试矩阵。末栏填提交、命令、产物路径。文档项采用评审，功能项必须复跑。

|决策|需求|主任务|用例|状态|证据|
|---|---|---|---|---|---|
|[Q1](decisions.md#q1)|REQ-1|[02a](../tasks/phase-02.md#t02a)|AT-1|待验收|dc2c4b9；cmd/mssh、cmd/mcp-ssh 单二进制（`make build`）|
|[Q2](decisions.md#q2)|REQ-2|[02b](../tasks/phase-02.md#t02b)|AT-2|待验收|dc2c4b9；`internal/daemon` 本地 Unix socket|
|[Q3](decisions.md#q3)|REQ-3|[02b](../tasks/phase-02.md#t02b)|AT-3|待验收|dc2c4b9；会话归属 Daemon（路由层）；客户端离开保留随 Phase 04 会话实现验证|
|[Q4](decisions.md#q4)|REQ-4|[13a](../tasks/phase-13.md#t13a)|AT-4|待验收|`internal/userservice` 系统服务生成与 `wire`/daemonclient；真实 Windows/macOS/Linux 运行时仅本机 darwin 验证，跨平台系统服务注册 NOT VERIFIED|
|[Q5](decisions.md#q5)|REQ-5|[02c](../tasks/phase-02.md#t02c)|AT-5|待验收|dc2c4b9；策略引擎为独立用例包，`internal/connect` 为首个共享用例|
|[Q6](decisions.md#q6)|REQ-6|[06a](../tasks/phase-06.md#t06a)|AT-6|待验收|4a19c63、9499313；`internal/mcpserver`（13 测试，含 stdio POC-07）、`internal/daemonclient`（TestDaemonClientRegistersPersistsAndCallsBackend）、CLI `mssh mcp serve`|
|[Q7](decisions.md#q7)|REQ-7|[03a](../tasks/phase-03.md#t03a)|AT-7|待验收|7a7d482；`host.Resolve` 临时 IP 不登记|
|[Q8](decisions.md#q8)|REQ-8|[03a](../tasks/phase-03.md#t03a)|AT-8|待验收|7a7d482；多级分组/标签/属性（host_test）|
|[Q9](decisions.md#q9)|REQ-9|[03a](../tasks/phase-03.md#t03a)|AT-9|待验收|7a7d482；参数优先级与权限只收窄（host_test）|
|[Q10](decisions.md#q10)|REQ-10|[03a](../tasks/phase-03.md#t03a)|AT-10|待验收|7a7d482；`host.Risk`/`Apply` 需审批（host_test）|
|[Q11](decisions.md#q11)|REQ-11|[03b](../tasks/phase-03.md#t03b)|AT-11|待验收|ca73731；`cred.Rotate`（TestRotationIsVisibleToTheNextConnection）|
|[Q12](decisions.md#q12)|REQ-12|[03a](../tasks/phase-03.md#t03a)|AT-12|待验收|7a7d482；最具体匹配、歧义停止（host_test）|
|[Q13](decisions.md#q13)|REQ-13|[03b](../tasks/phase-03.md#t03b)|AT-13|待验收|ca73731；原生钥匙串优先 + 离线加密库（vault）；系统钥匙串 Linux/Windows NOT VERIFIED|
|[Q14](decisions.md#q14)|REQ-14|[03b](../tasks/phase-03.md#t03b)|AT-14|待验收|ca73731；`cred.Describe` 仅元数据（TestDescribeNeverExposesSecrets）|
|[Q15](decisions.md#q15)|REQ-15|[04a](../tasks/phase-04.md#t04a)|AT-15|待验收|`internal/login`（Login Profile 步骤 ssh/su/sudo/expect/wait/manual，31 测试）；9c78d9c|
|[Q16](decisions.md#q16)|REQ-16|[04a](../tasks/phase-04.md#t04a)|AT-16|待验收|`internal/login`（隧道与交互两条路径，expect 分支/超时/人工介入）；9c78d9c|
|[Q17](decisions.md#q17)|REQ-17|[04a](../tasks/phase-04.md#t04a)|AT-17|待验收|`internal/login`（敏感输入绑定可信阶段，步骤字段校验 `internal/config`）；9c78d9c|
|[Q18](decisions.md#q18)|REQ-18|[04a](../tasks/phase-04.md#t04a)|AT-18|待验收|`internal/login`（Init/FailOn 条件，失败条件停止）；9c78d9c|
|[Q19](decisions.md#q19)|REQ-19|[04b](../tasks/phase-04.md#t04b)|AT-19|待验收|`internal/session`（进入/退出/返回指定层并复核 whoami/hostname/pwd，未知身份暂停写入，7 测试）；9c78d9c|
|[Q20](decisions.md#q20)|REQ-20|[04b](../tasks/phase-04.md#t04b)|AT-20|待验收|`internal/connpool`（同目标/用户/路径/权限复用，健康探测，5 测试）、`internal/connect`；a33e7e0|
|[Q21](decisions.md#q21)|REQ-21|[03c](../tasks/phase-03.md#t03c)|AT-21|待验收|`internal/session`（Exec、持久 Shell、后台任务由任务引擎承载）；9c78d9c|
|[Q22](decisions.md#q22)|REQ-22|[05a](../tasks/phase-05.md#t05a)|AT-22|待验收|`internal/session`（多命名会话、重复名拒绝）；9c78d9c|
|[Q23](decisions.md#q23)|REQ-23|[04b](../tasks/phase-04.md#t04b)|AT-23|待验收|`internal/session`（客户端离开保留会话，记录持久化）；9c78d9c|
|[Q24](decisions.md#q24)|REQ-24|[04b](../tasks/phase-04.md#t04b)|AT-24|待验收|`internal/session`（Daemon 重启恢复为 interrupted，Reconnect 逐级验证）；9c78d9c|
|[Q25](decisions.md#q25)|REQ-25|[04c](../tasks/phase-04.md#t04c)|AT-25|待验收|`internal/sshx` 保活失败计数、`internal/session` 空闲/授权期限回收与固定会话；9c78d9c|
|[Q26](decisions.md#q26)|REQ-26|[04c](../tasks/phase-04.md#t04c)|AT-26|待验收|`internal/session` Reconnect（L1 重连/L2 身份/L3 上下文/L4 终端分别报告，未知变更不重放）；9c78d9c|
|[Q27](decisions.md#q27)|REQ-27|[04c](../tasks/phase-04.md#t04c)|AT-27|待验收|`internal/session` tmux off/auto/required（required 缺失明确失败）；9c78d9c|
|[Q28](decisions.md#q28)|REQ-28|[05b](../tasks/phase-05.md#t05b)|AT-28|待验收|`internal/session/handover.go` Observe（实时/近期输出、认证输入隐藏）；f878bbc|
|[Q29](decisions.md#q29)|REQ-29|[05b](../tasks/phase-05.md#t05b)|AT-29|待验收|`internal/lease`、`internal/session` 租约过期后旧写入者 SESSION_TAKEN_OVER；f878bbc|
|[Q30](decisions.md#q30)|REQ-30|[05b](../tasks/phase-05.md#t05b)|AT-30|待验收|`internal/session` RequestControl（人工强制接管，运行中命令保留）；f878bbc|
|[Q31](decisions.md#q31)|REQ-31|[05b](../tasks/phase-05.md#t05b)|AT-31|待验收|`internal/session` 控制请求队列（排队/授予/超时/取消）；f878bbc|
|[Q32](decisions.md#q32)|REQ-32|[05b](../tasks/phase-05.md#t05b)|AT-32|待验收|`internal/session` HandBack（复核层级/用户/目录，脱敏摘要与备注）；f878bbc|
|[Q33](decisions.md#q33)|REQ-33|[02b](../tasks/phase-02.md#t02b)|AT-33|待验收|`internal/session` 多客户端身份与隔离（归属、人类/Agent 区分）；f878bbc|
|[Q34](decisions.md#q34)|REQ-34|[05b](../tasks/phase-05.md#t05b)|AT-34|待验收|`internal/session` 跨 Agent 默认隔离、授权转移与接收方确认；f878bbc|
|[Q35](decisions.md#q35)|REQ-35|[05c](../tasks/phase-05.md#t05c)|AT-35|待验收|966d9c9；`internal/app` ContextSummary（会话/任务/待审批摘要）+ 会话记录持久化|
|[Q36](decisions.md#q36)|REQ-36|[05c](../tasks/phase-05.md#t05c)|AT-36|待验收|966d9c9；`internal/app` ContextSummary 输出 Markdown，无需模型即可恢复上下文|
|[Q37](decisions.md#q37)|REQ-37|[05a](../tasks/phase-05.md#t05a)|AT-37|待验收|1de79de、bd03ee7；`task.Spec` Command/Program 两种形式，`executor.ExecCommand` 生成参数化命令|
|[Q38](decisions.md#q38)|REQ-38|[05a](../tasks/phase-05.md#t05a)|AT-38|待验收|2c9ec3f；exec 后端支持 cwd/env/用户/Shell/PTY/stdin/编码/超时：`sshx.ExecOptions` 新增 `WithInput`/`WithPTY`，exec 执行器按任务编码转换 stdin 与输出（UTF-8、GBK/GB18030、Big5、Shift_JIS/EUC-JP/EUC-ISO-2022-JP、EUC-KR、Latin-1、Windows-1252），用户覆盖传入 `ExecDial` 并以该用户拨号（`app.DialTask` 使用 `host.Call{User}` 解析/连接），Shell 参数包装到指定 shell；wire/API/MCP/CLI 新增 stdin/pty/encoding/shell/user 字段与参数；`TestExecStdinAndPTY`、`TestExecExecutorStdinPTYAndEncoding`、`TestExecTaskFlow`、全量 `go test ./...`、改动包 `-race`、`go vet`、`golangci-lint` 0 issues 通过|
|[Q39](decisions.md#q39)|REQ-39|[08b](../tasks/phase-08.md#t08b)|AT-39|待验收|bd03ee7、1de79de；`executor.Result` 统一退出码/信号/未知/耗时，`task.View` 输出有界|
|[Q40](decisions.md#q40)|REQ-40|[05a](../tasks/phase-05.md#t05a)|AT-40|待验收|bd03ee7；仅退出回执判定完成，超时/中断分别标记 timed_out/cancelled；e0c0297 隔离 SSH 退出后信号与重复 Wait 回归（-race 十轮通过，待验收）|
|[Q41](decisions.md#q41)|REQ-41|[05a](../tasks/phase-05.md#t05a)|AT-41|待验收|2c9ec3f、d82bc7b、aba3da6；`task.Spec` 新增 `InputPattern`/`CompletePattern`/`Interactive` 并在 `task.Engine` 中检测提示符→`waiting_input`；`Result.CompletedBy`/`Task.CompletedBy` 区分 `exit`、`signal`、`pattern`、`manual`、`interrupted`、`timeout`；`executor` 支持完成正则（`ErrExitUnknown` 时仅以匹配为完成依据）与持久 shell 标记；exec 以 SSH exit-status/exit-signal 判定，通道关闭无状态回执保持 `unknown`；人工助手/人工接管可 `Task.Resolve` 并以 `manual` 记录；公共能力经 `internal/app.TaskExecutor` 路由及 `wire`/daemon API/MCP/CLI 暴露；单元、隔离 SSH、API/MCP 测试通过（`TestInputWaitingCompletionAndManualResolve`、`TestShellExecutorCompletionPattern`、`TestExecExecutorInteractiveInputThroughEngine`、`TestSessionTaskAndHandoverFlow`）|
|[Q42](decisions.md#q42)|REQ-42|[05b](../tasks/phase-05.md#t05b)|AT-42|待验收|4a19c63、d82bc7b、aba3da6；`task.Engine.Input` 接受 `waiting_input` 任务的追加输入（`secret=true` 时寄存器密值并从输出脱敏），非等待状态显式 `INVALID_ARGUMENT`；`executor.Exec` 通过 `sshx.WithKeepStdin`/`ExecProcess.WriteInput` 写入，持久 shell/termx 经 `SendInput`、`SendSecret`、`Session.SendSecret` 写入；完成提示仅基于新输出窗口（含跨分片拼接），已应答的旧提示不会重复触发 `waiting_input`；`internal/sshtest` 非 PTY exec 使用独立 stdin 管道，命令退出不被打开的客户端 stdin 阻塞；daemon API `task.input`、MCP `mssh_task` action=`input`、CLI `task input --secret` 与 `exec --input-pattern/--complete-pattern/--interactive` 已接入；隔离 SSH/API/MCP/CLI 测试通过|
|[Q43](decisions.md#q43)|REQ-43|[05b](../tasks/phase-05.md#t05b)|AT-43|待验收|9c78d9c；`internal/login` Expect 分支/模板（Branches/Send/Credential/Manual）|
|[Q44](decisions.md#q44)|REQ-44|[11b](../tasks/phase-11.md#t11b)|AT-44|待验收|`internal/quickcmd.InstantiateProfile`（`TestInstantiateProfileSecretPlaceholders`）；`internal/app/commands.go` 快捷命令 login_profile 复用登录引擎与确认/秘密策略；`internal/app.TestQuickCommandConfirmationAndLoginTemplate`|
|[Q45](decisions.md#q45)|REQ-45|[05a](../tasks/phase-05.md#t05a)|AT-45|待验收|mssh_exec 的 mode=sync/async/auto 由 `internal/daemon/api/tasks.go` 解析并传给应用层；`internal/mcpserver/server.go` 暴露 mode 参数，sync 等待完成、async 立即返回任务、auto 由 daemon 决定，测试覆盖 `internal/mcpserver/input_test.go` 与 API/任务套件|
|[Q46](decisions.md#q46)|REQ-46|[05a](../tasks/phase-05.md#t05a)|AT-46|待验收|1de79de；`internal/task` 完整状态机与转移|
|[Q47](decisions.md#q47)|REQ-47|[05a](../tasks/phase-05.md#t05a)|AT-47|待验收|1de79de、bd03ee7；unknown 仅在收到回执后转 succeeded/failed|
|[Q48](decisions.md#q48)|REQ-48|[05a](../tasks/phase-05.md#t05a)|AT-48|待验收|1bdf04a 立即中断 race 20 次[证据](../reports/phase-14/scale.md)。bd03ee7；Interrupt interrupt/terminate/kill（INT/TERM/KILL 信号 + 关闭），确认后标记取消；e0c0297 隔离 SSH 退出后信号与重复 Wait 回归（-race 十轮通过，待验收）|
|[Q49](decisions.md#q49)|REQ-49|[05c](../tasks/phase-05.md#t05c)|AT-49|待验收|966d9c9、1de79de；`internal/output` 游标、尾行、过滤，`App.Follow` 增量|
|[Q50](decisions.md#q50)|REQ-50|[11a](../tasks/phase-11.md#t11a)|AT-50|待验收|`internal/batch.Freeze`（`TestFreezeAndDigest`）、`internal/app.TestBatchFacade`（目标冻结，新节点不进入执行集）|
|[Q51](decisions.md#q51)|REQ-51|[11a](../tasks/phase-11.md#t11a)|AT-51|待验收|`internal/batch.Execute`（`TestSerialOrder`/`TestParallelConcurrencyBound`/`TestRollingBatches`/`TestCanaryFailureSkipsRemainder`/`TestGroupStrategyOrder`/`TestFailureThresholdStopsDispatch`）；`internal/app.TestBatchFacade`|
|[Q52](decisions.md#q52)|REQ-52|[05a](../tasks/phase-05.md#t05a)|AT-52|待验收|1de79de；引擎全局/每主机/每客户端/每后端限额|
|[Q53](decisions.md#q53)|REQ-53|[11b](../tasks/phase-11.md#t11b)|AT-53|待验收|`internal/quickcmd.ResolveParams`/`RenderCommand`/`TargetAllowed`（`TestResolveParamsDefaultsAndTypes`/`TestResolveParamsRejectsInvalid`/`TestRenderCommandQuotesAndRejectsSecrets`/`TestTargetAllowed`）；`internal/config/automation.go` 校验（`TestValidateAutomationErrors`）|
|[Q54](decisions.md#q54)|REQ-54|[11b](../tasks/phase-11.md#t11b)|AT-54|待验收|`internal/workflow`（`TestExecuteRunsStepsWithConditionsAndReferences`/`TestExecuteRetriesAndReportsAttempts`/`TestExecuteFailureBranches`/`TestExecuteRollbackReverseOrder`）；`internal/app.TestWorkflowFacade`|
|[Q55](decisions.md#q55)|REQ-55|[05a](../tasks/phase-05.md#t05a)|AT-55|待验收|1de79de；幂等键同域同请求返回旧任务，异参拒绝|
|[Q56](decisions.md#q56)|REQ-56|[05c](../tasks/phase-05.md#t05c)|AT-56|待验收|1de79de、`internal/output`；head/tail/head_tail/range/filter/full/reference 有界视图|
|[Q57](decisions.md#q57)|REQ-57|[07c](../tasks/phase-07.md#t07c)|AT-57|待验收|`internal/inspect/inspect.go` Collect 磁盘/CPU/内存/进程/端口/服务/负载探测，失败保留原文（TestCollectParsesLinuxEvidence、TestCollectFallbacksAndFailuresKeepRaw）|
|[Q58](decisions.md#q58)|REQ-58|[07a](../tasks/phase-07.md#t07a)|AT-58|待验收|346a469；`internal/logsource` Source/SourcesFromProfile 文件/轮转/压缩/系统/容器/Pod/自定义命令统一源（TestSourceDiscoveryProfilesAndOpen、TestCommandSourcesAndLocators）|
|[Q59](decisions.md#q59)|REQ-59|[07a](../tasks/phase-07.md#t07a)|AT-59|待验收|346a469；`internal/config` LogProfiles 全局/组/主机引用与校验、临时路径参数（`logprofile_test.go`、TestSourceDiscoveryProfilesAndOpen）|
|[Q60](decisions.md#q60)|REQ-60|[07a](../tasks/phase-07.md#t07a)|AT-60|待验收|346a469；`internal/logsource` Discover 限深度/数量/时间，进程/服务/授权配置定位（TestCommandSourcesAndLocators、TestSourceDiscoveryProfilesAndOpen）|
|[Q61](decisions.md#q61)|REQ-61|[07a](../tasks/phase-07.md#t07a)|AT-61|待验收|346a469；时间过滤支持相对/绝对/跨天/前后/最近 N 条/任务窗口并标注时区可信度（TestParseFormatsAndTimezone、TestFilter）|
|[Q62](decisions.md#q62)|REQ-62|[07a](../tasks/phase-07.md#t07a)|AT-62|待验收|346a469；FilterEvents 关键词/正则/级别/排除/AND-OR/JSON 字段/行范围（TestFilter）|
|[Q63](decisions.md#q63)|REQ-63|[07a](../tasks/phase-07.md#t07a)|AT-63|待验收|346a469；物理行与事件两种读取，多行堆栈完整上下文（TestParseTextAndMultilineStack）|
|[Q64](decisions.md#q64)|REQ-64|[07a](../tasks/phase-07.md#t07a)|AT-64|待验收|346a469；文本/JSONL/Java/Nginx/Syslog/Python/自定义正则解析，失败保留原文（TestParseFormatsAndTimezone、TestParseCustomAndDetect）|
|[Q65](decisions.md#q65)|REQ-65|[07b](../tasks/phase-07.md#t07b)|AT-65|待验收|85eaf79；`internal/logwatch` Watcher Start/Pause/Resume/Stop/Events 独立 Watch 与增量读（TestIncrementalReadFilterAndCheckpoint）|
|[Q66](decisions.md#q66)|REQ-66|[07b](../tasks/phase-07.md#t07b)|AT-66|待验收|85eaf79；CheckpointStore 按文件身份+偏移/原生游标保存与临时检查点（TestIncrementalReadFilterAndCheckpoint）|
|[Q67](decisions.md#q67)|REQ-67|[07b](../tasks/phase-07.md#t07b)|AT-67|待验收|85eaf79；轮转/截断/重建/归档/重连/Pod 替换处理重复与缺口（TestRotationAndTruncationGaps、TestReconnectGap、TestUpdateSourcesPodReplaced）|
|[Q68](decisions.md#q68)|REQ-68|[07b](../tasks/phase-07.md#t07b)|AT-68|待验收|85eaf79；触发器关键词/阈值/静默仅通知，不产生授权（TestTriggersMatchThresholdSilence）|
|[Q69](decisions.md#q69)|REQ-69|[07c](../tasks/phase-07.md#t07c)|AT-69|待验收|`internal/diagnosis.BuildTimeline` 多节点时序合并/分组并标注时钟偏差、来源与位置（`internal/diagnosis` 测试）|
|[Q70](decisions.md#q70)|REQ-70|[07c](../tasks/phase-07.md#t07c)|AT-70|待验收|`internal/diagnosis.Correlate` Trace/Span/Request/Session/业务 ID 有证据建树（TestReplayFlowCaptureRedactsAndCorrelates）|
|[Q71](decisions.md#q71)|REQ-71|[07c](../tasks/phase-07.md#t07c)|AT-71|待验收|`internal/diagnosis.ClusterAnomalies` 异常归一聚类统计频率/首末时间/节点/样本（`internal/diagnosis` 测试）|
|[Q72](decisions.md#q72)|REQ-72|[07c](../tasks/phase-07.md#t07c)|AT-72|待验收|`internal/capture` Compare 时间段/主机/环境/检查点/任务比较与忽略字段（TestCaptureExportFormatsRedactionAndGaps）|
|[Q73](decisions.md#q73)|REQ-73|[07c](../tasks/phase-07.md#t07c)|AT-73|待验收|`internal/capture` Start/Mark/Stop 组织来源、业务标记、窗口与任务（TestCaptureExportFormatsRedactionAndGaps）|
|[Q74](decisions.md#q74)|REQ-74|[07c](../tasks/phase-07.md#t07c)|AT-74|待验收|`internal/capture.Export` ZIP/tar.gz/JSON/Markdown 诊断包，清单列缺口、脱敏、本地输出 0600（TestCaptureExportFormatsRedactionAndGaps）|
|[Q75](decisions.md#q75)|REQ-75|[07b](../tasks/phase-07.md#t07b)|AT-75|待验收|a3d220e 单条超限与百万轮转[证据](../reports/phase-14/scale.md)。85eaf79；`internal/logwatch` 远端按需过滤、本地有界缓冲、磁盘缓存与背压（TestBufferBoundsAndCheckpointStore）|
|[Q76](decisions.md#q76)|REQ-76|[07b](../tasks/phase-07.md#t07b)|AT-76|待验收|85eaf79；缓存/回放/审计独立保留，可固定/清理/禁止落盘并告警（`internal/logwatch` 缓存与 `internal/capture`）|
|[Q77](decisions.md#q77)|REQ-77|[08a](../tasks/phase-08.md#t08a)|AT-77|待验收|`internal/files`（List/Stat/Copy/Move/Delete/Mkdir）、`internal/app.Files`、`internal/mcpserver` mssh_file；`TestLocalFSConfinementAndSymlinks`、`TestCopyFileAndHistoryPrune` 通过|
|[Q78](decisions.md#q78)|REQ-78|[08a](../tasks/phase-08.md#t08a)|AT-78|待验收|`internal/files.Search`（深度/结果/软链接/二进制过滤、分页 offset）、MCP mssh_file search；`TestListAndSearch` 通过|
|[Q79](decisions.md#q79)|REQ-79|[08a](../tasks/phase-08.md#t08a)|AT-79|待验收|`internal/files.PreviewFile`（head/tail/行/字节段/上下文、二进制 base64、编码与换行识别、默认 64KiB/硬上限 4MiB）；`TestPreviewModesAndEncoding` 通过|
|[Q80](decisions.md#q80)|REQ-80|[08a](../tasks/phase-08.md#t08a)|AT-80|待验收|`internal/files.Edit`（replace/regex/insert/append/delete_lines/patch/overwrite、期望匹配数停止、ExpectedSHA256 冲突）；`TestEditPipelineValidationConflictAndRestore`、`TestApplyEditsOperations` 通过|
|[Q81](decisions.md#q81)|REQ-81|[08a](../tasks/phase-08.md#t08a)|AT-81|待验收|`internal/files.StructuredEdit`（JSON/YAML/TOML/INI/Properties/XML/env，保留注释与格式变化预览）；`TestStructuredFormats` 通过；POC-06 通过|
|[Q82](decisions.md#q82)|REQ-82|[08a](../tasks/phase-08.md#t08a)|AT-82|待验收|`internal/files`（原子临时文件写入验证后改名、元数据、备份历史、Diff/Masks）、`internal/app.Files`；`TestEditPipelineValidationConflictAndRestore`、`TestDiffAndSensitiveRedaction` 通过；POC-06 通过|
|[Q83](decisions.md#q83)|REQ-83|[08a](../tasks/phase-08.md#t08a)|AT-83|待验收|`internal/files.History`（List/Get/Restore）、`internal/app.Files.History/Restore`；`TestCopyFileAndHistoryPrune`、`TestEditPipelineValidationConflictAndRestore` 通过|
|[Q84](decisions.md#q84)|REQ-84|[08a](../tasks/phase-08.md#t08a)|AT-84|待验收|`internal/files.ValidateSyntax` 写前校验 + app 门面授权/审计；`TestEditPipelineValidationConflictAndRestore` 通过；POC-06 通过|
|[Q85](decisions.md#q85)|REQ-85|[08b](../tasks/phase-08.md#t08b)|AT-85|待验收|`internal/transfer` SFTP 流式传输与 tar/tar.gz/tar.bz2/tar.xz/zip 归档、可选 7z 解包；`TestPackAndExtractRoundTrip`、daemon API `TestTransferRemoteToLocalOverSFTP` 通过；SFTP 子系统不可用时远程文件门面自动降级到 SSH exec 流（`TestFilesRemoteExecStreamFallbackWhenSFTPUnavailable`），保留同一主机/登录用户/策略/根目录限制；容器/Pod 通道复用 `ExecFS` 参与中继复制，`TestFilesContainerTransferCopyRelay` 验证本地↔容器复制、SHA-256 与落盘；SCP/rsync 仍未实现|
|[Q86](decisions.md#q86)|REQ-86|[08b](../tasks/phase-08.md#t08b)|AT-86|待验收|`internal/transfer`/`internal/mirror` 递归、include/exclude、空目录、隐藏文件、时间权限与链接策略；`TestIncludeExcludeAndStalePlan`、`TestSymlinkPolicy` 通过|
|[Q87](decisions.md#q87)|REQ-87|[08b](../tasks/phase-08.md#t08b)|AT-87|待验收|5e08859 长度变化拒绝覆盖，P0 待独立复核[证据](../reports/phase-14/scale.md)。`internal/transfer.Copy` 分块流式、重试、限速、空间检查、续传前缀 SHA-256 复核、完成后改名；`TestCopyStreamsAndVerifies`、`TestCopyResumeVerifiesPrefix`、`TestCopyRefusesOverwriteAndLimit`、`TestCopyCancellationRemovesTemporary` 通过|
|[Q88](decisions.md#q88)|REQ-88|[08b](../tasks/phase-08.md#t08b)|AT-88|待验收|`internal/transfer.Manager` 异步 Job（bytes/total/speed/ETA/SHA-256、pause/resume/cancel、Resumable/Pausable 声明）；`TestManagerCompletesAndTracksDigest`、`TestManagerPauseResumeCancel`、`TestManagerFailureRecordsError` 通过|
|[Q89](decisions.md#q89)|REQ-89|[08b](../tasks/phase-08.md#t08b)|AT-89|待验收（部分）|Daemon 流式中转支持本地↔远端（`TestTransferRemoteToLocalOverSFTP` 通过）与远端↔远端；Q89 一对多/多对一：`app.Files.TransferBatch`（`internal/app/transfer_batch.go`）校验多对多/重名/非目录目标，逐一授权全部源与解析目标后经 daemon 中继串行复制，支持异步 `copy_batch` 作业、累计进度与失败即停；wire/daemon API `transfer.copy_batch`、daemonclient、MCP `mssh_transfer` action=`copy_batch`、CLI `transfer batch --source --destination` 已接入；`TestTransferBatchFanOutAndFanIn`、`TestTransferBatchValidationAndAsync`、`TestTransferBatchRoutes`、`TestMCPTransferCopyBatch` 通过（提交 e20ee4f）。仍缺 SCP/rsync/容器传输通道、直传另行授权与多跳逐跳能力；当前仅提供 daemon 中继路径|
|[Q90](decisions.md#q90)|REQ-90|[08b](../tasks/phase-08.md#t08b)|AT-90|待验收|`FileTarget.User`/`Session` 显式字段；session 目标显式拒绝（`CAPABILITY_UNAVAILABLE`），未授权用户目标由策略/主机检查拒绝，禁静默提权；实现见 `internal/app/files.go` 与 `internal/transfer`|
|[Q91](decisions.md#q91)|REQ-91|[08b](../tasks/phase-08.md#t08b)|AT-91|待验收|单跳传输前逐跳能力由 `internal/connect` 主机校验与策略授权完成；SFTP 不可用时选择 SSH exec 流并在缺能力时显式报错（Q85）；多跳逐跳能力声明未实现|
|[Q92](decisions.md#q92)|REQ-92|[10a](../tasks/phase-10.md#t10a)|AT-92|待验收 — 主机/SFTP 文件经 `internal/files` 与 `internal/app.Files` 统一门面；容器/Pod 文件经 `internal/files/execfs.go` 的 `ExecFS` 复用同一 `FS` 接口（POSIX sh/stat/date 等工具、根目录越界校验、只读卷/只读挂载拒绝、缺工具 `CAPABILITY_UNAVAILABLE`），`TestFilesContainerTransferCopyRelay` 覆盖容器文件中继传输，已接入 `wire`/daemon API `files.execute`/MCP `mssh_file`/`mssh_transfer` 与 CLI `file` 的 `--pod/--namespace/--context/--kubeconfig/--container/--runtime` 参数；测试 `internal/files.TestExecFS*`、`internal/app.TestFilesContainerStoreLifecycleAndReadOnlyMount`/`TestFilesPodStoreLifecycleAndMissingContainer`、`internal/cluster.TestPodVolumeMountsAndErrors` 通过（提交 9eeec29、fb24cef）；真实容器与 K8s 集群 NOT VERIFIED|—|
|[Q93](decisions.md#q93)|REQ-93|[08c](../tasks/phase-08.md#t08c)|AT-93|待验收|`internal/files.Diff`/StructuredChanges 敏感值仅示变化；`TestDiffAndSensitiveRedaction` 通过|
|[Q94](decisions.md#q94)|REQ-94|[08c](../tasks/phase-08.md#t08c)|AT-94|待验收|5e08859 万文件逐项比较[证据](../reports/phase-14/scale.md)。`internal/mirror.Compare/Preview/Apply` 增量、dry-run、mirror（默认不删）、无自动双向；`TestDryRunDoesNotWriteAndDefaultDoesNotDelete`、`TestMirrorDeleteAndUpdate`、`TestIncludeExcludeAndStalePlan` 通过|
|[Q95](decisions.md#q95)|REQ-95|[08c](../tasks/phase-08.md#t08c)|AT-95|待验收|`internal/transfer` 归档与越界/链接检查（tar 系列、zip，7z 仅解包）；`TestExtractRejectsTraversalAndEscapingSymlink`、`TestExtractRejectsZipSlipAndCorrupt7z` 通过；POC-06 通过|
|[Q96](decisions.md#q96)|REQ-96|[08a](../tasks/phase-08.md#t08a)|AT-96|待验收|`internal/files` 本地/远端根与真实链接检查、`FileSettings` 限额（读写/搜索/传输/并发）、策略 `file.*`；`TestLocalFSConfinementAndSymlinks`、`internal/config` 配置测试通过|
|[Q97](decisions.md#q97)|REQ-97|[08c](../tasks/phase-08.md#t08c)|AT-97|待验收|`internal/app.SyncPreview/Execute` 生成计划、审批（策略/审批 ID）、执行前 `ErrStalePlan` 复核（转 `FILE_CONFLICT`）；`TestIncludeExcludeAndStalePlan`、`TestSyncPreviewApplyExecuteLocal`、daemon API `TestTransferAndSyncRoutes` 通过|
|[Q98](decisions.md#q98)|REQ-98|[09a](../tasks/phase-09.md#t09a)|AT-98|待验收（部分）— `internal/container` docker/podman/nerdctl 兼容 + compose 探测；Docker CLI 路径经 `TestContainersFacadeLocalRuntime`/`TestContainerRouteEndToEnd` 隔离假 CLI 验证，Podman/nerdctl 兼容分支未在本机运行（无运行时）；集群发行版探测已补强（提交 afb2ece）：`cluster.Probe.Distribution` 识别 `kubernetes`/`k3s`/`rke2`/`openshift`（版本串 `k3s`/`rke2` 与 `/apis` 组 `route.openshift.io`/`project.openshift.io`/`apps.openshift.io`），`TestProbeDetectsDistribution`/`TestProbeDistributionUnknownWhenUnavailable` 通过，真实 K3s/RKE2/OpenShift 集群仍 NOT VERIFIED|
|[Q99](decisions.md#q99)|REQ-99|[09a](../tasks/phase-09.md#t09a)|AT-99|待验收（部分）— `internal/container.Detector` 按需只读探测 version/context/rootless/compose，结果缓存 TTL 并在 Invalidate/主机变更时重探；`TestQuoteAndDetectWithCache`、`TestContainersFacadeLocalRuntime` Probe 通过；真实 Docker/Podman 守护进程检测未在本机验证|
|[Q100](decisions.md#q100)|REQ-100|[09a](../tasks/phase-09.md#t09a)|AT-100|待验收（部分）— 远端通过 `connect.Connection.Exec` 以参数数组引号执行 CLI（`internal/app/containers.go` sshRunner），不复制远端凭据；本地原生 API 独立授权未实现（统一走 CLI）|
|[Q101](decisions.md#q101)|REQ-101|[09a](../tasks/phase-09.md#t09a)|AT-101|待验收（部分）— 主机 + 容器 ID/名称 + Compose 项目/服务统一寻址（`ContainerRequest.Host/ID/Ref/Compose`）；集群/Namespace/Pod 寻址归 Phase 10|
|[Q102](decisions.md#q102)|REQ-102|[09a](../tasks/phase-09.md#t09a)|AT-102|待验收 — `ContainerList/Inspect/Stats/Logs/Run/Create/ContainerAction(start/stop/kill/pause/unpause/restart/rename/remove)` 全部经 `authorize` 策略与 `container.write`/`container.read` 门控（`TestContainersFacadeLocalRuntime`、`TestContainerRouteEndToEnd`）；策略动作 `container.*` 已加入 `internal/policy`|
|[Q103](decisions.md#q103)|REQ-103|[09a](../tasks/phase-09.md#t09a)|AT-103|待验收 — 非交互 `ContainerExec` 支持 user/workdir/env/input；持久容器 Shell（`internal/container/shell.go`、`internal/app/container_shells.go`/`container_shell_runner.go`）支持 TTY/管道、Shell/用户/目录/环境、有界屏幕、输入所有权、交接/强制接管（仅人工）、resize/release/close、退出状态与清理；已接入 wire/daemon API `container.execute`/daemonclient/MCP `mssh_container`/CLI `container shell *` 与 `container.exec` 策略；隔离 PTY、假 runtime、API/MCP/CLI 与 race/lint 测试通过；真实 Docker/Podman/nerdctl 及远端 SSH 容器 Shell NOT VERIFIED（提交 6084ea1）|
|[Q104](decisions.md#q104)|REQ-104|[09a](../tasks/phase-09.md#t09a)|AT-104|待验收 — `InspectContainer` 返回重启/退出码/OOM/健康/健康日志/进程 PID 快照，`ContainerStats` 返回 CPU/内存/网络/块 IO/PIDs 并标记 `Missing` 缺字段（`TestListInspectStatsExec`、`TestStatsMissingFieldsAreReported`）；`Processes` 通过 docker/nerdctl `top -eo` 与 podman `top` 描述符返回进程列表、空结果显示 `Missing=["processes"]`，`StatsSeries` 提供 1–60 个带间隔/上下文取消的采样序列并汇总缺失字段（`TestProcessesRuntimeArgsAndParsing`、`TestProcessesMissingAndValidation`、`TestStatsSeriesValidationAndSamples`、`TestStatsSeriesHonoursContextWhileWaiting`）；应用层对进程 Args 脱敏并通过 `container.processes`/`container.samples` 接入 API/MCP/CLI（`TestContainersFacadeLocalRuntime`、`TestContainerRouteEndToEnd`、`TestContainerToolFlattensRunAndDispatches`）|
|[Q105](decisions.md#q105)|REQ-105|[09a](../tasks/phase-09.md#t09a)|AT-105|待验收 — Inspect 返回挂载/网络/端口/镜像/启动参数/标签，Env 与 Labels 敏感键脱敏（`TestContainersFacadeLocalRuntime` 断言 TOKEN 掩码、APP_ENV 保留）；新增 `container.MountLookup`/`NetworkInfo`/`Networks`（挂载来源/卷名/容器内目标反查，跨容器 inspect，`Missing` 标记缺失字段）、应用层 `ContainerMounts`/`Networks`（策略 `container.read` 与脱敏）、wire `source`/`mounts`/`networks`、daemon API `mounts.lookup`/`networks.list`、MCP `mssh_container` 与 CLI `container mounts/networks`（提交 d8427c7）；测试 `TestMountLookupMatchesAndInspectsAll`、`TestNetworksParseAndMissing`、`TestContainersFacadeLocalRuntime`、`TestContainerRouteEndToEnd`、`TestContainerToolFlattensRunAndDispatches` 通过|
|[Q106](decisions.md#q106)|REQ-106|[09b](../tasks/phase-09.md#t09b)|AT-106|待验收 — `Images/ImageInspect/ImageHistory/ImageAction(pull/push/tag/remove)/ImageSave/ImageLoad`、`ImageInspect.DigestOf` 与 `CompareDigests`（`internal/container` `TestLifecycleImageAndComposeArgs`、`internal/app.TestContainersFacadeLocalRuntime`）；离线导入导出仅验证本地路径与远端路径加载，跨主机传输未端到端验证|
|[Q107](decisions.md#q107)|REQ-107|[09b](../tasks/phase-09.md#t09b)|AT-107|待验收 — `ComposeList/ComposeValidate/ComposeConfig/DependencyOrder/ComposeUp/Down/Restart/Stop/Logs`（`TestLifecycleImageAndComposeArgs` 断言 down 不含 -v、依赖顺序 db→web；`TestContainersFacadeLocalRuntime` 覆盖 config/依赖/up；daemon API `TestContainerRouteEndToEnd` 经真实 app）；真实 compose CLI 未在本机运行（无 docker）|
|[Q108](decisions.md#q108)|REQ-108|[10a](../tasks/phase-10.md#t10a)|AT-108|待验收 — 每次请求显式携带 kubeconfig/context/namespace，不修改共享当前值（`internal/cluster/kube.go` 参数构造与测试断言）|—|
|[Q109](decisions.md#q109)|REQ-109|[10a](../tasks/phase-10.md#t10a)|AT-109|待验收 — get/list/describe/watch/events 支持选择器、分页、常用资源与 CRD；假 kubectl 测试通过（`TestClusterFacadeKubectlReadWrite`）|—|
|[Q110](decisions.md#q110)|REQ-110|[10a](../tasks/phase-10.md#t10a)|AT-110|待验收 — 按工作负载/Service/标签解析 Pod，写入与交互要求唯一匹配，拒绝随机选择（`internal/cluster/kube.go` ResolvePods；`TestClusterFacadeKubectlReadWrite`）|—|
|[Q111](decisions.md#q111)|REQ-111|[10a](../tasks/phase-10.md#t10a)|AT-111|待验收 — 多容器 Pod Exec/Logs/终端与无 Shell 降级（`cluster.exec`、MCP `mssh_k8s` kubernetes 预设）；真实集群 NOT VERIFIED|—|
|[Q112](decisions.md#q112)|REQ-112|[10a](../tasks/phase-10.md#t10a)|AT-112|待验收 — 当前/上次/Init/Sidecar/多副本日志并保留 UID、重启序号与缺口（`internal/cluster/kube.go` PodLogs；`TestDaemonClientClusterAndForwardActions`）|—|
|[Q113](decisions.md#q113)|REQ-113|[10b](../tasks/phase-10.md#t10b)|AT-113|待验收 — Apply/Diff/Patch/Edit/Scale/Restart/发布状态/历史/回滚/Delete/Wait（`internal/cluster/apply.go`、`helm.go`；`TestClusterFacadeConfigMapEditHistoryRollback`、`TestClusterFacadeHelmAndKustomize`）|—|
|[Q114](decisions.md#q114)|REQ-114|[10b](../tasks/phase-10.md#t10b)|AT-114|待验收 — ConfigMap 编辑/比较/引用/回滚，乐观并发冲突 `FILE_CONFLICT`，敏感键脱敏，Secret 默认仅元数据（`TestClusterFacadeConfigMapEditHistoryRollback` 断言 TOKEN 掩码、NEW_KEY 写入与冲突）|—|
|[Q115](decisions.md#q115)|REQ-115|[10c](../tasks/phase-10.md#t10c)|AT-115|待验收 — 异常诊断收集事件、退出码、历史/Init 日志、探针、资源、挂载与节点证据（`internal/cluster/diagnose.go`；`TestClusterFacadeKubectlReadWrite`、`TestClusterFacadeConfigMapEditHistoryRollback` 场景）|—|
|[Q116](decisions.md#q116)|REQ-116|[10c](../tasks/phase-10.md#t10c)|AT-116|待验收 — Ingress→后端及配置/存储/节点关系可追溯（`internal/cluster` trace 逻辑；隔离假 kubectl e2e）|—|
|[Q117](decisions.md#q117)|REQ-117|[10c](../tasks/phase-10.md#t10c)|AT-117|待验收 — 授权范围巡检副本/Ready/重启/告警/存储/资源/端点，未检查项显式标注（`internal/cluster` 诊断巡检；`daemonclient.TestDaemonClientClusterAndForwardActions`）|—|
|[Q118](decisions.md#q118)|REQ-118|[10d](../tasks/phase-10.md#t10d)|AT-118|待验收 — 本地回环与 K8s Pod/Service 转发默认回环、限目标/端口/有效期（`internal/forward` 本地回环转发、过期与范围测试；`TestForwardLocalTunnelLifecycle`、`TestForwardKubernetesPodPortForward`）|—|
|[Q119](decisions.md#q119)|REQ-119|[10d](../tasks/phase-10.md#t10d)|AT-119|待验收 — 远程转发与 SOCKS5 首版提供且默认禁用，人工限定范围（`internal/forward.TestRemoteAndSOCKS5DisabledByDefault`、`TestRemoteForwardWithAllowedScope`、`TestScopeRestrictsTargetsAndPorts`）；真实网络 NOT VERIFIED|—|
|[Q120](decisions.md#q120)|REQ-120|[10b](../tasks/phase-10.md#t10b)|AT-120|待验收 — Helm 查询/Values/模板/离线安装/升级/卸载/历史/回滚（`internal/cluster/helm.go`；`TestClusterFacadeHelmAndKustomize`）；真实 helm NOT VERIFIED|—|
|[Q121](decisions.md#q121)|REQ-121|[10b](../tasks/phase-10.md#t10b)|AT-121|待验收 — 多文档 YAML、Kustomize build、Diff、dry-run、发布检查与失败采集（`internal/cluster/apply.go`、`kustomize.go`；`TestClusterFacadeHelmAndKustomize`）|—|
|[Q122](decisions.md#q122)|REQ-122|[11b](../tasks/phase-11.md#t11b)|AT-122|待验收|`internal/service`（`TestResolveSystemdAndProcess`/`TestResolveContainerAndKubernetes`/`TestResolveErrors`）；`internal/app.TestServiceFacade`（本地 process 与假 systemd/容器/集群映射）；真实远端服务 NOT VERIFIED|
|[Q123](decisions.md#q123)|REQ-123|[02c](../tasks/phase-02.md#t02c)|AT-123|待验收|dc2c4b9；`internal/policy` 模式基线（TestModeBaselines）|
|[Q124](decisions.md#q124)|REQ-124|[02c](../tasks/phase-02.md#t02c)|AT-124|待验收|dc2c4b9；DENY>ASK>ALLOW（TestDenyWinsOverAllowAndAsk）|
|[Q125](decisions.md#q125)|REQ-125|[02c](../tasks/phase-02.md#t02c)|AT-125|待验收|dc2c4b9；未匹配按模式基线、custom 全拒绝（TestAskConvertsAllowAndUnmatchedIsDenied）|
|[Q126](decisions.md#q126)|REQ-126|[02c](../tasks/phase-02.md#t02c)|AT-126|待验收|dc2c4b9；L1/L2/L3 shell 等级（TestShellLevelsAndPrivilege）|
|[Q127](decisions.md#q127)|REQ-127|[05d](../tasks/phase-05.md#t05d)|AT-127|待验收|9b3113b；`policy.Request.HighRisk` 高危命令强制审批|
|[Q128](decisions.md#q128)|REQ-128|[04a](../tasks/phase-04.md#t04a)|AT-128|未验证|—|
|[Q129](decisions.md#q129)|REQ-129|[05d](../tasks/phase-05.md#t05d)|AT-129|待验收|f754741；审批仅人工可决定，自批/非人工拒绝（`approval.Service.Decide`）|
|[Q130](decisions.md#q130)|REQ-130|[05d](../tasks/phase-05.md#t05d)|AT-130|待验收|f754741；once 作用域单次消费，plan hash 不匹配拒绝|
|[Q131](decisions.md#q131)|REQ-131|[11a](../tasks/phase-11.md#t11a)|AT-131|待验收|`internal/batch.Digest` 目标+内容计划绑定（`TestFreezeAndDigest`）；`internal/workflow.Digest`（`TestExecuteCancellationAndDigest`）；`internal/app.TestBatchFacade`/`TestWorkflowFacade` 计划摘要变化重审与已授权回滚；审批 `approval` 绑定 plan hash|
|[Q132](decisions.md#q132)|REQ-132|[11a](../tasks/phase-11.md#t11a)|AT-132|待验收|`internal/batch.Execute` 策略处理模式暂停/跳过/终止（`TestPolicyHandlingModes`/`TestFailureThresholdStopsDispatch`）；`internal/app` 自动化入口策略越界审批/拒绝|
|[Q133](decisions.md#q133)|REQ-133|[05d](../tasks/phase-05.md#t05d)|AT-133|待验收|619647f；`internal/task/emergency.go` EmergencyStop/StopClient/Freeze/Resume 与 unknown/unconfirmed 列表、`internal/lease.RevokeHolder/RevokeAll`、`internal/session.RevokeClient/RevokeAllLeases`、`client.revoke` 联动、`daemon.emergency_stop/resume` API 与 CLI；测试 `internal/task.TestEmergencyStop*`、`TestStopClient*`、`internal/lease.TestRevoke*`、`internal/session.TestRevokeClientAndAllLeases`、`internal/daemon/api.TestEmergencyStop*`/`TestClientRevokeStops*` 通过；客户端显式暂停与断连联动（bc0e715）：`task.Engine.PauseClient/PauseClientOnDisconnect/ResumeClient/ResumeClientAuto`、daemon `client.pause/client.resume` 人工专属 API 与 CLI `client pause/resume`、IPC 最后会话断开自动暂停并在重连时仅清除自动暂停（显式暂停保持）；测试 `internal/task.TestPauseClient*`/`TestDisconnectAutoPause*`、`internal/daemon/api.TestClientPause*`/`TestClientDisconnect*`/`TestReconnectAuto*` 通过|
|[Q134](decisions.md#q134)|REQ-134|[03b](../tasks/phase-03.md#t03b)|AT-134|待验收|ca73731；绑定取自实际目标/用户/阶段（TestResolveBindsCredentialToActualTargetUserAndStage）|
|[Q135](decisions.md#q135)|REQ-135|[03c](../tasks/phase-03.md#t03c)|AT-135|待验收|a33e7e0；逐跳 known_hosts、首连人工确认、变更阻断（connect_test）；主机 CA（@cert-authority）未验证|
|[Q136](decisions.md#q136)|REQ-136|[03b](../tasks/phase-03.md#t03b)|AT-136|待验收|ca73731；无人值守拒绝交互解锁（TestUnattendedModeRejectsInteractiveUnlock）|
|[Q137](decisions.md#q137)|REQ-137|[03c](../tasks/phase-03.md#t03c)|AT-137|待验收|a33e7e0；密码/私钥/加密私钥/Agent/交互+MFA（sshx_test、connect_test）；证书仅 sshx 单元级，Agent 转发默认关于会话层落实|
|[Q138](decisions.md#q138)|REQ-138|[02d](../tasks/phase-02.md#t02d)|AT-138|待验收|7617f5d；`internal/audit` 记录字段齐全（audit_test）|
|[Q139](decisions.md#q139)|REQ-139|[02c](../tasks/phase-02.md#t02c)|AT-139|待验收|dc2c4b9；`internal/approval` 禁自批、作用域 once/task/session/time/plan/template、过期|
|[Q140](decisions.md#q140)|REQ-140|[09a](../tasks/phase-09.md#t09a)|AT-140|待验收（部分）— `container.privileged` 无基线规则默认拒绝，`ContainerRun/Create` 对 Privileged、敏感宿主挂载、Secret 类环境变量先走 `container.privileged` 授权否则返回 PERMISSION_DENIED（`TestContainersFacadeLocalRuntime` 断言特权与 /etc 挂载被拒）；集群 RBAC 归 Phase 10|
|[Q141](decisions.md#q141)|REQ-141|[02b](../tasks/phase-02.md#t02b)|AT-141|待验收|688c49e、dc2c4b9；`internal/peercred` + ipc 对端 uid 校验、fail-closed（ipc_test）|
|[Q142](decisions.md#q142)|REQ-142|[02b](../tasks/phase-02.md#t02b)|AT-142|待验收|dc2c4b9；`client.register/list/revoke`（daemon_test 撤销后会话被关闭）|
|[Q143](decisions.md#q143)|REQ-143|[02c](../tasks/phase-02.md#t02c)|AT-143|待验收|ca73731；`internal/cred` 绑定目标/用户/阶段（cred_test）|
|[Q144](decisions.md#q144)|REQ-144|[02d](../tasks/phase-02.md#t02d)|AT-144|待验收|7617f5d；哈希链校验、轮转、保留、低磁盘降级（rotate_test/tamper_test/degraded_unix_test）|
|[Q145](decisions.md#q145)|REQ-145|[12a](../tasks/phase-12.md#t12a)|AT-145|待验收|fc28be0；`internal/audit` 哈希链与事件关联（task/session/approval/plan/capture ID）；`cli audit export` 支持 JSON/CSV/Markdown 与 class/since/until/client/action/limit 过滤，`internal/audit/export_test.go`、`internal/cli/cmd_logs.go`；`TestOutputStrictlySeparated`|
|[Q146](decisions.md#q146)|REQ-146|[02d](../tasks/phase-02.md#t02d)|AT-146|待验收|7617f5d；`audit.Export` JSON/CSV/Markdown（export_test）|
|[Q147](decisions.md#q147)|REQ-147|[02a](../tasks/phase-02.md#t02a)|AT-147|待验收|dc2c4b9；`internal/cli`（mcp-ssh 别名二进制 cmd/mcp-ssh）|
|[Q148](decisions.md#q148)|REQ-148|[06a](../tasks/phase-06.md#t06a)|AT-148|待验收|4a19c63；8 个高频独立工具 + discover 领域 action（TestPresetsPublishOnlyTheirTools）|
|[Q149](decisions.md#q149)|REQ-149|[06a](../tasks/phase-06.md#t06a)|AT-149|待验收|4a19c63；minimal/debug 预设（TestPresetsPublishOnlyTheirTools）；按评测优化留 Phase 14|
|[Q150](decisions.md#q150)|REQ-150|[06b](../tasks/phase-06.md#t06b)|AT-150|未验证|4a19c63、9499313；首版 8 核心工具已发布；16 个扩展工具随 Phase 07–11 领域模块补齐（未完成）|
|[Q151](decisions.md#q151)|REQ-151|[06a](../tasks/phase-06.md#t06a)|AT-151|待验收|4a19c63；8 个预设 minimal/debug/diagnosis/deployment/container/kubernetes/full/custom，默认 debug（TestPresetsPublishOnlyTheirTools）|
|[Q152](decisions.md#q152)|REQ-152|[06a](../tasks/phase-06.md#t06a)|AT-152|待验收|4a19c63；discover overview/describe/search/example（TestDiscoverOverviewDescribeSearch）|
|[Q153](decisions.md#q153)|REQ-153|[06a](../tasks/phase-06.md#t06a)|AT-153|待验收|4a19c63；严格 JSON Schema 必填/枚举/未知字段（TestArgumentsAreValidatedStrictly）|
|[Q154](decisions.md#q154)|REQ-154|[06a](../tasks/phase-06.md#t06a)|AT-154|待验收|4a19c63；统一结果 structuredContent + 文本 + isError（TestErrorEnvelopeCarriesStableCodes）|
|[Q155](decisions.md#q155)|REQ-155|[06a](../tasks/phase-06.md#t06a)|AT-155|待验收|4a19c63；detail compact/summary/normal/verbose（TestDetailLevelsShapeTheText）|
|[Q156](decisions.md#q156)|REQ-156|[06a](../tasks/phase-06.md#t06a)|AT-156|待验收|4a19c63；稳定错误码/可重试/恢复建议（TestErrorEnvelopeCarriesStableCodes）|
|[Q157](decisions.md#q157)|REQ-157|[06c](../tasks/phase-06.md#t06c)|AT-157|待验收|72aff97；`internal/mcpserver/tasks_ext.go` 协商 experimental tasks 能力并提供 tasks/get、tasks/list、tasks/cancel、tasks/result 自定义方法，Task ID 轮询路径保留（TestTasksExtensionNegotiationAndMethods）|
|[Q158](decisions.md#q158)|REQ-158|[06c](../tasks/phase-06.md#t06c)|AT-158|待验收|72aff97；`internal/mcpserver/resources.go` 事件轮询推送 resources/updated，`progress.go` 等待任务时 notifications/progress，游标分页兜底（TestResourceSubscriptionsPushUpdatesFromEvents、TestTaskWaitEmitsProgressNotifications）|
|[Q159](decisions.md#q159)|REQ-159|[06c](../tasks/phase-06.md#t06c)|AT-159|待验收|72aff97；mssh://hosts、mssh://sessions/{id}、mssh://tasks/{id}/output 每次读取经 Backend 复核权限，等价 Tool 保留（TestResourcesAreReadThroughTheBackendPerCall）|
|[Q160](decisions.md#q160)|REQ-160|[12b](../tasks/phase-12.md#t12b)|AT-160|待验收|fc28be0；`internal/skills` 内嵌 6 套 Skills（mssh/mssh-debug/mssh-deployment/mssh-environment-check/mssh-k8s-diagnosis/mssh-log-analysis，均含 MSSH 工具引用），`TestShipsSixSkillsWithFrontMatter`/`TestInstallWritesOnlyChangedFiles`；CLI `mssh mcp serve` 与 client 接入|
|[Q161](decisions.md#q161)|REQ-161|[12a](../tasks/phase-12.md#t12a)|AT-161|待验收|fc28be0；`internal/cli` 统一多层级资源/动作/目标/选项（`cmd_core.go`/`cmd_files.go`/`cmd_logs.go`/`cmd_container.go`/`cmd_cluster.go`/`cmd_automation.go` 等），全部复用 `wire.Backend` 与 app 业务门面|
|[Q162](decisions.md#q162)|REQ-162|[12a](../tasks/phase-12.md#t12a)|AT-162|待验收|fc28be0；`internal/alias` 解析别名/IP/`user@host`/端口/跳板/快捷命令，内置名冲突时不做快捷展开（需显式 `connect`）；`internal/cli/root.go` `expandShortcut` 与 `knownHostTarget`；`TestResolveShortcuts`/`TestResolveLeavesBuiltinsAndErrors`/`TestUnknownCommandAndBadFlagAreInvalidArguments`|
|[Q163](decisions.md#q163)|REQ-163|[12b](../tasks/phase-12.md#t12b)|AT-163|待验收|fc28be0；`internal/tui` 主机/会话/传输/日志/审批标签、导航与操作（接管 queue/force、关闭会话、取消任务、审批决定、急停锁定），`TestModelViewsAndKeys`/`TestCursorStaysInRange`/`TestTUIRequiresTerminal`；`internal/cli/cmd_tui.go`|
|[Q164](decisions.md#q164)|REQ-164|[12b](../tasks/phase-12.md#t12b)|AT-164|待验收|fc28be0；`internal/repl` 本地/远端提示符与输入路由、`use` 上下文、`:` 强制本地、`!` 本地命令、历史/补全/管道模式（4 测试）；`internal/cli/cmd_repl.go`、`TestREPLCommandPiped`|
|[Q165](decisions.md#q165)|REQ-165|[12a](../tasks/phase-12.md#t12a)|AT-165|待验收|fc28be0；`internal/render` table/text/json/jsonl/yaml/csv/markdown/quiet 输出并拒绝未知格式（6 测试）；CLI 结果走 stdout、进度/错误走 stderr，`TestOutputStrictlySeparated`|
|[Q166](decisions.md#q166)|REQ-166|[12a](../tasks/phase-12.md#t12a)|AT-166|待验收|fc28be0；`internal/cli/completion.go` 生成 zsh/bash/fish/PowerShell 补全脚本，`connect`/`exec` 主机与别名（经后端 HostList 权限过滤）及 `--user` 允许用户上下文，会话命令 ID 补全；`TestCompletionContextsAndShells`|
|[Q167](decisions.md#q167)|REQ-167|[12a](../tasks/phase-12.md#t12a)|AT-167|待验收|fc28be0；非交互模式有界等待（`--timeout`、`--non-interactive` 不等待人工），退出码由 `errcode.ExitCode` 稳定映射，远端命令码独立不在退出码中；`internal/cli/cli.go`/`root.go`/`cmd_core.go`|
|[Q168](decisions.md#q168)|REQ-168|[06b](../tasks/phase-06.md#t06b)|AT-168|待验收|9499313；`internal/mcpconfig` 7 客户端（3 测试）、CLI `mssh mcp config`（JSON/TOML/claude mcp add）|
|[Q169](decisions.md#q169)|REQ-169|[06b](../tasks/phase-06.md#t06b)|AT-169|待验收|9499313；`internal/doctor` 7 测试、CLI `mssh doctor`（协议/权限/工具/凭据/登录路径，远程探测 --remote-probe 显式开启）|
|[Q170](decisions.md#q170)|REQ-170|[06c](../tasks/phase-06.md#t06c)|AT-170|待验收|9499313、72aff97；stdio 默认，`mssh mcp serve --http-addr` 显式开启 Streamable HTTP（非回环需 TLS），独立 Bearer 令牌（TestHTTPTransportIsOptInAndTokenProtected）|
|[Q171](decisions.md#q171)|REQ-171|[13a](../tasks/phase-13.md#t13a)|AT-171|待验收|`scripts/release.sh` 单 `mssh` 可执行文件（`mcp-ssh` 为可选 MCP 启动别名）；`internal/skills` 内嵌六套 Skills 经 `mssh mcp skills` 安装；配置/迁移/帮助/模板在二进制内，运行数据独立（`internal/cli/release_cli_test.go`、`internal/skills/skills_test.go`）|
|[Q172](decisions.md#q172)|REQ-172|[13a](../tasks/phase-13.md#t13a)|AT-172|待验收|`./scripts/release.sh VERSION=1.0.0` 生成 darwin/linux/windows × amd64/arm64 六包；`mssh-release verify --dir dist` 清单校验通过；六平台仅交叉编译验证，非本机平台运行 NOT VERIFIED|
|[Q173](decisions.md#q173)|REQ-173|[13a](../tasks/phase-13.md#t13a)|AT-173|待验收|`internal/cli/init.go` 便携模式凭据库固定 file 后端（`TestPortableInitUsesFileCredentialStore`）；标准模式默认系统钥匙串/文件按配置，真实平台钥匙串 NOT VERIFIED|
|[Q174](decisions.md#q174)|REQ-174|[02a](../tasks/phase-02.md#t02a)|AT-174|待验收|dc2c4b9；`init --portable` 与 `--data-dir`（cli_test）|
|[Q175](decisions.md#q175)|REQ-175|[02b](../tasks/phase-02.md#t02b)|AT-175|待验收|dc2c4b9；Daemon `Router.Handle(method, humanOnly, fn)`|
|[Q176](decisions.md#q176)|REQ-176|[13a](../tasks/phase-13.md#t13a)|AT-176|待验收|`internal/userservice` 生成 systemd unit/launchd plist/Windows 任务 XML，支持 install/remove/start/stop/restart/status/logs（假 Runner 测试覆盖三 OS）；真实注册 NOT VERIFIED|
|[Q177](decisions.md#q177)|REQ-177|[05c](../tasks/phase-05.md#t05c)|AT-177|待验收|966d9c9；`App.Recover` 结算历史任务，会话记录中断后可重连|
|[Q178](decisions.md#q178)|REQ-178|[02a](../tasks/phase-02.md#t02a)|AT-178|待验收|dc2c4b9；`internal/cli/init.go` 向导与 `--non-interactive`|
|[Q179](decisions.md#q179)|REQ-179|[02a](../tasks/phase-02.md#t02a)|AT-179|待验收|dc2c4b9；`internal/ipc.AcquireSingleInstance`（ipc_test 单实例用例）、daemon.Start|
|[Q180](decisions.md#q180)|REQ-180|[02a](../tasks/phase-02.md#t02a)|AT-180|待验收|dc2c4b9；`internal/daemon` start/stop/status、`EnsureRunning`|
|[Q181](decisions.md#q181)|REQ-181|[12b](../tasks/phase-12.md#t12b)|AT-181|待验收|fc28be0；`internal/share` 共享目录/zip/授权 git 配置包，凭据占位与本地状态剥离、导入预览/校验/合并（5 测试）；CLI `share export/preview/diff/import`，`TestShareExportPreviewAndApply`|
|[Q182](decisions.md#q182)|REQ-182|[02a](../tasks/phase-02.md#t02a)|AT-182|待验收|dc2c4b9；`internal/config` loader/manager/schema、`config export/import/schema`（schema_test 用 jsonschema-go 校验）|
|[Q183](decisions.md#q183)|REQ-183|[02d](../tasks/phase-02.md#t02d)|AT-183|待验收|ca73731；`internal/storage` SQLite（WAL、0600、迁移）|
|[Q184](decisions.md#q184)|REQ-184|[13b](../tasks/phase-13.md#t13b)|AT-184|待验收|`internal/backup` 五类备份、恢复前快照、哈希校验与失败不改动数据（`internal/backup/backup_test.go`，CLI `TestBackupMigrateCLI`）|
|[Q185](decisions.md#q185)|REQ-185|[13b](../tasks/phase-13.md#t13b)|AT-185|待验收|`internal/migrate` 只读预览、重大变更 --yes、失败自动恢复、旧版拒写（`internal/migrate/migrate_test.go`、`internal/storage.TestOpenRefusesNewerSchema`）|
|[Q186](decisions.md#q186)|REQ-186|[00a](../tasks/phase-00.md#t00a)|AT-186|文档待复核|—|
|[Q187](decisions.md#q187)|REQ-187|[01b](../tasks/phase-01.md#t01b)|AT-187|待验收|688c49e；docs/reports/phase-01/README.md 依赖评审|
|[Q188](decisions.md#q188)|REQ-188|[02b](../tasks/phase-02.md#t02b)|AT-188|待验收|dc2c4b9；`daemon.Stop` 优雅停机（CloseGrace）；会话恢复随 Phase 04|
|[Q189](decisions.md#q189)|REQ-189|[02a](../tasks/phase-02.md#t02a)|AT-189|待验收|ca73731；迁移 SQL 内嵌（storage）；模板/Skills/帮助随 Phase 12/13 内嵌|
|[Q190](decisions.md#q190)|REQ-190|[12a](../tasks/phase-12.md#t12a)|AT-190|待验收|fc28be0；`internal/i18n` 简中/英文翻译与回退（`TestNormalizeAndDetect`/`TestTranslationsAndFallback`），通信字段/命令/错误码固定英文；CLI `--lang`|
|[Q191](decisions.md#q191)|REQ-191|[04b](../tasks/phase-04.md#t04b)|AT-191|待验收|`internal/encoding`（UTF-8 默认，GBK/GB2312/GB18030/Big5/Latin-1 解码编码，14 测试）；9c78d9c|
|[Q192](decisions.md#q192)|REQ-192|[13a](../tasks/phase-13.md#t13a)|AT-192|待验收|默认无外联；更新仅在显式 `mssh update --url/--from` 时发生，遥测/同步无自动启动路径；`mssh mcp serve` HTTP 默认关闭（已有测试）；隔离环境离线测试无网络访问|
|[Q193](decisions.md#q193)|REQ-193|[13b](../tasks/phase-13.md#t13b)|AT-193|待验收|`internal/upgrade` 离线与显式 URL 升级、哈希/签名验证、预/后健康检查、备份与自动恢复、回滚（`internal/upgrade/upgrade_test.go`、`internal/cli/release_cli_test.go`）；在线 URL 仅本机 httptest/HTTP 路径未直接覆盖，下载函数未做真实网络验证|
|[Q194](decisions.md#q194)|REQ-194|[13b](../tasks/phase-13.md#t13b)|AT-194|待验收|`internal/release` + `cmd/mssh-release` 语义版本/六包/manifest/SHA256SUMS/Ed25519 签名/SBOM/CHANGELOG/示例/`docs/release/upgrade.md`；正式私钥未置备|
|[Q195](decisions.md#q195)|REQ-195|[00b](../tasks/phase-00.md#t00b)|AT-195|文档待复核|—|
|[Q196](decisions.md#q196)|REQ-196|[00b](../tasks/phase-00.md#t00b)|AT-196|文档待复核|—|
|[Q197](decisions.md#q197)|REQ-197|[00b](../tasks/phase-00.md#t00b)|AT-197|文档待复核|—|
|[Q198](decisions.md#q198)|REQ-198|[02a](../tasks/phase-02.md#t02a)|AT-198|待验收|`scripts/check.sh` 与 `scripts/check.ps1` 统一质量入口、`Makefile` `check-local/check-windows/release/vendor`、`scripts/release.sh`；本机 gofmt/go vet/go test 通过；2026-12-29 golangci-lint（含 staticcheck linter）0 issues，见 Phase 14 报告|
|[Q199](decisions.md#q199)|REQ-199|[14a](../tasks/phase-14.md#t14a)|AT-199|待验收（部分）| d4eb21f; `make acceptance` 9 套件 PASS（1450 用例：1437 通过、0 失败、13 跳过）；单元/集成/E2E/契约/性能/安全有证据，稳定性仅短时、未跑 72h；详见 `docs/reports/phase-14/README.md` 与 `docs/reports/phase-14/acceptance/`|
|[Q200](decisions.md#q200)|REQ-200|[01a](../tasks/phase-01.md#t01a)|AT-200|待验收|813479c 等；internal/**/_test.go 先失败后实现；Makefile test/test-race|
|[Q201](decisions.md#q201)|REQ-201|[14a](../tasks/phase-14.md#t14a)|AT-201|未达成（NOT MET）|61ed05c 行估算 28435/38420=74.0%，语句 72.6%，未达标。以下为历史[证据](../reports/phase-14/scale.md)。 2c9ec3f、d8427c7、e6ecf82、b8e5982、d4eb21f; 6084ea1; `docs/reports/phase-14/coverage.txt`：Go 语句覆盖率 25894/35785=72.4%，低于总体 85%；policy 100.0%、config 91.0%、TUI 89.5% 已达标，其余分模块缺口见 Phase 14 报告第 5 节；files 62.8%（LocalFS 覆盖与 ctx 修复提交 f12f69b/aa1cc48）、app 60.6%（诊断捕获/Watch 门面测试提交 6e59619，`diagnostics.go` 3.4%→63.7%；紧急停止/暂停恢复门面测试提交 2b3b28a，`emergency.go` 0%→93.8%；审批/客户端存储适配器测试提交 07d4f40，`adapters.go` 92.8%；授权辅助/审批分类测试提交 2be8bea，`authorize.go` 79.8%）、errcode 100.0%（提交 f229c37）、container 78.7%（Q103 补强后）；5139b7f Codex 接续 CLI 隔离 PTY 回归（`TestAttachPTYClosedLoop`、`TestAttachPTYTerminalError`，三轮通过，待验收）|
|[Q202](decisions.md#q202)|REQ-202|[01a](../tasks/phase-01.md#t01a)|AT-202|待验收|1bdf04a 登记进程后确认启动[证据](../reports/phase-14/scale.md)。77bd513；internal/sshtest（NewEnv/Start/Cleanup）；scripts/poc-evidence.sh|
|[Q203](decisions.md#q203)|REQ-203|[07c](../tasks/phase-07.md#t07c)|AT-203|待验收|`internal/simulator` 内置场景、Materialize、Request 请求/日志/异常/配置/交互安装可重放（TestBuiltinAndMaterialize、TestInstallReplayValidatesAndHidesSecrets）|
|[Q204](decisions.md#q204)|REQ-204|[10c](../tasks/phase-10.md#t10c)|AT-204|待验收（部分）— 模块化容器与轻量 K8s 集成环境：`internal/cluster` 支持 docker/kind/k3d/minikube 等探测与 `internal/simulator` 模拟日志/集群产物；真实本地 K8s 集群 NOT VERIFIED|
|[Q205](decisions.md#q205)|REQ-205|[14a](../tasks/phase-14.md#t14a)|AT-205|待验收（部分）| d4eb21f; 本机 MCP 配置生成（7 客户端）与 CLI/协议隔离测试通过；六客户端原生互操作、远端 Linux 与多 Shell 矩阵 NOT VERIFIED（`docs/reports/phase-14/README.md` 第 7/9 节）|
|[Q206](decisions.md#q206)|REQ-206|[14a](../tasks/phase-14.md#t14a)|AT-206|待验收（隔离夹具）|1bdf04a 信号转发复测[证据](../reports/phase-14/scale.md)。 d4eb21f; `make test-ssh` 137 通过；SSH-01～15 在隔离 sshx/sshtest 套件覆盖，真实远端主机矩阵 NOT VERIFIED；e0c0297 隔离 SSH 退出后信号与重复 Wait 回归（-race 十轮通过，待验收）|
|[Q207](decisions.md#q207)|REQ-207|[14a](../tasks/phase-14.md#t14a)|AT-207|待验收（隔离夹具）| d4eb21f; `make test-session` 455 通过：观察、接管排队/强制、交还、多端竞争与上下文恢复用例；真实远端时序 NOT VERIFIED；5139b7f Codex 接续 CLI 隔离 PTY 回归（`TestAttachPTYClosedLoop`、`TestAttachPTYTerminalError`，三轮通过，待验收）|
|[Q208](decisions.md#q208)|REQ-208|[14a](../tasks/phase-14.md#t14a)|AT-208|待验收（隔离夹具）| d4eb21f; `make test-log` 184 通过：Capture 前后台、证据关联、诊断包与脱敏用例；真实远端日志/诊断 E2E NOT VERIFIED|
|[Q209](decisions.md#q209)|REQ-209|[14a](../tasks/phase-14.md#t14a)|AT-209|待验收（部分）| d4eb21f; `make test-k8s` 101 通过：Apply/Diff/ConfigMap 冲突/Helm/Kustomize 失败与回滚由假 CLI 验证；真实 Linux/Compose/Kubernetes/Helm 多节点部署失败与回滚 NOT VERIFIED|
|[Q210](decisions.md#q210)|REQ-210|[14b](../tasks/phase-14.md#t14b)|AT-210|待验收（部分）| d4eb21f; 隔离故障注入覆盖在 sshx/session/task/workflow/transfer/cluster 等单元与验收用例；真实网络/进程/存储故障注入环境 NOT VERIFIED|
|[Q211](decisions.md#q211)|REQ-211|[14b](../tasks/phase-14.md#t14b)|AT-211|待验收（隔离夹具）|5e08859 截短不误报[证据](../reports/phase-14/scale.md)。 d4eb21f; 任务状态机、重连/回退与 `unknown` 不重放用例通过（`internal/task`、`session`、`workflow`、`upgrade` 等测试）；真实远端不可确认变更场景未验证|
|[Q212](decisions.md#q212)|REQ-212|[14b](../tasks/phase-14.md#t14b)|AT-212|未验证（NOT VERIFIED）| d4eb21f; 未连续运行 72h RC 稳定性与资源趋势；见 `docs/reports/phase-14/README.md` 第 6 节|
|[Q213](decisions.md#q213)|REQ-213|[14b](../tasks/phase-14.md#t14b)|AT-213|未验证（部分基准）|61ed05c CLI 新进程 P95 9.903 ms，冷启动及资源未验。历史[证据](../reports/phase-14/scale.md)。 d4eb21f; 仅 3 项微基准（redact/logsource/task ring）；未完成 RSS/CPU、启动与本地延迟 P95 校准，未修订门槛；见 Phase 14 报告第 6 节|
|[Q214](decisions.md#q214)|REQ-214|[14b](../tasks/phase-14.md#t14b)|AT-214|未验证（部分基准）| d4eb21f; 并发基准（50 连接/100 Shell/30 命令/10 MCP/20 监听/5 传输）未执行；仅 3 项微基准；见 Phase 14 报告第 6 节|
|[Q215](decisions.md#q215)|REQ-215|[14b](../tasks/phase-14.md#t14b)|AT-215|待验收（部分）|5e08859、a3d220e 20 GB 文件两次中断恢复、万文件及百万轮转已自测。单源 20 GB 日志和吞吐未验[证据](../reports/phase-14/scale.md)。|
|[Q216](decisions.md#q216)|REQ-216|[14c](../tasks/phase-14.md#t14c)|AT-216|未验证（部分）| d4eb21f; 本机 7 客户端配置生成与 Skills 安装通过；六客户端原生完整核心场景 NOT VERIFIED；见 Phase 14 报告第 7 节|
|[Q217](decisions.md#q217)|REQ-217|[14c](../tasks/phase-14.md#t14c)|AT-217|未验证（NOT VERIFIED）| d4eb21f; ≥50 条自然语言用例/模型评测未执行；见 Phase 14 报告第 7 节|
|[Q218](decisions.md#q218)|REQ-218|[14c](../tasks/phase-14.md#t14c)|AT-218|未验证（NOT VERIFIED）| d4eb21f; 预设/输出模式/上下文消耗/调用次数对比未执行；见 Phase 14 报告第 7 节|
|[Q219](decisions.md#q219)|REQ-219|[14a](../tasks/phase-14.md#t14a)|AT-219|待验收（隔离夹具）| d4eb21f; `make test-security` 359 通过：权限矩阵、拒绝、脱敏/凭据泄露检查；无真实外联与真实主机验证|
|[Q220](decisions.md#q220)|REQ-220|[14a](../tasks/phase-14.md#t14a)|AT-220|待验收（隔离测试）| d4eb21f; `internal/backup`/`migrate`/`upgrade`/`cli` 用例覆盖新装、备份、迁移、恢复、回退与异常重启；真实 OS 服务注册 NOT VERIFIED|
|[Q221](decisions.md#q221)|REQ-221|[14d](../tasks/phase-14.md#t14d)|AT-221|待独立验收|5e08859 修复 P0 截短覆盖，待独立确认。历史[证据](../reports/phase-14/scale.md)。 d4eb21f; 开发自测未发现 P0/P1 失败；P2/P3 评估由独立验收 Agent 复核并记录（含 Q201 覆盖率（daemonclient mock IPC 映射测试提交 fa0e023，包覆盖率 72.4%；workflow 条件表达式测试提交 9a4b547，包覆盖率 82.4%；share 合并/备份测试提交 8d6d76f，包覆盖率 84.5%；repl 交互/编辑测试提交 37d6d5e，包覆盖率 91.5%；upgrade 提取/回滚测试提交 358d872，包覆盖率 88.4%；termkeys/mssh-release 命令测试提交 f680c23，包覆盖率 100%/81.9%；cli 环境/补全测试提交 443d443，cli 包覆盖率 47.2%；init/MCP 测试与参数修复提交 b3480d4，覆盖率 48.8%；app 访问器/钩子测试提交 9e47107，app 包覆盖率 51.4%）缺口）|
|[Q222](decisions.md#q222)|REQ-222|[14d](../tasks/phase-14.md#t14d)|AT-222|待独立验收| d4eb21f; 各阶段功能有测试、审查、权限/文档/追踪证据；Q201 未达标与已知功能缺口需独立验收评估，不能由开发者自行签收|
|[Q223](decisions.md#q223)|REQ-223|[14d](../tasks/phase-14.md#t14d)|AT-223|待验收| d4eb21f; `cmd/mssh-acceptance` 输出 Markdown/JSON/JUnit XML（`docs/reports/phase-14/acceptance/`），区分 PASS/FAIL/SKIP 与环境限制 UNVERIFIED；支持分套件目标 `make test-<suite>`|
|[Q224](decisions.md#q224)|REQ-224|[14d](../tasks/phase-14.md#t14d)|AT-224|待独立验收| d4eb21f; 全需求/全平台/稳定性/质量/发布交付物逐项签收由独立验收 Agent 执行；未达成项：Q201 覆盖率、Q212-Q218、真实平台/集群/服务环境；见 Phase 14 报告第 9/10 节|
|[Q225](decisions.md#q225)|REQ-225|[00a](../tasks/phase-00.md#t00a)|AT-225|文档待复核|—|
|[Q226](decisions.md#q226)|REQ-226|[00a](../tasks/phase-00.md#t00a)|AT-226|文档待复核|—|
|[Q227](decisions.md#q227)|REQ-227|[02a](../tasks/phase-02.md#t02a)|AT-227|待验收|7a7d482；`internal/host.Resolve`（名称/别名/IP/CIDR/user@/临时 IP）|
|[Q228](decisions.md#q228)|REQ-228|[03a](../tasks/phase-03.md#t03a)|AT-228|待验收|7a7d482；`host.Resolve` 统一目标语法|
|[Q229](decisions.md#q229)|REQ-229|[02c](../tasks/phase-02.md#t02c)|AT-229|待验收|dc2c4b9；Daemon 建立会话身份（ClientID/Human）后进入策略|
|[Q230](decisions.md#q230)|REQ-230|[05a](../tasks/phase-05.md#t05a)|AT-230|待验收|1de79de；`internal/task` 统一任务引擎|
|[Q231](decisions.md#q231)|REQ-231|[02d](../tasks/phase-02.md#t02d)|AT-231|待验收|ca73731；`internal/event` 进程内事件 + audit 独立持久化|
|[Q232](decisions.md#q232)|REQ-232|[04b](../tasks/phase-04.md#t04b)|AT-232|待验收|`internal/session` 层级切换后复核能力与身份（paused 状态）；9c78d9c|
|[Q233](decisions.md#q233)|REQ-233|[02c](../tasks/phase-02.md#t02c)|AT-233|待验收|dc2c4b9；策略层 PERMISSION_DENIED 与系统权限错误分离；远端权限错误透传随 Phase 05|
|[Q234](decisions.md#q234)|REQ-234|[04b](../tasks/phase-04.md#t04b)|AT-234|待验收|`internal/login`、`internal/session`（身份不明拒绝继续）；9c78d9c|
|[Q235](decisions.md#q235)|REQ-235|[04c](../tasks/phase-04.md#t04c)|AT-235|待验收|`internal/session` ReconnectReport（重连/上下文恢复/终端接回分别记录）；9c78d9c|
|[Q236](decisions.md#q236)|REQ-236|[11b](../tasks/phase-11.md#t11b)|AT-236|待验收|`internal/workflow` 步骤编排调用 `internal/app` 任务/领域执行；`internal/app.TestWorkflowFacade`；Skills 仍由 `internal/skills` 提供判断与操作指引|
|[Q237](decisions.md#q237)|REQ-237|[06c](../tasks/phase-06.md#t06c)|AT-237|待验收|72aff97；HTTP 路由仅 /mcp、仅授权 MCP 工具，未知路由 404，MCP 客户端为非人工身份，无 daemon 管理/凭据/人工审批入口（TestHTTPTransportIsOptInAndTokenProtected）|
|[Q238](decisions.md#q238)|REQ-238|[01b](../tasks/phase-01.md#t01b)|AT-238|待验收|688c49e；docs/reports/phase-01/poc-evidence.tsv（106 项 PASS）|
|[Q239](decisions.md#q239)|REQ-239|[01a](../tasks/phase-01.md#t01a)|AT-239|待验收|813479c；internal/termx/poc_test.go TestPOC03_MultiLevelLogin、TestPOC04_*|
|[Q240](decisions.md#q240)|REQ-240|[00b](../tasks/phase-00.md#t00b)|AT-240|文档待复核|—|
|[Q241](decisions.md#q241)|REQ-241|[13b](../tasks/phase-13.md#t13b)|AT-241|待验收|内部版可隔离自用；正式发行未执行（未置备正式签名私钥、未推送/公开发布，需项目负责人授权）|
|[Q242](decisions.md#q242)|REQ-242|[00b](../tasks/phase-00.md#t00b)|AT-242|文档待复核|—|
|[Q243](decisions.md#q243)|REQ-243|[00b](../tasks/phase-00.md#t00b)|AT-243|文档待复核|—|
|[Q244](decisions.md#q244)|REQ-244|[00b](../tasks/phase-00.md#t00b)|AT-244|文档待复核|—|
|[Q245](decisions.md#q245)|REQ-245|[00b](../tasks/phase-00.md#t00b)|AT-245|文档待复核|—|
|[Q246](decisions.md#q246)|REQ-246|[00a](../tasks/phase-00.md#t00a)|AT-246|文档待复核|—|
|[Q247](decisions.md#q247)|REQ-247|[00b](../tasks/phase-00.md#t00b)|AT-247|文档待复核|—|
|[Q248](decisions.md#q248)|REQ-248|[00b](../tasks/phase-00.md#t00b)|AT-248|文档待复核|—|
|[Q249](decisions.md#q249)|REQ-249|[00b](../tasks/phase-00.md#t00b)|AT-249|文档待复核|—|
