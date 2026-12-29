package repl

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/wire"
)

func TestReadLineEditingKeysAndCompletion(t *testing.T) {
	backend := &fakeBackend{hosts: []wire.HostInfo{{Name: "node"}, {Name: "node2"}}, sessions: []wire.SessionInfo{{ID: "s1"}}}
	newLineEngine := func(in string) (*Engine, *bytes.Buffer) {
		var out bytes.Buffer
		e := &Engine{In: strings.NewReader(in), Out: &out, Err: &out, Backend: backend, Commands: []string{"host", "session", "exec"}}
		return e, &out
	}
	cases := []struct {
		in   string
		want string
	}{
		{"ho\t\n", "host"},
		{"use h\t\n", "use h"},
		{"h\t\n", "h"},
		{"use host n\t\n", "use host n"},
		{"abc\x7f\x7fd\n", "ad"},
		{"ab\x1b[Cc\x1b[Dd\n", "abcd"},
		{"\x1bXabc\r", "abc"},
		{"a\x04b\n", "ab"},
	}
	for _, tc := range cases {
		e, _ := newLineEngine(tc.in)
		r := bufio.NewReader(e.In)
		idx := -1
		got, err := e.readLine(r, &idx)
		if err != nil {
			t.Errorf("readLine(%q) error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("readLine(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Multiple candidates are listed and the partial input is kept.
	e, out := newLineEngine("h\t\n")
	got, err := e.readLine(bufio.NewReader(e.In), new(int))
	if err != nil || got != "h" {
		t.Fatalf("multi completion = %q, %v", got, err)
	}
	oneHost := &fakeBackend{hosts: []wire.HostInfo{{Name: "node"}}}
	se := &Engine{In: strings.NewReader("use host n\t\r"), Out: out, Err: out, Backend: oneHost}
	if got, err := se.readLine(bufio.NewReader(se.In), new(int)); err != nil || got != "use host node" {
		t.Fatalf("single host completion = %q, %v", got, err)
	}
	if !strings.Contains(out.String(), "help") || !strings.Contains(out.String(), "history") {
		t.Fatalf("completion list missing: %q", out.String())
	}

	// Backspace on an empty buffer is a no-op.
	e, _ = newLineEngine("\x7f\n")
	if got, err := e.readLine(bufio.NewReader(e.In), new(int)); err != nil || got != "" {
		t.Fatalf("empty backspace = %q, %v", got, err)
	}

	// Ctrl-C clears the current line.
	e, _ = newLineEngine("abc\x03")
	if got, err := e.readLine(bufio.NewReader(e.In), new(int)); err != nil || got != "" {
		t.Fatalf("ctrl-c = %q, %v", got, err)
	}

	// Ctrl-D on an empty line reports EOF.
	e, _ = newLineEngine("\x04")
	if got, err := e.readLine(bufio.NewReader(e.In), new(int)); err != io.EOF || got != "" {
		t.Fatalf("ctrl-d = %q, %v", got, err)
	}

	// Truncated escape sequences are ignored and then EOF is reported.
	for _, in := range []string{"\x1b", "\x1b["} {
		e, _ = newLineEngine(in)
		if _, err := e.readLine(bufio.NewReader(e.In), new(int)); err != io.EOF {
			t.Errorf("truncated escape %q err = %v", in, err)
		}
	}
}

func TestReadLineHistoryNavigation(t *testing.T) {
	var out bytes.Buffer
	e := &Engine{Out: &out, Err: &out, Commands: []string{"host"}}
	e.record("first")
	e.record("second")

	inputs := []string{
		"\x1b[A\x1b[A\x1b[B\x1b[A\n",
		"\x1b[A\x1b[B\x1b[B\n",
	}
	wants := []string{"first", ""}
	for i, in := range inputs {
		e.In = strings.NewReader(in)
		idx := -1
		got, err := e.readLine(bufio.NewReader(e.In), &idx)
		if err != nil || got != wants[i] {
			t.Fatalf("history input %d = %q, %v; want %q", i, got, err, wants[i])
		}
	}
	// Arrow-up with empty history is ignored.
	empty := &Engine{Out: &out, Err: &out}
	empty.In = strings.NewReader("\x1b[A\n")
	if got, err := empty.readLine(bufio.NewReader(empty.In), new(int)); err != nil || got != "" {
		t.Fatalf("empty history = %q, %v", got, err)
	}
}

func TestRunInteractiveFlow(t *testing.T) {
	backend := &fakeBackend{hosts: []wire.HostInfo{{Name: "node"}}, sessions: []wire.SessionInfo{{ID: "s1"}}}
	var out, errb bytes.Buffer
	var dispatched []string
	e := &Engine{
		In: strings.NewReader("use host node\r\x1b[A\r\x03\rhost list\r\x04"), Out: &out, Err: &errb,
		Backend: backend, Commands: []string{"host"},
		Dispatch: func(_ context.Context, words []string) error {
			dispatched = append(dispatched, strings.Join(words, " "))
			return nil
		},
	}
	if err := e.runInteractive(context.Background()); err != nil {
		t.Fatalf("runInteractive: %v", err)
	}
	if len(backend.execReqs) != 1 || backend.execReqs[0].Target != "node" {
		t.Fatalf("remote exec = %+v", backend.execReqs)
	}
	if !strings.Contains(out.String(), "remote:user@node> ") || !strings.Contains(out.String(), "remote-output") {
		t.Fatalf("interactive output = %q", out.String())
	}
	if len(dispatched) != 0 {
		t.Fatalf("remote context leaked local dispatch: %v", dispatched)
	}

	// A command error is printed and the loop exits on an explicit exit command.
	out.Reset()
	errb.Reset()
	bad := &Engine{In: strings.NewReader(":missing \"quote\nexit\n"), Out: &out, Err: &errb, Dispatch: func(context.Context, []string) error { return nil }}
	if err := bad.Run(context.Background()); err != nil {
		t.Fatalf("Run piped error: %v", err)
	}
	if !strings.Contains(errb.String(), "unterminated quote") {
		t.Fatalf("error output = %q", errb.String())
	}

	// EOF in interactive mode just exits.
	var out2 bytes.Buffer
	eof := &Engine{In: strings.NewReader(""), Out: &out2, Err: &out2}
	if err := eof.runInteractive(context.Background()); err != nil {
		t.Fatalf("runInteractive EOF: %v", err)
	}
	if !strings.Contains(out2.String(), eof.Prompt()) {
		t.Fatalf("prompt not rendered: %q", out2.String())
	}
}

func TestExecuteAndHelpBranches(t *testing.T) {
	var out, errb bytes.Buffer
	var dispatched []string
	e := &Engine{
		In: strings.NewReader(""), Out: &out, Err: &errb, Commands: []string{"host", "exec"},
		Dispatch: func(_ context.Context, words []string) error {
			dispatched = append(dispatched, strings.Join(words, " "))
			return nil
		},
	}
	ctx := context.Background()
	for _, line := range []string{"", "   ", "? ", "help", "history", "clear", ":", ":   "} {
		if err := e.Execute(ctx, line); err != nil {
			t.Errorf("Execute(%q): %v", line, err)
		}
	}
	if !strings.Contains(out.String(), "Local commands") || !strings.Contains(out.String(), "\\x1b[2J") && !strings.Contains(out.String(), "\x1b[2J") {
		t.Fatalf("help/clear output = %q", out.String())
	}
	if err := e.Execute(ctx, "exit"); err != errExit {
		t.Fatalf("exit err = %v", err)
	}
	if err := e.Execute(ctx, "quit"); err != errExit {
		t.Fatalf("quit err = %v", err)
	}
	if err := e.Execute(ctx, "!999"); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("history out of range err = %v", err)
	}
	if err := e.Execute(ctx, "use"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "host= session= user=") {
		t.Fatalf("use state output = %q", out.String())
	}
	if err := e.Execute(ctx, "use host"); err == nil {
		t.Fatal("use host without name must error")
	}
	if err := e.Execute(ctx, "use bogus x"); err == nil {
		t.Fatal("unknown use context must error")
	}
	if err := e.Execute(ctx, "use user alice"); err != nil {
		t.Fatal(err)
	}
	if e.Context().User != "alice" {
		t.Fatalf("context = %+v", e.Context())
	}
	if err := e.Execute(ctx, "use local"); err != nil || e.Context() != (State{}) {
		t.Fatalf("use local = %+v, %v", e.Context(), err)
	}
	// Local dispatcher missing and quote parsing errors.
	noDispatch := &Engine{Out: &out, Err: &errb}
	if err := noDispatch.Execute(ctx, "host list"); err == nil || !strings.Contains(err.Error(), "no local command dispatcher") {
		t.Fatalf("missing dispatcher err = %v", err)
	}
	if err := e.Execute(ctx, `echo "unterminated`); err == nil {
		t.Fatal("unterminated quote must error")
	}
	// Local shell commands run and are recorded.
	if err := e.Execute(ctx, "!echo repl-local"); err != nil {
		t.Fatalf("local shell: %v", err)
	}
	if !strings.Contains(out.String(), "repl-local") {
		t.Fatalf("local shell output = %q", out.String())
	}
	if err := e.localShell(ctx, "   "); err != nil {
		t.Fatalf("blank local shell: %v", err)
	}
	// Remote execution without a backend and within a host context.
	remote := &Engine{Out: &out, Err: &errb}
	if err := remote.remoteExec(ctx, State{Host: "node"}, "id"); err == nil {
		t.Fatal("remote without backend must fail")
	}
	remote.Backend = &fakeBackend{}
	remote.SetContext(State{Session: "s1"})
	if err := remote.Execute(ctx, "id"); err != nil {
		t.Fatalf("remote Execute: %v", err)
	}
	if !strings.Contains(out.String(), "remote-output") {
		t.Fatalf("remote output = %q", out.String())
	}
	// Prompt variants.
	e.SetContext(State{Session: "s1", User: "ops"})
	if e.Prompt() != "remote:ops@s1> " {
		t.Fatalf("session prompt = %q", e.Prompt())
	}
	e.SetContext(State{Host: "node", User: "ops"})
	if e.Prompt() != "remote:ops@node> " {
		t.Fatalf("host prompt = %q", e.Prompt())
	}
	_ = dispatched
}

func TestHistoryLimitsAndCompletionBranches(t *testing.T) {
	var out bytes.Buffer
	e := &Engine{Out: &out, Err: &out, MaxHistory: 2, HistoryPath: filepath.Join(t.TempDir(), "sub", "hist")}
	e.record("")
	e.record("a\nb")
	e.record("c")
	e.record("d")
	hist := e.History()
	if len(hist) != 2 || hist[0] != "c" || hist[1] != "d" {
		t.Fatalf("limited history = %v", hist)
	}
	data, err := os.ReadFile(e.HistoryPath)
	if err != nil || strings.Contains(string(data), "\n\n") || !strings.Contains(string(data), "a b\n") {
		t.Fatalf("history file = %q, %v", data, err)
	}
	// LoadHistory ignores a missing file and reports an unreadable path.
	missing := &Engine{HistoryPath: filepath.Join(t.TempDir(), "nope")}
	if err := missing.LoadHistory(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bad := &Engine{HistoryPath: dir}
	if err := bad.LoadHistory(); err == nil {
		t.Fatal("reading a directory as history must fail")
	}
	emptyFile := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(emptyFile, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	emptyHist := &Engine{HistoryPath: emptyFile}
	if err := emptyHist.LoadHistory(); err != nil || len(emptyHist.History()) != 0 {
		t.Fatalf("empty history = %v, %v", emptyHist.History(), err)
	}
	if err := (&Engine{}).LoadHistory(); err != nil {
		t.Fatal("empty history path should be no-op")
	}

	// Completion without a backend yields no host/session matches.
	noBackend := &Engine{Out: &out}
	if got := noBackend.Complete("use host "); len(got) != 0 {
		t.Fatalf("no-backend host completion = %v", got)
	}
	if got := noBackend.Complete("use session "); len(got) != 0 {
		t.Fatalf("no-backend session completion = %v", got)
	}
	withBackend := &Engine{Out: &out, Backend: &fakeBackend{hosts: []wire.HostInfo{{Name: "node"}}}}
	noBackend.record("host list")
	withBackend.record("host list")
	if got := withBackend.Complete("ho"); len(got) == 0 {
		t.Fatalf("history completion missing: %v", got)
	}
	if got := withBackend.Complete("use host "); len(got) != 1 || got[0] != "node" {
		t.Fatalf("host completion = %v", got)
	}
	if got := withBackend.Complete("use session "); len(got) != 0 {
		t.Fatalf("session completion = %v", got)
	}
}

func TestStdioAndMakeRawNonFileReader(t *testing.T) {
	if Stdio(strings.NewReader("")) {
		t.Fatal("strings.Reader must not be a terminal")
	}
	e := &Engine{In: strings.NewReader("")}
	restore, err := e.makeRaw()
	if err != nil {
		t.Fatalf("makeRaw non-file: %v", err)
	}
	restore()
}
