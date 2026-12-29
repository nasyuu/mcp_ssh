package cli_test

import (
	"io"
	"strings"
	"testing"

	"mssh/internal/cli"
)

// TestSessionLayerTransferCommands verifies that the CLI keeps the verified
// switched-layer user on upload, download and relay requests (08.3f Q90).
func TestSessionLayerTransferCommands(t *testing.T) {
	b := &sessionFileBackend{}
	run := func(args ...string) error {
		root := cli.NewRootWithBackend(strings.NewReader(""), io.Discard, io.Discard, b)
		root.SetArgs(args)
		return root.Execute()
	}
	if err := run("upload", "/local/src", "node:/home/appuser/dst", "--session", "s1", "--user", "appuser", "--overwrite", "--async", "--resume", "--rate-limit", "1024", "--approval", "id"); err != nil {
		t.Fatal(err)
	}
	if b.copied.Destination.Session != "s1" || b.copied.Destination.User != "appuser" || b.copied.Destination.Path != "/home/appuser/dst" || !b.copied.Async || !b.copied.Resume || b.copied.RateLimit != 1024 || b.copied.ApprovalID != "id" {
		t.Fatalf("upload: %+v", b.copied)
	}
	if err := run("download", "node:/home/appuser/src", "/local/dst", "--session", "s1", "--user", "appuser", "--resume"); err != nil {
		t.Fatal(err)
	}
	if b.copied.Source.Session != "s1" || b.copied.Source.User != "appuser" || b.copied.Source.Path != "/home/appuser/src" || b.copied.Destination.Session != "" || !b.copied.Resume {
		t.Fatalf("download: %+v", b.copied)
	}
	if err := run("transfer", "copy", "node:/home/appuser/a", "sink:/home/appuser/b", "--source-session", "s1", "--destination-session", "s2", "--user", "appuser", "--async"); err != nil {
		t.Fatal(err)
	}
	if b.copied.Source.Session != "s1" || b.copied.Source.User != "appuser" || b.copied.Destination.Session != "s2" || b.copied.Destination.User != "appuser" || !b.copied.Async {
		t.Fatalf("copy: %+v", b.copied)
	}
	for _, args := range [][]string{
		{"upload", "/local/src", "node:/dst", "--session", "s1", "--user", "appuser", "--port", "22"},
		{"download", "node:/src", "/local/dst", "--session", "s1", "--user", "appuser", "--container", "c"},
		{"transfer", "copy", "node:/a", "sink:/b", "--source-session", "s1", "--user", "appuser", "--port", "2222"},
		{"upload", "/local/src", "node:/dst", "--session", " ", "--user", "appuser"},
		{"download", "local:/src", "/local/dst", "--session", "s1", "--user", "appuser"},
	} {
		if run(args...) == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}
