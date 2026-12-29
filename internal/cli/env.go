package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"mssh/internal/daemonclient"
	"mssh/internal/errcode"
	"mssh/internal/i18n"
	"mssh/internal/render"
	"mssh/internal/wire"
)

// env carries the per-invocation state shared by every command.
type env struct {
	g       *globalFlags
	stdin   io.Reader
	stdout  io.Writer
	stderr  io.Writer
	lang    i18n.Lang
	backend wire.Backend // injected by tests; nil means connect to the daemon
}

func newEnv(g *globalFlags, stdin io.Reader, stdout, stderr io.Writer, backend wire.Backend) *env {
	return &env{g: g, stdin: stdin, stdout: stdout, stderr: stderr, lang: i18n.Detect(os.Getenv), backend: backend}
}

func (e *env) tr(key string, args ...any) string { return i18n.T(e.lang, key, args...) }

func (e *env) notice(key string, args ...any) {
	if e.g.output == "quiet" {
		return
	}
	_, _ = fmt.Fprintln(e.stderr, e.tr(key, args...))
}

// backendFor returns the daemon backend (or the injected test double) and a
// cleanup function that must be called when the command finishes.
func (e *env) backendFor() (wire.Backend, func(), error) {
	if e.backend != nil {
		return e.backend, func() {}, nil
	}
	c, err := daemonClient(e.g)
	if err != nil {
		return nil, nil, err
	}
	return c, func() { _ = c.Close() }, nil
}

// render writes v to stdout in the selected output format.
func (e *env) render(v any, columns ...string) error {
	if err := validateOutput(e.g.output); err != nil {
		return err
	}
	b, err := render.Encode(v, render.Options{Format: e.g.output, Columns: columns})
	if err != nil {
		return errcode.New(errcode.CodeInvalidArgument, err.Error())
	}
	_, err = e.stdout.Write(b)
	return err
}

// renderRaw writes pre-encoded bytes to stdout after validating the format.
func (e *env) renderRaw(b []byte) error {
	if err := validateOutput(e.g.output); err != nil {
		return err
	}
	if e.g.output == "quiet" {
		return nil
	}
	_, err := e.stdout.Write(b)
	if err != nil {
		return err
	}
	if len(b) > 0 && b[len(b)-1] != '\n' {
		_, err = e.stdout.Write([]byte("\n"))
	}
	return err
}

type rawCaller interface {
	Call(ctx context.Context, method string, params, out any) error
}

// rawClient connects and returns a client that can call daemon methods outside
// the wire.Backend contract (approval decisions, client administration).
func (e *env) rawClient() (rawCaller, func(), error) {
	if e.backend != nil {
		rc, ok := e.backend.(rawCaller)
		if !ok {
			return nil, nil, errcode.New(errcode.CodeUnavailable, "this command needs a daemon connection")
		}
		return rc, func() {}, nil
	}
	c, err := daemonClient(e.g)
	if err != nil {
		return nil, nil, err
	}
	return c, func() { _ = c.Close() }, nil
}

// statusLine reports CLI-side exit code handling for a finished task. Remote
// exit codes are data printed with the task and never become the CLI exit
// code (Q167).
func (e *env) taskResult(t *wire.TaskInfo) error {
	switch t.Status {
	case "waiting_approval", "waiting_input", "waiting_human":
		return errcode.New(errcode.CodeHumanRequired, fmt.Sprintf("task %s is %s; resolve the pending request and inspect task %s", t.ID, t.Status, t.ID))
	case "denied":
		return errcode.New(errcode.CodePermissionDenied, fmt.Sprintf("task %s was denied: %s", t.ID, t.Error))
	}
	return nil
}

func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		return time.Now().Add(-d), nil
	}
	return time.Time{}, errcode.New(errcode.CodeInvalidArgument, "invalid time or duration "+strconv.Quote(s))
}

func parseJSONArg(s string, out any) error {
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "@") {
		b, err := os.ReadFile(strings.TrimPrefix(s, "@"))
		if err != nil {
			return errcode.New(errcode.CodeInvalidArgument, "cannot read "+s+": "+err.Error())
		}
		s = string(b)
	}
	if err := json.Unmarshal([]byte(s), out); err != nil {
		return errcode.New(errcode.CodeInvalidArgument, "invalid JSON value: "+err.Error())
	}
	return nil
}

func parseStringSlice(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseKeyValues(items []string) ([]string, error) {
	out := make([]string, 0, len(items))
	for _, it := range items {
		if !strings.Contains(it, "=") {
			return nil, errcode.New(errcode.CodeInvalidArgument, "expected KEY=VALUE, got "+strconv.Quote(it))
		}
		out = append(out, it)
	}
	return out, nil
}

// splitTarget parses a file target argument: PATH, [user@]host:PATH or
// host:PATH. A local path is returned with an empty Host.
func splitTarget(arg, user string, port int) wire.FileTarget {
	t := wire.FileTarget{User: user, Port: port}
	if arg == "local" || strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, "./") || strings.HasPrefix(arg, "../") {
		t.Path = strings.TrimPrefix(arg, "local:")
		return t
	}
	// host:path where host is not a Windows drive letter.
	if i := strings.Index(arg, ":"); i > 0 && (i+1 < len(arg) || arg[i+1:] != "") {
		head, path := arg[:i], arg[i+1:]
		if !isWindowsDrive(head) && !strings.Contains(head, "/") && path != "" {
			t.Host = head
			t.Path = path
			return t
		}
	}
	t.Path = arg
	return t
}

func isWindowsDrive(s string) bool {
	return len(s) == 1 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z'))
}

// structColumns returns the JSON field names of a struct type in order; it is
// used to choose default table columns for output.
func structColumns(v any) []string {
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	var cols []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name := f.Tag.Get("json")
		if name == "" || name == "-" {
			continue
		}
		name = strings.Split(name, ",")[0]
		if name != "" {
			cols = append(cols, name)
		}
	}
	return cols
}

var _ = daemonclient.ConvertError
