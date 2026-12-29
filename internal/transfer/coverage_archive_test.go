package transfer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/files"
)

func archiveTree(t *testing.T, root string) *files.LocalFS {
	t.Helper()
	fs := newFS(t, root)
	ctx := context.Background()
	if err := fs.Mkdir(ctx, root+"/tree", true, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fs.Mkdir(ctx, root+"/tree/sub", true, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Write(ctx, root+"/tree/a.txt", strings.NewReader("alpha"), files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Write(ctx, root+"/tree/sub/b.txt", strings.NewReader("beta"), files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := fs.Symlink(ctx, "a.txt", root+"/tree/link"); err != nil {
		t.Fatal(err)
	}
	return fs
}

func TestCoverageFormatNamesAndNormalization(t *testing.T) {
	cases := map[string]string{
		"a.tar.gz": FormatTarGz, "A.TGZ": FormatTarGz,
		"a.tar.bz2": FormatTarBz2, "a.tbz2": FormatTarBz2, "a.tbz": FormatTarBz2,
		"a.tar.xz": FormatTarXz, "a.txz": FormatTarXz,
		"a.tar": FormatTar, "a.zip": FormatZip, "a.7z": Format7z,
		"a.rar": "", "a": "",
	}
	for name, want := range cases {
		if got := FormatFromName(name); got != want {
			t.Errorf("FormatFromName(%q) = %q, want %q", name, got, want)
		}
	}
	if normalizeFormat(".TGZ") != FormatTarGz || normalizeFormat("tBz") != FormatTarBz2 || normalizeFormat(".Txz") != FormatTarXz || normalizeFormat("ZIP") != FormatZip {
		t.Fatal("normalizeFormat aliases mismatch")
	}
	if supportedCreate("rar") || !supportedCreate(FormatZip) || !supportedCreate(FormatTarXz) {
		t.Fatal("supportedCreate mismatch")
	}
}

func TestCoveragePackErrorsAndValidation(t *testing.T) {
	root := t.TempDir()
	fs := archiveTree(t, root)
	ctx := context.Background()
	src := []ArchiveSource{{FS: fs, Path: root + "/tree/a.txt"}}
	if _, err := Pack(ctx, fs, root+"/out.tar", nil, ArchiveOptions{}); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("no sources = %v", err)
	}
	if _, err := Pack(ctx, fs, root+"/out.unknown", src, ArchiveOptions{}); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("unknown format = %v", err)
	}
	if _, err := Pack(ctx, fs, root+"/out.7z", src, ArchiveOptions{}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("7z create = %v", err)
	}
	if _, err := Pack(ctx, fs, root+"/out.rar", src, ArchiveOptions{}); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("unsupported format = %v", err)
	}
	if _, err := Pack(ctx, fs, root+"/out.zip", src, ArchiveOptions{}); err != nil {
		t.Fatalf("pack zip: %v", err)
	}
	if _, err := Pack(ctx, fs, root+"/out.zip", src, ArchiveOptions{}); !errors.Is(err, files.ErrConflict) {
		t.Fatalf("overwrite without flag = %v", err)
	}
	if _, err := Pack(ctx, fs, root+"/out.zip", src, ArchiveOptions{Overwrite: true}); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	// Escaping symbolic links are rejected before anything is written.
	if err := fs.Symlink(ctx, "../outside", root+"/tree/escape"); err != nil {
		t.Fatal(err)
	}
	if _, err := Pack(ctx, fs, root+"/escape.tar", []ArchiveSource{{FS: fs, Path: root + "/tree/escape", Name: "escape"}}, ArchiveOptions{}); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("escaping symlink = %v", err)
	}
	if _, err := fs.Stat(ctx, root+"/escape.tar", false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed pack left destination: %v", err)
	}
	// Absolute symbolic link targets are rejected too.
	if err := fs.Remove(ctx, root+"/tree/escape", false); err != nil {
		t.Fatal(err)
	}
	if err := fs.Symlink(ctx, "/etc/passwd", root+"/tree/abs"); err != nil {
		t.Fatal(err)
	}
	if _, err := Pack(ctx, fs, root+"/abs.tar", []ArchiveSource{{FS: fs, Path: root + "/tree/abs", Name: "abs"}}, ArchiveOptions{}); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("absolute symlink = %v", err)
	}
	if err := fs.Remove(ctx, root+"/tree/abs", false); err != nil {
		t.Fatal(err)
	}
	// Missing source propagates the stat error.
	if _, err := Pack(ctx, fs, root+"/missing.tar", []ArchiveSource{{FS: fs, Path: root + "/nope"}}, ArchiveOptions{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing source = %v", err)
	}
	// A small archive limit rejects the completed archive and removes the stage.
	if _, err := Pack(ctx, fs, root+"/small.tar", src, ArchiveOptions{MaxBytes: 10}); !errors.Is(err, files.ErrLimit) {
		t.Fatalf("size limit = %v", err)
	}
	left, _ := filepath.Glob(filepath.Join(root, "small.tar.mssh-part-*"))
	if len(left) != 0 {
		t.Fatalf("stage left behind: %v", left)
	}
	// Cancellation before listing sources fails.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Pack(cctx, fs, root+"/cancel.tar", []ArchiveSource{{FS: fs, Path: root + "/tree"}}, ArchiveOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled pack = %v", err)
	}
}

func TestCoveragePackExtractAllFormats(t *testing.T) {
	root := t.TempDir()
	fs := archiveTree(t, root)
	ctx := context.Background()
	source := []ArchiveSource{{FS: fs, Path: root + "/tree", Name: "top"}}
	formats := []struct {
		name   string
		format string
		want   string
	}{
		{"t1.tar", FormatTar, FormatTar},
		{"t2.tgz", "", FormatTarGz},
		{"t3.tar.bz2", "tbz2", FormatTarBz2},
		{"t4.tbz", "", FormatTarBz2},
		{"t5.tar.xz", FormatTarXz, FormatTarXz},
		{"t6.zip", FormatZip, FormatZip},
	}
	for _, tc := range formats {
		dst := root + "/" + tc.name
		res, err := Pack(ctx, fs, dst, source, ArchiveOptions{Format: tc.format})
		if err != nil {
			t.Fatalf("pack %s: %v", tc.name, err)
		}
		if res.Bytes <= 0 || res.SHA256 == "" {
			t.Fatalf("pack %s result = %+v", tc.name, res)
		}
		out := root + "/out-" + tc.name
		// Extraction keeps a leading directory when not stripped.
		er, err := Extract(ctx, fs, dst, fs, out, ExtractOptions{})
		if err != nil {
			t.Fatalf("extract %s: %v", tc.name, err)
		}
		if er.Format != tc.want || er.Entries == 0 || len(er.Files) == 0 {
			t.Fatalf("extract %s = %+v", tc.name, er)
		}
		got, err := os.ReadFile(filepath.Join(out, "top", "a.txt"))
		if err != nil || string(got) != "alpha" {
			t.Fatalf("extract %s a.txt = %q, %v", tc.name, got, err)
		}
		if target, err := os.Readlink(filepath.Join(out, "top", "link")); err != nil || target != "a.txt" {
			t.Fatalf("extract %s link = %q, %v", tc.name, target, err)
		}
		// Stripped extraction skips the prefix entry entirely.
		outStrip := root + "/strip-" + tc.name
		if _, err := Extract(ctx, fs, dst, fs, outStrip, ExtractOptions{StripComponents: 1}); err != nil {
			t.Fatalf("extract stripped %s: %v", tc.name, err)
		}
		if got, err := os.ReadFile(filepath.Join(outStrip, "sub", "b.txt")); err != nil || string(got) != "beta" {
			t.Fatalf("stripped %s b.txt = %q, %v", tc.name, got, err)
		}
		// A second extraction without overwrite rejects existing files.
		if _, err := Extract(ctx, fs, dst, fs, out, ExtractOptions{}); !errors.Is(err, files.ErrConflict) {
			t.Fatalf("extract %s conflict = %v", tc.name, err)
		}
		if _, err := Extract(ctx, fs, dst, fs, out, ExtractOptions{Overwrite: true}); err != nil {
			t.Fatalf("extract %s overwrite: %v", tc.name, err)
		}
	}
}

func TestCoverageExtractLimitsAndErrors(t *testing.T) {
	root := t.TempDir()
	fs := newFS(t, root)
	ctx := context.Background()
	// Archive with two files and a directory.
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: "d/", Typeflag: tar.TypeDir, Mode: 0o755})
	_ = tw.WriteHeader(&tar.Header{Name: "d/a.txt", Mode: 0o644, Size: 5})
	_, _ = tw.Write([]byte("alpha"))
	_ = tw.WriteHeader(&tar.Header{Name: "d/b.txt", Mode: 0o644, Size: 4})
	_, _ = tw.Write([]byte("beta"))
	_ = tw.Close()
	tarPath := filepath.Join(root, "two.tar")
	if err := os.WriteFile(tarPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Extract(ctx, fs, tarPath, fs, root+"/one", ExtractOptions{MaxFiles: 1}); !errors.Is(err, files.ErrLimit) {
		t.Fatalf("max files = %v", err)
	}
	if _, err := Extract(ctx, fs, tarPath, fs, root+"/bytes", ExtractOptions{MaxBytes: 7}); !errors.Is(err, files.ErrLimit) {
		t.Fatalf("max bytes = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "bytes", "d", "b.txt")); err == nil {
		t.Fatal("oversized file was left behind")
	}
	if _, err := Extract(ctx, fs, tarPath, fs, root+"/ok", ExtractOptions{}); err != nil {
		t.Fatalf("extract ok: %v", err)
	}
	// A context canceled during extraction stops before the next entry.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Extract(cctx, fs, tarPath, fs, root+"/canceled", ExtractOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled extract = %v", err)
	}
	// Missing source.
	if _, err := Extract(ctx, fs, root+"/missing.tar", fs, root+"/x", ExtractOptions{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing source = %v", err)
	}
	// Truncated/unsupported entries and corrupt containers.
	xzCorrupt := append([]byte{0xfd, '7', 'z', 'X', 'Z', 0x00}, []byte("corrupt")...)
	corruptArchives := []struct {
		name string
		data []byte
	}{
		{"bad-gzip.tgz", []byte{0x1f, 0x8b, 0x00, 0x01}},
		{"bad-bz2.tar.bz2", []byte("BZh9corrupt")},
		{"bad-xz.tar.xz", xzCorrupt},
		{"bad-zip.zip", []byte("PK\x03\x04corrupt")},
		{"empty-tar.tar", nil},
	}
	for _, entry := range corruptArchives {
		name, data := entry.name, entry.data
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if name == "empty-tar.tar" {
			if _, err := Extract(ctx, fs, p, fs, root+"/e-"+name, ExtractOptions{}); err != nil {
				t.Fatalf("empty tar should extract as empty: %v", err)
			}
			continue
		}
		if _, err := Extract(ctx, fs, p, fs, root+"/e-"+name, ExtractOptions{}); err == nil {
			t.Errorf("corrupt %s accepted", name)
		}
	}
	// Unsupported tar entry type is rejected.
	buf.Reset()
	tw = tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: "fifo", Typeflag: tar.TypeFifo, Mode: 0o600})
	_ = tw.Close()
	if err := os.WriteFile(filepath.Join(root, "fifo.tar"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Extract(ctx, fs, root+"/fifo.tar", fs, root+"/fifo", ExtractOptions{}); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("fifo entry = %v", err)
	}
	// Encrypted/unsupported zip entries can still be listed; a bad file name is rejected.
	if err := os.WriteFile(filepath.Join(root, "abs.tar"), func() []byte {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		_ = w.WriteHeader(&tar.Header{Name: "/abs.txt", Mode: 0o644, Size: 1})
		_, _ = w.Write([]byte("x"))
		_ = w.Close()
		return b.Bytes()
	}(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Extract(ctx, fs, root+"/abs.tar", fs, root+"/abs", ExtractOptions{}); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("absolute tar entry = %v", err)
	}
	// Zip symlink whose target escapes is rejected.
	buf.Reset()
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: "link"}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("../outside"))
	_ = zw.Close()
	if err := os.WriteFile(filepath.Join(root, "escapelink.zip"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Extract(ctx, fs, root+"/escapelink.zip", fs, root+"/zip-link", ExtractOptions{}); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("zip escaping link = %v", err)
	}
}

func TestCoverageTarHeadersAndStreams(t *testing.T) {
	ctx := context.Background()
	// PAX global headers are skipped while later entries are extracted.
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: "pax", Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": "x"}}); err != nil {
		t.Fatalf("pax header: %v", err)
	}
	_ = tw.WriteHeader(&tar.Header{Name: "a.txt", Mode: 0o640, Size: 2})
	_, _ = tw.Write([]byte("ok"))
	_ = tw.Close()
	root := t.TempDir()
	fs := newFS(t, root)
	if err := os.WriteFile(filepath.Join(root, "pax.tar"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Extract(ctx, fs, root+"/pax.tar", fs, root+"/out", ExtractOptions{})
	if err != nil {
		t.Fatalf("extract pax: %v", err)
	}
	if len(res.Files) != 1 || res.Files[0] != "a.txt" {
		t.Fatalf("pax files = %v", res.Files)
	}
	// Gzip wrapper failure surfaces through Extract.
	var gz bytes.Buffer
	gw := gzip.NewWriter(&gz)
	_, _ = gw.Write([]byte("not a tar"))
	_ = gw.Close()
	if err := os.WriteFile(filepath.Join(root, "badcontent.tgz"), gz.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Extract(ctx, fs, root+"/badcontent.tgz", fs, root+"/gzout", ExtractOptions{}); err == nil {
		t.Fatal("gzip non-tar content accepted")
	}
	// validateEntryName and cleanEntryName edge cases.
	if got := cleanEntryName(`a\b/../c/`); got != "a/c/" {
		t.Errorf("cleanEntryName = %q", got)
	}
	if got := cleanEntryName("."); got != "" {
		t.Errorf("cleanEntryName(.) = %q", got)
	}
	for _, bad := range []string{"/abs", `\abs`, "a/../b", "../b", "a/.."} {
		if _, err := validateEntryName(bad); !errors.Is(err, files.ErrValidation) {
			t.Errorf("validateEntryName(%q) = %v", bad, err)
		}
	}
	if got, err := validateEntryName("a//b/./c"); err != nil || got != "a/b/c" {
		t.Errorf("validateEntryName clean = %q, %v", got, err)
	}
	// readBounded limits and reader errors.
	if _, err := readBounded(strings.NewReader("abcdef"), 3); !errors.Is(err, files.ErrLimit) {
		t.Errorf("readBounded limit = %v", err)
	}
	if data, err := readBounded(strings.NewReader("abc"), 0); err != nil || string(data) != "abc" {
		t.Errorf("readBounded unlimited = %q, %v", data, err)
	}
	if _, err := readBounded(&errReader{}, 0); err == nil {
		t.Error("readBounded error not propagated")
	}
	if _, _, err := wrapWriter(io.Discard, "rar"); !errors.Is(err, files.ErrValidation) {
		t.Errorf("wrapWriter unknown = %v", err)
	}
	if got := detectFormat([]byte("PK\x05\x06")); got != FormatZip {
		t.Errorf("empty zip magic = %q", got)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }
