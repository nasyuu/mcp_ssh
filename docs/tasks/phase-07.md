# Phase 07 · 联调

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t07a"></a>
## 07a 日志定位解析

依赖 06a。初始状态 计划中。

**验证**　已知时区夹具跨天过滤，检出完整多行堆栈并回查源行。

- [AT-58](../requirements/decisions.md#q58)　文件、轮转、压缩、系统、容器、Pod、自定义命令统一日志源
- [AT-59](../requirements/decisions.md#q59)　全局、组、主机、产品复用 Log Profile，可临时指定路径
- [AT-60](../requirements/decisions.md#q60)　限目录深度时间数量发现日志，支持进程、服务和授权配置定位
- [AT-61](../requirements/decisions.md#q61)　相对、绝对、跨天、时间前后、最近 N 条及任务窗口，标明时区可信度
- [AT-62](../requirements/decisions.md#q62)　关键词、正则、级别、排除、AND/OR、JSON 字段及行范围过滤
- [AT-63](../requirements/decisions.md#q63)　物理行与事件两种读取，异常、多行 SQL/JSON 保留完整上下文
- [AT-64](../requirements/decisions.md#q64)　文本、JSONL、Java、Nginx、Syslog、Python、自定义正则，失败保留原文

<a id="t07b"></a>
## 07b 监听与检查点

依赖 07a。初始状态 计划中。

**验证**　轮转加重连后比对已知序号，缺失显式标出，触发不产生新授权。

- [AT-65](../requirements/decisions.md#q65)　Daemon 独立 Watch 支持启停、暂停、继续、增量读
- [AT-66](../requirements/decisions.md#q66)　命名和临时检查点按文件身份、偏移或原生游标定位
- [AT-67](../requirements/decisions.md#q67)　轮转、截断、重建、归档、重连和 Pod 替换须处理重复及缺口
- [AT-68](../requirements/decisions.md#q68)　关键词、阈值、静默等触发通知或等待完成，不能据此授权
- [AT-75](../requirements/decisions.md#q75)　远端按需过滤，本地有界缓冲、磁盘缓存和背压
- [AT-76](../requirements/decisions.md#q76)　缓存、回放和审计独立保留，可固定、清理、禁止落盘并告警

<a id="t07c"></a>
## 07c 联调采集

依赖 07b。初始状态 计划中。

**验证**　重放模拟请求，诊断包包含正确关联和缺口，敏感哨兵未泄露。

- [AT-57](../requirements/decisions.md#q57)　解析磁盘、CPU、内存、进程、端口、服务及负载，失败保留原文
- [AT-69](../requirements/decisions.md#q69)　多节点时序合并或分组，标注时钟偏差、来源和位置
- [AT-70](../requirements/decisions.md#q70)　支持 Trace、Span、Request、Session 及业务 ID，有证据才建父子树
- [AT-71](../requirements/decisions.md#q71)　异常归一聚类，统计频率、首末时间、节点及原始样本
- [AT-72](../requirements/decisions.md#q72)　比较时间段、主机、环境、检查点及任务，可忽略动态字段
- [AT-73](../requirements/decisions.md#q73)　Capture 组织来源、业务标记、窗口和任务，浏览器由外部控制
- [AT-74](../requirements/decisions.md#q74)　诊断包支持 ZIP、tar.gz、JSON、Markdown，清单列缺口，脱敏且只落本地
- [AT-203](../requirements/decisions.md#q203)　模拟产品提供请求、日志、异常、配置、交互安装等可重放场景
