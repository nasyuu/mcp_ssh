package logwatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/logsource"
)

func TestCoverageWatcherAccessorsAndFilter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, "2026-03-01 10:00:00 INFO ready\n", false)
	src := fileSource(path)
	w, err := New(Config{Name: "cov-access", Sources: []logsource.Source{src}, Opener: logsource.FileOpener{Root: dir}})
	if err != nil {
		t.Fatal(err)
	}
	if w.Name() != "cov-access" {
		t.Fatalf("Name = %q", w.Name())
	}
	if w.Paused() {
		t.Fatal("new watcher must not be paused")
	}
	w.Pause()
	if !w.Paused() || !w.Stats().Paused {
		t.Fatal("Pause not reflected")
	}
	w.Resume()
	if w.Paused() {
		t.Fatal("Resume did not clear pause state")
	}
	sources := w.Sources()
	if len(sources) != 1 || sources[0].Name != src.Name {
		t.Fatalf("Sources = %+v", sources)
	}
	// The returned slice is a copy: mutating it must not alter the watcher.
	sources[0].Name = "mutated"
	if got := w.Sources(); got[0].Name != src.Name {
		t.Fatal("Sources leaked internal slice")
	}
	if err := w.SetFilter(logsource.Filter{Regex: []string{"("}}); err == nil {
		t.Fatal("invalid filter accepted")
	}
	if err := w.SetFilter(logsource.Filter{Levels: []string{"error"}}); err != nil {
		t.Fatalf("SetFilter: %v", err)
	}
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ev, _, _ := w.Events(0); len(ev) != 0 {
		t.Fatalf("filter was not applied: %+v", ev)
	}
	if err := w.SetFilter(logsource.Filter{}); err != nil {
		t.Fatalf("clear filter: %v", err)
	}
}

func TestCoverageWatcherWaitTriggerAndReset(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, "2026-03-01 10:00:00 ERROR boom\n", false)
	w, err := New(Config{
		Name:    "cov-trigger",
		Sources: []logsource.Source{fileSource(path)},
		Opener:  logsource.FileOpener{Root: dir},
		Triggers: []TriggerSpec{
			{ID: "boom", Keywords: []string{"ERROR"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WaitTrigger(context.Background(), "missing"); err == nil || !strings.Contains(err.Error(), "unknown trigger") {
		t.Fatalf("unknown trigger wait = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := w.WaitTrigger(ctx, "boom"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled wait = %v, want context.Canceled", err)
	}
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := w.WaitTrigger(context.Background(), "boom"); err != nil {
		t.Fatalf("fired trigger wait = %v", err)
	}
	if err := w.ResetTrigger("missing"); err == nil {
		t.Fatal("reset of unknown trigger succeeded")
	}
	if err := w.ResetTrigger("boom"); err != nil {
		t.Fatalf("reset: %v", err)
	}
	for _, st := range w.Triggers() {
		if st.ID == "boom" && st.Fired {
			t.Fatal("trigger still fired after ResetTrigger")
		}
	}
	// Re-arming lets a new matching event fire the trigger again.
	writeFile(t, path, "2026-03-01 10:00:01 ERROR boom again\n", true)
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	fired := false
	for _, st := range w.Triggers() {
		if st.ID == "boom" && st.Fired {
			fired = true
		}
	}
	if !fired {
		t.Fatal("trigger did not fire after reset and poll")
	}
}

func TestCoverageWatcherNewValidationErrors(t *testing.T) {
	for name, cfg := range map[string]Config{
		"bad filter":     {Filter: logsource.Filter{Regex: []string{"("}}},
		"missing id":     {Triggers: []TriggerSpec{{Keywords: []string{"x"}}}},
		"duplicate id":   {Triggers: []TriggerSpec{{ID: "a"}, {ID: "a"}}},
		"bad trigger re": {Triggers: []TriggerSpec{{ID: "a", Regex: []string{"("}}}},
		"count no win":   {Triggers: []TriggerSpec{{ID: "a", Count: 2}}},
		"negative":       {Triggers: []TriggerSpec{{ID: "a", Count: -1}}},
		"negative win":   {Triggers: []TriggerSpec{{ID: "a", Window: -time.Second}}},
		"negative sil":   {Triggers: []TriggerSpec{{ID: "a", Silence: -time.Second}}},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: New accepted invalid config", name)
		}
	}
	w, err := New(Config{})
	if err != nil || w.Name() != "watch" {
		t.Fatalf("default watcher = %v, %v", w, err)
	}
}

func TestCoverageSourceKeyBranches(t *testing.T) {
	cases := []struct {
		src  logsource.Source
		want string
	}{
		{logsource.Source{Name: "named", Kind: "file", Path: "/x"}, "named"},
		{logsource.Source{Kind: "command", Command: "tail x"}, "cmd:tail x"},
		{logsource.Source{Kind: "system", System: "sshd"}, "system:sshd"},
		{logsource.Source{Kind: "system", Path: "/var/log/x"}, "system:/var/log/x"},
		{logsource.Source{Kind: "container", Container: "c1"}, "container:c1"},
		{logsource.Source{Kind: "pod", Namespace: "ns", Pod: "p", Container: "c"}, "pod:ns/p/c"},
		{logsource.Source{Kind: "file", Path: "/var/log/app.log"}, "file:/var/log/app.log"},
		{logsource.Source{Path: "/plain"}, "file:/plain"},
	}
	for _, tc := range cases {
		if got := sourceKey(tc.src); got != tc.want {
			t.Errorf("sourceKey(%+v) = %q, want %q", tc.src, got, tc.want)
		}
	}
	// hashHead only hashes the first 512 bytes.
	prefix := strings.Repeat("a", 512)
	a := hashHead([]byte(prefix + "tail-one"))
	b := hashHead([]byte(prefix + "tail-two"))
	if a != b || len(a) != 64 {
		t.Fatalf("hashHead = %q / %q", a, b)
	}
	short := hashHead([]byte("short"))
	if short == a {
		t.Fatal("short input collided with long input")
	}
}

func TestCoverageCheckpointValidationAndErrors(t *testing.T) {
	dir := t.TempDir()
	// Defaults: zero SavedAt and nil Positions are filled in.
	path := filepath.Join(dir, "nested", "ckpt.json")
	if err := WriteCheckpoint(path, Checkpoint{Watch: "w"}); err != nil {
		t.Fatalf("WriteCheckpoint: %v", err)
	}
	cp, err := ReadCheckpoint(path)
	if err != nil || cp.Watch != "w" || cp.SavedAt.IsZero() || cp.Positions == nil {
		t.Fatalf("ReadCheckpoint = %+v, %v", cp, err)
	}
	// Invalid JSON is reported.
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCheckpoint(bad); err == nil {
		t.Fatal("invalid JSON checkpoint accepted")
	}
	if _, err := ReadCheckpoint(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing checkpoint accepted")
	}
	// Negative positions are rejected.
	neg := filepath.Join(dir, "neg.json")
	if err := os.WriteFile(neg, []byte(`{"watch":"w","positions":{"a":{"offset":-1,"lines":0}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCheckpoint(neg); err == nil {
		t.Fatal("negative offset checkpoint accepted")
	}
	if err := os.WriteFile(neg, []byte(`{"watch":"w","positions":{"a":{"offset":0,"lines":-2}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCheckpoint(neg); err == nil {
		t.Fatal("negative lines checkpoint accepted")
	}
	// WriteCheckpoint fails when the parent cannot be a directory.
	notDir := filepath.Join(dir, "file")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteCheckpoint(filepath.Join(notDir, "child.json"), Checkpoint{}); err == nil {
		t.Fatal("WriteCheckpoint under a regular file succeeded")
	}
	// Watcher LoadCheckpoint saves and restores positions.
	root := t.TempDir()
	logPath := filepath.Join(root, "app.log")
	writeFile(t, logPath, "2026-03-01 10:00:00 INFO one\n", false)
	w, err := New(Config{Name: "ckpt", Sources: []logsource.Source{fileSource(logPath)}, Opener: logsource.FileOpener{Root: root}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := w.Checkpoint()
	if err := w.SaveCheckpoint(path); err != nil {
		t.Fatal(err)
	}
	restored, err := New(Config{Name: "ckpt", Sources: []logsource.Source{fileSource(logPath)}, Opener: logsource.FileOpener{Root: root}})
	if err != nil {
		t.Fatal(err)
	}
	if err := restored.LoadCheckpoint(path); err != nil {
		t.Fatal(err)
	}
	got := restored.Checkpoint()
	if len(got.Positions) != len(want.Positions) {
		t.Fatalf("restored positions = %+v, want %+v", got.Positions, want.Positions)
	}
	if err := restored.LoadCheckpoint(filepath.Join(dir, "nope.json")); err == nil {
		t.Fatal("LoadCheckpoint accepted missing file")
	}
}

func TestCoverageCheckpointNameAndStoreErrors(t *testing.T) {
	for _, bad := range []string{"", ".", "..", strings.Repeat("a", 65), "a/b", "a b", "a\\b", "a:b"} {
		if ValidCheckpointName(bad) {
			t.Errorf("ValidCheckpointName(%q) = true", bad)
		}
	}
	for _, good := range []string{"a", "A.b_c-1", strings.Repeat("a", 64)} {
		if !ValidCheckpointName(good) {
			t.Errorf("ValidCheckpointName(%q) = false", good)
		}
	}
	base := t.TempDir()
	// List on a missing directory returns no names and no error.
	store := CheckpointStore{Dir: filepath.Join(base, "missing")}
	if names, err := store.List(); err != nil || len(names) != 0 {
		t.Fatalf("List missing = %v, %v", names, err)
	}
	// Invalid names are rejected by Load and Delete too.
	if _, err := store.Load("../x"); !errors.Is(err, ErrInvalidCheckpointName) {
		t.Fatalf("Load unsafe name = %v", err)
	}
	if err := store.Delete("../x"); !errors.Is(err, ErrInvalidCheckpointName) {
		t.Fatalf("Delete unsafe name = %v", err)
	}
	// A directory in the store is ignored by List.
	dir := filepath.Join(base, "store")
	if err := os.MkdirAll(filepath.Join(dir, "subdir.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteCheckpoint(filepath.Join(dir, "b.json"), Checkpoint{Watch: "b"}); err != nil {
		t.Fatal(err)
	}
	if err := WriteCheckpoint(filepath.Join(dir, "a.json"), Checkpoint{Watch: "a"}); err != nil {
		t.Fatal(err)
	}
	got, err := (CheckpointStore{Dir: dir}).List()
	if err != nil || len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("List = %v, %v", got, err)
	}
	// Delete of a missing but valid name is not an error.
	if err := (CheckpointStore{Dir: dir}).Delete("does-not-exist"); err != nil {
		t.Fatalf("Delete missing = %v", err)
	}
	// List reports a non-directory Dir as an error.
	fileDir := filepath.Join(base, "file")
	if err := os.WriteFile(fileDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (CheckpointStore{Dir: fileDir}).List(); err == nil {
		t.Fatal("List on a regular file succeeded")
	}
}
