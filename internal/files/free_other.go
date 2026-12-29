//go:build windows

package files

// freeBytes is unavailable on this platform.
func freeBytes(p string) (int64, bool) { return 0, false }
