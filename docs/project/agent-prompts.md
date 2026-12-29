# MSSH 开发与验收 Agent 提示词

在已打开 `nasyuu/mcp_ssh` 的新会话中使用。原工作区为 `/Users/nasyuu/Code/mcp_ssh`，其他机器或 Worktree 以 `git rev-parse --show-toplevel` 为准。

|使用方式|复制哪些内容|
|---|---|
|一个 Agent 接手全部开发|[单 Agent 续开发](#solo)|
|一个主控调度多个 Agent|[Agent 0 主控](#lead)|
|手动新建多个开发会话|每个会话复制[开发公共前缀](#common)，再追加一个专项任务|
|指定独立验收者|只复制 [Agent 7 独立验收](#qa)，附上待验收的提交号|
|中断后换人|将上次的[交接记录](#report)附在对应提示词后|

**起点核对**　编写本页时，功能提交 `f4eb158` 已完成 08.3d 的开发自测，下一项为 08.3e。每次接手都要重查[当前状态](current-status.md)、[交接单](handover.md)、[剩余计划](../plans/remaining-v1.md)和 [Git 提交](https://github.com/nasyuu/mcp_ssh/commits/main/)。不要回退到示例提交，也不要重复领取待验收任务。下文的 08、09、14 等是剩余计划序号，Phase 14 指项目验收阶段。

**推送范围**　开发模板含向指定仓库推送的委派语句。发送前核对分支与授权。仅在用户实际委派的范围内执行，阅读本页本身不授予权限。串行模式由一个 Agent 推送 main。并行模式只有主控集成到 main，专项开发者只推送自己的功能分支。独立验收由用户指定。

<a id="solo"></a>
## 单 Agent 续开发

```text
请接手 MSSH V1.0 的剩余开发、测试、修复和发布准备。仓库为 https://github.com/nasyuu/mcp_ssh.git。

遵循 AGENTS.md、docs/project/autonomous-development.md 和 docs/project/agent-prompts.md 的开发公共前缀。你同时负责串行开发与集成，分支与提交规则按本段执行。
先读 docs/project/current-status.md、docs/project/handover.md、docs/plans/remaining-v1.md 和 docs/tasks/progress.md。核对 Git 状态、远端 main 和已有实现，从首个依赖满足且未被领取的任务开始。发现状态不符先记录依据并纠正。
逐项完成失败测试、最小实现、回归、文档和证据。每完成一个独立功能就提交。我授权你将本任务的代码逐项非强制推送至上述仓库 main，核对远端提交号。工作分支可以与 main 不同。遇到分叉先检查差异并重新联验。
持续推进全部剩余任务，遇到阻塞记录原因并转做其他可执行项。阶段结束运行公共前缀中的全仓检查。完成 Phase 14a 至 14c 的开发侧验证，准备 14d 证据，交给用户指定的独立验收者。不要自行签收或公开发行。
按本页交接模板汇报已实现功能、提交、验证结果、未完成事项与下一步。
```

<a id="lead"></a>
## Agent 0 主控

```text
你负责 MSSH V1.0 的多 Agent 开发、集成与交付。仓库为 https://github.com/nasyuu/mcp_ssh.git。
请先读 AGENTS.md、docs/project/autonomous-development.md、docs/project/current-status.md、docs/project/handover.md、docs/plans/remaining-v1.md 和 docs/project/agent-prompts.md，核对本地与远端进度。

我授权你调度专项开发子 Agent，按本页的公共前缀和对应角色逐一派工。可以创建独立 Git Worktree 和功能分支。专项开发者可将各自任务推到指定功能分支。只有你负责逐功能集成并非强制推送到上述仓库 main。每次推送后核对远端提交号。无子 Agent 能力时按单 Agent 方式串行执行。
1. 先列出任务、依赖、负责人、起点提交、分支、文件范围及验收条件。检查已有 Worktree 和未提交改动，不要覆盖他人工作。
2. 优先派发互不冲突的任务，建议并发 3 至 4 个开发者。先约定公共接口和错误语义。为共享文件指定唯一修改者，重点协调 internal/app、internal/wire、internal/daemon/api、internal/mcpserver。
3. 逐提交审查差异、复跑相关测试、处理冲突。集成后检查其他任务的接口兼容性。失败则退回责任人修复并复测，避免把无关改动一起交付。
4. 统一维护剩余计划、进度表、追踪矩阵、当前状态、交接单、CHANGELOG.md 和 docs/usage.md。按公共前缀执行全仓检查。
5. 组织 Phase 14a 至 14c 的开发侧验证，向用户指定的 Agent 7 提供固定候选提交和证据。跟踪缺陷至独立复验。不代签 14d。
6. 不在分派或计划阶段停止。持续推进可执行工作，按本页交接模板报告实现、验证、阻塞和发布准备情况。
```

### 并行启动建议

|批次|角色|协调要点|
|---|---|---|
|第一批|[1 会话文件](#a1)、[3 计划与 MCP](#a3)、[5 日志](#a5)|主控先划分公共接口。用户指定的验收者可同步核查基线|
|第二批|[2 传输](#a2)、[4 容器](#a4)、[6 工具与凭据](#a6)|1 和 2 共用传输接口。6 可先做 24，待 3 的工具集成再完成 23|
|第三批|0、[7 独立验收](#qa)|固定候选提交，复跑、修复并记录新旧提交。验收结论对应具体版本|

<a id="common"></a>
## 开发公共前缀

```text
你参与 MSSH 项目开发。先读 AGENTS.md、CONTRIBUTING.md、SECURITY.md、docs/project/current-status.md 和 docs/project/handover.md。
用 docs/plans/remaining-v1.md、docs/tasks/progress.md 定位任务。阅读对应 Phase 文件、docs/requirements/decisions.md 中同号 Q、docs/requirements/acceptance-criteria.md 中的 AT 及 docs/requirements/traceability.md。修改接口、依赖或持久化前查 docs/architecture/overview.md 和 docs/adr/README.md。

只接手下方分派范围。核对 git status --short --branch、git log -5 --oneline、git remote -v 和 git worktree list。使用主控分配的独立 Worktree、分支和起点提交。已有分支先检查归属和历史。不重置或覆盖他人改动。
先写能复现行为的失败测试，再最小实现、重构和回归。覆盖成功、拒绝、取消、恢复、并发、清理与脱敏。只用合成数据和隔离夹具，禁止使用真实业务主机、个人配置、真实凭据及未脱敏回放。
保持冻结的产品基线。涉及外部行为、安全边界或删减能力的变更先记录影响和待确认方案。不得降低测试标准或绕过审批。
每个独立功能运行相关包的测试、竞态和静态检查，附失败与通过证据。中文文档、英文代码标识。每项单独提交，提交信息包含任务号和 Q 编号，仅暂存本任务文件。
我授权你将本任务逐项非强制推送到 https://github.com/nasyuu/mcp_ssh.git 的分派功能分支，并核对远端提交号。不得推送 main。向主控提交模块文档、测试证据及共享表更新内容，由主控统一合并共享文件。
阶段联验逐条执行并记录结果：
go test ./...
go test -race ./...
go vet ./...
staticcheck ./...
golangci-lint run ./...
开发完成标记待验收，记录缺环境的未验证项。不要操作真实业务环境或公开发行。遇阻继续其他可执行项，不要逐项等待确认。完成后按 docs/project/agent-prompts.md 的交接模板汇报。
```

<a id="a1"></a>
## Agent 1 会话文件与身份

```text
负责剩余计划 08.3e、08.3f 以及 08.3 和 08 的收尾，建议分支 feature/session-files。
先复核首层读写、异步中继和切层预览，保留已有租约和身份变化保护。
1. 实现 su/sudo 后的有界编辑。审批绑定目标、当前用户、操作内容和原始摘要。替换前复核身份、属主、路径、租约和并发修改，验证备份、冲突及回滚。
2. 完成切层后的二进制分块上传和下载，覆盖暂停、恢复、限速、校验、失败清理和双端权限。
3. 在隔离夹具中验证切层再切回、断线重连和撤权。不得回退到 SSH 登录用户，不得将文件内容或凭据写入命令历史、回放、审计。
4. 补齐 Daemon、CLI、MCP 接口和示例，与 Agent 2 约定传输接口。按 Q90、Q96 留存证据。
```

<a id="a2"></a>
## Agent 2 传输协议与任务

```text
负责剩余计划 09 至 13，建议分支 feature/transfer-protocols。
09 逐跳检查传输能力和授权，保留 SFTP 优先及 Exec 流兜底，某一跳无可用通道时停止。
10 实现 SCP 双向传输，覆盖文件名引用、取消清理、校验及失败保留原文件。
11 实现 rsync 增量传输，验证包含排除、无变化、工具缺失、错误退出及路径边界。
12 保持默认 Daemon 中继，远端直传需要独立授权，禁止复制用户凭据，断线后不得自动重放。
13 复用已有异步 Job，接入通用任务查询，统一进度、取消、失败和未知状态，防止重复执行。
与 Agent 1 协调共享代码。每个协议分别验证、提交和推送，使用隔离 SSH 夹具。
```

<a id="a3"></a>
## Agent 3 变更计划与 MCP 工具

```text
负责剩余计划 14 至 17，建议分支 feature/change-plan-mcp。
14 实现可查询、执行和取消的变更计划。冻结操作范围、参数、版本，执行前复核审批与权限。执行和取消并发只允许一个终态。
15 接入 mssh_plan，创建、查询、执行、取消共用同一计划，验证过期、越权和重复请求。
16 实现 mssh_audit，按客户端权限和时间、主机、任务分页查询。验证敏感哨兵不可见，禁止导出原始审计库。
17 扩展 mssh_host 的导入、增删改。先预览差异，经可信人工审批再复核配置版本，冲突不覆盖。
补齐 Schema、错误码、客户端入口、预设与权限测试。向 Agent 6 提供工具契约和提交号。
```

<a id="a4"></a>
## Agent 4 容器管理

```text
负责剩余计划 18 至 20，建议分支 feature/container-native-api。
18 实现独立授权的本地容器原生 API 只读适配，验证不可用、权限不足和连接失败。
19 接入变更操作，逐动作审批与审计，拒绝敏感挂载和权限扩大。对照现有 CLI 路径的行为与退出状态。
20 实现远端容器命令标准输入。验证二进制数据、EOF、取消、超时、退出码及错误回执，保留持久 Shell。
只使用模拟套接字、假运行时和隔离 SSH 夹具。不要操作真实容器环境。
```

<a id="a5"></a>
## Agent 5 日志处理

```text
负责剩余计划 21、22，建议分支 feature/log-streaming。
21 实现压缩日志有界读取，限制解压内存和单行大小，覆盖损坏归档、轮转、检查点恢复及事件去重。
22 一次性大日志查询按行或事件分段过滤，保留上下文、尾部限制和明确截断提示。覆盖分页、取消、超时和脱敏。
复用已有 Watch 与分段读取能力。使用合成日志回归多文件、大文件及并发监听，记录可复现的命令、内存和性能数据。
```

<a id="a6"></a>
## Agent 6 MCP 工具完整性与凭据

```text
负责剩余计划 23、24，建议分支 feature/mcp-credential-completion。
23 对照首版目录核对 12 项核心工具和 16 项扩展工具，区分独立名称和聚合动作。验证发现、参数 Schema、错误码、权限、文档及 debug、minimal、full、custom 预设。不得重复注册凑数。等待 03、04、15、16、17 集成后复测。
24 可先推进系统钥匙串新增、轮换和删除的操作者验证。非空口令不足以证明身份，取消或无法验证必须拒绝。MCP 不得接收原始凭据。
仅用隔离凭据库及模拟后端，分别记录 macOS、Linux、Windows 的实测与未验证项。禁止访问个人真实钥匙串。
```

<a id="qa"></a>
## Agent 7 独立验收

```text
我指定你担任 MSSH V1.0 独立验收 Agent，负责 Phase 14 复验和 14d 结论。建议使用 qa/v1-acceptance 独立 Worktree。记录本次指定的候选提交号，缺少候选时先做基线核查并说明差距。
先读 AGENTS.md、SECURITY.md、docs/project/current-status.md、docs/project/handover.md、docs/tasks/phase-14.md、docs/plans/remaining-v1.md。依照 docs/requirements/decisions.md、docs/requirements/traceability.md、docs/requirements/acceptance-criteria.md、docs/testing/test-plan.md、docs/testing/test-matrix.md 和 docs/testing/report-template.md 执行。
1. 逐项核对 249 项决策，建立 Q、AT、实现、测试、提交与证据对应关系。区分未开发、部分实现、缺测试、文档不符和未验证。
2. 独立运行本页开发公共前缀列出的五项全仓检查，按项目口径测覆盖率，核对总体 85% 及模块目标。
3. 复验多客户端隔离、审批、凭据保护、身份变化、审计和脱敏。验证大文件、日志、并发和 72 小时稳定性。核对六个构建目标、六个客户端及至少 50 条自然语言场景，按测试矩阵记录环境和证据。
4. 每项标注 PASS、FAIL、NOT VERIFIED 或 BLOCKED，并按仓库要求同步中文验收状态。缺环境不能记 PASS。按 P0 至 P3 登记缺陷、复现步骤和影响，交给开发者修复，再对修复提交独立复跑。
5. 不承担被验收功能的实现。不得签收本人开发的功能，不以开发自测代替复验，不修改验收标准。只用隔离夹具和脱敏数据。
6. 输出发布就绪报告、未满足条件、残余风险及证据路径。确认 P0/P1 清零并逐项核对发布门槛。验收工作不包含公开发行或向远端推送。
```

<a id="report"></a>
## 交接记录模板

每次换人或中断时，在工作区内留下脱敏记录。开发者将记录交给主控。独立验收者按[正式报告模板](../testing/report-template.md)补齐逐项结果。

```text
角色、负责人、任务 ID、Q/AT 编号：
工作区、分支、起点提交、当前提交：
远端分支及核对结果，未推送时说明原因：
已完成行为、变更文件、接口兼容性：
失败复现、复测命令、结果、证据路径：
状态、未验证环境、缺陷等级、阻塞和风险：
未提交改动及归属、共享文件待合并内容：
下一项任务、依赖、接手人和可观察验收条件：
```
