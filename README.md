# MSSH · MCP SSH

给测试、开发和运维人员及其 Agent 使用的本地远程操作工具。目标是让 Agent 经跳板机进入正确的 Linux 身份，执行后台联调，遇到人工认证时交还同一终端，再带着经过验证的上下文继续。支持企业内网离线部署。

**首次使用：阅读 [人工使用手册](docs/usage.md)。** 包含 macOS/Linux/Windows 构建、内网离线部署、Daemon 启动、SSH 主机配置、Codex 与其他 MCP 客户端注册、Skill 安装和排错。当前为 V1.0 候选开发版本，正式全环境发行门禁尚未完成。源码仓库的验收报告位于 docs/reports/phase-14/。

## Agent 使用 Skill

Agent 操作（非开发项目）请加载内置 [mssh 主 Skill](internal/skills/mssh/SKILL.md)：包含 24 个 MCP 工具选择、参数示例、身份核验、人工交接、审批、日志与文件、部署、错误恢复及结果确认。它随当前源码构建的 MSSH 二进制内置，不需要 Agent 持有源码。

```sh
mssh mcp skills show mssh
mssh mcp skills install --dir /absolute/path/to/client/skills
```

安装命令会写入六套内置 Skill（同名内容有差异时覆盖）；请选择目标客户端实际扫描的目录，先保护已有定制文件。安装后重新加载客户端，按需调用 `$mssh` 或客户端对应的 Skill 选择方式。参见[接入指南](docs/usage.md#5-接入-codex-和其他-mcp-客户端)。

## 开发接手入口（仅源码仓库）

|你要做的事|先读|产出|
|---|---|---|
|启动或继续全项目开发|[全项目自主开发指令](docs/project/autonomous-development.md)|持续推进 Phase 01～14，交付实现、自测证据和独立验收材料|
|分派开发|[Agent 接手提示词](docs/project/agent-prompts.md) · [交接单](docs/project/handover.md) · [剩余计划](docs/plans/remaining-v1.md) · [路线与依赖](docs/plans/roadmap.md)|单 Agent 续开发、并行分工与独立验收|
|实现一个任务|[AGENTS.md](AGENTS.md) · [任务规则](docs/tasks/README.md) · [进度](docs/tasks/progress.md)|可复现测试、提交和脱敏证据|
|确认需求|[PRD](docs/requirements/PRD.md) · [249 项决策](docs/requirements/decisions.md) · [术语](GLOSSARY.md)|用 Q 编号定位共识|
|评审设计|[架构](docs/architecture/overview.md) · [ADR](docs/adr/README.md) · [未决项](docs/project/open-questions.md)|原型结论和决策变更|
|独立验收|[验收手册](docs/requirements/acceptance-criteria.md) · [测试矩阵](docs/testing/test-matrix.md) · [追踪表](docs/requirements/traceability.md)|逐项复验，给出阻断理由|

所有开发阶段都属于 V1.0。内部试用不意味着通过正式版验收。文档索引见[项目总览](docs/project/overview.md)。
