package app_test

import (
	"os"
	"path/filepath"
	"testing"

	"mssh/internal/app"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

func TestFileSessionCannotFallBack(t *testing.T) {
	f := newFixtureWithSFTP(t, "", "operations", false)
	a := openApp(t, f)
	ctx := t.Context()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	file := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(op string, err error) {
		t.Helper()
		if errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Errorf("%s: expected invalid target, got %v", op, err)
		}
	}
	for _, host := range []string{"", "localhost", "local"} {
		target := app.Target{Host: host, Session: "missing", Path: file}
		_, err := a.Files().Preview(ctx, who, app.FilePreviewRequest{Target: target, Mode: "head"})
		check("preview "+host, err)
	}
	_, err := a.Files().History(ctx, who, app.FileHistoryRequest{Target: app.Target{Host: "node", Session: " ", Path: file}})
	check("blank session", err)
	dest := app.Target{Session: "missing", Path: file + ".copy"}
	src := app.Target{Path: file}
	_, err = a.Files().TransferCopy(ctx, who, app.TransferCopyRequest{Source: src, Destination: dest, Async: true})
	check("async transfer", err)
	if len(a.TransferJobs("")) != 0 {
		t.Error("invalid job was queued")
	}
	dest.Path = file + ".moved"
	check("move", a.Files().Move(ctx, who, app.FileMoveRequest{From: src, To: dest}))
	if _, err := os.Stat(file); err != nil {
		t.Fatal("source changed")
	}
}
