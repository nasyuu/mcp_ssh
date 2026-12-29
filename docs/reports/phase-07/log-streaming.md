# Phase 07 日志流式读取专项报告（任务 21、22）

- 负责人：Agent 5（日志处理）
- 分支：`feature/log-streaming`，起点 `2df1fa1`
- 任务：21 压缩日志有界读取（Q58、Q75）；22 一次性大日志查询（Q63、Q75）
- 状态：开发者自测通过，待独立验收

## 1. 已完成行为

### 1.1 任务 21：压缩日志有界读取（提交 `f4b6722`）

- `internal/logsource/archive.go` 新增 `ReadArchiveRange`：对 `.gz` 归档按需有界解压，读取上限 `MaxRangeBytes`（4 MiB），读取完成后用额外 1 字节探测与 trailer 校验识别损坏/截断归档；不是全量解压后切片。
- `internal/logsource/archive_command.go` 为远端压缩源生成有界管线：`<tool> -dc -- <path> | tail -c +<off+1> | head -c <size>`，并对短读执行 `<tool> -t -- <path>` 完整性校验；命令参数经 `ShellQuote` 转义。
- `internal/logsource/parse.go` 增加 `MaxLineBytes`（1 MiB）与 `MaxRangeBytes` 常量；行读取改为有界缓冲，单行超限时保留前缀并置 `Event.Truncated`，事件解析与 JSONL/多行堆栈路径均传播截断标记。
- `internal/logwatch/archive.go` 与 `logwatch.go` 让压缩归档复用已有 Watch 窗口、多行事件与检查点语义：轮转/inode 变化、归档重写、损坏归档失败时保持旧检查点；恢复后从解压后字节偏移续读，事件去重不重复投递。已有非压缩 Watch 行为不变。
- `internal/app/diagnostics.go` 的远端日志读取接入有界归档范围读取，并保留命令源的既有输出上限与错误语义。

### 1.2 任务 22：一次性大日志查询

- 新增 `logsource.QueryLogs(ctx, reader, sources, filter, opts)`：
  - `Mode`：`event`（默认，保留多行事件完整 Raw/Lines）或 `line`（按物理行展平后逐行过滤）。
  - `Context` / `Before` / `After`：每个匹配项的上下文事件或物理行，源边界之间不串上下文。
  - `PageSize` + `Cursor`：按“已交付匹配项”分页，上下文不计入游标，页间无遗漏；大日志按 4 MiB / 16384 行窗口读取，跨窗口事件通过回退重读保持完整，不重复计数。
  - 尾部限制：`Filter.Last` 与旧 `MaxEvents` 保持取尾部语义；分页与尾部可组合（先取最后 N 个再分页）。`MaxEvents` 与 `PageSize` 同时设置会被拒绝。
  - 明确截断：结果尚有更多页、字节预算截断、尾部因旧 `MaxEvents` 丢弃头部、fallback 读取超限、单行被解析器截断时，均返回 `Truncated=true`；可续读时返回 `HasMore=true` 与 `NextCursor`。
  - 上限：默认分页/非尾查询最多 1000 个匹配（防止无界返回）；`MaxEvents`/`PageSize`/`Last` 上限 100000；默认输出文本预算 8 MiB，调用方可指定至 64 MiB；上下文上限 1000；非法参数、负值、未知 mode 返回错误。
  - 取消/超时：每个窗口和每个事件前检查 `ctx`，返回 `context.Canceled` / `context.DeadlineExceeded`。
- `internal/app/log_query.go`：
  - 复用 `remoteOpener`（Stat/ReadRange/ReadArchiveRange）读取远端文件与压缩归档；命令/系统等非文件源走 Open，并保持执行输出上限。
  - 查询结果返回前递归脱敏：`Raw`、`Message`、`File`、`Lines[].Raw/Message/File` 以及 `Fields`（嵌套 map/slice/string）中的凭据；敏感字段名（password/secret/token/api_key/authorization/cookie/credential/private_key 等）直接替换为 `[REDACTED]`。
  - `Diagnose` 复用同一有界引擎，新增 `truncated` 字段显式报告截断，不再静默忽略。
- 接口增量（向后兼容）：
  - `wire.LogQueryRequest` 新增 `mode`、`context`、`before`、`after`、`page_size`、`cursor`、`max_bytes`。
  - `wire.LogQueryResult` 新增 `next_cursor`、`has_more`。
  - `wire.DiagnoseResult` 新增 `truncated`。
  - CLI `log query` 新增 `--mode`、`--context`、`--before`、`--after`、`--page-size`、`--cursor`、`--max-bytes`；文本输出在 stderr 打印截断提示与 `next_cursor`，JSON 输出包含新字段。
  - MCP `log` 工具 schema 与 `query` 参数透传新字段，并在 `_meta` 返回 `truncated`、`has_more`、`next_cursor`。
- 默认行为变化提示：未传 `max_events`/`last` 的 `LogQuery` 现在最多返回 1000 个匹配并显式 `truncated/has_more`；原先行为是无界返回。此为任务 22 要求的有界查询，需在验收中确认。

## 2. 失败复现与修复记录

1. 任务 21 先添加 `internal/logsource/archive_test.go`、`archive_command_test.go`、`logwatch/archive_window_test.go`，在实现前运行：
   - `go test ./internal/logsource/ -run TestFileOpenerReadArchiveRange -count=1`：因 `ReadArchiveRange` 未实现而编译失败。
   - `go test ./internal/logwatch/ -run TestCompressedWindow -count=1`：`TestCompressedWindowRestoresAtEventBoundary` 首个窗口 `Offset=180248 Lines=16386 Events=16384`（多计 1 行/2 事件），`TestCompressedWindowEmitsAllSegmentsOnce` 出现首行重复 3 次。修复后通过。
2. 任务 22 新增 `query_test.go` 后首轮运行：
   - `TestQuerySurfacesParserTruncation` 失败：事件已标记 `Truncated` 但 `QueryResult.Truncated=false`。修复为将事件级截断传播到结果级。
   - 测试也暴露并修正了分页末页游标、`Filter.Last` 不算截断的断言、压缩全量查询过滤组合（测试夹具问题）等差异；最终回归全部通过。
3. 全仓 `go test ./...` 中 `internal/login` 的 `TestRunSwitchesUserWithPasswordAndMFA` 一次失败（`termx: command completion could not be established`）；单独复跑 `go test ./internal/login/ -run TestRunSwitchesUserWithPasswordAndMFA -count=1` 通过（0.97s），确认为偶发时序失败，与本任务改动无关。

## 3. 验证命令与结果

环境：macOS arm64，Go 1.27.5，staticcheck 与 golangci-lint 已安装。

```bash
go test ./internal/logsource/ ./internal/app/ ./internal/wire/ ./internal/cli/ ./internal/mcpserver/ -count=1
go test -race ./internal/logsource/ ./internal/app/ ./internal/cli/ ./internal/mcpserver/ -run 'TestQuery|TestRedactQuery|TestClassifyQuery|TestLog|TestDiagnostic' -count=1
go vet ./internal/logsource/ ./internal/app/ ./internal/wire/ ./internal/cli/ ./internal/mcpserver/
staticcheck ./internal/logsource/ ./internal/app/ ./internal/wire/ ./internal/cli/ ./internal/mcpserver/
golangci-lint run ./internal/logsource/ ./internal/app/ ./internal/wire/ ./internal/cli/ ./internal/mcpserver/
go test ./...
go vet ./...
```

结果：

- logsource、wire（无测试文件）、cli、mcpserver 测试通过；app 全包测试通过（27.6s）。
- 相关包 `-race` 通过；`go vet ./...` 无输出；staticcheck 无输出；golangci-lint `0 issues`。
- 全仓 `go test ./...` 仅 `internal/login` 的 MFA 用例失败（见上），其余包通过；`go vet ./...` 通过。

### 性能/内存数据（合成数据，Apple M5 arm64）

```bash
go test ./internal/logsource/ -run '^$' -bench 'BenchmarkQuery' -benchmem -count=1
```

- 样本：20000 行合成文本（每 200 行含一个 `needle`），约 0.6 MiB 未压缩；压缩基准使用同一内容的 gzip。
- `BenchmarkQueryCompressedWindows`：约 13.3 ms/op，26.9 MB/op，115078 allocs/op（PageSize=50，取首 50 个匹配，仍需扫描至第 100 个匹配以确认 HasMore）。
- `BenchmarkQueryLinePages`：约 15.0 ms/op，29.9 MB/op，155857 allocs/op（line 模式 PageSize=50）。
- 说明：每页查询都会从头按窗口重扫文件，内存受窗口/输出预算约束但时间随文件大小增长；后续可增加按 cursor 的索引/缓存优化，当前以有界和正确性优先。

## 4. 未完成/未验证项

- `TestRunSwitchesUserWithPasswordAndMFA` 全仓运行偶发失败，单独复跑通过，未证明是本任务回归（本任务未改 login/termx）。
- 未接入真实 SSH 主机或真实日志/压缩归档（按约束仅使用合成样本与隔离夹具）；远端 `remoteOpener` 的 Stat/ReadRange/ReadArchiveRange 已有既有测试覆盖，但本次新增查询路径的 app 级端到端测试仅覆盖了脱敏与错误分类单测，远端完整 CLI→daemon→SSH 链路待独立验收。
- `diagnose` 新增 `truncated` 字段仅通过编译与全包测试，未新增专门端到端测试。
- 远端写入推送未成功（缺 GitHub HTTPS 凭据），`feature/log-streaming` 需由主控在有凭据环境推送并核对远端提交号。

## 5. 共享文件建议行（供主控合并）

- `docs/tasks/progress.md` 任务 21：开发者自测通过，待验收；证据 `docs/reports/phase-07/log-streaming.md`；提交 `f4b6722`。
- `docs/tasks/progress.md` 任务 22：开发者自测通过，待验收；证据同上；提交见 `git log feature/log-streaming`。
- 验收矩阵/追踪表：Q58、Q75 增加“压缩归档有界读取与检查点恢复”证据；Q63、Q75 增加“逐行/逐事件过滤、上下文、分页、尾部限制、显式截断、取消/超时、脱敏”证据。
- 注意默认 `LogQuery` 无 `max_events`/`last` 时改为默认最多 1000 条且显式截断，请产品/验收确认。
