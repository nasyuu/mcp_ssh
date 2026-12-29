package skills_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/skills"
)

func TestShipsSixSkillsWithFrontMatter(t *testing.T) {
	want := []string{"mssh", "mssh-debug", "mssh-deployment", "mssh-environment-check", "mssh-k8s-diagnosis", "mssh-log-analysis"}
	if got := skills.Names(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("names = %v", got)
	}
	for _, n := range want {
		text, err := skills.Read(n)
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		if !strings.HasPrefix(text, "---\nname: "+n+"\ndescription: ") || !strings.Contains(text, "MSSH") {
			t.Fatalf("%s: missing front matter or MSSH reference:\n%s", n, text[:80])
		}
		if !strings.Contains(text, "\n# ") {
			t.Fatalf("%s: no heading", n)
		}
		if d, err := skills.Describe(n); err != nil || d == "" {
			t.Fatalf("%s describe: %q %v", n, d, err)
		}
	}
	if _, err := skills.Read("nope"); err == nil {
		t.Fatal("unknown skill must fail")
	}
	if _, err := skills.Describe("nope"); err == nil {
		t.Fatal("describe of unknown skill must fail")
	}
}

func TestInstallWritesOnlyChangedFiles(t *testing.T) {
	dir := t.TempDir()
	written, err := skills.Install(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(written) != 6 {
		t.Fatalf("first install wrote %d files", len(written))
	}
	for _, p := range written {
		if filepath.Dir(filepath.Dir(p)) != dir || filepath.Base(p) != "SKILL.md" {
			t.Fatalf("unexpected path %s", p)
		}
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm() != 0o644 {
			t.Fatalf("mode of %s: %v %v", p, info, err)
		}
	}
	written, err = skills.Install(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(written) != 0 {
		t.Fatalf("second install rewrote %v", written)
	}
	// a user edit is preserved until the shipped text changes? No: shipped
	// skills are regenerated, but the file is only rewritten when it differs.
	target := filepath.Join(dir, "mssh", "SKILL.md")
	if err := os.WriteFile(target, []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	written, err = skills.Install(dir)
	if err != nil || len(written) != 1 || written[0] != target {
		t.Fatalf("edited file must be restored: %v %v", written, err)
	}
}
