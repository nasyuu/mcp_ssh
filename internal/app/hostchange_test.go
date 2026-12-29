package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"mssh/internal/approval"
	"mssh/internal/audit"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

const hostChangeBaseConfig = `version: 1
mode: operations
credential_store:
  backend: file
hosts:
  - name: base
    address: 10.0.0.1
    port: 22
    user: ops
groups:
  - name: prod
`

const hostChangeAllowPolicy = `policies:
  - name: allow-hosts
    effect: allow
    match:
      actions: [host.write, host.delete]
`

func hostChangeAppAt(t *testing.T, extra string, now func() time.Time) (*App, string) {
	t.Helper()
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, "config.yaml"), []byte(hostChangeBaseConfig+extra), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	opts := Options{DataDir: dataDir, Config: cfg}
	if now != nil {
		opts.Now = now
	}
	a, err := Open(context.Background(), opts)
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a, dataDir
}

func hostChangeApp(t *testing.T, extra string) (*App, string) {
	t.Helper()
	return hostChangeAppAt(t, extra, nil)
}

func managedHostsPath(dataDir string) string {
	return filepath.Join(dataDir, "hosts", "managed.yaml")
}

func readManagedHosts(t *testing.T, dataDir string) []config.Host {
	t.Helper()
	body, err := os.ReadFile(managedHostsPath(dataDir))
	if err != nil {
		t.Fatalf("read managed hosts: %v", err)
	}
	var doc struct {
		Hosts []config.Host `yaml:"hosts"`
	}
	if err := yaml.Unmarshal(body, &doc); err != nil {
		t.Fatalf("parse managed hosts: %v\n%s", err, body)
	}
	return doc.Hosts
}

func withApproval(req HostChangeRequest, id string) HostChangeRequest {
	req.ApprovalID = id
	return req
}

func approveHostChange(t *testing.T, a *App, id string) {
	t.Helper()
	if _, err := a.Approvals().Decide(context.Background(), id, approval.Approver{ID: "human-1", Human: true}, true, "reviewed"); err != nil {
		t.Fatalf("approve %s: %v", id, err)
	}
}

func TestHostChangeImportPreviewApproveApplyCycle(t *testing.T) {
	a, dataDir := hostChangeApp(t, hostChangeAllowPolicy)
	ctx := context.Background()
	who := policy.ClientInfo{Name: "agent-1", Kind: "mcp"}
	edge := config.Host{Name: "edge", Address: "10.0.0.11", Port: 22, User: "ops", Groups: []string{"prod"}, Tags: map[string]string{"tier": "web"}}
	db := config.Host{Name: "db", Address: "10.0.0.12", Port: 22, User: "ops"}
	req := HostChangeRequest{Kind: HostKindImport, Hosts: []config.Host{edge, db}}

	p, err := a.PreviewHostChange(ctx, who, req)
	if err != nil {
		t.Fatalf("preview import: %v", err)
	}
	if p.Kind != HostKindImport || p.Added != 2 || p.Updated != 0 || p.Unchanged != 0 || p.Deleted != 0 {
		t.Fatalf("unexpected preview counts: %+v", p)
	}
	if p.ApprovalID == "" || p.Hash == "" || p.Revision == "" || p.Applied || len(p.Changes) != 2 || len(p.Conflicts) != 0 {
		t.Fatalf("unexpected preview: %+v", p)
	}
	if _, err := os.Stat(managedHostsPath(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("preview must not write the managed catalog: %v", err)
	}
	if _, ok := a.Hosts().Get("edge"); ok {
		t.Fatal("preview must not register hosts")
	}

	// Execution before approval is refused and returns the pending approval.
	var ae *ApprovalRequiredError
	if _, err := a.ApplyHostChange(ctx, who, withApproval(req, p.ApprovalID)); errcode.Code(err) != errcode.CodeApprovalRequired || !errors.As(err, &ae) || ae.ApprovalID != p.ApprovalID {
		t.Fatalf("apply before approval = %v, want APPROVAL_REQUIRED %s", err, p.ApprovalID)
	}
	if _, err := os.Stat(managedHostsPath(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("refused apply must not write: %v", err)
	}

	approveHostChange(t, a, p.ApprovalID)
	applied, err := a.ApplyHostChange(ctx, who, withApproval(req, p.ApprovalID))
	if err != nil {
		t.Fatalf("apply import: %v", err)
	}
	if !applied.Applied || applied.Added != 2 || applied.Revision == "" || applied.Revision == p.Revision {
		t.Fatalf("unexpected applied preview: %+v", applied)
	}
	info, err := os.Stat(managedHostsPath(dataDir))
	if err != nil {
		t.Fatalf("managed catalog missing: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("managed catalog mode = %o, want 0600", perm)
	}
	hosts := readManagedHosts(t, dataDir)
	if len(hosts) != 2 || hosts[0].Name != "edge" || hosts[1].Name != "db" || hosts[0].Address != "10.0.0.11" {
		t.Fatalf("managed hosts = %+v", hosts)
	}
	got, ok := a.Hosts().Get("edge")
	if !ok || got.Address != "10.0.0.11" || got.Groups[0] != "prod" {
		t.Fatalf("registry did not pick up edge: %+v %v", got, ok)
	}
	// Repeating the applied request must not run twice.
	if _, err := a.ApplyHostChange(ctx, who, withApproval(req, p.ApprovalID)); errcode.Code(err) != errcode.CodeConfigConflict {
		t.Fatalf("repeated apply = %v, want CONFIG_CONFLICT", err)
	}
	// An identical import previews as unchanged and needs no approval.
	p2, err := a.PreviewHostChange(ctx, who, req)
	if err != nil || p2.Added != 0 || p2.Unchanged != 2 || p2.ApprovalID != "" {
		t.Fatalf("unchanged preview = %+v, %v", p2, err)
	}
	if _, err := a.ApplyHostChange(ctx, who, req); errcode.Code(err) != errcode.CodeConfigConflict {
		t.Fatalf("apply with no changes = %v, want CONFIG_CONFLICT", err)
	}

	// Updating an existing managed host previews a field diff and applies it.
	edge2 := edge
	edge2.Address = "10.0.0.21"
	edge2.Tags = map[string]string{"tier": "api"}
	updReq := HostChangeRequest{Kind: HostKindImport, Hosts: []config.Host{edge2, db}}
	up, err := a.PreviewHostChange(ctx, who, updReq)
	if err != nil {
		t.Fatalf("preview update: %v", err)
	}
	if up.Updated != 1 || up.Unchanged != 1 || up.Added != 0 || up.ApprovalID == "" {
		t.Fatalf("unexpected update preview: %+v", up)
	}
	var upd *HostChange
	for i := range up.Changes {
		if up.Changes[i].Name == "edge" {
			upd = &up.Changes[i]
		}
	}
	if upd == nil || upd.Action != HostChangeActionUpdate || len(upd.Fields) < 2 {
		t.Fatalf("missing update diff: %+v", up.Changes)
	}
	fields := map[string]HostFieldChange{}
	for _, f := range upd.Fields {
		fields[f.Field] = f
	}
	if f := fields["address"]; f.Before != "10.0.0.11" || f.After != "10.0.0.21" {
		t.Fatalf("address diff = %+v", f)
	}
	if _, ok := fields["tags"]; !ok {
		t.Fatalf("tags diff missing: %+v", upd.Fields)
	}
	approveHostChange(t, a, up.ApprovalID)
	if _, err := a.ApplyHostChange(ctx, who, withApproval(updReq, up.ApprovalID)); err != nil {
		t.Fatalf("apply update: %v", err)
	}
	if got, _ := a.Hosts().Get("edge"); got.Address != "10.0.0.21" || got.Tags["tier"] != "api" {
		t.Fatalf("updated host = %+v", got)
	}
}

func TestHostChangeCRUDManagedOnlyAndConflicts(t *testing.T) {
	a, dataDir := hostChangeApp(t, hostChangeAllowPolicy)
	ctx := context.Background()
	who := policy.ClientInfo{Name: "agent-1", Kind: "mcp"}

	// Add a new host.
	addReq := HostChangeRequest{Kind: HostKindAdd, Host: config.Host{Name: "web", Address: "10.0.0.30", Port: 22, User: "ops"}}
	p, err := a.PreviewHostChange(ctx, who, addReq)
	if err != nil || p.Added != 1 || p.ApprovalID == "" {
		t.Fatalf("preview add = %+v, %v", p, err)
	}
	approveHostChange(t, a, p.ApprovalID)
	if _, err := a.ApplyHostChange(ctx, who, withApproval(addReq, p.ApprovalID)); err != nil {
		t.Fatalf("apply add: %v", err)
	}
	if _, ok := a.Hosts().Get("web"); !ok {
		t.Fatal("added host not registered")
	}

	// Import two more hosts, then delete one of them.
	imp := HostChangeRequest{Kind: HostKindImport, Hosts: []config.Host{
		{Name: "db", Address: "10.0.0.12", Port: 22, User: "ops"},
		{Name: "cache", Address: "10.0.0.13", Port: 22, User: "ops"},
	}}
	pi, err := a.PreviewHostChange(ctx, who, imp)
	if err != nil || pi.Added != 2 {
		t.Fatalf("preview import = %+v, %v", pi, err)
	}
	approveHostChange(t, a, pi.ApprovalID)
	if _, err := a.ApplyHostChange(ctx, who, withApproval(imp, pi.ApprovalID)); err != nil {
		t.Fatalf("apply import: %v", err)
	}
	delReq := HostChangeRequest{Kind: HostKindDelete, Name: "db"}
	pd, err := a.PreviewHostChange(ctx, who, delReq)
	if err != nil || pd.Deleted != 1 || pd.ApprovalID == "" || len(pd.Changes) != 1 || pd.Changes[0].Action != HostChangeActionDelete || pd.Changes[0].Before == nil || pd.Changes[0].Before.Name != "db" {
		t.Fatalf("preview delete = %+v, %v", pd, err)
	}
	approveHostChange(t, a, pd.ApprovalID)
	if _, err := a.ApplyHostChange(ctx, who, withApproval(delReq, pd.ApprovalID)); err != nil {
		t.Fatalf("apply delete: %v", err)
	}
	if _, ok := a.Hosts().Get("db"); ok {
		t.Fatal("deleted host still registered")
	}
	hosts := readManagedHosts(t, dataDir)
	if len(hosts) != 2 || hosts[0].Name != "web" || hosts[1].Name != "cache" {
		t.Fatalf("managed hosts after delete = %+v", hosts)
	}

	// Hosts defined in config.yaml are never overwritten by managed changes.
	before, err := os.ReadFile(managedHostsPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	base := config.Host{Name: "base", Address: "10.0.0.99", Port: 22, User: "ops"}
	for _, req := range []HostChangeRequest{
		{Kind: HostKindUpdate, Host: base},
		{Kind: HostKindDelete, Name: "base"},
		{Kind: HostKindImport, Hosts: []config.Host{base}},
	} {
		cp, err := a.PreviewHostChange(ctx, who, req)
		if err != nil {
			t.Fatalf("preview %s external host: %v", req.Kind, err)
		}
		if cp.ApprovalID != "" || len(cp.Conflicts) == 0 || cp.Conflicts[0].Name != "base" {
			t.Fatalf("external host preview = %+v", cp)
		}
		if _, err := a.ApplyHostChange(ctx, who, withApproval(req, cp.ApprovalID)); errcode.Code(err) != errcode.CodeConfigConflict {
			t.Fatalf("apply %s external host = %v, want CONFIG_CONFLICT", req.Kind, err)
		}
	}
	if got, _ := a.Hosts().Get("base"); got.Address != "10.0.0.1" {
		t.Fatalf("external host changed: %+v", got)
	}

	// A conflicting import never partially writes the non-conflicting host.
	mixed := HostChangeRequest{Kind: HostKindImport, Hosts: []config.Host{
		{Name: "base", Address: "10.0.0.2", Port: 22, User: "ops"},
		{Name: "partial", Address: "10.0.0.40", Port: 22, User: "ops"},
	}}
	pm, err := a.PreviewHostChange(ctx, who, mixed)
	if err != nil {
		t.Fatalf("preview mixed import: %v", err)
	}
	if pm.ApprovalID != "" || len(pm.Conflicts) != 1 || pm.Conflicts[0].Name != "base" {
		t.Fatalf("mixed preview = %+v", pm)
	}
	if _, err := a.ApplyHostChange(ctx, who, mixed); errcode.Code(err) != errcode.CodeConfigConflict {
		t.Fatalf("mixed apply = %v, want CONFIG_CONFLICT", err)
	}
	after, err := os.ReadFile(managedHostsPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("managed catalog changed on conflict:\n%s\n---\n%s", before, after)
	}
	if _, ok := a.Hosts().Get("partial"); ok {
		t.Fatal("conflicting import partially registered a host")
	}
	// No temporary files are left behind after refused writes.
	entries, err := os.ReadDir(filepath.Dir(managedHostsPath(dataDir)))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "managed.yaml" {
			t.Fatalf("unexpected file left in managed catalog dir: %s", e.Name())
		}
	}
}

func TestHostChangeApprovalBindingAndRevisionConflict(t *testing.T) {
	a, dataDir := hostChangeApp(t, hostChangeAllowPolicy)
	ctx := context.Background()
	who := policy.ClientInfo{Name: "agent-1", Kind: "mcp"}
	reqAlpha := HostChangeRequest{Kind: HostKindAdd, Host: config.Host{Name: "alpha", Address: "10.0.0.50", Port: 22, User: "ops"}}
	pa, err := a.PreviewHostChange(ctx, who, reqAlpha)
	if err != nil || pa.ApprovalID == "" {
		t.Fatalf("preview alpha = %+v, %v", pa, err)
	}
	approveHostChange(t, a, pa.ApprovalID)

	// An approval is bound to the previewed content: a different request is refused.
	reqBeta := HostChangeRequest{Kind: HostKindAdd, Host: config.Host{Name: "beta", Address: "10.0.0.51", Port: 22, User: "ops"}, ApprovalID: pa.ApprovalID}
	if _, err := a.ApplyHostChange(ctx, who, reqBeta); errcode.Code(err) != errcode.CodeConfigConflict {
		t.Fatalf("approval reused for different content = %v, want CONFIG_CONFLICT", err)
	}
	if _, err := os.Stat(managedHostsPath(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("mismatched approval wrote a file: %v", err)
	}
	// The mismatched attempt did not consume the approval; the original request still applies.
	if _, err := a.ApplyHostChange(ctx, who, withApproval(reqAlpha, pa.ApprovalID)); err != nil {
		t.Fatalf("apply alpha: %v", err)
	}

	// An external configuration change invalidates a pending approved preview.
	reqGamma := HostChangeRequest{Kind: HostKindAdd, Host: config.Host{Name: "gamma", Address: "10.0.0.52", Port: 22, User: "ops"}}
	pg, err := a.PreviewHostChange(ctx, who, reqGamma)
	if err != nil || pg.ApprovalID == "" {
		t.Fatalf("preview gamma = %+v, %v", pg, err)
	}
	approveHostChange(t, a, pg.ApprovalID)
	before, err := os.ReadFile(managedHostsPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dataDir, "config.yaml")
	cfgBody, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, append(cfgBody, []byte("\n# external edit\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ApplyHostChange(ctx, who, withApproval(reqGamma, pg.ApprovalID)); errcode.Code(err) != errcode.CodeConfigConflict {
		t.Fatalf("apply after external config change = %v, want CONFIG_CONFLICT", err)
	}
	after, err := os.ReadFile(managedHostsPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("stale approved change overwrote the managed catalog:\n%s\n---\n%s", before, after)
	}
	if _, ok := a.Hosts().Get("gamma"); ok {
		t.Fatal("stale approved change registered gamma")
	}

	// Re-previewing against the new revision yields a fresh approval that applies.
	pg2, err := a.PreviewHostChange(ctx, who, reqGamma)
	if err != nil || pg2.ApprovalID == "" || pg2.ApprovalID == pg.ApprovalID || pg2.Hash == pg.Hash || pg2.Revision == pg.Revision {
		t.Fatalf("re-preview gamma = %+v, %v (old %+v)", pg2, err, pg)
	}
	approveHostChange(t, a, pg2.ApprovalID)
	if _, err := a.ApplyHostChange(ctx, who, withApproval(reqGamma, pg2.ApprovalID)); err != nil {
		t.Fatalf("apply fresh gamma: %v", err)
	}
	if _, ok := a.Hosts().Get("gamma"); !ok {
		t.Fatal("fresh approved change did not register gamma")
	}
}

func TestHostChangeDeniedPolicyAndInvalidRequests(t *testing.T) {
	ctx := context.Background()
	who := policy.ClientInfo{Name: "agent-1", Kind: "mcp"}
	req := HostChangeRequest{Kind: HostKindAdd, Host: config.Host{Name: "edge", Address: "10.0.0.60", Port: 22, User: "ops"}}

	denied, _ := hostChangeApp(t, "")
	if _, err := denied.PreviewHostChange(ctx, who, req); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("preview without host.write = %v, want PERMISSION_DENIED", err)
	}
	if _, err := denied.ApplyHostChange(ctx, who, withApproval(req, "approved-id")); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("apply without host.write = %v, want PERMISSION_DENIED", err)
	}

	a, dataDir := hostChangeApp(t, hostChangeAllowPolicy)
	for _, tc := range []struct {
		name string
		req  HostChangeRequest
		want string
	}{
		{"unknown kind", HostChangeRequest{Kind: "rename", Name: "base"}, errcode.CodeInvalidArgument},
		{"empty import", HostChangeRequest{Kind: HostKindImport}, errcode.CodeInvalidArgument},
		{"duplicate import names", HostChangeRequest{Kind: HostKindImport, Hosts: []config.Host{
			{Name: "dup", Address: "10.0.0.61", Port: 22, User: "ops"},
			{Name: "dup", Address: "10.0.0.62", Port: 22, User: "ops"},
		}}, errcode.CodeInvalidArgument},
		{"missing host name", HostChangeRequest{Kind: HostKindAdd, Host: config.Host{Address: "10.0.0.63", Port: 22, User: "ops"}}, errcode.CodeInvalidArgument},
		{"invalid host", HostChangeRequest{Kind: HostKindImport, Hosts: []config.Host{{Name: "bad", Address: "", Port: 22, User: "ops"}}}, errcode.CodeConfigInvalid},
		{"invalid update", HostChangeRequest{Kind: HostKindUpdate, Host: config.Host{Name: "base", Address: "", Port: 22, User: "ops"}}, errcode.CodeConfigInvalid},
		{"update missing", HostChangeRequest{Kind: HostKindUpdate, Host: config.Host{Name: "ghost", Address: "10.0.0.64", Port: 22, User: "ops"}}, errcode.CodeHostNotFound},
		{"delete missing", HostChangeRequest{Kind: HostKindDelete, Name: "ghost"}, errcode.CodeHostNotFound},
		{"delete without name", HostChangeRequest{Kind: HostKindDelete}, errcode.CodeInvalidArgument},
	} {
		if _, err := a.PreviewHostChange(ctx, who, tc.req); errcode.Code(err) != tc.want {
			t.Errorf("%s preview = %v, want %s", tc.name, err, tc.want)
		}
	}

	// A pending approval cannot be granted by a non-human approver.
	req2 := HostChangeRequest{Kind: HostKindAdd, Host: config.Host{Name: "pending", Address: "10.0.0.65", Port: 22, User: "ops"}}
	p, err := a.PreviewHostChange(ctx, who, req2)
	if err != nil || p.ApprovalID == "" {
		t.Fatalf("preview pending = %+v, %v", p, err)
	}
	if _, err := a.Approvals().Decide(ctx, p.ApprovalID, approval.Approver{ID: "bot", Human: false}, true, "auto"); err == nil {
		t.Fatal("non-human approval must be rejected")
	}
	if _, err := a.ApplyHostChange(ctx, who, withApproval(req2, p.ApprovalID)); errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("apply after non-human approval attempt = %v, want APPROVAL_REQUIRED", err)
	}
	// A human denial is final and never applies.
	if _, err := a.Approvals().Decide(ctx, p.ApprovalID, approval.Approver{ID: "human-1", Human: true}, false, "no"); err != nil {
		t.Fatalf("deny: %v", err)
	}
	if _, err := a.ApplyHostChange(ctx, who, withApproval(req2, p.ApprovalID)); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("apply after denial = %v, want PERMISSION_DENIED", err)
	}
	// Missing approval id on a change that needs one is reported as APPROVAL_REQUIRED.
	if _, err := a.ApplyHostChange(ctx, who, req2); errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("apply without approval id = %v, want APPROVAL_REQUIRED", err)
	}
	if _, err := os.Stat(managedHostsPath(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("denied/invalid changes wrote a catalog: %v", err)
	}
}

func TestHostChangeApprovalExpiresAndConcursOnce(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	a, dataDir := hostChangeAppAt(t, hostChangeAllowPolicy, func() time.Time { return now })
	ctx := context.Background()
	who := policy.ClientInfo{Name: "agent-1", Kind: "mcp"}

	expiring := HostChangeRequest{Kind: HostKindAdd, Host: config.Host{Name: "expired", Address: "10.0.0.70", Port: 22, User: "ops"}}
	pe, err := a.PreviewHostChange(ctx, who, expiring)
	if err != nil || pe.ApprovalID == "" {
		t.Fatalf("preview expiring = %+v, %v", pe, err)
	}
	approveHostChange(t, a, pe.ApprovalID)
	now = now.Add(2 * time.Hour)
	if _, err := a.ApplyHostChange(ctx, who, withApproval(expiring, pe.ApprovalID)); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("apply expired approval = %v, want PERMISSION_DENIED", err)
	}
	if _, err := os.Stat(managedHostsPath(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("expired approval wrote a catalog: %v", err)
	}

	req := HostChangeRequest{Kind: HostKindAdd, Host: config.Host{Name: "once", Address: "10.0.0.71", Port: 22, User: "ops"}}
	p, err := a.PreviewHostChange(ctx, who, req)
	if err != nil || p.ApprovalID == "" {
		t.Fatalf("preview once = %+v, %v", p, err)
	}
	approveHostChange(t, a, p.ApprovalID)
	const workers = 6
	var wg sync.WaitGroup
	results := make([]error, workers)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, results[i] = a.ApplyHostChange(ctx, who, withApproval(req, p.ApprovalID))
		}(i)
	}
	close(start)
	wg.Wait()
	okCount := 0
	for _, err := range results {
		if err == nil {
			okCount++
		}
	}
	if okCount != 1 {
		t.Fatalf("concurrent apply succeeded %d times, want 1: %v", okCount, results)
	}
	hosts := readManagedHosts(t, dataDir)
	if len(hosts) != 1 || hosts[0].Name != "once" {
		t.Fatalf("managed hosts after concurrent apply = %+v", hosts)
	}

	// Apply/preview decisions are audited without leaking credentials.
	page, err := a.Audit().Query(ctx, audit.Query{Action: "host.apply", Limit: 100})
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	var okAudit, conflictAudit bool
	for _, rec := range page.Records {
		if rec.Result == "ok" && rec.Detail["kind"] == "add" && rec.ApprovalID == p.ApprovalID {
			okAudit = true
		}
		if rec.Result == "conflict" {
			conflictAudit = true
		}
	}
	if !okAudit || !conflictAudit {
		t.Fatalf("host.apply audit missing ok/conflict records: %+v", page.Records)
	}
}
