package repl

import (
	"strings"
	"testing"

	"mssh/internal/i18n"
)

func TestPromptLanguage(t *testing.T) {
	var out strings.Builder
	e := Engine{Lang: i18n.ZhCN, Out: &out}
	if e.Prompt() != "本地:mssh> " {
		t.Errorf("local: %s", e.Prompt())
	}
	e.SetContext(State{Host: "local", User: "remote"})
	if e.Prompt() != "远程:remote@local> " {
		t.Errorf("remote: %s", e.Prompt())
	}
	e.printHelp()
	if !strings.Contains(out.String(), "本地命令") {
		t.Error(out.String())
	}
}
