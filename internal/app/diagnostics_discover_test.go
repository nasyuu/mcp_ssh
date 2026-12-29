package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"mssh/internal/policy"
	"mssh/internal/wire"
)

func TestLogDiscoveryUnderFilePolicy(t *testing.T) {
	d := localApp(t).Diagnostics()
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, name := range []string{"a.log", "b.log", "c.log", "unrelated.txt"} {
		write(name, "message")
	}
	old := write("0.log", "old")
	if err := os.Chtimes(old, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	conf := write("app.conf", "log_file=/srv/log/file.log # secret")
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	req := wire.LogQueryRequest{Host: "local", Discovery: &wire.LogDiscovery{Mode: "directory", Path: dir, MaxDepth: 2, MaxFiles: 2, MaxAgeMinutes: 90}}
	res, err := d.LogQuery(t.Context(), who, req)
	if err != nil || !res.Truncated || len(res.Locations) != 2 || res.Locations[0].Path != filepath.Join(dir, "a.log") {
		t.Fatalf("%+v %v", res, err)
	}
	for _, bad := range []string{"/", "../outside", "/foo/../etc", "/tmp\nlog"} {
		req.Discovery.Path = bad
		if _, err := d.LogQuery(t.Context(), who, req); err == nil {
			t.Errorf("unsafe path %q", bad)
		}
	}
	req.Discovery = &wire.LogDiscovery{Mode: "config", Path: conf}
	res, err = d.LogQuery(t.Context(), who, req)
	if err != nil || len(res.Locations) != 1 || res.Locations[0].Path != "/srv/log/file.log" || res.Locations[0].Raw != "" {
		t.Fatalf("%+v %v", res, err)
	}
}
