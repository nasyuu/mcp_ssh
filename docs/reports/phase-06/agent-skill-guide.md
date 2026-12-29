# Agent 使用 Skill 与 Schema 契约复核

- 日期：2026-12-30；基线：main `10a97db`（原 D16 验收修复工作树保留）；工作包 12b/06a/13a，AT-160、AT-153、AT-171。只修改内置 Skills、相关入口文档、诊断工具 Schema 及契约测试；不改授权判断、实际远端业务行为或工具预设。
- 入口：[`internal/skills/mssh/SKILL.md`](../../../internal/skills/mssh/SKILL.md)。单文件自包含，因为现有安装器只写 SKILL.md；仍保持 6 套内置技能，五个专题 Skill 更新过时指引。24 个注册工具、24 条 JSONL 示例、流程、错误及控制权说明；不复制完整 Schema，要求运行时 describe。`README.md`、`docs/usage.md` 和 MCP 契约页增加指引。

## 验收证据

环境 darwin/arm64，Go 1.27.5，GOCACHE 为独立临时目录，GOPROXY=off。只使用 in-process/mock 与临时安装，不接入实际主机或改动用户客户端目录。

|Q/AT|步骤|结果|
|---|---|---|
|Q153|`go test -count=1 -v ./internal/mcpserver -run '^TestBundledAgentSkillExamplesMatchToolSchema$'`|初次 FAIL：日志 query/watch、Capture、Diagnose 的对象数组被 Schema 声明为字符串数组；修复后 24 条示例 PASS|
|Q153|`go test -count=1 -v ./internal/mcpserver -run 'TestV1CatalogEntriesMapToRegisteredTools|TestCatalogSchemasAreStrict|TestPresetsPublishExactBaseline|TestCoverageLogToolActions|TestCoverageCaptureToolActions|TestCoverageDiagnoseToolMapping'`|全部 PASS|
|Q160/Q171|`go test -count=1 ./internal/skills`、`go test -count=1 ./internal/cli -run '^TestMCPSkillsCLI$'`|PASS（六套 frontmatter、读取、安装、幂等覆盖、CLI）|
|Q160/Q171|`go build -o "$tmp/mssh" ./cmd/mssh`，`"$tmp/mssh" mcp skills list`、`"$tmp/mssh" mcp skills install --dir "$tmp/skills"`，逐个 `cmp`|PASS，六套安装后的内容与源码逐字节相同；未安装到用户真实目录|
|Q153/Q160|`go test -race -count=1 ./internal/skills ./internal/mcpserver -run 'TestShipsSixSkillsWithFrontMatter|TestInstallWritesOnlyChangedFiles|TestBundledAgentSkillExamplesMatchToolSchema|TestCoverageLogToolActions|TestCoverageCaptureToolActions|TestCoverageDiagnoseToolMapping'`|两个包 PASS|
|Q153/Q160|`go vet ./internal/skills ./internal/mcpserver ./internal/cli`、`golangci-lint run ./internal/mcpserver ./internal/skills`、`git diff --check`|PASS，lint 0 issues；新 Go 文件 gofmt|
|Q160|独立 Skill 格式校验|外部 quick_validate 缺 PyYAML 未运行；以 Ruby YAML 解析六套 frontmatter 检查 name/description、Go 安装测试替代，均 PASS|

## Schema 问题（开发修复待独立验收）

`SchemaBuilder.Prop` 将普通 array 的 items 默认设为 string，但 `mssh_log.sources/triggers`、`mssh_capture.sources`、`mssh_diagnose.sources` 的实际解码是结构体切片。严格客户端可能在调用前拒绝合法对象数组，或诱导 Agent 传入后端不接受的字符串。修正四处 items 类型为 object；没有扩展动作、授权、目标、后端接受的数据或输入字段，不改变 ADR-0013工具分组。保留红绿测试 `TestBundledAgentSkillExamplesMatchToolSchema`，直接从内嵌 Markdown 解析示例并用真正的注册 Schema 校验，不会执行远端请求。

## 限制与交接

- 24 个示例由实际 Schema 校验，非真实环境 E2E、模型选工具准确率或全部参数分支验证；Q216–Q218 不因此签收。另发现 Capture 的 `add_events` 虽已列入动作枚举，但 MCP 未发布后端需要的 events 参数，主 Skill 明确不假定事件已加入；后续单独补接口契约和联调测试，不在本次文档任务扩大功能范围。
- 现有 `dist/rc-10a97db` 含之前版本，不能作为新 Skill/Schema 样本，需从当前源码重新构建才会内嵌本轮内容。暂未重新发行；未推送或覆盖客户端目录。修复与文档待独立验收。
