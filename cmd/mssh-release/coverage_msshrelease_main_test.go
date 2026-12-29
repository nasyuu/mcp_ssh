package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCovMid2ReleaseMainKeygenSuccess(t *testing.T) {
	dir := t.TempDir()
	oldArgs := os.Args
	defer func() { os.Args = oldArgs }()
	os.Args = []string{
		"mssh-release", "keygen",
		"-private", filepath.Join(dir, "release.key"),
		"-public", filepath.Join(dir, "release.pub"),
	}
	// A successful subcommand returns normally, so main can be called in process.
	main()
	for _, name := range []string{"release.key", "release.pub"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("keygen did not write %s: %v", name, err)
		}
	}
}

func TestCovMid2ReleaseMainUsageError(t *testing.T) {
	if os.Getenv("MSSH_COV_MID2_RELEASE_USAGE_HELPER") == "1" {
		os.Args = []string{"mssh-release"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCovMid2ReleaseMainUsageError$")
	cmd.Env = append(os.Environ(), "MSSH_COV_MID2_RELEASE_USAGE_HELPER=1")
	out, err := cmd.CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 1 {
		t.Fatalf("usage error exit = %v, output=%s", err, out)
	}
}

func TestCovMid2ReleaseMainUnknownSubcommand(t *testing.T) {
	if os.Getenv("MSSH_COV_MID2_RELEASE_UNKNOWN_HELPER") == "1" {
		os.Args = []string{"mssh-release", "bogus"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCovMid2ReleaseMainUnknownSubcommand$")
	cmd.Env = append(os.Environ(), "MSSH_COV_MID2_RELEASE_UNKNOWN_HELPER=1")
	out, err := cmd.CombinedOutput()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 1 {
		t.Fatalf("unknown subcommand exit = %v, output=%s", err, out)
	}
}
