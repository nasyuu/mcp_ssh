//go:build !unix

package logsource

import "io/fs"

// fileIdentity has no portable inode identity outside Unix.
func fileIdentity(fi fs.FileInfo) (dev, ino uint64) { return 0, 0 }
