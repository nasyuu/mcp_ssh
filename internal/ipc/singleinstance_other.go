//go:build !windows && !unix

package ipc

// pidAlive cannot be answered portably on this platform; a recorded pid is
// assumed alive so a stale lock file is never replaced unsafely.
func pidAlive(pid int) bool { return pid > 0 }
