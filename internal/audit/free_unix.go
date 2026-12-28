//go:build !windows

package audit

import "syscall"

// freeBytes returns the space available to an unprivileged user on the
// filesystem holding path, or -1 when it cannot be determined.
func freeBytes(path string) int64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return -1
	}
	// The field types differ between Unix platforms (uint64 Bavail, uint32
	// Bsize on Darwin, int64 Bsize on Linux).
	free := toUint64(st.Bavail) * toUint64(st.Bsize)
	if free > 1<<62 {
		return 1 << 62
	}
	return int64(free)
}

func toUint64[T ~int32 | ~uint32 | ~int64 | ~uint64](v T) uint64 {
	return uint64(v)
}
