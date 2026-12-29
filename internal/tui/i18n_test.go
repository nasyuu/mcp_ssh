package tui

import (
	"strings"
	"testing"

	"mssh/internal/i18n"
	"mssh/internal/wire"
)

func TestRenderLanguage(t *testing.T) {
	m := New(nil, nil, 100, 35)
	m.Lang = i18n.ZhCN
	m.hosts = []wire.HostInfo{{Name: "Sessions"}}
	for _, want := range []string{"1:主机", "2:会话", "Sessions", "e 急停", "q 退出"} {
		if !strings.Contains(m.Render(), want) {
			t.Errorf("missing %s", want)
		}
	}
}
