package transfer

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestManagerCompletesAndTracksDigest(t *testing.T) {
	m := NewManager()
	var updates int32
	m.OnUpdate = func(Job) { atomic.AddInt32(&updates, 1) }
	job, err := m.Submit(JobSpec{
		Kind:        "copy",
		Label:       "a→b",
		Source:      "/a",
		Destination: "/b",
		Resumable:   true,
		Run: func(ctx context.Context, progress func(int64, int64)) (Result, error) {
			progress(5, 10)
			progress(10, 10)
			return Result{Bytes: 10, SHA256: "deadbeef"}, nil
		},
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if job.ID == "" || !job.Resumable || !job.Pausable {
		t.Fatalf("unexpected initial job: %+v", job)
	}
	final, err := m.Wait(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if final.Status != StatusCompleted || final.Bytes != 10 || final.SHA256 != "deadbeef" {
		t.Fatalf("unexpected final job: %+v", final)
	}
	if final.Pausable || final.FinishedAt.IsZero() {
		t.Fatalf("terminal job should not be pausable: %+v", final)
	}
	if atomic.LoadInt32(&updates) < 2 {
		t.Fatalf("expected updates, got %d", updates)
	}
	if len(m.List(StatusCompleted)) != 1 || len(m.List(StatusFailed)) != 0 {
		t.Fatalf("list filter mismatch")
	}
	if _, err := m.Cancel(job.ID); err == nil {
		t.Fatalf("cancelling a completed job should fail")
	}
}

func TestManagerPauseResumeCancel(t *testing.T) {
	m := NewManager()
	started := make(chan struct{}, 2)
	job, err := m.Submit(JobSpec{
		Kind:      "copy",
		Resumable: true,
		Run: func(ctx context.Context, progress func(int64, int64)) (Result, error) {
			progress(4, 8)
			started <- struct{}{}
			<-ctx.Done()
			return Result{}, ctx.Err()
		},
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	<-started
	paused, err := m.Pause(job.ID)
	if err != nil {
		t.Fatalf("pause: %v", err)
	}
	if paused.Status != StatusPaused || paused.Bytes != 4 {
		t.Fatalf("unexpected paused job: %+v", paused)
	}
	if _, err := m.Resume(job.ID); err != nil {
		t.Fatalf("resume: %v", err)
	}
	<-started
	cancelled, err := m.Cancel(job.ID)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if cancelled.Status != StatusCancelled {
		t.Fatalf("unexpected cancelled job: %+v", cancelled)
	}
	if _, err := m.Get("missing"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("expected ErrJobNotFound, got %v", err)
	}
	if _, err := m.Pause("missing"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("expected ErrJobNotFound on pause, got %v", err)
	}
}

func TestManagerFailureRecordsError(t *testing.T) {
	m := NewManager()
	job, _ := m.Submit(JobSpec{Kind: "copy", Run: func(ctx context.Context, progress func(int64, int64)) (Result, error) {
		return Result{}, errors.New("disk full")
	}})
	final, err := m.Wait(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if final.Status != StatusFailed || final.Error != "disk full" {
		t.Fatalf("unexpected job: %+v", final)
	}
	if _, err := m.Resume(job.ID); err != nil {
		t.Fatalf("resume failed job: %v", err)
	}
	// It fails again immediately; wait for terminal state.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		j, _ := m.Get(job.ID)
		if j.Status == StatusFailed {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("job did not fail after resume")
}
