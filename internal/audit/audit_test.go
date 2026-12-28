package audit_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/audit"
	"mssh/internal/redact"
)

// fixedTime is a deterministic clock for records and file names.
var fixedTime = time.Date(2026, 12, 29, 1, 2, 3, 500000000, time.UTC)

// redactText is the real redactor, shared by tests that count hook calls.
var redactText = redact.New().Text

// newOptions returns options rooted at a fresh temporary directory with the
// real redactor installed as the hook.
func newOptions(t *testing.T) audit.Options {
	t.Helper()
	r := redact.New()
	return audit.Options{
		Dir:          t.TempDir(),
		Redact:       r.Text,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		VerifyOnOpen: true,
	}
}

func openLogger(t *testing.T, opts audit.Options) *audit.Logger {
	t.Helper()
	l, err := audit.Open(opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func logRecord(t *testing.T, l *audit.Logger, rec audit.Record) {
	t.Helper()
	if err := l.Log(context.Background(), rec); err != nil {
		t.Fatalf("Log: %v", err)
	}
}

// rec returns a minimal but fully populated record for action.
func rec(action string) audit.Record {
	return audit.Record{
		Class:         audit.ClassOps,
		Actor:         audit.Actor{ClientID: "cli-1", ClientKind: "cli", OSUser: "alice", UID: 501},
		Action:        action,
		Target:        "host-1",
		RemoteUser:    "deploy",
		Decision:      "allow",
		Reason:        "reason for " + action,
		Result:        "ok",
		Risk:          "low",
		ApprovalID:    "ap-1",
		CorrelationID: "corr-1",
		RequestID:     "req-1",
		SessionID:     "sess-1",
		TaskID:        "task-1",
		DurationMS:    7,
		Detail:        map[string]string{"key": "value"},
	}
}

// fileSeq extracts the per-class file number from an audit file name.
func fileSeq(t *testing.T, name string) int64 {
	t.Helper()
	s := strings.TrimSuffix(name, ".jsonl")
	i := strings.LastIndexByte(s, '-')
	if i < 0 {
		t.Fatalf("%s: no file sequence", name)
	}
	n, err := strconv.ParseInt(s[i+1:], 10, 64)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return n
}

// classFiles returns the jsonl files of class in dir ordered by file seq.
func classFiles(t *testing.T, dir string, class audit.Class) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var files []string
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasPrefix(name, string(class)+"-") || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		files = append(files, filepath.Join(dir, name))
	}
	slices.SortFunc(files, func(a, b string) int {
		return int(fileSeq(t, filepath.Base(a)) - fileSeq(t, filepath.Base(b)))
	})
	return files
}

// readLines returns the newline-terminated lines of path.
func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile %s: %v", path, err)
	}
	s := string(data)
	if s == "" {
		return nil
	}
	if !strings.HasSuffix(s, "\n") {
		t.Fatalf("%s: missing trailing newline", path)
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

func decodeLine(t *testing.T, line string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var v map[string]any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %q: %v", line, err)
	}
	return v
}

func str(t *testing.T, v any) string {
	t.Helper()
	s, ok := v.(string)
	if !ok {
		t.Fatalf("value %v is not a string", v)
	}
	return s
}

func num(t *testing.T, v any) int64 {
	t.Helper()
	n, ok := v.(json.Number)
	if !ok {
		t.Fatalf("value %v is not a number", v)
	}
	i, err := n.Int64()
	if err != nil {
		t.Fatalf("value %v: %v", v, err)
	}
	return i
}

// canonicalJSON re-encodes the record fields of a stored line with sorted
// keys at every level, independently of the package implementation.
func canonicalJSON(t *testing.T, raw map[string]json.RawMessage) []byte {
	t.Helper()
	for _, k := range []string{"seq", "prev", "hash"} {
		delete(raw, k)
	}
	compact, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(compact))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode: %v", err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return out
}

// verifyChainFrom re-derives the hash chain of path starting from prev and
// returns the last seq and hash. It fails the test on any mismatch.
func verifyChainFrom(t *testing.T, path, prev string) (lastSeq int64, lastHash string) {
	t.Helper()
	for i, line := range readLines(t, path) {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			t.Fatalf("%s:%d: %v", path, i+1, err)
		}
		var seqText json.Number
		var prevText, hashText string
		if err := json.Unmarshal(raw["seq"], &seqText); err != nil {
			t.Fatalf("%s:%d: seq: %v", path, i+1, err)
		}
		if err := json.Unmarshal(raw["prev"], &prevText); err != nil {
			t.Fatalf("%s:%d: prev: %v", path, i+1, err)
		}
		if err := json.Unmarshal(raw["hash"], &hashText); err != nil {
			t.Fatalf("%s:%d: hash: %v", path, i+1, err)
		}
		if prevText != prev {
			t.Fatalf("%s:%d: prev %q does not link to previous hash %q", path, i+1, prevText, prev)
		}
		seq, err := strconv.ParseInt(string(seqText), 10, 64)
		if err != nil {
			t.Fatalf("%s:%d: seq %q: %v", path, i+1, seqText, err)
		}
		sum := sha256.Sum256(append(append([]byte(prev), seqText...), canonicalJSON(t, raw)...))
		if want := hex.EncodeToString(sum[:]); want != hashText {
			t.Fatalf("%s:%d: hash %s, recomputed %s", path, i+1, hashText, want)
		}
		prev = hashText
		lastSeq = seq
	}
	return lastSeq, prev
}

func verifyChain(t *testing.T, path string) (int64, string) {
	t.Helper()
	return verifyChainFrom(t, path, "")
}

func TestLogAppendsChainedJSONLines(t *testing.T) {
	opts := newOptions(t)
	opts.Now = func() time.Time { return fixedTime }
	l := openLogger(t, opts)

	logRecord(t, l, audit.Record{
		Time:          fixedTime,
		Class:         audit.ClassOps,
		Actor:         audit.Actor{ClientID: "cli-1", ClientKind: "cli", OSUser: "alice", UID: 501},
		Action:        "task.exec",
		Target:        "web-1:/srv/app",
		RemoteUser:    "deploy",
		Decision:      "allow",
		Reason:        "plan approved",
		Result:        "ok",
		Risk:          "low",
		ApprovalID:    "ap-1",
		CorrelationID: "corr-1",
		RequestID:     "req-1",
		SessionID:     "sess-1",
		TaskID:        "task-1",
		DurationMS:    42,
		Detail:        map[string]string{"cmd": "ls", "node": "web-1"},
	})
	logRecord(t, l, audit.Record{
		Action:   "policy.deny",
		Target:   "db-1",
		Decision: "deny",
		Reason:   "root login blocked",
		Result:   "denied",
		Risk:     "high",
	})
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	files := classFiles(t, opts.Dir, audit.ClassOps)
	if len(files) != 1 {
		t.Fatalf("got %d ops files, want 1", len(files))
	}
	if name := filepath.Base(files[0]); !regexp.MustCompile(`^ops-\d{8}-1\.jsonl$`).MatchString(name) {
		t.Fatalf("unexpected file name %q", name)
	}
	lines := readLines(t, files[0])
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2", len(lines))
	}

	// Detail keys are sorted on write.
	if i, j := strings.Index(lines[0], `"cmd"`), strings.Index(lines[0], `"node"`); i < 0 || j < 0 || i > j {
		t.Fatalf("detail keys not sorted: %s", lines[0])
	}

	got := decodeLine(t, lines[0])
	for key, want := range map[string]string{
		"prev": "", "time": "2026-12-29T01:02:03.5Z", "class": "ops", "action": "task.exec",
		"target": "web-1:/srv/app", "remote_user": "deploy", "decision": "allow", "reason": "plan approved",
		"result": "ok", "risk": "low", "approval_id": "ap-1", "correlation_id": "corr-1",
		"request_id": "req-1", "session_id": "sess-1", "task_id": "task-1",
	} {
		if str(t, got[key]) != want {
			t.Errorf("%s = %q, want %q", key, got[key], want)
		}
	}
	if num(t, got["seq"]) != 1 || num(t, got["duration_ms"]) != 42 {
		t.Errorf("seq/duration_ms = %v/%v, want 1/42", got["seq"], got["duration_ms"])
	}
	if len(str(t, got["hash"])) != 64 {
		t.Errorf("hash %q is not 64 hex characters", got["hash"])
	}
	actor, ok := got["actor"].(map[string]any)
	if !ok {
		t.Fatalf("actor %v is not an object", got["actor"])
	}
	for key, want := range map[string]string{"client_id": "cli-1", "client_kind": "cli", "os_user": "alice"} {
		if str(t, actor[key]) != want {
			t.Errorf("actor.%s = %q, want %q", key, actor[key], want)
		}
	}
	if num(t, actor["uid"]) != 501 {
		t.Errorf("actor.uid = %v, want 501", actor["uid"])
	}
	detail, ok := got["detail"].(map[string]any)
	if !ok || len(detail) != 2 || str(t, detail["cmd"]) != "ls" || str(t, detail["node"]) != "web-1" {
		t.Errorf("detail = %v, want cmd=ls node=web-1", got["detail"])
	}

	// Second record: empty class defaults to ops, zero time becomes the
	// clock's "now", which is the injected fixed time here.
	got = decodeLine(t, lines[1])
	if str(t, got["class"]) != "ops" || str(t, got["action"]) != "policy.deny" || num(t, got["seq"]) != 2 {
		t.Errorf("second record = class %v action %v seq %v", got["class"], got["action"], got["seq"])
	}
	if str(t, got["prev"]) != str(t, decodeLine(t, lines[0])["hash"]) {
		t.Errorf("second record does not link to the first: prev %q", got["prev"])
	}
	ts, err := time.Parse(time.RFC3339Nano, str(t, got["time"]))
	if err != nil || !ts.Equal(fixedTime) {
		t.Errorf("second record time %v (%v), want the injected clock %v", got["time"], err, fixedTime)
	}

	// The chain verifies independently of the package.
	lastSeq, lastHash := verifyChain(t, files[0])
	if lastSeq != 2 || lastHash != str(t, got["hash"]) {
		t.Errorf("chain ends at seq %d hash %s", lastSeq, lastHash)
	}
}

// Without an injected clock a zero Time is stamped with the system clock at
// the moment of the write.
func TestLogUsesSystemClockWhenTimeIsZero(t *testing.T) {
	opts := newOptions(t)
	opts.Now = nil
	l := openLogger(t, opts)
	t.Cleanup(func() { _ = l.Close() })
	before := time.Now().UTC().Truncate(time.Microsecond)
	logRecord(t, l, audit.Record{Action: "task.exec", Target: "web-1"})
	after := time.Now().UTC()

	line := readLines(t, classFiles(t, opts.Dir, audit.ClassOps)[0])[0]
	ts, err := time.Parse(time.RFC3339Nano, str(t, decodeLine(t, line)["time"]))
	if err != nil {
		t.Fatalf("time: %v", err)
	}
	if ts.Before(before) || ts.After(after) {
		t.Errorf("record time %v is not between %v and %v", ts, before, after)
	}
	if h := l.Health(); h.LastWriteAt.Before(before) || h.LastWriteAt.After(after) {
		t.Errorf("Health().LastWriteAt %v is not between %v and %v", h.LastWriteAt, before, after)
	}
}

type recordingHook struct {
	mu    sync.Mutex
	inner func(string) string
	seen  []string
}

func (h *recordingHook) call(s string) string {
	h.mu.Lock()
	h.seen = append(h.seen, s)
	h.mu.Unlock()
	return h.inner(s)
}

func (h *recordingHook) contains(s string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Contains(h.seen, s)
}

func (h *recordingHook) seenTexts() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.seen...)
}

func (h *recordingHook) reset() {
	h.mu.Lock()
	h.seen = nil
	h.mu.Unlock()
}

func TestLogRedactsFreeTextBeforeWriting(t *testing.T) {
	secrets := redact.NewSecretSet()
	secrets.Add("s3cr3t-value")
	hook := &recordingHook{inner: redact.New(redact.WithSecrets(secrets)).Text}
	opts := newOptions(t)
	opts.Redact = hook.call
	l := openLogger(t, opts)

	logRecord(t, l, audit.Record{
		Class:         audit.ClassSecurity,
		Actor:         audit.Actor{ClientID: "cli-1", ClientKind: "cli", OSUser: "alice", UID: 501},
		Action:        "policy.deny",
		Target:        "backup@s3cr3t-value-host",
		RemoteUser:    "root",
		Decision:      "deny",
		Reason:        "denied: password=hunter2",
		Result:        "denied",
		Risk:          "high",
		ApprovalID:    "ap-1",
		CorrelationID: "corr-1",
		RequestID:     "req-1",
		SessionID:     "sess-token=abc123",
		TaskID:        "task-1",
		Detail:        map[string]string{"url": "https://admin:secret@h.internal/x", "note": "plain"},
	})
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	files := classFiles(t, opts.Dir, audit.ClassSecurity)
	if len(files) != 1 {
		t.Fatalf("got %d security files, want 1", len(files))
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	for _, secret := range []string{"hunter2", "s3cr3t-value", "admin:secret@"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Errorf("secret %q reached disk", secret)
		}
	}
	if !bytes.Contains(data, []byte("[REDACTED]")) {
		t.Errorf("no placeholder on disk: %s", data)
	}

	got := decodeLine(t, readLines(t, files[0])[0])
	actor := got["actor"].(map[string]any)
	detail := got["detail"].(map[string]any)
	for key, want := range map[string]string{
		"action": "policy.deny", "decision": "deny", "result": "denied", "risk": "high", "class": "security",
		"approval_id": "ap-1", "correlation_id": "corr-1", "request_id": "req-1", "task_id": "task-1",
		// Identifiers stay verbatim even when they look like a secret.
		"session_id": "sess-token=abc123",
	} {
		if str(t, got[key]) != want {
			t.Errorf("%s = %q, want %q", key, got[key], want)
		}
	}
	if str(t, actor["client_kind"]) != "cli" || num(t, actor["uid"]) != 501 {
		t.Errorf("actor codes altered: %v", actor)
	}
	if str(t, detail["url"]) != "https://admin:[REDACTED]@h.internal/x" || str(t, detail["note"]) != "plain" {
		t.Errorf("detail = %v", detail)
	}
	if str(t, got["target"]) != "backup@[REDACTED]-host" {
		t.Errorf("target = %q", got["target"])
	}

	// The hook received the free-text fields only.
	for _, s := range []string{
		"backup@s3cr3t-value-host", "denied: password=hunter2", "https://admin:secret@h.internal/x",
		"plain", "url", "note", "alice", "root",
	} {
		if !hook.contains(s) {
			t.Errorf("hook did not receive free text %q", s)
		}
	}
	for _, s := range []string{
		"policy.deny", "deny", "denied", "high", "security", "cli", "cli-1", "ap-1", "corr-1", "req-1",
		"sess-token=abc123", "task-1",
	} {
		if hook.contains(s) {
			t.Errorf("hook received code or identifier %q", s)
		}
	}
}

func TestClassesUseSeparateFilesAndChains(t *testing.T) {
	opts := newOptions(t)
	l := openLogger(t, opts)
	for i := 0; i < 2; i++ {
		logRecord(t, l, rec("task.exec"))
		r := rec("client.register")
		r.Class = audit.ClassSecurity
		r.Actor.ClientKind = "mcp"
		logRecord(t, l, r)
	}
	r := rec("policy.update")
	r.Class = audit.ClassSecurity
	logRecord(t, l, r)

	ops := classFiles(t, opts.Dir, audit.ClassOps)
	sec := classFiles(t, opts.Dir, audit.ClassSecurity)
	if len(ops) != 1 || len(sec) != 1 || ops[0] == sec[0] {
		t.Fatalf("ops files %v, security files %v", ops, sec)
	}
	for path, class := range map[string]audit.Class{ops[0]: audit.ClassOps, sec[0]: audit.ClassSecurity} {
		lines := readLines(t, path)
		first := decodeLine(t, lines[0])
		if num(t, first["seq"]) != 1 || str(t, first["prev"]) != "" || str(t, first["class"]) != string(class) {
			t.Errorf("%s: first record seq %v prev %q class %v", path, first["seq"], first["prev"], first["class"])
		}
		last, _ := verifyChain(t, path)
		n, err := l.Verify(context.Background(), class)
		if err != nil {
			t.Errorf("Verify(%s): %v", class, err)
		}
		if n != len(lines) || int64(len(lines)) != last {
			t.Errorf("%s: Verify %d, lines %d, chain %d", class, n, len(lines), last)
		}
	}
	if n, err := l.Verify(context.Background(), audit.ClassOps); err != nil || n != 2 {
		t.Errorf("Verify(ops) = %d, %v; want 2, nil", n, err)
	}
	if n, err := l.Verify(context.Background(), audit.ClassSecurity); err != nil || n != 3 {
		t.Errorf("Verify(security) = %d, %v; want 3, nil", n, err)
	}
}

func TestCloseIsIdempotentAndLogsAfterCloseFail(t *testing.T) {
	opts := newOptions(t)
	l := openLogger(t, opts)
	logRecord(t, l, rec("task.exec"))
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := l.Log(context.Background(), rec("task.exec")); !errors.Is(err, audit.ErrClosed) {
		t.Errorf("Log after Close = %v, want ErrClosed", err)
	}
	if err := l.Rotate(); !errors.Is(err, audit.ErrClosed) {
		t.Errorf("Rotate after Close = %v, want ErrClosed", err)
	}
	// Reads keep working so the store can be inspected and exported.
	if n, err := l.Verify(context.Background(), audit.ClassOps); err != nil || n != 1 {
		t.Errorf("Verify after Close = %d, %v; want 1, nil", n, err)
	}
	var buf bytes.Buffer
	if err := l.Export(context.Background(), &buf, audit.FormatJSON, audit.Filter{}); err != nil {
		t.Errorf("Export after Close: %v", err)
	}
	if n := len(bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))); n != 1 {
		t.Errorf("Export after Close wrote %d lines, want 1", n)
	}
}

func TestOpenRequiresRedactionHook(t *testing.T) {
	_, err := audit.Open(audit.Options{Dir: t.TempDir()})
	if !errors.Is(err, audit.ErrNoRedaction) {
		t.Fatalf("Open without hook = %v, want ErrNoRedaction", err)
	}
}

func TestOpenRejectsNonDirectory(t *testing.T) {
	opts := newOptions(t)
	opts.Dir = filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(opts.Dir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := audit.Open(opts)
	if err == nil || errors.Is(err, audit.ErrNoRedaction) {
		t.Fatalf("Open on a file = %v, want a non-ErrNoRedaction error", err)
	}
}

func TestOpenContinuesExistingChain(t *testing.T) {
	for _, verify := range []bool{true, false} {
		opts := newOptions(t)
		opts.VerifyOnOpen = verify
		l := openLogger(t, opts)
		for i := 0; i < 3; i++ {
			logRecord(t, l, rec("task.exec"))
		}
		if err := l.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		files := classFiles(t, opts.Dir, audit.ClassOps)
		lastSeq, lastHash := verifyChain(t, files[0])
		if lastSeq != 3 {
			t.Fatalf("VerifyOnOpen=%v: chain ends at %d, want 3", verify, lastSeq)
		}

		l2 := openLogger(t, opts)
		logRecord(t, l2, rec("task.exec"))
		files = classFiles(t, opts.Dir, audit.ClassOps)
		if len(files) != 1 {
			t.Fatalf("VerifyOnOpen=%v: got %d files, want 1", verify, len(files))
		}
		lines := readLines(t, files[0])
		if len(lines) != 4 {
			t.Fatalf("VerifyOnOpen=%v: got %d lines, want 4", verify, len(lines))
		}
		last := decodeLine(t, lines[3])
		if num(t, last["seq"]) != 4 || str(t, last["prev"]) != lastHash {
			t.Errorf("VerifyOnOpen=%v: record after reopen seq %v prev %q, want 4 %q", verify, last["seq"], last["prev"], lastHash)
		}
		verifyChain(t, files[0])
	}
}

func TestOpenTerminatesTornTailBeforeAppending(t *testing.T) {
	opts := newOptions(t)
	opts.VerifyOnOpen = false
	l := openLogger(t, opts)
	logRecord(t, l, rec("task.exec"))
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	files := classFiles(t, opts.Dir, audit.ClassOps)
	f, err := os.OpenFile(files[0], os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"seq":2,"prev":"x`); err != nil { // crash in the middle of a write
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	l2 := openLogger(t, opts)
	logRecord(t, l2, rec("task.exec"))
	lines := readLines(t, files[0])
	if len(lines) != 3 || json.Valid([]byte(lines[1])) || !json.Valid([]byte(lines[2])) {
		t.Fatalf("torn tail was not isolated: %q", lines)
	}
	if got := decodeLine(t, lines[2]); num(t, got["seq"]) != 2 {
		t.Errorf("record after torn tail has seq %v, want 2", got["seq"])
	}
	// The torn line itself is still reported as an integrity failure.
	if _, err := l2.Verify(context.Background(), audit.ClassOps); !errors.Is(err, audit.ErrTampered) {
		t.Errorf("Verify over torn tail = %v, want ErrTampered", err)
	}
}

func TestHealthReflectsWrites(t *testing.T) {
	l := openLogger(t, newOptions(t))
	if h := l.Health(); !h.Healthy || h.ConsecutiveFailures != 0 || !h.LastWriteAt.IsZero() {
		t.Errorf("initial health = %+v", h)
	}
	logRecord(t, l, rec("task.exec"))
	h := l.Health()
	if !h.Healthy || h.ConsecutiveFailures != 0 || h.LastWriteAt.IsZero() || h.FreeBytes <= 0 {
		t.Errorf("health after a write = %+v", h)
	}
}

func TestLogDegradedWhenFreeSpaceBelowMinimum(t *testing.T) {
	opts := newOptions(t)
	opts.MinFreeBytes = 1 << 62
	l := openLogger(t, opts)
	for i := 1; i <= 2; i++ {
		err := l.Log(context.Background(), rec("task.exec"))
		if !errors.Is(err, audit.ErrDegraded) {
			t.Fatalf("Log %d = %v, want ErrDegraded", i, err)
		}
		h := l.Health()
		if h.Healthy || h.ConsecutiveFailures != i || h.DegradedSince.IsZero() || h.FreeBytes < 0 || h.FreeBytes >= opts.MinFreeBytes {
			t.Errorf("health after failure %d = %+v", i, h)
		}
	}
	// Open created the active files, but no record may have reached them.
	for _, class := range []audit.Class{audit.ClassOps, audit.ClassSecurity} {
		for _, path := range classFiles(t, opts.Dir, class) {
			if lines := readLines(t, path); len(lines) != 0 {
				t.Errorf("%s holds %d records written while degraded", path, len(lines))
			}
		}
	}
	if n, err := l.Verify(context.Background(), audit.ClassOps); err != nil || n != 0 {
		t.Errorf("Verify = %d, %v; want 0, nil", n, err)
	}
}

func TestLogRejectsInvalidRecords(t *testing.T) {
	l := openLogger(t, newOptions(t))
	for name, r := range map[string]audit.Record{
		"no action":    {Target: "host"},
		"blank class":  {Class: " ", Action: "task.exec"},
		"other class":  {Class: "debug", Action: "task.exec"},
		"lowercase ok": {Class: "ops", Action: "task.exec"},
	} {
		err := l.Log(context.Background(), r)
		if name == "lowercase ok" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if !errors.Is(err, audit.ErrInvalidRecord) {
			t.Errorf("%s: Log = %v, want ErrInvalidRecord", name, err)
		}
	}
	if n, err := l.Verify(context.Background(), audit.ClassOps); err != nil || n != 1 {
		t.Errorf("Verify = %d, %v; want exactly the valid record", n, err)
	}
}
