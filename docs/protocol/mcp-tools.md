# MCP V1 工具契约草案

实际使用以运行时 `mssh_discover describe` 返回的 Schema 为准；Agent 的完整操作流程、聚合工具映射和校验过的示例见 [内置 mssh Skill](../../internal/skills/mssh/SKILL.md)。本页目录包含设计阶段的聚合能力名称，并非全部独立注册名。当前 `full` 为 24 个工具。`mssh_log` 的 `sources`、`triggers` 与 `mssh_capture`/`mssh_diagnose` 的 `sources` 为对象数组，不是字符串数组。

默认启动 mssh mcp serve --preset debug。stdio 只写协议。协商客户端支持的协议和扩展，不支持 Tasks 时仍能按 task_id 轮询。Streamable HTTP 默认关闭，启用默认回环，网络启用前独立认证、加密与访问范围。管理操作不在远程接口暴露。

## 工具目录

以下名为候选基线。动作示意覆盖领域入口，最终 Schema 由实现者在 06a 固化，扩展随各模块交付。只注册可用工具。预设 minimal、debug、diagnosis、deployment、container、kubernetes、full、custom 与授权分别生效。未授权功能不得通过 discover 解锁。清单稳定排序，客户端不支持更新通知时重新发现。

|组|工具|请求重点|返回重点|
|---|---|---|---|
|核心|mssh_discover|overview、describe、search|授权资源、能力及限制|
|核心|mssh_connect|host、profile、credential 引用|session_id、已验证层级或待人工|
|核心|mssh_session|list、context、enter、exit、release|身份、能力及控制状态|
|核心|mssh_exec|session_id 或 target，command 或 program+args|task_id、状态与输出|
|核心|mssh_task|status、output、follow、cancel|游标、进度和远端状态|
|核心|mssh_terminal|screen、input、key、resize|屏幕、租约冲突或等待|
|核心|mssh_log|query、watch、stats、checkpoint、trace|来源、缺口和游标|
|核心|mssh_capture|start、mark、stop、summary、export|capture_id、窗口与证据|
|核心|mssh_file_read|list、read、stat、search|版本、区间和内容|
|核心|mssh_file_edit|preview、apply、history、rollback|diff、plan_id、冲突或回滚结果|
|核心|mssh_service|status、logs、restart|实际目标及结果|
|核心|mssh_handover|request、status、cancel|接管请求号及脱敏交接摘要|
|扩展|mssh_host|list、group、import、add、update、delete|已授权主机及分组；管理动作先返回差异与审批提示，带 approval_id 时复核审批、策略、配置版本后应用，冲突不覆盖；支持 name、group、offset、limit、host、hosts、approval_id|
|扩展|mssh_credential_list|target、stage、offset、limit|只读授权引用元数据，锁定时拒绝|
|扩展|mssh_transfer|upload、download、copy、resume|任务、进度及校验|
|扩展|mssh_archive|list、create、extract|归档清单及目标|
|扩展|mssh_sync|diff、preview、apply|变更计划及统计|
|扩展|mssh_batch|targets、strategy、operation|父任务与逐目标结果|
|扩展|mssh_workflow|template、version、params|步骤状态和回滚|
|扩展|mssh_container|list、inspect、exec、stats、生命周期及镜像|运行时、容器和能力|
|扩展|mssh_compose|项目、服务、动作|项目状态及任务|
|扩展|mssh_k8s|集群、命名空间、资源、动作|UID、选择范围、查询或变更计划|
|扩展|mssh_helm|release、namespace、动作|版本和部署任务|
|扩展|mssh_diagnose|scope、checks|证据、候选原因及未检项|
|扩展|mssh_tunnel|open、status、close|授权端点、任务及期限|
|扩展|mssh_plan|create、get、list、apply、cancel；kind=sync|冻结范围、差异、审批引用与单一终态|
|扩展|mssh_approval_status|approval_id|只查询处理结果|
|扩展|mssh_command|name、host、params、approval_id|执行已配置的快捷命令|
|扩展|mssh_audit|since、until、class、host、task_id、session_id、approval_id、plan_id、correlation_id、offset、limit|授权范围内的脱敏分页记录；从不返回序号、哈希、文件路径或导出格式|

## 参数与兼容

- 参数默认拒绝未知字段，动作使用枚举及分支校验。exec 的 command 和 program 互斥，session_id 与显式目标不得产生歧义。不得传密码。写请求带幂等键，终端输入带当前租约。调用者声明的 actor 无授权效力。
- 默认 compact，另有 summary、normal、verbose。大结果先返回限制、truncated、游标或受控引用，未知总数省略。structuredContent 匹配 outputSchema，content 同时提供兼容的 JSON 文本。执行错误 isError 为 true，协议层错误按协商版本处理。
- 示例为业务载荷，省略协议外壳。等待结束时仍在执行的请求返回已受理状态。ok 表示本次调用是否受理或查询成功，任务结论看 status 与 remote_state。

```json
{"name":"mssh_exec","arguments":{"session_id":"s1","command":"pwd","mode":"auto","timeout_seconds":30}}
```
```json
{"ok":true,"data":{"id":"t1","status":"running","remote_state":"running"},"meta":{"task_id":"t1","status":"running","remote_state":"running"}}
```
```json
{"name":"mssh_task","arguments":{"action":"output","task_id":"t1","cursor":128}}
```
```json
{"ok":false,"error":{"code":"PERMISSION_DENIED","retryable":false,"approval_available":false}}
```

当前已实现 3 类 Resources：`mssh://hosts`、`mssh://sessions/{session_id}`、`mssh://tasks/{task_id}/output`（每读重新授权并提供等价 Tool）。设计草案中提及的 `mssh://captures/{id}/summary`、`mssh://plans/{id}/diff`、`mssh://services/{name}` 尚未作为 MCP Resource 模板注册（请使用对应 `mssh_capture`、`mssh_plan`、`mssh_service` 工具）。事件断开后按[游标续读](events.md)。错误映射见[错误码](error-codes.md)。

## 配套交付

客户端配置生成覆盖 Codex、Claude Code、Claude Desktop、Cursor、VS Code、通用 JSON 和内部 Agent。默认预览，显式合并，保留原配置。提供 mssh、mssh-debug、mssh-log-analysis、mssh-deployment、mssh-k8s-diagnosis、mssh-environment-check 六套通用 Skills。每套附触发条件、所需工具、拒绝或降级条件及一个可复现示例。

## 06c 已实现的扩展与资源

- **Tasks 扩展协商**：`initialize` 的 `capabilities.experimental.tasks` 公布 `list`、`cancel` 与 `requests.tools.call`。支持扩展的客户端可使用自定义 JSON-RPC 方法：`tasks/get`（`{"taskId"}` → `{"task": {...}}`，状态映射为 `working`/`input_required`/`completed`/`failed`/`cancelled`）、`tasks/list`（`{"cursor","limit"}` → `{"tasks":[...],"nextCursor"}`，按创建时间分页）、`tasks/cancel`（中断运行中的任务）、`tasks/result`（仅终态任务返回 `{"task":...,"output":{"taskId","output","cursor","truncated","done"}}`）。不支持扩展的客户端继续用 `mssh_task` 按 task_id 轮询，行为不变。
- **Resources**（每次读取都由 daemon 按调用者身份重新授权，等价 Tool 保留）：`mssh://hosts`（授权主机元数据）、`mssh://sessions/{session_id}`（会话状态与控制权）、`mssh://tasks/{task_id}/output`（最近 200 行脱敏输出）。订阅资源后，适配器按事件游标轮询 `events` 并推送 `notifications/resources/updated`；事件推送只是加速，客户端仍可用游标接口兜底续读。
- **进度通知**：`mssh_task` 的 `wait` 在请求携带 `progressToken` 时按秒分片等待并发送 `notifications/progress`（进度值为已等待秒数、总值为超时秒数），最终结果仍以工具返回为准。
- **可选 Streamable HTTP**：默认关闭。`mssh mcp serve --http-addr 127.0.0.1:PORT` 显式开启（`--http-token` 指定 Bearer 令牌，缺省随机生成并输出到 stderr；`--http-cert`/`--http-key` 用于 TLS）。非回环地址必须配置 TLS，否则启动失败；只暴露 `/mcp` 一个路由，其它路径 404；HTTP 会话使用非人工的 MCP 客户端身份，不暴露 daemon 管理方法、凭据接口或人工审批决定入口（审批仍由本机操作者处理，Agent 只能查询状态）。

## mssh_log 监听与恢复

使用 `action=watch` 创建，`events` 传 `watch_id`、`since_seq` 和 `limit`。查询进度使用 `stats`，操作命名检查点使用 `save_checkpoint`、`load_checkpoint` 和 `checkpoints`。读写检查点时需要 `watch_id` 和 `checkpoint`。对已有监听器的操作根据实际目标重新检查 `log.read`，请求中的 host 不能替换已绑定的目标。协议字段沿用现有 Schema。
