package skills_test

import (
	"os"
	"path/filepath"
	"testing"

	"mssh/internal/skills"
)

func TestCovMid2SkillsInstallErrors(t *testing.T) {
	// The install root itself is a regular file: MkdirAll must fail.
	root := t.TempDir()
	blocker := filepath.Join(root, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := skills.Install(blocker); err == nil {
		t.Fatal("expected install error when root is a file")
	}

	// A per-skill directory path occupied by a regular file makes the nested
	// MkdirAll fail after the root was created.
	dir := t.TempDir()
	names := skills.Names()
	if len(names) == 0 {
		t.Fatal("no skills shipped")
	}
	if err := os.WriteFile(filepath.Join(dir, names[0]), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := skills.Install(dir); err == nil {
		t.Fatal("expected install error when a skill directory is a file")
	}
}
