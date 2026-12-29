package output_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"mssh/internal/output"
)

func TestCovMid2OutputSpoolValidation(t *testing.T) {
	if _, err := output.OpenSpool(output.SpoolOptions{Dir: t.TempDir(), MaxFiles: -1}); !errors.Is(err, output.ErrInvalid) {
		t.Fatalf("negative MaxFiles error = %v, want ErrInvalid", err)
	}
	// A regular file at the spool path makes directory creation fail.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := output.OpenSpool(output.SpoolOptions{Dir: blocker}); err == nil {
		t.Fatal("expected error when spool directory path is a file")
	}
}
