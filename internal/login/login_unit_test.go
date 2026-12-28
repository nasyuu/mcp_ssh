package login

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/host"
	"mssh/internal/vault"
)

func TestParseIdentity(t *testing.T) {
	cases := []struct {
		out  string
		want string
		ok   bool
	}{
		{"ops\n", "ops", true},
		{"  app-user_01  \r\n", "app-user_01", true},
		{"", "", false},
		{"\n\n", "", false},
		{"ops\nroot\n", "", false},  // more than one identity is not an identity
		{"ops extra\n", "", false},  // whitespace inside the token
		{"ops\x1b[0m\n", "", false}, // control characters
		{"bad\xff\n", "", false},    // invalid UTF-8
		{strings.Repeat("a", 256), "", false},
	}
	for _, c := range cases {
		got, ok := parseIdentity(c.out)
		if got != c.want || ok != c.ok {
			t.Errorf("parseIdentity(%q) = %q, %v; want %q, %v", c.out, got, ok, c.want, c.ok)
		}
	}
}

func TestSSHCommand(t *testing.T) {
	cases := []struct {
		step config.LoginStep
		want string
		err  string
	}{
		{config.LoginStep{User: "ops", Host: "h1.example"}, "ssh -o StrictHostKeyChecking=yes ops@h1.example", ""},
		{config.LoginStep{User: "ops", Host: "10.0.0.5", Port: 22}, "ssh -o StrictHostKeyChecking=yes ops@10.0.0.5", ""},
		{config.LoginStep{User: "ops", Host: "db01", Port: 2222}, "ssh -o StrictHostKeyChecking=yes -p 2222 ops@db01", ""},
		{config.LoginStep{User: "ops", Host: "::1", Port: 2222}, "ssh -o StrictHostKeyChecking=yes -p 2222 ops@::1", ""},
		{config.LoginStep{User: "", Host: "h1"}, "", "invalid ssh user"},
		{config.LoginStep{User: "ops", Host: ""}, "", "invalid ssh host"},
		{config.LoginStep{User: "ops;id", Host: "h1"}, "", "invalid ssh user"},
		{config.LoginStep{User: "ops", Host: "h1 $(id)"}, "", "invalid ssh host"},
		{config.LoginStep{User: "ops", Host: "h1", Port: 70000}, "", "port 70000 out of range"},
	}
	for _, c := range cases {
		got, err := sshCommand(c.step)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("sshCommand(%+v) error = %v; want %q", c.step, err, c.err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("sshCommand(%+v) = %q, %v; want %q", c.step, got, err, c.want)
		}
	}
}

func TestExpandSend(t *testing.T) {
	refused := errors.New("vault refused")
	lookup := func(name string) ([]byte, error) {
		switch name {
		case "tok":
			return []byte("s3cr3t"), nil
		case "bad":
			return []byte("line1\nline2"), nil
		case "locked":
			return nil, refused
		}
		return nil, errors.New("no such credential")
	}
	cases := []struct {
		name  string
		text  string
		want  string
		err   string
		isErr error
	}{
		{"plain text", "echo hi\n", "echo hi\n", "", nil},
		{"placeholder", "user ${credential:tok}\n", "user s3cr3t\n", "", nil},
		{"two placeholders", "${credential:tok}:${credential:tok}\n", "s3cr3t:s3cr3t\n", "", nil},
		{"unknown placeholder", "${env:HOME}\n", "", "unknown placeholder", nil},
		{"empty reference", "${credential:}\n", "", "invalid credential placeholder", nil},
		{"unterminated", "${credential:tok\n", "", "unterminated placeholder", nil},
		{"missing reference", "${credential:nope}\n", "", "credential \"nope\"", nil},
		{"resolver error names the reference", "${credential:locked}\n", "", "credential \"locked\"", refused},
		{"secret with line break", "${credential:bad}\n", "", "line break", nil},
	}
	for _, c := range cases {
		got, err := expandSend(c.text, lookup)
		switch {
		case c.err != "":
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: error = %v; want it to contain %q", c.name, err, c.err)
			}
			if strings.Contains(err.Error(), "s3cr3t") {
				t.Errorf("%s: error leaks a secret: %v", c.name, err)
			}
			if c.isErr != nil && !errors.Is(err, c.isErr) {
				t.Errorf("%s: error %v does not wrap %v", c.name, err, c.isErr)
			}
		default:
			if err != nil || string(got) != c.want {
				t.Errorf("%s: expandSend = %q, %v; want %q", c.name, got, err, c.want)
			}
		}
	}
}

func TestSecretLine(t *testing.T) {
	line, err := secretLine([]byte("pw"))
	if err != nil || string(line) != "pw\n" {
		t.Fatalf("secretLine = %q, %v; want %q", line, err, "pw\n")
	}
	for _, bad := range []string{"a\nb", "a\rb", "a\x00b"} {
		if _, err := secretLine([]byte(bad)); err == nil {
			t.Errorf("secretLine(%q) accepted a secret with a line break", bad)
		}
	}
}

func TestCompileFailOn(t *testing.T) {
	pats, err := compileFailOn([]*regexp.Regexp{regexp.MustCompile("a")}, []string{"b", "c"})
	if err != nil || len(pats) != 3 {
		t.Fatalf("compileFailOn = %d patterns, %v; want 3", len(pats), err)
	}
	if _, err := compileFailOn(nil, []string{"("}); err == nil || !strings.Contains(err.Error(), `"("`) {
		t.Fatalf("compileFailOn(invalid) = %v; want an error naming the pattern", err)
	}
}

func TestEffectiveTimeout(t *testing.T) {
	cases := []struct {
		step, def, want time.Duration
	}{
		{0, 0, DefaultStepTimeout},
		{0, 5 * time.Second, 5 * time.Second},
		{2 * time.Second, 5 * time.Second, 2 * time.Second},
	}
	for _, c := range cases {
		if got := effectiveTimeout(c.step, c.def); got != c.want {
			t.Errorf("effectiveTimeout(%s, %s) = %s; want %s", c.step, c.def, got, c.want)
		}
	}
}

func TestExpectedHostName(t *testing.T) {
	cases := []struct {
		target host.Target
		want   string
	}{
		{host.Target{Name: "edge", Address: "10.0.0.1"}, "edge"},
		{host.Target{Name: "ops@10.0.0.1", Address: "10.0.0.1", Temporary: true}, "10.0.0.1"},
		{host.Target{Address: "10.0.0.1"}, "10.0.0.1"},
	}
	for _, c := range cases {
		if got := expectedHostName(c.target); got != c.want {
			t.Errorf("expectedHostName(%+v) = %q; want %q", c.target, got, c.want)
		}
	}
}

func TestStageForKind(t *testing.T) {
	if stageFor("ssh", vault.KindToken) != StageMFA || stageFor("su", vault.KindPassword) != StageSU || stageFor("sudo", vault.KindToken) != StageMFA {
		t.Fatal("stageFor does not map actions and kinds to the documented stages")
	}
}
