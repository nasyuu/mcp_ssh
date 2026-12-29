//go:build !windows

package vault

import "runtime"

// newSystemBackend returns the secure-storage backend of this operating
// system, or nil when there is none.
func newSystemBackend(service string) KeychainBackend {
	switch runtime.GOOS {
	case "darwin":
		return &securityBackend{service: service, run: execRunner}
	case "linux":
		return &secretToolBackend{service: service, run: execRunner}
	}
	return nil
}
