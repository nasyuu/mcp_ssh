# 2026-12-30 仓库收尾核查

范围：主仓库 `10a97db` 及当前未提交的最终验收修复、Agent Skill、人工文档和发行包。本轮为清理与文档维护，未变更 SSH、Daemon 授权或远端执行语义，未运行真实环境，不重新宣称整仓正式签收。

## 清理结论

|对象|处理|
|---|---|
|主仓库源码（74 个 Go 包）|全仓构建、vet、staticcheck、golangci-lint 检查；没有证据证明存在可安全删除的生产模块。不以未被单一路径调用作为删除公共能力的依据。|
|历史需求、ADR、验收证据|保留；其中相同的小型静态检查文本属于不同验收批次，不能视作同一证据。没有发现完全重复的 Markdown 文件。|
|旧发行输出|核对两套清单、文件名和 SHA256 后，删除 `dist/` 中 dff4019 与 `dist/rc-10a97db/` 下旧生成物共 227,726,384 字节（不含源码、审计或个人数据）。|
|新发行候选| `dist/review-current/`，六种 OS/CPU 组合，1.0.0-rc.1，manifest 标记 10a97db-dirty；未签名、未发布。|
|同级 `mcp_ssh-wt`|25 个历史工作树，24 个无未跟踪文件；其中 qa-acceptance 的提交不是当前 HEAD 祖先，但 git cherry 显示等价补丁已合入。qa-07375dd 的 50 个未跟踪证据文件与主仓库归档逐字节一致。全部符合脚本预览规则。|
|同级 `mcp_ssh-antigravity-audit`|独立审计克隆，含未归档审计报告，不能直接删除。可完整移动至同级隐藏备份目录。|
|/private/tmp/mssh-codex-v1|工作树不在本次 Code 同级目录范围，保留。|

当前环境仅允许修改主仓库普通文件，不能修改同级目录及 Git 元数据。真实同级工作树与审计副本尚未移动或删除。

## 由操作者完成同级目录清理

需先关闭正在使用这些工作树的 Agent/终端。主仓库根目录，Python 3.9+：

```sh
python3 scripts/cleanup-worktrees.py
# 核对预览，再执行
python3 scripts/cleanup-worktrees.py --apply
git worktree list
```

脚本仅考虑主仓库登记在直接同级 mcp_ssh-wt 目录中的工作树；检查提交已合入或补丁等价、已跟踪/暂存/忽略/未跟踪状态。仅对已归档且字节一致的指定 QA 证据例外允许强制移除。不会删除分支。审计副本作为完整仓库（包含 .git 和未跟踪报告）移动到 `.mssh-cleanup-archive/<时间>/`。任何未知未跟踪或忽略文件均保留。隔离 Git 夹具已验证预览不修改、执行移除干净工作树、保留未跟踪文件与分支、移动完整审计副本；真实目录预览 25 个可清理。

## 人工文档与注册补强（Q168/Q171）

- `README.md` 为首次使用入口，`docs/usage.md` 为完整人工手册：三系统构建、离线 vendor、预构建发行、Daemon、主机配置、Codex/其他客户端、Skill、日常操作及排错。
- 更新过时 CLI 草案示例与 Windows Credential Manager 的实现说明（真实 Windows 原生验证仍未完成）。
- 修复 Claude Code POSIX 注册命令对 executable/参数中空格及 shell 元字符的引用；修正 VS Code portable mcpServers 配置位置提示，旧编辑器 servers 格式不混用。参考 [VS Code 配置参考](https://code.visualstudio.com/docs/agents/reference/mcp-configuration)。
- 发行包包含人工手册、主 Skill 文件、MCP 接口及游标/错误码文档。源码开发文档不属于二进制发行包。
- 测试先复现两个注册缺陷（FAIL），修复后 mcpconfig/skills 包通过；新候选 macOS arm64 的 version、隔离 init、config validate、Codex 自定义 data-dir 片段、带空格 Claude Code 路径片段、六套 Skill 列表验证通过。
- 客户端实际注册启动、Windows/Linux 原生运行及全量隔离网络测试仍需在允许相应环境中独立复验。当前不升级验收状态，不标正式发布 PASS。
