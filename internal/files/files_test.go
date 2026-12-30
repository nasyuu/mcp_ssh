package files

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newLocal(t *testing.T) (*LocalFS, string) {
	t.Helper()
	root := t.TempDir()
	fs, err := NewLocal([]string{root}, "")
	if err != nil {
		t.Fatal(err)
	}
	return fs, root
}

func TestLocalFSConfinementAndSymlinks(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Symlink inside root pointing outside must be refused.
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(ctx, filepath.Join(root, "escape"), true); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("want ErrNotAuthorized for symlink escape, got %v", err)
	}
	if _, err := fs.OpenRead(ctx, filepath.Join(root, "escape")); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("want ErrNotAuthorized reading escape, got %v", err)
	}
	if _, err := fs.Write(ctx, filepath.Join(outside, "x"), strings.NewReader("x"), WriteOptions{}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("want ErrNotAuthorized outside root, got %v", err)
	}
	// Symlink inside root to inside root works.
	if err := os.WriteFile(filepath.Join(root, "real.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.txt", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	got, err := PreviewFile(ctx, fs, filepath.Join(root, "link"), PreviewOptions{})
	if err != nil || got.Content != "hello" {
		t.Fatalf("preview via internal symlink: %+v %v", got, err)
	}
	// Writing through a trailing symlink (existing or dangling) escaping roots must fail.
	outsideExisting := filepath.Join(outside, "existing.txt")
	if err := os.WriteFile(outsideExisting, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideExisting, filepath.Join(root, "sym-existing")); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Write(ctx, filepath.Join(root, "sym-existing"), strings.NewReader("pwn"), WriteOptions{}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("write through existing symlink escape = %v, want ErrNotAuthorized", err)
	}
	if b, _ := os.ReadFile(outsideExisting); string(b) != "keep" {
		t.Fatalf("outside existing file modified: %q", b)
	}
	outsideDangling := filepath.Join(outside, "created.txt")
	if err := os.Symlink(outsideDangling, filepath.Join(root, "sym-dangling")); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Write(ctx, filepath.Join(root, "sym-dangling"), strings.NewReader("pwn"), WriteOptions{}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("write through dangling symlink escape = %v, want ErrNotAuthorized", err)
	}
	if _, err := os.Stat(outsideDangling); !os.IsNotExist(err) {
		t.Fatalf("outside dangling symlink target was created: %v", err)
	}
}

func TestListAndSearch(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	_ = os.MkdirAll(filepath.Join(root, "sub", "deep"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "a.log"), []byte("alpha\nERROR one\nbeta\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "sub", "b.log"), []byte("error two\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "sub", "deep", "c.log"), []byte("error three\n"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "sub", "bin.dat"), []byte{0, 1, 2, 'e', 'r', 'r', 'o', 'r'}, 0o644)

	res, err := Search(ctx, fs, root, SearchOptions{Pattern: "error", IgnoreCase: true, MaxDepth: 1, Include: []string{"*.log"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Matches) != 2 {
		t.Fatalf("want 2 matches, got %+v", res.Matches)
	}
	page, err := Search(ctx, fs, root, SearchOptions{Pattern: "error", IgnoreCase: true, MaxDepth: 1, MaxResults: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Matches) != 1 || !page.Truncated {
		t.Fatalf("want truncated page, got %+v", page)
	}
	list, err := List(ctx, fs, root, ListOptions{Recursive: true, MaxDepth: 2})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list.Entries {
		names = append(names, e.Name)
	}
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "a.log") || !strings.Contains(joined, "c.log") {
		t.Fatalf("recursive listing missing files: %s", joined)
	}
}

func TestPreviewModesAndEncoding(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	p := filepath.Join(root, "f.txt")
	_ = os.WriteFile(p, []byte("one\r\ntwo\r\nthree\r\nfour\r\n"), 0o644)
	pv, err := PreviewFile(ctx, fs, p, PreviewOptions{Mode: "lines", FromLine: 2, ToLine: 3})
	if err != nil {
		t.Fatal(err)
	}
	if pv.Content != "two\nthree" || pv.StartLine != 2 || pv.EndLine != 3 || pv.Newlines != "crlf" {
		t.Fatalf("unexpected preview: %+v", pv)
	}
	tail, _ := PreviewFile(ctx, fs, p, PreviewOptions{Mode: "tail", Lines: 2})
	if tail.Content != "three\nfour" {
		t.Fatalf("unexpected tail: %q", tail.Content)
	}
	bin := filepath.Join(root, "b.bin")
	_ = os.WriteFile(bin, []byte{0, 1, 2, 3}, 0o644)
	bp, _ := PreviewFile(ctx, fs, bin, PreviewOptions{})
	if !bp.Binary || bp.Content == "" {
		t.Fatalf("want binary preview, got %+v", bp)
	}
}

func TestEditPipelineValidationConflictAndRestore(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	p := filepath.Join(root, "app.yaml")
	orig := "server:\n  port: 8080\n  host: localhost\n"
	_ = os.WriteFile(p, []byte(orig), 0o640)
	hist := NewHistory(filepath.Join(root, "history"), 5)

	// Business validation failure leaves the file untouched.
	_, err := StructuredEdit(ctx, fs, p, StructuredEditRequest{Path: "server.port", Value: 9090, Format: "yaml", EditRequest: EditRequest{
		Validate: func(b []byte) error {
			if strings.Contains(string(b), "9090") {
				return errors.New("port forbidden")
			}
			return nil
		},
	}})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("want validation error, got %v", err)
	}
	cur, _ := os.ReadFile(p)
	if string(cur) != orig {
		t.Fatalf("file changed after failed validation: %q", string(cur))
	}

	// Successful edit backs up, preserves mode and computes a diff.
	res, err := StructuredEdit(ctx, fs, p, StructuredEditRequest{Path: "server.port", Value: 9090, Format: "yaml", EditRequest: EditRequest{
		Backup: true, History: hist, HistoryLabel: "change port",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res.BackupID == "" || res.Diff == "" || res.BeforeSHA256 == "" || res.BeforeSHA256 == res.AfterSHA256 {
		t.Fatalf("unexpected result: %+v", res)
	}
	st, _ := os.Stat(p)
	if st.Mode().Perm() != 0o640 {
		t.Fatalf("mode not preserved: %v", st.Mode().Perm())
	}
	cur, _ = os.ReadFile(p)
	if !strings.Contains(string(cur), "9090") || !strings.Contains(string(cur), "#") && strings.Contains(orig, "#") {
		t.Fatalf("edit not applied: %q", string(cur))
	}

	// Concurrent change detected via ExpectedSHA256.
	_, err = EditFile(ctx, fs, p, EditRequest{ExpectedSHA256: res.BeforeSHA256, Overwrite: true, Content: []byte("server:\n  port: 1\n")})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("want conflict, got %v", err)
	}

	// Unexpected match count stops the edit and keeps the file intact.
	before, _ := os.ReadFile(p)
	_, err = EditFile(ctx, fs, p, EditRequest{Operations: []EditOperation{{Type: "replace", Find: "o", Replace: "0"}}})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("want validation error on multi-match, got %v", err)
	}
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Fatalf("file was written despite failed edit")
	}

	// History lists the backup and Restore reverts to it.
	versions, err := hist.List(p)
	if err != nil || len(versions) != 1 {
		t.Fatalf("history: %v %v", versions, err)
	}
	if _, err := hist.Restore(ctx, fs, p, versions[0].ID, nil); err != nil {
		t.Fatal(err)
	}
	restored, _ := os.ReadFile(p)
	if string(restored) != orig {
		t.Fatalf("restore mismatch: %q", string(restored))
	}
	// Backup files are protected (0600).
	dataPath := filepath.Join(hist.pathDir(p), versions[0].ID+".data")
	dst, _ := os.Stat(dataPath)
	if dst.Mode().Perm() != 0o600 {
		t.Fatalf("backup permissions: %v", dst.Mode().Perm())
	}
}

func TestStructuredFormats(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	write := func(name, content string) string {
		p := filepath.Join(root, name)
		_ = os.WriteFile(p, []byte(content), 0o644)
		return p
	}
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }

	// JSON set and delete with structured changes.
	jp := write("cfg.json", "{\n  \"db\": {\"host\": \"a\", \"password\": \"old\"}\n}\n")
	res, err := StructuredEdit(ctx, fs, jp, StructuredEditRequest{Path: "db.host", Value: "b"})
	if err != nil || !strings.Contains(read(jp), `"host": "b"`) {
		t.Fatalf("json set: %v %s", err, read(jp))
	}
	if len(res.Changes) == 0 {
		t.Fatalf("want structured changes, got %+v", res)
	}
	if _, err := StructuredEdit(ctx, fs, jp, StructuredEditRequest{Path: "db.host", Delete: true}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(jp), `"host"`) {
		t.Fatalf("json delete failed: %s", read(jp))
	}

	// YAML comments preserved.
	yp := write("c.yaml", "# top comment\nserver:\n  # port comment\n  port: 8080\n")
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "server.port", Value: 9090}); err != nil {
		t.Fatal(err)
	}
	y := read(yp)
	if !strings.Contains(y, "9090") || !strings.Contains(y, "top comment") {
		t.Fatalf("yaml edit/comment: %q", y)
	}

	// TOML section/key add and replace.
	tp := write("c.toml", "# cfg\n[server]\nport = 80\n\n[log]\nlevel = \"info\"\n")
	if _, err := StructuredEdit(ctx, fs, tp, StructuredEditRequest{Path: "server.port", Value: 443}); err != nil {
		t.Fatal(err)
	}
	if _, err := StructuredEdit(ctx, fs, tp, StructuredEditRequest{Path: "server.host", Value: "0.0.0.0"}); err != nil {
		t.Fatal(err)
	}
	toml := read(tp)
	if !strings.Contains(toml, "port = 443") || !strings.Contains(toml, `host = "0.0.0.0"`) || !strings.Contains(toml, "[log]") {
		t.Fatalf("toml edit: %q", toml)
	}
	if _, err := StructuredEdit(ctx, fs, tp, StructuredEditRequest{Path: "server.host", Delete: true}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(tp), "host = ") {
		t.Fatalf("toml delete failed: %q", read(tp))
	}

	// INI and properties.
	ip := write("c.ini", "[db]\nhost=a\n")
	if _, err := StructuredEdit(ctx, fs, ip, StructuredEditRequest{Path: "db.host", Value: "b"}); err != nil || !strings.Contains(read(ip), "host=b") {
		t.Fatalf("ini edit: %v %q", err, read(ip))
	}
	pp := write("c.properties", "app.name=old\n# keep\n")
	if _, err := StructuredEdit(ctx, fs, pp, StructuredEditRequest{Path: "app.name", Value: "new"}); err != nil || !strings.Contains(read(pp), "app.name=new") {
		t.Fatalf("properties edit: %v %q", err, read(pp))
	}

	// env.
	ep := write(".env", "DB_HOST=localhost\nDEBUG=false\n")
	if _, err := StructuredEdit(ctx, fs, ep, StructuredEditRequest{Path: "DB_HOST", Value: "db.internal"}); err != nil || !strings.Contains(read(ep), "DB_HOST=db.internal") {
		t.Fatalf("env edit: %v %q", err, read(ep))
	}

	// XML text, attribute and delete.
	xp := write("c.xml", `<?xml version="1.0"?><config><!-- keep --><server port="80"><host>localhost</host></server></config>`)
	if _, err := StructuredEdit(ctx, fs, xp, StructuredEditRequest{Path: "server.port", Value: "443"}); err != nil {
		t.Fatalf("xml element insert: %v", err)
	}
	if _, err := StructuredEdit(ctx, fs, xp, StructuredEditRequest{Path: "server.host", Value: "0.0.0.0"}); err != nil {
		t.Fatal(err)
	}
	if _, err := StructuredEdit(ctx, fs, xp, StructuredEditRequest{Path: "server@port", Value: "8080"}); err != nil {
		t.Fatal(err)
	}
	x := read(xp)
	if !strings.Contains(x, "<host>0.0.0.0</host>") || !strings.Contains(x, `port="8080"`) || !strings.Contains(x, "<!-- keep -->") {
		t.Fatalf("xml edit: %q", x)
	}
	if _, err := StructuredEdit(ctx, fs, xp, StructuredEditRequest{Path: "server.host", Delete: true}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(xp), "<host>") {
		t.Fatalf("xml delete failed: %q", read(xp))
	}

	// Invalid JSON edit is rejected.
	bad := write("bad.json", "{not json")
	if _, err := StructuredEdit(ctx, fs, bad, StructuredEditRequest{Path: "a", Value: 1}); !errors.Is(err, ErrValidation) {
		t.Fatalf("want validation error for invalid JSON, got %v", err)
	}
}

func TestDiffAndSensitiveRedaction(t *testing.T) {
	changes := StructuredChanges([]byte(`{"db":{"host":"a","password":"old"}}`), []byte(`{"db":{"host":"b","password":"new"}}`), "x.json")
	var host, pass *StructuredChange
	for i := range changes {
		switch changes[i].Path {
		case "db.host":
			host = &changes[i]
		case "db.password":
			pass = &changes[i]
		}
	}
	if host == nil || pass == nil {
		t.Fatalf("changes missing: %+v", changes)
	}
	if pass.Before != "[redacted]" || pass.After != "[redacted]" {
		t.Fatalf("password not redacted: %+v", *pass)
	}
	d := DiffText("a\nb\nc\n", "a\nx\nc\n", 1)
	if !strings.Contains(d, "-b") || !strings.Contains(d, "+x") || !strings.Contains(d, " c") {
		t.Fatalf("unexpected diff: %q", d)
	}
}

func TestApplyEditsOperations(t *testing.T) {
	out, err := ApplyEdits([]byte("alpha\nbeta\ngamma\n"), []EditOperation{
		{Type: "replace", Find: "beta", Replace: "BETA", ExpectedMatches: 1},
		{Type: "regex", Regex: "g[a-z]+", Replace: "G", ExpectedMatches: 1},
		{Type: "insert", Line: 1, Text: "start"},
		{Type: "append", Text: "end\n"},
		{Type: "delete_lines", Line: 2, Count: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "start\nBETA\nG\nend\n" {
		t.Fatalf("unexpected result: %q", string(out))
	}
	patch := "@@ -1,3 +1,3 @@\n alpha\n-beta\n+BETA\n gamma\n"
	out, err = ApplyEdits([]byte("alpha\nbeta\ngamma\n"), []EditOperation{{Type: "patch", Patch: patch}})
	if err != nil || string(out) != "alpha\nBETA\ngamma\n" {
		t.Fatalf("patch failed: %v %q", err, string(out))
	}
	// Patch with mismatched context stops.
	if _, err := ApplyEdits([]byte("alpha\nnope\ngamma\n"), []EditOperation{{Type: "patch", Patch: patch}}); !errors.Is(err, ErrValidation) {
		t.Fatalf("want validation error, got %v", err)
	}
	// Preserves CRLF style.
	out, err = ApplyEdits([]byte("a\r\nb\r\n"), []EditOperation{{Type: "replace", Find: "b", Replace: "c"}})
	if err != nil || string(out) != "a\r\nc\r\n" {
		t.Fatalf("crlf: %v %q", err, string(out))
	}
}

func TestCopyFileAndHistoryPrune(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	src := filepath.Join(root, "src.bin")
	dst := filepath.Join(root, "dst.bin")
	_ = os.WriteFile(src, []byte("content"), 0o600)
	n, err := CopyFile(ctx, fs, src, fs, dst, CopyOptions{PreserveMode: true})
	if err != nil || n != 7 {
		t.Fatalf("copy: %v n=%d", err, n)
	}
	if _, err := CopyFile(ctx, fs, src, fs, dst, CopyOptions{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("want conflict, got %v", err)
	}
	hist := NewHistory(filepath.Join(root, "h"), 2)
	for i := 0; i < 4; i++ {
		if _, err := hist.Save("/f", []byte{byte(i)}, 0o644, ""); err != nil {
			t.Fatal(err)
		}
	}
	vs, _ := hist.List("/f")
	if len(vs) != 2 {
		t.Fatalf("want 2 kept versions, got %d", len(vs))
	}
}

func TestJSONNumberPreserved(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	p := filepath.Join(root, "n.json")
	_ = os.WriteFile(p, []byte(`{"big": 12345678901234567890, "b": 1}`), 0o644)
	if _, err := StructuredEdit(ctx, fs, p, StructuredEditRequest{Path: "b", Value: json.Number("2")}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if !strings.Contains(string(raw), "12345678901234567890") {
		t.Fatalf("large number not preserved: %s", raw)
	}
}
