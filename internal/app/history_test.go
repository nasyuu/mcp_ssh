package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/task"
)

// TestTaskHistoryIsRedactedAndExportable checks that a finished task has a
// record and an on-disk history that never contains a matched secret and
// can be exported (Q35, Q76).
func TestTaskHistoryIsRedactedAndExportable(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	tsk, err := a.SubmitTask(ctx, f.agent, app.TaskRequest{Request: task.Request{
		Spec:     task.Spec{Command: "echo token=sk-live-1234567890abcdef; echo done-marker", Target: "node"},
		Schedule: task.ScheduleAsync,
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitTask(t, a, tsk.ID, task.StatusSucceeded, task.StatusFailed, task.StatusUnknown)

	// The record is written shortly after the task finishes.
	var rec struct {
		ID      string      `json:"id"`
		Status  task.Status `json:"status"`
		Summary string      `json:"summary"`
		Unknown bool        `json:"unknown"`
		Spec    task.Spec   `json:"spec"`
	}
	recPath := filepath.Join(f.dataDir, "tasks", string(tsk.ID), "task.json")
	deadline := time.Now().Add(5 * time.Second)
	for {
		b, err := os.ReadFile(recPath)
		if err == nil && json.Unmarshal(b, &rec) == nil && rec.ID == string(tsk.ID) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("history record was not written: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if rec.Status != task.StatusSucceeded || rec.Unknown || rec.Summary == "" {
		t.Fatalf("unexpected record: %+v", rec)
	}
	if strings.Contains(rec.Summary, "sk-live") {
		t.Fatalf("record summary leaks the secret: %q", rec.Summary)
	}

	// The history files never hold the raw secret.
	var md bytes.Buffer
	if err := a.ExportTask(ctx, tsk.ID, &md, "markdown"); err != nil {
		t.Fatalf("export: %v", err)
	}
	if !strings.Contains(md.String(), "done-marker") {
		t.Fatalf("export misses the output: %s", md.String())
	}
	if strings.Contains(md.String(), "sk-live-1234567890abcdef") {
		t.Fatalf("export leaks the secret: %s", md.String())
	}
	entries, _ := os.ReadDir(filepath.Join(f.dataDir, "tasks", string(tsk.ID)))
	if len(entries) < 2 {
		t.Fatalf("expected history files and a record, found %d entries", len(entries))
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(f.dataDir, "tasks", string(tsk.ID), e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "sk-live-1234567890abcdef") {
			t.Fatalf("history file %s leaks the secret", e.Name())
		}
	}
}

// TestFollowStreamsUntilTheTaskFinishes checks live output following.
func TestFollowStreamsUntilTheTaskFinishes(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	tsk, err := a.SubmitTask(ctx, f.agent, app.TaskRequest{Request: task.Request{
		Spec:     task.Spec{Command: "echo early; sleep 1; echo late-marker", Target: "node"},
		Schedule: task.ScheduleAsync,
	}})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	res, err := a.Follow(ctx, tsk.ID, 0, &out, app.FollowOptions{Poll: 100 * time.Millisecond})
	if err != nil {
		t.Fatalf("follow: %v", err)
	}
	if !res.Done || res.Status != task.StatusSucceeded {
		t.Fatalf("follow must end with the task: %+v", res)
	}
	if !strings.Contains(out.String(), "early") || !strings.Contains(out.String(), "late-marker") {
		t.Fatalf("follow output incomplete: %q", out.String())
	}
	// A second follow from the returned cursor yields nothing new.
	res2, err := a.Follow(ctx, tsk.ID, res.Cursor, &out, app.FollowOptions{Poll: 50 * time.Millisecond})
	if err != nil || res2.Cursor != res.Cursor {
		t.Fatalf("follow from the end cursor must be a no-op: %+v %v", res2, err)
	}
}

// TestRecoverSettlesUnknownTasksFromHistory checks the restart path: a
// record that was never settled is marked unknown and reported (Q177).
func TestRecoverSettlesUnknownTasksFromHistory(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	dir := filepath.Join(f.dataDir, "tasks", "t-0123456789ab")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := map[string]any{
		"id": "t-0123456789ab", "status": task.StatusRunning, "summary": "sleep 1000", "target": "node",
		"client": "agent-a", "created_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
	}
	b, _ := json.Marshal(rec)
	if err := os.WriteFile(filepath.Join(dir, "task.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := a.Recover()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "t-0123456789ab" || got[0].Status != task.StatusUnknown {
		t.Fatalf("unexpected recovery report: %+v", got)
	}
	if tsk, ok := a.Tasks().Get(task.ID("t-0123456789ab")); !ok || tsk.Status != task.StatusUnknown {
		t.Fatalf("recovered task must be unknown in the engine: %+v %v", tsk, ok)
	}
	// A second call is idempotent for settled records.
	if again, _ := a.Recover(); len(again) != 0 {
		t.Fatalf("settled records must not be reported again: %+v", again)
	}
}

// TestContextSummaryListsSessionsAndTasks checks the model-free context
// restore (Q36).
func TestContextSummaryListsSessionsAndTasks(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	sess, err := a.NewSession(ctx, app.SessionRequest{Spec: "node", Client: f.human, Name: "web-admin"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()
	tsk, err := a.SubmitTask(ctx, f.human, app.TaskRequest{Request: task.Request{
		Spec: task.Spec{Command: "whoami", Target: "node"}, Schedule: task.ScheduleAsync,
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitTask(t, a, tsk.ID, task.StatusSucceeded, task.StatusFailed, task.StatusUnknown)
	summary, err := a.ContextSummary(ctx, f.human.Name)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"web-admin", "ops@node", string(tsk.ID), "whoami", "succeeded"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary lacks %q:\n%s", want, summary)
		}
	}
	// Another client sees nothing of it.
	other, _ := a.ContextSummary(ctx, f.agent.Name)
	if strings.Contains(other, "web-admin") || strings.Contains(other, string(tsk.ID)) {
		t.Fatalf("summary leaked another client's context:\n%s", other)
	}
}
