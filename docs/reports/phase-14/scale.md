# 14a / 14b 续开发复测

2026-12-29，Codex 开发自测，分支 `feat/phase-01-poc`，从 a258425 至 61ed05c。macOS arm64、Go 1.27.5，临时目录和回环 SSH。未改变协议、权限和审批边界。以下通过项均待独立复验。

## 失败与复测

|Q / AT|原始观察|修复和复测|
|---|---|---|
|87、211、215|P0，源声明 6 字节却只读到 abc，返回 nil 并覆盖 original。完整分片遇到源增长也误报成功|5e08859 校验前缀后复用同一读流，改名前检查长度与 EOF。TestCopyRejectsTruncatedSource 保留原目标，TestResumeCompletePartChecksEOF 拒绝增长并复核正常摘要。仍需独立复核，长度检查无法识别等长并发替换|
|48、202、206|全量 race 中 TestExecExecutorInterruptThroughEngine 等待 10 秒超时。去除 300 ms 等待后 TestExecSignalIsForwarded 连续 3 次收到 false|1bdf04a 隔离服务器登记进程后才回复启动成功，两用例在 race 下各 20 次通过。仅涉及夹具|
|75、215|缓冲上限 16 字节仍保留单条 80 字节日志|a3d220e 丢弃超限记录并清除引用。TestOversizedEventReportsGapWithinByteLimit 核对缺口、计数及下一条恢复。限制针对缓冲的原文，未限制解析器峰值内存|

## 规模证据

- Q87、215 本地稀疏源 20,000,000,000 字节，写入四个标记，两次取消后可恢复字节数 1073741824、4294967296，临时文件未提前发布。复跑 35.53 秒，回执、源与落盘目标独立计算 SHA-256 均为 `2f2161f91b0c3d523c206fcc18c1ebc3595ca544010a2bfab8790d56efede07c`。首次外层 time -l 读取时钟参数被拒，去掉该包装后退出 0。
- Q94、215 空目标对照 10,000 个文件，逐项核对路径、大小、新增类型及无重复遗漏，1.03 秒，退出 0。未测远程同步写入。
- Q75、215 本地 100 批各 10,000 行，99 次文件替换，保留最近 64 条，游标 1,000,000，累计淘汰 999,936 条，各批尾标记一致，3.02 秒，退出 0。单个 20 GB 日志未运行，当前 Watch 对单源仍用 io.ReadAll，需先解决整源内存占用。持续 10 MB/s 输入和资源峰值未验证。
- Q213 [100 次原始采样](cli-start.csv)，构建 61ed05c，默认 go build，32,864,002 字节。每次在临时 HOME 启动 mssh version 并等待退出，预热 6.963 ms 不计，样本中位 6.543 ms、最近秩 P95 9.903 ms。未清空系统缓存，无远端网络。沙箱未提供 CPU 型号和物理内存。未校准冷启动、Daemon、MCP 或资源目标。

## 复跑

在仓库根目录执行，需允许隔离回环端口，临时盘建议预留 45 GB。测试临时目录自动清理。首次受限环境 bind 失败，允许回环后复跑。日志回归用例首次随覆盖率执行失败，修复后在 61ed05c 重新生成[覆盖率](coverage.txt)。完整覆盖率测试、race、vet、staticcheck、golangci-lint 均退出 0，goimports -l 对改动文件无输出。

```sh
go test -race ./internal/sshtest ./internal/executor -run 'TestExecSignalIsForwarded|TestExecExecutorInterruptThroughEngine' -count=20
MSSH_SCALE=1 go test -count=1 -v ./internal/transfer ./internal/mirror ./internal/logwatch -run 'TestInterruptedCopy20GB|TestCompareTenThousandFiles|TestMillionRotatedRecords'
bash scripts/coverage-lines-test.sh
bash scripts/coverage.sh
go test -race ./...
go vet ./...
staticcheck ./...
golangci-lint run
d=$(mktemp -d)
go build -o "$d/mssh" ./cmd/mssh && python3 scripts/measure-cli.py "$d/mssh"
rm -f "$d/mssh" && rmdir "$d"
```
