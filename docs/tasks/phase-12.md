# Phase 12 · 交互

按[任务规则](README.md)记录责任人、测试、证据和提交。每个 AT 对应同号 Q。

<a id="t12a"></a>
## 12a CLI 与审计

依赖 11b。初始状态 计划中。

**验证**　人工和无交互模式返回一致，逐码测试，审计可串起完整计划。

- [AT-145](../requirements/decisions.md#q145)　审计可追溯到任务、会话、审批、计划、Capture，导出 JSON/CSV/Markdown
- [AT-161](../requirements/decisions.md#q161)　多层 CLI 资源、动作、目标和选项统一
- [AT-162](../requirements/decisions.md#q162)　兼容别名、IP、用户、跳板和快捷执行，命名冲突显式 connect
- [AT-165](../requirements/decisions.md#q165)　table、text、json、jsonl、yaml、csv、markdown、quiet，严格 stdout 分离
- [AT-166](../requirements/decisions.md#q166)　zsh、bash、fish、PowerShell 补全，别名及会话、目录、用户上下文
- [AT-167](../requirements/decisions.md#q167)　非交互 CLI 有界等待及稳定退出码，远端码独立
- [AT-190](../requirements/decisions.md#q190)　简中及英文界面，通信字段、命令、错误码固定英文

<a id="t12b"></a>
## 12b TUI、REPL 与交付模板

依赖 12a,06b。初始状态 计划中。

**验证**　人工接管、补全、共享包预览及六套 Skills 在干净目录复现。

- [AT-160](../requirements/decisions.md#q160)　随包交付基础、联调、日志、部署、集群诊断、巡检六套通用 Skills
- [AT-163](../requirements/decisions.md#q163)　TUI 终端管理主机、会话、传输、日志、审批、接管和急停
- [AT-164](../requirements/decisions.md#q164)　REPL 上下文、历史和补全，明确区分本地与远程输入
- [AT-181](../requirements/decisions.md#q181)　共享目录、压缩包及授权 Git 配置包，凭据占位，导入预览
