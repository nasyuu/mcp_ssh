package mcpserver_test

import (
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

func TestHostInventory(t *testing.T) {
	h := start(t, "full")
	if !contains(h.srv.Tools(), "mssh_host") {
		t.Fatal("host tool missing")
	}
	h.f.hosts = []wire.HostInfo{{Name: "one", Groups: []string{"lab", "east"}}, {Name: "two", Groups: []string{"lab"}}, {Name: "three", Groups: []string{"west"}}}
	r, _ := h.call("mssh_host", map[string]any{"action": "list", "group": "lab", "offset": 1, "limit": 1})
	var page struct {
		Hosts []wire.HostInfo
		Total int
	}
	decodeData(t, r, &page)
	if page.Total != 2 || len(page.Hosts) != 1 || page.Hosts[0].Name != "two" {
		t.Fatalf("page %+v", page)
	}
	r, _ = h.call("mssh_host", map[string]any{"action": "group", "name": "one"})
	var groups struct{ Groups []string }
	decodeData(t, r, &groups)
	if len(groups.Groups) != 2 || groups.Groups[0] != "east" || groups.Groups[1] != "lab" {
		t.Fatalf("groups %+v", groups)
	}
	r, _ = h.call("mssh_host", map[string]any{"action": "list", "name": "missing"})
	page.Hosts = nil
	decodeData(t, r, &page)
	if page.Total != 0 || len(page.Hosts) != 0 {
		t.Fatalf("empty %+v", page)
	}
	for _, in := range []map[string]any{{"action": "delete"}, {"action": "list", "offset": -1}, {"action": "list", "limit": 501}, {"action": "list", "secret": "x"}} {
		if r, _ := h.call("mssh_host", in); r.OK {
			t.Fatalf("accepted %v", in)
		}
	}
	h.f.hostErr = errcode.New(errcode.CodePermissionDenied, "not allowed")
	r, res := h.call("mssh_host", map[string]any{"action": "list"})
	if r.OK || !res.IsError || r.Error == nil || r.Error.Code != errcode.CodePermissionDenied || len(r.Data) > 0 {
		t.Fatalf("denial: %+v", r)
	}
}

func TestCredentialMetadataTool(t *testing.T) {
	h := start(t, "full")
	if !contains(h.srv.Tools(), "mssh_credential_list") {
		t.Fatal("credential tool missing")
	}
	h.f.credentialRefs = []wire.CredentialInfo{{Name: "login", Target: "lab", Stage: "ssh", Kind: "password"}, {Name: "alternate", Target: "lab", Stage: "su"}, {Name: "other", Target: "test", Stage: "ssh"}}
	r, _ := h.call("mssh_credential_list", map[string]any{"target": "lab", "stage": "ssh"})
	var page struct {
		Credentials []wire.CredentialInfo
		Total       int
	}
	decodeData(t, r, &page)
	if page.Total != 1 || len(page.Credentials) != 1 || page.Credentials[0].Name != "login" {
		t.Fatalf("unexpected page: %+v", page)
	}
	if r, _ := h.call("mssh_credential_list", map[string]any{"secret": "forbidden"}); r.OK {
		t.Fatal("secret parameter accepted")
	}
	h.f.credentialErr = errcode.New(errcode.CodeCredentialLocked, "locked")
	r, res := h.call("mssh_credential_list", map[string]any{})
	if !res.IsError || r.Error == nil || r.Error.Code != errcode.CodeCredentialLocked || len(r.Data) != 0 {
		t.Fatalf("locked: %+v", r)
	}
}
