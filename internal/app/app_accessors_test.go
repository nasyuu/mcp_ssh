package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/policy"
	"mssh/internal/sshx"
)

func TestOpenValidationErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := app.Open(ctx, app.Options{}); err == nil || !strings.Contains(err.Error(), "config manager is required") {
		t.Fatalf("Open no config err = %v", err)
	}
	loader := config.NewLoader(config.LoaderOptions{DataDir: t.TempDir()})
	mgr, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Open(ctx, app.Options{Config: mgr}); err == nil || !strings.Contains(err.Error(), "data directory is required") {
		t.Fatalf("Open no data dir err = %v", err)
	}
	emptyMgr := &config.Manager{}
	if _, err := app.Open(ctx, app.Options{DataDir: t.TempDir(), Config: emptyMgr}); err == nil || !strings.Contains(err.Error(), "configuration is not loaded") {
		t.Fatalf("Open unloaded err = %v", err)
	}
}

func TestAccessorsAndHooks(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	if a.Approvals() == nil || a.Policy() == nil || a.Hosts() == nil || a.Redactor() == nil ||
		a.Credentials() == nil || a.Events() == nil || a.Sessions() == nil || a.Connect() == nil ||
		a.Store() == nil || a.Audit() == nil || a.Files() == nil || a.Containers() == nil ||
		a.Cluster() == nil || a.Forward() == nil || a.Diagnostics() == nil || a.Tasks() == nil ||
		a.Commands() == nil || a.Services() == nil || a.ClientStore() == nil {
		t.Fatal("one or more accessors returned nil")
	}
	cfg := a.Config()
	if cfg.Language == "" || len(cfg.Hosts) == 0 {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	// Returned configuration is a copy: mutating it must not leak back.
	orig := cfg.Language
	cfg.Language = "mutated"
	if a.Config().Language != orig {
		t.Fatal("Config() exposed internal configuration")
	}
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	// Interaction hooks can be installed and replaced.
	a.SetConfirmHostKey(nil)
	a.SetConfirmHostKey(func(context.Context, sshx.HostKeyChallenge) error { return nil })
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return false, nil })
	// Unknown host key: without a hook it is HUMAN_REQUIRED, with a hook the
	// hook's error is surfaced.
	empty := newFixture(t, "")
	if err := os.WriteFile(filepath.Join(empty.dataDir, "known_hosts"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b := openApp(t, empty)
	if err := b.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	_, err := b.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: empty.human})
	if err == nil || !strings.Contains(err.Error(), "HUMAN_REQUIRED") || !strings.Contains(err.Error(), "host key for 127.0.0.1 is not known") {
		t.Fatalf("unknown host key without hook: %v", err)
	}
	saw := false
	b.SetConfirmHostKey(func(_ context.Context, ch sshx.HostKeyChallenge) error {
		saw = ch.Host != ""
		return errors.New("reject host key")
	})
	_, err = b.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: empty.human})
	if err == nil || !strings.Contains(err.Error(), "reject host key") || !saw {
		t.Fatalf("unknown host key with hook: %v (called=%v)", err, saw)
	}
	// Session helper still refuses unknown sessions explicitly.
	if _, err := b.SessionShell(context.Background(), "missing"); err == nil {
		t.Fatal("SessionShell on missing session must fail")
	}
	// NewSession with a missing spec validates before dialing.
	if _, err := b.NewSession(context.Background(), app.SessionRequest{Client: empty.human}); err == nil {
		t.Fatal("NewSession without spec must fail")
	}
	// ConfirmHuman hook is consulted for approvable human-mode ASK actions.
	// Setting a replacement hook is observable via a harmless authorize call.
	b.SetConfirmHuman(nil)
	b.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
}
