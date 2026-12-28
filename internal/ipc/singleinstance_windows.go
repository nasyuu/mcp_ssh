//go:build windows

package ipc

import (
	"errors"
	"syscall"
)

// errorInvalidParameter is the error OpenProcess reports for a pid that does
// not exist.
const errorInvalidParameter = syscall.Errno(87)

// stillActive is the exit code Windows reports for a running process.
const stillActive = 259

// pidAlive reports whether a process with the given pid exists and has not
// exited. Access denial is treated as alive because the process exists.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return !errors.Is(err, errorInvalidParameter)
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == stillActive
}
