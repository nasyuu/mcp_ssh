# MSSH V1.0 剩余开发与验收计划

2026-12-29，负责人 Codex。起点为已推送的 2e0a6f7，工作分支 feat/phase-01-poc，交付到 nasyuu/mcp_ssh 的 main。按[进度表](../tasks/progress.md)和[追踪矩阵](../requirements/traceability.md)补缺。下表是代码核查后的剩余工作，不代表其他需求已独立签收。

## 交付方式

每一行单独实现、验证、提交、非强制推送并比对本地与远端提交号。遇到同一行需多项独立变更时继续拆分。先写失败测试，依次检查成功、拒绝、失败恢复、权限与脱敏，更新使用指南、矩阵及交接。每项执行相关包的测试、竞态和静态检查，阶段联验运行全量测试、竞态、vet、staticcheck 和 golangci-lint。仅使用隔离夹具。开发完成标待验收，14d 仍由独立验收者签收。

表中序号用于标记依赖。无额外依赖的任务按表序推进，要求真实运行时或客户端的复测单列。每项的 Q 编号对应同号 AT。

## 功能拆分

|序号|工作包及需求|交付内容|依赖和可观察验收条件|
|---|---|---|---|
|01 待验收|06a Q149、151、152|统一 CLI、服务端和发现结果的默认预设|省略参数得到 debug 的 12 项，显式 full、minimal 保持有效，未知预设报错|
|02 待验收|06a Q151、153|CLI 自定义工具选择|依赖 01。custom 可以显式选择工具，空集、未知项及错误组合拒绝，工具选择不改变授权|
|03 待验收|06b Q150、152|mssh_host 主机和分组只读查询|复用已授权主机列表，按名称和组过滤，空结果、分页及后端错误可复验|
|04 待验收|06b Q150、134|mssh_credential_list 元数据查询|按目标、用途和客户端权限筛选，未授权引用不可见，结果、错误和日志不含秘密|
|05 待验收|03b、12a Q134、136、137、143|可信本地终端新增凭据|绑定真实主机、用户和阶段，隐藏输入，锁定或非人工拒绝，验证重新打开后可用|
|06 待验收|03b、12a Q134、143、144|凭据轮换|依赖 05。旧引用不扩权，写入失败保留旧值，审计只记录元数据|
|07 待验收|03b、12a Q134、143|凭据删除|依赖 05。显示引用影响，拒绝误删使用中条目，删除后无法再次解析|
|08.1 待验收|08b Q90、96|禁止会话目标误用本地文件系统|预览、历史、移动和异步传输拒绝无效目标，不创建作业|
|08.2 待验收|08b Q90、96|首层 SSH 会话只读文件访问|复用原连接，检查实时身份、授权路径、有效租约、撤销、错主机和切层拒绝|
|08.2b 待验收|08b Q90、96|首层会话文件编辑|依赖 08.2。校验目录属主、写前和替换前租约，拒绝时保留原值并清理临时文件|
|08.2c 待验收|08b Q90、96|首层会话同步复制|依赖 08.2b。分别校验两端权限，替换前重验两端身份，验证上传下载和拒绝|
|08.2d 待验收|08b Q90、96|首层会话异步下载到本地|依赖 08.2c。暂停、恢复、损坏前缀与旧租约拒绝|
|08.2e 待验收|08b Q90、96|首层会话异步上传|依赖 08.2d。续传前核对部分文件，替换前检查摘要和租约|
|08.2f 待验收|08b Q90、96|双会话异步中继|依赖 08.2e。验证恢复、目标租约变化、暂停时切层及来源会话关闭|
|08.2g1 待验收|08b Q33、34、88|作业归属隔离|仅原注册客户端能列出和控制其异步复制、批量、归档、解包作业|
|08.2g 待验收|08b Q90、96|会话作业清理|依赖 08.2f。取消后仅回收原作业的部分文件，失权时禁止删除|
|08.2h 待验收|08b Q90、96|跨主机联验与并发验证|验证两台隔离主机，传输进行时切层、重连、关闭和权限变化|
|08.3a 待验收|08b Q90、96|隔离终端文件响应|仅调用方接收文件探测响应，Recent、订阅、提示观察不接收，普通运行仍可观察|
|08.3b 待验收|08b Q90、96|切层后有界预览|依赖 08.3a。显式指定已验证身份，审批、目录边界和回放隔离，并验证内容和错误|
|08.3c 待验收|08b Q90、96|CLI 会话文件参数|依赖 08.3b。传递真实会话和审批 ID，拒绝空会话与歧义参数|
|08.3d 待验收|08b Q90、96|MCP 会话文件参数|依赖 08.3b。检查工具发现参数、读取审批及复制双端会话，拒绝不兼容操作|
|08.3e 待验收|08b Q90、96|切层后有界编辑|依赖 08.3b。审批范围绑定内容、用户和原始摘要，防止文件内容写入命令历史，替换前复核属主与租约|
|08.3f 待验收|08b Q90、96|切层后流式传输|依赖 08.3e。二进制分块、断开清理、两端校验、暂停恢复与通道不可用时拒绝|
|08.3|08b Q90、96|切换用户后的会话文件访问|依赖 08.2。仅用当前已验证身份，复核二进制读写、路径、回显脱敏和取消|
|08|08b Q90、96|按 current_session 身份读写和传输|重验会话身份、租约、路径和两端权限。切用户、过期或错目标时拒绝，禁止退回 SSH 登录用户|
|09 待验收|08b Q85、91|逐跳传输能力选择|逐跳探测可用与获准通道，保留 SFTP 优先和 Exec 流兜底，任意一跳无可用通道时停止|
|10 待验收|08b Q85、87|SCP 传输|依赖 09。双向复制、文件名引用、取消清理与校验，失败不覆盖原目标|
|11 待验收|08b Q85、87、94|rsync 增量传输|依赖 09。复验差异、包含排除、无变化、工具缺失、失败退出和路径限制|
|12 待验收|08b Q89、91、96|另授权远端直传|依赖 09。默认仍中继，直传两端独立授权，不向远端复制凭据。拒绝与断线不重放。已实现：protocol=direct、file.direct_transfer 基线 Ask、两端独立判定、agent 转发凭据不落地、暂存校验与原子发布、拒绝/断线不重放；仅两个远端主机间单文件同步，不支持本地/目录/异步/续传/重试/目的端跳板|
|13 待验收|08b、05a Q88|通用任务查询传输作业|现有异步 Job 已支持暂停恢复。核对 BackendTransfer 的调用契约，统一进度、取消、失败和未知状态，防止重复执行|
|14 待验收|08c Q97、131|可取消的变更计划|保存冻结范围及版本，取消后禁止执行，执行与取消并发只允许一个终态，重验审批与权限|
|15 待验收|06b Q97、150|mssh_plan|依赖 14。创建、查询、执行、取消均复用同一计划，越权、过期、重复请求可追溯|
|16 待验收|06b Q144、145、150|mssh_audit|仅授权范围内按时间、目标和任务分页查询，敏感哨兵不可见，禁止借此导出原始审计库|
|17 待验收|06b、03a Q7–9、150|主机导入与增删改|依赖 03。先展示配置差异，复用可信人工审批和版本复核，冲突不写入|
|18 待验收|09a Q100、140|本地容器原生 API 只读适配|独立授权后探测并查询，模拟本地套接字验证不可用和拒绝，禁止自动扩大权限|
|19 待验收|09a Q100、140|本地原生 API 变更操作|依赖 18。逐动作审批、审计及退出状态与 CLI 路径对照，拒绝敏感挂载|
|20 待验收|09a Q102、103|远端容器命令标准输入|隔离 SSH 与假运行时验证二进制输入、EOF、取消和退出回执，保留既有持久 Shell|
|21 待验收|07a、07b Q58、75|压缩日志有界读取|限制解压后内存与单行大小，验证损坏归档、轮转和检查点，不重复已发送事件|
|22 待验收|07a Q63、75|一次性大日志查询|按行或事件分段过滤，保留上下文和尾部限制，超限明确返回截断状态，不能静默丢尾|
|23 待验收|06b、14c Q148–152、218|逐工具对齐首版目录|依赖 03、04、15、16、17。对照 12 核心和 16 扩展逐项记录独立名称与聚合动作。文件、归档、同步、Compose、Helm 已有聚合入口，缺少的契约逐项补测，不靠重复注册凑数|
|24 待验收|03b、12a Q134、143|系统钥匙串写入验证|依赖 05–07。使用系统交互验证操作者，取消或无法验证时拒绝写入，按平台隔离复验，不把非空输入当成验证成功|

## 独立验证队列

|工作包|下一步|证据与门槛|
|---|---|---|
|14a Q201、219、221|补 CLI、文件、会话和审批拒绝用例，独立复核续传覆盖和 Watch 授权两个 P0|开发侧最终：main b9a963e 全仓语句 89.7%（36965/41229）、估算行 90.4%（40130/44407），模块目标达标，app 85.2%；见 `docs/reports/phase-14/remediation-2026-12-29.md`。历史 74.2% 失败记录保留待独立复验。|
|14b Q214|按 1,000 主机、50 连接、100 Shell、30 命令、10 MCP 客户端、5 路传输、500 目标分批分别测试，再混合施压|20 路本地 Watch 已测。记录排队、限流、延迟、失败和清理，不能用本地短测替代真实环境|
|14b Q212、213、215|固定候选构建测启动、RSS、CPU 和本地延迟，再连续运行 72 小时|保留时间序列、中断及恢复记录。已有 20 GB 文件与日志、万文件、百万条和短时输入[证据](../reports/phase-14/watch.md)|
|14a、14c Q204–209、216–218、220|平台原生、容器及集群、客户端和模型评测|六架构、六客户端、至少 50 条自然语言场景，按[测试计划](../testing/test-plan.md)记录版本、失败分类及消耗|
|14d Q221–224|逐条复跑并核对发布证据|P0/P1 清零，未验证不记通过。推送源码不等于对外发行|

## 开发复测

- 01（起点 baadf48）。TestMCPServeDefaultPreset 原为 full，TestDiscoverEffectivePreset 原返回空预设。两者及 TestPresetsPublishOnlyTheirTools 通过，显式 full 和 minimal 保持有效。CLI、mcpserver 包 race、vet、staticcheck、golangci-lint 通过。

- 02（起点 1eb830a）。TestCustomToolSelection 原报未知参数；现在 Codex 配置保留顺序，空集、未知工具、重复或非 custom 使用均拒绝。TestPresetsPublishOnlyTheirTools 验证工具注册。CLI、mcpserver、mcpconfig 的 race、vet、staticcheck、golangci-lint 通过。

- 03（起点 79344f3）。TestInventoryAccess 原因 MCP 与 CLI 都得到 1 台主机而失败，修复后拒绝组为 0、人工为 1。TestHostInventory 验证注册、筛选、分页、空结果、错误透传与非法参数。TestGroupsForIncludesAncestors 覆盖继承。host、app、daemon/api、mcpserver 通过 race、vet、staticcheck、golangci-lint。

- 04（起点 df9c027）。TestCredentialInventory 修复前各组均返回 2 项，修复后普通 MCP 仅 1 项、主机拒绝和引用拒绝均为 0，锁定返回错误。TestCredentialMetadataTool 验证筛选及拒绝秘密字段。原 daemonclient 断言要求返回需 su 审批的第二项，现严格核对仅返回 ssh 引用，人工两项原测试仍保留。daemon/api、mcpserver、daemonclient 通过 race、vet、staticcheck、golangci-lint。

- 05（起点 4b15251）。TestCredentialAddRejectsPipe 与 TestAddCredentialBoundAndPrivate 先失败后通过，覆盖错误主口令、重名、锁定、MCP 拒绝、持久化与审计脱敏。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 06（起点 fb69610）。TestRotateCredentialExactBinding、TestRotateRollbackOnWriteFailure 先失败后通过，覆盖非人工、缺失、换阶段和写入失败。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 07（起点 a7e887e）。TestDeleteCredentialProtectsReferences 先失败后通过，TestCredentialUsesTemplates 覆盖分支和占位符。全仓 go test、go test -race、go vet、staticcheck、golangci-lint 通过。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.1（起点 b0171e4）。TestFileSessionCannotFallBack 先复现本地读取及错误入队，修复后预览、历史、移动、异步复制均拒绝无效目标。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.2（起点 a247687）。TestSessionFileReadRequiresLiveLoginLease 从能力缺失到通过，验证读取、错主机、无租约、其他调用者、读取中撤销和 su 后拒绝。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.2b（起点 92ee7c9）。TestSessionEditRequiresLoginLease 从未开放到通过，覆盖无租约、成功编辑、不支持 fsync 的回读、替换前撤销和清理。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.2c（起点 a2b8b06）。TestSessionTransferBothDirections 从拒绝到通过，验证二进制往返、摘要、无租约和撤销。TestSourceLeaseLostBeforePublication 验证失败保留原文件及清理临时文件。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.2d（起点 e4348fb）。TestSessionAsyncDownloadLeaseEpoch 先失败后通过，覆盖暂停、损坏前缀、恢复、撤销后重新获取控制权的拒绝。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.2e（起点 bfa55ca）。TestSessionAsyncUploadLeaseEpoch 从能力缺失到通过，上传下载均覆盖有效前缀、损坏前缀和旧租约拒绝。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.2f（起点 de560c3）。TestSessionAsyncRelay 先失败后通过，覆盖恢复、目标租约变化、目标切层、来源关闭。使用同一隔离主机的两条会话，跨主机另验。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.2g1（起点 68b9834）。TestTransferAndSyncRoutes 先复现跨客户端元数据可见，修复后其他客户端列表为空，查询、暂停、恢复、取消均返回 NOT_FOUND。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.2g（起点 8494a0d）。TestSessionAsyncUploadLeaseEpoch/cancel 先复现残留。上传和下载的运行中取消、暂停后取消、撤权后拒绝清理及同目录其他文件保留已复测。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.2h（起点 fe0c517）。TestCrossHostSessionRelay 使用两个独立回环 SSH 服务、不同用户和文件目录。先复现重连和切层后错误替换，修复后正常复制、重连、切层后切回、关闭和撤权五项通过。全仓普通测试和竞态检测各 67 包通过，全仓 vet、staticcheck、golangci-lint 通过。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.3a（起点 14ca1ae）。TestFileProbeOutputIsNotReplayed 先缺少接口，补齐后验证只有直接调用方收到哨兵，普通输出仍可见。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.3b（起点 5052438）。TestSwitchedSessionPreview 先失败后通过。隔离 su 覆盖拒绝审批、文本、二进制、错误用户、链接、超限、回放及失权。sudo 真环境未验证。全仓普通与竞态测试各 67 包通过，移除多余类型转换后复测预览和全仓静态检查。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.3c（起点 5faf76f）。TestSessionFileCommands 先复现参数缺失，后验证会话、审批与双端传递，拒绝空值及本地会话。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.3d（起点 5a6f702）。TestMCPSessionTargets 先复现参数缺失，补齐后验证预览、审批、双端异步复制、空值和不兼容操作。全仓普通测试和竞态检测各 67 包通过，全仓 vet、staticcheck 和 golangci-lint 通过。 相关包 race、vet、staticcheck、golangci-lint 通过。

- 08.3e（c65b433，并入 main 8a9e28f）。切层后有界编辑：先编写失败测试，再实现 `internal/session/layer_edit.go` 与 `internal/app/files_layer_edit.go`；覆盖绑定已验证身份/租约、审批范围绑定内容摘要、替换前属主复核、取消清理与回显脱敏。`go test ./internal/app ./internal/session ./internal/cli ./internal/mcpserver ./internal/daemon/api` 通过。报告 `docs/reports/phase-08/session-files.md`。

- 09（a602c92，并入 main 2b44952）。逐跳探测传输能力与授权，SFTP 优先、Exec 流兜底，任一跳无可用通道拒绝；`internal/app/transfer_route_test.go` 等通过。

- 10（1bb0af0，并入 main 043f211）。双向 SCP 通道与校验后暂存，失败不覆盖原目标；`internal/app/transfer_scp_test.go`、`internal/scp` 测试通过。

- 14（79144a6，并入 main 6dfeb0b）。冻结范围与版本的可取消变更计划：`internal/changeplan` 与 `internal/app/plan_test.go` 覆盖取消后禁止执行、执行与取消并发单一终态、冲突与审批权限复验；changeplan、app 测试通过。

- 15（e72d619，并入 main 6dfeb0b）。`mssh_plan` 经 IPC/MCP/CLI 暴露，create/get/list/apply/cancel 复用同一计划；`internal/mcpserver/plan_test.go`、`internal/daemon/api/plan_test.go`、`internal/cli/cmd_plan_test.go` 通过。

- 16（305e9ab，并入 main 6dfeb0b）。`mssh_audit` 授权范围内按时间/主机/任务/会话/审批/计划分页查询脱敏记录，禁止导出原始审计库；`internal/audit/query_test.go`、`internal/app/audit_test.go` 及 CLI/API/MCP 测试通过。`mssh_audit` 的 `action` 字段是自由文本审计动作过滤码，不是派发参数。

- 18（dfb84a6，并入 main c726249）。本地容器原生 API 只读适配无默认基线授权，需显式规则；容器、策略、配置、MCP、CLI、API、app 测试通过。报告 `docs/reports/phase-09/container-native-api.md`。真实本地套接字与特权环境 NOT VERIFIED。

- 21（f4b6722）与 22（d333189，并入 main c245c6c）。压缩日志限 4 MiB 窗口与单行 1 MiB，损坏/截断可识别，轮转/检查点不重复；大日志按行/事件分页、上下文、尾部限制、显式截断与递归脱敏，取消/超时可用。`internal/logsource`、`internal/logwatch`、`internal/app`、`internal/cli`、`internal/mcpserver` 通过。报告 `docs/reports/phase-07/log-streaming.md`。默认 `LogQuery` 由无界改为最多 1000 个匹配并显式截断，待验收确认；压缩查询每页从头重扫，性能优化留后续。

- 23（a3e2cc3，并入 main 947c94e）。对照首版 12 核心+16 扩展目录补齐严格 Schema、预设精确集合、未知 action 拒绝与预设范围 discover；报告 `docs/reports/phase-06/mcp-tool-inventory.md`。主控集成 15/16 后复测 `internal/mcpserver` 通过；Q218 仅有 tools/list 字节测量，调用次数对比未验证；`mssh_host` 写操作待 17 集成后复测。

- 24（6a7a8b6，并入 main 947c94e）。系统钥匙串新增/轮换/删除要求操作系统级操作者验证，取消/失败/不可用均拒绝且不调用后端；文件库拒绝非空主口令冒充；CLI 仍为人工秘密入口。报告 `docs/reports/phase-03/credential-keychain.md`。真实 macOS 授权弹窗、Linux pkexec/Secret Service、Windows 凭据管理器 NOT VERIFIED（Windows 操作者验证未实现，fail-closed）。

- 主控集成复测备注：`internal/app` 整包并行负载下 `TestSessionAsyncRelay` 曾偶发失败（单独复跑 4 次通过）；`internal/login` 的 `TestRunSwitchesUserWithPasswordAndMFA` 亦有时序偶发（单独通过）。列入遗留 flaky 待独立验收复核。其余已合并提交的包测试通过；全量静态检查见交付前最终记录。

- 08.3f（2ef04ea，并入 main a30a983）。切层后流式传输：`internal/session/layer_fs.go`、`internal/app/files_layer_session.go` 提供二进制分块、断开清理、两端校验与暂停恢复，通道不可用时拒绝；`internal/app/files_session_layer_transfer_test.go` 验证，`internal/app`（99s）、session、cli、mcpserver、daemon/api 测试通过。

- 11（0c2ec66，并入 main ced228e）。rsync 增量同步通道：`internal/rsync`、`internal/app/transfer_rsync_test.go`，覆盖差异、包含排除、无变化、工具缺失、失败退出与路径限制；rsync/app/files/cli/daemon/api/mcpserver 测试通过。

- 12（06bb18f，文档 65eb539，并入 main 6d0309d）。另授权远端直传：新增策略动作 `file.direct_transfer`（debug/operations 基线 Ask，自动化拒绝）与 `protocol=direct`，仅两个远端主机间单文件同步复制；源/目的两端各自判定授权（源 Ask 审批后覆盖目的 Ask，目的拒绝仍失败），默认 Daemon 中继不变；目的端 private_key 仅从 vault 读入 Daemon 内存并经 agent 转发给源端 ssh/rsync，不在远端落地私钥；源摘要前后复核、目的端暂存校验与原子发布、源变更 FILE_CONFLICT、拒绝/断线/失败不重试不重放；拒绝续传/异步/本地/同主机/会话/容器/Pod/目的端带跳板。`internal/app/transfer_direct_test.go` 通过，app/sshtest/policy/connect/mcpserver/cli/daemon/api 测试与 race/vet/staticcheck/lint 通过。报告 `docs/reports/phase-08/transfer-protocols.md`。真实跨主机断线与 sshd AllowAgentForwarding 兼容性 NOT VERIFIED；仅远端单文件边界。

- 08.3 收尾（87434cd、4970451，并入 main a38c561）。补齐切层后编辑/流式传输的 CLI/MCP 会话测试与 08.3/08 收尾报告；测试夹具壳改用 ENV 加载 `set +m` 消除 macOS bash 3.2 作业控制噪声（LayerFileMeta 探测 flake 根因）。session-files Agent 继续排查残留 `unexpected switched layer read response` 偶发；app/session/sshtest/cli/mcpserver 通过。


- 17（a942421，并入 main 7d0e8b1）。主机导入/增删改：预览→可信人工审批→配置版本复核→应用；`internal/app/hostchange.go`、`internal/mcpserver/hostchange.go`（mssh_host import/add/update/delete，未新增 MCP 工具）、CLI/API/daemonclient/wire；`host.write` 无默认基线授权，`host.delete` 沿用基线；合并后修复 strict catalog 对嵌套 host 对象 description 的要求。policy/cli/daemon/api/mcpserver/daemonclient/wire/app 测试通过；报告 `docs/reports/phase-14/change-plan-mcp.md`。

- 19（465bf7c，并入 main 9545236）。本地容器原生 API 变更操作：逐动作审批、审计、无默认授权、拒绝敏感挂载；`internal/container/native.go`、app/cli/daemon API/MCP 测试通过；报告 `docs/reports/phase-09/container-native-api.md`。真实本地套接字与特权环境 NOT VERIFIED。

- 20（44f9650，并入 main cbcddb8）。远端容器 exec 标准输入：远端二进制输入、EOF、空输入、非零退出回执、脱敏、取消、超时与 6 路并发隔离；CLI `container exec` 新增 --text/--base64/--stdin；`internal/app/containers_remote_stdin_test.go`、`internal/cli/container_exec_stdin_test.go`、`internal/mcpserver/container_exec_input_test.go` 通过，报告 `docs/reports/phase-09/container-native-api.md`。

- 13（87220be，并入 main c3676ce）。通用任务查询传输作业：统一进度、取消、失败与未知状态，防重复执行并保留原注册客户端控制；`internal/daemon/api/tasks_transfer.go`、`internal/daemon/api/tasks_transfer*_test.go`、`internal/mcpserver/task_transfer_meta_test.go` 验证，transfer/app/daemon/api/mcpserver/daemonclient/cli 测试通过。

- 主控最终集成复测（2026-12-29，main b9a963e）：D1–D6 已修复并合并推送；全仓 `go test -count=1 -p 1 -coverprofile=... ./...` exit 0，语句 89.7%、估算行 90.4%，app 85.2%；gofmt/vet 0 输出、golangci-lint 0 issues；Q201 标待验收，14d 待独立验收 Agent 对最终候选复验。证据 `docs/reports/phase-14/remediation-2026-12-29.md`。
- 主控 48fbf74 后续修复（2026-12-30，提交 6cd2a42/39d0ec2）：D7 IPC watch 取消竞态、D2 全局 setpgid 去噪、D8 wrapper 丢失恢复探针与身份探针幂等重试；全仓 `go test -count=1 ./...` exit 0（73 包 ok），`make acceptance` 9/9 PASS（失败 0、跳过 19），全仓 gofmt/vet/staticcheck/golangci-lint 0 issues；证据 `docs/reports/phase-14/remediation-48fbf74-followup.md`。Q218/真实平台/集群/Keychain/72h 仍 NOT VERIFIED，14d 待独立验收复验签收。
- 主控 D9 修复（2026-12-30，提交 2e41494）：修复 `internal/cli/coverage_cli2_daemon_test.go` 测试轮询未加锁 bytes.Buffer 的数据竞争（`covCli2SyncBuffer` mutex 保护）；`go test -race -count=1 ./...` exit 0（73 包 ok，0 DATA RACE）；QA b6d133b 复验报告已合并（03fc36b），其余门禁全部通过，待 QA 复核 D9/全仓 -race 并签收。Q218/真实平台/集群/Keychain/72h 仍 NOT VERIFIED。

- 14d 独立验收（2026-12-30，3497bad）：PASS（签收 14d，隔离夹具范围）。报告 `docs/reports/phase-14/independent-acceptance-3497bad.md`、证据 `docs/reports/phase-14/evidence/3497bad/`；静态 6 项全过（golangci-lint 0 issues）、全仓 go test 73 包 ok、全仓 race×3 EXIT=0（0 DATA RACE）、make acceptance 9/9 PASS（5097 用例：5078 过/0 败/19 跳）；Q201 总语句 89.6%/行 40533/44879=90.3%，sshx 87.8%/87.9%；D1–D15 全部关闭；codex closeout 已纳入并通过安全定向回归。正式发布仍待 Q218 与真实 Keychain/Windows/Linux/容器/K8s/远端矩阵/72h 等环境项处理，不构成全环境发布结论。
