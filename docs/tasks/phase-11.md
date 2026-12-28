# Phase 11 · 自动化

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t11a"></a>
## 11a 批量编排

依赖 08c,10b。初始状态 计划中。

**验证**　灰度首批失败即停，目标冻结，新节点不进入执行集。

- [AT-50](../requirements/decisions.md#q50)　列表、分组、标签及授权地址批量执行，先冻结目标
- [AT-51](../requirements/decisions.md#q51)　并行、串行、滚动、灰度、分组，间隔和失败阈值可配置
- [AT-131](../requirements/decisions.md#q131)　整体计划审批绑定目标和内容，变化重审，失败可走已授权回滚
- [AT-132](../requirements/decisions.md#q132)　无人值守只执行预授权动作，越界按策略暂停、跳过或终止

<a id="t11b"></a>
## 11b 服务与工作流

依赖 11a。初始状态 计划中。

**验证**　同服务三种部署调用一致，失败只走已批准的回滚。

- [AT-44](../requirements/decisions.md#q44)　参数化交互模板复用登录引擎，确认与秘密受策略约束
- [AT-53](../requirements/decisions.md#q53)　快捷命令含参数类型、默认值、允许值和目标约束
- [AT-54](../requirements/decisions.md#q54)　顺序、等待、重试、条件、结果引用和失败处理
- [AT-122](../requirements/decisions.md#q122)　Service Profile 跨环境映射 systemd、进程、容器和集群服务
- [AT-236](../requirements/decisions.md#q236)　Skills 负责判断，Workflow 确定步骤，Task 执行与追踪
