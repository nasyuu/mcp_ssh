//go:build windows

package ipc_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/ipc"
)

func endpoint(t *testing.T) string {
	t.Helper()
	return `\\.\pipe\mssh-test-` + fmt.Sprint(os.Getpid()) + "-" + fmt.Sprint(time.Now().UnixNano())
}

func removeLockFile(t *testing.T, dir string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, ipc.LockFileName)); err != nil && !os.IsNotExist(err) {
		t.Fatalf("removing lock file: %v", err)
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

func rawOversizeIsClosed(t *testing.T, _, _ string, _ int) {
	t.Skip("oversize-frame transport check is not exercised on Windows in the POC")
}
