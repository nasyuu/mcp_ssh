# Q201 覆盖率补强报告（feature/coverage-v1）

## 1. 范围与基线

- 分支：`feature/coverage-v1`（worktree `/Users/nasyuu/Code/mcp_ssh-wt/coverage`），基于 `origin/main` `cbcddb8`（merge: remote container exec stdin support）。
- 基线口径：在临时 worktree 检出 `origin/main` `cbcddb8`，执行
  `go test -count=1 -coverprofile=/tmp/mssh-base.out -covermode=atomic ./...`，Go 语句覆盖 29696/40681 = **73.0%**。
- 补强后口径：本分支 `8ecefa4`，执行
  `go test -count=1 -coverprofile=/tmp/mssh-final2.out -covermode=atomic ./...`，exit 0，Go 语句覆盖 31950/40722 = **78.5%**（+5.5pp，多覆盖 2254 条语句；语句分母 +41 来自两处最小缺陷修复新增的判断分支）。
- 历史 Q201 记录的行覆盖估算（基线约 74.2%）未单独复测；本报告统一使用 `go tool cover` 的 Go 语句覆盖率口径。
- 全程只使用隔离夹具、`sshtest` 本地回环环境与临时目录；未连接真实主机/凭据/容器/K8s，未发外网（除分支 `git push`）。未改动产品行为，除两处由新增测试暴露的真实缺陷（见第 4 节）。未触碰共享状态文档（progress/remaining-v1/current-status/handover/traceability），只新增本报告。

## 2. 总体与分包结果

| 包 | 基线 | 补强后 | 变化 | 覆盖/语句 |
|---|---|---|---|---|
| internal/cli | 58.3% | 68.3% | +9.9pp | 2590/3793 |
| internal/files | 60.1% | 69.8% | +9.6pp | 1564/2241 |
| internal/transfer | 67.3% | 87.9% | +20.6pp | 726/826 |
| internal/logsource | 76.9% | 91.5% | +14.6pp | 1193/1304 |
| internal/logwatch | 82.9% | 89.9% | +7.0pp | 621/690 |
| internal/session | 51.9% | 86.4% | +34.5pp | 1292/1494 |
| internal/cluster | 67.7% | 89.3% | +21.7pp | 1233/1380 |
| internal/vault | 82.7% | 86.3% | +3.5pp | 730/846 |
| internal/app | 67.2% | 67.2% | 0.0pp | 3864/5752（仅缺陷修复新增分支，无新增测试） |
| internal/daemon/api | 71.7% | 77.5% | +5.8pp | 1062/1369 |
| internal/mcpserver | 80.5% | 89.0% | +8.5pp | 1052/1182 |
| cmd/mssh-acceptance | 0.0% | 78.9% | +78.9pp | 179/227 |
| internal/sshx | 81.2% | 85.2% | +4.0pp | 484/569 |
| **全仓合计** | **73.0%** | **78.5%** | **+5.5pp** | **31950/40722** |

对照 Q201 模块目标（本次已达标）：transfer 87.9% ≥85%、logsource 91.5% ≥85%、logwatch 89.9% ≥85%、sshx 85.2% ≥85%、mcpserver 89.0% ≥85%、cluster 89.3% ≥80%、container 81.3% ≥80%（未变）、policy 100%、redact 97.9%、tui 89.8%（未变）。session 86.4% 未到 90%，cli 68.3% 未到 80%，files 69.8% 未到 85%，vault 86.3% 未到 95%，其余模块见第 5 节。

## 3. 新增文件与提交

新增文件（均为独立 `*_coverage_test.go` 或独立内部测试文件，避免与实现/既有测试冲突）：

- `cmd/mssh-acceptance/coverage_main_test.go`
- `internal/cli/coverage_helpers_test.go`、`internal/cli/coverage_ops_test.go`
- `internal/cluster/coverage_test.go`
- `internal/daemon/api/coverage_files_test.go`、`internal/daemon/api/coverage_routes_test.go`
- `internal/files/coverage_helpers_test.go`、`internal/files/coverage_preview_structured_test.go`
- `internal/logsource/coverage_helpers_test.go`
- `internal/logwatch/coverage_logwatch_test.go`
- `internal/mcpserver/coverage_internal_test.go`、`internal/mcpserver/coverage_mcp_test.go`、`internal/mcpserver/coverage_mcp_files_test.go`
- `internal/session/coverage_layer_fs_test.go`、`internal/session/coverage_session_api_test.go`、`internal/session/coverage_units_test.go`
- `internal/sshx/coverage_internal_test.go`、`internal/sshx/coverage_sshx_test.go`
- `internal/transfer/coverage_archive_test.go`、`internal/transfer/coverage_copy_manager_test.go`
- `internal/vault/coverage_vault_extra_test.go`

提交列表（`origin/main..feature/coverage-v1`，共 16 个）：

| 提交 | 说明 |
|---|---|
| `2c16aa2` | test(cluster): cover describe, watch, namespace inspection and ingress trace (Q201) |
| `05813d8` | test(cli): cover k8s, helm, kustomize, tunnel, command, service, batch and workflow commands (Q201) |
| `98af5d4` | **fix(files): resolve key[index] array paths in JSON/YAML structured edits** |
| `5021031` | test(files): cover helpers, preview edges, structured deletes and array paths (Q201) |
| `d60e61c` | test(session): cover switched-layer FS, layer file edit, login files, control and store edges (Q201) |
| `2e9f898` | test(transfer): cover archive formats, extraction limits, copy resume/retry and job lifecycle (Q201) |
| `55eb8a9` | test(logsource): cover filter windows, parse fallbacks, source openers and command query path (Q201) |
| `899fcd1` | test(vault): cover FileStore Add/Remove and header validation, injected backend keychain list (Q201) |
| `7443344` | test(logwatch): cover watcher accessors, trigger reset/wait, validation and checkpoint store errors (Q201) |
| `aca6b2e` | test(mcpserver): cover log/capture/diagnose adapters, file/transfer tool branches and subscription cleanup (Q201) |
| `4a71e70` | **fix(app): move local files to a non-existent destination path** |
| `880d0b3` | test(daemon/api): cover all file.* routes against a local temp dir (Q201) |
| `45ea8d4` | test(daemon/api): cover diagnostics, capture, cluster and forward routes (Q201) |
| `82cb1cf` | test(mssh-acceptance): cover suite selection, JSON event parsing, report writers and JUnit output (Q201) |
| `2c9a331` | test(cli): cover port spec, shortcut expansion, archive lookup and render helpers (Q201) |
| `0edad00` | test(sshx): cover keepalive failure defaults, ping/DialTCP, output caps and exec input/stop edges (Q201) |
| `8ecefa4` | test: satisfy golangci-lint gofmt/revive/staticcheck on coverage tests (Q201) |

## 4. 发现并修复的缺陷

1. **structured edit 未解析数组路径 `key[index]`**（`internal/files/structured.go`，修复提交 `98af5d4`）
   - 现象：JSON/YAML structured edit 的文档注释与 `parsePath` 支持 `servers[0].host` 形式，但 JSON/YAML 的定位与删除分支只按对象键查找，数组索引路径无法定位/删除（TOML/INI/properties/env 走另一套实现不受影响）。
   - 修复：在 JSON/YAML 的通用路径解析/删除中解析 `key[index]` 段，按数组下标访问；测试覆盖设置、删除与越界错误。
2. **本地文件移动到不存在目标路径失败**（`internal/app/files.go`，修复提交 `4a71e70`）
   - 现象：`Files.Move` 对目标路径调用 `RealPath`，目标文件尚不存在时返回 NOT_FOUND，导致本地 `file.move` 到新文件名的合法场景被拒绝。
   - 修复：目标解析改为定位父目录（`RealPath(parent)`）再拼接基础名；新增 `file.*` 路由测试覆盖移动到新路径及越界拒绝。

两处修复均附带 `*_coverage_test.go` 可观察行为断言，无其他产品代码修改。

## 5. 遗留缺口

- 全仓 72 个有测试包中仍有 41 个低于 85%；低覆盖重点：`cmd/mcp-ssh`、`cmd/mssh` 各 0%（各 1 条语句，入口无测试）、`internal/scp` 25.2%、`internal/connect` 60.9%、`internal/forward` 63.7%、`internal/cred` 65.8%、`internal/app` 67.2%、`internal/daemonclient` 67.5%、`internal/daemon` 68.0%、`internal/cli` 68.3%、`internal/shellparse` 69.6%、`internal/files` 69.8%、`internal/userservice` 70.6%、`internal/sshtest` 72.4%、`internal/executor` 72.5%、`internal/daemon/api` 77.5%。
- 距模块目标的主要差距（按语句数估算）：app 到 85% 约差 1024 条、cli 到 80% 约差 443 条、files 到 85% 约差 339 条、daemon/api 到 85% 约差 103 条、session 到 90% 约差 53 条、vault 到 95% 约差 74 条；cmd 入口包、sshx 已达到 85%、vault 未达 95% 属于 95% 组。
- 未覆盖/难覆盖项（有意未强测，避免脆弱断言）：`internal/files` 的 SFTP 客户端路径（`NewSFTP` 接收具体 `*sftp.Client`，需真实 SFTP 连接或重构接缝）、`internal/vault` 的系统 keychain/GUI 交互分支、`internal/app` 的真实 PTY/交互与并发时序路径（直接单测易与既有 flaky 重叠）、`internal/connect` 的外部进程/agent 分支。
- 建议后续并行 Agent 优先：`internal/app`（体量最大）、`internal/cli`、`internal/files`、`internal/vault`（95% 组）、`internal/daemon/api`、`internal/session`（补到 90%）。

## 6. 验证记录

- 每个包补强后都运行该包 `go test ./<pkg> -count=1` 并在本地提交；新增测试均含可观察行为断言，未跳过断言或放宽既有测试。
- 最终验证（`8ecefa4`）：
  - `gofmt -l`（全部改动的 Go 文件）：空输出；
  - `go vet` 13 个改动包：通过；
  - `golangci-lint run`（13 个改动包，v2.16.0）：0 issues；
  - `go test -count=1 -coverprofile=/tmp/mssh-final2.out -covermode=atomic ./...`：exit 0（全仓通过），总覆盖 78.5%。
- 已知既有 flaky（非本次引入）：在一次中间全量运行中 `internal/event` `TestConcurrent_PublishersAndSubscribers` 失败一次（`subscriber 0: 1232 delivered + 362 dropped, want 1600; seq 1595 neither delivered nor reported dropped`）；随后最终全量运行通过。维护者记录的既有 flaky 还包括 `internal/app TestSessionAsyncRelay`、`TestSwitchedSessionEditApprovalBoundToDigest`、`internal/login TestRunSwitchesUserWithPasswordAndMFA`，本次未触发。
