package storage

import (
	"errors"
	"testing"
	"time"
)

func newApprovalRepo(t *testing.T) (*Store, *ApprovalRepo) {
	t.Helper()
	s := openMigrated(t)
	return s, NewApprovalRepo(s.db)
}

// pendingApproval returns a valid pending-request input for Enqueue.
func pendingApproval(requester, action, subject string) ApprovalRecord {
	return ApprovalRecord{
		Requester: requester,
		Action:    action,
		Subject:   subject,
		Reason:    "why",
		Scope:     ScopeOnce,
		PlanHash:  "plan-hash",
		ExpiresAt: time.Now().Add(time.Hour),
	}
}

func assertApprovalEqual(t *testing.T, got, want ApprovalRecord) {
	t.Helper()
	if got.ID != want.ID || got.Requester != want.Requester || got.Approver != want.Approver ||
		got.Action != want.Action || got.Subject != want.Subject || got.Reason != want.Reason ||
		got.Scope != want.Scope || got.PlanHash != want.PlanHash || got.Status != want.Status ||
		got.DecisionReason != want.DecisionReason {
		t.Errorf("approval record = %+v, want %+v", got, want)
	}
	if !got.CreatedAt.Equal(want.CreatedAt) {
		t.Errorf("CreatedAt = %v, want %v", got.CreatedAt, want.CreatedAt)
	}
	if !got.DecidedAt.Equal(want.DecidedAt) {
		t.Errorf("DecidedAt = %v, want %v", got.DecidedAt, want.DecidedAt)
	}
	if !got.ExpiresAt.Equal(want.ExpiresAt) {
		t.Errorf("ExpiresAt = %v, want %v", got.ExpiresAt, want.ExpiresAt)
	}
}

func TestApprovalApproveLifecycle(t *testing.T) {
	_, r := newApprovalRepo(t)
	ctx := testCtx()

	in := pendingApproval("codex", "ssh.exec", `{"cmd":"ls"}`)
	in.ID = "apr-1"
	rec, err := r.Enqueue(ctx, in)
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if rec.ID != "apr-1" {
		t.Errorf("Enqueue returned ID %q, want %q (given IDs are kept)", rec.ID, "apr-1")
	}
	if rec.Status != StatusPending {
		t.Errorf("Status after Enqueue = %q, want %q", rec.Status, StatusPending)
	}
	if rec.CreatedAt.IsZero() {
		t.Error("Enqueue left CreatedAt zero")
	}
	if rec.DecidedAt != (time.Time{}) {
		t.Errorf("DecidedAt after Enqueue = %v, want zero", rec.DecidedAt)
	}
	want := in
	want.ID = "apr-1"
	want.Status = StatusPending
	want.CreatedAt = rec.CreatedAt
	assertApprovalEqual(t, rec, want)

	pending, err := r.Pending(ctx)
	if err != nil {
		t.Fatalf("Pending: %v", err)
	}
	if len(pending) != 1 || pending[0].ID != "apr-1" {
		t.Fatalf("Pending() = %+v, want exactly apr-1", pending)
	}

	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	decided, err := r.Decide(ctx, "apr-1", "alice", true, "looks fine", at)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if decided.Status != StatusApproved {
		t.Errorf("Status after approval = %q, want %q", decided.Status, StatusApproved)
	}
	if decided.Approver != "alice" {
		t.Errorf("Approver = %q, want %q", decided.Approver, "alice")
	}
	if !decided.DecidedAt.Equal(at) {
		t.Errorf("DecidedAt = %v, want %v", decided.DecidedAt, at)
	}
	if decided.DecisionReason != "looks fine" {
		t.Errorf("DecisionReason = %q, want %q", decided.DecisionReason, "looks fine")
	}

	if pending, err = r.Pending(ctx); err != nil {
		t.Fatalf("Pending after decision: %v", err)
	} else if len(pending) != 0 {
		t.Errorf("Pending after decision = %+v, want empty", pending)
	}

	got, err := r.Get(ctx, "apr-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	assertApprovalEqual(t, got, decided)

	if _, err := r.Decide(ctx, "apr-1", "bob", true, "again", at); !errors.Is(err, ErrNotPending) {
		t.Errorf("Decide on a decided record error = %v, want ErrNotPending", err)
	}
}

func TestApprovalDeny(t *testing.T) {
	_, r := newApprovalRepo(t)
	ctx := testCtx()

	rec, err := r.Enqueue(ctx, pendingApproval("codex", "ssh.exec", `{"cmd":"rm"}`))
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	decided, err := r.Decide(ctx, rec.ID, "alice", false, "not on this host", at)
	if err != nil {
		t.Fatalf("Decide(deny): %v", err)
	}
	if decided.Status != StatusDenied {
		t.Errorf("Status after denial = %q, want %q", decided.Status, StatusDenied)
	}
	if decided.Approver != "alice" || !decided.DecidedAt.Equal(at) || decided.DecisionReason != "not on this host" {
		t.Errorf("denial metadata = %+v", decided)
	}
}

func TestApprovalSelfApprovalRejected(t *testing.T) {
	_, r := newApprovalRepo(t)
	ctx := testCtx()

	rec, err := r.Enqueue(ctx, pendingApproval("codex", "ssh.exec", `{"cmd":"rm"}`))
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	if _, err := r.Decide(ctx, rec.ID, "codex", true, "me", at); !errors.Is(err, ErrSelfApproval) {
		t.Errorf("Decide by the requester error = %v, want ErrSelfApproval", err)
	}
	got, err := r.Get(ctx, rec.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != StatusPending || got.Approver != "" {
		t.Errorf("record after rejected self-approval = %+v, want untouched pending record", got)
	}

	if _, err := r.Decide(ctx, rec.ID, "", true, "", at); !errors.Is(err, ErrInvalid) {
		t.Errorf("Decide with an empty approver error = %v, want ErrInvalid", err)
	}
}

func TestApprovalExpire(t *testing.T) {
	_, r := newApprovalRepo(t)
	ctx := testCtx()
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Minute)
	future := now.Add(time.Hour)

	enqueue := func(in ApprovalRecord) ApprovalRecord {
		t.Helper()
		rec, err := r.Enqueue(ctx, in)
		if err != nil {
			t.Fatalf("Enqueue %s: %v", in.Subject, err)
		}
		return rec
	}
	expiring := func(subject string, at time.Time) ApprovalRecord {
		in := pendingApproval("codex", "ssh.exec", subject)
		in.ExpiresAt = at
		return in
	}

	a := enqueue(expiring(`{"cmd":"a"}`, now))
	b := enqueue(expiring(`{"cmd":"b"}`, future))
	c := enqueue(expiring(`{"cmd":"c"}`, past))
	if _, err := r.Decide(ctx, c.ID, "alice", true, "ok", now); err != nil {
		t.Fatalf("Decide c: %v", err)
	}
	noExpiry := pendingApproval("codex", "ssh.read", `{"cmd":"d"}`)
	noExpiry.ExpiresAt = time.Time{}
	d := enqueue(noExpiry)

	n, err := r.Expire(ctx, now)
	if err != nil {
		t.Fatalf("Expire: %v", err)
	}
	if n != 1 {
		t.Errorf("Expire returned %d, want 1", n)
	}
	got, err := r.Get(ctx, a.ID)
	if err != nil {
		t.Fatalf("Get a: %v", err)
	}
	if got.Status != StatusExpired || !got.DecidedAt.Equal(now) || got.Approver != "" {
		t.Errorf("expired record = %+v, want status %q, DecidedAt %v, no approver", got, StatusExpired, now)
	}
	for _, keep := range []struct {
		id     string
		status string
	}{{b.ID, StatusPending}, {c.ID, StatusApproved}} {
		got, err := r.Get(ctx, keep.id)
		if err != nil {
			t.Fatalf("Get %s: %v", keep.id, err)
		}
		if got.Status != keep.status {
			t.Errorf("record %s status = %q, want %q", keep.id, got.Status, keep.status)
		}
	}

	if n, err = r.Expire(ctx, now); err != nil {
		t.Fatalf("second Expire: %v", err)
	}
	if n != 0 {
		t.Errorf("second Expire returned %d, want 0", n)
	}

	// A pending record without an expiry never expires; one with a future
	// expiry does once that time has passed.
	farFuture := now.Add(10 * 365 * 24 * time.Hour)
	if n, err = r.Expire(ctx, farFuture); err != nil {
		t.Fatalf("Expire(far future): %v", err)
	}
	if n != 1 {
		t.Errorf("Expire(far future) returned %d, want 1 (only the record with the future expiry)", n)
	}
	for id, want := range map[string]string{b.ID: StatusExpired, d.ID: StatusPending} {
		got, err := r.Get(ctx, id)
		if err != nil {
			t.Fatalf("Get %s: %v", id, err)
		}
		if got.Status != want {
			t.Errorf("record %s status = %q, want %q", id, got.Status, want)
		}
	}
}

func TestApprovalCancel(t *testing.T) {
	_, r := newApprovalRepo(t)
	ctx := testCtx()
	rec, err := r.Enqueue(ctx, pendingApproval("codex", "ssh.exec", `{"cmd":"rm"}`))
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	at := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

	cancelled, err := r.Cancel(ctx, rec.ID, at)
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if cancelled.Status != StatusCancelled || !cancelled.DecidedAt.Equal(at) {
		t.Errorf("cancelled record = %+v, want status %q and DecidedAt %v", cancelled, StatusCancelled, at)
	}
	if _, err := r.Cancel(ctx, rec.ID, at); !errors.Is(err, ErrNotPending) {
		t.Errorf("second Cancel error = %v, want ErrNotPending", err)
	}
	if _, err := r.Decide(ctx, rec.ID, "alice", true, "", at); !errors.Is(err, ErrNotPending) {
		t.Errorf("Decide on a cancelled record error = %v, want ErrNotPending", err)
	}
}

func TestApprovalDuplicateOpenRecord(t *testing.T) {
	_, r := newApprovalRepo(t)
	ctx := testCtx()
	const subject = `{"cmd":"rm -rf /tmp/build"}`
	first, err := r.Enqueue(ctx, pendingApproval("codex", "ssh.exec", subject))
	if err != nil {
		t.Fatalf("Enqueue first: %v", err)
	}

	tests := []struct {
		name string
		rec  ApprovalRecord
	}{
		{name: "same requester re-requests", rec: pendingApproval("codex", "ssh.exec", subject)},
		{name: "another requester requests the same action", rec: pendingApproval("claude", "ssh.exec", subject)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := r.Enqueue(ctx, tc.rec); !errors.Is(err, ErrDuplicate) {
				t.Errorf("Enqueue error = %v, want ErrDuplicate", err)
			}
		})
	}

	// A different subject, or the same subject once decided, is accepted.
	if _, err := r.Enqueue(ctx, pendingApproval("codex", "ssh.exec", `{"cmd":"ls"}`)); err != nil {
		t.Errorf("Enqueue with a different subject: %v", err)
	}
	if _, err := r.Decide(ctx, first.ID, "alice", true, "ok", time.Now()); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if _, err := r.Enqueue(ctx, pendingApproval("codex", "ssh.exec", subject)); err != nil {
		t.Errorf("Enqueue after the open record was decided: %v", err)
	}
}

func TestApprovalEnqueueValidatesAndNormalises(t *testing.T) {
	_, r := newApprovalRepo(t)
	ctx := testCtx()

	tests := []struct {
		name string
		mut  func(*ApprovalRecord)
	}{
		{name: "empty requester", mut: func(in *ApprovalRecord) { in.Requester = "" }},
		{name: "empty action", mut: func(in *ApprovalRecord) { in.Action = "" }},
		{name: "empty subject", mut: func(in *ApprovalRecord) { in.Subject = "" }},
		{name: "empty scope", mut: func(in *ApprovalRecord) { in.Scope = "" }},
		{name: "unknown scope", mut: func(in *ApprovalRecord) { in.Scope = "forever" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := pendingApproval("codex", "ssh.exec", `{"cmd":"ls"}`)
			tc.mut(&in)
			if _, err := r.Enqueue(ctx, in); !errors.Is(err, ErrInvalid) {
				t.Errorf("Enqueue error = %v, want ErrInvalid", err)
			}
		})
	}

	// Every scope the contract names is accepted.
	for _, scope := range []string{ScopeOnce, ScopeTask, ScopeSession, ScopeTime, ScopePlan, ScopeTemplate} {
		in := pendingApproval("codex", "ssh.exec", `{"cmd":"`+scope+`"}`)
		in.Scope = scope
		if _, err := r.Enqueue(ctx, in); err != nil {
			t.Errorf("Enqueue with scope %q: %v", scope, err)
		}
	}

	// A record arrives already marked decided: Enqueue queues it as pending and
	// discards any decision fields the caller supplied.
	in := pendingApproval("codex", "ssh.write", `{"cmd":"touch"}`)
	in.Status = StatusApproved
	in.Approver = "alice"
	in.DecidedAt = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	in.DecisionReason = "pre-decided"
	rec, err := r.Enqueue(ctx, in)
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if rec.Status != StatusPending || rec.Approver != "" || !rec.DecidedAt.IsZero() || rec.DecisionReason != "" {
		t.Errorf("Enqueue normalised to %+v, want a pending record without decision fields", rec)
	}
	if !idPattern.MatchString(rec.ID) {
		t.Errorf("generated ID %q does not look like 16 random bytes in hex", rec.ID)
	}
	stored, err := r.Get(ctx, rec.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	assertApprovalEqual(t, stored, rec)
}

func TestApprovalGetUnknown(t *testing.T) {
	_, r := newApprovalRepo(t)
	if _, err := r.Get(testCtx(), "apr-missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(unknown) error = %v, want ErrNotFound", err)
	}
	if _, err := r.Decide(testCtx(), "apr-missing", "alice", true, "", time.Now()); !errors.Is(err, ErrNotFound) {
		t.Errorf("Decide(unknown) error = %v, want ErrNotFound", err)
	}
	if _, err := r.Cancel(testCtx(), "apr-missing", time.Now()); !errors.Is(err, ErrNotFound) {
		t.Errorf("Cancel(unknown) error = %v, want ErrNotFound", err)
	}
}

func TestApprovalMarkUsedIsPersistentAndSingleUse(t *testing.T) {
	s, repo := newApprovalRepo(t)
	ctx := t.Context()
	rec, err := repo.Enqueue(ctx, pendingApproval("agent", "session.open", `{"target":"node"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.MarkUsed(ctx, rec.ID, time.Now()); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("pending approval marked used: %v", err)
	}
	if _, err := repo.Decide(ctx, rec.ID, "boss", true, "ok", time.Now()); err != nil {
		t.Fatal(err)
	}
	used := time.Now().Add(time.Minute).Truncate(time.Second)
	got, err := repo.MarkUsed(ctx, rec.ID, used)
	if err != nil {
		t.Fatal(err)
	}
	if got.UsedAt.IsZero() || !got.UsedAt.Equal(used) {
		t.Fatalf("UsedAt = %v, want %v", got.UsedAt, used)
	}
	// The usage survives a fresh repository on the same file.
	fresh := NewApprovalRepo(s.db)
	stored, err := fresh.Get(ctx, rec.ID)
	if err != nil || stored.UsedAt.IsZero() || !stored.UsedAt.Equal(used) {
		t.Fatalf("stored UsedAt = %v (%v), want %v", stored.UsedAt, err, used)
	}
	if _, err := fresh.MarkUsed(ctx, rec.ID, time.Now()); !errors.Is(err, ErrAlreadyUsed) {
		t.Fatalf("second use accepted: %v", err)
	}
}

func TestApprovalUpgradeFromV2(t *testing.T) {
	s := openStore(t)
	ctx := testCtx()
	if _, err := s.db.ExecContext(ctx, "CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	migrations, err := loadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations {
		if m.version <= 2 {
			if err := s.applyMigration(ctx, m); err != nil {
				t.Fatal(err)
			}
		}
	}
	r := NewApprovalRepo(s.db)
	used, err := r.Enqueue(ctx, pendingApproval("agent", "file.write", "target"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Decide(ctx, used.ID, "operator", true, "approved", time.Now()); err != nil {
		t.Fatal(err)
	}
	used, err = r.MarkUsed(ctx, used.ID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, used.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertApprovalEqual(t, got, used)
	if !got.UsedAt.Equal(used.UsedAt) {
		t.Fatalf("use time lost: %+v", got)
	}
	pending := pendingApproval("agent", "file.write", "target")
	if _, err := r.Enqueue(ctx, pending); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Enqueue(ctx, pending); err == nil {
		t.Error("lost unique pending index")
	}
}
