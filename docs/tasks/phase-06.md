# Phase 06 · MCP

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t06a"></a>
## 06a MCP 基础

依赖 05d。初始状态 计划中。

**验证**　通过 stdio 完成发现、执行、查询、错误恢复，协议流无杂音。

- [AT-6](../requirements/decisions.md#q6)　标准 MCP 供多种 Agent 使用，业务知识独立
- [AT-148](../requirements/decisions.md#q148)　高频独立工具，低频按领域 action 聚合，按客户端授权提供
- [AT-149](../requirements/decisions.md#q149)　debug 候选 12 个核心工具，依据评测优化
- [AT-151](../requirements/decisions.md#q151)　minimal、debug、diagnosis、deployment、container、kubernetes、full、custom，默认 debug
- [AT-152](../requirements/decisions.md#q152)　discover 提供概览、检索、说明、示例与能力，不能扩权
- [AT-153](../requirements/decisions.md#q153)　JSON Schema 严格校验必填、枚举、未知字段和动作相关参数
- [AT-154](../requirements/decisions.md#q154)　统一结果、structuredContent、兼容文本及 isError
- [AT-155](../requirements/decisions.md#q155)　compact 默认，summary、normal、verbose 可选，长内容引用
- [AT-156](../requirements/decisions.md#q156)　稳定错误码、可重试性及恢复建议，写入重试须确认状态

<a id="t06b"></a>
## 06b 客户端与工具集

依赖 06a。初始状态 计划中。

**验证**　比对预设和实际注册集，未实现工具不发布，逐阶段补齐 28 项契约。

- [AT-150](../requirements/decisions.md#q150)　首版另含 16 个扩展工具，模块可选
- [AT-168](../requirements/decisions.md#q168)　生成 Codex、Claude Code/Desktop、Cursor、VS Code、通用及内部客户端配置
- [AT-169](../requirements/decisions.md#q169)　doctor 检查协议、权限、工具、凭据和登录路径，远程探测显式开启

<a id="t06c"></a>
## 06c 异步与可选传输

依赖 06a。初始状态 计划中。

**验证**　无扩展可查询，重连可续读，HTTP 默认无监听且无管理入口。

- [AT-157](../requirements/decisions.md#q157)　普通 Task ID 查询兼容，可协商 Tasks 扩展
- [AT-158](../requirements/decisions.md#q158)　事件订阅及进度通知，游标查询兜底
- [AT-159](../requirements/decisions.md#q159)　Resources 每读复核权限，同时保留 Tool 读取
- [AT-170](../requirements/decisions.md#q170)　stdio 默认，Streamable HTTP 可选且默认关，网络监听独立保护
- [AT-237](../requirements/decisions.md#q237)　HTTP 仅授权 MCP，隔离本机管理、凭据和人工审批
