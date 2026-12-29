package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/approval"
	"mssh/internal/errcode"
	"mssh/internal/event"
	"mssh/internal/ipc"
	"mssh/internal/lease"
)

func TestCoverageAPIJournalAppendCapAndDropped(t *testing.T) {
	j := &eventJournal{}
	for i := 0; i < journalCap+5; i++ {
		j.append(event.Event{ID: fmt.Sprintf("e%d", i), Kind: event.Kind("test")})
	}
	j.mu.Lock()
	if len(j.entries) != journalCap {
		t.Fatalf("entries = %d, want %d", len(j.entries), journalCap)
	}
	if j.entries[0].seq != 6 || j.entries[len(j.entries)-1].seq != uint64(journalCap+5) {
		t.Fatalf("sequence range = %d..%d", j.entries[0].seq, j.entries[len(j.entries)-1].seq)
	}
	j.mu.Unlock()
	j.recordDropped(3)
	j.recordDropped(2)
	j.mu.Lock()
	if j.dropped != 5 {
		t.Fatalf("dropped = %d, want 5", j.dropped)
	}
	j.mu.Unlock()
}

func TestCoverageAPIJournalPage(t *testing.T) {
	j := &eventJournal{}
	empty, err := j.page("", 0)
	if err != nil {
		t.Fatalf("empty page: %v", err)
	}
	if empty.Events == nil || len(empty.Events) != 0 || empty.Cursor != "" || empty.Dropped != 0 {
		t.Fatalf("unexpected empty page: %+v", empty)
	}
	if _, err := j.page("not-a-number", 10); err == nil {
		t.Fatal("invalid cursor accepted")
	} else {
		var ce *errcode.Error
		if !errors.As(err, &ce) || ce.Code != errcode.CodeInvalidArgument {
			t.Fatalf("invalid cursor err = %v", err)
		}
	}

	j.append(event.Event{ID: "a", Payload: map[string]any{"k": "v"}})
	j.append(event.Event{ID: "b"})
	// Cursor beyond the journal next sequence clamps to the newest entry.
	beyond, err := j.page("99", 10)
	if err != nil {
		t.Fatalf("beyond page: %v", err)
	}
	if beyond.Cursor != "2" || len(beyond.Events) != 0 {
		t.Fatalf("beyond page = %+v", beyond)
	}
	first, err := j.page("", 10)
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(first.Events) != 2 || first.Events[0].Data == nil || first.Events[1].Data != nil {
		t.Fatalf("first page = %+v", first)
	}
	// Limit clamps to the maximum and stops early.
	big, err := j.page("", maxEventLimit+1)
	if err != nil {
		t.Fatalf("big page: %v", err)
	}
	if len(big.Events) != 2 {
		t.Fatalf("big page events = %d", len(big.Events))
	}

	// Gap between the requested cursor and the oldest retained entry is
	// reported as dropped events.
	gap := &eventJournal{
		next:    5,
		entries: []journalEntry{{seq: 5, ev: event.Event{ID: "g"}}},
		dropped: 1,
	}
	page, err := gap.page("2", 10)
	if err != nil {
		t.Fatalf("gap page: %v", err)
	}
	if page.Dropped != 3 || len(page.Events) != 1 || page.Cursor != "5" {
		t.Fatalf("gap page = %+v", page)
	}

	// Entries at or before the cursor are skipped; limit stops the loop.
	multi := &eventJournal{}
	for i := 0; i < 5; i++ {
		multi.append(event.Event{ID: fmt.Sprintf("m%d", i)})
	}
	multi.entries = append([]journalEntry{{seq: 1, ev: event.Event{ID: "old"}}}, multi.entries[1:]...)
	limited, err := multi.page("1", 1)
	if err != nil {
		t.Fatalf("limited page: %v", err)
	}
	if len(limited.Events) != 1 || limited.Events[0].ID != "m1" || limited.Cursor != "2" {
		t.Fatalf("limited page = %+v", limited)
	}
}

func TestCoverageAPIDecodeAndEventInfo(t *testing.T) {
	type sample struct {
		Name string `json:"name"`
	}
	if v, err := decode[sample](nil); err != nil || v.Name != "" {
		t.Fatalf("empty decode = %+v, %v", v, err)
	}
	if v, err := decode[sample](json.RawMessage("null")); err != nil || v.Name != "" {
		t.Fatalf("null decode = %+v, %v", v, err)
	}
	if _, err := decode[sample](json.RawMessage("[]")); err == nil {
		t.Fatal("array decode accepted")
	} else {
		var ie *ipc.Error
		if !errors.As(err, &ie) || ie.Code != ipc.CodeInvalidParams {
			t.Fatalf("array decode err = %v", err)
		}
	}
	if _, err := decode[sample](json.RawMessage(`{"name":"a","extra":1}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := decode[sample](json.RawMessage(`{"name":"a"} {"name":"b"}`)); err == nil {
		t.Fatal("trailing data accepted")
	} else {
		var ie *ipc.Error
		if !errors.As(err, &ie) || ie.Code != ipc.CodeInvalidParams || ie.Message != "invalid parameters: trailing data" {
			t.Fatalf("trailing decode err = %v", err)
		}
	}
	if _, err := decode[sample](json.RawMessage(`{"name":"ok"}`)); err != nil {
		t.Fatalf("valid decode failed: %v", err)
	}

	ev := eventInfo(event.Event{ID: "id", Stream: "s", Seq: 4, Time: time.Unix(10, 0), Kind: event.Kind("x"), Payload: map[string]any{}})
	if ev.Data != nil {
		t.Fatalf("empty payload Data = %#v, want nil", ev.Data)
	}
	if ev.ID != "id" || ev.Stream != "s" || ev.Seq != 4 || ev.Kind != "x" {
		t.Fatalf("event info = %+v", ev)
	}
	ev = eventInfo(event.Event{Payload: map[string]any{"a": 1}})
	if ev.Data["a"] != 1 {
		t.Fatalf("payload Data = %+v", ev.Data)
	}
}

func TestCoverageAPIToIPCError(t *testing.T) {
	if got := toIPCError(nil); got != nil {
		t.Fatalf("toIPCError(nil) = %v", got)
	}
	pass := &ipc.Error{Code: "E", Message: "m"}
	if got := toIPCError(fmt.Errorf("wrap: %w", pass)); got != pass {
		t.Fatalf("ipc.Error not passed through: %v", got)
	}
	approvalErr := &app.ApprovalRequiredError{ApprovalID: "ap1", Item: approval.Item{Action: "host.write"}}
	got := toIPCError(approvalErr)
	if ie, ok := got.(*ipc.Error); !ok || ie.Code != errcode.CodeApprovalRequired || ie.Message != "approval required: host.write" {
		t.Fatalf("approval error = %#v", got)
	} else if data, ok := ie.Data.(map[string]any); !ok || data["approval_id"] != "ap1" {
		t.Fatalf("approval error data = %#v", ie.Data)
	}

	cases := []struct {
		name    string
		err     error
		code    string
		message string
	}{
		{"message", &errcode.Error{Code: "MY_CODE", Message: "explicit"}, "MY_CODE", "explicit"},
		{"cause", &errcode.Error{Code: "MY_CODE", Cause: errors.New("cause text")}, "MY_CODE", "cause text"},
		{"code fallback", &errcode.Error{Code: "MY_CODE"}, "MY_CODE", "MY_CODE"},
		{"deadline", fmt.Errorf("outer: %w", context.DeadlineExceeded), ipc.CodeTimeout, "request timed out"},
		{"canceled", fmt.Errorf("outer: %w", context.Canceled), ipc.CodeCanceled, "request canceled"},
		{"generic", errors.New("boom"), ipc.CodeInternal, "internal error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := toIPCError(tc.err)
			var ie *ipc.Error
			if !errors.As(got, &ie) {
				t.Fatalf("error type = %T", got)
			}
			if ie.Code != tc.code || ie.Message != tc.message {
				t.Fatalf("got code=%q message=%q, want code=%q message=%q", ie.Code, ie.Message, tc.code, tc.message)
			}
		})
	}
	internal := toIPCError(errors.New("boom"))
	if ie, ok := internal.(*ipc.Error); !ok || !ie.Retryable {
		t.Fatalf("internal error = %#v, want retryable", internal)
	}

	nf := notFound("missing thing")
	var ce *errcode.Error
	if !errors.As(nf, &ce) || ce.Code != errcode.CodeNotFound || ce.Message != "missing thing" {
		t.Fatalf("notFound = %v", nf)
	}
}

func TestCoverageAPICloneTagsAndApprovalInfo(t *testing.T) {
	if got := cloneTags(nil); got != nil {
		t.Fatalf("cloneTags(nil) = %v", got)
	}
	if got := cloneTags(map[string]string{}); got != nil {
		t.Fatalf("cloneTags(empty) = %v", got)
	}
	original := map[string]string{"env": "prod"}
	cloned := cloneTags(original)
	if cloned["env"] != "prod" || len(cloned) != 1 {
		t.Fatalf("clone = %v", cloned)
	}
	original["env"] = "dev"
	if cloned["env"] != "prod" {
		t.Fatalf("clone aliases original: %v", cloned)
	}

	zero := approvalInfo(approval.Item{ID: "a", Action: "x"})
	if zero.DecidedAt != nil {
		t.Fatalf("zero DecidedAt pointer set: %v", zero.DecidedAt)
	}
	if zero.ID != "a" || zero.Action != "x" {
		t.Fatalf("approval info = %+v", zero)
	}
	decidedAt := time.Unix(123, 0).UTC()
	decided := approvalInfo(approval.Item{ID: "b", DecidedAt: decidedAt, Status: approval.StatusApproved, Scope: approval.ScopeOnce})
	if decided.DecidedAt == nil || !decided.DecidedAt.Equal(decidedAt) {
		t.Fatalf("DecidedAt = %v, want %v", decided.DecidedAt, decidedAt)
	}
	if decided.Status != string(approval.StatusApproved) || decided.Scope != string(approval.ScopeOnce) {
		t.Fatalf("approval info = %+v", decided)
	}
}

func TestCoverageAPITerminalHelpers(t *testing.T) {
	if !contains([]string{"a", "b"}, "b") || contains([]string{"a", "b"}, "c") || contains(nil, "a") {
		t.Fatal("contains returned wrong result")
	}
	if mapAccessError(nil) != nil {
		t.Fatal("mapAccessError(nil) != nil")
	}
	accessCases := []struct {
		name string
		err  error
		code string
		msg  string
	}{
		{"taken", fmt.Errorf("wrap: %w", lease.ErrTaken), errcode.CodePermissionDenied, "the control lease is held by another client"},
		{"not holder", lease.ErrNotHolder, errcode.CodePermissionDenied, "the control lease is held by another client"},
		{"stale", lease.ErrStale, errcode.CodeSessionTakenOver, "control lease is stale"},
		{"expired", lease.ErrExpired, errcode.CodeSessionTakenOver, "control lease expired"},
		{"released", lease.ErrReleased, errcode.CodeSessionTakenOver, "control lease expired"},
	}
	for _, tc := range accessCases {
		t.Run(tc.name, func(t *testing.T) {
			got := mapAccessError(tc.err)
			var ce *errcode.Error
			if !errors.As(got, &ce) || ce.Code != tc.code || ce.Message != tc.msg {
				t.Fatalf("mapAccessError = %#v", got)
			}
		})
	}
	ie := &ipc.Error{Code: "E", Message: "m"}
	if got := mapAccessError(ie); got != ie {
		t.Fatalf("ipc.Error not passed through: %v", got)
	}
	plain := errors.New("plain")
	if got := mapAccessError(plain); got != plain {
		t.Fatalf("plain error changed: %v", got)
	}

	f := &screenFeed{stop: make(chan struct{})}
	f.append(nil)
	if got := f.read(0, 0); got != nil {
		t.Fatalf("empty read = %q", got)
	}
	f.append([]byte("hello"))
	if got := f.read(0, 0); string(got) != "hello" {
		t.Fatalf("read all = %q", got)
	}
	if got := f.read(0, -1); string(got) != "hello" {
		t.Fatalf("default-size read = %q", got)
	}
	if got := f.read(100, 10); got != nil {
		t.Fatalf("clamped read = %q", got)
	}
	if got := f.read(f.cursor(), 10); got != nil {
		t.Fatalf("tail read = %q", got)
	}
	if got := f.read(0, 2); string(got) != "he" {
		t.Fatalf("limited read = %q", got)
	}
	if f.isClosed() {
		t.Fatal("fresh feed reported closed")
	}
	f.markClosed()
	if !f.isClosed() {
		t.Fatal("marked feed reported open")
	}
	f.append([]byte("ignored"))
	if got := f.read(0, 0); string(got) != "hello" {
		t.Fatalf("closed feed accepted data: %q", got)
	}
	f.close()
	f.close()

	ring := &screenFeed{stop: make(chan struct{})}
	big := make([]byte, screenRingCap+100)
	for i := range big {
		big[i] = byte(i)
	}
	ring.append(big)
	if ring.cursor() != uint64(len(big)) {
		t.Fatalf("cursor = %d, want %d", ring.cursor(), len(big))
	}
	ring.mu.Lock()
	ringLen := len(ring.buf)
	ring.mu.Unlock()
	if ringLen != screenRingCap {
		t.Fatalf("ring length = %d, want %d", ringLen, screenRingCap)
	}
	// Older bytes fell out of the ring: reading from the start skips to the
	// oldest retained byte rather than returning a short slice.
	if got := ring.read(0, 4); len(got) != 4 || got[0] != big[len(big)-screenRingCap] {
		t.Fatalf("ring read from start = %v", got)
	}
	// Reading beyond the end yields no data.
	if got := ring.read(ring.cursor()+5, 4); got != nil {
		t.Fatalf("ring read past end = %v", got)
	}
}
