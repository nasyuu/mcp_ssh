package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/storage"
)

func seedDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	st, err := storage.Open(ctx, filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.PutKV(ctx, "greeting", []byte("original")); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"config.yaml":                  "version: 1\n",
		"known_hosts":                  "host ssh-ed25519 AAAA\n",
		"vault.enc":                    "MSHV1\nSECRET",
		"clients/cli-cli.json":         `{"token":"agent-secret"}`,
		"sessions/s1/transcript.jsonl": "line\n",
		"files/history/abc":            "history",
		"audit/mcp/2026.jsonl":         "audit",
	}
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func hasFile(m *Manifest, path string) bool {
	_, ok := findEntry(m, path)
	return ok
}

func TestFullBackupExcludesCredentialsAndRestores(t *testing.T) {
	ctx := context.Background()
	dir := seedDataDir(t)
	out := filepath.Join(dir, "backups")
	now := func() time.Time { return time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC) }
	res, err := Create(ctx, Options{DataDir: dir, OutputDir: out, Kind: KindFull, Version: "1.0.0", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if res.Files < 5 || res.Path == "" {
		t.Fatalf("unexpected result: %+v", res)
	}
	m, err := Verify(ctx, res.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"vault.enc", "clients/cli-cli.json"} {
		if hasFile(m, forbidden) {
			t.Errorf("full backup must not contain %s", forbidden)
		}
	}
	for _, want := range []string{"config.yaml", "state.db", "known_hosts", "sessions/s1/transcript.jsonl", "audit/mcp/2026.jsonl"} {
		if !hasFile(m, want) {
			t.Errorf("full backup missing %s", want)
		}
	}

	// Mutate state and restore.
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("version: 1\n# changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := storage.Open(ctx, filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutKV(ctx, "greeting", []byte("changed")); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	rr, err := Restore(ctx, RestoreOptions{Archive: res.Path, DataDir: dir, BackupDir: out, Version: "1.0.0", Now: func() time.Time { return now().Add(time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	if rr.Snapshot == "" {
		t.Fatal("restore did not take a pre-restore snapshot")
	}
	if _, err := os.Stat(rr.Snapshot); err != nil {
		t.Fatalf("snapshot missing: %v", err)
	}
	// Snapshot captured the pre-restore (changed) state.
	snapshot, err := Verify(ctx, rr.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !hasFile(snapshot, "config.yaml") {
		t.Fatal("snapshot did not include config")
	}
	data, _ := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if string(data) != "version: 1\n" {
		t.Errorf("config not restored: %q", data)
	}
	st, err = storage.Open(ctx, filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	val, err := st.GetKV(ctx, "greeting")
	_ = st.Close()
	if err != nil || string(val) != "original" {
		t.Errorf("state.db not restored: %q %v", val, err)
	}
	// Credentials stayed untouched by full restore.
	cred, _ := os.ReadFile(filepath.Join(dir, "vault.enc"))
	if string(cred) != "MSHV1\nSECRET" {
		t.Errorf("vault.enc modified: %q", cred)
	}
}

func TestKindsScope(t *testing.T) {
	ctx := context.Background()
	dir := seedDataDir(t)
	out := filepath.Join(dir, "backups")
	now := func() time.Time { return time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC) }
	cases := []struct {
		kind   Kind
		want   []string
		forbid []string
	}{
		{KindConfig, []string{"config.yaml"}, []string{"state.db", "vault.enc"}},
		{KindProject, []string{"sessions/s1/transcript.jsonl", "files/history/abc"}, []string{"config.yaml", "state.db"}},
		{KindData, []string{"state.db", "known_hosts", "audit/mcp/2026.jsonl"}, []string{"config.yaml", "vault.enc"}},
		{KindCredentials, []string{"vault.enc", "clients/cli-cli.json"}, []string{"config.yaml", "state.db"}},
	}
	for i, tc := range cases {
		res, err := Create(ctx, Options{DataDir: dir, OutputDir: out, Kind: tc.kind, Now: func() time.Time { return now().Add(time.Duration(i) * time.Minute) }})
		if err != nil {
			t.Fatalf("%s: %v", tc.kind, err)
		}
		m, err := Verify(ctx, res.Path)
		if err != nil {
			t.Fatalf("%s verify: %v", tc.kind, err)
		}
		for _, f := range tc.want {
			if !hasFile(m, f) {
				t.Errorf("%s backup missing %s", tc.kind, f)
			}
		}
		for _, f := range tc.forbid {
			if hasFile(m, f) {
				t.Errorf("%s backup unexpectedly contains %s", tc.kind, f)
			}
		}
		if tc.kind == KindCredentials && !m.Credentials {
			t.Error("credentials archive not marked")
		}
	}
}

func TestVerifyDetectsTamperingAndRestoreIsAtomic(t *testing.T) {
	ctx := context.Background()
	dir := seedDataDir(t)
	res, err := Create(ctx, Options{DataDir: dir, Kind: KindConfig})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0xff
	bad := filepath.Join(dir, "bad.tar.gz")
	if err := os.WriteFile(bad, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(ctx, bad); err == nil {
		t.Fatal("tampered archive verified successfully")
	}
	before, _ := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if _, err := Restore(ctx, RestoreOptions{Archive: bad, DataDir: dir}); err == nil {
		t.Fatal("tampered archive restored")
	}
	after, _ := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if string(before) != string(after) {
		t.Fatal("failed restore modified data directory")
	}
}

func TestParseKindAndList(t *testing.T) {
	if _, err := ParseKind("bogus"); err == nil {
		t.Fatal("expected error")
	}
	ctx := context.Background()
	dir := seedDataDir(t)
	out := filepath.Join(dir, "backups")
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	for i, k := range []Kind{KindConfig, KindData} {
		if _, err := Create(ctx, Options{DataDir: dir, OutputDir: out, Kind: k, Now: func() time.Time { return now.Add(time.Duration(i) * time.Minute) }}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := List(out)
	if err != nil || len(list) != 2 || list[0].Kind != KindConfig || list[1].Kind != KindData {
		t.Fatalf("List = %+v, %v", list, err)
	}
	empty, err := List(filepath.Join(dir, "missing"))
	if err != nil || len(empty) != 0 {
		t.Fatalf("missing List = %+v, %v", empty, err)
	}
}

func TestArchivePathTraversalRejected(t *testing.T) {
	for _, p := range []string{"../evil", "/abs", "a/../../b", "a\\b", "data/x", "manifest.json", ""} {
		if err := safeRel(p); err == nil {
			t.Errorf("safeRel(%q) accepted", p)
		}
	}
	if err := safeRel("sessions/one/file.json"); err != nil {
		t.Errorf("valid path rejected: %v", err)
	}
}

func TestCredentialsOnlyRestore(t *testing.T) {
	ctx := context.Background()
	dir := seedDataDir(t)
	res, err := Create(ctx, Options{DataDir: dir, Kind: KindCredentials})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "vault.enc")); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, RestoreOptions{Archive: res.Path, DataDir: dir}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "vault.enc"))
	if err != nil || !strings.Contains(string(data), "MSHV1") {
		t.Fatalf("vault.enc not restored: %q %v", data, err)
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected")
	}
}
