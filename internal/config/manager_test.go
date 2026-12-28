package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestManagerReloadsOnChangeAndKeepsLastValid(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nmode: debug\n")

	l := NewLoader(LoaderOptions{DataDir: data, Env: []string{}})
	m, err := NewManager(ManagerOptions{Loader: l, PollInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if m.Snapshot().Config.Mode != ModeDebug {
		t.Fatalf("initial snapshot: %q", m.Snapshot().Config.Mode)
	}
	rev := m.Snapshot().Revision

	// A valid change is picked up automatically.
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nmode: operations\n")
	waitFor(t, 2*time.Second, func() bool { return m.Snapshot().Config.Mode == ModeOperations })
	if m.Snapshot().Revision == rev {
		t.Error("revision must change after a reload")
	}

	// An invalid change keeps the last valid snapshot and records the error.
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nmode: nope\n")
	waitFor(t, 2*time.Second, func() bool { return len(m.Errors()) > 0 })
	if m.Snapshot().Config.Mode != ModeOperations {
		t.Errorf("invalid reload must keep the last valid snapshot, got %q", m.Snapshot().Config.Mode)
	}
	if !IsValidationError(errors.Join(m.Errors()...)) {
		t.Errorf("expected a validation error, got %v", m.Errors())
	}
	if last := m.Errors()[len(m.Errors())-1]; last == nil {
		t.Error("errors must not be nil")
	}

	// Fixing the file clears the error state.
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nmode: automation\n")
	waitFor(t, 2*time.Second, func() bool { return m.Snapshot().Config.Mode == ModeAutomation && len(m.Errors()) == 0 })
}

func TestManagerNotifiesSubscribers(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nlanguage: en\n")
	l := NewLoader(LoaderOptions{DataDir: data, Env: []string{}})
	m, err := NewManager(ManagerOptions{Loader: l, PollInterval: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ch, cancel := m.Subscribe()
	defer cancel()
	select {
	case s := <-ch:
		if s.Config.Language != "en" {
			t.Fatalf("first snapshot: %q", s.Config.Language)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no initial snapshot delivered")
	}
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nlanguage: zh-CN\n")
	select {
	case s := <-ch:
		if s.Config.Language != "zh-CN" {
			t.Fatalf("reloaded snapshot: %q", s.Config.Language)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no reload notification")
	}
}

func TestManagerReloadIsExplicitAndAtomic(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nmode: debug\n")
	l := NewLoader(LoaderOptions{DataDir: data, Env: []string{}})
	m, err := NewManager(ManagerOptions{Loader: l}) // no polling
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if m.PollInterval() != 0 {
		t.Error("polling must be disabled when the interval is zero")
	}
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nmode: operations\n")
	time.Sleep(50 * time.Millisecond)
	if m.Snapshot().Config.Mode != ModeDebug {
		t.Error("snapshot must not change without Reload when polling is disabled")
	}
	if err := m.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if m.Snapshot().Config.Mode != ModeOperations {
		t.Error("Reload must pick up the change")
	}
	old := m.Snapshot()
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nmode: bogus\n")
	if err := m.Reload(ctx); err == nil {
		t.Error("expected a validation error")
	}
	if m.Snapshot() != old {
		t.Error("failed reload must keep the exact previous snapshot")
	}
}

func TestManagerRefusesToStartOnInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nmode: nope\n")
	l := NewLoader(LoaderOptions{DataDir: data, Env: []string{}})
	m, err := NewManager(ManagerOptions{Loader: l})
	if err == nil || !IsValidationError(err) {
		t.Fatalf("expected a validation error, got %v", err)
	}
	if m != nil {
		m.Close()
	}
	if _, err := os.Stat(data); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}
