package api

import (
	"testing"
	"time"

	"mssh/internal/transfer"
)

func TestUnifiedTransferTaskStatus(t *testing.T) {
	cases := []struct {
		job  transfer.JobStatus
		want string
	}{
		{transfer.StatusPending, "pending"},
		{transfer.StatusRunning, "running"},
		{transfer.StatusPaused, "paused"},
		{transfer.StatusCompleted, "succeeded"},
		{transfer.StatusFailed, "failed"},
		{transfer.StatusCancelled, "cancelled"},
		{transfer.JobStatus("future-state"), "unknown"},
		{transfer.JobStatus(""), "unknown"},
	}
	for _, tc := range cases {
		if got := unifiedTransferStatus(tc.job); got != tc.want {
			t.Errorf("unifiedTransferStatus(%q) = %q, want %q", tc.job, got, tc.want)
		}
	}
}

func TestTransferTaskInfoUnknownStatusAndProgressBounds(t *testing.T) {
	created := time.Unix(100, 0).UTC()
	started := created.Add(time.Second)
	info := transferTaskInfo(transfer.Job{
		ID:          "job-7",
		Kind:        "copy",
		Label:       "label",
		Source:      "a",
		Destination: "b",
		Status:      transfer.JobStatus("future-state"),
		Bytes:       120,
		Total:       100,
		CreatedAt:   created,
		StartedAt:   started,
		Resumable:   true,
		Pausable:    true,
		Error:       "boom",
	}, "tester")
	if info.Backend != "transfer" || info.Status != "unknown" || info.Client != "tester" || info.ID != "job-7" {
		t.Fatalf("info = %+v", info)
	}
	if info.RemoteState != "unknown" || info.Command != "copy" || info.Error != "boom" {
		t.Fatalf("info fields = %+v", info)
	}
	if info.StartedAt == nil || !info.StartedAt.Equal(started) || info.FinishedAt != nil {
		t.Fatalf("timestamps = started %v finished %v", info.StartedAt, info.FinishedAt)
	}
	if info.Progress == nil {
		t.Fatalf("missing progress")
	}
	p := info.Progress
	if p.Kind != "copy" || p.Label != "label" || p.Source != "a" || p.Destination != "b" {
		t.Fatalf("progress metadata = %+v", p)
	}
	if p.Percent != 100 {
		t.Fatalf("percent above total = %v, want clamped 100", p.Percent)
	}
	if !p.Resumable || !p.Pausable {
		t.Fatalf("capabilities = %+v", p)
	}
	zero := transferTaskInfo(transfer.Job{ID: "job-8", Status: transfer.StatusPending, Bytes: 5}, "tester")
	if zero.Progress.Percent != 0 || zero.Progress.Total != 0 {
		t.Fatalf("zero-total progress = %+v", zero.Progress)
	}
	if zero.FinishedAt != nil {
		t.Fatalf("pending job must not have a finish time")
	}
	half := transferTaskInfo(transfer.Job{ID: "job-9", Status: transfer.StatusRunning, Bytes: 50, Total: 200}, "tester")
	if half.Progress.Percent != 25 {
		t.Fatalf("percent = %v, want 25", half.Progress.Percent)
	}
	if got := transferTaskInfo(transfer.Job{ID: "job-10", Status: transfer.StatusCompleted}, "tester"); got.Status != "succeeded" {
		t.Fatalf("completed status = %q", got.Status)
	}
}
