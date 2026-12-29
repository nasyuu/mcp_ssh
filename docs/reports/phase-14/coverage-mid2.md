# Q201 覆盖率补强报告（feature/cov-mid2）

## 1. 范围与基线

- 分支：`feature/cov-mid2`（worktree `/Users/nasyuu/Code/mcp_ssh-wt/cov-mid2`），自 `git@github.com:nasyuu/mcp_ssh.git` 最新 `main` 提交 `24f1d30` 切出。
- 范围：`internal/inspect`、`internal/render`、`internal/migrate`、`internal/filex`、`internal/mirror`、`internal/changeplan`、`internal/workflow`、`internal/diagnosis`、`internal/skills`、`internal/rsync`、`internal/share`、`internal/doctor`、`internal/termx`、`internal/output` 及 `cmd/...` 下全部 4 个命令包。
- 基线口径：在临时 worktree 检出 `24f1d30` 后执行
  `go test -count=1 -cover ./internal/inspect ./internal/render ./internal/migrate ./internal/filex ./internal/mirror ./internal/changeplan ./internal/workflow ./internal/diagnosis ./internal/skills ./internal/rsync ./internal/share ./internal/doctor ./internal/termx ./internal/output ./cmd/...`。
  `cmd/mssh`、`cmd/mcp-ssh` 在该基线没有测试文件（0.0%）。`internal/termx` 实测基线为 81.8%（任务分派信息中的约 84.8% 为近似值，以本表实测为准）；其余包与派发基线数字一致。
- 最终口径：本分支执行
  `go test -count=1 -coverprofile=/tmp/mid2.cov ./internal/inspect ./internal/render ./internal/migrate ./internal/filex ./internal/mirror ./internal/changeplan ./internal/workflow ./internal/diagnosis ./internal/skills ./internal/rsync ./internal/share ./internal/doctor ./internal/termx ./internal/output ./cmd/...`，exit 0，18 个包全绿。
- 测试只使用 `t.TempDir`、子进程夹具、内存/回环依赖与临时目录；未连接真实主机/凭据/容器/K8s，未新增外部资料。未改动任何既有测试文件与产品代码，仅新增独立测试文件与本报告。

## 2. 分包基线/最终覆盖率

| 包 | 基线 | 最终 | 变化 | 最终覆盖/语句 |
|---|---|---|---|---|
| internal/inspect | 76.7% | 97.9% | +21.2pp | 382/390 |
| internal/render | 77.2% | 95.8% | +18.6pp | 227/237 |
| internal/migrate | 77.4% | 87.8% | +10.4pp | 101/115 |
| internal/filex | 79.7% | 91.3% | +11.6pp | 63/69 |
| internal/mirror | 79.7% | 91.0% | +11.3pp | 161/177 |
| internal/changeplan | 80.1% | 90.8% | +10.7pp | 178/196 |
| internal/workflow | 82.4% | 85.5% | +3.1pp | 413/483 |
| internal/diagnosis | 84.2% | 91.6% | +7.4pp | 470/513 |
| internal/skills | 84.2% | 89.5% | +5.3pp | 34/38 |
| internal/rsync | 84.5% | 88.8% | +4.3pp | 183/206 |
| internal/share | 84.5% | 85.8% | +1.3pp | 272/317 |
| internal/doctor | 84.8% | 86.2% | +1.4pp | 119/138 |
| internal/termx | 81.8% | 85.1% | +3.3pp | 481/565 |
| internal/output | 84.9% | 85.1% | +0.2pp | 773/908 |
| cmd/mssh | 0.0% | 100.0% | +100.0pp | 1/1 |
| cmd/mcp-ssh | 0.0% | 100.0% | +100.0pp | 1/1 |
| cmd/mssh-acceptance | 78.9% | 94.7% | +15.8pp | 215/227 |
| cmd/mssh-release | 81.9% | 88.0% | +6.1pp | 146/166 |
| **本任务包合计** | — | **88.9%** | — | **4220/4747** |

上述 18 个包均达到 Q201 的 85% 语句覆盖线；其中 `internal/termx` 单包复跑为 85.5%（多包并行运行时观测到 85.1%），`internal/share`（85.8%）、`internal/output`（85.1%）、`internal/workflow`（85.5%）余量较薄。

## 3. 新增测试文件与覆盖点

新增 18 个独立测试文件，全部测试名以 `TestCovMid2` 开头，未改动既有测试与产品代码：

| 文件 | 主要覆盖点 |
|---|---|
| `internal/inspect/coverage_inspect_parsers_test.go` | 内存/服务/uptime/CPU/磁盘/进程/端口解析器与 collect 探针错误边界（7 个测试） |
| `internal/render/coverage_render_cell_test.go` | 各类单元格渲染、行 Map/键处理、编码错误路径（3 个测试） |
| `internal/migrate/coverage_migrate_errors_test.go` | 迁移预览错误路径、配置版本递增边界（2 个测试） |
| `internal/filex/coverage_filex_errors_test.go` | 文件通道关闭/身份校验、远端操作错误分支（2 个测试） |
| `internal/mirror/coverage_mirror_branches_test.go` | 比对错误、辅助函数、符号链接跟随分支（3 个测试） |
| `internal/changeplan/coverage_changeplan_lifecycle_test.go` | 默认值、完成/收尾边界（2 个测试） |
| `internal/workflow/coverage_workflow_validate_test.go` | 工作流校验边界（1 个测试） |
| `internal/diagnosis/coverage_diagnosis_helpers_test.go` | 字符串化、整数格式化与小工具函数（3 个测试） |
| `internal/skills/coverage_skills_install_errors_test.go` | 技能安装失败/校验错误路径（1 个测试） |
| `internal/rsync/coverage_rsync_branches_test.go` | 同变更检测、重复/失败解析、带 stdin 的本地 runner（3 个测试） |
| `internal/share/coverage_share_export_validate_test.go` | 分享导出校验分支（1 个测试） |
| `internal/doctor/coverage_doctor_config_test.go` | 配置错误与凭据检查失败路径（1 个测试） |
| `internal/termx/coverage_termx_noise_test.go` | 子进程 setpgid 噪声过滤的边界（含 CRLF、无换行尾、非匹配）（1 个测试） |
| `internal/output/coverage_output_spool_validate_test.go` | 输出 spool 校验分支（1 个测试） |
| `cmd/mssh/coverage_mssh_main_test.go` | 子进程以 `version` 参数调用 `main()`，验证进程正常退出码 0 与覆盖率采集（1 个测试） |
| `cmd/mcp-ssh/coverage_mcpssh_main_test.go` | 同上（1 个测试） |
| `cmd/mssh-acceptance/coverage_msshacceptance_main_test.go` | 进程内调用 `main()`（假 `go` 脚本输出 test2json、临时输出目录，断言三份报告生成与 Summary）；子进程测试非法 suite 退出码 2（2 个测试） |
| `cmd/mssh-release/coverage_msshrelease_main_test.go` | 进程内调用 `main()` 执行 `keygen` 并断言临时目录生成密钥；子进程覆盖无参数 usage 错误与未知子命令退出码 1（3 个测试） |

`cmd/mssh`、`cmd/mcp-ssh` 入口 `main()` 通过子进程 helper（环境变量标记）调用 `main()` 并以 `version` 子命令正常退出，覆盖入口语句且避免在测试进程内 `os.Exit`。`cmd/mssh-acceptance` 的正常路径在进程内调用 `main()`（成功路径返回后继续收集覆盖率，避免子进程覆盖数据丢失），错误路径仍以子进程断言退出码。

## 4. 缺陷记录

本次补测未发现需要修改产品代码的真实缺陷，因此无 `fix(...)` 提交；所有改动均为新增测试与本报告。

## 5. 验证记录

- 测试：上述最终口径命令 exit 0，18 个包全绿，覆盖率见第 2 节；`/tmp/mid2.cov` 已生成。
- 格式：对全部 18 个新增文件执行 `gofmt -l`，无输出。
- 静态检查：`go vet`（18 个包）通过；`staticcheck`（18 个包）通过；`golangci-lint run`（18 个包，`.golangci.yml`）输出 `0 issues.`。
- 稳定性说明：多包并行执行时 `internal/termx` 的既有 `TestPOC03_MultiLevelLogin` 曾出现一次 `sh: child setpgid ... Operation not permitted` 失败，单包复跑与后续两次全量复跑均通过，判定为既有进程组/时序环境波动，与本次新增的纯字符串过滤测试无关。`internal/termx` 覆盖率在多包并行下观测为 85.1%，单包为 85.5%，均不低于 85%。

## 6. 剩余缺口

- 本任务范围内 18 个包全部达到 85% 语句覆盖率，无低于 85% 的包。
- 余量较薄的包（termx 85.1%、output 85.1%、workflow 85.5%、share 85.8%、doctor 86.2%）贴近阈值，后续若新增分支可能回落；`internal/output` 仍有 135 条未覆盖语句（主要在既有 I/O 与格式分支），`internal/termx` 仍有 84 条未覆盖，若需更高安全边际可继续补测。
- `cmd/mssh-acceptance` 的 94.7% 与 `cmd/mssh-release` 的 88.0% 仍有余下错误分支（如报告写文件失败、`sign/verify/manifest/sbom` 子命令失败路径）未覆盖，但已超过 85% 目标。
- 本次未修改共享状态文档（progress/remaining/traceability/current-status/handover）。
