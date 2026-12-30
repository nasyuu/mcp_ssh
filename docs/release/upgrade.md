# 安装、升级与回退

本文说明 MSSH 发布包的校验、安装、升级、备份、迁移和回退（对应 Q171–Q176、Q184–Q185、Q192–Q194）。
所有操作默认完全离线；不会自动检查更新、遥测或同步。

## 发布产物

`VERSION=1.0.0 ./scripts/release.sh` 在 `dist/` 生成：

| 文件 | 说明 |
| --- | --- |
| `mssh_<版本>_<os>_<arch>.tar.gz` / `.zip` | 六个平台包：darwin/linux/windows × amd64/arm64；含 `mssh`、`mcp-ssh`、README、CHANGELOG、示例 MCP 配置与本文件 |
| `manifest.json` | 版本、提交、构建时间、各包 SHA-256、大小、SBOM 摘要 |
| `SHA256SUMS` | 所有产物的 SHA-256 校验和 |
| `manifest.json.sig` | 设置 `SIGNING_KEY` 时生成的 Ed25519 清单签名 |
| `sbom.cdx.json` | CycloneDX 1.5 SBOM（Go 模块列表） |

`mssh` 是单可执行文件：模板、帮助、内嵌迁移、MCP 工具与六套 Agent Skills 均在二进制内
（`mssh mcp skills list|show|install`）。运行数据位于数据目录，默认 `~/.mssh`。

版本遵循语义版本（`MAJOR.MINOR.PATCH[-prerelease]`），可带 `v` 前缀。

### 构建环境

- Go 工具链与模块缓存（离线构建可预先 `make vendor` 并设置 `GOFLAGS=-mod=vendor`）
- `scripts/release.sh` 需要 POSIX shell、`tar`、`zip`（Windows 包）
- `make release VERSION=1.0.0` 或 `SIGNING_KEY=/path/key VERSION=1.0.0 ./scripts/release.sh`

正式发布签名私钥不得入库；由项目维护者在受控环境提供。仓库内的签名/校验链路已用测试密钥验证；
官方密钥尚未置备前，`dist/` 只作为内部构建产物，不得对外发布（Q241）。

### 校验发布包

```sh
# 校验清单中各包校验和（发行包不含 mssh-release，请在源码仓库执行）
go run ./cmd/mssh-release verify --dir dist --public-key release.pub --require-signature
```

仅校验完整性可省略 `--public-key`；带公钥时强制验证 `manifest.json.sig`。
`mssh update` 会校验 `SHA256SUMS`、清单中的哈希与大小，并在提供 `--public-key` 时验证签名。

## 安装

- 普通安装：将 `mssh`（Windows 为 `mssh.exe`）放到 `PATH` 中的目录，运行 `mssh init`。
- 便携模式：`mssh init --portable <目录>`；该目录同时保存配置、凭据库（独立加密文件后端）、
  审计、历史与 daemon socket。使用 `mssh --data-dir <目录> ...` 或设置 `MSSH_DATA_DIR`。
- 用户级常驻服务（可选）：`mssh daemon service install|start|stop|restart|status|logs|remove`。
  - Linux：`~/.config/systemd/user/mssh.service` + `systemctl --user`
  - macOS：`~/Library/LaunchAgents/com.mssh.daemon.plist` + `launchctl bootstrap/bootout`
  - Windows：任务计划程序 XML（当前用户登录触发）+ `schtasks`
  仅需用户权限，无需管理员或系统级服务。

## 升级

### 离线升级

将某平台的发布包与 `manifest.json`、`SHA256SUMS`（以及可选 `manifest.json.sig`）放到同一目录：

```sh
mssh update --from ./release-dir [--public-key ./release.pub] [--install-dir /usr/local/bin]
```

流程：验证元数据与签名 → 提取新二进制并预健康检查（`<binary> version`）→ 完整备份数据目录
→ 原子替换二进制（旧文件保留为 `mssh.previous`）→ 对已安装二进制再次健康检查；
任一步失败均恢复旧二进制，数据备份路径写入结果与 `<data-dir>/upgrade-state.json`。
拒绝降级到更低语义版本。

### 在线升级（可选，仅显式调用）

```sh
mssh update --url https://example.com/releases/<版本>
```

只下载 `manifest.json`、`SHA256SUMS`、可选的 `manifest.json.sig` 和本平台包；
要求 HTTPS（loopback 或显式 `--allow-insecure` 例外）、60 秒超时、512 MiB 上限。
不会在后台自动检查或下载。

### 回退

```sh
mssh update --rollback [--install-dir /usr/local/bin]
```

先健康检查 `mssh.previous`，再切换回来并再次检查；失败时保持当前二进制不变。
数据本身不自动回滚：升级前备份位于 `<data-dir>/backups/`，可用 `mssh backup restore <archive> --yes` 恢复。
数据库 schema 或配置版本比当前二进制更新时，旧版会拒绝写入（`migrate` 同样报告），请升级或回退后用新版操作。

## 备份

```sh
mssh backup create [--kind full|config|project|data|credentials] [--dir <输出目录>]
mssh backup list [--dir <备份目录>]
mssh backup verify <archive>
mssh backup restore <archive> --yes
```

- 默认输出到 `<data-dir>/backups/`，`tar.gz` 内含 `manifest.json`（文件哈希清单）与数据；
  `state.db` 使用 SQLite `VACUUM INTO` 生成一致快照。
- 凭据库（`vault.enc`、客户端令牌文件）仅在 `--kind credentials` 或 `--kind full` 时备份，
  归档权限为 0600。
- 恢复先校验全部文件哈希，并在覆盖前自动创建完整恢复前快照；校验失败不改动任何数据。

## 迁移

```sh
mssh migrate preview    # 只读预览配置与数据库迁移
mssh migrate apply --yes
```

预览不写入。应用前创建完整备份；数据库迁移或配置版本变更视为重大变更，必须 `--yes`；
执行失败自动从升级前备份恢复，并报告备份路径；数据库 schema 高于当前程序版本时拒绝打开写入。

## 本地与 CI 质量检查

- `make check-local` / `./scripts/check.sh`：gofmt、go vet、go test、staticcheck、golangci-lint
  （未安装的工具明确标记 SKIP，不伪造 PASS）；`CHECK_RACE=1` 追加 `go test -race ./...`。
- Windows：`powershell -NoProfile -File scripts/check.ps1` 等价执行。
- `make release VERSION=x.y.z` 构建六平台包与发布元数据。

## 已知未验证项

- 六个平台的真实运行与系统服务注册仅在当前开发机验证了编译与单元测试；Linux/Windows 的
  systemd/launchd/schtasks 调用以伪造 Runner 测试，未在真实系统注册（见各阶段报告）。
- 在线升级仅用本机 HTTP 测试服务器验证，未连接真实发布服务器。
- 正式发布签名密钥未置备，签名链路使用测试密钥验证。
