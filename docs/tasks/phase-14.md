# Phase 14 · 验收

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t14a"></a>
## 14a 功能与安全回归

依赖 13b。状态：隔离夹具独立验收通过（3497bad，Q201 语句 89.6%、估算行 90.3%，分模块达标）；真实环境仍未验证。见 [独立验收报告](../reports/phase-14/independent-acceptance-3497bad.md)。

**验证**　执行 SSH 矩阵、部署、恢复、隔离及覆盖率检查。

- [AT-199](../requirements/decisions.md#q199)　单元、集成、E2E、契约、性能、稳定、安全七层测试
- [AT-201](../requirements/decisions.md#q201)　总行覆盖率目标 85%，分模块及关键异常另验
- [AT-205](../requirements/decisions.md#q205)　六客户端架构原生验证，远端 Linux 与多 Shell 矩阵
- [AT-206](../requirements/decisions.md#q206)　SSH-01 至 SSH-15 全部通过
- [AT-207](../requirements/decisions.md#q207)　观察、接管、交还、多端竞争及上下文恢复全链路
- [AT-208](../requirements/decisions.md#q208)　Capture 前后台联调、证据关联及诊断包 E2E
- [AT-209](../requirements/decisions.md#q209)　Linux、Compose、YAML、Helm、多节点部署失败及回滚
- [AT-219](../requirements/decisions.md#q219)　强制安全检查无越权、无凭据泄露及非必要外联
- [AT-220](../requirements/decisions.md#q220)　新装、迁移、恢复、回退及异常重启独立测试

<a id="t14b"></a>
## 14b 故障与性能

依赖 13b。状态：待验收（部分）；短时故障/基准已执行，Q213/Q215 [部分复测](../reports/phase-14/scale.md)，Q214 [20 路本地监听已测](../reports/phase-14/watch.md)，混合并发及 Q212 未验证，见 [Phase 14 报告](../reports/phase-14/README.md) 第 6 节。

**验证**　连续 72h 归档趋势、异常及恢复状态，报告性能分位值。

- [AT-210](../requirements/decisions.md#q210)　隔离故障注入覆盖网络、进程、存储和并发
- [AT-211](../requirements/decisions.md#q211)　执行结果不可误报，无法确认的变更不重放
- [AT-212](../requirements/decisions.md#q212)　RC 连续 72 小时稳定性及资源趋势
- [AT-213](../requirements/decisions.md#q213)　资源、启动及本地延迟初始目标按实测校准
- [AT-214](../requirements/decisions.md#q214)　主机、连接、会话、任务、监听、传输及多客户端并发基准
- [AT-215](../requirements/decisions.md#q215)　大文件、大目录、大日志、百万记录及中断恢复验证

<a id="t14c"></a>
## 14c 客户端与模型评测

依赖 13b。状态：未验证（部分）；本机配置生成/Skills 通过，Q216–Q218 原生六客户端与 ≥50 条模型评测 NOT VERIFIED，见 [Phase 14 报告](../reports/phase-14/README.md) 第 7 节。

**验证**　固定 50 条以上输入、模型和工具版本，附失败分类及消耗。

- [AT-216](../requirements/decisions.md#q216)　客户端兼容矩阵，Codex 和内部 Agent 完整核心场景
- [AT-217](../requirements/decisions.md#q217)　至少 50 条自然语言用例，区分模型、Skills、工具和后端问题
- [AT-218](../requirements/decisions.md#q218)　对比预设、输出模式、上下文消耗和调用次数

<a id="t14d"></a>
## 14d 独立验收

依赖 14a,14b,14c。状态：3497bad 已获独立验收签收（隔离夹具范围）；最终合并 10a97db 未改变产品代码。本次复验受执行环境限制，D16 验收工具修复待独立复验，正式发布仍未签收。见 [最终合并复验](../reports/phase-14/final-merge-10a97db.md)。

**验证**　复跑关键场景，逐行核验证据与阻断问题，再作发布结论。

- [AT-221](../requirements/decisions.md#q221)　P0/P1 清零，P2 评估记录，P3 跟踪
- [AT-222](../requirements/decisions.md#q222)　功能完成需测试、审查、权限、文档和追踪证据
- [AT-223](../requirements/decisions.md#q223)　全量和分模块验收，Markdown、JSON、JUnit XML 区分跳过与未验
- [AT-224](../requirements/decisions.md#q224)　全需求、全平台、稳定性、质量和发布交付物逐项签收
