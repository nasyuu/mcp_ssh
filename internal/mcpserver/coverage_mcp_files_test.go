package mcpserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"mssh/internal/files"
	"mssh/internal/mcpserver"
	"mssh/internal/transfer"
	"mssh/internal/wire"
)

// covFileBackend wraps fakeBackend with the file and transfer backend methods
// fakeBackend leaves unimplemented, recording each request for assertions.
type covFileBackend struct {
	*fakeBackend

	fileListReq    wire.FileListRequest
	fileStatReq    wire.FileStatRequest
	fileSearchReq  wire.FileSearchRequest
	fileDeleteReq  wire.FileDeleteRequest
	fileMkdirReq   wire.FileMkdirRequest
	fileMoveReq    wire.FileMoveRequest
	fileHistoryReq wire.FileHistoryRequest
	fileRestoreReq wire.FileRestoreRequest
	fileErr        error

	transferPackReq    wire.TransferPackRequest
	transferExtractReq wire.TransferExtractRequest
	jobsStatus         string
	jobID              string
	jobAction          string
	jobErr             error
}

func (b *covFileBackend) FileList(_ context.Context, req wire.FileListRequest) (*files.ListResult, error) {
	b.fileListReq = req
	if b.fileErr != nil {
		return nil, b.fileErr
	}
	return &files.ListResult{Path: req.Target.Path, Total: 1, Entries: []files.Entry{{Name: "a.txt", Path: req.Target.Path + "/a.txt"}}}, nil
}

func (b *covFileBackend) FileStat(_ context.Context, req wire.FileStatRequest) (*files.Entry, error) {
	b.fileStatReq = req
	if b.fileErr != nil {
		return nil, b.fileErr
	}
	return &files.Entry{Name: "a.txt", Path: req.Target.Path, Size: 3}, nil
}

func (b *covFileBackend) FileSearch(_ context.Context, req wire.FileSearchRequest) (*files.SearchResult, error) {
	b.fileSearchReq = req
	if b.fileErr != nil {
		return nil, b.fileErr
	}
	return &files.SearchResult{Total: 1, Matches: []files.SearchMatch{{Path: "a.txt", Line: 1, Text: "needle"}}}, nil
}

func (b *covFileBackend) FileDelete(_ context.Context, req wire.FileDeleteRequest) error {
	b.fileDeleteReq = req
	return b.fileErr
}

func (b *covFileBackend) FileMkdir(_ context.Context, req wire.FileMkdirRequest) error {
	b.fileMkdirReq = req
	return b.fileErr
}

func (b *covFileBackend) FileMove(_ context.Context, req wire.FileMoveRequest) error {
	b.fileMoveReq = req
	return b.fileErr
}

func (b *covFileBackend) FileHistory(_ context.Context, req wire.FileHistoryRequest) ([]files.HistoryVersion, error) {
	b.fileHistoryReq = req
	if b.fileErr != nil {
		return nil, b.fileErr
	}
	return []files.HistoryVersion{{ID: "v1", Path: req.Target.Path}}, nil
}

func (b *covFileBackend) FileRestore(_ context.Context, req wire.FileRestoreRequest) (*files.EditResult, error) {
	b.fileRestoreReq = req
	if b.fileErr != nil {
		return nil, b.fileErr
	}
	return &files.EditResult{Path: req.Target.Path, BackupID: req.Version}, nil
}

func (b *covFileBackend) TransferPack(_ context.Context, req wire.TransferPackRequest) (*wire.TransferResult, error) {
	b.transferPackReq = req
	if b.jobErr != nil {
		return nil, b.jobErr
	}
	return &wire.TransferResult{}, nil
}

func (b *covFileBackend) TransferExtract(_ context.Context, req wire.TransferExtractRequest) (*wire.TransferResult, error) {
	b.transferExtractReq = req
	if b.jobErr != nil {
		return nil, b.jobErr
	}
	return &wire.TransferResult{}, nil
}

func (b *covFileBackend) TransferJobs(_ context.Context, status string) ([]transfer.Job, error) {
	b.jobsStatus = status
	if b.jobErr != nil {
		return nil, b.jobErr
	}
	return []transfer.Job{{ID: "j-1", Status: transfer.StatusRunning}}, nil
}

func (b *covFileBackend) TransferJob(_ context.Context, id string) (*transfer.Job, error) {
	b.jobID = id
	b.jobAction = "get"
	if b.jobErr != nil {
		return nil, b.jobErr
	}
	return &transfer.Job{ID: id}, nil
}

func (b *covFileBackend) TransferJobPause(_ context.Context, id string) (*transfer.Job, error) {
	b.jobID = id
	b.jobAction = "pause"
	if b.jobErr != nil {
		return nil, b.jobErr
	}
	return &transfer.Job{ID: id}, nil
}

func (b *covFileBackend) TransferJobResume(_ context.Context, id string) (*transfer.Job, error) {
	b.jobID = id
	b.jobAction = "resume"
	if b.jobErr != nil {
		return nil, b.jobErr
	}
	return &transfer.Job{ID: id}, nil
}

func (b *covFileBackend) TransferJobCancel(_ context.Context, id string) (*transfer.Job, error) {
	b.jobID = id
	b.jobAction = "cancel"
	if b.jobErr != nil {
		return nil, b.jobErr
	}
	return &transfer.Job{ID: id}, nil
}

func TestCoverageFileToolActions(t *testing.T) {
	b := &covFileBackend{fakeBackend: &fakeBackend{status: wire.DaemonStatus{Version: "1.0.0", Mode: "operations"}}}
	_, cs := startCovServer(t, "debug", b)
	call := func(args map[string]any) mcpserver.Result {
		t.Helper()
		return callCovTool(t, cs, mcpserver.ToolFile, args)
	}

	// list
	r := call(map[string]any{
		"action": "list", "host": "node", "path": "/srv", "recursive": true, "max_depth": 2,
		"limit": 10, "offset": 3, "include_hidden": true, "approval_id": "ap-1",
	})
	if !r.OK {
		t.Fatalf("list failed: %+v", r)
	}
	req := b.fileListReq
	if req.Target.Host != "node" || req.Target.Path != "/srv" || !req.Recursive || req.MaxDepth != 2 ||
		req.Limit != 10 || req.Offset != 3 || !req.IncludeHidden || req.ApprovalID != "ap-1" {
		t.Fatalf("list request = %+v", req)
	}

	// stat
	r = call(map[string]any{"action": "stat", "host": "node", "path": "/srv/a.txt"})
	if !r.OK || b.fileStatReq.Target.Path != "/srv/a.txt" || b.fileStatReq.Target.Host != "node" {
		t.Fatalf("stat = %+v, %+v", r, b.fileStatReq)
	}

	// read: byte offset is decoded as int64, other read options pass through.
	b.fileErr = nil
	r = call(map[string]any{
		"action": "read", "host": "node", "path": "/srv/a.txt", "mode": "bytes", "offset": 4,
		"length": 10, "max_bytes": 20, "lines": 3, "from_line": 2, "to_line": 5, "approval_id": "ap-2",
	})
	if !r.OK {
		t.Fatalf("read failed: %+v", r)
	}
	rr := b.sessionRead
	if rr.Target.Path != "/srv/a.txt" || rr.Mode != "bytes" || rr.Offset != 4 || rr.Length != 10 ||
		rr.MaxBytes != 20 || rr.Lines != 3 || rr.FromLine != 2 || rr.ToLine != 5 || rr.ApprovalID != "ap-2" {
		t.Fatalf("read request = %+v", rr)
	}
	r = call(map[string]any{"action": "read", "path": "/a", "offset": "not-a-number"})
	if r.OK || r.Error == nil {
		t.Fatalf("read with bad offset accepted: %+v", r)
	}

	// search
	r = call(map[string]any{"action": "search", "path": "/srv"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "pattern is required") {
		t.Fatalf("search without pattern = %+v", r)
	}
	r = call(map[string]any{
		"action": "search", "host": "node", "path": "/srv", "pattern": "needle", "regex": true,
		"ignore_case": true, "max_depth": 3, "max_results": 5, "include": []string{"*.go"},
		"exclude": []string{"vendor"}, "include_hidden": true, "approval_id": "ap-3",
	})
	if !r.OK {
		t.Fatalf("search failed: %+v", r)
	}
	sq := b.fileSearchReq
	if sq.Pattern != "needle" || !sq.Regex || !sq.IgnoreCase || sq.MaxDepth != 3 || sq.MaxResults != 5 ||
		len(sq.Include) != 1 || len(sq.Exclude) != 1 || !sq.IncludeHidden || sq.ApprovalID != "ap-3" {
		t.Fatalf("search request = %+v", sq)
	}

	// edit: rejected without operations or overwrite.
	r = call(map[string]any{"action": "edit", "path": "/srv/a.txt"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "edit requires operations or overwrite") {
		t.Fatalf("edit without operations = %+v", r)
	}
	r = call(map[string]any{
		"action": "edit", "host": "node", "path": "/srv/a.txt", "overwrite": true, "content": "new\n",
		"backup": false, "include_changes": true, "expected_sha256": "abc", "approval_id": "ap-4",
	})
	if !r.OK {
		t.Fatalf("edit overwrite failed: %+v", r)
	}
	er := b.sessionEdit
	if !er.Overwrite || string(er.Content) != "new\n" || er.Backup || !er.IncludeChanges ||
		er.ExpectedSHA256 != "abc" || er.ApprovalID != "ap-4" || er.Target.Path != "/srv/a.txt" {
		t.Fatalf("edit request = %+v", er)
	}

	// structured_edit: rejected without value or delete.
	r = call(map[string]any{"action": "structured_edit", "path": "/srv/cfg.json"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "structured_edit requires value or delete") {
		t.Fatalf("structured_edit without value = %+v", r)
	}
	r = call(map[string]any{
		"action": "structured_edit", "host": "node", "path": "/srv/cfg.json", "key_path": "server.port",
		"value": 8080, "format": "json", "backup": true, "include_changes": true,
	})
	if !r.OK {
		t.Fatalf("structured_edit failed: %+v", r)
	}
	sr := b.sessionStructured
	if sr.Path != "server.port" || sr.Format != "json" || !sr.Backup || !sr.IncludeChanges || sr.Value != float64(8080) {
		t.Fatalf("structured_edit request = %+v", sr)
	}
	// Deleting without a value and defaulting key_path to path.
	r = call(map[string]any{"action": "structured_edit", "path": "/srv/cfg.json", "delete": true})
	if !r.OK || b.sessionStructured.Path != "/srv/cfg.json" || !b.sessionStructured.Delete || b.sessionStructured.Value != nil {
		t.Fatalf("structured_edit delete = %+v, %+v", r, b.sessionStructured)
	}

	// delete
	r = call(map[string]any{"action": "delete", "host": "node", "path": "/srv/a.txt", "recursive": true, "approval_id": "ap-5"})
	if !r.OK {
		t.Fatalf("delete failed: %+v", r)
	}
	if d := b.fileDeleteReq; d.Target.Path != "/srv/a.txt" || !d.Recursive || d.ApprovalID != "ap-5" {
		t.Fatalf("delete request = %+v", d)
	}
	var deleted map[string]any
	if err := json.Unmarshal(r.Data, &deleted); err != nil || deleted["deleted"] != "/srv/a.txt" {
		t.Fatalf("delete data = %s, %v", r.Data, err)
	}

	// mkdir
	r = call(map[string]any{"action": "mkdir", "host": "node", "path": "/srv/new", "all": true, "file_mode": "0755"})
	if !r.OK {
		t.Fatalf("mkdir failed: %+v", r)
	}
	if m := b.fileMkdirReq; m.Target.Path != "/srv/new" || !m.All || m.Mode != "0755" {
		t.Fatalf("mkdir request = %+v", m)
	}
	var created map[string]any
	if err := json.Unmarshal(r.Data, &created); err != nil || created["created"] != "/srv/new" {
		t.Fatalf("mkdir data = %s, %v", r.Data, err)
	}

	// move
	r = call(map[string]any{"action": "move", "host": "node", "path": "/srv/a.txt"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "to_path is required") {
		t.Fatalf("move without to_path = %+v", r)
	}
	r = call(map[string]any{"action": "move", "host": "node", "path": "/srv/a.txt", "to_path": "/srv/b.txt", "overwrite": true, "approval_id": "ap-6"})
	if !r.OK {
		t.Fatalf("move failed: %+v", r)
	}
	mv := b.fileMoveReq
	if mv.From.Path != "/srv/a.txt" || mv.From.Host != "node" || mv.To.Path != "/srv/b.txt" || mv.To.Host != "node" ||
		!mv.Overwrite || mv.ApprovalID != "ap-6" {
		t.Fatalf("move request = %+v", mv)
	}

	// history
	r = call(map[string]any{"action": "history", "host": "node", "path": "/srv/a.txt", "version": "v1"})
	if !r.OK || b.fileHistoryReq.Version != "v1" || b.fileHistoryReq.Target.Path != "/srv/a.txt" {
		t.Fatalf("history = %+v, %+v", r, b.fileHistoryReq)
	}

	// restore
	r = call(map[string]any{"action": "restore", "host": "node", "path": "/srv/a.txt"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "version is required") {
		t.Fatalf("restore without version = %+v", r)
	}
	r = call(map[string]any{"action": "restore", "host": "node", "path": "/srv/a.txt", "version": "v1", "approval_id": "ap-7"})
	if !r.OK || b.fileRestoreReq.Version != "v1" || b.fileRestoreReq.ApprovalID != "ap-7" {
		t.Fatalf("restore = %+v, %+v", r, b.fileRestoreReq)
	}

	// backend errors are surfaced for action and mutation paths
	b.fileErr = errors.New("backend failed")
	for _, act := range []map[string]any{
		{"action": "list", "path": "/srv"},
		{"action": "stat", "path": "/srv"},
		{"action": "search", "path": "/srv", "pattern": "x"},
		{"action": "delete", "path": "/srv"},
		{"action": "mkdir", "path": "/srv"},
		{"action": "move", "path": "/srv", "to_path": "/srv2"},
		{"action": "history", "path": "/srv"},
		{"action": "restore", "path": "/srv", "version": "v1"},
	} {
		r = call(act)
		if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "backend failed") {
			t.Fatalf("%v: expected backend error, got %+v", act, r)
		}
	}
	b.fileErr = nil

	// argument validation
	if r = call(map[string]any{"action": "list"}); r.OK {
		t.Fatal("list without path accepted")
	}
	if r = call(map[string]any{"action": "list", "path": "/srv", "bogus": true}); r.OK || r.Error == nil || !strings.Contains(r.Error.Message, mcpserver.ToolFile) {
		t.Fatalf("unknown argument = %+v", r)
	}
	if r = call(map[string]any{"action": "bogus", "path": "/srv"}); r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "action must be list") {
		t.Fatalf("unknown action = %+v", r)
	}
	if r = call(map[string]any{"action": "list", "host": "localhost", "path": "/srv", "session": "s"}); r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "invalid session file target") {
		t.Fatalf("invalid session target = %+v", r)
	}
}

func TestCoverageTransferToolActions(t *testing.T) {
	b := &covFileBackend{fakeBackend: &fakeBackend{status: wire.DaemonStatus{Version: "1.0.0", Mode: "operations"}}}
	_, cs := startCovServer(t, "debug", b)
	call := func(args map[string]any) mcpserver.Result {
		t.Helper()
		return callCovTool(t, cs, mcpserver.ToolTransfer, args)
	}

	// copy validation and happy path (fakeBackend records TransferCopy).
	r := call(map[string]any{"action": "copy", "path": "/a"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "copy requires path and to_path") {
		t.Fatalf("copy without to_path = %+v", r)
	}
	r = call(map[string]any{
		"action": "copy", "host": "lab", "path": "/a", "to_host": "sink", "to_path": "/b",
		"overwrite": true, "preserve_mode": true, "preserve_time": true, "protocol": "scp",
		"max_bytes": 10, "rate_limit": 20, "resume": true, "retry": 2, "async": true,
		"label": "job", "approval_id": "ap",
	})
	if !r.OK {
		t.Fatalf("copy failed: %+v", r)
	}
	cq := b.sessionCopy
	if cq.Source.Host != "lab" || cq.Destination.Host != "sink" || !cq.Overwrite || !cq.PreserveMode ||
		!cq.PreserveTime || cq.Protocol != "scp" || cq.MaxBytes != 10 || cq.RateLimit != 20 ||
		!cq.Resume || cq.Retry != 2 || !cq.Async || cq.Label != "job" || cq.ApprovalID != "ap" {
		t.Fatalf("copy request = %+v", cq)
	}

	// copy_batch with explicit targets.
	r = call(map[string]any{
		"action": "copy_batch", "overwrite": true, "async": true,
		"source_targets": []map[string]any{{"host": "a", "path": "/1", "session": "s1"}},
		"destinations":   []map[string]any{{"host": "b", "path": "/2", "session": "s2"}},
	})
	if !r.OK {
		t.Fatalf("copy_batch failed: %+v", r)
	}
	bb := b.transferBatchReq
	if len(bb.Sources) != 1 || bb.Sources[0].Host != "a" || bb.Sources[0].Path != "/1" || bb.Sources[0].Session != "s1" ||
		len(bb.Destinations) != 1 || bb.Destinations[0].Host != "b" || bb.Destinations[0].Path != "/2" || !bb.Overwrite || !bb.Async {
		t.Fatalf("copy_batch request = %+v", bb)
	}

	// pack
	r = call(map[string]any{"action": "pack"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "pack requires path") {
		t.Fatalf("pack without path = %+v", r)
	}
	r = call(map[string]any{"action": "pack", "path": "/a.tar"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "pack requires at least one source path") {
		t.Fatalf("pack without sources = %+v", r)
	}
	r = call(map[string]any{
		"action": "pack", "host": "node", "path": "/out/a.tar.gz", "sources": []string{"/a", "/b"},
		"format": "tar.gz", "overwrite": true, "async": true, "label": "pack-job", "approval_id": "ap",
	})
	if !r.OK {
		t.Fatalf("pack failed: %+v", r)
	}
	pq := b.transferPackReq
	if len(pq.Sources) != 2 || pq.Sources[0].Path != "/a" || pq.Sources[1].Path != "/b" || pq.Sources[0].Host != "node" ||
		pq.Archive.Path != "/out/a.tar.gz" || pq.Format != "tar.gz" || !pq.Overwrite || !pq.Async || pq.Label != "pack-job" {
		t.Fatalf("pack request = %+v", pq)
	}

	// extract
	r = call(map[string]any{"action": "extract", "path": "/a.tar"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "extract requires path") {
		t.Fatalf("extract without to_path = %+v", r)
	}
	r = call(map[string]any{
		"action": "extract", "host": "node", "path": "/a.tar", "to_host": "sink", "to_path": "/dst",
		"overwrite": true, "strip_components": 2, "max_bytes": 100, "async": true, "label": "ex", "approval_id": "ap2",
	})
	if !r.OK {
		t.Fatalf("extract failed: %+v", r)
	}
	eq := b.transferExtractReq
	if eq.Archive.Path != "/a.tar" || eq.Destination.Path != "/dst" || !eq.Overwrite || eq.Strip != 2 ||
		eq.MaxBytes != 100 || !eq.Async || eq.Label != "ex" || eq.ApprovalID != "ap2" {
		t.Fatalf("extract request = %+v", eq)
	}

	// sync / sync_preview validation and mapping
	for _, action := range []string{"sync", "sync_preview"} {
		r = call(map[string]any{"action": action, "path": "/a"})
		if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "sync requires path and to_path") {
			t.Fatalf("%s without to_path = %+v", action, r)
		}
	}
	r = call(map[string]any{
		"action": "sync", "host": "node", "path": "/src", "to_host": "sink", "to_path": "/dst",
		"include": []string{"*.go"}, "exclude": []string{"vendor"}, "recursive": true, "delete": true,
		"preserve_mode": true, "preserve_time": true, "max_bytes": 50, "symlinks": "skip",
		"protocol": "rsync", "approval_id": "ap3",
	})
	if !r.OK {
		t.Fatalf("sync failed: %+v", r)
	}
	sreq := b.syncReq
	if sreq.Source.Path != "/src" || sreq.Destination.Path != "/dst" || len(sreq.Include) != 1 || len(sreq.Exclude) != 1 ||
		!sreq.Recursive || !sreq.Delete || sreq.DryRun || !sreq.PreserveMode || !sreq.PreserveTime ||
		sreq.MaxBytes != 50 || sreq.Symlinks != "skip" || sreq.Protocol != "rsync" || sreq.ApprovalID != "ap3" {
		t.Fatalf("sync request = %+v", sreq)
	}
	r = call(map[string]any{"action": "sync_preview", "host": "node", "path": "/src", "to_path": "/dst"})
	if !r.OK || !b.syncReq.DryRun {
		t.Fatalf("sync_preview = %+v, %+v", r, b.syncReq)
	}

	// sync_execute validation
	r = call(map[string]any{"action": "sync_execute"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "sync_execute requires plan") {
		t.Fatalf("sync_execute without plan = %+v", r)
	}
	r = call(map[string]any{"action": "sync_execute", "plan": "not-an-object"})
	if r.OK || r.Error == nil {
		t.Fatalf("sync_execute with bad plan = %+v", r)
	}
	r = call(map[string]any{"action": "sync_execute", "plan": map[string]any{"source": map[string]any{"path": "/src"}}})
	if !r.OK || b.syncExecPlan.Source.Path != "/src" {
		t.Fatalf("sync_execute = %+v, %+v", r, b.syncExecPlan)
	}

	// jobs and job lifecycle
	r = call(map[string]any{"action": "jobs", "status": "running"})
	if !r.OK || b.jobsStatus != "running" {
		t.Fatalf("jobs = %+v, status %q", r, b.jobsStatus)
	}
	for _, action := range []string{"job_get", "job_pause", "job_resume", "job_cancel"} {
		r = call(map[string]any{"action": action, "id": "j-9"})
		if !r.OK || b.jobID != "j-9" || b.jobAction != strings.TrimPrefix(action, "job_") {
			t.Fatalf("%s = %+v, id %q action %q", action, r, b.jobID, b.jobAction)
		}
	}

	// backend errors are surfaced
	b.jobErr = errors.New("transfer failed")
	for _, act := range []map[string]any{
		{"action": "pack", "path": "/a.tar", "sources": []string{"/a"}},
		{"action": "extract", "path": "/a.tar", "to_path": "/dst"},
		{"action": "jobs"},
		{"action": "job_get", "id": "j-1"},
		{"action": "job_pause", "id": "j-1"},
		{"action": "job_resume", "id": "j-1"},
		{"action": "job_cancel", "id": "j-1"},
	} {
		r = call(act)
		if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "transfer failed") {
			t.Fatalf("%v: expected transfer error, got %+v", act, r)
		}
	}
	b.jobErr = nil

	// validation
	if r = call(map[string]any{"action": "copy", "path": "/a", "to_path": "/b", "bogus": 1}); r.OK || r.Error == nil || !strings.Contains(r.Error.Message, mcpserver.ToolTransfer) {
		t.Fatalf("unknown argument = %+v", r)
	}
	if r = call(map[string]any{"action": "bogus"}); r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "unsupported transfer action") && !strings.Contains(r.Error.Message, "unknown") {
		// The default branch message varies; assert only that the call failed with an invalid-argument code.
		if r.Error == nil || r.Error.Code != "INVALID_ARGUMENT" {
			t.Fatalf("unknown action = %+v", r)
		}
	}
	if r = call(map[string]any{"action": "pack", "path": "/a.tar", "sources": []string{"/a"}, "session": "s", "host": "local"}); r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "invalid session transfer target") {
		t.Fatalf("invalid session target = %+v", r)
	}
}
