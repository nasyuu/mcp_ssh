package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/i18n"
	"mssh/internal/wire"
)

type envBackend struct{ wire.Backend }

type envRawBackend struct {
	wire.Backend
	called bool
}

func (r *envRawBackend) Call(_ context.Context, _ string, _, _ any) error {
	r.called = true
	return nil
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestEnvBackendRenderAndRawClient(t *testing.T) {
	var out, errOut bytes.Buffer
	e := newEnv(&globalFlags{output: "json"}, strings.NewReader(""), &out, &errOut, nil)
	if e.lang != i18n.Detect(os.Getenv) {
		t.Fatalf("lang = %v", e.lang)
	}
	// Injected backend is returned as-is.
	be := &envRawBackend{}
	e.backend = be
	got, cleanup, err := e.backendFor()
	if err != nil || got != be || cleanup == nil {
		t.Fatalf("backendFor type=%T err=%v", got, err)
	}
	cleanup()
	// rawClient accepts backends implementing Call.
	rc, rcleanup, err := e.rawClient()
	if err != nil || rc != be || rcleanup == nil {
		t.Fatalf("rawClient err=%v", err)
	}
	rcleanup()
	if err := rc.Call(context.Background(), "x", nil, nil); err != nil || !be.called {
		t.Fatalf("rawCaller Call = %v called=%v", err, be.called)
	}
	// A backend without Call (only the embedded interface) is rejected.
	e.backend = envBackend{}
	if _, _, err := e.rawClient(); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("rawClient non-raw err = %v", err)
	}
	// render JSON and YAML.
	out.Reset()
	if err := e.render(map[string]string{"a": "b"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"a": "b"`) {
		t.Fatalf("render json = %q", out.String())
	}
	e.g.output = "yaml"
	out.Reset()
	if err := e.render(map[string]string{"a": "b"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "a: b") {
		t.Fatalf("render yaml = %q", out.String())
	}
	e.g.output = "invalid"
	if err := e.render(map[string]string{}); err == nil {
		t.Fatal("render invalid output must fail")
	}
	// Unsupported value fails rendering with INVALID_ARGUMENT.
	e.g.output = "json"
	if err := e.render(make(chan int)); !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("render channel err = %v", err)
	}
	// Writer failure is propagated by render.
	e.stdout = failingWriter{err: errors.New("write boom")}
	if err := e.render(map[string]string{"a": "b"}); err == nil {
		t.Fatal("render writer failure must be reported")
	}

	// renderRaw: quiet suppresses output; text adds a trailing newline.
	var rawOut bytes.Buffer
	e = newEnv(&globalFlags{output: "quiet"}, strings.NewReader(""), &rawOut, &errOut, nil)
	if err := e.renderRaw([]byte("ignored")); err != nil || rawOut.Len() != 0 {
		t.Fatalf("renderRaw quiet = %q, %v", rawOut.String(), err)
	}
	e.g.output = "text"
	if err := e.renderRaw([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if rawOut.String() != "abc\n" {
		t.Fatalf("renderRaw text = %q", rawOut.String())
	}
	if err := e.renderRaw([]byte("abc\n")); err != nil || rawOut.String() != "abc\nabc\n" {
		t.Fatalf("renderRaw newline = %q, %v", rawOut.String(), err)
	}
	e.g.output = "bad"
	if err := e.renderRaw(nil); err == nil {
		t.Fatal("renderRaw invalid output must fail")
	}
	e.g.output = "text"
	e.stdout = failingWriter{err: errors.New("boom")}
	if err := e.renderRaw([]byte("x")); err == nil {
		t.Fatal("renderRaw writer failure must be reported")
	}
}

func TestEnvDaemonBackendErrorAndTaskResult(t *testing.T) {
	dataDir := t.TempDir()
	e := newEnv(&globalFlags{dataDir: dataDir, output: "text"}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{}, nil)
	if _, _, err := e.backendFor(); err == nil {
		t.Fatal("backendFor without daemon must fail")
	}
	if _, _, err := e.rawClient(); err == nil {
		t.Fatal("rawClient without daemon must fail")
	}

	waiting := []string{"waiting_approval", "waiting_input", "waiting_human"}
	for _, st := range waiting {
		err := e.taskResult(&wire.TaskInfo{ID: "t1", Status: st})
		if !errors.Is(err, errcode.ErrHumanRequired) {
			t.Errorf("taskResult(%s) = %v", st, err)
		}
	}
	if err := e.taskResult(&wire.TaskInfo{ID: "t1", Status: "denied", Error: "no"}); !errors.Is(err, errcode.ErrPermissionDenied) {
		t.Errorf("taskResult denied = %v", err)
	}
	for _, st := range []string{"succeeded", "running", "failed", "cancelled"} {
		if err := e.taskResult(&wire.TaskInfo{ID: "t1", Status: st}); err != nil {
			t.Errorf("taskResult(%s) = %v", st, err)
		}
	}
}

func TestEnvParsingHelpers(t *testing.T) {
	if tm, err := parseTime(""); err != nil || !tm.IsZero() {
		t.Fatalf("parseTime empty = %v, %v", tm, err)
	}
	want := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	if tm, err := parseTime(want.Format(time.RFC3339)); err != nil || !tm.Equal(want) {
		t.Fatalf("parseTime rfc3339 = %v, %v", tm, err)
	}
	if tm, err := parseTime("5m"); err != nil || time.Since(tm) < 4*time.Minute || time.Since(tm) > 6*time.Minute {
		t.Fatalf("parseTime duration = %v, %v", tm, err)
	}
	if _, err := parseTime("garbage"); !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("parseTime garbage = %v", err)
	}

	var obj map[string]any
	if err := parseJSONArg("", &obj); err != nil || obj != nil {
		t.Fatalf("parseJSONArg empty = %v, %v", obj, err)
	}
	if err := parseJSONArg(`{"a":1}`, &obj); err != nil || obj["a"] != float64(1) {
		t.Fatalf("parseJSONArg inline = %v, %v", obj, err)
	}
	path := filepath.Join(t.TempDir(), "arg.json")
	if err := os.WriteFile(path, []byte(`{"b":"c"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	obj = nil
	if err := parseJSONArg("@"+path, &obj); err != nil || obj["b"] != "c" {
		t.Fatalf("parseJSONArg file = %v, %v", obj, err)
	}
	if err := parseJSONArg("@"+filepath.Join(t.TempDir(), "missing"), &obj); !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("parseJSONArg missing file = %v", err)
	}
	if err := parseJSONArg("{", &obj); !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("parseJSONArg bad json = %v", err)
	}

	kv, err := parseKeyValues([]string{"A=1", "B="})
	if err != nil || len(kv) != 2 {
		t.Fatalf("parseKeyValues = %v, %v", kv, err)
	}
	if _, err := parseKeyValues([]string{"NOEQ"}); !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("parseKeyValues bad = %v", err)
	}

	cases := []struct {
		arg      string
		wantHost string
		wantPath string
	}{
		{"/tmp/file", "", "/tmp/file"},
		{"./rel", "", "./rel"},
		{"../up", "", "../up"},
		{"local", "", "local"},
		{"user@host:/etc", "user@host", "/etc"},
		{"host:", "", "host:"},
		{"a:b:c", "", "a:b:c"},
		{"ab:c:d", "ab", "c:d"},
		{"dir/file:x", "", "dir/file:x"},
		{"C:/x", "", "C:/x"},
		{"plain", "", "plain"},
	}
	for _, tc := range cases {
		got := splitTarget(tc.arg, "u", 2222)
		if got.Host != tc.wantHost || got.Path != tc.wantPath || got.User != "u" || got.Port != 2222 {
			t.Errorf("splitTarget(%q) = %+v, want host=%q path=%q", tc.arg, got, tc.wantHost, tc.wantPath)
		}
	}
	for _, tc := range []struct {
		s  string
		ok bool
	}{{"c", true}, {"Z", true}, {"cc", false}, {"", false}, {"1", false}, {"/", false}} {
		if got := isWindowsDrive(tc.s); got != tc.ok {
			t.Errorf("isWindowsDrive(%q) = %v", tc.s, got)
		}
	}
	// Ensure both io import and bytes are used across the test file.
	var _ io.Reader = strings.NewReader("")
}
