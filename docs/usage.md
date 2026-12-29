# MSSH 当前使用指南

适用于 2026-12-29 开发版 `0.1.0-dev`，包含本地提交 `8d24c05` 和 `4e67404` 的 Watch 更新。MSSH 由本地 Daemon 管理会话、任务和审批。命令行与 MCP 客户端连接同一个 Daemon。只想在本机试用时，完成第一节即可，无需 SSH 服务器。

## 1. 从源码启动

以下命令适用于 macOS 或 Linux 的 Bash、Zsh。准备 Git 和 Go 1.27.5，首次构建需要能取得 Go 依赖。已有源码时直接在项目根目录执行构建命令。

```sh
git clone --branch main https://github.com/nasyuu/mcp_ssh.git
cd mcp_ssh
go build -o ./bin/mssh ./cmd/mssh
export PATH="$PWD/bin:$PATH"
mssh version
```

每个新终端都要在项目根目录重新执行上面的 `export PATH`，或直接使用 `./bin/mssh`。以下示例使用默认数据目录 `~/.mssh`。已有配置时跳过初始化。若要隔离试用，给每条命令加同一个 `--data-dir /绝对路径`，包括 MCP 启动参数。

**终端 A** 首次初始化后，在前台保持 Daemon 运行。

```sh
mssh init --non-interactive
mssh config validate
mssh daemon run
```

**终端 B** 用同一系统用户检查服务。

```sh
mssh daemon status
mssh host list --output json
mssh session list
mssh task list
mssh approval list
```

看到 `daemon: running` 表示本地通信正常。新配置默认是 `readonly`，凭据库可能显示 `locked`，未添加主机时列表为空。可运行 `mssh doctor` 诊断本机环境。只有明确获准探测已登记主机时才使用 `--remote-probe`。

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

省略 `--preset` 时使用 `debug` 的 12 个工具，`mssh_discover` 的 overview 返回实际预设。之前依赖默认全量工具的客户端应显式传入 `--preset full`。下例主动选择 `minimal`。

先启动 Daemon，确认客户端与 Daemon 使用同一系统用户和数据目录。在项目根目录生成 Codex 配置片段。

```sh
mssh mcp config --client codex --command "$PWD/bin/mssh" --preset minimal
```

将输出合并到 Codex 的 TOML 配置中。已有同名段时更新原段，避免重复。实际路径以本机生成结果为准。

```toml
[mcp_servers.mssh]
command = "/absolute/path/to/mcp_ssh/bin/mssh"
args = ["mcp", "serve", "--preset", "minimal"]
```

使用自定义数据目录时，在 `args` 末尾追加 `"--data-dir", "/绝对路径"`。重新加载客户端，让客户端通过 stdio 启动 `mssh mcp serve`。首次可要求 Agent “只列出 MSSH 已登记的主机，不连接、不执行命令”，与 `mssh host list` 对照。预设决定工具展示范围，授权仍由 Daemon 策略决定。

`--client` 也支持 `claude-code`、`claude-desktop`、`cursor`、`vscode`、`internal`、`generic`。生成配置不会自动安装或启动客户端。用 `mssh mcp serve --help` 查看预设。

## 6. 排错与退出

|现象|处理|
|---|---|
|`daemon connection failed`|检查终端 A 是否仍运行，核对系统用户、数据目录和二进制版本。|
|找不到主机|运行 `mssh config sources`、`mssh config validate` 和 `mssh host list`，检查顶层 hosts 和当前配置来源。|
|认证失败或凭据锁定|检查 `mssh daemon status`、`mssh credential list` 和启动 Daemon 的终端中的 SSH Agent。必要时交互解锁。|
|需要容器、集群、批量任务或备份|分别查看 `mssh container --help`、`mssh k8s --help`、`mssh batch --help`、`mssh backup --help`。|

退出前检查任务和传输状态，关闭不再使用的会话。用 `mssh daemon lock` 锁定凭据库，或用 `mssh daemon stop` 停止服务。紧急情况下 `mssh daemon emergency-stop` 会冻结调度、撤销租约并尝试停止任务，仍需核对远端结果。

**验证范围**　已在 macOS arm64 临时目录验证源码构建、初始化、示例配置校验、文件凭据后端的 Daemon 启停、列表查询及 Codex 配置生成。未连接真实主机或执行远端写入，未验证真实客户端接入。开发版尚未完成独立验收，详见[交付报告](reports/phase-14/README.md)和[规模复测](reports/phase-14/scale.md)。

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

文件库后端按隐藏提示依次输入库主口令和新秘密。系统钥匙串后端无需库主口令，但每次新增、轮换、删除都要通过操作系统弹窗由操作者确认：macOS 请求管理员授权，Linux 请求 polkit 授权；拒绝、取消、无法验证或验证失败都会拒绝操作，不写入也不删除。系统钥匙串后端提交非空库主口令会返回 `INVALID_ARGUMENT`，不会把口令当作身份证明，也不会静默忽略。Windows Credential Manager 的写入验证尚未实现，当前一律拒绝，不能视为已验证支持。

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

调用 `mssh_transfer` 在两个会话间异步中继，使用返回的作业 ID 查询进度（查询、暂停、恢复、取消沿用 `transfer_job` 动作）。切换层后的会话在目标对象中提供与已验证层一致的 `user` / `to_user`；任一端不匹配、层已退出、重连后深层未重新进入或租约失效都会拒绝，不回退到 SSH 登录用户。

```json
{"action":"copy","host":"lab","session":"SOURCE_ID","path":"/home/appuser/input.bin","to_host":"sink","to_session":"DEST_ID","to_user":"appuser","to_path":"/home/appuser/copy.bin","async":true,"resume":true,"rate_limit":1048576,"overwrite":true,"approval_id":"APPROVAL_ID"}
```

`mssh_transfer` 的 `copy` 对本地与会话端点组合同样适用（例如本地上传到已切换层的会话）。

本地端省略对应主机和会话字段。仅 `copy` 支持顶层 `session` 和 `to_session`。显式空值会被拒绝。
