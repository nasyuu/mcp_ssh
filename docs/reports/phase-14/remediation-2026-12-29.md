# 独立验收缺陷修复与 Q201 覆盖率补强报告（2026-12-29 主控集成）

- 基线：独立验收固定候选 `cbcddb8`，结论见 [独立验收报告](independent-acceptance-cbcddb8.md)（NOT READY）。
- 集成状态：main 已合入 defect-fixes、全部覆盖率分支与直传/收尾功能；最终代码提交 `b9a963e`（本报告随文档提交，文档提交不影响测试结果）。
- 原则：开发自测记录证据，标「待验收」；14d 最终签收仍由独立验收 Agent 复跑确认。未验证项不记 PASS。

## 1. 缺陷 D1–D6 处理结果

| 编号 | 问题 | 处理 | 证据 |
|---|---|---|---|
| D1 P1 | 总体覆盖率 73.0% / 估算行 74.6%，10 个模块低于目标 | 并行补测 internal/app、cli、files、session、vault、approval、transfer、logsource、logwatch、sshx、cluster 及全部低覆盖中间包；最终全仓语句覆盖率 **89.7%**（36965/41229），估算行覆盖率 **90.4%**（40130/44407）；模块目标：approval 99.0、vault 96.3、session 90.6、task 91+、config 91.0、files 90.5、transfer 87.8、logsource 91.5、logwatch 90.0、sshx 85.2、mcp/mcpserver 89+、cli 89.4、cluster 89.3、container 81.3（≥80 目标）、TUI 89.5（≥70 目标） | `go test -count=1 -p 1 -coverprofile=/tmp/full_final.cov ./...` exit 0，73 个有测试包全部 ok；`go tool cover -func` total 89.7%；`scripts/coverage-lines.awk` 估算行 90.4%；app 单独在最终 main 复跑 85.2%；各 Agent 报告见 `docs/reports/phase-14/coverage-*.md` |
| D2 P2 | 负载下登录/身份探针间歇失败（fail-closed） | 根因为 macOS bash 3.2 作业控制打印 `sh: child setpgid ... Operation not permitted` 混入身份探针输出；`termx` 新增 `RunOptions.StripProbeNoise`，`login` 身份探测与 `Session.verify`、`RunFileProbe` 显式启用去噪，普通命令输出保持原样；已由 defect-fixes 修复并合入 main | `internal/termx/probe_noise_test.go`、`internal/login`、`internal/session`、`internal/app` 测试通过；`docs/reports/phase-14/defect-fixes.md` |
| D3 P2 | 负载下会话层绑定/租约/文件校验间歇误拒（fail-closed） | 同 D2 根因（层文件探针输出被 setpgid 噪声污染）；去噪后 `TestSwitchedSessionEditApprovalBoundToDigest`、`TestSwitchedSessionTransferAsyncCleanup` 等恢复稳定；合并后 `internal/app` 测试全绿 | `docs/reports/phase-14/defect-fixes.md`；主控合并后 `go test -count=1 -coverprofile=... ./internal/app` exit 0 |
| D4 P2 | 取消异步上传后残留 `.mssh-part-*` | defect-fixes 复核产品清理逻辑无缺口，根因是测试在 `cancel` 后未等状态落定即在固定延迟内检查；修复测试竞态，负载下 `-count=40` 通过 | `internal/app` 相关用例；`docs/reports/phase-14/defect-fixes.md` |
| D5 P3 | `internal/event` 并发测试记账/时序 | 修复 `internal/event/concurrent_test.go`：`waitForAccounting` 只统计真实事件，`KindGap` 不计入已送达/等待条件，保留丢事件检测 | `go test ./internal/event` 通过；`docs/reports/phase-14/defect-fixes.md` |
| D6 P3 | 追踪表/phase-06 报告计数陈旧 | 更新 `docs/reports/phase-06/mcp-tool-inventory.md` 与 `docs/requirements/traceability.md` Q150：最终注册 24 个工具（23 个目录独立名 + 既有额外 `mssh_command`），`full`=24、`deployment`=21，`mssh_plan`/`mssh_audit`/`mssh_host` 写操作已注册并复测；保留历史快照说明 | 本提交；`TestV1CatalogEntriesMapToRegisteredTools`/`TestPresetsPublishExactBaseline` 通过 |

覆盖率过程中附带发现并单独提交的真实缺陷（均先有失败测试后最小修复）：

- `internal/files`：结构化 `key[index]` 数组路径解析修复；`internal/app` `Files.Move` 目标不存在分支修复。
- `internal/app`：`helm.install` 调用修正；默认 `mkdir` 模式 0644→0755；`redactAnyMap` 递归处理 `[]map[string]any`。
- `internal/app/services.go`：Kubernetes `status`/`restart` 未写入 workload kind/name 修复。
- `internal/shellparse`：`sgdisk` 误判、`bash --norc/-noprofile`/`sh --posix` 布尔长选项吞 `-c` 风险漏判、`-o/-O` 提前退出漏扫 `-c` 修复。
- 覆盖率补测分支：`feature/coverage-v1`、`feature/cov-cli`、`feature/cov-cli2`、`feature/cov-files`、`feature/cov-vault-session`、`feature/cov-app`、`feature/cov-app2`、`feature/cov-lowpkgs`、`feature/cov-mid1`、`feature/cov-mid2`，均已合并 main；各分支报告见 `docs/reports/phase-14/coverage-*.md`。

## 2. 最终验证（main b9a963e 及之前代码提交）

- `go test -count=1 -p 1 -coverprofile=/tmp/full_final.cov ./...`：exit 0；73 个有测试包全部 ok；语句覆盖率 89.7%（36965/41229，含最终 app 补测后约 89.66%）；估算行 90.4%（40130/44407）。
- `go test -count=1 -coverprofile=/tmp/app_latest.cov ./internal/app`（最终 main）：exit 0，85.2%（5161/6055）。
- `gofmt -l .`：无输出；`go vet ./...`：无输出；`golangci-lint run`：0 issues（已清理 `internal/app/hostchange.go` 既有的 `unparam` 告警）。
- 合并各 Agent 分支后主控复跑：`internal/termx`、`internal/login`、`internal/session`、`internal/app`、`internal/event` 通过（app 整包在并发 Agent 负载下此前出现过一次 D2 残余身份探针失败，单独及后续整包复跑通过，最终验证见上）。

## 3. 仍未验证 / 遗留

- Q212 连续 72 小时稳定性、Q213–Q215 资源/并发/大数据规模验证、Q216–Q218 六客户端原生互操作与 ≥50 条模型评测：仍 NOT VERIFIED（无环境/模型夹具），不能计 PASS。
- 真实 Linux/Windows 运行与用户服务注册、系统钥匙串授权弹窗、真实容器/K8s 集群、真实远端 sshd AllowAgentForwarding/跨主机断线、正式签名私钥与在线发布服务器：NOT VERIFIED。
- 并发负载下 D2/D3 的独立复现实验：defect-fixes 与覆盖率 Agent 报告主因 setpgid 噪声已修复；极端叠加负载下仍观察到一次身份探针完成失败（隔离/后续复跑通过）。最终候选需 QA 在相同负载条件下复跑确认。
- 独立验收结论：原报告仅针对 `cbcddb8`，最终候选 `b9a963e` 尚未由独立验收 Agent 复验签收 → 14d 仍为「待独立验收」。

## 4. 复跑命令

```sh
make check
go test -count=1 -p 1 -coverprofile=/tmp/full_final.cov ./...
go tool cover -func=/tmp/full_final.cov | tail -1
# 估算行覆盖（profile 需 atomic；set profile 可先替换首行 mode）
sed '1s/^mode: set$/mode: atomic/' /tmp/full_final.cov > /tmp/full_final_atomic.cov
LC_ALL=C awk -f scripts/coverage-lines.awk /tmp/full_final_atomic.cov
make acceptance
```
