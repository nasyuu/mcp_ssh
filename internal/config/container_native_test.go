package config

import (
	"strings"
	"testing"
)

// TestContainerNativeSocketSetting verifies the opt-in local container native
// API socket (Q100, Q140): it is empty by default and, when set, must be an
// absolute path. It is configuration only; no socket is probed at load time.
func TestContainerNativeSocketSetting(t *testing.T) {
	def, err := LoadBytes([]byte("version: 1\n"), "user")
	if err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if def.Container.NativeSocket != "" {
		t.Fatalf("native_socket must be opt-in, got %q", def.Container.NativeSocket)
	}

	cfg, err := LoadBytes([]byte("version: 1\ncontainer:\n  native_socket: /run/docker.sock\n"), "user")
	if err != nil {
		t.Fatalf("load native socket: %v", err)
	}
	if cfg.Container.NativeSocket != "/run/docker.sock" {
		t.Fatalf("native_socket = %q", cfg.Container.NativeSocket)
	}

	for _, bad := range []string{"docker.sock", "./docker.sock", "../docker.sock"} {
		_, err := LoadBytes([]byte("version: 1\ncontainer:\n  native_socket: "+bad+"\n"), "user")
		if err == nil || !strings.Contains(err.Error(), "container.native_socket") {
			t.Fatalf("relative socket %q should be rejected with a field error, got %v", bad, err)
		}
	}

	if _, err := LoadBytes([]byte("version: 1\ncontainer:\n  native_socket: /run/docker.sock\n  unknown_key: 1\n"), "user"); err == nil {
		t.Fatal("unknown container settings key must be rejected")
	}
}
