# 本地 IPC 协议说明

Unix Domain Socket（Linux/macOS，`0700` 目录 + `0600` socket，peercred UID 校验）或 Windows Named Pipe（`D:P(A;;GA;;;SY)(A;;GA;;;<userSID>)` 安全描述符 + `GetNamedPipeServerProcessId` / Token SID 校验，默认管道名由 `dataDir` SHA-256 派生）。进程启动竞争通过单实例文件锁解决（Unix `flock` / Windows `LockFileEx`）。HTTP（可选 Streamable HTTP）不得代理此管理接口。

## 连接与鉴权

1. 客户端发送 `Hello{protocol, client_version, client_id, token}`。
   - `client_id` 为空且 `token` 为空时进入未认证控制通道，仅允许 `ping` 与 `client.register`（拒绝重复活跃 `name`）。
   - 其他请求必须携带注册返回的 `client_id` 与 64 位十六进制随机 `token`（服务端仅存 SHA-256）。
2. 人工身份绑定（`SEC-5`）：`cli`/`tui`/`repl` 客户端本身不构成人工证明；`humanOnly: true` 路由及 `handover.request(mode=force)` 由 `daemon.Options.VerifyHuman` 逐请求触发系统操作员确认（macOS `osascript`、Linux `pkexec`、Windows `CredUI`；其他平台默认拒绝），并绑定到当前请求上下文。

## 关键路由与权限边界

| 类别 | 方法 | 权限 |
|---|---|---|
| 基础/状态 | `ping`、`daemon.status` | 已认证客户端（`ping` 可走控制通道） |
| 客户端管理 | `client.register`（控制通道）、`client.list`、`client.revoke`、`client.pause`、`client.resume` | `list`/`revoke`/`pause`/`resume` 均为 `humanOnly` |
| 守护进程控制 | `daemon.stop`、`daemon.lock`、`daemon.unlock`、`daemon.emergency_stop`、`daemon.resume` | 均为 `humanOnly` |
| 审批 | `approval.request`、`approval.cancel`、`approval.list`、`approval.get`、`approval.wait`、`approval.consume` | 非人工仅限自身请求（`Requester == client.ID` 或 `Name`） |
| 审批决策 | `approval.decide`、`approval.revoke` | `humanOnly`，且禁止自批 |
| 凭据管理 | `credential.list`（仅元数据）、`credential.add/rotate/delete/backend` | 写与 `backend` 为 `humanOnly` |
| 事件流 | `events`（按游标分页） | 非人工仅返回自身关联的客户端/会话/任务事件 |
| 业务域 | `session.*`、`terminal.*`、`task.*`、`file.*`、`transfer.*`、`plan.*`、`log.*`、`capture.*`、`diagnose.*`、`container.*`、`cluster.*`、`forward.*`、`command.*`、`service.*`、`batch.*`、`workflow.*`、`audit.*`、`host.*` | 逐请求经策略引擎、租约与归属校验 |

## 故障与恢复

- 帧响应先完整写出后再异步触发 `daemon.stop` 关闭连接（`Request.AfterResponse`）。
- handler 层使用 `recover()` 隔离单个请求 panic，返回 `INTERNAL_ERROR` 且不拖垮 daemon。
- 客户端断开仅自动暂停该客户端并释放对应会话/租约观察，不隐式重放远端操作；重连后需按 `task_id` 与事件游标续读。
- 错误码见 [错误码文档](error-codes.md)，事件流语义见 [事件文档](events.md)。

> 注：Windows 命名管道 ACL（`REL-1` 修复后）、默认管道名（`REL-2`）及 Linux/Windows 桌面操作员确认（`VerifyHuman`）仍需在真实目标操作系统复跑验证。
