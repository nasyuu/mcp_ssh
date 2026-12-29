package main

import (
	"os"
	"os/exec"
	"testing"
)

func TestCovMid2MainExitsViaCLI(t *testing.T) {
	if os.Getenv("MSSH_COV_MID2_MAIN_HELPER") == "1" {
		os.Args = []string{os.Args[0], "version"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCovMid2MainExitsViaCLI$")
	cmd.Env = append(os.Environ(), "MSSH_COV_MID2_MAIN_HELPER=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("main helper failed: %v\n%s", err, out)
	}
}
