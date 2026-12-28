# 架构总览

一个 Go 程序按启动参数进入不同模式。用户数据目录各有一个受保护的 Daemon。MCP 进程可重启，终端只归 Daemon 持有。安装、初始化、帮助和服务生命周期管理允许本地完成。

```mermaid
flowchart TD
    UI[CLI / TUI / REPL] --> I[本地 IPC]
    A[Agent] --> M[stdio 或可选 HTTP]
    M --> I
    I --> C[认证客户端与解析目标]
    C --> P{有效权限}
    P -->|拒绝| D[拒绝并记录]
    P -->|询问| H[可信人工审批]
    H -->|复核授权| P
    P -->|允许| T[任务引擎]
    T --> S[连接与会话]
    T --> B[文件 日志 服务 集群]
    B --> S
    B --> R[原生接口适配器]
    T --> E[事件与结果投影]
    T --> L[独立审计存储]
    D --> L
```

## 设计索引

- 资源归属、用户身份和任务生命周期见[领域模型](domain-model.md)、[会话](session-model.md)、[任务](task-engine.md)。
- 新增模块先读[模块职责](module-boundaries.md)。授权、持久化、可信输入见[权限模型](security-model.md)和[数据](data-storage.md)。
- 外部调用见 [MCP](../protocol/mcp-tools.md)、[CLI](../protocol/cli-reference.md) 和 [IPC](../protocol/ipc-protocol.md)。通知与错误见[事件](../protocol/events.md)和[错误码](../protocol/error-codes.md)。
- 取舍见[决策记录](../adr/README.md)，未定部分见[待验证项](../project/open-questions.md)。
