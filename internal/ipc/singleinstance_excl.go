//go:build !unix && !windows

package ipc

import (
	"errors"
	"fmt"
	"os"
)

// acquireLock claims lockPath by creating it exclusively; this platform has
// neither flock nor LockFileEx. A leftover lock file is stale when the pid
// recorded beside it is dead, in which case it is replaced.
func acquireLock(lockPath, pidPath string) (func(), error) {
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		return func() {
			f.Close()
			os.Remove(lockPath)
		}, nil
	}
	if !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("ipc: creating lock file: %w", err)
	}
	if pid, ok := readPID(pidPath); !ok || !pidAlive(pid) {
		if err := os.Remove(lockPath); err == nil {
			return acquireLock(lockPath, pidPath)
		}
	}
	return nil, fmt.Errorf("%w: %s exists", ErrAlreadyRunning, lockPath)
}
