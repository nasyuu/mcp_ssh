# Phase 00 · 基线

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t00a"></a>
## 00a 产品范围

依赖 无。初始状态 文档待复核。

**验证**　以原始联调和部署场景复核 PRD，检查排除项及隐私边界。

- [AT-186](../requirements/decisions.md#q186)　模块化单体，独立领域职责，无外部消息队列
- [AT-225](../requirements/decisions.md#q225)　冻结 V1.0，新增独立功能进后续池，重大变更重审
- [AT-226](../requirements/decisions.md#q226)　不承载 GUI、中央管理、通用 CI/CD、监控、浏览器及模型推理
- [AT-246](../requirements/decisions.md#q246)　内部私有，企业配置与核心分离，公开许可未定

<a id="t00b"></a>
## 00b 交接基线

依赖 00a。初始状态 文档待复核。

**验证**　逐号核对 Q1～249、任务、ADR、文档链接与提交。

- [AT-195](../requirements/decisions.md#q195)　根 AGENTS.md 约束开发及文档入口
- [AT-196](../requirements/decisions.md#q196)　按任务选 Matt Pocock Skills，不作为交付依赖
- [AT-197](../requirements/decisions.md#q197)　中文文档持续维护，决策到任务和验证可追踪
- [AT-240](../requirements/decisions.md#q240)　按 Phase 0～14 实施，安全测试文档始终贯穿
- [AT-242](../requirements/decisions.md#q242)　按独立任务记录 ID、需求、依赖、验收、测试、状态和提交
- [AT-243](../requirements/decisions.md#q243)　本地 Markdown 与 Git 管理
- [AT-244](../requirements/decisions.md#q244)　状态、术语、待决及交接可恢复
- [AT-245](../requirements/decisions.md#q245)　本地 Git，Conventional Commits，远程发布另行确认
- [AT-247](../requirements/decisions.md#q247)　编码前形成 PRD、架构、协议、计划和协作基线
- [AT-248](../requirements/decisions.md#q248)　首批 15 份 ADR 记录选择、代价及验证
- [AT-249](../requirements/decisions.md#q249)　结束需求讨论进入 Phase 0，开发交其他 Agent，独立验收待提交
