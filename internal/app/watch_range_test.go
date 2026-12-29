package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/logsource"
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
