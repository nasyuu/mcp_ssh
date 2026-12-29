package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/files"
)

type retryOpenFS struct {
	files.FS
	fail  int
	err   error
	calls int
}

func (f *retryOpenFS) OpenRead(ctx context.Context, p string) (io.ReadCloser, error) {
	f.calls++
	if f.fail > 0 {
		f.fail--
		return nil, f.err
	}
	return f.FS.OpenRead(ctx, p)
}

type cancelOnOpenFS struct {
	files.FS
	cancel context.CancelFunc
	calls  int
}

func (f *cancelOnOpenFS) OpenRead(ctx context.Context, p string) (io.ReadCloser, error) {
	f.calls++
	f.cancel()
	return nil, errors.New("transient failure")
}

type growFS struct {
	files.FS
}

func (g growFS) Stat(ctx context.Context, p string, follow bool) (files.Entry, error) {
	e, err := g.FS.Stat(ctx, p, follow)
	if err == nil && e.Kind == files.KindFile {
		e.Size = 3
	}
	return e, err
}

func (g growFS) OpenRead(ctx context.Context, p string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("abcdef")), nil
}

type shortWriteFS struct {
	files.FS
}

func (s shortWriteFS) Write(ctx context.Context, p string, r io.Reader, opt files.WriteOptions) (int64, error) {
	n, err := s.FS.Write(ctx, p, r, opt)
	return n - 1, err
}

type failWriteFS struct {
	files.FS
	err error
}

func (f failWriteFS) Write(ctx context.Context, p string, r io.Reader, opt files.WriteOptions) (int64, error) {
	return 0, f.err
}

type prepareFS struct {
	files.FS
	offset int64
	err    error
	calls  int
}

func (p *prepareFS) PrepareResume(ctx context.Context, path string, offset int64) error {
	p.calls++
	p.offset = offset
	return p.err
}

func TestCoverageCopyReaderAndDiscardPartial(t *testing.T) {
	root := t.TempDir()
	fs := newFS(t, root)
	ctx := context.Background()
	data := []byte("copy-reader-data")
	res, err := CopyReader(ctx, bytes.NewReader(data), fs, root+"/one.txt", Options{Mode: 0o640, Progress: func(int64) {}})
	if err != nil {
		t.Fatalf("copy reader: %v", err)
	}
	sum := sha256.Sum256(data)
	if res.Bytes != int64(len(data)) || res.SHA256 != hex.EncodeToString(sum[:]) || res.DestPath != root+"/one.txt" {
		t.Fatalf("result = %+v", res)
	}
	if info, err := os.Stat(root + "/one.txt"); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v, %v", info, err)
	}
	if _, err := CopyReader(ctx, &errorAfterReader{data: "abc"}, fs, root+"/short.txt", Options{}); err == nil {
		t.Fatal("reader error not propagated")
	}
	left, _ := filepath.Glob(root + "/short.txt.mssh-part-*")
	if len(left) != 0 {
		t.Fatalf("stage left after reader error: %v", left)
	}
	if _, err := CopyReader(ctx, strings.NewReader("0123456789"), fs, root+"/limit.txt", Options{MaxBytes: 4}); !errors.Is(err, files.ErrLimit) {
		t.Fatalf("limit = %v", err)
	}
	left, _ = filepath.Glob(root + "/limit.txt.mssh-part-*")
	if len(left) != 0 {
		t.Fatalf("stage left after limit: %v", left)
	}
	// A missing destination directory makes the staged write fail.
	if _, err := CopyReader(ctx, strings.NewReader("x"), fs, root+"/missing-dir/x.txt", Options{}); err == nil {
		t.Fatal("write into missing dir should fail")
	}

	opt := Options{}
	if err := opt.DiscardPartial(ctx, fs, root+"/x"); !errors.Is(err, files.ErrNotAuthorized) {
		t.Fatalf("discard without resume = %v", err)
	}
	opt.IsolateResume()
	if !opt.Resume || opt.partSuffix == "" {
		t.Fatal("IsolateResume did not set resume options")
	}
	if err := opt.DiscardPartial(ctx, fs, root+"/missing"); err != nil {
		t.Fatalf("discard missing = %v", err)
	}
	part := partialPath(root+"/d", true) + opt.partSuffix
	if err := os.WriteFile(part, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := opt.DiscardPartial(ctx, fs, root+"/d"); err != nil {
		t.Fatalf("discard file = %v", err)
	}
	if _, err := os.Stat(part); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial still exists: %v", err)
	}
	if err := os.Mkdir(part, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := opt.DiscardPartial(ctx, fs, root+"/d"); !errors.Is(err, files.ErrNotAuthorized) {
		t.Fatalf("discard dir = %v", err)
	}
}

type errorAfterReader struct {
	data string
	sent bool
}

func (r *errorAfterReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, r.data), nil
	}
	return 0, errors.New("read failed")
}

func TestCoverageCopyResumeAndRetryBranches(t *testing.T) {
	root := t.TempDir()
	fs := newFS(t, root)
	ctx := context.Background()
	mustWrite := func(p, data string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(root+"/src", "abcdef")
	// Retry: the first attempt fails at OpenRead and the second succeeds.
	rf := &retryOpenFS{FS: fs, fail: 1, err: errors.New("transient")}
	res, err := Copy(ctx, rf, root+"/src", fs, root+"/retry.txt", Options{Retry: 1})
	if err != nil || rf.calls != 2 || res.Bytes != 6 {
		t.Fatalf("retry = %+v, %v, calls=%d", res, err, rf.calls)
	}
	// Retry loop stops when the context is canceled between attempts.
	cctx, cancel := context.WithCancel(ctx)
	cf := &cancelOnOpenFS{FS: fs, cancel: cancel}
	if _, err := Copy(cctx, cf, root+"/src", fs, root+"/canceled.txt", Options{Retry: 3}); err == nil || cf.calls != 1 {
		t.Fatalf("canceled retry = %v calls=%d", err, cf.calls)
	}
	// A conflict is not retried.
	rf2 := &retryOpenFS{FS: fs, fail: 1, err: files.ErrConflict}
	if _, err := Copy(ctx, rf2, root+"/src", fs, root+"/conflict.txt", Options{Retry: 3}); !errors.Is(err, files.ErrConflict) || rf2.calls != 1 {
		t.Fatalf("conflict retry = %v calls=%d", err, rf2.calls)
	}
	// Validation errors on the source are surfaced.
	if _, err := Copy(ctx, fs, root+"/missing-src", fs, root+"/x", Options{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing source = %v", err)
	}
	if err := os.Mkdir(root+"/dirsrc", 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Copy(ctx, fs, root+"/dirsrc", fs, root+"/x", Options{}); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("directory source = %v", err)
	}
	// PreserveMode, PreserveTime and an explicit Mode.
	now := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(root+"/src", now, now); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root+"/src", 0o751); err != nil {
		t.Fatal(err)
	}
	if _, err := Copy(ctx, fs, root+"/src", fs, root+"/sub/preserve", Options{PreserveMode: true, PreserveTime: true}); err != nil {
		t.Fatalf("preserve copy: %v", err)
	}
	if info, err := os.Stat(root + "/sub/preserve"); err != nil || info.Mode().Perm() != 0o751 {
		t.Fatalf("preserved mode = %v, %v", info, err)
	}
	if info, err := os.Stat(root + "/sub/preserve"); err != nil || now.Sub(info.ModTime()).Abs() > time.Second {
		t.Fatalf("preserved time = %v, %v", info.ModTime(), err)
	}
	if _, err := Copy(ctx, fs, root+"/src", fs, root+"/mode-override", Options{Mode: 0o600, PreserveMode: true}); err != nil {
		t.Fatalf("mode override copy: %v", err)
	}
	if info, err := os.Stat(root + "/mode-override"); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("override mode = %v, %v", info, err)
	}
	// Resume with a mismatching partial prefix restarts from zero.
	mustWrite(root+"/resume-dst.mssh-part", "XXcdef")
	res, err = Copy(ctx, fs, root+"/src", fs, root+"/resume-dst", Options{Resume: true})
	if err != nil || res.Bytes != 6 || res.SHA256 == "" {
		t.Fatalf("restarted resume = %+v, %v", res, err)
	}
	if got, _ := os.ReadFile(root + "/resume-dst"); string(got) != "abcdef" {
		t.Fatalf("restarted content = %q", got)
	}
	// Resume with a partial larger than the source starts over.
	mustWrite(root+"/big-dst.mssh-part", "0123456789")
	if _, err := Copy(ctx, fs, root+"/src", fs, root+"/big-dst", Options{Resume: true}); err != nil {
		t.Fatalf("oversized partial resume: %v", err)
	}
	// A non-file partial is rejected.
	if err := os.Mkdir(root+"/dir-dst.mssh-part", 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Copy(ctx, fs, root+"/src", fs, root+"/dir-dst", Options{Resume: true}); !errors.Is(err, files.ErrConflict) {
		t.Fatalf("directory partial = %v", err)
	}
	// IsolateResume: complete prefix + PrepareResume stage + append.
	opt := Options{}
	opt.IsolateResume()
	part := partialPath(root+"/staged", true) + opt.partSuffix
	mustWrite(part, "abc")
	pf := &prepareFS{FS: fs}
	res, err = Copy(ctx, fs, root+"/src", pf, root+"/staged", opt)
	if err != nil || pf.calls != 1 || pf.offset != 3 || res.Bytes != 6 {
		t.Fatalf("staged resume = %+v, %v, prepare calls=%d offset=%d", res, err, pf.calls, pf.offset)
	}
	if got, _ := os.ReadFile(root + "/staged"); string(got) != "abcdef" {
		t.Fatalf("staged content = %q", got)
	}
	// PrepareResume failure aborts the copy.
	opt2 := Options{}
	opt2.IsolateResume()
	pf2 := &prepareFS{FS: fs, err: errors.New("prepare failed")}
	if _, err := Copy(ctx, fs, root+"/src", pf2, root+"/staged2", opt2); err == nil || !strings.Contains(err.Error(), "prepare failed") {
		t.Fatalf("prepare failure = %v", err)
	}
	// Source that grows between Stat and read is rejected as a conflict.
	if _, err := Copy(ctx, growFS{fs}, root+"/src", fs, root+"/grow.txt", Options{}); !errors.Is(err, files.ErrConflict) {
		t.Fatalf("growing source = %v", err)
	}
	// Short writes are reported.
	if _, err := Copy(ctx, fs, root+"/src", shortWriteFS{fs}, root+"/short.txt", Options{}); err == nil || !strings.Contains(err.Error(), "short write") {
		t.Fatalf("short write = %v", err)
	}
	// Write failures propagate.
	if _, err := Copy(ctx, fs, root+"/src", failWriteFS{FS: fs, err: errors.New("disk full")}, root+"/fail.txt", Options{}); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("write failure = %v", err)
	}
	// Cancellation with a rate limit interrupts throttling.
	rctx, rcancel := context.WithCancel(ctx)
	rcancel()
	if _, err := Copy(rctx, fs, root+"/src", fs, root+"/rated.txt", Options{RateLimit: 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled rate-limited copy = %v", err)
	}
}

func TestCoverageTransferHelpers(t *testing.T) {
	root := t.TempDir()
	fs := newFS(t, root)
	ctx := context.Background()
	if err := os.WriteFile(root+"/data", []byte("abcd"), 0o600); err != nil {
		t.Fatal(err)
	}
	good := sha256.Sum256([]byte("abcd"))
	goodSum := hex.EncodeToString(good[:])
	if err := verifyPartial(ctx, fs, root+"/data", 4, goodSum); err != nil {
		t.Fatalf("verify partial ok: %v", err)
	}
	if err := verifyPartial(ctx, fs, root+"/data", 4, strings.Repeat("0", 64)); !errors.Is(err, files.ErrConflict) {
		t.Fatalf("verify partial mismatch = %v", err)
	}
	if err := verifyPartial(ctx, fs, root+"/data", 3, goodSum); !errors.Is(err, files.ErrConflict) {
		t.Fatalf("verify partial length mismatch = %v", err)
	}
	if err := verifyPartial(ctx, fs, root+"/missing", 4, goodSum); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verify partial missing = %v", err)
	}
	// verifyPrefix compares source and partial and positions the digest.
	hs := sha256.New()
	ok, err := verifyPrefix(ctx, strings.NewReader("abcdef"), hs, fs, root+"/data", 4)
	if err != nil || !ok {
		t.Fatalf("verify prefix = %v, %v", ok, err)
	}
	if hex.EncodeToString(hs.Sum(nil)) != goodSum {
		t.Fatalf("prefix digest = %x", hs.Sum(nil))
	}
	if ok, err := verifyPrefix(ctx, strings.NewReader("abXd"), sha256.New(), fs, root+"/data", 4); err != nil || ok {
		t.Fatalf("verify prefix mismatch = %v, %v", ok, err)
	}
	if ok, err := verifyPrefix(ctx, strings.NewReader("ab"), sha256.New(), fs, root+"/data", 4); err == nil || ok {
		t.Fatalf("short source prefix = %v, %v", ok, err)
	}
	if ok, err := verifyPrefix(ctx, strings.NewReader("abcdef"), sha256.New(), fs, root+"/missing", 4); err == nil || ok {
		t.Fatalf("missing prefix part = %v, %v", ok, err)
	}
	// dirOf roots and empty paths.
	if dirOf("/a") != "/" || dirOf("/a/b") != "/a" || dirOf("relative") != "" {
		t.Fatal("dirOf mismatch")
	}
	if !isNotFound(os.ErrNotExist) || isNotFound(nil) || isNotFound(errors.New("x")) {
		t.Fatal("isNotFound mismatch")
	}
	// writeStreamFull hash errors when the supplied writer lacks Sum.
	if _, _, err := writeStreamFull(ctx, strings.NewReader("x"), fs, root+"/bad-hash", 0o600, Options{}, &noSumWriter{}, 0, false); err == nil || !strings.Contains(err.Error(), "internal hash error") {
		t.Fatalf("no-sum hash = %v", err)
	}
	// write failure during a progress-reporting stream.
	if _, _, err := writeStreamFull(ctx, strings.NewReader("abc"), failWriteFS{FS: fs, err: errors.New("write boom")}, root+"/fail-stream", 0o600, Options{Progress: func(int64) {}}, &noSumWriter{}, 0, false); err == nil {
		t.Fatal("write failure not reported")
	}
}

type noSumWriter struct{}

func (*noSumWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestCoverageManagerOwnershipAndStateErrors(t *testing.T) {
	if Owner(context.Background()) != "" {
		t.Fatal("background context has an owner")
	}
	ctx := WithOwner(context.Background(), "reg-1")
	if Owner(ctx) != "reg-1" {
		t.Fatal("owner lost")
	}
	m := NewManager()
	// Submit rejects a missing runner.
	if _, err := m.Submit(JobSpec{}); err == nil {
		t.Fatal("submit without runner succeeded")
	}
	job, err := m.Submit(JobSpec{
		Owner: "reg-1",
		Kind:  "copy",
		Run: func(context.Context, func(int64, int64)) (Result, error) {
			return Result{Bytes: 1, SHA256: "x"}, nil
		},
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if !job.OwnedBy(ctx) || job.OwnedBy(WithOwner(context.Background(), "reg-2")) || job.OwnedBy(context.Background()) {
		t.Fatal("OwnedBy mismatch")
	}
	if final, err := m.Wait(context.Background(), job.ID); err != nil || final.Status != StatusCompleted {
		t.Fatalf("wait = %+v, %v", final, err)
	}
	if got := m.List(""); len(got) != 1 {
		t.Fatalf("list all = %d", len(got))
	}
	if got := m.List(StatusPaused); len(got) != 0 {
		t.Fatalf("list paused = %d", len(got))
	}
	if _, err := m.Pause(job.ID); err == nil || !strings.Contains(err.Error(), "completed") {
		t.Fatalf("pause completed = %v", err)
	}
	if _, err := m.Resume(job.ID); err == nil || !strings.Contains(err.Error(), "completed") {
		t.Fatalf("resume completed = %v", err)
	}
	if _, err := m.Cancel(job.ID); err == nil {
		t.Fatal("cancel completed succeeded")
	}
	if _, err := m.Resume("missing"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("resume missing = %v", err)
	}
	if _, err := m.Cancel("missing"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("cancel missing = %v", err)
	}
	if _, err := m.Wait(context.Background(), "missing"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("wait missing = %v", err)
	}
	// A job with an owner of "" is owned by nobody.
	anon, err := m.Submit(JobSpec{Kind: "copy", Run: func(context.Context, func(int64, int64)) (Result, error) {
		return Result{}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if anon.OwnedBy(WithOwner(context.Background(), "")) {
		t.Fatal("anonymous job reported as owned")
	}
	if _, err := m.Wait(context.Background(), anon.ID); err != nil {
		t.Fatal(err)
	}
}

func blockingJob(t *testing.T, m *Manager, started chan<- struct{}, cleanup func() error) Job {
	t.Helper()
	job, err := m.Submit(JobSpec{
		Kind:    "copy",
		Cleanup: cleanup,
		Run: func(ctx context.Context, progress func(int64, int64)) (Result, error) {
			progress(1, 10)
			started <- struct{}{}
			<-ctx.Done()
			return Result{}, ctx.Err()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func TestCoverageManagerCleanupAndResume(t *testing.T) {
	m := NewManager()
	started := make(chan struct{}, 4)
	// Pause then cancel with a nil cleanup.
	j1 := blockingJob(t, m, started, nil)
	<-started
	paused, err := m.Pause(j1.ID)
	if err != nil || paused.Status != StatusPaused || paused.Pausable {
		t.Fatalf("pause = %+v, %v", paused, err)
	}
	cancelled, err := m.Cancel(j1.ID)
	if err != nil || cancelled.Status != StatusCancelled || cancelled.Error != "cancelled" {
		t.Fatalf("cancel paused = %+v, %v", cancelled, err)
	}
	// Cancelling a cancelled job is rejected.
	if _, err := m.Cancel(j1.ID); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("cancel cancelled = %v", err)
	}
	// Pause/resume errors on terminal states.
	if _, err := m.Pause(j1.ID); err == nil {
		t.Fatal("pause cancelled succeeded")
	}
	if _, err := m.Resume(j1.ID); err == nil {
		t.Fatal("resume cancelled succeeded")
	}

	// Cleanup errors are reported in the job error text.
	j2 := blockingJob(t, m, started, func() error { return errors.New("cleanup failed") })
	<-started
	if _, err := m.Pause(j2.ID); err != nil {
		t.Fatal(err)
	}
	c2, err := m.Cancel(j2.ID)
	if err != nil || c2.Error != "cancelled; cleanup incomplete" {
		t.Fatalf("cancel with cleanup error = %+v, %v", c2, err)
	}
	// Successful cleanup clears the pending marker.
	j3 := blockingJob(t, m, started, func() error { return nil })
	<-started
	if _, err := m.Pause(j3.ID); err != nil {
		t.Fatal(err)
	}
	c3, err := m.Cancel(j3.ID)
	if err != nil || c3.Error != "cancelled" {
		t.Fatalf("cancel with cleanup = %+v, %v", c3, err)
	}
	// Failed jobs can be canceled (running cleanup) and resumed.
	fails := 0
	j4, err := m.Submit(JobSpec{
		Kind:    "copy",
		Cleanup: func() error { return errors.New("cleanup bad") },
		Run: func(ctx context.Context, progress func(int64, int64)) (Result, error) {
			fails++
			if fails == 1 {
				return Result{}, errors.New("first failure")
			}
			return Result{Bytes: 3, SHA256: "deadbeef"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	failed, err := m.Wait(context.Background(), j4.ID)
	if err != nil || failed.Status != StatusFailed || failed.Error != "first failure" {
		t.Fatalf("failed job = %+v, %v", failed, err)
	}
	resumed, err := m.Resume(j4.ID)
	if err != nil || resumed.Status != StatusPending {
		t.Fatalf("resume = %+v, %v", resumed, err)
	}
	final, err := m.Wait(context.Background(), j4.ID)
	if err != nil || final.Status != StatusCompleted || final.Bytes != 3 || fails != 2 {
		t.Fatalf("resumed final = %+v, %v fails=%d", final, err, fails)
	}
	// Failed jobs can also be cancelled.
	j5, err := m.Submit(JobSpec{Kind: "copy", Run: func(context.Context, func(int64, int64)) (Result, error) {
		return Result{}, errors.New("nope")
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Wait(context.Background(), j5.ID); err != nil {
		t.Fatal(err)
	}
	c5, err := m.Cancel(j5.ID)
	if err != nil || c5.Status != StatusCancelled {
		t.Fatalf("cancel failed job = %+v, %v", c5, err)
	}
	// Wait returns the context error while the job is still running, then the
	// completed snapshot after release.
	release := make(chan struct{})
	j6, err := m.Submit(JobSpec{Kind: "copy", Run: func(ctx context.Context, progress func(int64, int64)) (Result, error) {
		progress(2, 10)
		<-release
		return Result{Bytes: 5}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	wctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if job, err := m.Wait(wctx, j6.ID); !errors.Is(err, context.DeadlineExceeded) || job.Status != StatusRunning {
		t.Fatalf("wait timeout = %+v, %v", job, err)
	}
	close(release)
	if job, err := m.Wait(context.Background(), j6.ID); err != nil || job.Status != StatusCompleted {
		t.Fatalf("wait after release = %+v, %v", job, err)
	}
	// Progress over a measurable interval updates speed and ETA.
	j7, err := m.Submit(JobSpec{Kind: "copy", Run: func(ctx context.Context, progress func(int64, int64)) (Result, error) {
		progress(10, 100)
		time.Sleep(60 * time.Millisecond)
		progress(20, 100)
		return Result{Bytes: 20}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Wait(context.Background(), j7.ID); err != nil {
		t.Fatal(err)
	}
}
