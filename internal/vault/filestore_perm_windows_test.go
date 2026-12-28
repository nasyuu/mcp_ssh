//go:build windows

package vault

import (
	"os"
	"testing"
)

// assertOwnerOnly cannot check the POSIX expectation on Windows:
// os.FileMode carries only the read-only attribute there, and access is
// governed by the ACL of the user profile that owns %APPDATA%. The one
// portable requirement is that the store stays writable so it can be
// re-saved; the 0600/0700 guarantees are NOT VERIFIED on this platform.
func assertOwnerOnly(t *testing.T, what, path string, _ os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o200 == 0 {
		t.Errorf("%s is read-only", what)
	}
}
