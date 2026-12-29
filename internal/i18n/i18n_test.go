package i18n_test

import (
	"testing"

	"mssh/internal/i18n"
)

func TestNormalizeAndDetect(t *testing.T) {
	if l, err := i18n.Normalize("zh_CN.UTF-8"); err != nil || l != i18n.ZhCN {
		t.Fatalf("zh_CN: %v %v", l, err)
	}
	if l, err := i18n.Normalize("en-US"); err != nil || l != i18n.EN {
		t.Fatalf("en-US: %v %v", l, err)
	}
	if _, err := i18n.Normalize("fr"); err == nil {
		t.Fatal("expected error for unsupported language")
	}
	env := map[string]string{"LANG": "zh_CN.UTF-8", "MSSH_LANG": "en"}
	got := i18n.Detect(func(k string) string { return env[k] })
	if got != i18n.EN {
		t.Fatalf("MSSH_LANG must win: %v", got)
	}
	delete(env, "MSSH_LANG")
	if got := i18n.Detect(func(k string) string { return env[k] }); got != i18n.ZhCN {
		t.Fatalf("LANG zh: %v", got)
	}
	if got := i18n.Detect(func(string) string { return "" }); got != i18n.EN {
		t.Fatalf("fallback: %v", got)
	}
}

func TestTranslationsAndFallback(t *testing.T) {
	if i18n.T(i18n.EN, "cli.progress") == i18n.T(i18n.ZhCN, "cli.progress") {
		t.Fatal("zh-CN must be translated")
	}
	if i18n.T(i18n.EN, "cli.progress") != "working…" {
		t.Fatalf("en: %q", i18n.T(i18n.EN, "cli.progress"))
	}
	if i18n.T(i18n.ZhCN, "no.such.key") != "no.such.key" {
		t.Fatal("missing key fallback")
	}
	for _, k := range i18n.Keys() {
		if i18n.T(i18n.ZhCN, k) == i18n.T(i18n.EN, k) {
			t.Errorf("key %q missing zh-CN translation", k)
		}
	}
}
