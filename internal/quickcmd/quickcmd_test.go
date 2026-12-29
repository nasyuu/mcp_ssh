package quickcmd

import (
	"strings"
	"testing"

	"mssh/internal/config"
)

func defs() []config.CommandParam {
	return []config.CommandParam{
		{Name: "unit", Type: config.ParamString, Required: true, Pattern: `^[A-Za-z0-9_.-]+$`},
		{Name: "lines", Type: config.ParamInt, Default: "50"},
		{Name: "follow", Type: config.ParamBool, Default: "false"},
		{Name: "level", Type: config.ParamEnum, Allowed: []string{"info", "error"}},
		{Name: "host", Type: config.ParamHost},
		{Name: "cred", Type: config.ParamSecret},
	}
}

func TestResolveParamsDefaultsAndTypes(t *testing.T) {
	got, err := ResolveParams(defs(), map[string]string{"unit": "nginx.service", "level": "error", "host": "node-a", "cred": "node-pass"}, func(h string) bool { return h == "node-a" })
	if err != nil {
		t.Fatalf("ResolveParams: %v", err)
	}
	if got["lines"] != "50" || got["follow"] != "false" || got["unit"] != "nginx.service" {
		t.Fatalf("unexpected resolved values: %v", got)
	}
}

func TestResolveParamsRejectsInvalid(t *testing.T) {
	cases := []struct {
		name   string
		values map[string]string
		want   string
	}{
		{"missing", map[string]string{"level": "info"}, "missing required parameter unit"},
		{"unknown", map[string]string{"unit": "a", "nope": "x"}, "unknown parameter nope"},
		{"bad int", map[string]string{"unit": "a", "lines": "ten"}, "invalid parameter lines"},
		{"bad enum", map[string]string{"unit": "a", "level": "debug"}, "invalid parameter level"},
		{"bad bool", map[string]string{"unit": "a", "follow": "maybe"}, "invalid parameter follow"},
		{"bad pattern", map[string]string{"unit": "a;rm"}, "invalid parameter unit"},
		{"unknown host", map[string]string{"unit": "a", "host": "ghost"}, "invalid parameter host"},
		{"raw secret rejected", map[string]string{"unit": "a", "cred": "my password"}, "invalid parameter cred"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ResolveParams(defs(), tc.values, func(h string) bool { return h == "node-a" })
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
			if strings.Contains(err.Error(), "my password") {
				t.Fatalf("error leaked secret value: %v", err)
			}
		})
	}
}

func TestRenderCommandQuotesAndRejectsSecrets(t *testing.T) {
	cmd := config.QuickCommand{
		Name:    "logs",
		Command: "journalctl -u {{unit}} -n {{ lines }}",
		Params:  defs()[:2],
	}
	got, err := RenderCommand(cmd, map[string]string{"unit": "nginx.service", "lines": "20"}, nil)
	if err != nil {
		t.Fatalf("RenderCommand: %v", err)
	}
	if got != "journalctl -u 'nginx.service' -n '20'" {
		t.Fatalf("rendered %q", got)
	}
	cmd.Params = append(cmd.Params, config.CommandParam{Name: "msg", Type: config.ParamString})
	cmd.Command = "echo {{msg}}"
	got, err = RenderCommand(cmd, map[string]string{"unit": "a", "msg": "x; touch /tmp/pwned"}, nil)
	if err != nil {
		t.Fatalf("RenderCommand injection: %v", err)
	}
	if got != `echo 'x; touch /tmp/pwned'` {
		t.Fatalf("injection not quoted: %q", got)
	}
	// A secret parameter must never be interpolated into a shell command.
	cmd.Params = append(cmd.Params, config.CommandParam{Name: "secret", Type: config.ParamSecret})
	cmd.Command = "login --token {{secret}}"
	if _, err := RenderCommand(cmd, map[string]string{"unit": "a", "msg": "m", "secret": "db-pass"}, nil); err == nil || !strings.Contains(err.Error(), "secret parameters") {
		t.Fatalf("want secret rejection, got %v", err)
	}
	cmd.Command = "echo {{unknown}}"
	if _, err := RenderCommand(cmd, map[string]string{"unit": "a", "msg": "m", "secret": "db-pass"}, nil); err == nil || !strings.Contains(err.Error(), "unknown parameter unknown") {
		t.Fatalf("want unknown placeholder error, got %v", err)
	}
}

func TestInstantiateProfileSecretPlaceholders(t *testing.T) {
	tmpl := config.LoginProfile{
		Name: "db-login",
		Steps: []config.LoginStep{
			{Action: "su", User: "{{targetUser}}", Send: "{{password}}", Credential: "{{cred}}"},
			{Action: "expect", Send: "sudo -u {{targetUser}} psql {{notes}}"},
		},
		Init: []string{"export APP={{targetUser}}"},
	}
	defs := []config.CommandParam{
		{Name: "targetUser", Type: config.ParamString, Required: true},
		{Name: "password", Type: config.ParamSecret},
		{Name: "cred", Type: config.ParamSecret},
		{Name: "notes", Type: config.ParamString, Required: true},
	}
	got, err := InstantiateProfile(tmpl, defs, map[string]string{"targetUser": "app", "password": "db-pass", "cred": "db-pass", "notes": "x"}, nil)
	if err != nil {
		t.Fatalf("InstantiateProfile: %v", err)
	}
	if got.Steps[0].User != "app" || got.Steps[0].Send != "${credential:db-pass}" || got.Steps[0].Credential != "db-pass" {
		t.Fatalf("unexpected step: %+v", got.Steps[0])
	}
	if got.Steps[1].Send != "sudo -u app psql x" || got.Init[0] != "export APP=app" {
		t.Fatalf("plain substitution failed: %+v %+v", got.Steps[1], got.Init)
	}

	// Secret in a non-secret field is rejected.
	bad := config.LoginProfile{Name: "bad", Steps: []config.LoginStep{{Action: "su", User: "{{password}}"}}}
	if _, err := InstantiateProfile(bad, defs, map[string]string{"password": "db-pass", "targetUser": "app", "notes": "x"}, nil); err == nil || !strings.Contains(err.Error(), "secret parameter") {
		t.Fatalf("want secret field rejection, got %v", err)
	}
	// A plain parameter must not smuggle a credential reference.
	smuggle := config.LoginProfile{Name: "smuggle", Steps: []config.LoginStep{{Action: "expect", Send: "{{notes}}"}}}
	if _, err := InstantiateProfile(smuggle, defs, map[string]string{"password": "db-pass", "targetUser": "app", "notes": "${credential:other}"}, nil); err == nil || !strings.Contains(err.Error(), "credential reference") {
		t.Fatalf("want credential-reference rejection, got %v", err)
	}
}

func TestTargetAllowed(t *testing.T) {
	cmd := config.QuickCommand{Name: "restart", Targets: []string{"node-a"}, Groups: []string{"web"}}
	if err := TargetAllowed(cmd, "node-a", nil); err != nil {
		t.Fatalf("explicit target rejected: %v", err)
	}
	if err := TargetAllowed(cmd, "node-b", []string{"web"}); err != nil {
		t.Fatalf("group target rejected: %v", err)
	}
	if err := TargetAllowed(cmd, "db-1", []string{"db"}); err == nil || !strings.Contains(err.Error(), "not allowed on target") {
		t.Fatalf("want target rejection, got %v", err)
	}
	if err := TargetAllowed(config.QuickCommand{Name: "any"}, "whatever", nil); err != nil {
		t.Fatalf("unconstrained command rejected: %v", err)
	}
}
