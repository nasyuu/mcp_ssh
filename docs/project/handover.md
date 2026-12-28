# 开发交接单

## 全项目启动或续开发

> 请阅读并执行仓库中的 [docs/project/autonomous-development.md](autonomous-development.md)，从当前进度持续开发 MSSH V1.0 至 Phase 14，完成自测和独立验收交接。

## 只委派首条 SSH 原型时

> 在本仓库阅读 AGENTS.md、当前状态、[Phase 01](../tasks/phase-01.md) 和 [POC 计划](../plans/poc-plan.md)。从 01a 开始。在隔离环境中让 SSH 经跳板切到应用用户，执行命令，人工接管再交还，确认实际身份与目录后继续。用自动测试复现退出码不明、旧租约失效和错误目标阻断。提交可重复的启动、清理和测试步骤、失败记录、脱敏证据与风险结论。更新进度，交给独立验收者。不要使用公司服务器、真实凭据或直接宣布通过验收。

## 分工与交回

### 当前进度（2026-12-29）

- 分支 `feat/phase-01-poc`（基于 `main` 1bad54e）：Phase 01 完成（77bd513 → 688c49e，报告在 `docs/reports/phase-01/`）；Phase 02（dc2c4b9、7617f5d、ca73731）与 Phase 03（7a7d482、ca73731、a33e7e0）完成。工作包 01a/01b、02a–02d、03a–03c 均为待验收。
- 原型包（Phase 02 起将演进为正式模块）：`internal/sshx`（连接、跳板、主机密钥、保活、Exec）、`internal/termx`（持久 Shell、完成判定协议、中断恢复、逐行投递）、`internal/lease`（单写多读租约）、`internal/ipc`+`peercred`（帧协议、令牌认证、对端身份、单实例）、`internal/vault`+`redact`（凭据库、脱敏）、`internal/logx`（日志跟随）、`internal/filex`（传输通道原型）、`internal/session`（会话持有者原型）、`internal/mcpserver`（MCP 原型）、`internal/sshtest`（隔离 SSH 夹具，仅 Unix）。
- 已知限制：`sshtest` 在 Windows 为存根；MCP Go SDK v1.9.1 无 Tasks 扩展，需自行处理 `tasks/*`；macOS `security` 的 stdin 交互模式需在目标 macOS 版本复核；POC-06 在一次并行全量运行中失败过一次（未复现，见报告）。
- 正式模块：`internal/config`、`errcode`、`cli`、`daemon`、`policy`、`approval`、`storage`、`audit`、`event`、`host`、`cred`、`connect`、`connpool`；原型包 `sshx`/`termx`/`lease`/`ipc`/`vault`/`redact`/`logx`/`filex`/`session`/`mcpserver` 继续作为底层库使用。
- 下一步：Phase 04（04a 登录编排 → 04b 终端和层级 → 04c 保活与恢复）：Login Profile 执行器（隧道/交互两路径、su/sudo 逐层验证）、会话管理器（命名会话、多客户端观察、租约接管/交回、脱敏摘要）、重连逐级验证。

01a 负责首链，01b 汇总十项验证与依赖选型。阶段 02 开始正式工程。按[路线](../plans/roadmap.md)拆分任务，跨模块先固定接口和夹具。共享表由合并者逐行合并，避免覆盖别人的结论。

开工记录任务、负责人、基线提交和范围。交回时给出以下内容。

- 分支、目标提交、关联 Q/AT、变更模块和用户可观察差异。
- 可复制的前置条件、启动命令、测试命令、预计耗时与清理步骤。
- 成功及失败观察、退出码、脱敏证据位置、跳过环境和残余风险。
- 对原设计的偏差、受影响 ADR、下一任务或阻断点。

## 可直接转交给验收 Agent

> 以约定的提交为准，先读验收手册和追踪表。复核本次变更覆盖的所有 Q/AT，独立复跑成功、拒绝和故障路径。只报告可复现事实，提供严重度、定位、期望与实测、未验证范围以及通过或阻断结论。不要用修复后的结果覆盖原始失败记录。
