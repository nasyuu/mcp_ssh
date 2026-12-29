package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

func TestCoverageDirectTransferPathValidation(t *testing.T) {
	df := newDirectFixture(t, "")
	a := unlockDirect(t, df)
	ctx := context.Background()
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	human := df.fixture.human
	src := filepath.Join(df.srcHome, "direct-src.bin")
	if err := os.WriteFile(src, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(df.srcHome, "adir")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(df.dstHome, "existing.bin")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	dstDir := filepath.Join(df.dstHome, "adir")
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		req  app.TransferCopyRequest
		code string
	}{
		{"empty source path", directRequest("", existing), errcode.CodeInvalidArgument},
		{"empty destination path", directRequest(src, ""), errcode.CodeInvalidArgument},
		{"unknown source host", func() app.TransferCopyRequest {
			r := directRequest(src, existing)
			r.Source.Host = "no-such-host"
			return r
		}(), errcode.CodeHostNotFound},
		{"unknown destination host", func() app.TransferCopyRequest {
			r := directRequest(src, existing)
			r.Destination.Host = "no-such-host"
			return r
		}(), errcode.CodeHostNotFound},
		{"missing source", directRequest(filepath.Join(df.srcHome, "missing.bin"), existing), errcode.CodeNotFound},
		{"source is a directory", directRequest(dir, existing), errcode.CodeInvalidArgument},
		{"destination exists", directRequest(src, existing), errcode.CodeFileConflict},
		{"destination is a directory", func() app.TransferCopyRequest {
			r := directRequest(src, dstDir)
			r.Overwrite = true
			return r
		}(), errcode.CodeFileConflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.Files().TransferCopy(ctx, human, tc.req)
			if errcode.Code(err) != tc.code {
				t.Fatalf("error = %v, want code %s", err, tc.code)
			}
		})
	}
	if data, err := os.ReadFile(existing); err != nil || string(data) != "keep" {
		t.Fatalf("rejected transfer modified destination: %q, %v", data, err)
	}

	// A fresh destination exercises publish plus timestamp and bandwidth
	// option handling.
	nested := filepath.Join(df.dstHome, "rate.bin")
	req := directRequest(src, nested)
	req.PreserveTime = true
	req.RateLimit = 2048
	res, err := a.Files().TransferCopy(ctx, human, req)
	if err != nil {
		t.Fatalf("direct transfer with options: %v", err)
	}
	if res.Result.Bytes != int64(len("payload")) {
		t.Fatalf("bytes = %d", res.Result.Bytes)
	}
	data, err := os.ReadFile(nested)
	if err != nil || strings.TrimSpace(string(data)) != "payload" {
		t.Fatalf("destination = %q, %v", data, err)
	}
	if err := os.Remove(nested); err != nil {
		t.Fatal(err)
	}
}
