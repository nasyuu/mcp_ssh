---
name: mssh
description: 基础联调：通过 MSSH 的 MCP 工具连接已授权主机、执行命令、读取输出，并在需要时交回控制权。
---

# MSSH 基础操作

MSSH 通过本地 daemon 操作远程主机。所有调用都受权限模式约束；审批只能由人工操作员决定，Agent 不能自批。

## 工具

- `mssh_discover`（action=overview）：先看可用主机、工具与模式。discover 不授予任何权限。
- `mssh_connect`：打开会话（host 必填；可带 user、port、profile、name、purpose）。
- `mssh_exec`：执行命令（session_id 或 target 二选一；command 或 program 二选一），返回 task_id。
- `mssh_task`（action=status|output|wait）：用 task_id 查询状态与输出；用 cursor 增量读取。
- `mssh_session`（action=list|get|context）：查看会话与当前层级上下文。
- `mssh_handover`：需要人工介入时请求控制权移交。

## 操作规则

1. 先 discover，再 connect，再 exec；每次 exec 后必须用 mssh_task 确认最终状态，未收到完成回执前不要假定成功。
2. 命令只引用凭据名称，不传递密码或私钥。
3. 需要交互输入（如 su 密码、验证码）时调用 mssh_handover，由人工完成。
4. 输出可能被截断（meta.truncated=true），此时用 mssh_task output 分段读取。
5. 收到 APPROVAL_REQUIRED 时，等待人工审批后带 approval_id 重试；收到 PERMISSION_DENIED 时不要尝试绕过。
