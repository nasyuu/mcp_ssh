package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/transfer"
)

func TestSourceLeaseLostBeforePublication(t *testing.T) {
	root := t.TempDir()
	fs, err := files.NewLocal([]string{root}, root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fs.Close() }()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	for p, v := range map[string]string{src: "payload", dst: "original"} {
		if err := os.WriteFile(p, []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	checked := false
	guarded := checkedDestination{FS: fs, check: func() error {
		checked = true
		return errcode.ErrPermissionDenied
	}}
	_, err = transfer.Copy(t.Context(), fs, src, guarded, dst, transfer.Options{Overwrite: true})
	if !checked || !errors.Is(err, errcode.ErrPermissionDenied) {
		t.Fatalf("missing final check: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "original" {
		t.Fatalf("target replaced: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 2 {
		t.Fatalf("temporary file leak: %v", err)
	}
}
