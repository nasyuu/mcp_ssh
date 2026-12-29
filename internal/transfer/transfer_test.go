package transfer

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/files"
)

func newFS(t *testing.T, root string) *files.LocalFS {
	t.Helper()
	fs, err := files.NewLocal([]string{root}, "")
	if err != nil {
		t.Fatalf("new local fs: %v", err)
	}
	return fs
}

func TestCopyStreamsAndVerifies(t *testing.T) {
	root := t.TempDir()
	fs := newFS(t, root)
	data := bytes.Repeat([]byte("mssh-transfer-"), 512)
	if _, err := fs.Write(context.Background(), root+"/src.bin", bytes.NewReader(data), files.WriteOptions{}); err != nil {
		t.Fatalf("write src: %v", err)
	}
	var progress int64
	res, err := Copy(context.Background(), fs, root+"/src.bin", fs, root+"/sub/dst.bin", Options{MaxBytes: int64(len(data)), Progress: func(n int64) { progress = n }})
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	want := sha256.Sum256(data)
	if res.Bytes != int64(len(data)) || res.SHA256 != hex.EncodeToString(want[:]) {
		t.Fatalf("unexpected result: %+v", res)
	}
	if progress != res.Bytes {
		t.Fatalf("progress = %d, want %d", progress, res.Bytes)
	}
	got, err := os.ReadFile(filepath.Join(root, "sub", "dst.bin"))
	if err != nil {
		t.Fatalf("read dst: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("destination content mismatch")
	}
	entries, _ := filepath.Glob(filepath.Join(root, "sub", "*.mssh-part-*"))
	if len(entries) != 0 {
		t.Fatalf("temporary file left behind: %v", entries)
	}
}

func TestCopyRefusesOverwriteAndLimit(t *testing.T) {
	root := t.TempDir()
	fs := newFS(t, root)
	data := []byte("0123456789")
	_, _ = fs.Write(context.Background(), root+"/a", bytes.NewReader(data), files.WriteOptions{})
	_, _ = fs.Write(context.Background(), root+"/b", bytes.NewReader([]byte("old")), files.WriteOptions{})
	if _, err := Copy(context.Background(), fs, root+"/a", fs, root+"/b", Options{}); !errors.Is(err, files.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(root, "b"))
	if string(got) != "old" {
		t.Fatalf("existing destination modified: %q", got)
	}
	if _, err := Copy(context.Background(), fs, root+"/a", fs, root+"/b", Options{Overwrite: true}); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	if _, err := Copy(context.Background(), fs, root+"/a", fs, root+"/c", Options{MaxBytes: 5}); !errors.Is(err, files.ErrLimit) {
		t.Fatalf("expected limit error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "c")); !os.IsNotExist(err) {
		t.Fatalf("limit failure left a destination behind")
	}
}

func TestCopyCancellationRemovesTemporary(t *testing.T) {
	root := t.TempDir()
	fs := newFS(t, root)
	_, _ = fs.Write(context.Background(), root+"/a", bytes.NewReader(bytes.Repeat([]byte("x"), 4096)), files.WriteOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Copy(ctx, fs, root+"/a", fs, root+"/b", Options{}); err == nil {
		t.Fatalf("expected cancellation error")
	}
	entries, _ := filepath.Glob(filepath.Join(root, "*.mssh-part-*"))
	if len(entries) != 0 {
		t.Fatalf("temporary file left behind: %v", entries)
	}
}

func TestPackAndExtractRoundTrip(t *testing.T) {
	root := t.TempDir()
	fs := newFS(t, root)
	_ = fs.Mkdir(context.Background(), root+"/tree/inner", true, 0o755)
	_, _ = fs.Write(context.Background(), root+"/tree/one.txt", strings.NewReader("first"), files.WriteOptions{})
	_, _ = fs.Write(context.Background(), root+"/tree/inner/two.txt", strings.NewReader("second"), files.WriteOptions{})
	for _, format := range []string{FormatTar, FormatTarGz, FormatTarBz2, FormatTarXz, FormatZip} {
		arc := root + "/out." + format
		res, err := Pack(context.Background(), fs, arc, []ArchiveSource{{FS: fs, Path: root + "/tree"}}, ArchiveOptions{Format: format})
		if err != nil {
			t.Fatalf("pack %s: %v", format, err)
		}
		if res.Bytes == 0 || res.SHA256 == "" {
			t.Fatalf("pack %s: empty result %+v", format, res)
		}
		dst := root + "/x-" + strings.ReplaceAll(format, ".", "-")
		er, err := Extract(context.Background(), fs, arc, fs, dst, ExtractOptions{})
		if err != nil {
			t.Fatalf("extract %s: %v", format, err)
		}
		if len(er.Files) != 2 {
			t.Fatalf("extract %s: files = %d, want 2", format, len(er.Files))
		}
		for rel, want := range map[string]string{"tree/one.txt": "first", "tree/inner/two.txt": "second"} {
			got, err := os.ReadFile(filepath.Join(dst, rel))
			if err != nil || string(got) != want {
				t.Fatalf("extract %s: %s = %q, %v", format, rel, got, err)
			}
		}
	}
	if _, err := Pack(context.Background(), fs, root+"/o.7z", []ArchiveSource{{FS: fs, Path: root + "/tree"}}, ArchiveOptions{Format: Format7z}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("7z pack should be unsupported, got %v", err)
	}
}

func TestExtractRejectsTraversalAndEscapingSymlink(t *testing.T) {
	root := t.TempDir()
	fs := newFS(t, root)
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: "../evil.txt", Mode: 0o644, Size: 4})
	_, _ = tw.Write([]byte("evil"))
	_ = tw.Close()
	_ = os.WriteFile(filepath.Join(root, "evil.tar"), buf.Bytes(), 0o644)
	if _, err := Extract(context.Background(), fs, root+"/evil.tar", fs, root+"/dst", ExtractOptions{}); err == nil {
		t.Fatalf("expected traversal rejection")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "evil.txt")); err == nil {
		t.Fatalf("traversal file was created outside root")
	}
	// Symlink pointing outside the root must be rejected.
	buf.Reset()
	tw = tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "../outside", Mode: 0o777})
	_ = tw.Close()
	_ = os.WriteFile(filepath.Join(root, "link.tar"), buf.Bytes(), 0o644)
	if _, err := Extract(context.Background(), fs, root+"/link.tar", fs, root+"/dst2", ExtractOptions{}); err == nil {
		t.Fatalf("expected escaping symlink rejection")
	}
}

func TestExtractRejectsZipSlipAndCorrupt7z(t *testing.T) {
	root := t.TempDir()
	fs := newFS(t, root)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("../escape.txt")
	_, _ = w.Write([]byte("bad"))
	_ = zw.Close()
	_ = os.WriteFile(filepath.Join(root, "slip.zip"), buf.Bytes(), 0o644)
	if _, err := Extract(context.Background(), fs, root+"/slip.zip", fs, root+"/dst", ExtractOptions{}); err == nil {
		t.Fatalf("expected zip-slip rejection")
	}
	_ = os.WriteFile(filepath.Join(root, "bad.7z"), []byte{'7', 'z', 0xbc, 0xaf, 0x27, 0x1c, 1, 2, 3}, 0o644)
	if _, err := Extract(context.Background(), fs, root+"/bad.7z", fs, root+"/dst2", ExtractOptions{}); err == nil {
		t.Fatalf("expected corrupt 7z error")
	}
}

func TestExtractTarGzFromGzipHelper(t *testing.T) {
	// Sanity check that a single gzip-wrapped tar is detected by magic.
	root := t.TempDir()
	fs := newFS(t, root)
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	_ = tw.WriteHeader(&tar.Header{Name: "hello.txt", Mode: 0o644, Size: 5})
	_, _ = io.WriteString(tw, "hello")
	_ = tw.Close()
	_ = gw.Close()
	_ = os.WriteFile(filepath.Join(root, "a.gz"), buf.Bytes(), 0o644)
	er, err := Extract(context.Background(), fs, root+"/a.gz", fs, root+"/out", ExtractOptions{})
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if er.Format != FormatTarGz {
		t.Fatalf("format = %q, want %q", er.Format, FormatTarGz)
	}
}

func TestCopyResumeVerifiesPrefix(t *testing.T) {
	root := t.TempDir()
	fs := newFS(t, root)
	data := bytes.Repeat([]byte("resume-prefix-"), 600)
	_, _ = fs.Write(context.Background(), root+"/src.bin", bytes.NewReader(data), files.WriteOptions{})
	part := root + "/dst.bin.mssh-part"
	prefix := data[:len(data)/2]
	_, _ = fs.Write(context.Background(), part, bytes.NewReader(prefix), files.WriteOptions{})
	var progress int64
	res, err := Copy(context.Background(), fs, root+"/src.bin", fs, root+"/dst.bin", Options{Resume: true, Progress: func(n int64) { progress = n }})
	if err != nil {
		t.Fatalf("resume copy: %v", err)
	}
	want := sha256.Sum256(data)
	if res.Bytes != int64(len(data)) || res.SHA256 != hex.EncodeToString(want[:]) {
		t.Fatalf("resume result: %+v bytes=%d", res, len(data))
	}
	if progress != int64(len(data)) {
		t.Fatalf("progress = %d, want %d", progress, len(data))
	}
	got, _ := os.ReadFile(filepath.Join(root, "dst.bin"))
	if !bytes.Equal(got, data) {
		t.Fatalf("resumed content mismatch")
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatalf("part file should be renamed away")
	}

	// Mismatching prefix must be discarded and restarted from zero.
	badPrefix := bytes.Repeat([]byte("X"), len(data)/2)
	_, _ = fs.Write(context.Background(), root+"/dst2.bin.mssh-part", bytes.NewReader(badPrefix), files.WriteOptions{})
	res2, err := Copy(context.Background(), fs, root+"/src.bin", fs, root+"/dst2.bin", Options{Resume: true})
	if err != nil {
		t.Fatalf("mismatch copy: %v", err)
	}
	if res2.SHA256 != hex.EncodeToString(want[:]) {
		t.Fatalf("mismatch copy digest wrong")
	}
	got2, _ := os.ReadFile(filepath.Join(root, "dst2.bin"))
	if !bytes.Equal(got2, data) {
		t.Fatalf("mismatch copy content wrong")
	}
}

type interruptedSource struct{ files.FS }

func (s interruptedSource) OpenRead(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("abc")), nil
}

func TestCopyRejectsTruncatedSource(t *testing.T) {
	root := t.TempDir()
	local := newFS(t, root)
	src, dst := root+"/src", root+"/dst"
	for path, data := range map[string]string{src: "abcdef", dst: "original", dst + ".mssh-part": "ab"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Copy(t.Context(), interruptedSource{local}, src, local, dst, Options{Resume: true, Overwrite: true})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("short read: %v", err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "original" {
		t.Fatalf("destination = %q, %v", got, err)
	}
}

func TestResumeCompletePartChecksEOF(t *testing.T) {
	root := t.TempDir()
	local := newFS(t, root)
	src, dst := root+"/src", root+"/dst"
	for _, p := range []string{src, dst + ".mssh-part"} {
		if err := os.WriteFile(p, []byte("ab"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Copy(t.Context(), interruptedSource{local}, src, local, dst, Options{Resume: true}); !errors.Is(err, files.ErrConflict) {
		t.Fatalf("source grew: %v", err)
	}
	res, err := Copy(t.Context(), local, src, local, dst, Options{Resume: true})
	want := sha256.Sum256([]byte("ab"))
	if err != nil || res.SHA256 != hex.EncodeToString(want[:]) {
		t.Fatalf("complete part: %+v %v", res, err)
	}
}
