package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/approval"
	"mssh/internal/audit"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/session"
)

func sha256Hex(t *testing.T, b []byte) string {
	t.Helper()
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// setupSwitchedEdit starts a session whose active layer is appuser (su).
func setupSwitchedEdit(t *testing.T) (*fixture, *app.App, string) {
	t.Helper()
	f := newFixture(t, "")
	a := openApp(t, f)
	ctx := t.Context()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	a.SetConfirmHuman(func(_ context.Context, c policy.ClientInfo, _ app.Subject) (bool, error) { return c.Human, nil })
	s, err := a.NewSession(ctx, app.SessionRequest{Spec: "node", Client: f.human, LoginProfile: "app"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
		t.Fatal(err)
	}
	return f, a, string(s.ID)
}

func switchedPath(t *testing.T, f *fixture, name string) string {
	t.Helper()
	dir := filepath.Join(f.env.Root(), "home", "appuser")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return filepath.Join(dir, name)
}

func TestSwitchedSessionEdit(t *testing.T) {
	f, a, sid := setupSwitchedEdit(t)
	ctx := t.Context()

	allow := true
	var subjects []app.Subject
	addConcurrent := false
	p := switchedPath(t, f, "layer-edit")
	a.SetConfirmHuman(func(_ context.Context, c policy.ClientInfo, subj app.Subject) (bool, error) {
		subjects = append(subjects, subj)
		if addConcurrent && allow {
			if err := os.WriteFile(p, []byte("intruder-layer\n"), 0o600); err != nil {
				return false, err
			}
		}
		return allow && c.Human, nil
	})
	const original = "original-layer\n"
	const updated = "updated-layer\n"
	if err := os.WriteFile(p, []byte(original), 0o640); err != nil {
		t.Fatal(err)
	}
	target := app.Target{Host: "node", Session: sid, User: "appuser", Path: p}
	req := app.FileEditRequest{Target: target, Overwrite: true, Content: []byte(updated), Backup: true, IncludeChanges: true}

	// Refused confirmation changes nothing and leaves no temporary sibling.
	allow = false
	if res, err := a.Files().Edit(ctx, f.human, req); errcode.Code(err) != errcode.CodePermissionDenied || res != nil {
		t.Fatalf("denied edit: res=%v err=%v", res, err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != original {
		t.Fatalf("denied edit changed file: %q %v", b, err)
	}
	if tmp, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".mssh-layer.*")); len(tmp) != 0 {
		t.Fatalf("denied edit leaked temporary files: %v", tmp)
	}

	allow = true
	res, err := a.Files().Edit(ctx, f.human, req)
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if res.BeforeSHA256 != sha256Hex(t, []byte(original)) || res.AfterSHA256 != sha256Hex(t, []byte(updated)) {
		t.Fatalf("digests: %+v", res)
	}
	if res.Created || res.BackupID == "" || !strings.Contains(res.Diff, "updated-layer") {
		t.Fatalf("result: %+v", res)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != updated {
		t.Fatalf("file after edit: %q %v", b, err)
	}
	if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o640 {
		t.Fatalf("mode not preserved: %v %v", st, err)
	}
	if len(subjects) == 0 {
		t.Fatal("approval subject was not presented")
	}
	last := subjects[len(subjects)-1]
	d := last.Detail
	if last.User != "appuser" || d["user"] != "appuser" || d["session"] != sid || d["operation"] != "edit" ||
		d["before_sha256"] != extraSHA(original) || d["after_sha256"] != extraSHA(updated) {
		t.Fatalf("approval is not bound to user/session/digests: %+v", last)
	}

	// Backup holds the original, not the updated content.
	versions, err := a.Files().History(ctx, f.human, app.FileHistoryRequest{Target: app.Target{Host: "node", Path: p}})
	if err != nil || len(versions) == 0 || versions[0].SHA256 != extraSHA(original) {
		t.Fatalf("history: %v %v", versions, err)
	}

	// Neither the shell history nor the audit log may contain the new content.
	encoded := base64.StdEncoding.EncodeToString([]byte(updated))
	sess, err := a.Sessions().Get(session.ID(sid))
	if err != nil {
		t.Fatal(err)
	}
	if recent := string(sess.Shell().Recent()); strings.Contains(recent, "updated-layer") || strings.Contains(recent, encoded) {
		t.Fatalf("content leaked into command history: %q", recent)
	}
	var auditBuf bytes.Buffer
	if err := a.Audit().Export(ctx, &auditBuf, audit.FormatJSON, audit.Filter{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(auditBuf.String(), "updated-layer") || strings.Contains(auditBuf.String(), encoded) {
		t.Fatalf("content leaked into audit log")
	}

	// Wrong layer user is refused.
	bad := req
	bad.Target.User = "ops"
	if _, err := a.Files().Edit(ctx, f.human, bad); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("wrong user: %v", err)
	}
	// Symlinked paths are refused even though the link's parent is valid.
	link := filepath.Join(filepath.Dir(p), "layer-edit-link")
	_ = os.Remove(link)
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	bad.Target = target
	bad.Target.Path = link
	if _, err := a.Files().Edit(ctx, f.human, bad); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("symlink path: %v", err)
	}
	// A mismatching expected digest is a conflict and changes nothing.
	bad = req
	bad.ExpectedSHA256 = extraSHA("other")
	if _, err := a.Files().Edit(ctx, f.human, bad); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("expected digest: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != updated {
		t.Fatal("conflict changed the file")
	}
	// Concurrent modification after approval is detected before replacement.
	addConcurrent = true
	race := app.FileEditRequest{Target: target, Overwrite: true, Content: []byte("should-not-win\n")}
	if _, err := a.Files().Edit(ctx, f.human, race); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("concurrent edit: %v", err)
	}
	addConcurrent = false
	if b, _ := os.ReadFile(p); string(b) != "intruder-layer\n" {
		t.Fatalf("concurrent edit was overwritten: %q", b)
	}

	// Creating a new file through the same verified layer works.
	created := app.FileEditRequest{Target: app.Target{Host: "node", Session: sid, User: "appuser", Path: switchedPath(t, f, "layer-created")}, Overwrite: true, Content: []byte("created-layer\n")}
	cres, err := a.Files().Edit(ctx, f.human, created)
	if err != nil || !cres.Created || cres.AfterSHA256 != extraSHA("created-layer\n") {
		t.Fatalf("create: res=%+v err=%v", cres, err)
	}
	if b, err := os.ReadFile(created.Target.Path); err != nil || string(b) != "created-layer\n" {
		t.Fatalf("created file: %q %v", b, err)
	}

	// Revoking the lease blocks further edits.
	a.Sessions().RevokeAllLeases("test")
	req.Content = []byte("after-revoke\n")
	if _, err := a.Files().Edit(ctx, f.human, req); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("revoked edit: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "intruder-layer\n" {
		t.Fatal("revoked edit changed the file")
	}
}

func extraSHA(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestSwitchedSessionStructuredEdit(t *testing.T) {
	f, a, sid := setupSwitchedEdit(t)
	ctx := t.Context()
	a.SetConfirmHuman(func(_ context.Context, c policy.ClientInfo, _ app.Subject) (bool, error) { return c.Human, nil })
	p := switchedPath(t, f, "layer-config.json")
	const original = "{\n  \"name\": \"old\",\n  \"keep\": 1\n}\n"
	const updated = "{\n  \"keep\": 1,\n  \"name\": \"new\"\n}\n"
	if err := os.WriteFile(p, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	req := app.FileStructuredEditRequest{
		Target: app.Target{Host: "node", Session: sid, User: "appuser", Path: p}, KeyPath: "name", Value: "new", Backup: true,
	}
	res, err := a.Files().StructuredEdit(ctx, f.human, req)
	if err != nil {
		t.Fatalf("structured edit: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != updated {
		t.Fatalf("file after structured edit: %q", b)
	}
	if res.BeforeSHA256 != extraSHA(original) || res.AfterSHA256 != extraSHA(updated) || res.BackupID == "" {
		t.Fatalf("structured result: %+v", res)
	}
	// Wrong expected digest is rejected before replacement.
	req.ExpectedSHA256 = extraSHA("stale")
	if _, err := a.Files().StructuredEdit(ctx, f.human, req); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("structured conflict: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != updated {
		t.Fatal("structured conflict changed the file")
	}
}

func TestSwitchedSessionEditApprovalBoundToDigest(t *testing.T) {
	f := newFixture(t, "\npolicies:\n  - name: allow-su\n    effect: allow\n    match:\n      actions: [privilege.su]\n  - name: ask-write\n    effect: ask\n    match:\n      actions: [file.write]\n")
	a := openApp(t, f)
	ctx := t.Context()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	// No interactive confirmation hook: the human request goes through the
	// approval queue, exactly like a queued agent request.
	s, err := a.NewSession(ctx, app.SessionRequest{Spec: "node", Client: f.human, LoginProfile: "app"})
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
		t.Fatal(err)
	}
	sid := string(s.ID)
	p := switchedPath(t, f, "agent-layer")
	const original = "agent-original\n"
	if err := os.WriteFile(p, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	req := app.FileEditRequest{Target: app.Target{Host: "node", Session: sid, User: "appuser", Path: p}, Overwrite: true, Content: []byte("agent-updated\n")}
	var need *app.ApprovalRequiredError
	_, err = a.Files().Edit(ctx, f.human, req)
	if !errors.As(err, &need) || need.ApprovalID == "" {
		t.Fatalf("edit without approval: %v", err)
	}
	if !strings.Contains(need.Item.Subject, "before_sha256") {
		t.Fatalf("approval subject is not bound to the original digest: %+v", need.Item)
	}
	if strings.Contains(need.Item.Subject, "agent-updated") {
		t.Fatalf("approval subject leaked file content: %+v", need.Item)
	}
	if _, err := a.Approvals().Decide(ctx, need.ApprovalID, approval.Approver{ID: "boss", Human: true}, true, "ok"); err != nil {
		t.Fatal(err)
	}
	// The file changes between approval and use. The digest-bound approval
	// must not authorise the new content.
	if err := os.WriteFile(p, []byte("tampered-layer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	req.ApprovalID = need.ApprovalID
	if _, err := a.Files().Edit(ctx, f.human, req); errcode.Code(err) != errcode.CodePermissionDenied || !strings.Contains(err.Error(), "plan changed") {
		t.Fatalf("stale approval: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "tampered-layer\n" {
		t.Fatal("stale approval changed the file")
	}
	// A fresh approval for the now-current content succeeds.
	req.ApprovalID = ""
	_, err = a.Files().Edit(ctx, f.human, req)
	need = nil
	if !errors.As(err, &need) || need.ApprovalID == "" {
		t.Fatalf("fresh approval request: %v", err)
	}
	if _, err := a.Approvals().Decide(ctx, need.ApprovalID, approval.Approver{ID: "boss", Human: true}, true, "ok"); err != nil {
		t.Fatal(err)
	}
	req.ApprovalID = need.ApprovalID
	if _, err := a.Files().Edit(ctx, f.human, req); err != nil {
		t.Fatalf("approved edit: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "agent-updated\n" {
		t.Fatalf("approved content: %q", b)
	}
}
