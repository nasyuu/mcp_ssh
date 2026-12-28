# MSSH 开发交接

用户委派全项目开发或续开发时，执行[全项目自主开发指令](docs/project/autonomous-development.md)。单项任务、文档维护和独立验收保持原委派范围。

1. 先读[当前状态](docs/project/current-status.md)和[交接单](docs/project/handover.md)。用 [进度表](docs/tasks/progress.md) 找到分派的任务，读对应 Phase 文件及同号 Q。未指定时从首个依赖满足的任务开始，避免重复接手。
2. 领域名冲突查[术语](GLOSSARY.md)。改接口、依赖方向或持久化时查[架构入口](docs/architecture/overview.md)和[ADR](docs/adr/README.md)。涉及输入、权限、日志、导出或远端操作先读[安全约束](SECURITY.md)。
3. 原型按[POC](docs/plans/poc-plan.md)验证。正式 Go 模块按[开发规则](CONTRIBUTING.md)先写一个可观察行为的失败测试，再最小实现并重构。测试只接隔离夹具。仓库禁止真实主机、公司资料、个人配置、私钥和未经脱敏的回放。
4. 交付前按[验收手册](docs/requirements/acceptance-criteria.md)逐条附证据。更新进度、追踪表和交接单。开发者标“待验收”，独立验收者复跑后填写结论。缺环境记录未验证，禁止伪造 PASS。
5. 使用中文文档和英文代码标识。只提交本任务文件，保留其他 Agent 的工作。远程推送、公开发行和真实环境变更需另获授权。

产品基线已冻结。必要实现细节可补，改变外部行为、安全边界或删减首版能力时记录影响和待确认方案。
