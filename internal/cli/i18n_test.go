package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestInterfaceLanguage(t *testing.T) {
	dir := t.TempDir()
	run := func(lang string, args ...string) string {
		t.Helper()
		t.Setenv("MSSH_LANG", lang)
		var out bytes.Buffer
		root := NewRoot(strings.NewReader(""), &out, &out)
		root.SetArgs(append([]string{"--data-dir", dir}, args...))
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	for _, tc := range []struct{ lang, args, want string }{
		{"zh-CN", "--help", "面向运维人员"},
		{"en", "--lang zh-CN --help", "可用命令"},
		{"zh-CN", "--lang en --help", "Available Commands"},
		{"en", "config --lang zh-CN --help", "验证所有配置来源"},
		{"zh-CN", "config validate", "配置有效"},
		{"zh-CN", "help config", "数据目录"},
	} {
		if got := run(tc.lang, strings.Fields(tc.args)...); !strings.Contains(got, tc.want) {
			t.Errorf("%s missing %s", tc.args, tc.want)
		}
	}
	for _, args := range [][]string{{"version"}, {"config", "show", "--output", "json"}} {
		if run("en", args...) != run("zh-CN", args...) {
			t.Errorf("%v changed machine output", args)
		}
	}
}

func TestRestoreConfirmationLanguage(t *testing.T) {
	var out bytes.Buffer
	root := NewRoot(strings.NewReader(""), &out, &out)
	root.SetArgs([]string{"--lang", "zh-CN", "backup", "restore", "fixture.tar.gz"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "覆盖本地数据") || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("confirmation: %v", err)
	}
}
