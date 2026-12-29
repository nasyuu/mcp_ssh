package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/logsource"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

func TestRemoteWatchBeyondExecLimit(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	if err := a.Unlock(t.Context(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "test 'quoted'.log")
	const rows = 9000
	data := strings.Repeat(strings.Repeat("x", 1023)+"\n", rows) + "end\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	watch := a.Diagnostics().LogWatch
	result, err := watch(t.Context(), f.human, wire.LogWatchRequest{Action: "start", Host: "node", Sources: []logsource.Source{{Name: "app", Kind: "file", Path: path, Format: logsource.FormatText}}, MaxEvents: 3})
	if err != nil {
		t.Fatal(err)
	}
	id := result.Watch.WatchID
	defer func() { _, _ = watch(t.Context(), f.human, wire.LogWatchRequest{Action: "stop", Watch: id}) }()
	deadline := time.Now().Add(8 * time.Second)
	for {
		result, err = watch(t.Context(), f.human, wire.LogWatchRequest{Action: "events", Watch: id})
		if err != nil {
			t.Fatal(err)
		}
		if result.Cursor >= rows+1 {
			break
		}
		if time.Now().After(deadline) {
			status, err := watch(t.Context(), f.human, wire.LogWatchRequest{Action: "stats", Watch: id})
			if err != nil {
				t.Fatal(err)
			}
			t.Fatalf("cursor %d: %+v", result.Cursor, status.Watch.Stats)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if result.Cursor != rows+1 || !result.Truncated || len(result.Events) != 3 || result.Events[2].Event.Raw != "end" || result.Events[2].Event.StartLine != rows+1 {
		t.Fatalf("cursor %d, events %d", result.Cursor, len(result.Events))
	}
}

func TestWatchRechecksRegisteredHost(t *testing.T) {
	f := newFixture(t, `
policies:
  - name: deny-node-logs
    effect: deny
    match:
      kinds: [mcp]
      actions: [log.read]
      hosts: [node]
`)
	a := openApp(t, f)
	if err := a.Unlock(t.Context(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte("event\n"), 0600); err != nil {
		t.Fatal(err)
	}
	watch := a.Diagnostics().LogWatch
	req := wire.LogWatchRequest{Action: "start", Host: "node", Sources: []logsource.Source{{Name: "app", Kind: "file", Path: path}}}
	if _, err := watch(t.Context(), f.agent, req); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("deny baseline: %v", err)
	}
	result, err := watch(t.Context(), f.human, req)
	if err != nil {
		t.Fatal(err)
	}
	id := result.Watch.WatchID
	if _, err := watch(t.Context(), f.human, wire.LogWatchRequest{Action: "save_checkpoint", Watch: id, Checkpoint: "restricted"}); err != nil {
		t.Fatal(err)
	}
	for _, who := range []policy.ClientInfo{f.agent, f.human} {
		res, err := watch(t.Context(), who, wire.LogWatchRequest{Action: "checkpoints"})
		if err != nil || strings.Contains(res.Checkpoint, "restricted") != who.Human {
			t.Errorf("wrong checkpoint visibility for %s: %v", who.Kind, err)
		}
	}
	list, err := watch(t.Context(), f.agent, wire.LogWatchRequest{Action: "list"})
	if err != nil || len(list.Watches) != 0 {
		t.Errorf("list should exclude restricted host, err=%v", err)
	}
	for _, action := range []string{"events", "stats", "pause", "resume", "save_checkpoint", "load_checkpoint", "wait_trigger", "stop"} {
		out, err := watch(t.Context(), f.agent, wire.LogWatchRequest{Action: action, Watch: id, Host: "other", Checkpoint: "test"})
		if errcode.Code(err) != errcode.CodePermissionDenied || out != nil {
			t.Errorf("expected denial for %s: %v", action, err)
		}
	}
	if _, err := watch(t.Context(), f.human, wire.LogWatchRequest{Action: "stop", Watch: id}); err != nil {
		t.Fatalf("human stop: %v", err)
	}
}
