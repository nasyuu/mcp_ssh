//go:build windows

package ipc

import (
	"errors"
	"fmt"
	"os"
	"sync"

	"golang.org/x/sys/windows"
)

// acquireLock takes an exclusive LockFileEx on the first byte of lockPath
// and fails immediately when another process holds it. The lock belongs to
// the file handle, so the kernel drops it when the holder exits and a crash
// leaves nothing behind; the file itself is never removed, which rules out
// the create/remove race of an O_EXCL scheme. pidPath is not needed.
func acquireLock(lockPath, _ string) (func(), error) {
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("ipc: opening lock file: %w", err)
	}
	ol := new(windows.Overlapped)
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	if err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, ol); err != nil {
		_ = f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, fmt.Errorf("%w: %s is locked by another process", ErrAlreadyRunning, lockPath)
		}
		return nil, fmt.Errorf("ipc: locking %s: %w", lockPath, err)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
			_ = f.Close()
		})
	}, nil
}
