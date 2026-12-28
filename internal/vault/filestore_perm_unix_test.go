//go:build !windows

package vault

import (
	"os"
	"testing"
)

// assertOwnerOnly checks the mode bits that keep the encrypted file and
// its directory readable by the owning user alone on POSIX systems.
func assertOwnerOnly(t *testing.T, what, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %o, want %o", what, got, want)
	}
}
