package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"testing"
)

func TestInterruptedCopy20GB(t *testing.T) {
	if os.Getenv("MSSH_SCALE") != "1" {
		t.Skip("set MSSH_SCALE=1 for 20 GB local transfer")
	}
	const size = 20_000_000_000
	root := t.TempDir()
	local := newFS(t, root)
	src, dst := root+"/src", root+"/dst"
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	for _, pos := range []int64{0, 1 << 30, 4 << 30, size - 1} {
		if _, err := f.WriteAt([]byte{0xAB}, pos); err != nil {
			t.Fatal(err)
		}
	}
	var previous int64
	for _, stop := range []int64{1 << 30, 4 << 30} {
		ctx, cancel := context.WithCancel(t.Context())
		var first int64
		_, err := Copy(ctx, local, src, local, dst, Options{Resume: true, MaxBytes: size, Progress: func(n int64) {
			if first == 0 {
				first = n
			}
			if n >= stop {
				cancel()
			}
		}})
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("interrupt at %d: %v", stop, err)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatalf("premature publish: %v", err)
		}
		part, err := os.Stat(dst + ".mssh-part")
		if err != nil {
			t.Fatal(err)
		}
		if first <= previous || part.Size() <= previous || part.Size() > stop {
			t.Fatalf("progress %d, part %d", first, part.Size())
		}
		previous = part.Size()
		t.Logf("resumable bytes %d", previous)
	}
	result, err := Copy(t.Context(), local, src, local, dst, Options{Resume: true, MaxBytes: size})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{src, dst} {
		r, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		n, err := io.Copy(h, r)
		_ = r.Close()
		if err != nil || n != size || result.Bytes != size || hex.EncodeToString(h.Sum(nil)) != result.SHA256 {
			t.Fatalf("digest or length mismatch: %d %v", n, err)
		}
	}
	t.Logf("verified %d bytes sha256 %s", result.Bytes, result.SHA256)
}
