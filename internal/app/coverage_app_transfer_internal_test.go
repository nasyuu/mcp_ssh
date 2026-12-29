package app

import (
	"context"
	"testing"

	"mssh/internal/errcode"
)

// TestCoverageTransferJobsUnavailable checks the defensive path used when an
// App has no async transfer manager yet (for example during partial startup).
func TestCoverageTransferJobsUnavailable(t *testing.T) {
	a := &App{}
	if jobs := a.TransferJobs(""); jobs != nil {
		t.Fatalf("jobs = %+v, want nil", jobs)
	}
	if _, err := a.TransferJob("x"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("get job = %v", err)
	}
	if _, err := a.PauseTransferJob("x"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("pause job = %v", err)
	}
	if _, err := a.ResumeTransferJob("x"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("resume job = %v", err)
	}
	if _, err := a.CancelTransferJob("x"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("cancel job = %v", err)
	}
	if _, err := a.WaitTransferJob(context.Background(), "x"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("wait job = %v", err)
	}
}
