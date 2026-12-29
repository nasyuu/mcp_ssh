package api_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/ipc"
	"mssh/internal/wire"
)

// TestCoverageFileLocalRoutes drives every file.* route end to end against a
// local temporary directory; no remote host is contacted.
func TestCoverageFileLocalRoutes(t *testing.T) {
	h := startHarnessWithPolicy(t, `
policies:
  - name: coverage-allow-delete
    effect: allow
    match:
      actions: [file.delete]
      kinds: [cli]
`)
	ctx := context.Background()
	dir := t.TempDir()
	target := wire.FileTarget{Path: dir}

	// file.mkdir
	mustCall(t, h.cli, ctx, "file.mkdir", wire.FileMkdirRequest{Target: wire.FileTarget{Path: filepath.Join(dir, "sub", "deep")}, All: true, Mode: "0750"}, nil)
	info, err := os.Stat(filepath.Join(dir, "sub", "deep"))
	if err != nil || !info.IsDir() {
		t.Fatalf("mkdir did not create directory: %v", err)
	}

	// file.edit overwrite create
	path := filepath.Join(dir, "a.txt")
	mustCall(t, h.cli, ctx, "file.edit", wire.FileEditRequest{Target: wire.FileTarget{Path: path}, Overwrite: true, Content: []byte("alpha\nbeta\n"), Backup: true}, nil)

	// file.list
	var list wireFileList
	mustCall(t, h.cli, ctx, "file.list", wire.FileListRequest{Target: target, Recursive: true, IncludeHidden: true}, &list)
	if list.Total == 0 {
		t.Fatalf("list total = 0")
	}

	// file.stat
	var stat struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	mustCall(t, h.cli, ctx, "file.stat", wire.FileStatRequest{Target: wire.FileTarget{Path: path}}, &stat)
	if stat.Name != "a.txt" || stat.Size != 11 {
		t.Fatalf("stat = %+v", stat)
	}

	// file.read
	var preview struct {
		Content string `json:"content"`
	}
	mustCall(t, h.cli, ctx, "file.read", wire.FilePreviewRequest{Target: wire.FileTarget{Path: path}}, &preview)
	if !strings.Contains(preview.Content, "alpha") {
		t.Fatalf("read = %+v", preview)
	}

	// file.search
	var search struct {
		Total   int `json:"total"`
		Matches []struct {
			Path string `json:"path"`
			Line int    `json:"line"`
		} `json:"matches"`
	}
	mustCall(t, h.cli, ctx, "file.search", wire.FileSearchRequest{Target: target, Pattern: "beta"}, &search)
	if search.Total < 1 || len(search.Matches) == 0 || search.Matches[0].Line != 2 {
		t.Fatalf("search = %+v", search)
	}

	// file.structured_edit on a JSON document
	cfg := filepath.Join(dir, "cfg.json")
	mustCall(t, h.cli, ctx, "file.edit", wire.FileEditRequest{Target: wire.FileTarget{Path: cfg}, Overwrite: true, Content: []byte(`{"server":{"port":80}}`)}, nil)
	var editRes struct {
		Path     string `json:"path"`
		BackupID string `json:"backup_id"`
		Format   string `json:"format"`
	}
	mustCall(t, h.cli, ctx, "file.structured_edit", wire.FileStructuredEditRequest{Target: wire.FileTarget{Path: cfg}, Path: "server.port", Value: 8080, Format: "json", Backup: true, IncludeChanges: true}, &editRes)
	edited, err := os.ReadFile(cfg)
	if err != nil || !strings.Contains(string(edited), "8080") {
		t.Fatalf("structured_edit file = %q, %v", edited, err)
	}
	if editRes.Path != cfg || editRes.BackupID == "" || editRes.Format != "json" {
		t.Fatalf("structured_edit result = %+v", editRes)
	}

	// file.history lists the backup created above and reads one version.
	var versions []struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}
	mustCall(t, h.cli, ctx, "file.history", wire.FileHistoryRequest{Target: wire.FileTarget{Path: cfg}}, &versions)
	if len(versions) == 0 || versions[0].ID == "" {
		t.Fatalf("history = %+v", versions)
	}
	// Reading a named version still returns the full version list.
	var versionList []struct {
		ID string `json:"id"`
	}
	mustCall(t, h.cli, ctx, "file.history", wire.FileHistoryRequest{Target: wire.FileTarget{Path: cfg}, Version: versions[0].ID}, &versionList)
	if len(versionList) != len(versions) {
		t.Fatalf("history with version = %+v", versionList)
	}

	// file.restore writes the saved version back.
	mustCall(t, h.cli, ctx, "file.restore", wire.FileRestoreRequest{Target: wire.FileTarget{Path: cfg}, Version: versions[0].ID}, &editRes)
	restored, err := os.ReadFile(cfg)
	if err != nil || !strings.Contains(string(restored), `"port":80`) {
		t.Fatalf("restore = %q, %v", restored, err)
	}

	// file.move
	moved := filepath.Join(dir, "b.txt")
	mustCall(t, h.cli, ctx, "file.move", wire.FileMoveRequest{From: wire.FileTarget{Path: path}, To: wire.FileTarget{Path: moved}}, nil)
	if _, err := os.Stat(moved); err != nil {
		t.Fatalf("move did not create destination: %v", err)
	}

	// file.delete
	mustCall(t, h.cli, ctx, "file.delete", wire.FileDeleteRequest{Target: wire.FileTarget{Path: moved}}, nil)
	if _, err := os.Stat(moved); !os.IsNotExist(err) {
		t.Fatalf("delete left file: %v", err)
	}

	// Decode failures for each route return INVALID_ARGUMENT.
	for _, method := range []string{
		"file.list", "file.stat", "file.read", "file.edit", "file.structured_edit",
		"file.delete", "file.mkdir", "file.move", "file.search", "file.history", "file.restore",
	} {
		var out struct{}
		wantCode(t, call(t, h.cli, ctx, method, "not-an-object", &out), ipc.CodeInvalidParams)
	}

	// Non-existent session target surfaces a stable error.
	var out struct{}
	if err := call(t, h.cli, ctx, "file.list", wire.FileListRequest{Target: wire.FileTarget{Host: "node", Path: "/", Session: "missing-session"}}, &out); err == nil {
		t.Fatal("file.list with unknown session succeeded")
	}
}

type wireFileList struct {
	Path    string `json:"path"`
	Total   int    `json:"total"`
	Entries []struct {
		Name string `json:"name"`
		Path string `json:"path"`
	} `json:"entries"`
}
