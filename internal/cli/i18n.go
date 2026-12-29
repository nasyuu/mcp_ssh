package cli

import (
	"bytes"
	"io"
	"os"
	"strings"

	"mssh/internal/i18n"

	"github.com/spf13/cobra"
)

// Help runs before Cobra's PersistentPreRunE, so resolve the flag here too.
func (g *globalFlags) interfaceLanguage() i18n.Lang {
	if g.lang != "" {
		lang, _ := i18n.Normalize(g.lang)
		return lang
	}
	return i18n.Detect(os.Getenv)
}

func (g *globalFlags) humanLanguage() i18n.Lang {
	if g.output == "table" || g.output == "text" {
		return g.interfaceLanguage()
	}
	return i18n.EN
}

// Keep Cobra's layout, command syntax, defaults and examples intact. Only
// translate static descriptions in the generated help, never command output.
func (g *globalFlags) localizeHelp(root *cobra.Command) {
	help := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		lang := g.interfaceLanguage()
		if lang != i18n.ZhCN {
			help(cmd, args)
			return
		}
		var buf bytes.Buffer
		out := cmd.OutOrStdout()
		cmd.SetOut(&buf)
		defer cmd.SetOut(out)
		help(cmd, args)
		pairs := []string{
			"Available Commands:", "可用命令：", "Global Flags:", "全局选项：", "Flags:", "选项：", "Usage:", "用法：", "Examples:", "示例：",
			"Aliases:", "别名：", "help for ", "显示帮助：", "Use \"", "使用 \"", "\" for more information about a command.", "\" 查看命令详情。",
			"UI language: en or zh-CN (default from MSSH_LANG and the system locale)", i18n.T(lang, "cli.flag.lang") + "（默认使用 MSSH_LANG 和系统语言）",
			"override a configuration value for this invocation (dotted.path=value)", "覆盖本次调用的配置值（dotted.path=value）",
		}
		for _, key := range []string{"cli.root.short", "cli.flag.output", "cli.flag.data-dir"} {
			pairs = append(pairs, i18n.T(i18n.EN, key), i18n.T(lang, key))
		}
		for _, c := range append([]*cobra.Command{cmd}, cmd.Commands()...) {
			if s := chineseDescriptions[strings.TrimPrefix(c.CommandPath(), "mssh ")]; s != "" && c.Short != "" {
				pairs = append(pairs, c.Short, s)
			}
		}
		_, _ = io.WriteString(out, strings.NewReplacer(pairs...).Replace(buf.String()))
	})
}

var chineseDescriptions = map[string]string{
	"approval": "查看并处理审批请求", "archive": "创建与解压归档", "audit": "导出并验证审计日志", "backup": "创建、查看、验证及恢复本地备份",
	"batch": "对已确定的主机批量操作", "capture": "创建、查看与导出诊断记录", "client": "查看或撤销已注册的客户端", "command": "运行守护进程配置的快捷命令",
	"completion": "生成 zsh、bash、fish 或 PowerShell 补全脚本", "config": "查看、验证、导入与导出配置", "connect": "连接主机，也可使用 mssh <host>", "container": "管理容器运行时（Docker、Podman、containerd）",
	"credential": "管理凭据并查看引用", "daemon": "运行并管理用户守护进程", "diagnose": "收集主机关联诊断信息", "diff": "比较本地或远端文件",
	"doctor": "检查协议、权限、工具、凭据和登录路径", "download": "下载远端文件", "emergency": "紧急锁定、解锁与停止", "exec": "在主机或会话中执行命令",
	"file": "读取、搜索与编辑本地或远端文件", "helm": "管理 Helm 发布", "help": "显示命令帮助", "host": "查看或修改已注册的主机", "init": "创建 MSSH 数据目录和初始配置",
	"k8s": "通过 kubectl 操作 Kubernetes", "kustomize": "构建、比较与应用 Kustomize 配置", "log": "查询与跟踪主机日志", "mcp": "启动 MCP 服务并生成客户端配置",
	"migrate": "预览与应用配置及数据库迁移", "plan": "创建、查询、执行或取消已冻结的变更计划", "repl": "进入交互式命令行，支持本地和远端上下文、历史及补全",
	"service": "管理 SSH、systemd、Kubernetes 和 Compose 服务配置", "session": "管理会话、终端控制与交接", "share": "导出、预览、比较与导入脱敏配置包",
	"shell": "打开会话并连接交互式终端", "sync": "比较与同步目录", "task": "查看、等待或取消任务", "transfer": "复制文件、管理异步传输与归档",
	"tui": "进入终端界面，管理主机、会话、传输、日志、审批、接管与急停", "tunnel": "管理本地、远端和 SOCKS5 端口转发",
	"update": "离线验证与安装发行包，也可显式指定下载地址", "upload": "上传本地文件", "version": "显示版本", "workflow": "管理支持回滚与人工审批的多步工作流",
	"config validate": "验证所有配置来源", "config show": "显示生效配置", "config export": "导出生效配置（JSON 或 YAML）", "config sources": "按优先级列出配置来源", "config schema": "显示配置的 JSON Schema", "config import": "向用户层导入配置文件，保留凭据引用",
}
