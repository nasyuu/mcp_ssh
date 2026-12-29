package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/wire"
)

type fileCoverageBackend struct {
	wire.Backend
	err error

	listReq    *wire.FileListRequest
	statReq    *wire.FileStatRequest
	readReq    *wire.FilePreviewRequest
	searchReq  *wire.FileSearchRequest
	editReq    *wire.FileEditRequest
	seditReq   *wire.FileStructuredEditRequest
	delReq     *wire.FileDeleteRequest
	mkdirReq   *wire.FileMkdirRequest
	moveReq    *wire.FileMoveRequest
	historyReq *wire.FileHistoryRequest
	restoreReq *wire.FileRestoreRequest

	contents  map[string]string
	truncated bool
}

func (b *fileCoverageBackend) FileList(_ context.Context, req wire.FileListRequest) (*files.ListResult, error) {
	b.listReq = &req
	if b.err != nil {
		return nil, b.err
	}
	return &files.ListResult{Path: req.Target.Path, Total: 1, Entries: []files.Entry{{
		Name: "a.txt", Path: "/tmp/a.txt", Kind: "file", Size: 3, Mode: "0644",
		ModTime: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}}}, nil
}

func (b *fileCoverageBackend) FileStat(_ context.Context, req wire.FileStatRequest) (*files.Entry, error) {
	b.statReq = &req
	if b.err != nil {
		return nil, b.err
	}
	return &files.Entry{Name: "a.txt", Path: req.Target.Path, Kind: "file", Size: 3, Mode: "0644"}, nil
}

func (b *fileCoverageBackend) FileRead(_ context.Context, req wire.FilePreviewRequest) (*files.Preview, error) {
	b.readReq = &req
	if b.err != nil {
		return nil, b.err
	}
	content, ok := b.contents[req.Target.Path]
	if !ok {
		content = "hello"
	}
	return &files.Preview{
		Path: req.Target.Path, Content: content, Encoding: "utf-8", TotalLines: 1,
		TotalBytes: int64(len(content)), Truncated: b.truncated, SHA256: "abc",
	}, nil
}

func (b *fileCoverageBackend) FileSearch(_ context.Context, req wire.FileSearchRequest) (*files.SearchResult, error) {
	b.searchReq = &req
	if b.err != nil {
		return nil, b.err
	}
	return &files.SearchResult{Matches: []files.SearchMatch{{Path: "/tmp/a.txt", Line: 2, Column: 3, Text: "hit"}}}, nil
}

func (b *fileCoverageBackend) FileEdit(_ context.Context, req wire.FileEditRequest) (*files.EditResult, error) {
	b.editReq = &req
	if b.err != nil {
		return nil, b.err
	}
	return &files.EditResult{Path: req.Target.Path, Bytes: 3, BackupID: "v1", BeforeSHA256: "a", AfterSHA256: "b", Diff: "-old\n+new\n"}, nil
}

func (b *fileCoverageBackend) FileStructuredEdit(_ context.Context, req wire.FileStructuredEditRequest) (*files.EditResult, error) {
	b.seditReq = &req
	if b.err != nil {
		return nil, b.err
	}
	return &files.EditResult{Path: req.Target.Path, Bytes: 3, BackupID: "v2", Diff: "-1\n+2\n", Format: "json"}, nil
}

func (b *fileCoverageBackend) FileDelete(_ context.Context, req wire.FileDeleteRequest) error {
	b.delReq = &req
	return b.err
}

func (b *fileCoverageBackend) FileMkdir(_ context.Context, req wire.FileMkdirRequest) error {
	b.mkdirReq = &req
	return b.err
}

func (b *fileCoverageBackend) FileMove(_ context.Context, req wire.FileMoveRequest) error {
	b.moveReq = &req
	return b.err
}

func (b *fileCoverageBackend) FileHistory(_ context.Context, req wire.FileHistoryRequest) ([]files.HistoryVersion, error) {
	b.historyReq = &req
	if b.err != nil {
		return nil, b.err
	}
	return []files.HistoryVersion{{
		ID: "v1", Path: "/tmp/a.txt", Size: 3, Mode: "0644",
		SavedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Label: "manual", SHA256: "abc",
	}}, nil
}

func (b *fileCoverageBackend) FileRestore(_ context.Context, req wire.FileRestoreRequest) (*files.EditResult, error) {
	b.restoreReq = &req
	if b.err != nil {
		return nil, b.err
	}
	return &files.EditResult{Path: req.Target.Path, Bytes: 3, BackupID: "v3", Diff: "-x\n+y\n"}, nil
}

func TestCoverageCLIFileListStatRead(t *testing.T) {
	be := &fileCoverageBackend{truncated: true}
	out, errOut, err := runCLICommandWith(t, "text", be, func(e *env) *cobra.Command { return e.newFileCmd() },
		"list", "node:/tmp", "--recursive", "--hidden", "--max-depth", "2", "--limit", "5", "--offset", "1",
		"--user", "u", "--port", "2222", "--pod", "p", "--namespace", "ns", "--context", "ctx", "--kubeconfig", "kc", "--container", "c", "--runtime", "docker")
	if err != nil {
		t.Fatalf("file list text: %v", err)
	}
	if !strings.Contains(out, "file\t3\t0644\t/tmp/a.txt") {
		t.Fatalf("list text = %q", out)
	}
	req := be.listReq
	if req == nil || req.Target.Host != "node" || req.Target.User != "u" || req.Target.Port != 2222 ||
		req.Target.Pod != "p" || req.Target.Namespace != "ns" || req.Target.Context != "ctx" || req.Target.Kubeconfig != "kc" ||
		req.Target.Container != "c" || req.Target.Runtime != "docker" || !req.Recursive || !req.IncludeHidden ||
		req.MaxDepth != 2 || req.Limit != 5 || req.Offset != 1 {
		t.Fatalf("list request = %+v", req)
	}

	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "quiet", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "list", "/tmp")
	if err != nil || out != "/tmp/a.txt\n" {
		t.Fatalf("list quiet out=%q err=%v", out, err)
	}
	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "list", "/tmp")
	if err != nil || !strings.Contains(out, `"name": "a.txt"`) {
		t.Fatalf("list json out=%q err=%v", out, err)
	}

	// stat.
	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "table", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "stat", "node:/tmp/a.txt")
	if err != nil || !strings.Contains(out, "/tmp/a.txt") || be.statReq.Target.Host != "node" {
		t.Fatalf("stat out=%q err=%v req=%+v", out, err, be.statReq)
	}

	// read text: truncated content gets a newline and a truncation notice.
	be = &fileCoverageBackend{truncated: true, contents: map[string]string{"/tmp/a.txt": "partial"}}
	out, errOut, err = runCLICommandWith(t, "text", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "read", "/tmp/a.txt", "--approval", "ap1", "--mode", "bytes", "--offset", "1", "--length", "7", "--max-bytes", "9")
	if err != nil {
		t.Fatalf("read text: %v", err)
	}
	if out != "partial\n" || !strings.Contains(errOut, "output truncated") {
		t.Fatalf("read text out=%q errOut=%q", out, errOut)
	}
	reqp := be.readReq
	if reqp.ApprovalID != "ap1" || reqp.Mode != "bytes" || reqp.Offset != 1 || reqp.Length != 7 || reqp.MaxBytes != 9 {
		t.Fatalf("read request = %+v", reqp)
	}
	// Content already ending with a newline is not doubled in quiet mode.
	be = &fileCoverageBackend{truncated: true, contents: map[string]string{"/tmp/a.txt": "line\n"}}
	out, errOut, err = runCLICommandWith(t, "quiet", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "read", "/tmp/a.txt")
	if err != nil || out != "line\n" || errOut != "" {
		t.Fatalf("read quiet out=%q errOut=%q err=%v", out, errOut, err)
	}
	// JSON output renders metadata.
	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "read", "/tmp/a.txt")
	if err != nil || !strings.Contains(out, `"sha256": "abc"`) {
		t.Fatalf("read json out=%q err=%v", out, err)
	}
}

func TestCoverageCLIFileSearchAndEdit(t *testing.T) {
	be := &fileCoverageBackend{}
	out, _, err := runCLICommandWith(t, "text", be, func(e *env) *cobra.Command { return e.newFileCmd() },
		"search", "/tmp", "hit", "--regex", "--ignore-case", "--max-depth", "2", "--max-results", "4",
		"--include", "*.go", "--exclude", "vendor", "--hidden")
	if err != nil {
		t.Fatalf("search text: %v", err)
	}
	if out != "/tmp/a.txt:2:hit\n" {
		t.Fatalf("search text = %q", out)
	}
	req := be.searchReq
	if req.Pattern != "hit" || !req.Regex || !req.IgnoreCase || req.MaxDepth != 2 || req.MaxResults != 4 ||
		len(req.Include) != 1 || len(req.Exclude) != 1 || !req.IncludeHidden {
		t.Fatalf("search request = %+v", req)
	}
	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "table", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "search", "/tmp", "hit")
	if err != nil || out != "/tmp/a.txt\t2\thit\n" {
		t.Fatalf("search table out=%q err=%v", out, err)
	}
	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "quiet", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "search", "/tmp", "hit")
	if err != nil || out != "/tmp/a.txt\n" {
		t.Fatalf("search quiet out=%q err=%v", out, err)
	}
	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "search", "/tmp", "hit")
	if err != nil || !strings.Contains(out, `"line": 2`) {
		t.Fatalf("search json out=%q err=%v", out, err)
	}

	// edit with inline operations, inline content and guard flags.
	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() },
		"edit", "/tmp/a.txt", "--operations", `[{"type":"replace","find":"a","replace":"b"}]`,
		"--content", "fresh", "--expected-sha256", "abc", "--overwrite", "--backup", "--include-changes", "--approval", "ap")
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if !strings.Contains(out, `"backup_id": "v1"`) {
		t.Fatalf("edit output = %q", out)
	}
	er := be.editReq
	if len(er.Operations) != 1 || er.Operations[0].Type != "replace" || string(er.Content) != "fresh" ||
		er.ExpectedSHA256 != "abc" || !er.Overwrite || !er.Backup || !er.IncludeChanges || er.ApprovalID != "ap" {
		t.Fatalf("edit request = %+v", er)
	}

	// edit with --content @file reads the file from disk.
	tmp := filepath.Join(t.TempDir(), "payload.txt")
	if err := os.WriteFile(tmp, []byte("from-file"), 0o600); err != nil {
		t.Fatal(err)
	}
	be = &fileCoverageBackend{}
	if _, _, err := runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "edit", "/tmp/a.txt", "--content", "@"+tmp); err != nil {
		t.Fatalf("edit @file: %v", err)
	}
	if string(be.editReq.Content) != "from-file" {
		t.Fatalf("edit @file content = %q", be.editReq.Content)
	}
	be = &fileCoverageBackend{}
	if _, _, err := runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "edit", "/tmp/a.txt", "--content", "@"+filepath.Join(t.TempDir(), "missing")); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("edit missing @file error = %v", err)
	}
	be = &fileCoverageBackend{}
	if _, _, err := runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "edit", "/tmp/a.txt", "--operations", "not-json"); err == nil {
		t.Fatal("edit invalid operations should fail")
	}

	// structured-edit with a JSON value.
	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() },
		"structured-edit", "/tmp/doc.json", "key", "--value", `{"k":"v"}`, "--format", "json",
		"--expected-sha256", "abc", "--backup", "--include-changes", "--approval", "ap2")
	if err != nil {
		t.Fatalf("structured-edit: %v", err)
	}
	if !strings.Contains(out, `"format": "json"`) {
		t.Fatalf("structured-edit output = %q", out)
	}
	sr := be.seditReq
	if sr.Path != "key" || sr.Format != "json" || sr.ExpectedSHA256 != "abc" || !sr.Backup || !sr.IncludeChanges || sr.ApprovalID != "ap2" {
		t.Fatalf("structured-edit request = %+v", sr)
	}
	be = &fileCoverageBackend{}
	if _, _, err := runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "structured-edit", "/tmp/doc.json", "key", "--delete"); err != nil {
		t.Fatalf("structured-edit delete: %v", err)
	}
	if be.seditReq == nil || !be.seditReq.Delete {
		t.Fatalf("structured-edit delete request = %+v", be.seditReq)
	}
	be = &fileCoverageBackend{}
	if _, _, err := runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "structured-edit", "/tmp/doc.json", "key", "--value", "not-json"); err == nil {
		t.Fatal("structured-edit invalid value should fail")
	}
}

func TestCoverageCLIFileMutationsAndDiff(t *testing.T) {
	be := &fileCoverageBackend{}
	out, _, err := runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "delete", "/tmp/a.txt", "--recursive")
	if err != nil || !strings.Contains(out, `"deleted": "/tmp/a.txt"`) || be.delReq == nil || !be.delReq.Recursive {
		t.Fatalf("delete out=%q err=%v req=%+v", out, err, be.delReq)
	}
	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "mkdir", "/tmp/dir", "--parents", "--mode", "0755")
	if err != nil || !strings.Contains(out, `"created": "/tmp/dir"`) || be.mkdirReq == nil || !be.mkdirReq.All || be.mkdirReq.Mode != "0755" {
		t.Fatalf("mkdir out=%q err=%v req=%+v", out, err, be.mkdirReq)
	}
	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "move", "/tmp/a", "/tmp/b", "--overwrite")
	if err != nil || !strings.Contains(out, `"moved": "/tmp/b"`) || be.moveReq == nil || !be.moveReq.Overwrite || be.moveReq.To.Path != "/tmp/b" {
		t.Fatalf("move out=%q err=%v req=%+v", out, err, be.moveReq)
	}
	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "history", "/tmp/a.txt", "--version", "v9")
	if err != nil || !strings.Contains(out, `"id": "v1"`) || be.historyReq == nil || be.historyReq.Version != "v9" {
		t.Fatalf("history out=%q err=%v req=%+v", out, err, be.historyReq)
	}
	be = &fileCoverageBackend{}
	out, _, err = runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "restore", "/tmp/a.txt", "v1")
	if err != nil || !strings.Contains(out, `"backup_id": "v3"`) || be.restoreReq == nil || be.restoreReq.Version != "v1" {
		t.Fatalf("restore out=%q err=%v req=%+v", out, err, be.restoreReq)
	}

	// diff reads both sides through FileRead and renders a unified diff.
	be = &fileCoverageBackend{contents: map[string]string{"/tmp/a": "one\ntwo\n", "/tmp/b": "one\nthree\n"}}
	out, _, err = runCLICommandWith(t, "text", be, func(e *env) *cobra.Command { return e.newFileCmd() }, "diff", "/tmp/a", "/tmp/b", "--context", "1")
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if !strings.Contains(out, "-two") || !strings.Contains(out, "+three") {
		t.Fatalf("diff output = %q", out)
	}
	if be.readReq.Mode != "bytes" || be.readReq.Target.Path != "/tmp/b" {
		t.Fatalf("diff read request = %+v", be.readReq)
	}

	// Backend errors are surfaced by every file command.
	be = &fileCoverageBackend{err: errors.New("file failed")}
	commands := [][]string{
		{"list", "/tmp"}, {"stat", "/tmp/a"}, {"read", "/tmp/a"}, {"search", "/tmp", "x"},
		{"edit", "/tmp/a", "--content", "x"}, {"structured-edit", "/tmp/a", "k", "--value", "1"},
		{"delete", "/tmp/a"}, {"mkdir", "/tmp/d"}, {"move", "/tmp/a", "/tmp/b"},
		{"history", "/tmp/a"}, {"restore", "/tmp/a", "v1"}, {"diff", "/tmp/a", "/tmp/b"},
	}
	for _, args := range commands {
		if _, _, err := runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() }, args...); err == nil {
			t.Fatalf("file command %v error not returned", args)
		}
	}
}

func TestCoverageCLIFileSessionValidation(t *testing.T) {
	valid := wire.FileTarget{Host: "node", Path: "/tmp", Session: "s1"}
	if err := validateFileSession(valid, false); err != nil {
		t.Fatalf("valid session rejected: %v", err)
	}
	if err := validateFileSession(valid, true); err != nil {
		t.Fatalf("valid session with user rejected: %v", err)
	}
	if err := validateFileSession(wire.FileTarget{Host: "local", Path: "/tmp"}, false); err == nil {
		t.Fatal("empty session should be rejected")
	}
	invalid := []wire.FileTarget{
		{Host: "node", Session: " bad"},
		{Host: "", Session: "s1"},
		{Host: "local", Session: "s1"},
		{Host: "localhost", Session: "s1"},
		{Host: "node", Port: 22, Session: "s1"},
		{Host: "node", User: "u", Session: "s1"},
		{Host: "node", Pod: "p", Session: "s1"},
		{Host: "node", Container: "c", Session: "s1"},
	}
	for _, target := range invalid {
		if err := validateFileSession(target, false); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("invalid session target %+v accepted: %v", target, err)
		}
	}
	// read/edit accept a named switched-layer user, while list rejects it.
	be := &fileCoverageBackend{}
	if _, _, err := runCLICommandWith(t, "json", be, func(e *env) *cobra.Command { return e.newFileCmd() },
		"read", "node:/tmp/a", "--session", "s1", "--user", "u"); err != nil {
		t.Fatalf("read with session user: %v", err)
	}
	if be.readReq == nil || be.readReq.Target.Session != "s1" || be.readReq.Target.User != "u" {
		t.Fatalf("session read request = %+v", be.readReq)
	}
	if _, _, err := runCLICommandWith(t, "json", &fileCoverageBackend{}, func(e *env) *cobra.Command { return e.newFileCmd() },
		"list", "node:/tmp", "--session", "s1", "--user", "u"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("list with session user error = %v", err)
	}
	// Unknown-host session targets are rejected by the pre-run check.
	if _, _, err := runCLICommandWith(t, "json", &fileCoverageBackend{}, func(e *env) *cobra.Command { return e.newFileCmd() },
		"stat", "local:/tmp", "--session", "s1"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("local session error = %v", err)
	}
	// Passing a session flag without an argument surfaces the arg error.
	if _, _, err := runCLICommandWith(t, "json", &fileCoverageBackend{}, func(e *env) *cobra.Command { return e.newFileCmd() }, "list", "--session", "s1"); err == nil {
		t.Fatal("list without target should fail")
	}
}
