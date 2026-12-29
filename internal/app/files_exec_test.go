package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/policy"
)

const fakeDockerFilesScript = `#!/bin/sh
case "$1 $2" in
  "version --format") echo "24.0.7" ;;
  "context show") echo "default" ;;
  "info --format") echo "false" ;;
  "compose version") echo "v2.24.0" ;;
  "inspect web")
    printf '[{"Id":"abc","Name":"/web","Config":{"Image":"nginx:1.25"},"State":{"Status":"running","Running":true},"ReadOnlyRootfs":false,"Mounts":[{"Type":"bind","Source":"/srv/ro","Destination":"%s","RW":false},{"Type":"bind","Source":"/srv/rw","Destination":"%s","RW":true}]}]' "$RO_DIR" "$RW_DIR"
    ;;
  exec*)
    shift
    shift
    while [ $# -gt 0 ]; do
      case "$1" in
        -i|-t|-it) shift ;;
        -u|-w|-e|-n|-c|--as) shift 2 ;;
        --) shift; break ;;
        *) break ;;
      esac
    done
    if [ "$1" = "web" ]; then shift; fi
    exec "$@"
    ;;
  *) echo "" ;;
esac
`

func installFakeBin(t *testing.T, name, script string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

func TestFilesContainerStoreLifecycleAndReadOnlyMount(t *testing.T) {
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	roDir := filepath.Join(root, "ro")
	rwDir := filepath.Join(root, "rw")
	for _, d := range []string{roDir, rwDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("RO_DIR", roDir)
	t.Setenv("RW_DIR", rwDir)
	installFakeBin(t, "docker", fakeDockerFilesScript)

	a := localApp(t)
	ctx := context.Background()
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	target := Target{Host: "local", Container: "web", Path: filepath.Join(rwDir, "note.txt")}

	if _, err := a.Files().Edit(ctx, who, FileEditRequest{Target: target, Overwrite: true, Content: []byte("hello-container\n")}); err != nil {
		t.Fatalf("container write: %v", err)
	}
	entry, err := a.Files().Stat(ctx, who, FileHistoryRequest{Target: target})
	if err != nil || entry.Size != int64(len("hello-container\n")) || entry.Kind != "file" {
		t.Fatalf("container stat = %+v, %v", entry, err)
	}
	pv, err := a.Files().Preview(ctx, who, FilePreviewRequest{Target: target, Mode: "head", Lines: 5})
	if err != nil || !strings.Contains(pv.Content, "hello-container") {
		t.Fatalf("container preview = %+v, %v", pv, err)
	}
	if err := a.Files().Move(ctx, who, FileMoveRequest{
		From: target, To: Target{Host: "local", Container: "web", Path: filepath.Join(rwDir, "moved.txt")}, Overwrite: true,
	}); err != nil {
		t.Fatalf("container move: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rwDir, "moved.txt")); err != nil {
		t.Fatalf("container move did not reach the fake runtime filesystem: %v", err)
	}

	roTarget := Target{Host: "local", Container: "web", Path: filepath.Join(roDir, "blocked.txt")}
	_, err = a.Files().Edit(ctx, who, FileEditRequest{Target: roTarget, Overwrite: true, Content: []byte("x")})
	if errcode.Code(err) != errcode.CodePermissionDenied || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("read-only container write error = %v, code %s", err, errcode.Code(err))
	}
	if _, err := os.Stat(roTarget.Path); !os.IsNotExist(err) {
		t.Fatalf("read-only write created a file: %v", err)
	}

	bad := Target{Host: "local", Container: "web", Runtime: "podman", Path: target.Path}
	if _, err := a.Files().Stat(ctx, who, FileHistoryRequest{Target: bad}); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("missing runtime error = %v, code %s", err, errcode.Code(err))
	}
}

const fakeKubectlFilesScript = `#!/bin/sh
case "$1" in
  exec)
    shift
    # skip the pod name and the -n/-c/--as/-i/-t options up to --.
    shift
    while [ $# -gt 0 ]; do
      case "$1" in
        -n|-c|--as) shift 2 ;;
        -i|-t|-it) shift ;;
        --) shift; break ;;
        *) shift ;;
      esac
    done
    exec "$@"
    ;;
  get)
    printf '{"items":[{"metadata":{"name":"app-0","namespace":"ns"},"spec":{"containers":[{"name":"app","volumeMounts":[{"name":"ro","mountPath":"%s","readOnly":true},{"name":"rw","mountPath":"%s","readOnly":false}]}]}}]}' "$RO_DIR" "$RW_DIR"
    ;;
  *) echo "" ;;
esac
`

func TestFilesPodStoreLifecycleAndMissingContainer(t *testing.T) {
	installFakeBin(t, "kubectl", fakeKubectlFilesScript)
	a := localApp(t)
	ctx := context.Background()
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	roDir := filepath.Join(root, "ro")
	rwDir := filepath.Join(root, "rw")
	for _, d := range []string{roDir, rwDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("RO_DIR", roDir)
	t.Setenv("RW_DIR", rwDir)
	dir := t.TempDir()
	target := Target{Host: "local", Pod: "app-0", Namespace: "ns", Container: "app", Path: filepath.Join(dir, "pod.txt")}

	if _, err := a.Files().Edit(ctx, who, FileEditRequest{Target: target, Overwrite: true, Content: []byte("pod-data\n")}); err != nil {
		t.Fatalf("pod write: %v", err)
	}
	pv, err := a.Files().Preview(ctx, who, FilePreviewRequest{Target: target, Mode: "lines", FromLine: 1, ToLine: 2})
	if err != nil || !strings.Contains(pv.Content, "pod-data") {
		t.Fatalf("pod preview = %+v, %v", pv, err)
	}
	if _, err := a.Files().Edit(ctx, who, FileEditRequest{
		Target:    Target{Host: "local", Pod: "app-0", Namespace: "ns", Container: "app", Path: filepath.Join(dir, "second.txt")},
		Overwrite: true, Content: []byte("second"),
	}); err != nil {
		t.Fatalf("second pod write: %v", err)
	}
	roTarget := Target{Host: "local", Pod: "app-0", Namespace: "ns", Container: "app", Path: filepath.Join(roDir, "blocked.txt")}
	if _, err := a.Files().Edit(ctx, who, FileEditRequest{Target: roTarget, Overwrite: true, Content: []byte("x")}); errcode.Code(err) != errcode.CodePermissionDenied || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("read-only pod write error = %v, code %s", err, errcode.Code(err))
	}
	rwTarget := Target{Host: "local", Pod: "app-0", Namespace: "ns", Container: "app", Path: filepath.Join(rwDir, "ok.txt")}
	if _, err := a.Files().Edit(ctx, who, FileEditRequest{Target: rwTarget, Overwrite: true, Content: []byte("ok")}); err != nil {
		t.Fatalf("writable pod mount write: %v", err)
	}
}
