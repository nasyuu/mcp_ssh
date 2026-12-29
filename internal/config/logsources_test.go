package config

import (
	"path/filepath"
	"testing"
)

func TestLogSourcesDirectory(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "logsources", "app.yaml"), "log_profiles: []\n")
	if _, err := NewLoader(LoaderOptions{DataDir: dir}).Load(ctx); err != nil {
		t.Fatal(err)
	}
}
