# Phase 13 自测报告：跨平台发行、迁移与回退

状态：开发与自测完成，待独立验收。关联任务 13a、13b；需求 Q4、Q171–Q176、Q184–Q185、Q192–Q194、Q198、Q241。

## 实现清单

| 任务 | 实现位置 | 内容 |
| --- | --- | --- |
| 13a | `internal/userservice`、`internal/cli/daemon.go` | 用户级 daemon 服务（Linux systemd user、macOS launchd、Windows 任务计划）安装/启动/停止/重启/状态/日志/移除；`daemon run --log-file` |
| 13a | `internal/cli/init.go`、`internal/cli/mcp_skills.go` | 便携模式显式文件凭据库；`mssh mcp skills list/show/install` 安装六套内嵌 Agent Skills |
| 13a | `internal/storage` | schema 版本防护（`ErrSchemaTooNew`、`LatestSchemaVersion`、`PendingMigrations`） |
| 13a | `scripts/release.sh`、`scripts/check.sh`、`scripts/check.ps1`、`Makefile`、`examples/mcp/`、`docs/release/upgrade.md` | 六平台 CGO_ENABLED=0 构建与打包、统一本地/CI/Windows 质量入口、MCP 客户端配置示例、升级文档 |
| 13b | `internal/backup` | config/project/data/full/credentials 五类备份；SQLite `VACUUM INTO`；tar.gz 清单哈希；恢复前快照；校验失败不改动数据 |
| 13b | `internal/migrate` | 只读预览；重大变更需 `--yes`；升级前备份；失败自动恢复；拒绝打开更新版本 schema/配置 |
| 13b | `internal/release`、`cmd/mssh-release` | 语义版本解析与比较、发布清单、SHA256SUMS、Ed25519 签名/校验、CycloneDX 1.5 SBOM、清单/签名/校验和生成工具 |
| 13b | `internal/upgrade`、`internal/cli/cmd_release.go` | 离线 `--from` 与显式 `--url` 升级、哈希/清单/可选签名校验、预/后健康检查、数据备份、原子替换、失败自动恢复、回滚、`backup/migrate/update` CLI |

## 测试与证据

| 项目 | 命令 | 结果 |
| --- | --- | --- |
| userservice 三 OS 渲染/生命周期/日志 | `go test ./internal/userservice/` | PASS（假 Runner；真实系统服务注册 NOT VERIFIED） |
| backup 五类/恢复/篡改/越界/凭据 | `go test ./internal/backup/` | PASS |
| migrate 预览/应用/失败回滚/拒新版本 | `go test ./internal/migrate/ ./internal/storage/` | PASS |
| release 版本/清单/校验/签名/SBOM | `go test ./internal/release/` | PASS |
| upgrade 安装/回滚/篡改/签名/健康检查/降级拒绝 | `go test ./internal/upgrade/` | PASS |
| CLI backup/migrate/portable/update/skills | `go test ./internal/cli/ -run 'TestBackupMigrateCLI|TestPortableInitUsesFileCredentialStore|TestUpdateCLIOfflineUpgradeAndRollback|TestMCPSkillsCLI'` | PASS |
| 全量测试 | `go test ./...` | PASS |
| 静态检查 | `gofmt -l .`、`go vet ./...` | PASS |
| 六平台构建与清单 | `VERSION=1.0.0 ./scripts/release.sh`、`go run ./cmd/mssh-release verify --dir dist` | 六包生成（darwin/linux/windows × amd64/arm64），manifest 校验 OK；交叉编译产物未在非本机平台运行 |
| 质量入口 | `./scripts/check.sh` | gofmt/goimports/go vet/go test 通过；staticcheck 未安装 SKIP；golangci-lint 既有告警未清零（转入 Phase 14） |

发布产物（本机 `dist/`，被 `.gitignore` 忽略，不提交）：`mssh_1.0.0_{darwin_amd64,darwin_arm64,linux_amd64,linux_arm64,windows_amd64,windows_arm64}.{tar.gz,zip}`、`manifest.json`、`SHA256SUMS`、`sbom.cdx.json`。

## 未验证 / 已知限制

- 真实 Linux systemd user、macOS launchd、Windows 任务计划注册未执行（仅单元测试与假 Runner 验证命令与文件生成）。
- Linux/Windows 产物仅完成交叉编译与打包校验，未在对应平台运行。
- 正式发布签名私钥未置备；签名/验证链路用测试密钥通过。正式发行与远程推送需项目负责人授权。
- 在线升级仅实现 `--url` 显式下载（HTTPS/loopback；60s、512MiB 限制），未连接真实发布服务器；下载函数未在真实网络验证。
- 六包构建不保证逐字节可复现（未固定 tar 元数据/`SOURCE_DATE_EPOCH`）。
- golangci-lint 既有告警（errcheck/revive/unused 等）待 Phase 14 清理或登记基线。
