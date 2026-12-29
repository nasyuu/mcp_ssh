package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"mssh/internal/approval"
	"mssh/internal/changeplan"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/login"
	"mssh/internal/mirror"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/vault"
)

func TestCoverageLayerPlanFilesystem(t *testing.T) {
	ctx := context.Background()
	meta := session.LayerFileMeta{Exists: true, Mode: 0o640, Size: 4}
	m := newLayerPlanFS("/etc/app.conf", meta, []byte("base"))
	entry, err := m.Stat(ctx, "/etc/app.conf", false)
	if err != nil || entry.Kind != files.KindFile || entry.Size != 4 || entry.Mode != "0640" || entry.ModeBits != 0o640 || entry.Name != "app.conf" {
		t.Fatalf("stat = %+v, %v", entry, err)
	}
	if _, err := m.Stat(ctx, "/missing", false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat missing = %v", err)
	}
	rc, err := m.OpenRead(ctx, "/etc/app.conf")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(data) != "base" {
		t.Fatalf("read = %q", data)
	}
	if _, err := m.OpenRead(ctx, "/missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("open missing = %v", err)
	}
	// Append keeps existing content and the original mode.
	n, err := m.Write(ctx, "/etc/app.conf", bytes.NewReader([]byte("+more")), files.WriteOptions{Append: true})
	if err != nil || n != 9 {
		t.Fatalf("append = %d, %v", n, err)
	}
	if got, err := m.Stat(ctx, "/etc/app.conf", false); err != nil || got.Size != 9 || got.ModeBits != 0o640 {
		t.Fatalf("after append = %+v, %v", got, err)
	}
	// An explicit mode overrides the existing mode; new files default to 0644.
	if _, err := m.Write(ctx, "/etc/app.conf", bytes.NewReader([]byte("new")), files.WriteOptions{Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Stat(ctx, "/etc/app.conf", false); got.ModeBits != 0o600 {
		t.Fatalf("explicit mode = %o", got.ModeBits)
	}
	if _, err := m.Write(ctx, "/etc/new.conf", bytes.NewReader([]byte("fresh")), files.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Stat(ctx, "/etc/new.conf", false); got.ModeBits != 0o644 {
		t.Fatalf("default mode = %o", got.ModeBits)
	}
	if entries, err := m.ReadDir(ctx, "/etc"); err != nil || entries != nil {
		t.Fatalf("readdir = %v, %v", entries, err)
	}
	if err := m.Mkdir(ctx, "/etc/dir", true, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.Rename(ctx, "/missing", "/x"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rename missing = %v", err)
	}
	if err := m.Rename(ctx, "/etc/new.conf", "/etc/moved.conf"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Stat(ctx, "/etc/new.conf", false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old name still exists: %v", err)
	}
	if _, err := m.Stat(ctx, "/etc/moved.conf", false); err != nil {
		t.Fatalf("moved name missing: %v", err)
	}
	if err := m.Remove(ctx, "/etc/moved.conf", false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Stat(ctx, "/etc/moved.conf", false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed file still exists: %v", err)
	}
	if err := m.Symlink(ctx, "/a", "/b"); !errors.Is(err, files.ErrNotAuthorized) {
		t.Fatalf("symlink = %v", err)
	}
	if _, err := m.Readlink(ctx, "/a"); !errors.Is(err, files.ErrNotAuthorized) {
		t.Fatalf("readlink = %v", err)
	}
	if err := m.Chmod(ctx, "/missing", 0o600); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("chmod missing = %v", err)
	}
	if err := m.Chmod(ctx, "/etc/app.conf", 0o640); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.Stat(ctx, "/etc/app.conf", false); got.ModeBits != 0o640 {
		t.Fatalf("chmod mode = %o", got.ModeBits)
	}
	now := time.Now()
	if err := m.Chtimes(ctx, "/etc/app.conf", now, now); err != nil {
		t.Fatal(err)
	}
	if real, err := m.RealPath(ctx, "/etc/app.conf"); err != nil || real != "/etc/app.conf" {
		t.Fatalf("realpath = %q, %v", real, err)
	}
	if size, err := m.Free(ctx, "/etc"); err != nil || size != -1 {
		t.Fatalf("free = %d, %v", size, err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	// A non-existent original creates an empty plan filesystem.
	empty := newLayerPlanFS("/x", session.LayerFileMeta{}, nil)
	if _, err := empty.Stat(ctx, "/x", false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("new file should not exist in plan = %v", err)
	}
	// Plan binding hashes are stable and change with the bound content.
	b := layerPlanBinding{Session: "s", Host: "h", User: "u", Layer: "su", Op: "edit", Path: "/p", Before: "a", After: "b", Mode: 0o644, Create: true}
	h := b.hash()
	if h == "" || h != b.hash() {
		t.Fatal("binding hash must be stable")
	}
	b.After = "c"
	if b.hash() == (layerPlanBinding{Session: "s", Host: "h", User: "u", Layer: "su", Op: "edit", Path: "/p", Before: "a", After: "b", Mode: 0o644, Create: true}).hash() {
		t.Fatal("binding hash did not change with content")
	}
}

func TestCoverageSessionHelpers(t *testing.T) {
	ctx := context.Background()
	client := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	bctx := WithClient(ctx, client)
	got, ok := ClientFromContext(bctx)
	if !ok || got.Name != "tester" {
		t.Fatalf("client from context = %+v, %v", got, ok)
	}
	if _, ok := ClientFromContext(ctx); ok {
		t.Fatal("plain context must not carry a client")
	}
	if spec, err := NormalizeSpec("  node-a  "); err != nil || spec != "node-a" {
		t.Fatalf("normalize = %q, %v", spec, err)
	}
	if _, err := NormalizeSpec("   "); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("empty spec = %v", err)
	}

	cases := []struct {
		err  error
		code string
	}{
		{login.ErrVerificationFailed, errcode.CodeAuthFailed},
		{login.ErrManualRequired, errcode.CodeHumanRequired},
		{login.ErrCancelled, errcode.CodeUnavailable},
		{login.ErrFailCondition, errcode.CodeConnectionFailed},
		{login.ErrPrivilegeDenied, errcode.CodePermissionDenied},
		{login.ErrStepFailed, errcode.CodeConnectionFailed},
		{vault.ErrLocked, errcode.CodeCredentialLocked},
		{vault.ErrWrongPassphrase, errcode.CodeCredentialLocked},
		{cred.ErrLockedIdle, errcode.CodeCredentialLocked},
		{cred.ErrUnattended, errcode.CodeCredentialLocked},
	}
	for _, tc := range cases {
		if err := classifyLoginError(tc.err); errcode.Code(err) != tc.code {
			t.Errorf("classifyLoginError(%v) = %v, want %s", tc.err, err, tc.code)
		}
		if err := classifyLoginError(os.ErrPermission); errcode.Code(err) != "" {
			t.Errorf("plain error should pass through, got %v", err)
		}
	}
}

func TestCoverageAuthorizeHelpers(t *testing.T) {
	subject := Subject{Action: "file.write", Target: "/x", User: "root", Detail: map[string]string{"operation": "edit"}}
	if enc := subject.Encode(); !strings.Contains(enc, "file.write") || !strings.Contains(enc, "/x") {
		t.Fatalf("subject encode = %q", enc)
	}
	ape := &ApprovalRequiredError{ApprovalID: "appr-1", Item: approval.Item{Action: "file.write"}}
	if !strings.Contains(ape.Error(), "appr-1") || errcode.Code(ape) != errcode.CodeApprovalRequired {
		t.Fatalf("approval required error = %v (code %s)", ape, errcode.Code(ape))
	}
	cases := []struct {
		err error
	}{
		{approval.ErrNotFound}, {approval.ErrNotApproved}, {approval.ErrExpired},
		{approval.ErrAlreadyUsed}, {approval.ErrPlanChanged},
	}
	for _, tc := range cases {
		if err := classifyApprovalErr(tc.err); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Errorf("classifyApprovalErr(%v) = %v", tc.err, err)
		}
	}
	plain := errors.New("plain")
	if classifyApprovalErr(plain) != plain {
		t.Fatal("plain approval error must pass through")
	}

	req := policy.Request{Action: "file.read", Client: policy.ClientInfo{Kind: "cli", Name: "tester"}}
	other := req
	other.Client.Name = "other"
	gctx := GrantContext(context.Background(), req, Subject{Target: "/x"})
	if !granted(gctx, req, "/x") || granted(gctx, req, "/y") || granted(gctx, other, "/x") || granted(context.Background(), req, "/x") {
		t.Fatal("grant matching is wrong")
	}
	pctx := PlanGrantContext(context.Background(), req.Client)
	if !planGranted(pctx, req) || planGranted(pctx, other) || planGranted(context.Background(), req) {
		t.Fatal("plan grant matching is wrong")
	}
	if planGranted(PlanGrantContext(context.Background(), policy.ClientInfo{}), req) {
		t.Fatal("empty client name must not grant")
	}
	if actor := actorOf(req.Client); actor.ClientID != "tester" || actor.ClientKind != "cli" {
		t.Fatalf("actor = %+v", actor)
	}
	a := localApp(t)
	hosts, engine := a.InventoryPolicy()
	if hosts == nil || engine == nil {
		t.Fatalf("inventory policy = %v, %v", hosts, engine)
	}
}

func TestCoveragePlanHelpers(t *testing.T) {
	cases := []struct {
		err  error
		code string
	}{
		{changeplan.ErrNotFound, errcode.CodePlanNotFound},
		{changeplan.ErrExpired, errcode.CodePlanExpired},
		{changeplan.ErrConflict, errcode.CodePlanConflict},
		{changeplan.ErrTerminal, errcode.CodePlanConflict},
		{changeplan.ErrInvalid, errcode.CodeInvalidArgument},
	}
	for _, tc := range cases {
		if err := planErr(tc.err); errcode.Code(err) != tc.code {
			t.Errorf("planErr(%v) = %v, want %s", tc.err, err, tc.code)
		}
	}
	plain := errors.New("plain")
	if planErr(plain) != plain {
		t.Fatal("plain plan error must pass through")
	}
	if (&App{}).revision() != "" {
		t.Fatal("revision without snapshot must be empty")
	}
	if targetLabel(Target{Path: "/a"}) != "/a" || targetLabel(Target{Host: "node", Path: "/a"}) != "node:/a" {
		t.Fatal("target label mismatch")
	}

	stored := map[string][]byte{}
	store := &planStore{
		prefix: "plan/",
		put: func(_ context.Context, key string, value []byte) error {
			stored[key] = append([]byte(nil), value...)
			return nil
		},
		list: func(_ context.Context, _ string) (map[string][]byte, error) { return stored, nil },
	}
	p, err := store.Load(context.Background())
	if err != nil || len(p) != 0 {
		t.Fatalf("empty load = %+v, %v", p, err)
	}
	plan := changeplan.Plan{ID: "p1", Kind: PlanKindSync}
	if err := store.Save(context.Background(), plan); err != nil {
		t.Fatal(err)
	}
	if _, ok := stored["plan/p1"]; !ok {
		t.Fatalf("saved keys = %v", stored)
	}
	loaded, err := store.Load(context.Background())
	if err != nil || len(loaded) != 1 || loaded[0].ID != "p1" {
		t.Fatalf("load = %+v, %v", loaded, err)
	}
	stored["plan/bad"] = []byte("{not json")
	if _, err := store.Load(context.Background()); err == nil || !strings.Contains(err.Error(), "decode stored change plan") {
		t.Fatalf("malformed load = %v", err)
	}
	boom := errors.New("list unavailable")
	store.list = func(context.Context, string) (map[string][]byte, error) { return nil, boom }
	if _, err := store.Load(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("list error = %v", err)
	}

	frozen := planFrozen{Kind: PlanKindSync, Plan: &SyncPlan{Changes: []mirror.Change{{}}}}
	if diff, ok := frozen.Diff().([]mirror.Change); !ok || len(diff) != 1 {
		t.Fatalf("frozen diff = %#v", frozen.Diff())
	}
	frozen2 := planFrozen{Kind: PlanKindSync}
	if frozen2.Diff() != nil {
		t.Fatal("nil plan diff must be nil")
	}
	if frozen3 := (planFrozen{Kind: "other"}); frozen3.Diff() != nil {
		t.Fatal("unknown kind diff must be nil")
	}
}
