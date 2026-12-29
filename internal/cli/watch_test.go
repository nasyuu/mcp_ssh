package cli_test

import (
	"context"
	"io"
	"strings"
	"testing"

	"mssh/internal/cli"
	"mssh/internal/wire"
)

type watchRecorder struct {
	wire.Backend
	last wire.LogWatchRequest
}

func (b *watchRecorder) LogWatch(_ context.Context, r wire.LogWatchRequest) (*wire.LogWatchResult, error) {
	b.last = r
	return &wire.LogWatchResult{}, nil
}

func TestWatchCommands(t *testing.T) {
	for _, tc := range []struct{ args, action, name string }{
		{"status w-1", "stats", ""},
		{"checkpoint w-1 --checkpoint before", "save_checkpoint", "before"},
		{"load_checkpoint w-1 --checkpoint before", "load_checkpoint", "before"},
		{"events w-1 --since-seq 42 --limit 8", "events", ""},
		{"checkpoint w-1 --checkpoint ../bad", "", ""},
	} {
		t.Run(tc.args, func(t *testing.T) {
			b := new(watchRecorder)
			root := cli.NewRootWithBackend(strings.NewReader(""), io.Discard, io.Discard, b)
			root.SetArgs(append([]string{"log", "watch"}, strings.Fields(tc.args)...))
			err := root.Execute()
			if tc.action == "" {
				if err == nil || b.last.Action != "" {
					t.Fatal("invalid checkpoint forwarded")
				}
				return
			}
			if err != nil || b.last.Action != tc.action || b.last.Watch != "w-1" || b.last.Checkpoint != tc.name {
				t.Fatalf("action=%s checkpoint=%s err=%v", b.last.Action, b.last.Checkpoint, err)
			}
			if tc.action == "events" && (b.last.SinceSeq != 42 || b.last.Limit != 8) {
				t.Fatalf("cursor or limit missing: %+v", b.last)
			}
		})
	}
}
