# 当前状态

Phase 01（技术原型与基础测试环境）已完成开发与自测，工作包 01a/01b 标记"待验收"，见 [Phase 01 自测报告](../reports/phase-01/README.md)与证据表 `docs/reports/phase-01/poc-evidence.tsv`。十项 POC 在本机隔离 SSH 夹具上全部通过；Windows/Linux 运行时、真实系统钥匙串为 NOT VERIFIED。

Phase 02（02a–02d）与 Phase 03（03a–03c）已完成开发与自测并标记"待验收"（提交 dc2c4b9、7617f5d、ca73731、7a7d482、a33e7e0）：配置加载/热加载/Schema、错误码、CLI 骨架、Daemon 与 IPC、策略引擎与审批队列、SQLite 存储、审计与事件总线、主机登记、凭据绑定与锁定、共享连接用例与连接池。

**Phase 06（MCP 核心工具及 Agent 接入）已完成 06a、06b、06c 并标记"待验收"**（提交 4a19c63、3c34fcc、9499313、72aff97）：`internal/wire` + `internal/mcpserver`（8 核心工具、8 预设、strict schema、统一结果/错误码信封）、`internal/daemon/api`（daemon 业务 API：会话/终端租约/任务/交接/事件/审批/daemon 控制）、`internal/daemonclient`（持久注册凭据、稳定错误映射）、`internal/mcpconfig`（7 客户端配置生成）、`internal/skills`（6 个内置 Skills）、`internal/doctor` 与 CLI `daemon run/status/unlock/lock/stop`、`mcp serve/config`、`doctor`。06c 已补充 Tasks 扩展协商（tasks/get、list、cancel、result）、Resources（mssh://hosts、sessions、tasks output，每读复核）、事件订阅推送与任务等待进度通知、可选 Streamable HTTP（默认关闭，Bearer 令牌，非回环需 TLS，仅 /mcp）。**下一步 Phase 07（日志、Capture、故障诊断）**。Phase 05 任务引擎、执行器、交接、历史与审批门全部落地。开发按 [autonomous-development.md](autonomous-development.md) 持续推进到 Phase 14；进展只在[任务进度](../tasks/progress.md)维护，交接见[交接单](handover.md)。分支 `feat/phase-01-poc` 尚未合并到 `main`。
