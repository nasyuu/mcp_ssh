package files

import (
	"testing"
)

func TestHistoryScopeIsolatesIdenticalPaths(t *testing.T) {
	h := NewHistory(t.TempDir(), 5)
	hostA := h.Scope("host:alpha|user:ops")
	hostB := h.Scope("host:beta|user:ops")

	va, err := hostA.Save("/etc/app.conf", []byte("alpha=1\n"), 0o600, "a")
	if err != nil {
		t.Fatal(err)
	}
	vb, err := hostB.Save("/etc/app.conf", []byte("beta=2\n"), 0o600, "b")
	if err != nil {
		t.Fatal(err)
	}
	if va.ID == vb.ID {
		t.Fatalf("expected distinct versions, got same ID %s", va.ID)
	}

	listA, err := hostA.List("/etc/app.conf")
	if err != nil {
		t.Fatal(err)
	}
	if len(listA) != 1 || listA[0].ID != va.ID {
		t.Fatalf("hostA list = %+v, want only %s", listA, va.ID)
	}
	listB, err := hostB.List("/etc/app.conf")
	if err != nil {
		t.Fatal(err)
	}
	if len(listB) != 1 || listB[0].ID != vb.ID {
		t.Fatalf("hostB list = %+v, want only %s", listB, vb.ID)
	}
	if _, _, err := hostA.Get("/etc/app.conf", vb.ID); err == nil {
		t.Fatal("hostA must not read hostB history version")
	}
}
