//go:build unix

package ipc_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mssh/internal/ipc"
)

// shortTempDir returns an isolated temporary directory whose path is short
// enough for a unix socket. macOS limits sun_path to 104 bytes, which the
// t.TempDir path of a long test name can exceed; in that case a private
// directory under /tmp is used instead (0700, removed on cleanup).
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS != "darwin" || len(filepath.Join(dir, "ipc", "daemon.sock")) < 100 {
		return dir
	}
	short, err := os.MkdirTemp("/tmp", "mssh-ipc-")
	if err != nil {
		t.Fatalf("creating short temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	return short
}

// endpoint returns a socket path whose parent directory does not exist yet,
// so that Listen is exercised on the create-parent-dir branch.
func endpoint(t *testing.T) string {
	t.Helper()
	return filepath.Join(shortTempDir(t), "ipc", "daemon.sock")
}

func removeLockFile(t *testing.T, dir string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, ipc.LockFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removing lock file: %v", err)
	}
}

// rawOversizeIsClosed completes a handshake announcing limit as the client
// MaxFrame, then sends a request frame of 5 MiB anyway. The server must
// disconnect the peer.
func rawOversizeIsClosed(t *testing.T, path, token string, limit int) {
	t.Helper()
	conn := dialTransport(t, path)
	defer func() { _ = conn.Close() }()
	// The raw client pretends to accept large frames so the server-side
	// limit, not the client-side one, is what rejects the frame.
	if err := conn.SetMaxFrame(ipc.HardMaxFrame, ipc.HardMaxFrame); err != nil {
		t.Fatal(err)
	}
	hello := ipc.Hello{
		Protocol: ipc.ProtocolVersion, ClientVersion: "raw", ClientID: "cli",
		Token: token, MaxFrame: limit,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.WriteFrame(ctx, ipc.Frame{Type: ipc.TypeHello, Params: mustJSON(t, hello)}); err != nil {
		t.Fatalf("hello: %v", err)
	}
	welcome, err := conn.ReadFrame(ctx)
	if err != nil || welcome.Type != ipc.TypeWelcome || welcome.Error != nil {
		t.Fatalf("welcome = %+v, %v", welcome, err)
	}
	big, err := json.Marshal(map[string]string{"blob": string(make([]byte, 5<<20))})
	if err != nil {
		t.Fatal(err)
	}
	// The write may block until the server has read the header and closed;
	// run it in the background and observe the close on the read side.
	writeDone := make(chan error, 1)
	go func() {
		writeDone <- conn.WriteFrame(context.Background(), ipc.Frame{ID: "big", Type: ipc.TypeRequest, Method: "echo", Params: big})
	}()
	if _, err := conn.ReadFrame(ctx); !errors.Is(err, ipc.ErrClosed) {
		t.Fatalf("ReadFrame after oversize frame error = %v, want ErrClosed", err)
	}
	select {
	case err := <-writeDone:
		_ = err
	case <-ctx.Done():
		t.Fatal("oversize write did not return after server close")
	}
}

func readPIDFile(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ipc.PidFileName))
	if err != nil {
		t.Fatalf("reading pid file: %v", err)
	}
	return strings.TrimSpace(string(data))
}
