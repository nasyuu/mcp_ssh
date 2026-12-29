package app

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"mssh/internal/cluster"
	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/host"
)

func TestCoverageFileHelpersPathAndReadOnly(t *testing.T) {
	if pathUnderDest("/a/b", ".") || pathUnderDest("/a/b", "") {
		t.Fatal("empty destination must not match")
	}
	if !pathUnderDest("/a/b", "/a/b") || !pathUnderDest("/x", "/") || pathUnderDest("/ab/x", "/a") {
		t.Fatal("path boundary check failed")
	}

	info := container.Inspect{ReadOnlyRootfs: true, Mounts: []container.Mount{
		{Destination: "/data", RW: true},
		{Destination: "/data", RW: true},
		{Destination: "/data/sub", RW: false},
		{Destination: "/var", RW: true},
	}}
	if ro, reason := pathAndRO(info); !ro || reason != "mount /data/sub is read-only" {
		t.Fatalf("nested ro = %v %q", ro, reason)
	}
	if ro, reason := containerReadOnly(info, "/data/file"); ro || reason != "" {
		t.Fatalf("rw override = %v %q", ro, reason)
	}
	if ro, _ := containerReadOnly(container.Inspect{ReadOnlyRootfs: true}, "/etc/x"); !ro {
		t.Fatal("read-only rootfs not detected")
	}
	if ro, _ := containerReadOnly(container.Inspect{}, "/etc/x"); ro {
		t.Fatal("default container filesystem must be writable")
	}

	mounts := []cluster.PodVolumeMount{
		{Name: "a", MountPath: "/data", ReadOnly: false},
		{Name: "b", MountPath: "/data/sub", ReadOnly: true},
		{Name: "c", MountPath: "/data/sub", ReadOnly: true},
		{Name: "d", MountPath: "/logs", ReadOnly: true},
	}
	if ro, reason := podReadOnly(mounts, "/data/sub/x"); !ro || reason != "mount /data/sub is read-only" {
		t.Fatalf("pod ro = %v %q", ro, reason)
	}
	if ro, reason := podReadOnly(mounts, "/data/x"); ro || reason != "" {
		t.Fatalf("pod rw = %v %q", ro, reason)
	}
	if ro, _ := podReadOnly(nil, "/x"); ro {
		t.Fatal("no mounts must be writable")
	}
	if ro, reason := podReadOnly(mounts, "/"); ro || reason != "" {
		t.Fatalf("pod outside mounts = %v %q", ro, reason)
	}
}

// pathAndRO isolates the call so failures point at the helper.
func pathAndRO(info container.Inspect) (bool, string) {
	return containerReadOnly(info, "/data/sub/file")
}

func TestCoverageFileHelpersErrorClassification(t *testing.T) {
	if got := classifyFileTargetError(host.ErrNotFound); errcode.Code(got) != errcode.CodeHostNotFound {
		t.Fatalf("not found host = %v", got)
	}
	coded := errcode.New(errcode.CodeInvalidArgument, "bad argument")
	if got := classifyFileTargetError(coded); got != coded {
		t.Fatalf("coded error lost: %v", got)
	}
	if got := classifyFileTargetError(errors.New("dial tcp: refused")); errcode.Code(got) != errcode.CodePermissionDenied {
		t.Fatalf("plain host error = %v", got)
	}

	if classifyFileError(nil) != nil {
		t.Fatal("nil error must stay nil")
	}
	if got := classifyFileError(coded); got != coded {
		t.Fatalf("coded file error lost: %v", got)
	}
	cases := []struct {
		err  error
		code string
	}{
		{files.ErrNotAuthorized, errcode.CodePermissionDenied},
		{files.ErrNotAbsolute, errcode.CodeInvalidArgument},
		{files.ErrConflict, errcode.CodeFileConflict},
		{files.ErrValidation, errcode.CodeInvalidArgument},
		{files.ErrLimit, errcode.CodeInvalidArgument},
		{files.ErrUnavailable, errcode.CodeUnavailable},
		{files.ErrReadOnly, errcode.CodePermissionDenied},
		{os.ErrNotExist, errcode.CodeNotFound},
		{os.ErrPermission, errcode.CodePermissionDenied},
		{errors.New("other failure"), errcode.CodeUnavailable},
	}
	for _, tc := range cases {
		if got := classifyFileError(tc.err); errcode.Code(got) != tc.code {
			t.Errorf("classifyFileError(%v) = %v, want code %s", tc.err, got, tc.code)
		}
		if got := classifyFileError(fmt.Errorf("wrapped: %w", tc.err)); errcode.Code(got) != tc.code {
			t.Errorf("wrapped %v = %v, want code %s", tc.err, got, tc.code)
		}
	}
}

func TestCoverageParseFileMode(t *testing.T) {
	cases := []struct {
		in   string
		want os.FileMode
		bad  bool
	}{
		{"", 0o755, false},
		{"  ", 0o755, false},
		{"755", 0o755, false},
		{"0o700", 0o700, false},
		{"1777", 0o1777, false},
		{"10000", 0, true},
		{"abc", 0, true},
		{"-1", 0, true},
	}
	for _, tc := range cases {
		got, err := parseFileMode(tc.in)
		if tc.bad {
			if err == nil {
				t.Errorf("parseFileMode(%q) = %v, want error", tc.in, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("parseFileMode(%q) = %v, %v, want %v", tc.in, got, err, tc.want)
		}
	}
}
