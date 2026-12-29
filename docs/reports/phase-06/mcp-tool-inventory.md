# 任务 23 MCP 工具完整性核对报告（Q148–Q152、Q218）

- 分支：`feature/mcp-credential-completion`（任务 23 起点 `6a7a8b6`，提交见最终汇报）
- 范围：对照 `docs/protocol/mcp-tools.md` 首版目录（12 项核心 + 16 项扩展）核对 `internal/mcpserver` 现有工具目录、发现、参数 Schema、错误码、权限、文档与 8 个预设。
- 约束：03、04、15、16、17 的工具由其他 Agent 并行开发；本分支开发时仅核对当时注册目录，`mssh_plan`、`mssh_audit` 与 `mssh_host` 写操作当时列为“等待集成后复测”。**2026-12-29 最终集成复核更新：任务 15/16/17 已并入 main，`mssh_plan`、`mssh_audit`、`mssh_host` 的 import/add/update/delete 均已注册并验证（`TestV1CatalogEntriesMapToRegisteredTools`/`TestPresetsPublishExactBaseline` 通过），当前实际注册 24 个工具，`full` 预设 24 个、`deployment` 预设 21 个。**未修改冻结的预设与产品基线，除下文“已修复缺口”外无外部行为变化。

## 1. 结论

- 首版目录 28 个条目映射为 **23 个独立工具名**：核心 12 项含 2 组聚合（`mssh_file_read`/`mssh_file_edit` → `mssh_file`），扩展 16 项含 5 组聚合（`transfer`/`archive`/`sync` → `mssh_transfer`，`container`/`compose` → `mssh_container`，`k8s`/`helm` → `mssh_k8s`），且 `mssh_audit` 已在 final 集成中注册（早先本分支快照只注册 21 个目录工具，现已 23 个目录工具全部注册）。
- 当前实际注册 **24 个工具**：目录内 23 个 + 既有额外工具 `mssh_command`（早先本分支快照为 22，已过时）。无重复注册、无 `mssh_file_read`/`mssh_file_edit`/`mssh_archive`/`mssh_sync`/`mssh_compose`/`mssh_helm` 等重复凑数名称。
- 预设 8 个（最终集成后）：`minimal`(4)、`debug`(12，默认)、`diagnosis`(13)、`deployment`(21)、`container`(13)、`kubernetes`(14)、`full`(24)、`custom`（显式工具名单）。`full` 恰好等于全部注册工具；未发现未实现的占位工具被注册。
- 已修复 6 处缺口：`mssh_k8s` 缺 action 枚举、`mssh_transfer.plan` 缺类型、`mssh_file` 重复 `offset` 描述、`mssh_discover` 在非 full 预设下泄漏未发布工具/示例（overview、describe、search）、`mssh_log`/`mssh_capture`/`mssh_container`/`mssh_k8s` 在 MCP 层未校验未知 action（原本直接传后端）。详见第 7 节。

## 2. 首版目录 -> 实际工具映射

### 核心 12 项

| 首版条目 | 实际工具与动作 | 状态 |
|---|---|---|
| mssh_discover | `mssh_discover`：overview、describe、search | 已实现；已限定在调用者当前预设内 |
| mssh_connect | `mssh_connect`（无 action，host/profile/credential 等参数） | 已实现 |
| mssh_session | `mssh_session`：list、get、context、enter、exit、release、close | 已实现 |
| mssh_exec | `mssh_exec`（session_id/target + command 或 program+args） | 已实现 |
| mssh_task | `mssh_task`：status、output、follow、input、cancel、wait、list | 已实现 |
| mssh_terminal | `mssh_terminal`：screen、input、key、resize | 已实现 |
| mssh_log | `mssh_log`：query、watch、events、stats、stop、pause、resume、list、save_checkpoint、load_checkpoint、checkpoints、wait_trigger | 已实现；未知 action 现于 MCP 层拒绝 |
| mssh_capture | `mssh_capture`：start、mark、stop、summary、get、list、export、compare、add_events | 已实现；未知 action 现于 MCP 层拒绝 |
| mssh_file_read | 聚合到 `mssh_file`：list、stat、read、search | 已实现（文档基线声明为聚合入口） |
| mssh_file_edit | 聚合到 `mssh_file`：edit、structured_edit、delete、mkdir、move、history、restore | 已实现（同上） |
| mssh_service | `mssh_service`：list、status、logs、start、stop、restart | 已实现 |
| mssh_handover | `mssh_handover`：request、status、cancel | 已实现 |

### 扩展 16 项

| 首版条目 | 实际工具与动作 | 状态 |
|---|---|---|
| mssh_host | `mssh_host`：list、group（`action` 必填；分页/筛选由 agent 17 范围） | list/group/import/add/update/delete 均已实现并复测通过 |
| mssh_credential_list | `mssh_credential_list`（无 action；target/stage/offset/limit） | 已实现；只读元数据，锁定返回 `CREDENTIAL_LOCKED` |
| mssh_transfer | 聚合到 `mssh_transfer`：copy、copy_batch | 已实现（upload/download/resume 走现有 copy 语义，首版聚合入口已文档化） |
| mssh_archive | 聚合到 `mssh_transfer`：pack、extract | 已实现 |
| mssh_sync | 聚合到 `mssh_transfer`：sync、sync_preview、sync_execute | 已实现 |
| mssh_batch | `mssh_batch`：plan、run | 已实现 |
| mssh_workflow | `mssh_workflow`：list、plan、run | 已实现 |
| mssh_container | 聚合到 `mssh_container`：probe、containers.list、container.*（inspect/mounts.lookup/networks.list/stats/samples/processes/logs/run/create/start/stop/kill/pause/unpause/restart/rename/remove/exec/shell.open/list/info/input/handover/release/resize/close）、images.list、image.inspect、history/pull/push/tag/remove/save/load | 已实现 |
| mssh_compose | 聚合到 `mssh_container`：compose.list/validate/config/up/down/restart/stop/logs | 已实现 |
| mssh_k8s | `mssh_k8s`：probe、contexts、namespaces、get、describe、events、watch、pods、logs、exec、diagnose、inspect、trace、configmap.*、secret.metadata、apply、diff、patch、scale、restart、rollout.*、delete、wait、kustomize.build/apply/diff | 已实现；action 枚举已补全 |
| mssh_helm | 聚合到 `mssh_k8s`：helm.list/status/values/template/install/upgrade/uninstall/history/rollback | 已实现 |
| mssh_diagnose | `mssh_diagnose` | 已实现 |
| mssh_tunnel | `mssh_tunnel`：open、status、close | 已实现（缺省/status 映射保持既有测试兼容） |
| mssh_plan | `mssh_plan`：create、get、list、apply、cancel | 已实现并复测通过 |
| mssh_approval_status | `mssh_approval_status` | 已实现 |
| mssh_audit | `mssh_audit` | 已实现并复测通过 |

### 独立名称与聚合动作统计

- 核心：12 条目 -> 11 个独立工具名（`mssh_file_read`/`mssh_file_edit` 为 1 个 `mssh_file` 的聚合动作）。
- 扩展：16 条目 -> 12 个独立工具名（`transfer`/`archive`/`sync` -> `mssh_transfer`，`container`/`compose` -> `mssh_container`，`k8s`/`helm` -> `mssh_k8s`，其余 7 个条目各自独立：host、credential_list、batch、workflow、diagnose、tunnel、approval_status；`plan`/`audit` 亦已注册）。
- 合计 23 个独立名称；当前注册 23 个目录内工具 + 1 个既有额外工具 `mssh_command` = 24。

## 3. 预设核对

| 预设 | 独立工具数 | 包含 |
|---|---|---|
| minimal | 4 | Discover、Session、Task、ApprovalStatus |
| debug（默认） | 12 | Discover、Connect、Session、Exec、Task、Terminal、Handover、ApprovalStatus、Log、Capture、File、Transfer |
| diagnosis | 13 | debug + Diagnose |
| deployment | 21 | debug + Container、Cluster、Tunnel、Command、Service、Batch、Workflow、Plan、Audit |
| container | 13 | debug + Container |
| kubernetes | 14 | debug + Cluster、Tunnel |
| full | 24 | 全部注册工具 |
| custom | 调用者显式名单 | 必须非空、均为已知工具、不得重复 |

核对测试 `TestPresetsPublishExactBaseline` 逐项固定上述集合、无未知/重复、严格包含关系，以及 `ValidateToolSelection` 对 custom 空/未知/重复、非 custom 携带 names 的拒绝。

**待主控确认的基线差异（本次未改预设）**：`debug` 的 12 项按冻结的 `Presets()` 实现为上述集合，与首版 `docs/protocol/mcp-tools.md` 核心条目（file_read/file_edit 聚合后 11 个独立名）并非一一对应：当前 debug 含扩展聚合 `mssh_transfer` 与 `mssh_approval_status`，不含 `mssh_service`/`mssh_diagnose`。是否调整 debug 需要主控确认，避免改变已发布默认行为。

## 4. 发现能力（Q152）

- `overview`：`tools` 严格等于调用者当前预设发布的工具清单；`examples` 只引用当前已发布工具（如 minimal 下不再示例 `mssh_exec`），且保持非空。
- `search`：只检索当前预设已发布工具；minimal 下搜索 `workflow` 返回空，full 下可检索到 `mssh_workflow`。
- `describe`：只描述当前预设已发布工具；未发布/未知名称返回 `NOT_FOUND` 且 `isError=true`；已发布工具返回的名称与 `input_schema`（含 `additionalProperties:false`）与注册 Schema 一致。
- 权限：发现的只是能力说明，不含凭据或授权数据；未授权功能不会因 discover 解锁；资源读取在每次读取时由 daemon 重新授权（已有 `internal/mcpserver/features_test.go:207` 撤销后拒绝的测试）。

## 5. 参数 Schema 核对（Q153）

新增 `TestCatalogSchemasAreStrict` 对全部注册工具断言：

- 严格 object Schema：`additionalProperties:false`，`properties` 非空，`required` 均为已声明属性且无重复。
- 每个属性有非空 `description` 与 `type`（仅 `mssh_file.value` 为约定的任意 JSON 结构化编辑值，允许无 type）；数组带 `items`；`enum` 为非空、无重复的字符串数组。
- 带 `action` 的工具必须声明 action 枚举且 action 必填。带 action 属性的工具已全部有枚举（修复 `mssh_k8s` 后）。
- 外部契约测试 `TestActionToolsRejectUnknownAction` 对 17 个 action 工具发送 `{"action":"__unknown_action__"}`：全部返回稳定错误码 `INVALID_ARGUMENT`、`isError=true`、且未调用后端。

## 6. 错误码、权限与输出模式

- 稳定错误码：`internal/mcpserver/server_test.go:454 TestErrorEnvelopeCarriesStableCodes` 验证 `PERMISSION_DENIED` 等稳定错误码、`isError` 与 `retryable`；本次新增测试验证未知 action 为 `INVALID_ARGUMENT`、未发布工具 describe 为 `NOT_FOUND`。
- 权限：`internal/mcpserver/server_test.go` 的 `PERMISSION_DENIED` 用例、`internal/mcpserver/inventory_test.go` 的 `TestHostInventory`（分页/分组筛选/拒绝非法参数与凭据字段）与 `TestCredentialMetadataTool`（target/stage 过滤、拒绝 secret 字段、锁定时 `CREDENTIAL_LOCKED` 且 data 为空）、`cluster_test.go` 与 `containers_test.go` 的权限拒绝用例、`features_test.go:527` 的 HTTP 未认证拒绝用例保持通过；MCP 身份始终 `Human=false`，不暴露凭据写接口（daemon `humanOnly` 路由拒绝非人工调用）。
- 输出模式（Q155/Q218）：默认 `compact`（顶层删除空 list/空 object/null 字段）；`summary` 生成短文本摘要；`normal`/`verbose` 保留完整 JSON；`structuredContent` 与文本同时给出。`TestDetailLevelsShapeTheText` 覆盖 compact/summary/normal 的文本形态。

### Q218 预设/上下文消耗测量（本机 2026-12-29，`tools/list` 输出 JSON 字节数）

| 预设 | 工具数 | tools/list Schema 字节 |
|---|---|---|
| minimal | 4 | 4558 |
| debug | 12 | 25295 |
| diagnosis | 13 | 26738 |
| deployment | 21 | （历史快照为 19 工具/47174 字节，最终集成后未重测） |
| container | 13 | 32180 |
| kubernetes | 14 | 35014 |
| full | 24 | （历史快照为 22 工具/50418 字节，最终集成后未重测） |

测量方式：为每个预设启动进程内 MCP 服务（内存传输、假后端），调用 `tools/list` 并序列化 `tools` 数组。结果说明：minimal 约为 debug 的 18%、full 的 9% 上下文开销。调用次数对比未形成自动化基准，本次仅核对各预设工具集合与调用路径，属未验证项，建议后续在独立基准任务中量化。

## 7. 本次修复的缺口与变更文件

均为 `internal/mcpserver` 内增量修改，接口与向后兼容：

- `internal/mcpserver/cluster.go`：`mssh_k8s` 的 `action` 增加完整枚举（与 `internal/app/cluster.go` 的 `clusterAction`/`Execute` 支持动作一致）；`toolCluster` 在空值校验后拒绝未知 action（`INVALID_ARGUMENT`）。
- `internal/mcpserver/diagnostics.go`：`toolLog`、`toolCapture` 拒绝未知 action（`INVALID_ARGUMENT`）。
- `internal/mcpserver/containers.go`：`toolContainer` 拒绝未知 action（`INVALID_ARGUMENT`）。
- `internal/mcpserver/transfer.go`：`plan` 属性补 `"type":"object"`。
- `internal/mcpserver/files.go`：删除重复的 `offset` 属性声明，合并描述（`list` 分页偏移与 `read` 字节偏移）。
- `internal/mcpserver/server.go`：`overview`/`describe`/`search` 按调用者预设过滤；新增 `actionAllowed`、`containsTool`、`describeTool`、`searchCatalog`；删除不再使用的 `sortedToolNames`。
- 新增测试：`internal/mcpserver/catalog_inventory_test.go`（首版目录映射、Schema 严格性、预设精确集合与选择校验）、`internal/mcpserver/catalog_contract_test.go`（发现范围与未知 action 拒绝）。
- 文档：新增本报告。`docs/protocol/mcp-tools.md` 保持为冻结草案未修改；`docs/reports/phase-06/` 目录首次创建。

## 8. 失败复现与回归命令

修前失败复现（`internal/mcpserver`）：

```
go test ./internal/mcpserver/ -run 'TestDiscoverPublishesOnlyPresetTools|TestActionToolsRejectUnknownAction|TestV1Catalog|TestCatalogSchemas|TestPresetsPublishExactBaseline'
```

修复前输出（节选）：

```
catalog entry mssh_k8s: tool mssh_k8s has no action enum
tool mssh_k8s: action property must have an enum
tool mssh_transfer: property plan has no type
search without query = [22 tools], want published tools [mssh_approval_status mssh_discover mssh_session mssh_task]
mssh_log accepted unknown action: {OK:true Error:<nil> Data:{"cursor":1} Meta:map[action:__unknown_action__]}
```

修复后执行的检查与结果：

| 命令 | 结果 |
|---|---|
| `go test ./internal/mcpserver/` | ok（全包通过） |
| `go test -race ./internal/mcpserver/` | ok |
| `go vet ./internal/mcpserver/` | 通过 |
| `staticcheck ./internal/mcpserver/` | 通过 |
| `golangci-lint run ./internal/mcpserver/...` | 0 issues |

证据文件：`internal/mcpserver/catalog_inventory_test.go`、`internal/mcpserver/catalog_contract_test.go`、既有 `server_test.go`/`inventory_test.go`/`features_test.go`/`cluster_test.go`/`containers_test.go`。

## 9. 未完成/未验证与后续

1. `mssh_plan`、`mssh_audit`：已在最终集成中注册并纳入 `deployment`/`full` 预设，`TestV1CatalogEntriesMapToRegisteredTools`/`TestPresetsPublishExactBaseline` 通过。
2. `mssh_host` 的 import/add/update/delete：属于任务 17，已合并并复测通过（见 `docs/reports/phase-14/change-plan-mcp.md`）。
3. `mssh_command`：既有额外工具，不在首版 28 条目目录中；本次保留并纳入部署预设与 full、Schema/action/预设测试，是否继续保留或补入目录文档待主控确认。
4. `debug` 预设 12 项与首版核心候选的差异见第 3 节，未改动冻结基线，待主控确认。
5. Q218 的调用次数/端到端上下文消耗对比未做自动化基准，仅有上表工具清单字节数为证。
6. 跨平台与真实宿主未涉及：本任务只运行隔离夹具与假后端。
