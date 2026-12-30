# MSSH 人工使用手册：构建、安装、注册 MCP 和日常操作

本手册面向测试、开发和运维人员；Agent 应加载内置 `mssh` Skill。MSSH 是本地运行的 SSH/MCP 工具，支持企业内网离线使用。CLI 和 MCP 通过同一个本地 Daemon 管理连接、任务和审批。无需部署独立的远端 MCP 服务。

**当前是 V1.0 候选开发版本，不代表已通过全部正式发行门禁。** 以下示例均使用合成主机，不包含真实账号或凭据。

## 1. 从源码启动

### 选择安装方式

|方式|适用条件|
|---|---|
|使用预构建发行包|离线电脑无需 Go，选对应系统及 CPU 架构，核验 SHA256SUMS 后解压|
|从源码构建|已有本仓库及 Go 1.27.5（见 go.mod），首次构建须准备依赖|
|构建六平台发行包|在 macOS/Linux 安装 Go、Bash、tar、zip，运行发行脚本|

发行包中 `mssh`（Windows: `mssh.exe`）是主要程序，`mcp-ssh` 是可选别名。同一个程序既提供人工 CLI，也可被客户端启动为 MCP stdio Server。将可执行文件置于固定目录，注册 MCP 时使用绝对路径，避免依赖 GUI 的 PATH。程序和运行数据应分开保存。

### macOS / Linux

在仓库根目录执行：

```sh
go version
go build -trimpath -o ./bin/mssh ./cmd/mssh
export PATH="$PWD/bin:$PATH"
mssh version
```

### Windows PowerShell

在仓库根目录执行：

```powershell
go version
go build -trimpath -o .\bin\mssh.exe ./cmd/mssh
$env:Path = "$(Resolve-Path .\bin);$env:Path"
mssh version
```

以上 PATH 修改仅在当前终端有效。也可以直接使用二进制绝对路径。每个新终端应重新设置 PATH。

### 内网离线构建与交付

优先在获授权的构建机下载依赖，再将源码和 `vendor/` 一起复制到离线构建机（只传通用代码、依赖，不带个人配置、私钥或运行日志）。

```sh
# 有依赖访问权限的准备机
go mod vendor
# 离线机，从包含 vendor/ 的仓库构建
GOPROXY=off GOTOOLCHAIN=local go build -mod=vendor -trimpath -o ./bin/mssh ./cmd/mssh
```

Windows 离线机对应命令：

```powershell
$env:GOPROXY = 'off'
$env:GOTOOLCHAIN = 'local'
go build -mod=vendor -trimpath -o .\bin\mssh.exe ./cmd/mssh
```

也可从已有依赖缓存构建，但缺失依赖必须先在受控环境补齐，不应通过临时放开内网限制解决。日常运行不依赖 Go。SSH 只连接已授权的内网目标；远端命令、SFTP、kubectl 等按实际能力要求准备。

构建发行包（macOS/Linux）：

```sh
VERSION=1.0.0-rc.1 DIST=dist/local-rc bash scripts/release.sh
(cd dist/local-rc && shasum -a 256 -c SHA256SUMS)
```

发行脚本会重建指定 DIST，选择专用生成目录，不要指向任何含个人文件的目录。示例版本属于本地候选，不是正式发布；正式发行需另行完成验收、签名及授权。归档文件提供六种平台组合；校验参见[升级与发行说明](release/upgrade.md)。

### 初始化并启动 Daemon

默认数据目录是 `~/.mssh`（Windows：当前用户主目录下的 `.mssh`）。它保存配置、凭据、主机信任、任务和审计数据，不应提交到 Git。已有配置请勿重复初始化。

**终端 A**（保持前台运行，Windows 与 macOS/Linux 命令一致）：

```sh
mssh init --non-interactive
mssh config validate
mssh daemon run
```

**终端 B**（同一系统用户）：

```sh
mssh version
mssh daemon status
mssh host list --output json
mssh session list
mssh task list
mssh approval list
```

看到 `daemon: running` 表示本地通信正常。新配置默认 readonly，凭据库可能 locked，无主机时列表为空。无需连接任何 SSH 主机即可完成本地检查。可用 `mssh doctor` 诊断；只有明确获准探测已登记主机才加 `--remote-probe`。

隔离试用时可在所有命令中传入同一个绝对数据目录，例如：

```sh
mssh --data-dir /absolute/path/to/mssh-lab init --non-interactive
mssh --data-dir /absolute/path/to/mssh-lab daemon run
```

MCP 配置也必须传该目录。便携式布局可用 `mssh init --portable /absolute/path/to/mssh-lab --non-interactive`，该模式使用文件凭据后端；使用实际输出的数据目录。后台用户级服务不是首次使用的必需项，按需查看 `mssh daemon service --help`。

## 2. 添加第一台 SSH 主机

先执行 `mssh daemon stop`，再编辑 `~/.mssh/config.yaml`。把顶层的 `hosts: []` 替换为以下内容。已有主机时只追加列表项，保留其他配置。

```yaml
hosts:
  - name: lab
    address: 192.0.2.10
    port: 22
    user: tester
    credentials:
      agent: default
```

- `192.0.2.10` 是文档示例地址。请替换为获授权的测试主机和登录名。后续命令用登记名 `lab`。
- 示例使用启动 Daemon 的终端环境中的 `SSH_AUTH_SOCK`。在终端 A 用 `ssh-add -l` 确认本地 SSH Agent 已加载匹配身份。无需开启 Agent 转发。不要把密码或私钥内容写入 YAML。
- 通过可信渠道核对主机公钥和指纹，将已核实的 OpenSSH 格式条目放在 `~/.mssh/known_hosts`。非默认端口使用 `[主机]:端口`。跳板机也需要分别核对。遇到指纹变化先停止连接并核实。
- 文件操作前检查配置里的 `files.local_roots` 与 `files.remote_roots`，将默认的宽泛范围缩小到实际需要的目录。配置和数据目录不要提交到代码仓库。

在终端 A 执行 `mssh config validate`，成功后重新执行 `mssh daemon run`。在终端 B 执行以下命令。

```sh
mssh host list
mssh daemon status
mssh daemon unlock
mssh exec lab 'whoami'
mssh exec lab 'pwd'
```

按提示输入本地凭据库主口令。若使用文件后端，首次解锁时设置非空主口令，后续使用同一口令。不要将口令放在命令行参数中。主机登记成功仅表示配置可读，实际执行还受凭据、主机信任和策略约束。确认返回身份符合预期再继续。

## 3. 会话、任务与审批

单次执行用 `mssh exec`。需要保留工作目录或交互上下文时，使用 `mssh connect lab`。交互 Shell 需要相应权限。可先用 `mssh connect lab --non-interactive` 创建会话，再按 ID 查看。下面的大写 ID 均需替换成实际返回值。

|目的|命令|
|---|---|
|列出会话、检查身份和状态|`mssh session list`、`mssh session show SESSION_ID`|
|观察终端、交还写控制权|`mssh session watch SESSION_ID`、`mssh session release SESSION_ID`|
|查看交接操作、关闭会话|`mssh session handover --help`、`mssh session close SESSION_ID`|
|异步运行并获取任务 ID|`mssh exec lab --mode async 'uname -s'`|
|查看任务与输出|`mssh task show TASK_ID`、`mssh task output TASK_ID`|
|请求中断并核对结果|`mssh task cancel TASK_ID --mode interrupt`，随后再次查看任务状态|
|进入交互界面|`mssh tui` 或 `mssh repl`|

遇到审批请求时，用 `mssh approval list` 和 `mssh approval show APPROVAL_ID` 核对请求者、目标和具体动作。人工决定后使用 `mssh approval approve APPROVAL_ID` 或 `mssh approval deny APPROVAL_ID`。若原命令要求携带批准记录重试，保持请求内容不变并附加 `--approval APPROVAL_ID`。策略明确拒绝时先核对权限。连接中断且执行结果未知时，先核对远端状态，避免重复变更。

## 4. 文件与日志

远端路径使用 `主机名:/绝对路径`。示例要求目录存在且在授权范围内，本地目录需可写。上传会写入远端，默认只读模式可能拒绝。

```sh
mssh file list lab:/srv/demo
mssh file read lab:/srv/demo/README.txt
mssh log query --host lab /srv/demo/app.log --grep ERROR --last 20
mssh download lab:/srv/demo/README.txt "$PWD/lab-readme.txt"
mssh upload "$PWD/example.txt" lab:/srv/demo/example.txt --async
mssh transfer jobs
mssh transfer show JOB_ID
```

需要暂停或恢复时先检查任务是否支持续传，再使用 `mssh transfer pause JOB_ID` 或 `mssh transfer resume JOB_ID`。

### 持续监听和恢复

先用已授权的测试主机启动 Watch。把下文的 `WATCH_ID` 换成返回的 `watch.watch_id`。以下命令中的 `--output json` 便于查看游标和缺口。

```sh
mssh log watch start --host lab --source /srv/demo/app.log --max 2000 --output json
mssh log watch status WATCH_ID --output json
mssh log watch events WATCH_ID --since-seq 0 --limit 50 --output json
mssh log watch pause WATCH_ID
mssh log watch checkpoint WATCH_ID --checkpoint lab-before
mssh log watch checkpoints
mssh log watch resume WATCH_ID
```

下一页把 `--since-seq` 改为上次返回的 `cursor`。若 `truncated` 为真，可能还有下一页，也可能有旧事件已被缓冲区淘汰。检查序号是否连续、状态里的 `dropped` 和 `gaps`。监听器会自动分段追赶，积压很大时客户端仍可能来不及读取全部历史。检查点记录的是监听器读取位置，不代表客户端已经消费到该位置。

需要回到已保存的位置时，先暂停，执行下列操作。恢复旧位置可能再次读到后续事件，现有缓冲不会清空。只对同一台主机、同一日志源使用该检查点。

```sh
mssh log watch pause WATCH_ID
mssh log watch load_checkpoint WATCH_ID --checkpoint lab-before
mssh log watch resume WATCH_ID
mssh log watch stop WATCH_ID
```

普通文件 Watch 每段最多读 4 MiB、解析 16,384 行。远端需要可用的 `stat` 和 `dd`。单行超过读取窗口时会报错并保留进度，检查 `last_error`。压缩文件、命令输出与一次性查询不适用这一分段保证。查询和操作已有 Watch 也会复核目标主机的 `log.read` 权限。

## 5. 接入 Codex 和其他 MCP 客户端

省略 `--preset` 时使用 `debug` 的 12 个工具，`mssh_discover` 的 overview 返回实际预设。之前依赖默认全量工具的客户端应显式传入 `--preset full`。日常诊断可用 `debug`，首次只读发现可用 `minimal`（不含 connect/exec）。

### Codex 注册（推荐）

先启动 Daemon，确认客户端与 Daemon 使用同一系统用户和数据目录。在项目根目录生成 Codex 配置片段（macOS/Linux）。

```sh
mssh mcp config --client codex --command "$PWD/bin/mssh" --preset minimal
```

Windows PowerShell：

```powershell
$Mssh = (Resolve-Path .\bin\mssh.exe).Path
mssh mcp config --client codex --command $Mssh --preset minimal
```

将输出合并到 Codex 用户配置 `~/.codex/config.toml`（Windows 可用 `$HOME\.codex\config.toml`；若设置了 CODEX_HOME，则使用该目录）。也可以在客户端的 MCP 设置中添加 stdio Server。名称为 mssh，Command 为二进制绝对路径，Arguments 为独立的参数。已有同名段时更新原段，避免重复。实际路径以本机生成结果为准。

```toml
[mcp_servers.mssh]
command = "/absolute/path/to/mcp_ssh/bin/mssh"
args = ["mcp", "serve", "--preset", "minimal"]
```

使用自定义数据目录时，生成命令同时传入 `--data-dir /绝对路径`，它会自动加入 args；手动配置也可以在 args 末尾追加 `"--data-dir", "/绝对路径"`。重新加载客户端，让客户端通过 stdio 启动 `mssh mcp serve`。首次可要求 Agent “只列出 MSSH 已登记的主机，不连接、不执行命令”，与 `mssh host list` 对照。预设决定工具展示范围，授权仍由 Daemon 策略决定。

### 其他 MCP 客户端注册

CLI 支持生成以下配置；替换 TARGET 为表中的标识。生成只打印内容，不会修改客户端配置。

```sh
mssh mcp config --client TARGET --command /absolute/path/to/mssh --preset debug
```

|客户端标识|如何使用输出|
|---|---|
|codex|合并 TOML 到 Codex 配置|
|claude-code|在 Bash/Zsh 中核对并执行输出的 claude mcp add 命令；Windows 可在客户端配置界面手工填写命令及参数|
|claude-desktop|合并 JSON 的 mcpServers 项；macOS 通常为 ~/Library/Application Support/Claude/claude_desktop_config.json，Windows 为 %APPDATA%/Claude/claude_desktop_config.json|
|cursor|合并 JSON 的 mcpServers 项到 .cursor/mcp.json（工作区）或 ~/.cursor/mcp.json（用户）|
|vscode|当前 Copilot 使用便携 mcpServers 格式，合并到工作区根 .mcp.json 或 Copilot 用户 mcp-config.json；也可通过 Agent Customizations 添加 Command (stdio)|
|generic、internal|把 mcpServers.mssh 的 command 和 args 填入实际客户端的 stdio 配置|

VS Code 旧版 Local 的 .vscode/mcp.json 使用顶层 servers（不是 mcpServers）；不要直接混用。参见 [VS Code MCP 配置参考](https://code.visualstudio.com/docs/agents/reference/mcp-configuration)。客户端版本、执行主机和配置目录有差异，以实际客户端设置为准。

首次注册成功后，在客户端确认 mssh Server 已连接、能列出工具。正常使用由客户端启动 `mssh mcp serve`，不需要另外手工启动此命令；但本地 Daemon 必须运行。若客户端在容器、远程开发机等其他环境执行，二进制路径和 Daemon 必须在对应执行环境可达。

预设：minimal 适合只读发现；debug 是默认 12 工具；full 暴露全部 24 个工具。可以重新生成配置并重启客户端更换预设。**工具可见不等于拥有操作权限。** 用 `mssh mcp serve --help` 查看选择项，完整工具和参数以 [MCP 接口](protocol/mcp-tools.md) 与内置 Skill 为准。

### 安装 Agent 使用 Skill

请使用包含当前 Skill 的新构建版本，不要从旧二进制提取旧文档。MCP 配置和 Skill 是两个独立步骤：工具由 `mcp serve` 发布，Skill 教 Agent 如何调用，并不会授予额外权限。

```sh
mssh mcp skills list
mssh mcp skills show mssh
mssh mcp skills install --dir /absolute/path/to/client/skills
```

省略 `--dir` 时安装到 `<data-dir>/skills`（默认 `~/.mssh/skills`），**不保证客户端自动发现这个目录**。显式 `--dir` 使用实际 Agent 客户端的 Skills 目录（例如 Codex 的用户 Skills 目录；具体路径以客户端配置为准），已有定制 Skill 请先备份，因为不同内容的同名内置文件会被更新。安装会写入六套 Skills，无须 Daemon 或远端连接。Windows PowerShell 使用该客户端实际的绝对路径。也可只将 [主 Skill](../internal/skills/mssh/SKILL.md) 放入客户端的 `mssh/SKILL.md`。

主 Skill 是自包含的，包含 24 个 MCP 注册工具的选择表、实参示例、身份/租约/审批、日志和传输、计划/集群/编排、错误恢复及验收回执；其余五个为场景辅助。首次加载后让 Agent 只执行 `mssh_discover overview`，判断实际预设与可见资源，避免直接连接或执行命令。

## 6. 排错与退出

|现象|处理|
|---|---|
|`daemon connection failed`|检查终端 A 是否仍运行，核对系统用户、数据目录和二进制版本。|
|找不到主机|运行 `mssh config sources`、`mssh config validate` 和 `mssh host list`，检查顶层 hosts 和当前配置来源。|
|认证失败或凭据锁定|检查 `mssh daemon status`、`mssh credential list` 和启动 Daemon 的终端中的 SSH Agent。必要时交互解锁。|
|需要容器、集群、批量任务或备份|分别查看 `mssh container --help`、`mssh k8s --help`、`mssh batch --help`、`mssh backup --help`。|

退出前检查任务和传输状态，关闭不再使用的会话。用 `mssh daemon lock` 锁定凭据库，或用 `mssh daemon stop` 停止服务。紧急情况下 `mssh daemon emergency-stop` 会冻结调度、撤销租约并尝试停止任务，仍需核对远端结果。

**验证范围**　已在 macOS arm64 临时目录验证源码构建、初始化、示例配置校验、文件凭据后端的 Daemon 启动与状态查询、列表查询、MCP stdio 零污染协议协商及 Codex 配置生成。注意：涉及人工专属管理的 RPC（`daemon stop`/`unlock`/`emergency-stop`、`approval approve/deny`、`client revoke`、`credential add/rotate/delete` 等）在生产 Daemon 中强制要求通过操作系统级人工确认（`vault.VerifySystemOperator`），无交互桌面确认时会被拒绝（前台运行的 `mssh daemon run` 可通过 `SIGINT`/`SIGTERM` 优雅停止）。未连接真实主机或执行远端写入，未验证真实客户端接入与真实 Windows/Linux 环境。源码仓库中的验收报告位于 docs/reports/phase-14/。

### 自定义 MCP 工具集合

按需只发布指定工具，以下命令生成 Codex 配置。直接启动时可将 `mcp config --client codex` 换为 `mcp serve`。

```sh
mssh mcp config --client codex --preset custom --tool mssh_discover --tool mssh_task
```

每个工具使用一个 `--tool`。自定义集合至少包含一个已知工具，不允许重复，也不能与覆盖启动参数的 `--arg` 混用。预设只决定工具清单，不改变 Daemon 授权或资源权限。

### MCP 查询主机和分组

在 `full` 或显式选择 `mssh_host` 的自定义预设中调用。查询不会建立 SSH 连接。以下为工具参数。

```json
{"action":"list","group":"lab","offset":0,"limit":20}
```

`list` 返回可见主机，`group` 返回去重排序的分组名称。可用 `name` 精确匹配登记名，`group` 匹配直接分组及上级分组。先筛选后分页，默认每页 50 项，最多 500 项，`total` 为筛选后的总数。Daemon 的 `host.list` 按客户端的 `host.read` 权限过滤，无法查看的跳板链不会展示。

### MCP 查询凭据引用

在 `full` 或显式选用 `mssh_credential_list` 的自定义预设中，可传 `{"target":"lab","stage":"ssh","offset":0,"limit":20}`。目标和认证阶段均可省略。结果仅含授权引用的名称、类型、目标、用户、阶段和更新时间。锁定时返回 `CREDENTIAL_LOCKED`。未绑定、主机不可见、需要另行审批或被拒绝的引用不会因列表查询而获得授权。该工具不接受密码、密钥或写操作。

## 用本地终端管理凭据

默认 debug 和 operations 模式允许人工 CLI 管理，策略还需允许 host.read 和 credential.manage。MCP 客户端不能调用凭据新增、轮换、删除或后端查询。下面的 lab 和 tester 对应前文示例。

```sh
mssh credential add lab-login --target lab --user tester
mssh credential list
```

文件库后端按隐藏提示依次输入库主口令和新秘密。系统钥匙串后端无需库主口令，但每次新增、轮换、删除都要通过操作系统弹窗由操作者确认：macOS 请求管理员授权，Linux 请求 polkit 授权；拒绝、取消、无法验证或验证失败都会拒绝操作，不写入也不删除。系统钥匙串后端提交非空库主口令会返回 `INVALID_ARGUMENT`，不会把口令当作身份证明，也不会静默忽略。Windows Credential Manager 使用系统凭据提示验证同一账户，当前已有实现但尚无真实 Windows 原生验收记录；不能将交叉构建等同于原生通过。

禁止通过命令行或管道传入秘密，命令要求交互式终端。默认阶段为 ssh，指定其他阶段可用 `--stage su` 或 `--stage sudo`。默认类型为 password，其他类型见 `mssh credential add --help`。private_key 按提示逐行输入 PEM，包含结束行，最多 64 KiB。相同名称和类型不能重复新增。新增不会自动修改主机的凭据引用。

### 轮换本地凭据

`mssh credential rotate lab-login --target lab --user tester` 会再次验证主口令（文件库）或要求操作者重新确认系统钥匙串弹窗，并要求输入新秘密。名称、类型、主机、用户、阶段必须与现有记录完全一致。保存失败时保留旧值。此操作仅更新本地凭据存储，远端密码和已建立的 SSH 会话保持不变。

### 删除本地凭据

`mssh credential delete lab-login --target lab --user tester` 要求重新输入主口令（文件库）或通过系统钥匙串的操作者验证，核对终端显示的绑定并键入大写 `DELETE`。其他输入取消操作。当前加载的主机、登录步骤或交互分支中仍有同名引用时，命令返回冲突及引用数量，保留记录；引用冲突只在操作者确认与验证之后报告，验证未通过不会泄露引用状态。检查范围包含 `${credential:lab-login}` 模板，按名称保守匹配，不扫描未加载的配置。删除前请先修改引用并确认 Daemon 已载入新配置。

### 会话文件目标限制

文件或传输目标携带 `session` 时不能省略主机，不能指定本机或同时覆盖用户、端口。通过 Daemon 的文件列表、属性、预览和搜索接口可用首层 SSH 会话读取。目标示例为 `{"host":"lab","session":"会话ID","path":"/var/log/app.log"}`。要求登记主机名、登录用户与当前配置一致，调用者持有有效控制租约，远端开启 SFTP，并通过文件读取策略和路径检查。读取会在空闲终端核验身份。切换用户、丢失租约或通道不可用时停止。

首层会话还可执行文件编辑和结构化编辑，需要 file.write 权限和与远端 UID 一致的父目录属主。写临时文件和替换原文件前会复核租约与身份。若服务端明确不支持 fsync，则关闭临时文件后回读核对长度和 SHA-256，无法保证断电持久性。

同步单文件复制可在来源或目标指定首层会话。两端都需允许 file.transfer。会话目标的父目录必须已存在。替换前会重新核验会话，撤销租约会阻止发布。

本地与首层会话间上传下载，或两个首层会话间通过 Daemon 中继单文件，均可设置 `async: true`。暂停后恢复时重新校验两端授权、会话与原租约，校验临时文件前缀，不匹配则从头开始。租约失效后请重新提交作业。暂停或失败可能保留独立的 `.mssh-part-*` 部分文件。异步上传会检查部分文件属主，续传定位到已校验的字节偏移，上传和下载均在替换前回读完整文件并核对长度及摘要。普通 SSH 文件目标不带 `session`，其身份与交互会话中切换后的用户相互独立。

双会话异步中继要求两个目标各自指定登记主机、会话 ID 和路径。任一端切换用户、关闭或重新获取租约后，旧作业不能恢复。

异步传输作业归提交时的客户端注册身份所有。请使用同一注册身份查询、暂停、恢复或取消。其他客户端的列表中不会出现这些任务，直接访问对应 ID 返回 `NOT_FOUND`。重新注册即使沿用原名称也会获得不同身份。

取消运行中或暂停的会话传输作业时，Daemon 会复核原租约和目标权限，仅清理该作业的部分文件。权限失效或清理失败时，作业状态为 `cancelled`，错误信息含 `cleanup incomplete`。此时部分文件可能仍保留，不会使用新租约自动重试删除。

会话中继绑定提交时的连接与身份。断线重连、切换用户后再切回原身份，都会使旧作业失效。此时请先核对目标和作业状态，按当前身份重新提交。

### 切换用户后预览小文件

已通过 su 或 sudo 进入目标用户时，Daemon 的 `file.read` 请求可显式核对当前身份。

```json
{"target":{"host":"lab","session":"会话ID","user":"appuser","path":"/var/log/app.log"},"mode":"tail","lines":20}
```

这里的 user 必须与已验证的当前用户一致。读取需要控制租约并重新按当前身份授权，需要审批时通过顶层 `approval_id` 携带批准记录。只允许已配置范围内的规范绝对路径，不接受符号链接。文件大小上限取 256 KiB 和配置读取上限中的较小值。远端需支持 sh、whoami、hostname、readlink -f、wc、head -c 和 base64。预览结果仅返回给调用方，终端订阅与回放不收录探测响应。切层后的有界编辑与传输均已开放，但都只使用当前已验证的切换层身份，不会回退到 SSH 登录用户；离开该层、断线重连后更深层丢失或租约失效时，相关请求会被拒绝。

### CLI 会话文件操作

先确保同一个 CLI 客户端持有对应会话的控制租约。替换下列示例中的会话 ID 和主机名。

```sh
mssh file read lab:/var/log/app.log --session SESSION_ID --mode tail --lines 20
mssh file read lab:/var/log/app.log --session SESSION_ID --user appuser --approval APPROVAL_ID
mssh upload ./input.txt lab:/tmp/input.txt --session SESSION_ID --async
mssh download lab:/tmp/input.txt ./copy.txt --session SESSION_ID
mssh transfer copy lab:/tmp/input.txt sink:/tmp/copy.txt --source-session SOURCE_ID --destination-session DEST_ID --async
mssh upload ./input.bin lab:/home/appuser/input.bin --session SESSION_ID --user appuser --overwrite --async --preserve-mode --rate-limit 1048576 --approval APPROVAL_ID
mssh download lab:/home/appuser/output.bin ./output.bin --session SESSION_ID --user appuser --overwrite --approval APPROVAL_ID
mssh transfer copy lab:/home/appuser/a.bin sink:/home/appuser/b.bin --source-session SOURCE_ID --destination-session DEST_ID --user appuser --async --rate-limit 1048576 --approval APPROVAL_ID
```

首层会话的 `file list`、`stat`、`search`、`edit`、`structured-edit` 也支持 `--session`。切换用户后支持 `file read`、`file edit`、`file structured-edit` 以及针对该层的 `upload`、`download` 和 `transfer copy`，必须同时提供 `--user` 核对当前已验证身份。切层传输只访问规范绝对路径下的普通文件，逐块通过当前活动层的有界前台探测读写并复核 `whoami`、`hostname`、属主、路径和租约；数据内容不进入命令历史、终端回放或审计。异步作业支持进度、暂停、恢复和取消，恢复前复核已有分块的前缀摘要；源或目标任一端身份、层、路径或授权不再匹配时立即拒绝且不发布目标文件，取消或失败时清理本次私有暂存文件。同步会话传输与首层一致不接受 `--resume`；异步作业自动使用私有暂存名续传。两端 `--user` 必须分别与各自已验证的切换层用户一致。有界编辑（单文件上限 256 KiB）在替换前重新校验身份、属主、路径、租约和原始内容摘要，审批绑定会话、目标用户、操作与修改前后的 SHA-256；文件内容只进入前台有界探测，不写入命令历史、回放、审计或备份差异以外的输出。首次提交可省略 `--approval`，按返回的审批流程处理：

```sh
mssh file edit lab:/home/appuser/app.conf --session SESSION_ID --user appuser --overwrite --content @app.conf --backup --approval APPROVAL_ID
mssh file structured-edit lab:/home/appuser/config.json name --session SESSION_ID --user appuser --value '"new"' --backup --approval APPROVAL_ID
```

### MCP 会话参数

在已启用对应工具并持有会话控制租约的客户端中，调用 `mssh_file` 预览首层 SSH 会话上的文件。

```json
{"action":"read","host":"lab","session":"SESSION_ID","path":"/var/log/app.log","mode":"tail","lines":20}
```

切换用户后，在同一请求中增加 `"user":"appuser"`，需要审批时提供 `approval_id`。`read`、`edit`、`structured_edit` 可用；`structured_edit` 用 `key_path` 指定文档内的点分键路径（省略时沿用 `path`），文件内容不进入审批主题。会话目标不支持删除、移动、建目录和历史恢复。

```json
{"action":"edit","host":"lab","session":"SESSION_ID","user":"appuser","path":"/home/appuser/app.conf","overwrite":true,"content":"...","backup":true,"approval_id":"APPROVAL_ID"}
{"action":"structured_edit","host":"lab","session":"SESSION_ID","user":"appuser","path":"/home/appuser/config.json","key_path":"name","value":"new","backup":true,"approval_id":"APPROVAL_ID"}
```

调用 `mssh_transfer` 在两个会话间异步中继，使用返回的作业 ID 查询进度（使用 `jobs`、`job_get`、`job_pause`、`job_resume`、`job_cancel` 动作）。切换层后的会话在目标对象中提供与已验证层一致的 `user` / `to_user`；任一端不匹配、层已退出、重连后深层未重新进入或租约失效都会拒绝，不回退到 SSH 登录用户。

```json
{"action":"copy","host":"lab","session":"SOURCE_ID","path":"/home/appuser/input.bin","to_host":"sink","to_session":"DEST_ID","to_user":"appuser","to_path":"/home/appuser/copy.bin","async":true,"resume":true,"rate_limit":1048576,"overwrite":true,"approval_id":"APPROVAL_ID"}
```

`mssh_transfer` 的 `copy` 对本地与会话端点组合同样适用（例如本地上传到已切换层的会话）。

本地端省略对应主机和会话字段。仅 `copy` 支持顶层 `session` 和 `to_session`。显式空值会被拒绝。
