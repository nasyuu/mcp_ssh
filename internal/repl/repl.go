// Package repl implements the MSSH interactive loop (Q164).
//
// The REPL keeps an explicit context (host, session, remote user). Input is
// routed unambiguously: lines prefixed with ':' are local MSSH commands, lines
// prefixed with '!' run a local shell command, and any other line in a remote
// context is sent to that host or session. In the local context plain lines
// are local MSSH commands. The prompt always shows which side will receive
// the next line.
package repl

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/term"

	"mssh/internal/wire"
)

// State is the current REPL context.
type State struct {
	Host    string `json:"host,omitempty"`
	Session string `json:"session,omitempty"`
	User    string `json:"user,omitempty"`
}

// Remote reports whether plain input goes to a remote target.
func (s State) Remote() bool { return s.Host != "" || s.Session != "" }

// Engine executes REPL input.
type Engine struct {
	In       io.Reader
	Out      io.Writer
	Err      io.Writer
	Backend  wire.Backend
	Dispatch func(ctx context.Context, words []string) error
	Commands []string // local CLI command names offered by completion

	HistoryPath string
	MaxHistory  int
	PromptOn    bool

	mu      sync.Mutex
	state   State
	history []string
	hosts   []string
}

var builtins = []string{"use", "help", "history", "exit", "quit", "clear"}

// SetContext replaces the current context.
func (e *Engine) SetContext(s State) {
	e.mu.Lock()
	e.state = s
	e.mu.Unlock()
}

// Context returns the current context.
func (e *Engine) Context() State {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state
}

// Prompt renders the prompt for the current context.
func (e *Engine) Prompt() string {
	s := e.Context()
	switch {
	case s.Session != "":
		user := s.User
		if user == "" {
			user = "session"
		}
		return fmt.Sprintf("remote:%s@%s> ", user, s.Session)
	case s.Host != "":
		user := s.User
		if user == "" {
			user = "user"
		}
		return fmt.Sprintf("remote:%s@%s> ", user, s.Host)
	default:
		return "local:mssh> "
	}
}

// LoadHistory reads saved history; missing files are ignored.
func (e *Engine) LoadHistory() error {
	if e.HistoryPath == "" {
		return nil
	}
	data, err := os.ReadFile(e.HistoryPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	e.mu.Lock()
	e.history = lines
	e.mu.Unlock()
	return nil
}

func (e *Engine) record(line string) {
	if strings.TrimSpace(line) == "" {
		return
	}
	max := e.MaxHistory
	if max <= 0 {
		max = 500
	}
	e.mu.Lock()
	e.history = append(e.history, line)
	if len(e.history) > max {
		e.history = e.history[len(e.history)-max:]
	}
	e.mu.Unlock()
	if e.HistoryPath != "" {
		if dir := filepath.Dir(e.HistoryPath); dir != "" && dir != "." {
			_ = os.MkdirAll(dir, 0o700)
		}
		f, err := os.OpenFile(e.HistoryPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err == nil {
			_, _ = f.WriteString(strings.ReplaceAll(line, "\n", " ") + "\n")
			_ = f.Close()
		}
	}
}

// History returns a copy of the recorded lines.
func (e *Engine) History() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, len(e.history))
	copy(out, e.history)
	return out
}

// Run reads lines until EOF or exit.
func (e *Engine) Run(ctx context.Context) error {
	_ = e.LoadHistory()
	interactive := isTerminal(e.In)
	if interactive && e.HistoryPath != "" {
		// Completion and history navigation are only meaningful on a terminal;
		// piped input follows the same Execute path without prompts.
		return e.runInteractive(ctx)
	}
	sc := bufio.NewScanner(e.In)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if err := e.Execute(ctx, sc.Text()); err != nil {
			if err == errExit {
				return nil
			}
			_, _ = fmt.Fprintln(e.Err, err)
		}
	}
	return sc.Err()
}

var errExit = fmt.Errorf("repl: exit")

func (e *Engine) runInteractive(ctx context.Context) error {
	restore, err := e.makeRaw()
	if err != nil {
		return err
	}
	defer restore()
	r := bufio.NewReader(e.In)
	histIdx := -1
	for {
		_, _ = fmt.Fprint(e.Out, e.Prompt())
		line, err := e.readLine(r, &histIdx)
		if err != nil {
			if err == io.EOF {
				_, _ = fmt.Fprintln(e.Out)
				return nil
			}
			if err == errExit {
				return nil
			}
			return err
		}
		_, _ = fmt.Fprintln(e.Out)
		if strings.TrimSpace(line) == "" {
			continue
		}
		if err := e.Execute(ctx, line); err != nil {
			if err == errExit {
				return nil
			}
			_, _ = fmt.Fprintln(e.Err, err)
		}
	}
}

func (e *Engine) readLine(r *bufio.Reader, histIdx *int) (string, error) {
	var buf []rune
	hist := e.History()
	redraw := func() {
		_, _ = fmt.Fprintf(e.Out, "\r\x1b[2K%s%s", e.Prompt(), string(buf))
	}
	for {
		b, err := r.ReadByte()
		if err != nil {
			if len(buf) > 0 {
				return string(buf), nil
			}
			return "", err
		}
		switch b {
		case '\r', '\n':
			return string(buf), nil
		case 3: // Ctrl-C
			buf = buf[:0]
			return "", nil
		case 4: // Ctrl-D
			if len(buf) == 0 {
				return "", io.EOF
			}
		case 127, 8:
			if len(buf) > 0 {
				buf = buf[:len(buf)-1]
				redraw()
			}
		case 9: // Tab
			line := string(buf)
			matches := e.completeLocal(line)
			if len(matches) == 1 {
				word := matches[0]
				if i := strings.LastIndexAny(line, " \t"); i >= 0 {
					buf = []rune(line[:i+1] + word)
				} else {
					buf = []rune(word)
				}
				redraw()
			} else if len(matches) > 1 {
				_, _ = fmt.Fprint(e.Out, "\r\n"+strings.Join(matches, "  ")+"\r\n")
				redraw()
			}
		case 27: // escape sequence (arrows)
			b2, err := r.ReadByte()
			if err != nil {
				continue
			}
			if b2 != '[' {
				continue
			}
			b3, err := r.ReadByte()
			if err != nil {
				continue
			}
			switch b3 {
			case 'A': // up
				if len(hist) == 0 {
					continue
				}
				if *histIdx < 0 {
					*histIdx = len(hist)
				}
				if *histIdx > 0 {
					*histIdx--
				}
				buf = []rune(hist[*histIdx])
				redraw()
			case 'B': // down
				if *histIdx < 0 {
					continue
				}
				*histIdx++
				if *histIdx >= len(hist) {
					*histIdx = -1
					buf = nil
				} else {
					buf = []rune(hist[*histIdx])
				}
				redraw()
			case 'C', 'D':
				// cursor keys are ignored; input is append-only
			}
		default:
			if b >= 32 || b == '\t' {
				buf = append(buf, rune(b))
				_, _ = fmt.Fprint(e.Out, string(b))
			}
		}
	}
}

// Execute runs one input line.
func (e *Engine) Execute(ctx context.Context, line string) error {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil
	}
	switch line {
	case "exit", "quit":
		return errExit
	case "help", "?":
		e.printHelp()
		return nil
	case "history":
		for i, h := range e.History() {
			_, _ = fmt.Fprintf(e.Out, "%4d  %s\n", i+1, h)
		}
		return nil
	case "clear":
		_, _ = fmt.Fprint(e.Out, "\x1b[2J\x1b[H")
		return nil
	}
	if strings.HasPrefix(line, "!") {
		if n, err := strconv.Atoi(line[1:]); err == nil {
			hist := e.History()
			if n < 1 || n > len(hist) {
				return fmt.Errorf("repl: history entry %d out of range", n)
			}
			return e.Execute(ctx, hist[n-1])
		}
		e.record(line)
		return e.localShell(ctx, line[1:])
	}
	if strings.HasPrefix(line, "use") {
		if err := e.handleUse(line); err != nil {
			return err
		}
		e.record(line)
		return nil
	}
	e.record(line)
	forceLocal := false
	if strings.HasPrefix(line, ":") {
		forceLocal = true
		line = strings.TrimSpace(line[1:])
		if line == "" {
			return nil
		}
	}
	s := e.Context()
	if s.Remote() && !forceLocal {
		return e.remoteExec(ctx, s, line)
	}
	words, err := SplitWords(line)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		return nil
	}
	if e.Dispatch == nil {
		return fmt.Errorf("repl: no local command dispatcher configured")
	}
	return e.Dispatch(ctx, words)
}

func (e *Engine) handleUse(line string) error {
	fields, err := SplitWords(line)
	if err != nil {
		return err
	}
	if len(fields) == 1 {
		s := e.Context()
		_, _ = fmt.Fprintf(e.Out, "host=%s session=%s user=%s\n", s.Host, s.Session, s.User)
		return nil
	}
	if len(fields) == 2 && fields[1] == "local" {
		e.mu.Lock()
		e.state = State{}
		e.mu.Unlock()
		return nil
	}
	if len(fields) < 3 {
		return fmt.Errorf("repl: usage: use host <name> | use session <id> | use user <name> | use local")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	switch fields[1] {
	case "host":
		e.state.Host, e.state.Session = fields[2], ""
	case "session":
		e.state.Session, e.state.Host = fields[2], ""
	case "user":
		e.state.User = fields[2]
	case "local":
		e.state = State{}
	default:
		return fmt.Errorf("repl: unknown context %q (want host, session, user or local)", fields[1])
	}
	return nil
}

func (e *Engine) localShell(ctx context.Context, command string) error {
	if strings.TrimSpace(command) == "" {
		return nil
	}
	sh := "sh"
	if runtime.GOOS == "windows" {
		sh = "cmd"
	}
	var cmd *exec.Cmd
	if sh == "cmd" {
		cmd = exec.CommandContext(ctx, sh, "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, sh, "-c", command)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, e.Out, e.Err
	return cmd.Run()
}

func (e *Engine) remoteExec(ctx context.Context, s State, line string) error {
	if e.Backend == nil {
		return fmt.Errorf("repl: remote input needs a daemon connection")
	}
	req := wire.ExecRequest{Command: line, Mode: "sync", Target: s.Host}
	if s.Session != "" {
		req.Session, req.Target = s.Session, ""
	}
	task, err := e.Backend.Exec(ctx, req)
	if err != nil {
		return err
	}
	if task == nil {
		return fmt.Errorf("repl: daemon returned no task")
	}
	if out, err := e.Backend.TaskOutput(ctx, task.ID, wire.OutputSpec{Mode: "full"}); err == nil && out != nil {
		_, _ = e.Out.Write(out.Bytes)
	}
	if task.Error != "" {
		_, _ = fmt.Fprintln(e.Err, task.Error)
	}
	return nil
}

func (e *Engine) printHelp() {
	_, _ = fmt.Fprintln(e.Out, "Local commands (prefix ':' in a remote context to force local):")
	_, _ = fmt.Fprintln(e.Out, "  use host <name> | use session <id> | use user <name> | use local | use")
	_, _ = fmt.Fprintln(e.Out, "  history | !<n> (replay) | !<command> (local shell) | clear | help | exit")
	_, _ = fmt.Fprintln(e.Out, "Local MSSH commands:")
	if len(e.Commands) > 0 {
		_, _ = fmt.Fprintln(e.Out, "  "+strings.Join(e.Commands, " "))
	}
	_, _ = fmt.Fprintln(e.Out, "In a remote context plain lines are sent to the remote host or session;")
	_, _ = fmt.Fprintln(e.Out, "prefix a line with ':' to run a local MSSH command instead.")
}

// completeLocal returns completion candidates for the last whitespace token.
func (e *Engine) completeLocal(line string) []string {
	trimmed := strings.TrimLeft(line, " \t")
	words := strings.Fields(trimmed)
	prefix := ""
	if i := strings.LastIndexAny(line, " \t"); i >= 0 {
		prefix = line[i+1:]
	} else if len(line) > 0 {
		prefix = line
	}
	_ = words
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && strings.HasPrefix(s, prefix) && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if !strings.ContainsAny(trimmed, " \t") || strings.HasPrefix(trimmed, ":") && !strings.ContainsAny(strings.TrimPrefix(trimmed, ":"), " \t") {
		for _, b := range builtins {
			add(b)
		}
		for _, c := range e.Commands {
			add(c)
		}
		if strings.HasPrefix(trimmed, "use ") {
			for _, w := range []string{"host", "session", "user", "local"} {
				add(w)
			}
		}
	} else if strings.HasPrefix(trimmed, "use ") {
		fields := strings.Fields(trimmed)
		if len(fields) >= 2 {
			switch fields[1] {
			case "host":
				for _, h := range e.completeHosts() {
					add(h)
				}
			case "session":
				for _, s := range e.completeSessions() {
					add(s)
				}
			}
		}
	}
	// history prefix matches apply only to the command word
	if !strings.ContainsAny(trimmed, " \t") {
		for _, h := range e.History() {
			if strings.HasPrefix(h, prefix) && h != prefix {
				add(h)
			}
		}
	}
	sort.Strings(out)
	if len(out) > 50 {
		out = out[:50]
	}
	return out
}

// Complete returns completion candidates for the last token of line.
func (e *Engine) Complete(line string) []string { return e.completeLocal(line) }

func (e *Engine) completeHosts() []string {
	if e.Backend == nil {
		return nil
	}
	hosts, err := e.Backend.HostList(context.Background())
	if err != nil {
		return nil
	}
	var out []string
	for _, h := range hosts {
		out = append(out, h.Name)
	}
	sort.Strings(out)
	return out
}

func (e *Engine) completeSessions() []string {
	if e.Backend == nil {
		return nil
	}
	sessions, err := e.Backend.SessionList(context.Background(), wire.SessionFilter{})
	if err != nil {
		return nil
	}
	var out []string
	for _, s := range sessions {
		out = append(out, s.ID)
	}
	sort.Strings(out)
	return out
}

// SplitWords splits a command line into words honouring single and double
// quotes and backslash escapes.
func SplitWords(line string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inWord := false
	quote := rune(0)
	escaped := false
	for _, r := range line {
		switch {
		case escaped:
			cur.WriteRune(r)
			inWord, escaped = true, false
		case r == '\\' && quote != '\'':
			escaped, inWord = true, true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == ' ' || r == '\t':
			if inWord {
				out = append(out, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("repl: unterminated quote")
	}
	if inWord {
		out = append(out, cur.String())
	}
	return out, nil
}

func isTerminal(r io.Reader) bool {
	f, ok := r.(interface{ Fd() uintptr })
	return ok && term.IsTerminal(int(f.Fd()))
}

// makeRaw puts the terminal attached to e.In (or stdin) into raw mode.
func (e *Engine) makeRaw() (func(), error) {
	f, ok := e.In.(interface{ Fd() uintptr })
	if !ok {
		return func() {}, nil
	}
	fd := int(f.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return nil, err
	}
	return func() { _ = term.Restore(fd, old) }, nil
}

// Stdio reports whether r is a terminal file; helper for the CLI.
func Stdio(r io.Reader) bool { return isTerminal(r) }
