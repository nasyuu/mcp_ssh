# CLI V1 命令草案

以下为目标语法，Phase 0 不提供可执行文件。内置命令同名时使用 mssh connect 显式选主机。安装时检测名称冲突，允许 mcp-ssh 别名。

```sh
mssh init --non-interactive
mssh config import ./team-example
mssh credential add test-common
mssh mcp config --client codex
mssh mcp doctor
mssh connect node-a --profile test-login
mssh session watch s1
mssh session takeover s1
mssh session release s1 --note "人工认证完成"
mssh exec node-a "pwd" --output json --non-interactive
mssh log node-a backend --since 10m
mssh capture export cap1 --output diagnosis.zip
```

|命令族|应覆盖的动作|
|---|---|
|init、version、help、doctor、completion、update|引导、版本、帮助、诊断、补全、升级与回退。远端探测需显式选项|
|config、backup、migrate|校验、来源、热载、导入导出、备份恢复及迁移预览|
|daemon、mcp|启停、安装卸载、状态、日志、serve、客户端配置、自检|
|host、group、credential、vault、fingerprint、profile|资源管理、锁定、可信绑定及登录流程|
|connect、shell、exec、run、session、task|快捷连接、脚本、终端、观察、接管、回放、固定和取消|
|batch、workflow、plan|目标快照、预览、审批关联、执行和步骤结果|
|log、capture、diagnose|检索、关联、监听、检查点、诊断包和对比|
|file、upload、download、transfer、sync、diff、archive|编辑、历史、回滚、传输、校验和归档|
|service、container、compose、k8s、helm、tunnel|状态、日志、部署、版本及端口任务|
|client、policy、approval、audit、emergency|人工注册及撤销、策略、审批、追踪、急停|
|tui、interactive、use|搜索、接管、进度、交互模式和默认目标|

简写 mssh node-a、mssh user@node-a、mssh node-a -J bastion、mssh node-a "pwd"。补全适配 zsh、bash、fish、PowerShell，候选按权限过滤。REPL 提示当前环境及目标，区分管理和远端输入。TUI 关键动作都有 CLI 等价入口。

默认人工可读。--output 支持 table、text、json、jsonl、yaml、csv、markdown、quiet。结果走 stdout，进度诊断走 stderr。非交互不等待人工，返回审批引用或错误。[退出码](error-codes.md)独立于远端命令码。

## 07b / 12a 已实现的日志监听命令

[使用和恢复步骤](../usage.md#持续监听和恢复)。`log watch status ID` 对应 Daemon 的 `stats`，`checkpoint ID --checkpoint NAME` 对应 `save_checkpoint`。也可以直接传 `stats`、`save_checkpoint` 或 `load_checkpoint`。`events ID --since-seq N --limit M` 按序号分页，`--max` 在启动时设置缓冲事件数。客户端分页游标与文件检查点独立。
