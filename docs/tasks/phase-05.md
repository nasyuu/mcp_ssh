# Phase 05 · 任务与协作

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t05a"></a>
## 05a 任务执行

依赖 04c。初始状态 计划中。

**验证**　比较退出码、等待超时与远端超时，同键重复提交只创建一个任务。

- [AT-22](../requirements/decisions.md#q22)　Exec、持久 Shell 和可异步调度的后台任务
- [AT-37](../requirements/decisions.md#q37)　Shell 原文与程序参数两种调用，权限审计一致
- [AT-38](../requirements/decisions.md#q38)　支持 cwd、env、用户、Shell、PTY、stdin、编码及超时
- [AT-40](../requirements/decisions.md#q40)　统一状态、输出、退出码、耗时、截断与上下文，不可得标空
- [AT-41](../requirements/decisions.md#q41)　退出码或可靠标记为主，提示符、正则、进程或人工辅助，静默不算完成
- [AT-45](../requirements/decisions.md#q45)　每条命令分配 Task ID，记录所属客户端和时间
- [AT-46](../requirements/decisions.md#q46)　sync、async、默认 auto，调用等待和远端时限分开
- [AT-47](../requirements/decisions.md#q47)　完整任务状态机，管理状态与实际远端状态分离
- [AT-48](../requirements/decisions.md#q48)　支持中断、终止、强杀、脱离、关会话，确认后才标取消
- [AT-52](../requirements/decisions.md#q52)　全局、客户端、主机、类型并发限额，超出排队
- [AT-55](../requirements/decisions.md#q55)　幂等键同域同请求返回旧任务，异参拒绝，未知状态不重放
- [AT-230](../requirements/decisions.md#q230)　统一任务引擎管理父子、取消、重试、状态和能力

<a id="t05b"></a>
## 05b 交互与交接

依赖 05a。初始状态 计划中。

**验证**　两个客户端抢写并强制接管，旧租约不能写，交还复核实际身份。

- [AT-28](../requirements/decisions.md#q28)　多人只读观察实时及历史输出，认证输入隐藏
- [AT-29](../requirements/decisions.md#q29)　单写多读，控制权租约过期后旧写入者失效
- [AT-30](../requirements/decisions.md#q30)　人工可强制接管，默认保留运行中命令
- [AT-31](../requirements/decisions.md#q31)　Agent 可申请接管，队列可查、超时、取消
- [AT-32](../requirements/decisions.md#q32)　交还时复核层级、用户和目录，附脱敏摘要和备注
- [AT-34](../requirements/decisions.md#q34)　跨 Agent 默认隔离，移交需显式授权及接收方复核
- [AT-42](../requirements/decisions.md#q42)　waiting_input 可继续输入或转人工，敏感提示走专门通道
- [AT-43](../requirements/decisions.md#q43)　控制键、方向键、调整尺寸、ANSI 解析及读屏

<a id="t05c"></a>
## 05c 历史与增量

依赖 05a。初始状态 计划中。

**验证**　大输出分页可重组，重连后摘要与游标一致，认证片段缺省隐藏。

- [AT-35](../requirements/decisions.md#q35)　脱敏历史可查可导出，完整回放默认关，磁盘轮转
- [AT-36](../requirements/decisions.md#q36)　无模型依赖的上下文摘要可恢复近期任务、层级和交接
- [AT-49](../requirements/decisions.md#q49)　按游标、尾行或实时跟踪输出，进度未知不虚报
- [AT-56](../requirements/decisions.md#q56)　head、tail、head_tail、range、filter、full、reference 均有界
- [AT-177](../requirements/decisions.md#q177)　优雅退出、保存状态、异常恢复和未知任务核查

<a id="t05d"></a>
## 05d 审批与撤销

依赖 05b,05c。初始状态 计划中。

**验证**　替换计划参数后原审批失效，急停期间无新写入。

- [AT-127](../requirements/decisions.md#q127)　解析命令参数、管道、组合及重定向，未知风险需审批或拒绝
- [AT-129](../requirements/decisions.md#q129)　Daemon 保存审批队列，可查、批、拒、撤、超时，禁止自批
- [AT-130](../requirements/decisions.md#q130)　单次为默认，可限定任务、会话、时间、计划、模板版本或人工长期规则
- [AT-133](../requirements/decisions.md#q133)　暂停客户端、撤权、紧急停及断连，列出仍未确认的远程进程
