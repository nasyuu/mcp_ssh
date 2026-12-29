package app_test

import (
	"context"
	"testing"

	"mssh/internal/errcode"
)

func TestCoverageTransferJobLookupErrors(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	const missing = "no-such-job"
	if _, err := a.TransferJob(missing); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("get job = %v, want NOT_FOUND", err)
	}
	if _, err := a.PauseTransferJob(missing); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("pause job = %v, want NOT_FOUND", err)
	}
	if _, err := a.ResumeTransferJob(missing); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("resume job = %v, want NOT_FOUND", err)
	}
	if _, err := a.CancelTransferJob(missing); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("cancel job = %v, want NOT_FOUND", err)
	}
	if _, err := a.WaitTransferJob(ctx, missing); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("wait job = %v, want NOT_FOUND", err)
	}
}
