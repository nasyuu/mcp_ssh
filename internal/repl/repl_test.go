package repl

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/wire"
)

type fakeBackend struct {
	wire.Backend
	execReqs []wire.ExecRequest
	hosts    []wire.HostInfo
	sessions []wire.SessionInfo
}

func (f *fakeBackend) HostList(context.Context) ([]wire.HostInfo, error) { return f.hosts, nil }
func (f *fakeBackend) SessionList(context.Context, wire.SessionFilter) ([]wire.SessionInfo, error) {
	return f.sessions, nil
}
func (f *fakeBackend) Exec(_ context.Context, req wire.ExecRequest) (*wire.TaskInfo, error) {
	f.execReqs = append(f.execReqs, req)
	return &wire.TaskInfo{ID: "t1", Status: "succeeded"}, nil
}
func (f *fakeBackend) TaskOutput(context.Context, string, wire.OutputSpec) (*wire.TaskOutput, error) {
	return &wire.TaskOutput{Bytes: []byte("remote-output\n")}, nil
}

func newEngine(t *testing.T, backend wire.Backend, input string) (*Engine, *bytes.Buffer, *bytes.Buffer, *[]string) {
	t.Helper()
	var out, errb bytes.Buffer
	dispatched := &[]string{}
	e := &Engine{
		In: strings.NewReader(input), Out: &out, Err: &errb, Backend: backend,
		Commands: []string{"host", "session", "exec"},
		Dispatch: func(_ context.Context, words []string) error {
			*dispatched = append(*dispatched, strings.Join(words, " "))
			return nil
		},
	}
	return e, &out, &errb, dispatched
}

func TestExecuteLocalAndRemoteRouting(t *testing.T) {
	backend := &fakeBackend{hosts: []wire.HostInfo{{Name: "node"}}, sessions: []wire.SessionInfo{{ID: "s1"}}}
	e, out, _, dispatched := newEngine(t, backend, "")
	ctx := context.Background()

	if err := e.Execute(ctx, "host list"); err != nil {
		t.Fatal(err)
	}
	if len(*dispatched) != 1 || (*dispatched)[0] != "host list" {
		t.Fatalf("dispatched = %v", *dispatched)
	}
	if e.Prompt() != "local:mssh> " {
		t.Fatalf("prompt = %q", e.Prompt())
	}
	if err := e.Execute(ctx, "use host node"); err != nil {
		t.Fatal(err)
	}
	if e.Prompt() != "remote:user@node> " {
		t.Fatalf("remote prompt = %q", e.Prompt())
	}
	if err := e.Execute(ctx, "uname -a"); err != nil {
		t.Fatal(err)
	}
	if len(backend.execReqs) != 1 || backend.execReqs[0].Target != "node" || backend.execReqs[0].Command != "uname -a" {
		t.Fatalf("exec reqs = %+v", backend.execReqs)
	}
	if !strings.Contains(out.String(), "remote-output") && out.Len() == 0 {
		t.Fatalf("output missing")
	}
	// ':' forces local dispatch even in a remote context.
	if err := e.Execute(ctx, ":host list"); err != nil {
		t.Fatal(err)
	}
	if len(*dispatched) != 2 {
		t.Fatalf("dispatched = %v", *dispatched)
	}
	// session context routes to the session id, not the host.
	if err := e.Execute(ctx, "use session s1"); err != nil {
		t.Fatal(err)
	}
	if err := e.Execute(ctx, "pwd"); err != nil {
		t.Fatal(err)
	}
	last := backend.execReqs[len(backend.execReqs)-1]
	if last.Session != "s1" || last.Target != "" {
		t.Fatalf("session exec = %+v", last)
	}
	if !strings.Contains(e.Prompt(), "remote:") || !strings.Contains(e.Prompt(), "s1") {
		t.Fatalf("session prompt = %q", e.Prompt())
	}
	if err := e.Execute(ctx, "use local"); err != nil {
		t.Fatal(err)
	}
	if e.Prompt() != "local:mssh> " {
		t.Fatalf("reset prompt = %q", e.Prompt())
	}
}

func TestHistoryPersistenceReplayAndCompletion(t *testing.T) {
	history := filepath.Join(t.TempDir(), "repl_history")
	backend := &fakeBackend{hosts: []wire.HostInfo{{Name: "node"}, {Name: "node2"}}, sessions: []wire.SessionInfo{{ID: "s1"}}}
	e, _, _, dispatched := newEngine(t, backend, "")
	e.HistoryPath = history
	if err := e.LoadHistory(); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"host list", "use host node", "history"} {
		if err := e.Execute(context.Background(), line); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(history)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "host list\n") || !strings.Contains(string(got), "use host node\n") {
		t.Fatalf("history file = %q", got)
	}
	if err := e.Execute(context.Background(), "use local"); err != nil {
		t.Fatal(err)
	}
	*dispatched = nil
	if err := e.Execute(context.Background(), "!1"); err != nil {
		t.Fatal(err)
	}
	if len(*dispatched) != 1 || (*dispatched)[0] != "host list" {
		t.Fatalf("replay dispatched = %v", *dispatched)
	}
	e2, _, _, _ := newEngine(t, backend, "")
	e2.HistoryPath = history
	_ = e2.LoadHistory()
	if h := e2.History(); len(h) < 3 {
		t.Fatalf("loaded history = %v", h)
	}
	matches := e.Complete("ho")
	if len(matches) == 0 || matches[0] != "host" {
		t.Fatalf("command completion = %v", matches)
	}
	matches = e.Complete("use host ")
	if len(matches) != 2 || matches[0] != "node" || matches[1] != "node2" {
		t.Fatalf("host completion = %v", matches)
	}
	matches = e.Complete("use session s")
	if len(matches) != 1 || matches[0] != "s1" {
		t.Fatalf("session completion = %v", matches)
	}
}

func TestRunPipedEndsOnExit(t *testing.T) {
	e, _, _, dispatched := newEngine(t, &fakeBackend{}, "host list\nexit\nexec host node\n")
	if err := e.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*dispatched) != 1 {
		t.Fatalf("dispatched after exit = %v", *dispatched)
	}
}

func TestSplitWords(t *testing.T) {
	words, err := SplitWords(`exec node "echo hello world" --user='ops' plain\ value`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"exec", "node", "echo hello world", "--user=ops", "plain value"}
	if strings.Join(words, "|") != strings.Join(want, "|") {
		t.Fatalf("words = %v", words)
	}
	if _, err := SplitWords(`echo "unterminated`); err == nil {
		t.Fatal("expected quote error")
	}
}
