// Package i18n provides the human interface languages of MSSH (Q190).
// Protocol fields, command names and error codes are always English; only
// human-facing labels, help text and prompts pass through this package.
package i18n

import (
	"fmt"
	"strings"
)

// Lang is a supported interface language.
type Lang string

const (
	// EN is English.
	EN Lang = "en"
	// ZhCN is Simplified Chinese (China).
	ZhCN Lang = "zh-CN"
)

// Normalize maps a language tag onto a supported interface language.
func Normalize(s string) (Lang, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	t = strings.ReplaceAll(t, "_", "-")
	switch {
	case t == "":
		return EN, nil
	case t == "en" || strings.HasPrefix(t, "en-"):
		return EN, nil
	case t == "zh" || strings.HasPrefix(t, "zh-"):
		return ZhCN, nil
	}
	return "", fmt.Errorf("unsupported language %q (supported: en, zh-CN)", s)
}

// Detect picks the interface language from environment variables:
// MSSH_LANG wins, then LC_ALL, LC_MESSAGES and LANG. Unrecognized values fall
// back to English.
func Detect(getenv func(string) string) Lang {
	for _, key := range []string{"MSSH_LANG", "LC_ALL", "LC_MESSAGES", "LANG"} {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			continue
		}
		t := strings.ToLower(v)
		if t == "c" || t == "posix" {
			continue
		}
		if lang, err := Normalize(v); err == nil {
			return lang
		}
	}
	return EN
}

var catalog = map[Lang]map[string]string{
	EN: {
		"cli.restore.confirm":  "restore overwrites local data; pass --yes to confirm",
		"repl.context":         "Local commands (prefix ':' in a remote context to force local):",
		"repl.builtin":         "  history | !<n> (replay) | !<command> (local shell) | clear | help | exit",
		"repl.commands":        "Local MSSH commands:",
		"repl.remote-help":     "In a remote context plain lines are sent to the remote host or session;",
		"repl.prefix":          "prefix a line with ':' to run a local MSSH command instead.",
		"tui.heading":          "MSSH TUI  ",
		"tui.hosts-header":     "  NAME\tADDRESS\tUSER\tPROFILE\n",
		"tui.sessions-header":  "  ID\tHOST\tSTATUS\tUSER\tCLIENT\tCONTROL\n",
		"tui.tasks-header":     "  ID\tSTATUS\tTARGET\tCOMMAND\n",
		"tui.logs-header":      "  TIME\tKIND\tDATA\n",
		"tui.approvals-header": "  ID\tACTION\tSUBJECT\tREQUESTER\tSTATUS\n",
		"tui.empty-hosts":      "  (no hosts)\n",
		"tui.empty-sessions":   "  (no sessions)\n",
		"tui.empty-tasks":      "  (no tasks or transfers)\n",
		"tui.empty-logs":       "  (no events yet)\n",
		"tui.empty-approvals":  "  (no approvals)\n",
		"tui.help":             "1-5/tab switch  j/k select  r refresh  enter act  a/d approve/deny  H queue  h force takeover  x close  e emergency  q quit\n",
		"tui.stop-failed":      "emergency stop failed: ",
		"tui.affected":         "emergency stop, affected: %d",
		"tui.unconfirmed":      "\nunconfirmed: ",
		"tui.locked":           "vault locked",
		"tui.lock-failed":      "vault lock failed: ",
		"tui.refreshed":        "refreshed",
		"tui.cancelled":        "cancelled task ",
		"tui.closed":           "closed session ",
		"tui.requested":        "handover (%s) requested for %s",
		"tui.approve":          "approved approval %s",
		"tui.deny":             "denied approval %s",
		"cli.config.valid":     "configuration is valid",
		"cli.root.short":       "MSSH: an operations client for people and AI agents",
		"cli.flag.output":      "output format: table, text, json, jsonl, yaml, csv, markdown, quiet",
		"cli.flag.lang":        "interface language: en or zh-CN",
		"cli.flag.data-dir":    "data directory (default ~/.mssh)",
		"cli.progress":         "working…",
		"cli.done":             "done",
		"cli.notice":           "notice",
		"tui.title":            "MSSH console",
		"tui.hosts":            "Hosts",
		"tui.sessions":         "Sessions",
		"tui.transfers":        "Transfers",
		"tui.logs":             "Logs",
		"tui.approvals":        "Approvals",
		"tui.takeover":         "Takeover",
		"tui.emergency":        "Emergency stop",

		"tui.prompt":    "mssh> ",
		"repl.prompt":   "mssh [{target}]> ",
		"repl.local":    "local",
		"repl.remote":   "remote",
		"repl.unknown":  "unknown command",
		"repl.bye":      "bye",
		"confirm.title": "Confirmation required",
		"confirm.yes":   "y/N",
	},
	ZhCN: {
		"cli.restore.confirm":  "恢复将覆盖本地数据，请使用 --yes 确认",
		"repl.context":         "本地命令（远端上下文中请加前缀 : ）：",
		"repl.builtin":         "  history | !<n>（重放） | !<command>（本地 shell） | clear | help | exit",
		"repl.commands":        "本地 MSSH 命令：",
		"repl.remote-help":     "在远端上下文中，普通输入会发送至远端主机或会话。",
		"repl.prefix":          "以 : 开头可执行本地 MSSH 命令。",
		"tui.heading":          "MSSH 控制台  ",
		"tui.hosts-header":     "  名称\t地址\t用户\t配置\n",
		"tui.sessions-header":  "  ID\t主机\t状态\t用户\t客户端\t控制\n",
		"tui.tasks-header":     "  ID\t状态\t目标\t命令\n",
		"tui.logs-header":      "  时间\t类型\t数据\n",
		"tui.approvals-header": "  ID\t操作\t对象\t申请人\t状态\n",
		"tui.empty-hosts":      "  （暂无主机）\n",
		"tui.empty-sessions":   "  （暂无会话）\n",
		"tui.empty-tasks":      "  （暂无任务或传输）\n",
		"tui.empty-logs":       "  （暂无事件）\n",
		"tui.empty-approvals":  "  （暂无审批）\n",
		"tui.help":             "1-5/tab 切换  j/k 选择  r 刷新  enter 操作  a/d 批准/拒绝  H 排队  h 强制接管  x 关闭  e 急停  q 退出\n",
		"tui.stop-failed":      "急停失败：",
		"tui.affected":         "急停，受影响任务数：%d",
		"tui.unconfirmed":      "\n待确认：",
		"tui.locked":           "凭据库已锁定",
		"tui.lock-failed":      "锁定凭据库失败：",
		"tui.refreshed":        "已刷新",
		"tui.cancelled":        "已取消任务 ",
		"tui.closed":           "已关闭会话 ",
		"tui.requested":        "已请求交接（%s）会话 %s",
		"tui.approve":          "已批准请求 %s",
		"tui.deny":             "已拒绝请求 %s",
		"cli.config.valid":     "配置有效",
		"cli.root.short":       "MSSH：面向运维人员与 AI Agent 的运维客户端",
		"cli.flag.output":      "输出格式：table、text、json、jsonl、yaml、csv、markdown、quiet",
		"cli.flag.lang":        "界面语言：en 或 zh-CN",
		"cli.flag.data-dir":    "数据目录（默认 ~/.mssh）",
		"cli.progress":         "正在执行…",
		"cli.done":             "完成",
		"cli.notice":           "提示",
		"tui.title":            "MSSH 控制台",
		"tui.hosts":            "主机",
		"tui.sessions":         "会话",
		"tui.transfers":        "传输",
		"tui.logs":             "日志",
		"tui.approvals":        "审批",
		"tui.takeover":         "接管",
		"tui.emergency":        "急停",

		"tui.prompt":    "mssh(控制台)> ",
		"repl.prompt":   "mssh[{target}]> ",
		"repl.local":    "本地",
		"repl.remote":   "远程",
		"repl.unknown":  "未知命令",
		"repl.bye":      "再见",
		"confirm.title": "需要确认",
		"confirm.yes":   "y/否",
	},
}

// T translates key for lang. Missing keys fall back to English, and a
// missing key in both languages returns the key itself.
func T(lang Lang, key string, args ...any) string {
	if lang != ZhCN && lang != EN {
		lang = EN
	}
	msg, ok := catalog[lang][key]
	if !ok {
		msg, ok = catalog[EN][key]
	}
	if !ok {
		msg = key
	}
	if len(args) > 0 {
		return fmt.Sprintf(msg, args...)
	}
	return msg
}

// Keys returns the catalog keys (for tests and coverage checks).
func Keys() []string {
	set := map[string]bool{}
	for _, m := range catalog {
		for k := range m {
			set[k] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	return out
}
