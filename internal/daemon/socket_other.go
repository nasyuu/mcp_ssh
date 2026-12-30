//go:build !windows

package daemon

import "path/filepath"

// SocketPath returns the IPC endpoint inside a data directory.
func SocketPath(dataDir string) string { return filepath.Join(dataDir, "run", "mssh.sock") }
