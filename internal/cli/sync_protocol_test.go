package cli_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/cli"
	"mssh/internal/mirror"
	"mssh/internal/wire"
)

type syncProtocolBackend struct {
	wire.Backend
	req      wire.SyncRequest
	executed wire.SyncPlan
}

func (b *syncProtocolBackend) SyncCompare(_ context.Context, r wire.SyncRequest) ([]mirror.Change, error) {
	b.req = r
	return []mirror.Change{{Path: "a.txt", Kind: mirror.KindAdd, Size: 1}}, nil
}
func (b *syncProtocolBackend) SyncApply(_ context.Context, r wire.SyncRequest) (*mirror.Summary, error) {
	b.req = r
	return &mirror.Summary{Changes: []mirror.Change{{Path: "a.txt", Kind: mirror.KindAdd, Size: 1}}, Copied: 1, Bytes: 1}, nil
}
func (b *syncProtocolBackend) SyncPreview(_ context.Context, r wire.SyncRequest) (*wire.SyncPlan, error) {
	b.req = r
	return &wire.SyncPlan{Source: r.Source, Destination: r.Destination, Protocol: r.Protocol, Changes: []mirror.Change{{Path: "a.txt", Kind: mirror.KindAdd, Size: 1}}}, nil
}
func (b *syncProtocolBackend) SyncExecute(_ context.Context, plan wire.SyncPlan) (*mirror.Summary, error) {
	b.executed = plan
	return &mirror.Summary{Copied: 1}, nil
}

func TestSyncProtocolFlagPlumbing(t *testing.T) {
	b := &syncProtocolBackend{}
	run := func(args ...string) error {
		root := cli.NewRootWithBackend(strings.NewReader(""), io.Discard, io.Discard, b)
		root.SetArgs(args)
		return root.Execute()
	}
	for _, sub := range []string{"compare", "apply"} {
		if err := run("sync", sub, "node:/src", "node:/dst", "--protocol", "rsync", "--include", "*.txt"); err != nil {
			t.Fatalf("sync %s: %v", sub, err)
		}
		if b.req.Protocol != "rsync" || b.req.Source.Host != "node" || b.req.Destination.Path != "/dst" {
			t.Fatalf("sync %s request = %+v", sub, b.req)
		}
	}
	if err := run("sync", "preview", "node:/src", "node:/dst", "--protocol", "rsync"); err != nil {
		t.Fatalf("sync preview: %v", err)
	}
	if b.req.Protocol != "rsync" {
		t.Fatalf("sync preview request = %+v", b.req)
	}
	plan := wire.SyncPlan{
		Source: wire.FileTarget{Host: "node", Path: "/src"}, Destination: wire.FileTarget{Host: "node", Path: "/dst"},
		Protocol: "rsync", Changes: []mirror.Change{{Path: "a.txt", Kind: mirror.KindAdd, Size: 1}},
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run("sync", "execute", "--plan", "@"+file); err != nil {
		t.Fatalf("sync execute: %v", err)
	}
	if b.executed.Protocol != "rsync" || len(b.executed.Changes) != 1 {
		t.Fatalf("sync execute plan = %+v", b.executed)
	}
}
