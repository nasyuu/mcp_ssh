# Phase 01 · 原型

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。见[原型计划](../plans/poc-plan.md)。

<a id="t01a"></a>
## 01a 首条 SSH 链路

依赖 00b。初始状态 计划中。

**验证**　建隔离拓扑，按 POC-01～04 验证层级、状态与唯一写入者。

- [AT-200](../requirements/decisions.md#q200)　TDD 按公开行为红绿重构，探索原型转正式需补测
- [AT-202](../requirements/decisions.md#q202)　隔离 SSH 环境可重复启停，不使用公司账号及服务器
- [AT-239](../requirements/decisions.md#q239)　首先打通跳板、切用户、命令、接管交还、继续执行

<a id="t01b"></a>
## 01b 可行性与依赖评审

依赖 01a。初始状态 计划中。

**验证**　执行 POC-05～10，补齐平台、许可证、替代方案及阻塞项。

- [AT-187](../requirements/decisions.md#q187)　Go 标准库、官方 SDK 和成熟依赖优先，核版本、许可、平台、CGO
- [AT-238](../requirements/decisions.md#q238)　十项技术原型有结论、测试及风险记录
