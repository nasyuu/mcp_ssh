# Phase 02 · 工程基础

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t02a"></a>
## 02a 工程及配置

依赖 01b。初始状态 计划中。

**验证**　双入口同时读同一配置，错误热载后保留上个版本，离线构建。

- [AT-1](../requirements/decisions.md#q1)　Go 单文件编译，三端共享核心
- [AT-147](../requirements/decisions.md#q147)　项目 MSSH，命令 mssh，冲突时提供 mcp-ssh 别名
- [AT-174](../requirements/decisions.md#q174)　首次向导与非交互 init，无需配置全部功能
- [AT-178](../requirements/decisions.md#q178)　YAML 主配置、JSON 导入导出及 Schema
- [AT-179](../requirements/decisions.md#q179)　模块化目录和单文件简配并存
- [AT-180](../requirements/decisions.md#q180)　CLI、环境、受信项目、用户、系统、内置按序覆盖，安全限制例外
- [AT-182](../requirements/decisions.md#q182)　校验类型、引用、环、来源，热加载失败保留有效版本，更新重评授权
- [AT-189](../requirements/decisions.md#q189)　内部适配器按需抽象，不加载第三方动态代码
- [AT-198](../requirements/decisions.md#q198)　本地与 CI 统一质量检查，Windows 等价入口，支持离线依赖
- [AT-227](../requirements/decisions.md#q227)　基础和高级能力同包，按需初始化，安全始终启用

<a id="t02b"></a>
## 02b Daemon 与 IPC

依赖 02a。初始状态 计划中。

**验证**　并发启动只得一个实例，撤销客户端后旧请求失效。

- [AT-2](../requirements/decisions.md#q2)　每个用户本地运行，团队仅分发程序与模板
- [AT-3](../requirements/decisions.md#q3)　同一程序提供 CLI、MCP、Daemon，入口离开不杀会话
- [AT-33](../requirements/decisions.md#q33)　多客户端独立身份、权限、归属和审计
- [AT-141](../requirements/decisions.md#q141)　Unix Socket 或 Windows Named Pipe 仅本机并验证对端身份
- [AT-142](../requirements/decisions.md#q142)　客户端独立注册、认证、撤销，强隔离需独立系统身份
- [AT-175](../requirements/decisions.md#q175)　按用户和数据目录单实例，自动启动防并发竞争
- [AT-188](../requirements/decisions.md#q188)　Daemon 持业务，入口仅交互，初始化帮助等允许本地

<a id="t02c"></a>
## 02c 授权与上下文

依赖 02b。初始状态 计划中。

**验证**　对同一请求依次给出允许、审批、拒绝，伪造身份无效。

- [AT-5](../requirements/decisions.md#q5)　授权内自主运行，审批和拒绝不可绕过
- [AT-123](../requirements/decisions.md#q123)　readonly、debug、operations、automation、custom，首次只读
- [AT-124](../requirements/decisions.md#q124)　客户端、环境、身份、凭据、资源、动作和时间授权取交集，拒绝优先
- [AT-125](../requirements/decisions.md#q125)　ALLOW、ASK、DENY 三态，未匹配拒绝，返回原因及可申请性
- [AT-126](../requirements/decisions.md#q126)　L1 结构化、L2 模板、L3 通用 Shell，展示实际身份权限
- [AT-139](../requirements/decisions.md#q139)　远端文本标不可信来源，不能触发授权、审批或凭据释放
- [AT-143](../requirements/decisions.md#q143)　安全管理需可信人工验证，普通 Agent 不能用 CLI 自提权
- [AT-229](../requirements/decisions.md#q229)　Daemon 建立可信执行上下文，绑定请求、身份、权限及关联 ID
- [AT-233](../requirements/decisions.md#q233)　区分工具限制及系统权限，强隔离靠受限身份与系统措施

<a id="t02d"></a>
## 02d 持久化与审计

依赖 02b。初始状态 计划中。

**验证**　重启后查回事件，模拟磁盘满阻止高风险写，检查脱敏。

- [AT-138](../requirements/decisions.md#q138)　统一敏感字段及自定义脱敏，覆盖输出、缓存、历史、回放、错误和诊断包
- [AT-144](../requirements/decisions.md#q144)　对关键行为及拒绝记录脱敏身份、目标、决策、结果及关联 ID
- [AT-146](../requirements/decisions.md#q146)　追加、完整性检测、轮转和预警，严重故障暂停高风险变更
- [AT-183](../requirements/decisions.md#q183)　YAML 配置权威、SQLite 状态、大输出文件、凭据隔离
- [AT-231](../requirements/decisions.md#q231)　进程内事件，关键审计独立可靠持久化
