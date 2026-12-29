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
		"cli.root.short":    "MSSH: an operations client for people and AI agents",
		"cli.flag.output":   "output format: table, text, json, jsonl, yaml, csv, markdown, quiet",
		"cli.flag.lang":     "interface language: en or zh-CN",
		"cli.flag.data-dir": "data directory (default ~/.mssh)",
		"cli.progress":      "working…",
		"cli.done":          "done",
		"cli.notice":        "notice",
		"tui.title":         "MSSH console",
		"tui.hosts":         "Hosts",
		"tui.sessions":      "Sessions",
		"tui.transfers":     "Transfers",
		"tui.logs":          "Logs",
		"tui.approvals":     "Approvals",
		"tui.takeover":      "Takeover",
		"tui.emergency":     "Emergency stop",
		"tui.help":          "Keys: h hosts, s sessions, t transfers, l logs, a approvals, k takeover, x emergency stop, q quit",
		"tui.prompt":        "mssh> ",
		"repl.prompt":       "mssh [{target}]> ",
		"repl.local":        "local",
		"repl.remote":       "remote",
		"repl.unknown":      "unknown command",
		"repl.bye":          "bye",
		"confirm.title":     "Confirmation required",
		"confirm.yes":       "y/N",
	},
	ZhCN: {
		"cli.root.short":    "MSSH：面向运维人员与 AI Agent 的运维客户端",
		"cli.flag.output":   "输出格式：table、text、json、jsonl、yaml、csv、markdown、quiet",
		"cli.flag.lang":     "界面语言：en 或 zh-CN",
		"cli.flag.data-dir": "数据目录（默认 ~/.mssh）",
		"cli.progress":      "正在执行…",
		"cli.done":          "完成",
		"cli.notice":        "提示",
		"tui.title":         "MSSH 控制台",
		"tui.hosts":         "主机",
		"tui.sessions":      "会话",
		"tui.transfers":     "传输",
		"tui.logs":          "日志",
		"tui.approvals":     "审批",
		"tui.takeover":      "接管",
		"tui.emergency":     "急停",
		"tui.help":          "按键：h 主机，s 会话，t 传输，l 日志，a 审批，k 接管，x 急停，q 退出",
		"tui.prompt":        "mssh(控制台)> ",
		"repl.prompt":       "mssh[{target}]> ",
		"repl.local":        "本地",
		"repl.remote":       "远程",
		"repl.unknown":      "未知命令",
		"repl.bye":          "再见",
		"confirm.title":     "需要确认",
		"confirm.yes":       "y/否",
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
