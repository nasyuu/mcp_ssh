package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"mssh/internal/wire"
)

type compBackend struct {
	wire.Backend
	hosts    []wire.HostInfo
	sessions []wire.SessionInfo
	hostErr  error
	sessErr  error
}

func (b *compBackend) HostList(context.Context) ([]wire.HostInfo, error) {
	return b.hosts, b.hostErr
}

func (b *compBackend) SessionList(context.Context, wire.SessionFilter) ([]wire.SessionInfo, error) {
	return b.sessions, b.sessErr
}

func compEnv(t *testing.T, backend wire.Backend, configBody string) (*env, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	if configBody != "" {
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(configBody), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := &bytes.Buffer{}
	e := newEnv(&globalFlags{dataDir: dir, output: "text"}, strings.NewReader(""), out, &bytes.Buffer{}, backend)
	return e, out
}

func TestCompletionScripts(t *testing.T) {
	e, out := compEnv(t, envBackend{}, "")
	root := &cobra.Command{Use: "mssh", Short: "test root"}
	cmd := e.newCompletionCmd(root)
	for _, shell := range []string{"zsh", "bash", "fish", "powershell"} {
		out.Reset()
		if err := cmd.RunE(cmd, []string{shell}); err != nil {
			t.Fatalf("%s completion: %v", shell, err)
		}
		if out.Len() == 0 {
			t.Fatalf("%s completion wrote nothing", shell)
		}
	}
	if err := cmd.RunE(cmd, []string{"tcsh"}); err == nil || !strings.Contains(err.Error(), "unsupported shell") {
		t.Fatalf("unsupported shell err = %v", err)
	}
}

func TestCompleteHostsAndAliases(t *testing.T) {
	cfg := "version: 1\nhosts:\n  - name: web1\n    address: 10.0.0.1\n    user: ops\n    aliases: [w1, web1]\n  - name: db\n    address: 10.0.0.2\n"
	be := &compBackend{hosts: []wire.HostInfo{
		{Name: "web1", Address: "10.0.0.1", User: "ops"},
		{Name: "db", Address: "10.0.0.2"},
	}}
	e, _ := compEnv(t, be, cfg)
	got, dir := e.completeHosts(nil, "")
	if dir != cobra.ShellCompDirectiveNoFileComp || len(got) != 3 {
		t.Fatalf("completeHosts all = %v, %v", got, dir)
	}
	joined := strings.Join(got, "\n")
	for _, want := range []string{"web1\tops@10.0.0.1", "w1\tops@10.0.0.1 (alias)", "db\t10.0.0.2"} {
		if !strings.Contains(joined, want) {
			t.Errorf("completeHosts missing %q in %q", want, joined)
		}
	}
	got, _ = e.completeHosts(nil, "w")
	if len(got) != 2 || !strings.Contains(got[0], "web1") || !strings.Contains(got[1], "w1") {
		t.Fatalf("completeHosts prefix = %v", got)
	}
	got, _ = e.completeHosts(nil, "zzz")
	if len(got) != 0 {
		t.Fatalf("completeHosts no match = %v", got)
	}
	// HostList failure is swallowed for completion.
	be.hostErr = errors.New("down")
	if got, _ := e.completeHosts(nil, ""); len(got) != 0 {
		t.Fatalf("completeHosts error = %v", got)
	}
	// No backend configured also fails soft.
	e2, _ := compEnv(t, nil, "")
	if got, _ := e2.completeHosts(nil, ""); len(got) != 0 {
		t.Fatalf("completeHosts nil backend = %v", got)
	}
	// Broken configured aliases are ignored.
	be.hostErr = nil
	e3, _ := compEnv(t, be, "version: 1\nhosts: [{name: web1, address: 10.0.0.1, bad: [}]\n")
	if got, _ := e3.completeHosts(nil, ""); len(got) != 2 {
		t.Fatalf("completeHosts bad config = %v", got)
	}
}

func TestCompleteUsersAndRegistration(t *testing.T) {
	cfg := "version: 1\nhosts:\n  - name: web\n    address: 10.0.0.1\n    user: ops\n    allowed_users: [admin, ops, app]\n    aliases: [w]\n  - name: other\n    address: 10.0.0.2\n    user: nobody\n"
	e, _ := compEnv(t, envBackend{}, cfg)
	if got, dir := e.completeUsers(&cobra.Command{}, nil, ""); len(got) != 0 || dir != cobra.ShellCompDirectiveNoFileComp {
		t.Fatalf("completeUsers no args = %v, %v", got, dir)
	}
	got, _ := e.completeUsers(&cobra.Command{}, []string{"w"}, "")
	if strings.Join(got, ",") != "admin,ops,app,ops" {
		t.Fatalf("completeUsers alias = %v", got)
	}
	got, _ = e.completeUsers(&cobra.Command{}, []string{"web"}, "a")
	if strings.Join(got, ",") != "admin,app" {
		t.Fatalf("completeUsers prefix = %v", got)
	}
	if got, _ := e.completeUsers(&cobra.Command{}, []string{"missing"}, ""); len(got) != 0 {
		t.Fatalf("completeUsers unknown host = %v", got)
	}
	eBad, _ := compEnv(t, envBackend{}, "version: 1\nhosts: [{name: x, bad: [}]\n")
	if got, _ := eBad.completeUsers(&cobra.Command{}, []string{"web"}, ""); len(got) != 0 {
		t.Fatalf("completeUsers bad config = %v", got)
	}
	cmd := &cobra.Command{Use: "x"}
	cmd.Flags().String("user", "", "")
	e.registerUserCompletion(cmd)
	if cmd.Flags().Lookup("user") == nil {
		t.Fatal("user flag missing")
	}
}

func TestCompleteSessions(t *testing.T) {
	be := &compBackend{sessions: []wire.SessionInfo{
		{ID: "s1", Status: "running", Host: "web"},
		{ID: "s2", Status: "closed", Host: "db"},
	}}
	e, _ := compEnv(t, be, "")
	got, dir := e.completeSessions(nil, "")
	if dir != cobra.ShellCompDirectiveNoFileComp || len(got) != 2 {
		t.Fatalf("completeSessions = %v, %v", got, dir)
	}
	if got[0] != "s1\trunning web" || got[1] != "s2\tclosed db" {
		t.Fatalf("completeSessions values = %v", got)
	}
	got, _ = e.completeSessionArg(nil, nil, "s2")
	if len(got) != 1 || !strings.HasPrefix(got[0], "s2") {
		t.Fatalf("completeSessionArg prefix = %v", got)
	}
	if got, _ := e.completeSessions(nil, "zzz"); len(got) != 0 {
		t.Fatalf("completeSessions no match = %v", got)
	}
	be.sessErr = errors.New("down")
	if got, _ := e.completeSessions(nil, ""); len(got) != 0 {
		t.Fatalf("completeSessions error = %v", got)
	}
	e2, _ := compEnv(t, nil, "")
	if got, _ := e2.completeSessions(nil, ""); len(got) != 0 {
		t.Fatalf("completeSessions nil backend = %v", got)
	}
}

func TestHasPrefix(t *testing.T) {
	if !hasPrefix("abc", "") || !hasPrefix("abc", "ab") || hasPrefix("a", "ab") || hasPrefix("abc", "b") {
		t.Fatal("hasPrefix unexpected results")
	}
}
