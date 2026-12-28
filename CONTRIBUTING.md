# 协作与开发

在 main 上保留可审查的基线。按任务建 feat/、fix/、test/ 或 docs/ 分支，提交用 Conventional Commits，如 test(session): verify stale lease rejection。提交说明带任务和 Q 编号。公开许可证与远程仓库未指定。

## 开发循环

- 环境先核 Go、Git 和当前目标架构。Go 版本由后续 go.mod 固定。可选 VS Code Go、YAML 和 Mermaid。调试用 dlv，格式和检查使用 gofmt、goimports、go vet、staticcheck、golangci-lint。版本在选型验证后固定。
- 先从公开接口重现一个失败行为，完成一条路径再重构。外部依赖用隔离环境替换，测试实际行为。检查资源释放、取消传播、并发访问、错误链及日志脱敏。探索性原型保留假设与失败样例。
- Go 模块落地后运行 go test ./...、go vet ./... 和支持平台的 go test -race ./...。Phase 02 补齐 build、test、test-integration、lint、coverage、check、release 和对应 Windows 入口，支持离线依赖镜像。变更协议时对照客户端契约，变更存储时验证旧快照。
- 可用时按任务选 Matt Pocock 的 research、domain-modeling、codebase-design、prototype、tdd、diagnosing-bugs、code-review、writing-for-agents、pr。产品运行不要求开发者安装这些技能。
- 评审覆盖正常、拒绝、取消、恢复、资源泄漏及文档同步。记录测试环境和依赖版本。交付规则见[任务说明](docs/tasks/README.md)。
