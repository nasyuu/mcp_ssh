package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// covMid2FakeGo writes a POSIX shell script that emits the given test2json
// lines and exits 0.
func covMid2FakeGo(t *testing.T, lines string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture is POSIX-only")
	}
	script := filepath.Join(t.TempDir(), "go")
	body := "#!/bin/sh\ncat <<'EOF'\n" + lines + "\nEOF\nexit 0\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestCovMid2AcceptanceMainRun(t *testing.T) {
	lines := `{"Action":"run","Package":"pkg/a","Test":"TestOne"}` + "\n" +
		`{"Action":"pass","Package":"pkg/a","Test":"TestOne","Elapsed":0.01}`
	goBin := covMid2FakeGo(t, lines)
	outDir := filepath.Join(t.TempDir(), "acceptance")
	oldArgs := os.Args
	defer func() { os.Args = oldArgs }()
	os.Args = []string{"mssh-acceptance", "-suite", "ssh", "-go", goBin, "-out", outDir}
	// Passing suites make main return normally (exit code 0), so the entry
	// point can be exercised in process.
	main()
	for _, name := range []string{"acceptance.json", "acceptance.md", "acceptance.xml"} {
		if _, err := os.Stat(filepath.Join(outDir, name)); err != nil {
			t.Fatalf("missing report %s: %v", name, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(outDir, "acceptance.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rep Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Summary.Passed != 1 || rep.Summary.Failed != 0 {
		t.Fatalf("summary = %+v", rep.Summary)
	}
}

func TestCovMid2AcceptanceMainInvalidSuite(t *testing.T) {
	if os.Getenv("MSSH_COV_MID2_ACCEPTANCE_BAD_HELPER") == "1" {
		os.Args = []string{"mssh-acceptance", "-suite", "bogus", "-out", filepath.Join(os.TempDir(), "mssh-acceptance-cov-mid2-invalid")}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCovMid2AcceptanceMainInvalidSuite$")
	cmd.Env = append(os.Environ(), "MSSH_COV_MID2_ACCEPTANCE_BAD_HELPER=1")
	out, err := cmd.CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 2 {
		t.Fatalf("invalid suite exit = %v, output=%s", err, out)
	}
}
