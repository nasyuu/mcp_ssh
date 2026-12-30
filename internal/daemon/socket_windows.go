//go:build windows

package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
)

// SocketPath returns a deterministic, backslash-free Windows named pipe name
// scoped to the data directory (REL-2). ipc.pipeNameFor adds the per-user SID
// prefix and protected DACL.
func SocketPath(dataDir string) string {
	norm := strings.ToLower(filepath.Clean(dataDir))
	sum := sha256.Sum256([]byte(norm))
	return "d-" + hex.EncodeToString(sum[:8])
}
