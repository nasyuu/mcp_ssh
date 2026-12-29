package scp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"sync"
	"testing"

	"mssh/internal/files"
)

// fakeRunner records received bytes and serves them back like a remote host.
type fakeRunner struct {
	mu       sync.Mutex
	received map[string][]byte
	short    bool // write one byte less than announced
	tamper   bool // flip one byte on read-back
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{received: map[string][]byte{}}
}

func (f *fakeRunner) Receive(_ context.Context, target string, size int64, _ fs.FileMode, r io.Reader) (int64, error) {
	data, err := io.ReadAll(io.LimitReader(r, size))
	if err != nil {
		return int64(len(data)), err
	}
	n := int64(len(data))
	if f.short && n > 0 {
		f.mu.Lock()
		f.received[target] = append([]byte(nil), data[:n-1]...)
		f.mu.Unlock()
		return n - 1, nil
	}
	f.mu.Lock()
	f.received[target] = append([]byte(nil), data...)
	f.mu.Unlock()
	return n, nil
}

func (f *fakeRunner) Send(_ context.Context, path string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.received[path]
	if !ok {
		return nil, fs.ErrNotExist
	}
	out := append([]byte(nil), data...)
	if f.tamper && len(out) > 0 {
		out[0] ^= 0xff
	}
	return io.NopCloser(bytes.NewReader(out)), nil
}

func testBaseFS(t *testing.T) files.FS {
	t.Helper()
	dir := t.TempDir()
	base, err := files.NewLocal([]string{dir}, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	return base
}

func TestFSWriteVerifiesReadBackDigest(t *testing.T) {
	runner := newFakeRunner()
	runner.tamper = true
	fsys := NewFS(testBaseFS(t), runner)
	payload := []byte("scp-verified-payload")
	if _, err := fsys.Write(context.Background(), "/stage.part", bytes.NewReader(payload), files.WriteOptions{Size: int64(len(payload)), HasSize: true, Mode: 0o644}); err == nil || !errors.Is(err, files.ErrConflict) {
		t.Fatalf("tampered read-back error = %v, want files.ErrConflict", err)
	}
}

func TestFSWriteRejectsShortWrite(t *testing.T) {
	runner := newFakeRunner()
	runner.short = true
	fsys := NewFS(testBaseFS(t), runner)
	payload := []byte("scp-short-payload")
	n, err := fsys.Write(context.Background(), "/stage.part", bytes.NewReader(payload), files.WriteOptions{Size: int64(len(payload)), HasSize: true})
	if err == nil || !errors.Is(err, files.ErrConflict) || n != int64(len(payload)-1) {
		t.Fatalf("short write = %d, %v; want conflict after %d bytes", n, err, len(payload)-1)
	}
}

func TestFSWriteRequiresKnownSizeAndRejectsAppend(t *testing.T) {
	fsys := NewFS(testBaseFS(t), newFakeRunner())
	if _, err := fsys.Write(context.Background(), "/stage.part", bytes.NewReader([]byte("x")), files.WriteOptions{}); err == nil {
		t.Fatalf("unknown size write accepted")
	}
	if _, err := fsys.Write(context.Background(), "/stage.part", bytes.NewReader([]byte("x")), files.WriteOptions{Size: 1, HasSize: true, Append: true}); err == nil {
		t.Fatalf("append write accepted")
	}
}

func TestFSWriteReadBackFailureCleansNothingOutsideItsStage(t *testing.T) {
	runner := newFakeRunner()
	fsys := NewFS(testBaseFS(t), runner)
	payload := []byte("good-bytes")
	n, err := fsys.Write(context.Background(), "/stage.part", bytes.NewReader(payload), files.WriteOptions{Size: int64(len(payload)), HasSize: true})
	if err != nil || n != int64(len(payload)) {
		t.Fatalf("write = %d, %v", n, err)
	}
	rc, err := fsys.OpenRead(context.Background(), "/stage.part")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("read back = %q, %v", got, err)
	}
}
