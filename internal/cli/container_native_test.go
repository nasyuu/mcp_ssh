package cli_test

import (
	"testing"
)

// TestContainerCLITransportFlag proves --transport reaches the backend request
// on the read-only container, image and compose commands and defaults to the
// CLI path when omitted (Q100).
func TestContainerCLITransportFlag(t *testing.T) {
	f := &containerShellFake{}
	for _, tc := range []struct {
		args   []string
		action string
	}{
		{[]string{"container", "probe", "--transport", "native"}, "probe"},
		{[]string{"container", "list", "--transport", "native"}, "containers.list"},
		{[]string{"container", "inspect", "web", "--transport", "native"}, "container.inspect"},
		{[]string{"container", "logs", "web", "--transport", "native"}, "container.logs"},
		{[]string{"container", "networks", "--transport", "native"}, "networks.list"},
		{[]string{"container", "images", "list", "--transport", "native"}, "images.list"},
		{[]string{"container", "images", "inspect", "nginx:1.25", "--transport", "native"}, "image.inspect"},
		{[]string{"container", "images", "history", "nginx:1.25", "--transport", "native"}, "image.history"},
		{[]string{"container", "compose", "list", "--transport", "native"}, "compose.list"},
	} {
		_ = runContainerCLI(t, f, tc.args...)
		if f.last.Action != tc.action || f.last.Transport != "native" {
			t.Fatalf("%v: request = %+v", tc.args, f.last)
		}
	}
	_ = runContainerCLI(t, f, "container", "list")
	if f.last.Action != "containers.list" || f.last.Transport != "" {
		t.Fatalf("default transport request = %+v", f.last)
	}
	_ = runContainerCLI(t, f, "container", "list", "--transport", "cli")
	if f.last.Transport != "cli" {
		t.Fatalf("explicit cli transport request = %+v", f.last)
	}
}
