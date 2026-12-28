//go:build unix

package logx

import (
	"fmt"
	"os"
	"syscall"
)

// fileIdentity returns "dev:inode" for the file described by fi. Appends keep
// the identity; renaming the file and creating a new one at the same path
// changes it.
func fileIdentity(_ string, fi os.FileInfo) string {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	}
	return ""
}
