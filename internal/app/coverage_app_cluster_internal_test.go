package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/cluster"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

func TestCoverageClusterQuoteAndResourceRef(t *testing.T) {
	if got := shellQuote("a'b c"); got != `'a'\''b c'` {
		t.Fatalf("shellQuote = %q", got)
	}
	if got := containerQuote([]string{"rm", "-f", "a b"}); !strings.Contains(got, "a b") {
		t.Fatalf("containerQuote = %q", got)
	}
	cases := []struct {
		name string
		req  wire.ClusterRequest
		want cluster.ResourceRef
	}{
		{"kind", wire.ClusterRequest{Kind: "pod", Name: "p1"}, cluster.ResourceRef{Kind: "pod", Name: "p1"}},
		{"resource kind", wire.ClusterRequest{ResourceKind: "svc", ResourceName: "web"}, cluster.ResourceRef{Kind: "svc", Name: "web"}},
		{"workload", wire.ClusterRequest{WorkloadKind: "deployment", WorkloadName: "api"}, cluster.ResourceRef{Kind: "deployment", Name: "api"}},
		{"service", wire.ClusterRequest{Service: "web"}, cluster.ResourceRef{Kind: "service"}},
		{"pod", wire.ClusterRequest{Pod: "p2"}, cluster.ResourceRef{Kind: "pod", Name: "p2"}},
		{"all", wire.ClusterRequest{Kind: "pod", Name: "p", AllNamespaces: true, Limit: 5, Continue: "tok", Selector: "a=b", FieldSelector: "status.phase=Running"}, cluster.ResourceRef{Kind: "pod", Name: "p", AllNamespaces: true, Limit: 5, Continue: "tok", Selector: "a=b", FieldSelector: "status.phase=Running"}},
	}
	for _, tc := range cases {
		if got := resourceRef(tc.req); got != tc.want {
			t.Errorf("%s: resourceRef = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestCoverageClusterRedactionHelpers(t *testing.T) {
	redact := func(s string) string { return strings.ReplaceAll(s, "secret", "[X]") }
	var value any = map[string]any{
		"plain":  "secret value",
		"nested": map[string]any{"deep": "secret deep"},
		"list":   []any{"secret item", 42, []any{"secret nested"}},
		"number": 7,
	}
	redactAnyMap(value, redact)
	encoded, _ := json.Marshal(value)
	if strings.Contains(string(encoded), "secret") || !strings.Contains(string(encoded), "[X]") {
		t.Fatalf("redactAnyMap = %s", encoded)
	}
	// Non-map and non-slice values are ignored without panicking.
	redactAnyMap("secret", redact)
	redactAnyMap(3, redact)

	diag := &cluster.PodDiagnosis{
		Logs:     []cluster.PodLogsResult{{Text: "secret log", Error: "secret err"}},
		Previous: []cluster.PodLogsResult{{Text: "secret prev", Error: "secret perr"}},
		Findings: []cluster.Finding{{Summary: "secret finding", Evidence: []string{"secret evidence"}}},
		Events:   []map[string]any{{"message": "secret event", "nested": map[string]any{"x": "secret"}}},
	}
	redactDiagnosis(diag, redact)
	raw, _ := json.Marshal(diag)
	if strings.Contains(string(raw), "secret") {
		t.Fatalf("redactDiagnosis left secrets: %s", raw)
	}
	// Events are stored as []map[string]any; the generic redactor handles maps
	// inside a slice.
	if diag.Events[0]["message"] != "[X] event" {
		t.Fatalf("event not redacted: %+v", diag.Events)
	}

	trace := &cluster.IngressTrace{
		Issues: []cluster.Finding{{Summary: "secret issue", Evidence: []string{"secret e"}}},
		Nodes:  []cluster.TraceNode{{Details: "secret node"}},
		Chain:  []cluster.Relation{{Details: "secret edge"}},
	}
	redactTrace(trace, redact)
	raw, _ = json.Marshal(trace)
	if strings.Contains(string(raw), "secret") {
		t.Fatalf("redactTrace left secrets: %s", raw)
	}
}

func TestCoverageClusterConfigMapHistory(t *testing.T) {
	dir := t.TempDir()
	a := &App{opts: Options{DataDir: dir}}
	c := newCluster(a)
	target := cluster.Target{Host: "node/1", Namespace: "ns x"}
	path := c.historyPath("configmap", target, "my.config")
	if !strings.HasPrefix(filepath.Base(path), "configmap-node_1-ns_x-my.config") {
		t.Fatalf("history path = %s", path)
	}
	if sanitizeFile("") != "_" {
		t.Fatal("empty sanitize")
	}
	if snaps, err := c.loadHistory("configmap", target, "my.config"); err != nil || len(snaps) != 0 {
		t.Fatalf("missing history = %+v, %v", snaps, err)
	}
	snap := configMapSnapshot{Name: "my.config", Namespace: "ns x", Data: map[string]string{"k": "v"}, ResourceVersion: "1", CreatedAt: time.Now().UTC()}
	if err := c.appendHistory("configmap", target, snap); err != nil {
		t.Fatalf("append history = %v", err)
	}
	// The store keeps only the newest 50 snapshots.
	for i := 0; i < 52; i++ {
		snap.ResourceVersion = strings.Repeat("v", i+1)
		if err := c.appendHistory("configmap", target, snap); err != nil {
			t.Fatalf("append %d = %v", i, err)
		}
	}
	snaps, err := c.loadHistory("configmap", target, "my.config")
	if err != nil || len(snaps) != 50 {
		t.Fatalf("history length = %d, %v", len(snaps), err)
	}
	if snaps[len(snaps)-1].ResourceVersion != strings.Repeat("v", 52) {
		t.Fatalf("newest snapshot = %q", snaps[len(snaps)-1].ResourceVersion)
	}
	// Malformed history is reported as an internal error.
	badPath := c.historyPath("configmap", target, "bad")
	if err := os.WriteFile(badPath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.loadHistory("configmap", target, "bad"); errcode.Code(err) != errcode.CodeInternal {
		t.Fatalf("bad history = %v", err)
	}
	if err := c.appendHistory("configmap", target, configMapSnapshot{Name: "bad"}); errcode.Code(err) != errcode.CodeInternal {
		t.Fatalf("append to bad history = %v", err)
	}
}
