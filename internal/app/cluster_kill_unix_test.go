//go:build unix

package app_test

import "syscall"

func killSignal0(pid int) error {
	return syscall.Kill(pid, 0)
}
