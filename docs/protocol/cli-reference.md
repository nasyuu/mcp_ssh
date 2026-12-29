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

## 14–16 已实现的变更计划与审计查询命令

- `mssh plan create --source PATH --to PATH [--recursive] [--include GLOB] --kind sync` 预览并冻结同步计划，返回计划 ID、差异和审批引用；`mssh plan show|apply|cancel ID` 与 `mssh plan list` 共用同一计划。执行前复核配置修订、策略与被冻结计划内容绑定的审批；执行与取消并发只有一个终态，过期计划返回 `PLAN_EXPIRED`，重复执行或终态冲突返回 `PLAN_CONFLICT`，他人计划返回 `PLAN_NOT_FOUND`。
- `mssh audit query` 通过 Daemon 的 `audit.query` 按 `--since`、`--until`、`--class`、`--client`、`--action`、`--host`、`--task`、`--session`、`--approval`、`--plan`、`--correlation`、`--request`、`--decision`、`--result` 过滤，并以 `--offset`、`--limit` 分页（默认 50，上限 200）。已验证人类客户端可查询授权范围内全部记录，非人类客户端只能查询自己产生的记录，筛选他人客户端直接返回 `PERMISSION_DENIED`。查询结果再次经过脱敏且不包含审计存储的序号、哈希链或文件路径；`mssh_audit` 也没有导出动作。
- 本地 `mssh audit export`/`verify` 仍是人工本机命令，不属于 `mssh_audit` 的查询能力，不能借此导出原始审计库。

## 17 已实现的主机导入与增删改命令

- `mssh host import FILE`、`mssh host add FILE`、`mssh host update FILE`、`mssh host delete NAME` 通过 Daemon 的 `host.preview`/`host.apply` 工作。第一次调用只返回差异、配置修订、预览哈希和审批提示，不写入配置。
- 带上 `--approval-id ID --hash HASH --revision REV`（地址可用 `--address URL` 显式指定或按默认规则连接）重新执行同一命令时，只应用与原预览完全一致的变化；执行前复核可信人工审批、`host.write`/`host.delete` 权限与配置修订。配置版本变化或目标主机不在托管目录中（只存在于外部配置文件）时返回 `CONFIG_CONFLICT`，不覆盖。参数非法、审批未绑定到预览或审批被拒绝时分别返回 `INVALID_ARGUMENT`、`APPROVAL_REQUIRED`、`PERMISSION_DENIED`。
- 主机文件使用严格 YAML：拒绝未知字段和多余文档。MCP 工具 `mssh_host` 的 `import`/`add`/`update`/`delete` 动作与 CLI 共用同一套预览和应用逻辑，`mssh_discover` 等只读动作保持原样。
