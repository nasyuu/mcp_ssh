//go:build unix

package logsource

import (
	"io/fs"
	"syscall"
)

// fileIdentity returns the device and inode of fi on Unix-like systems.
func fileIdentity(fi fs.FileInfo) (dev, ino uint64) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev), uint64(st.Ino)
	}
	return 0, 0
}
