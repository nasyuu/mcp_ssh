2026-12-30 仓库收尾：人工使用手册 `docs/usage.md` 已更新；Q168/Q171 注册配置与发行包文档补强待验收；同级 Git 工作树清理仅预览，保留独立审计副本并提供安全归档脚本。详见[仓库收尾核查](../reports/phase-14/repository-cleanup.md)。
2026-12-30 Agent 使用 Skill：源文件 `internal/skills/mssh/SKILL.md`，当前工作树已实现并自测 Q160/Q153/Q171；恢复工作时优先独立复核示例契约、安装及原生客户端。旧 dist 不含新 Skill/Schema，需重构建。[Agent Skill 复核](../reports/phase-06/agent-skill-guide.md)。
2026-12-30 最终合并验收接续：基线 `10a97db`（main，开工工作树干净），产品代码与 `3497bad` 相同。D16 红绿回归已完成；在允许隔离回环/IPC 的环境复跑 `go test -count=1 ./...`、`go test -race -count=1 ./...`、覆盖率及 `make acceptance`，见 [最终合并复验](../reports/phase-14/final-merge-10a97db.md)。本次不覆盖历史独立签收结论；正式发布门槛仍待补齐。
2026-12-30 03:45 主控 lead：Phase 14d 已在最终候选 3497bad 通过独立验收并签收（隔离夹具范围），QA 报告与证据已合并推送（main 7f0dd3e + 文档提交）。静态 6 项全过、全仓 go test 73 包 ok、race×3 0 DATA RACE、make acceptance 9/9 PASS（5097：5078 过/0 败/19 跳）、Q201 89.6%/90.3%（sshx 87.8%/87.9%）、Q150 PASS、D1–D15 全部关闭。Q218 与真实 Keychain/Windows/Linux/容器/K8s/远端矩阵/72h 等环境项保持 NOT VERIFIED，正式全环境发布需另行补验或接受残余风险。
2026-12-30 03:20 主控 lead：QA 报 D15 daemon.stop 响应竞态（handleStop 在响应写出前触发 shutdown 关闭 session）。已修复并推送 main a76a9f5：IPC Request.AfterResponse 回调在响应帧写出后执行，handleStop 回调内异步 shutdown；新增 IPC 回归测试。D15 定向 `-race -count=500` cli 用例 ok 45.599s；ipc/daemon/cli -race 与 affected lint 通过。待 qa-verifier 以 main a76a9f5 复验并签收；D13 sshx 87.8%、D14 静态已通过。
2026-12-30 02:40 主控 lead：QA 报 D14（golangci-lint 9 条问题，含 codex closeout 合入引入项）。已修复并推送 main 1b627d0；`golangci-lint run ./...` 0 issues，受影响包 go test/go vet 通过。待 qa-verifier 按当前 main 1b627d0 复验全部门禁后签收；D13 sshx 覆盖率 87.8% 已定点通过。
2026-12-30 02:35 主控 lead：QA 复验 2ea374e 仅阻断 D13（sshx 覆盖率 83.6%/83.7% <85%）。已补强 sshx 测试并推送 main 095c308（`go test -count=1 -coverprofile=/tmp/sshx_new.cov ./internal/sshx` 语句 87.8%，`go test -race ./internal/sshx` 通过，vet/staticcheck/gofmt 通过），并入 QA 报告（48be464）。待 qa-verifier 复验 Q201/全仓 race/acceptance 后签收；Q218 及真实环境项保持 NOT VERIFIED。
2026-12-30 01:45 主控 lead：在 D9 复核期间修复新暴露的时序缺陷并推送 main：D10 login 提示判定（563b909）、D11 sshx exec 信号门控（c36fd10）、D12 sshx.Dial 连接生命周期与请求 ctx 解耦（26ae22f）。本地定向：sshx/connect 包通过，6×20 次 `-race TestBatchAndWorkflowAPIRoutes` 全过（修复前 3/6 进程失败）。下一步：qa-verifier 在 `26ae22f` 复验全仓 go test/race、D10/D11/D12 定向与 make acceptance 后签收；Q218 及真实环境项保持 NOT VERIFIED。
# 开发交接单
2026-12-30 02:30 合入与统一验收：`fix/codex-v1-closeout`（17 提交）已无冲突变基到 `2ea374e`（含 D10–D12）并 Fast-forward 合入 `main`（`01a11d3`）。`gofmt -l internal cmd` 无输出、`go vet ./...` exit 0、`go test -race -count=1 ./...` exit 0（73 包 ok，0 DATA RACE）、`make acceptance` exit 0（9/9 套件 PASS：5076 套件累计通过、0 失败、19 跳过；证据 `docs/reports/phase-14/acceptance/`）。Q212/Q216–Q218、真实 Linux/Windows/钥匙串/容器/K8s/签名私钥与在线发布仍保持 `NOT VERIFIED`；未做远端推送。
2026-12-30 01:20 主控 lead：QA b6d133b 复验（报告已合并 03fc36b）唯一阻断 D9 为测试代码数据竞争，已修复并推送 main 2e41494：`coverage_cli2_daemon_test.go` 用 mutex 保护轮询 buffer；`go test -race -count=1 ./...` exit 0（73 包 ok），D9 定向 -race -count=10 与 cli 整包 -race 通过。其余验收均通过（9/9 套件、5036 用例、Q201 PASS、D1–D8 关闭）。下一步：qa-verifier 复核 D9/全仓 -race 并签收；Q218 与真实平台/集群/Keychain/72h 继续 NOT VERIFIED。
2026-12-30 00:30 主控 lead：已合并 QA 48fbf74 独立验收报告（feature/qa-final bdab934），并修复其阻断项 D7/D2/D8（提交 6cd2a42、39d0ec2；见 [后续修复报告](../reports/phase-14/remediation-48fbf74-followup.md)）。全仓 go test exit 0（73 ok）、make acceptance 9/9 PASS、全仓静态检查 0 issues、D7 CLI -count=300 与 D8 login/app 负载复跑通过。main 已推送；下一步请 qa-verifier 对当前 main 独立复验 D7/D2/D8 与统一验收后签收；Q201 待独立复验（语句 89.7%/估算行 90.4%），Q218/真实平台/集群/Keychain/72h 继续 NOT VERIFIED。
2026-12-29 23:25 主控 lead 收尾：已合并并推送 D1–D6 修复与全部覆盖率分支（cov-app/cov-app2/cov-cli/cov-cli2/cov-files/cov-vault-session/cov-lowpkgs/cov-mid1/cov-mid2），main b9a963e（+文档提交）。全仓测试 exit 0，语句覆盖 89.7%、估算行 90.4%，app 85.2%，模块目标达标；gofmt/vet 0 输出、golangci-lint 0 issues；Q201 待验收；14d 待独立验收 Agent 对最终 main 复验（含负载下 D2/D3、D4 清理、make acceptance 与 Q218 NOT VERIFIED 项），报告见 ../reports/phase-14/remediation-2026-12-29.md。下一项：独立验收复验并签收；未验证平台/集群/模型项保持 NOT VERIFIED。
2026-12-29 22:37 主控 lead：main 已合并 feature/coverage-v1（17 提交，全仓覆盖率 73.0%→78.5%，修复 files key[index] 数组路径与 app Files.Move 两缺陷）、session-files 最终 991f661（termx 在任意位置过滤 bash setpgid 噪声，回退 job control 夹具改动）、transfer-protocols 65eb539（12 直传）。独立验收固定候选 cbcddb8 报告已入库。在途：defect-fixes（D4 upload 清理、D5 event 测试、D2/D3 负载复核）、cov-app/cov-cli/cov-files/cov-vault-session/cov-lowpkgs（Q201 剩余包覆盖率）。共享表下次由主控汇总。
2026-12-29 主控 lead 接手：已完成并集成剩余计划 08.3e、08.3f、09、10、11、13、14、15、16、17、18、19、20、21、22、23、24（合并提交见 main 历史，逐项证据见 [剩余计划](../plans/remaining-v1.md#开发复测)）。12（另授权远端直传）与 08 收尾、Q201 覆盖率补强在途；独立验收 Agent 对固定候选复验并输出独立验收报告。主控统一维护 progress/remaining/traceability/current-status/handover/CHANGELOG；下一项接手请先核对远端 main 最新提交与独立验收缺陷清单，不要重复领取已合并任务。

新会话可直接复制 [Agent 接手提示词](agent-prompts.md)。先核对最新进度，再按单 Agent、主控、专项开发或独立验收的职责接手。

Codex 从 5a6f702 完成补缺 08.3d（08b，Q90、Q96），待独立验收。MCP 文件读取传递会话与审批 ID，单文件复制支持两端会话。 下一项为 08.3e 切层后有界编辑。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 5faf76f 完成补缺 08.3c（08b，Q90、Q96），待独立验收。CLI 文件、上传下载和双端复制支持显式会话参数。 下一项为 08.3d MCP 会话文件参数。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 5052438 完成补缺 08.3b（08b，Q90、Q96），待独立验收。切换用户后可显式核对当前身份、审批并预览 256 KiB 以内的常规文件。 下一项为 08.3c 客户端文件会话参数。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 14ca1ae 完成补缺 08.3a（08b，Q90、Q96），待独立验收。终端内部文件探测响应与实时订阅、终端回放隔离。 下一项为 08.3b 切层后有界预览。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 fe0c517 完成补缺 08.2h（08b，Q90、Q96），待独立验收。会话文件操作记录身份变化，作业在重连或切层后失效。 下一项为 08.3 切换用户后的会话文件访问。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 8494a0d 完成补缺 08.2g（08b，Q90、Q96），待独立验收。取消会话作业时按原租约清理专属部分文件，失权时保留并提示。 下一项为 08.2h 跨主机联验与并发验证。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 68b9834 完成补缺 08.2g1（08b，Q33、Q34、Q88），待独立验收。传输作业查询和控制限原注册客户端。 下一项为 08.2g 取消清理。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 de560c3 完成补缺 08.2f（08b，Q90、Q96），待独立验收。双会话异步中继独立校验来源与目标租约。 下一项为 08.2g 会话作业清理。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 bfa55ca 完成补缺 08.2e（08b，Q90、Q96），待独立验收。首层会话支持本地异步上传，复用匹配前缀，替换前核对完整文件。 下一项为 08.2f 双会话异步中继。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 e4348fb 完成补缺 08.2d（08b，Q90、Q96），待独立验收。首层会话下载支持按作业隔离的断点续传，拒绝借用新租约。 下一项为 08.2e 会话异步上传。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 a2b8b06 完成补缺 08.2c（08b，Q90、Q96），待独立验收。首层 SSH 会话支持同步单文件上传和下载，替换前复核会话。 下一项为 08.2d 会话异步复制与续传。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 92ee7c9 完成补缺 08.2b（08b，Q90、Q96），待独立验收。首层 SSH 会话可以编辑文件，写入和替换前均验证租约及目录属主。 下一项为 08.2c 首层会话同步复制。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 a247687 完成补缺 08.2（08b，Q90、Q96），待独立验收。首层 SSH 会话支持受租约保护的 SFTP 只读访问。 下一项为 08.2b 首层会话写入与传输。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 b0171e4 完成补缺 08.1（08b，Q90、Q96），待独立验收。阻止会话文件请求回退本地，08.2 和 08.3 尚待开发。 下一项为 08.2 首层会话文件访问。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 a7e887e 完成补缺 07（03b、12a，Q134、Q143），待独立验收。删除凭据前复核主口令、人工确认、完整绑定和生效配置引用。 下一项为 08 会话文件身份。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 fb69610 完成补缺 06（03b、12a，Q134、Q143、Q144），待独立验收。文件库轮换要求完整绑定一致，保存失败保留旧值。 下一项为 07 凭据删除。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 4b15251 完成补缺 05（03b、12a，Q134、Q136、Q137、Q143），待独立验收。人工 CLI 可向文件库新增绑定凭据，系统钥匙串写入列入 24。 下一项为 06 凭据轮换。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 df9c027 完成补缺 04（06b，Q14、Q134、Q150），待独立验收。MCP 支持按目标和阶段查询授权凭据元数据。 下一项为 05 可信终端新增凭据。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 79344f3 完成补缺 03（06b，Q8、Q124、Q150），待独立验收。mssh_host 支持可见主机和分组查询，写操作仍待实现。 下一项为 04 凭据元数据。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 1eb830a 完成补缺 02（06a，Q151、Q153、Q168），待独立验收。自定义 MCP 预设支持重复传入 --tool 选择不同工具。 下一项为 03 主机与分组只读查询。见[计划与证据](../plans/remaining-v1.md)。

Codex 从 baadf48 完成补缺 01（06a，Q149、Q151、Q152），待独立验收。MCP 默认预设统一为 debug，发现结果显示实际预设。 下一项为 02 自定义预设。见[计划与证据](../plans/remaining-v1.md)。
当前补缺任务按[剩余开发计划](../plans/remaining-v1.md)逐项交付。Codex 从 2e0a6f7 接手，先处理 06a 的 Q149/Q151/Q152。

最新交接（1548e20 → d5c8d8e）。见[监听复测](../reports/phase-14/watch.md)。优先独立复核 f8ba50d 的 Q124/Q219 拒绝路径与 5e08859 的 Q87 目标文件保护。开发下一步为 Q214 的多客户端、并发传输和混合负载。下文大日志待办为历史记录。

Codex 从 1548e20 接续 07b/14b（依赖 07a/13b，Q65–67、75、215），验证大文件增量读取、跨段事件和恢复。
2026-12-29 复测见[步骤与失败记录](../reports/phase-14/scale.md)。5e08859、1bdf04a、a3d220e、61ed05c 已全量覆盖率与 race 复跑。优先独立复核 Q87 原目标保护。下一步对 Q75/Q215 的 Watch 整源读取补大日志分段测试，保留多行语义、轮转和检查点。14d 未签收。
Codex 从 a258425 接续 14a/14b（依赖 13b，Q201/Q215），核对行覆盖率及大数据恢复。

## 全项目启动或续开发

> 请阅读并执行仓库中的 [docs/project/autonomous-development.md](autonomous-development.md)，从当前进度持续开发 MSSH V1.0 至 Phase 14，完成自测和独立验收交接。

## 只委派首条 SSH 原型时

> 在本仓库阅读 AGENTS.md、当前状态、[Phase 01](../tasks/phase-01.md) 和 [POC 计划](../plans/poc-plan.md)。从 01a 开始。在隔离环境中让 SSH 经跳板切到应用用户，执行命令，人工接管再交还，确认实际身份与目录后继续。用自动测试复现退出码不明、旧租约失效和错误目标阻断。提交可重复的启动、清理和测试步骤、失败记录、脱敏证据与风险结论。更新进度，交给独立验收者。不要使用公司服务器、真实凭据或直接宣布通过验收。

## 分工与交回

### 当前进度（2026-12-29）

- 首次全量 `go test -race ./...` 在 5139b7f 对应代码的 TestStartExecSignalStopsTheCommand 失败，退出后发信号得到 EOF，预期 ErrClosed。新增 TestExecWaitSharesReceipt 复现第二次 Wait 阻塞。e0c0297 先保存回执再通知所有等待者，`go test -race ./internal/sshx -run "TestExecWaitSharesReceipt|TestStartExecSignalStopsTheCommand" -count=10` 通过。 修复后全量 `go test -race ./...`、`go test ./...`、`go vet ./...` 均通过。

- Codex 从 ac62f1c 接手 DeepSeek 暂停时未提交的 attach_pty_test.go，修复见 5139b7f（14a，Q201/Q207）。macOS arm64 隔离 PTY，原测试依赖定时输入，改成等待首次 resize 后观察到首屏缺失，零尺寸时后端错误未返回。修复后 `go test ./internal/cli -run ^TestAttach -count=3`、`go test ./...`、`go vet ./...` 通过。覆盖率和验收套件沿用接管前记录，未在此提交重新测量。独立验收待办。

- Phase 14 [6084ea1、d4eb21f、e6ecf82、b8e5982、80cc198、1fb4f16、d8427c7、d82bc7b、aba3da6、54b0c37、619647f、bc0e715] 开发自测与交接（2026-12-29）：14a 功能与安全回归、14b 故障与性能、14c 客户端与模型评测已完成可执行部分并标“待验收（部分）”，14d 待独立验收 Agent。交付报告 [phase-14/README.md](../reports/phase-14/README.md)（含测试入口、结果、覆盖率、性能、已知问题/未验证清单与验收步骤）、验收证据 [acceptance](../reports/phase-14/acceptance/acceptance.md)、覆盖率证据 [coverage.txt](../reports/phase-14/coverage.txt)。`make acceptance`：9 套件 PASS、1750 用例（1737 通过、0 失败、13 跳过、11 项环境受限未验证）；`gofmt`/`go vet`/`golangci-lint` 0 issues；全量 `go test ./...` 与改动包 `-race` 通过。新增 `cmd/mssh-acceptance`、`internal/bench`、`scripts/coverage.sh`、`scripts/acceptance.ps1`、`Makefile` acceptance/test-* 目标，以及 `internal/cluster` 测试并修复 Get 空 metadata、重复 `-n`、CheckWorkloads 资源类型大小写、ConfigMap immutable、重复 `kubectl top`。覆盖补强：`internal/policy` 83.6%→100.0%、`internal/config` 83.6%→91.0%、`internal/tui` 48.6%→89.5%，并修复 `config.Loader.ChangedSince` 合成层来源比较不一致；全量语句覆盖率 25894/35785=72.4%。Q133 已补强待验收（提交 619647f：EmergencyStop/StopClient/Resume、租约/会话撤销、client.revoke 联动、daemon emergency_stop/resume API 与 CLI；未确认远程进程标记 unknown/unconfirmed）；Q89 批量传输已补强并待验收（提交 e20ee4f：`internal/app/transfer_batch.go` `Files.TransferBatch` 支持 fan-out/fan-in、重名与多对多拒绝、全量目标授权、异步 `copy_batch` 作业，wire/daemon API/MCP/CLI 已接入；测试通过；直传另行授权、SCP/rsync/容器通道与多跳仍缺）；Q133 客户端暂停/断连联动已补强并待验收（提交 bc0e715：`task.Engine.PauseClient/PauseClientOnDisconnect/ResumeClient/ResumeClientAuto`、daemon 人工专属 `client.pause/client.resume` API 与 CLI、IPC 最后会话断开自动暂停与重连自动恢复（显式暂停保持）；task/daemon/api/daemonclient 测试与改动包 `-race` 通过）。**阻塞/未完成：** Q201 总体覆盖率 72.4% < 85%（policy/config/TUI 已达标，其余分模块缺口见报告第 5 节）；Q212–Q218 NOT VERIFIED（72h 稳定性、资源/并发/大数据基准、六客户端原生与 ≥50 条模型评测）；真实 Linux/Windows、钥匙串、真实容器/K8s 集群、正式签名私钥、在线发布服务器 NOT VERIFIED；Q38 已补强待验收（提交 2c9ec3f：exec 支持 cwd/env/用户/Shell/PTY/stdin/编码/超时，wire/API/MCP/CLI 同步）；Q41/Q42 已补强并待验收（提交 d82bc7b、aba3da6：InputPattern→waiting_input、CompletePattern/CompletedBy、secret 输入脱敏、exec KeepStdin/持久 shell、daemon API/MCP/CLI task input 与 exec 参数、测试负载下 PTY/API 超时稳定性）；Q103 持久容器 Shell/交接层级已补强并待验收（`internal/container/shell.go`、`internal/app/container_shells.go`/`container_shell_runner.go`；TTY/管道、Shell/用户/目录/环境、有界屏幕、输入所有权、交接/强制接管（仅人工）、resize/release/close、退出状态与清理；wire/daemon API/MCP `mssh_container`/CLI `container shell *`；PTY/假 runtime/API/MCP/CLI 与 race/lint 测试通过；真实 Docker/Podman/nerdctl 与远端 SSH 容器 Shell NOT VERIFIED）；功能缺口 Q100、SCP/rsync/容器传输通道、Q89 直传另行授权/多跳等；Q85 远程文件 SFTP 不可用时降级 SSH exec 流（提交 243efb0）；容器↔本地中继传输测试通过（提交 f766e70）；14d 独立验收未签收。下一步：独立验收 Agent 按 Phase 14 报告第 10 节复跑并签收；后续开发优先补覆盖率与功能缺口，不得把未验证项计为 PASS。

- Phase 13 完成（13a 多平台发行、13b 迁移与回退，待验收）：`internal/userservice`、`daemon service *`、便携凭据库、`mcp skills` 命令；`internal/backup`、`internal/migrate`、`internal/release`、`internal/upgrade`、`cmd/mssh-release`、CLI `backup/migrate/update`；`scripts/release.sh` 六平台包与 manifest/SHA256SUMS/SBOM/可选签名；`scripts/check.sh`/`check.ps1`、`examples/mcp/*`、`docs/release/upgrade.md`；报告 `docs/reports/phase-13/README.md`。未验证：真实 Linux/Windows 服务与运行、正式签名私钥、真实在线发布服务器；golangci-lint 历史告警待 Phase 14 清理。下一步 Phase 14（全量测试、缺陷修复、发布准备与独立验收交接）。

- 分支 `feat/phase-01-poc`（基于 `main` 1bad54e）：Phase 01 完成（77bd513 → 688c49e，报告在 `docs/reports/phase-01/`）；Phase 02（dc2c4b9、7617f5d、ca73731）与 Phase 03（7a7d482、ca73731、a33e7e0）完成。工作包 01a/01b、02a–02d、03a–03c、04a–04c、05a–05d 均为待验收。
- 原型包（Phase 02 起将演进为正式模块）：`internal/sshx`（连接、跳板、主机密钥、保活、Exec）、`internal/termx`（持久 Shell、完成判定协议、中断恢复、逐行投递）、`internal/lease`（单写多读租约）、`internal/ipc`+`peercred`（帧协议、令牌认证、对端身份、单实例）、`internal/vault`+`redact`（凭据库、脱敏）、`internal/logx`（日志跟随）、`internal/filex`（传输通道原型）、`internal/session`（会话持有者原型）、`internal/mcpserver`（MCP 原型）、`internal/sshtest`（隔离 SSH 夹具，仅 Unix）。
- 已知限制：`sshtest` 在 Windows 为存根；MCP Go SDK v1.9.1 无 Tasks 扩展，需自行处理 `tasks/*`；macOS `security` 的 stdin 交互模式需在目标 macOS 版本复核；POC-06 在一次并行全量运行中失败过一次（未复现，见报告）。
- 正式模块：`internal/config`、`errcode`、`cli`、`daemon`、`policy`、`approval`、`storage`、`audit`、`event`、`host`、`cred`、`connect`、`connpool`；原型包 `sshx`/`termx`/`lease`/`ipc`/`vault`/`redact`/`logx`/`filex`/`session`/`mcpserver` 继续作为底层库使用。
- Phase 04 完成（9c78d9c、f878bbc、f0a1e5c）：`internal/login`（Login Profile 执行、逐层验证）、`internal/session`（会话管理器、tmux、保活/重连、交接）、`internal/encoding`。Phase 05 完成（1de79de、bd03ee7、b484a10、9b3113b、966d9c9、f754741）：`internal/task`、`executor`、`shellparse`、`output`、`internal/app`（应用门面：配置→凭据→连接→会话→策略/审批→审计→任务）。工作包 04a–04c、05a–05d 均为待验收（05a 的 stdin/PTY 任务待办）。
- Phase 06 进展：06a（4a19c63、3c34fcc）与 06b（9499313）已完成并待验收：`internal/wire`、`internal/mcpserver`（8 核心工具、8 预设）、`internal/daemon/api`、`internal/daemonclient`、`internal/mcpconfig`（7 客户端）、`internal/skills`（6 Skills）、`internal/doctor`、CLI `daemon run/status/unlock/lock/stop`、`mcp serve/config`、`doctor`。
- Phase 06 完成：06c（72aff97）补充 MCP Tasks 扩展协商（`tasks/get`、`tasks/list`、`tasks/cancel`、`tasks/result` 自定义方法）、Resources（mssh://hosts、mssh://sessions/{id}、mssh://tasks/{id}/output，每读经 Backend 复核权限）、事件订阅推送 `notifications/resources/updated`、`notifications/progress` 进度通知、可选 Streamable HTTP（默认关闭；`--http-addr` 显式开启，Bearer 令牌，非回环地址需 TLS 证书/密钥，仅 `/mcp` 路由，无管理/凭据/审批入口）。06a/06b/06c 均为待验收。
- Phase 07 完成：07a（346a469）`internal/logsource`；07b（85eaf79）`internal/logwatch`；07c `internal/inspect`/`diagnosis`/`capture`/`simulator` 与 `internal/app.Diagnostics`、`wire`/daemon API/daemonclient/MCP 工具（`mssh_log`、`mssh_capture`、`mssh_diagnose`）集成，配置 `log_profiles` 校验。07a/07b/07c 均为待验收。
- Phase 08 完成（08a 文件编辑、08b 传输、08c 同步与计划）：`internal/files`、`internal/transfer`、`internal/mirror`、`internal/app.Files`、`wire`/daemon API/daemonclient/MCP `mssh_file`/`mssh_transfer`；08a/08b/08c 均为待验收。限制：SCP/rsync/容器传输通道、Q89 直传另行授权、多跳逐跳能力未实现；一对多/多对一已补强（提交 e20ee4f）。
- Phase 09 完成（09a、09b，待验收/部分）：`internal/container`、`internal/app/containers.go`、`wire.ContainerRequest`、daemon API `container.execute`、daemonclient、MCP `mssh_container`（container/deployment/full 预设）；策略新增 `container.read/write/exec/privileged`、`image.read/write`、`compose.read/write`（特权/敏感挂载/Secret 环境默认拒绝）。Q104 进程列表与周期采样序列已实现并待验收（提交 1fb4f16；`Processes`/`StatsSeries`、`container.processes`/`container.samples`，应用层 Args 脱敏）。Q105 挂载反查与网络列举已实现并待验收（提交 d8427c7；`MountLookup`/`Networks`、`mounts.lookup`/`networks.list`、`container mounts/networks`，字段缺失标记 `Missing`）。Q103 持久容器 Shell/交接层级已补强并待验收（`internal/container/shell.go`、`internal/app/container_shells.go`/`container_shell_runner.go`；TTY/管道、Shell/用户/目录/环境、有界屏幕、输入所有权、交接/强制接管（仅人工）、resize/release/close、退出状态与清理；wire/daemon API/MCP `mssh_container`/CLI `container shell *`；PTY/假 runtime/API/MCP/CLI 与 race/lint 测试通过；真实 Docker/Podman/nerdctl 与远端 SSH 容器 Shell NOT VERIFIED）；剩余缺口：Q100 本地原生 API、Q98 发行版探测已补强待验收（提交 afb2ece：`cluster.Probe.Distribution` 识别 kubernetes/k3s/rke2/openshift，隔离假 runner 测试通过；真实集群 NOT VERIFIED）。
- Phase 10 完成（10a–10d，待验收）：`internal/cluster`、`internal/forward`、`internal/app.Cluster`/`Forward`、`wire`/daemon API `cluster.execute`/`forward.execute`/daemonclient/MCP `mssh_k8s`/`mssh_tunnel`；测试经隔离假 kubectl/helm 与本地回环验证；真实 K8s/Helm/SSH 远程转发 NOT VERIFIED；Q92 容器/Pod 文件接口已补强（提交 9eeec29、fb24cef；隔离假运行时/假 kubectl 验证，真实容器与 K8s 集群未验证）。
- Phase 11 完成（11a 批量编排、11b 服务与工作流，待验收）：`internal/quickcmd`、`internal/service`、`internal/batch`、`internal/workflow`、`internal/app.Commands`/`Services`/`Workflows`、`internal/config/automation.go`（commands/services/workflows 声明与校验）、`wire`/daemon API `command.*`/`service.*`/`batch.*`/`workflow.*`/daemonclient/MCP `mssh_command`/`mssh_service`/`mssh_batch`/`mssh_workflow`。测试：各新包单测、`internal/app` 自动化 6 项、`internal/mcpserver` 4 项、`internal/daemon/api` 2 项、`internal/daemonclient` 1 项、`internal/config` 自动化校验 34 类错误通过；全量 `go test ./...`、`go vet ./...` 通过；真实远端 systemd/容器/集群服务执行 NOT VERIFIED（以本地/隔离夹具验证）。
- 修复：`internal/sshx` 握手超时看门狗竞态（超时标志先于连接关闭记录），`TestDialTimeoutStalledHandshake` 重复 10 次通过。
- Phase 12 完成（12a CLI 与审计、12b TUI/REPL 与交付模板，待验收，fc28be0）：`internal/cli` 统一命令族（connect/session/task/file/transfer/sync/log/capture/diagnose/container/k8s/helm/batch/workflow/service/share/tui/repl 等）、`internal/alias`、`internal/i18n`、`internal/render`、`internal/tui`、`internal/repl`、`internal/share`、`internal/skills`；`completion` 生成 zsh/bash/fish/PowerShell 并支持主机/别名/会话/用户上下文；`audit export` JSON/CSV/Markdown 与 `audit verify`；修复未知命令快捷展开误判。测试：`go test ./...`、`go vet ./...`、新包 `-race` 通过。
- 下一步：进入 Phase 13（跨平台适配及发布打包）。
- 已知限制补充：（已由 06c 以 SDK 自定义方法实现 tasks/*，见上）；exec 后端已支持 stdin/PTY/用户/Shell/编码（Q38，2c9ec3f）；Q41/Q42 提示符完成判定与 waiting_input 交互已补强待验收（d82bc7b、aba3da6）。

01a 负责首链，01b 汇总十项验证与依赖选型。阶段 02 开始正式工程。按[路线](../plans/roadmap.md)拆分任务，跨模块先固定接口和夹具。共享表由合并者逐行合并，避免覆盖别人的结论。

开工记录任务、负责人、基线提交和范围。交回时给出以下内容。

- 分支、目标提交、关联 Q/AT、变更模块和用户可观察差异。
- 可复制的前置条件、启动命令、测试命令、预计耗时与清理步骤。
- 成功及失败观察、退出码、脱敏证据位置、跳过环境和残余风险。
- 对原设计的偏差、受影响 ADR、下一任务或阻断点。

## 可直接转交给验收 Agent

> 以约定的提交为准，先读验收手册和追踪表。复核本次变更覆盖的所有 Q/AT，独立复跑成功、拒绝和故障路径。只报告可复现事实，提供严重度、定位、期望与实测、未验证范围以及通过或阻断结论。不要用修复后的结果覆盖原始失败记录。
