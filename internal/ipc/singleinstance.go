package ipc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Lock file names created inside the instance directory.
const (
	LockFileName = "daemon.lock"
	PidFileName  = "daemon.pid"
)

// AcquireSingleInstance claims the daemon lock for dir. On unix it takes an
// exclusive flock on <dir>/daemon.lock; on Windows it takes an exclusive
// LockFileEx on the same file; on other platforms it relies on exclusive
// creation of the file. The lock is the single source of truth: the kernel
// drops it when the holder exits, so a crashed daemon never blocks a
// restart. The owning pid is written atomically to <dir>/daemon.pid for
// diagnostics and is always rewritten on acquisition. It is deliberately
// not consulted before taking the lock: pids are reused, so a pid file left
// by a crashed daemon can name an unrelated live process, and refusing to
// start on that basis would block the daemon until someone edits the file
// by hand. The trade-off is that a live daemon whose lock file was deleted
// underneath it can be duplicated. A second acquisition fails with
// ErrAlreadyRunning. The returned release function is idempotent.
func AcquireSingleInstance(dir string) (release func(), err error) {
	if dir == "" {
		return nil, errors.New("ipc: instance directory is required")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("ipc: creating instance directory: %w", err)
	}
	lockPath := filepath.Join(dir, LockFileName)
	pidPath := filepath.Join(dir, PidFileName)

	unlock, err := acquireLock(lockPath, pidPath)
	if err != nil {
		return nil, err
	}
	if err := writePID(pidPath); err != nil {
		unlock()
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			unlock()
			removePIDIfOurs(pidPath)
		})
	}, nil
}

// readPID returns the pid recorded in path, if any.
func readPID(path string) (int, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

// writePID stores the current pid in path via a temporary file and rename so
// readers never observe a partial value.
func writePID(path string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), PidFileName+".tmp-*")
	if err != nil {
		return fmt.Errorf("ipc: writing pid file: %w", err)
	}
	name := tmp.Name()
	if _, err := fmt.Fprintf(tmp, "%d\n", os.Getpid()); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return fmt.Errorf("ipc: writing pid file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("ipc: writing pid file: %w", err)
	}
	if err := os.Chmod(name, 0o600); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("ipc: writing pid file: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("ipc: writing pid file: %w", err)
	}
	return nil
}

// removePIDIfOurs deletes path when it records the current pid.
func removePIDIfOurs(path string) {
	if pid, ok := readPID(path); ok && pid == os.Getpid() {
		_ = os.Remove(path)
	}
}
