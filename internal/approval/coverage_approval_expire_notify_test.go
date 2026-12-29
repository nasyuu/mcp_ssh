package approval

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestCoverageApprovalExpireNotifiesWaiterWhenListFails pins that a waiter is
// released after the expiry transition even when the follow-up listing fails.
func TestCoverageApprovalExpireNotifiesWaiterWhenListFails(t *testing.T) {
	s, fs, now := newFailingService(t)
	ctx := context.Background()
	it, err := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}", TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	waitDone := make(chan Item, 1)
	go func() {
		got, err := s.Wait(ctx, it.ID)
		if err != nil {
			t.Error(err)
		}
		waitDone <- got
	}()
	deadline := time.Now().Add(2 * time.Second)
	for waitSubscribers(s, it.ID) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("Wait did not subscribe")
		}
		time.Sleep(time.Millisecond)
	}
	*now = approvalBase.Add(2 * time.Minute)
	fs.listErr = errors.New("list failed")
	if n, err := s.Expire(ctx); err == nil || n != 1 || err.Error() != "list failed" {
		t.Fatalf("expire list error: %d %v", n, err)
	}
	select {
	case got := <-waitDone:
		if got.ID != it.ID || got.Status != StatusExpired {
			t.Fatalf("wait after expire: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Wait was not notified of expiry")
	}
}
