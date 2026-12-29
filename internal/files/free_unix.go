//go:build !windows

package files

import "syscall"

// freeBytes reports the free bytes available on the filesystem at p.
func freeBytes(p string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(p, &st); err != nil {
		return 0, false
	}
	bsize := int64(st.Bsize)
	if bsize <= 0 {
		return 0, false
	}
	// BaVail is not available on every Unix; fall back to Bfree.
	return int64(st.Bfree) * bsize, true
}
