package backup

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"mssh/internal/storage"
)

func TestModularBackup(t *testing.T) {
	dir := seedDataDir(t)
	ctx := context.Background()
	want := []string{"hosts/example.yaml", "clients/example.yml", "logsources/app.yaml"}
	for _, rel := range want {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []Kind{KindConfig, KindFull} {
		r, err := Create(ctx, Options{DataDir: dir, Kind: kind})
		if err != nil {
			t.Fatal(err)
		}
		m, err := Verify(ctx, r.Path)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range want {
			if !hasFile(m, path) {
				t.Errorf("%s missing %s", kind, path)
			}
		}
		if hasFile(m, "clients/cli-cli.json") {
			t.Fatal("token included")
		}
	}
}
func TestSnapshotSpecialPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("question mark illegal in Windows file names")
	}
	dir := seedDataDir(t)
	src := filepath.Join(dir, "a?b#c%")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "state.db"), filepath.Join(src, "state.db")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	dst := filepath.Join(dir, "snapshot.db")
	if err := snapshotDB(ctx, filepath.Join(src, "state.db"), dst); err != nil {
		t.Fatal(err)
	}
	st, err := storage.Open(ctx, dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			t.Errorf("close snapshot: %v", err)
		}
	}()
	if value, err := st.GetKV(ctx, "greeting"); err != nil || string(value) != "original" {
		t.Fatalf("snapshot: %s %v", value, err)
	}
}
