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
// exclusive flock on <dir>/daemon.lock; elsewhere it relies on exclusive
// creation of that file. The owning pid is written atomically to
// <dir>/daemon.pid. A second acquisition fails with ErrAlreadyRunning. A pid
// file naming a dead process is treated as stale and overwritten; one naming
// a live process that is not the caller is honoured even when the lock is
// free, because a live daemon that lost its lock must not be duplicated.
// The returned release function is idempotent.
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
	if pid, ok := readPID(pidPath); ok && pid != os.Getpid() && pidAlive(pid) {
		unlock()
		return nil, fmt.Errorf("%w: pid %d is recorded in %s and still running", ErrAlreadyRunning, pid, pidPath)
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
