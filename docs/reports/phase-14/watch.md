# 日志监听开发复测

2026-12-29，Codex 开发自测，待独立验收。分支 `feat/phase-01-poc`，从 1548e20 至 d5c8d8e。macOS arm64、Go 1.27.5，临时文件和回环 SSH，未使用真实主机。原始缺项见[前轮记录](scale.md)。

## 缺陷和结果

|Q / AT|原始失败|修复和复测|
|---|---|---|
|65、66、67、75|原实现一次读完整份日志。跨段用例第一次读到 16,386 行，后台分段初版则停在 16,383 行等待定时器。恢复后新到的堆栈续行曾被当成新事件|8d24c05 按文件偏移分段，保留跨段事件边界，后台只追赶有积压的源。TestFileWindowRestoresAtEventBoundary 验证恢复后三行堆栈只出现一次，半行补齐后行号正确。TestAppendDoesNotEmitContinuationAsNewEvent 核对 CRLF 续行。TestBackgroundDrainsBacklogBeforeNextTick 核对 20,000 条。TestRangeFailurePreservesCheckpointAndRetries 核对短读、重连、清空和缺口|
|65、75、215|P1，回环文件第 8,192 条后停止更新，8 轮无错误提示，尾标记丢失|8d24c05 用带引号的临时路径测试 SSH 分块，TestRemoteWatchBeyondExecLimit 到达 9,001，保留最后三条及正确尾标记|
|66、161|CLI 的 status 传给后端被拒，检查点名称与游标参数未注册|4e67404，TestWatchCommands 覆盖别名、检查点、非法名称拒绝、分页。MCP 沿用已有动作和 Schema|
|124、219|P0，隔离测试中，策略已拒绝的客户端仍能查看和控制已有 Watch，命名检查点列表可见。不同目标的同名检查点可被载入和覆盖|f8ba50d，绑定已解析主机，逐操作复核 log.read 并走审计，列表过滤。TestWatchRechecksRegisteredHost 验证拒绝组与正常人工操作。TestCheckpointRejectsDifferentWatchTarget 验证跨目标拒绝且原文件不变。仅为开发复测，须独立复核|

## 规模和背压

- Q215 单文件实际写入 20,000,000,000 字节，JSONL 每行 20,000 字节，100 万条逐条核对序号及行号。在偏移 10,000,640,000 处重建 Watch 并恢复内存检查点。4,808 次手动轮询，解析阶段 28.25 秒，含生成和清理 31.52 秒。每 50 轮采样一次 Go HeapAlloc，采样最大 24,530,856 字节，未测进程 RSS 峰值。百万条轮转另跑通过，耗时 2.83 秒。
- Q215 以 10 MB/s 为目标，每 100 ms 写入 1 MB，100 MB 用时 10.004 秒。累计 5,000 条，采样最大滞后 50 条，保留 32 条共 639,968 字节，按上限淘汰 4,968 条并报告游标缺口。
- Q214，d5c8d8e 并发运行 20 个独立本地 Watch，开启 race，共输入 100 MB，10.019 秒。逐路核对游标 5,000、保留 100 条的来源和连续序号、淘汰 4,900 条、无异常缺口、已停止。采样最大滞后 50 条。未测远端 20 路、混合压力和连续 72 小时。

## 重放

从仓库根目录执行。临时盘预留约 22 GB，测试结束自动清理。常规测试跳过大数据，必须单独设置 MSSH_SCALE。下列检查均退出 0，定向竞态三轮通过，最后增加的并发测试另跑 race 和包级静态检查。全量覆盖率和 race 对应 f8ba50d，d5c8d8e 只新增测试。

```sh
MSSH_SCALE=1 go test -count=1 -timeout 15m -v ./internal/logwatch -run 'TestWatchInput10MBps|TestSingleFile20GB|TestMillionRotatedRecords'
MSSH_SCALE=1 go test -race -count=1 -v ./internal/logwatch -run '^TestTwentyConcurrentWatches$'
go test -race -count=3 ./internal/app ./internal/logwatch ./internal/cli -run 'TestWatchRechecksRegisteredHost|TestCheckpointRejectsDifferentWatchTarget|TestRemoteWatchBeyondExecLimit|TestWatchCommands|TestBackgroundDrainsBacklog|TestFileWindow|TestAppendDoesNot|TestRangeFailure'
bash scripts/coverage.sh
go test -race ./...
go vet ./...
staticcheck ./...
golangci-lint run
```

## 限制与兼容性

普通文件按 4 MiB 和 16,384 行限制单段。远端依赖 stat 与 dd，能力不足、短读和超窗单行报错，不推进失败段。压缩、非文件、缺少分段能力的自定义读取器和一次性查询仍走原路径。轮转与截断按文件身份、大小及最多前 512 字节识别，无法识别所有同前缀原地改写。解析器原有单行截断限制仍适用。

检查点增加可选格式及上一条事件的长度和行数，兼容旧文件。旧检查点缺少回读信息，首次恢复时可能无法判别迟到的续行。命名检查点按主机名隔离，恢复时应选相同日志源。新检查对既有命令生效，不提升原有权限。后台监听生命周期与配置热更新后的目标变更仍需单独复验。
