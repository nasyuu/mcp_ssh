package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/wire"
)

type hostChangeCLIBackend struct {
	wire.Backend
	calls    []string
	previews []wire.HostChangeRequest
	applies  []wire.HostChangeRequest
}

func (b *hostChangeCLIBackend) HostChangePreview(_ context.Context, req wire.HostChangeRequest) (*wire.HostChangePreview, error) {
	b.calls = append(b.calls, "preview")
	b.previews = append(b.previews, req)
	return &wire.HostChangePreview{Kind: req.Kind, Revision: "rev_1", Hash: "sha256:abc", ApprovalID: "ap-1", Added: len(req.Hosts)}, nil
}

func (b *hostChangeCLIBackend) HostChangeApply(_ context.Context, req wire.HostChangeRequest) (*wire.HostChangePreview, error) {
	b.calls = append(b.calls, "apply")
	b.applies = append(b.applies, req)
	return &wire.HostChangePreview{Kind: req.Kind, Revision: "rev_2", Hash: "sha256:abc", ApprovalID: req.ApprovalID, Applied: true, Added: 1}, nil
}

func runHostChangeCLI(t *testing.T, be *hostChangeCLIBackend, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	e := newEnv(&globalFlags{output: "json"}, strings.NewReader(""), &out, &errOut, be)
	cmd := e.newHostCmd()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	return out.String(), err
}

func writeHostFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHostCLIImportPreviewAndApply(t *testing.T) {
	be := &hostChangeCLIBackend{}
	file := writeHostFile(t, "hosts.yaml", "hosts:\n  - name: web\n    address: 10.0.0.5\n    user: ops\n  - name: db\n    address: 10.0.0.6\n")
	out, err := runHostChangeCLI(t, be, "import", file)
	if err != nil {
		t.Fatalf("host import preview: %v", err)
	}
	var preview wire.HostChangePreview
	if err := json.Unmarshal([]byte(out), &preview); err != nil {
		t.Fatalf("preview output %q: %v", out, err)
	}
	if preview.Kind != "import" || preview.ApprovalID != "ap-1" || preview.Added != 2 {
		t.Fatalf("preview = %+v", preview)
	}
	req := be.previews[0]
	if req.Kind != "import" || len(req.Hosts) != 2 || req.Hosts[0].Name != "web" || req.Hosts[1].Address != "10.0.0.6" || req.ApprovalID != "" {
		t.Fatalf("import request = %+v", req)
	}

	out, err = runHostChangeCLI(t, be, "import", file, "--approval", "ap-1")
	if err != nil {
		t.Fatalf("host import apply: %v", err)
	}
	var applied wire.HostChangePreview
	if err := json.Unmarshal([]byte(out), &applied); err != nil {
		t.Fatalf("apply output %q: %v", out, err)
	}
	if !applied.Applied || applied.Kind != "import" {
		t.Fatalf("apply result = %+v", applied)
	}
	if be.applies[0].ApprovalID != "ap-1" || len(be.applies[0].Hosts) != 2 {
		t.Fatalf("apply request = %+v", be.applies[0])
	}
	if got := strings.Join(be.calls, ","); got != "preview,apply" {
		t.Fatalf("calls = %q", got)
	}
}

func TestHostCLIAddUpdateDelete(t *testing.T) {
	be := &hostChangeCLIBackend{}
	file := writeHostFile(t, "host.yaml", "name: edge\naddress: 10.0.0.9\nport: 2200\nuser: ops\ngroups:\n  - prod\n")
	for _, action := range []string{"add", "update"} {
		if _, err := runHostChangeCLI(t, be, action, file); err != nil {
			t.Fatalf("host %s preview: %v", action, err)
		}
	}
	if len(be.previews) != 2 || be.previews[0].Kind != "add" || be.previews[1].Kind != "update" {
		t.Fatalf("previews = %+v", be.previews)
	}
	host := be.previews[0].Host
	if host == nil || host.Name != "edge" || host.Address != "10.0.0.9" || host.Port != 2200 || host.User != "ops" || len(host.Groups) != 1 || host.Groups[0] != "prod" {
		t.Fatalf("host = %+v", host)
	}
	if _, err := runHostChangeCLI(t, be, "delete", "edge"); err != nil {
		t.Fatalf("host delete preview: %v", err)
	}
	if len(be.previews) != 3 || be.previews[2].Kind != "delete" || be.previews[2].Name != "edge" {
		t.Fatalf("delete preview = %+v", be.previews[2])
	}
	if _, err := runHostChangeCLI(t, be, "delete", "edge", "--approval", "ap-2"); err != nil {
		t.Fatalf("host delete apply: %v", err)
	}
	if len(be.applies) != 1 || be.applies[0].Kind != "delete" || be.applies[0].Name != "edge" || be.applies[0].ApprovalID != "ap-2" {
		t.Fatalf("delete apply = %+v", be.applies)
	}
	if len(be.calls) != 4 || be.calls[3] != "apply" {
		t.Fatalf("calls = %v", be.calls)
	}
}

func TestHostCLIRejectsInvalidInput(t *testing.T) {
	be := &hostChangeCLIBackend{}
	if _, err := runHostChangeCLI(t, be, "import", filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("missing import file accepted")
	}
	empty := writeHostFile(t, "empty.yaml", "hosts: []\n")
	if _, err := runHostChangeCLI(t, be, "import", empty); err == nil {
		t.Fatal("empty import accepted")
	}
	noName := writeHostFile(t, "noname.yaml", "address: 10.0.0.9\n")
	if _, err := runHostChangeCLI(t, be, "add", noName); err == nil {
		t.Fatal("host file without name accepted")
	}
	bad := writeHostFile(t, "bad.yaml", "name: [unterminated\n")
	if _, err := runHostChangeCLI(t, be, "update", bad); err == nil {
		t.Fatal("malformed host file accepted")
	}
	unknown := writeHostFile(t, "unknown.yaml", "name: web\naddress: 10.0.0.9\nunknown_field: true\n")
	if _, err := runHostChangeCLI(t, be, "add", unknown); err == nil {
		t.Fatal("unknown host field accepted")
	}
	unknownImport := writeHostFile(t, "unknown-import.yaml", "hosts:\n  - name: web\n    address: 10.0.0.9\n    extra: 1\n")
	if _, err := runHostChangeCLI(t, be, "import", unknownImport); err == nil {
		t.Fatal("unknown import host field accepted")
	}
	multi := writeHostFile(t, "multi.yaml", "name: web\naddress: 10.0.0.9\n---\nname: other\naddress: 10.0.0.10\n")
	if _, err := runHostChangeCLI(t, be, "import", multi); err == nil {
		t.Fatal("multi-document import accepted")
	}
	if len(be.calls) != 0 {
		t.Fatalf("invalid input reached backend: %v", be.calls)
	}
}
