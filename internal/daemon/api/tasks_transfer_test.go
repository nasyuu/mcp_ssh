package api_test

import (
	"bytes"
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

func writeTaskFile(t *testing.T, path string, payload []byte) {
	t.Helper()
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		t.Fatal(err)
	}
}

func startAsyncCopy(t *testing.T, h *harness, src, dst string, extra map[string]any) string {
	t.Helper()
	params := map[string]any{
		"source":      map[string]any{"path": src},
		"destination": map[string]any{"path": dst},
		"async":       true,
		"label":       "task query transfer",
	}
	for k, v := range extra {
		params[k] = v
	}
	var res wire.TransferResult
	mustCall(t, h.cli, context.Background(), "transfer.copy", params, &res)
	if res.Job == nil || res.Job.ID == "" {
		t.Fatalf("async copy returned no job: %+v", res)
	}
	return res.Job.ID
}

func waitTaskResult(t *testing.T, h *harness, id string) *wire.TaskInfo {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var info wire.TaskInfo
		mustCall(t, h.cli, context.Background(), "task.get", map[string]any{"task_id": id}, &info)
		switch info.Status {
		case "succeeded", "failed", "cancelled":
			return &info
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("task %s did not reach a terminal state", id)
	return nil
}

func TestTaskQueryResolvesAsyncTransferJob(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	root := t.TempDir()
	src := filepath.Join(root, "source.bin")
	dst := filepath.Join(root, "dest.bin")
	payload := bytes.Repeat([]byte("task-query-"), 4096)
	writeTaskFile(t, src, payload)

	id := startAsyncCopy(t, h, src, dst, map[string]any{"preserve_mode": true})
	var info *wire.TaskInfo
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var cur wire.TaskInfo
		mustCall(t, h.cli, ctx, "task.get", map[string]any{"task_id": id}, &cur)
		if cur.Status == "succeeded" {
			info = &cur
			break
		}
		if cur.Status == "failed" {
			t.Fatalf("async task failed: %+v", cur)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if info == nil {
		t.Fatalf("async transfer task %s did not succeed", id)
	}
	if info.Backend != "transfer" || info.ID != id || info.Status != "succeeded" {
		t.Fatalf("unified task info = %+v", info)
	}
	if info.Client != "tester" {
		t.Fatalf("client = %q, want tester", info.Client)
	}
	if info.RemoteState != "unknown" {
		t.Fatalf("remote_state = %q, want unknown for a daemon transfer", info.RemoteState)
	}
	if info.Command != "copy" {
		t.Fatalf("command = %q, want copy", info.Command)
	}
	p := info.Progress
	if p == nil {
		t.Fatalf("transfer task has no progress: %+v", info)
	}
	if p.Kind != "copy" || p.Label != "task query transfer" || p.Source != "local:"+src || p.Destination != "local:"+dst {
		t.Fatalf("progress metadata = %+v", p)
	}
	if p.Bytes != int64(len(payload)) || p.Total != int64(len(payload)) {
		t.Fatalf("progress bytes = %d/%d, want %d", p.Bytes, p.Total, len(payload))
	}
	if math.Abs(p.Percent-100) > 0.001 {
		t.Fatalf("percent = %v, want 100", p.Percent)
	}
	if p.SHA256 == "" || p.SpeedBPS != 0 || p.ETASeconds != 0 {
		t.Fatalf("completed progress = %+v", p)
	}
	if !p.Resumable || p.Pausable {
		t.Fatalf("capabilities after completion = resumable %v pausable %v", p.Resumable, p.Pausable)
	}
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("destination mismatch: %v", err)
	}

	// A generic task wait on a finished transfer returns immediately with the
	// same unified record (task.wait accepts seconds).
	var waited wire.TaskInfo
	mustCall(t, h.cli, ctx, "task.wait", map[string]any{"task_id": id, "timeout_seconds": 5}, &waited)
	if waited.ID != id || waited.Status != "succeeded" || waited.Progress == nil || waited.Progress.SHA256 != p.SHA256 {
		t.Fatalf("task.wait = %+v", waited)
	}

	// task.list exposes the transfer job under the unified status vocabulary.
	var listed []wire.TaskInfo
	mustCall(t, h.cli, ctx, "task.list", map[string]any{"status": "succeeded"}, &listed)
	if !containsTask(listed, id) {
		t.Fatalf("task.list(succeeded) missing transfer job: %+v", listed)
	}
	mustCall(t, h.cli, ctx, "task.list", map[string]any{"client": "tester"}, &listed)
	if !containsTask(listed, id) {
		t.Fatalf("task.list(client=tester) missing transfer job: %+v", listed)
	}
	mustCall(t, h.cli, ctx, "task.list", map[string]any{"status": "completed"}, &listed)
	if containsTask(listed, id) {
		t.Fatalf("task.list(status=completed) used a non-unified status: %+v", listed)
	}
	mustCall(t, h.cli, ctx, "task.list", map[string]any{"client": "agent-a"}, &listed)
	if containsTask(listed, id) {
		t.Fatalf("task.list leaked a transfer job to another client filter: %+v", listed)
	}
	mustCall(t, h.cli, ctx, "task.list", map[string]any{"target": "node"}, &listed)
	if containsTask(listed, id) {
		t.Fatalf("task.list(target=node) included a hostless transfer job: %+v", listed)
	}

	// Transfer output has no stream; the generic reader reports an empty,
	// finished record instead of failing or blocking a follower.
	var out wire.TaskOutput
	mustCall(t, h.cli, ctx, "task.output", map[string]any{"task_id": id}, &out)
	if len(out.Bytes) != 0 || !out.Done || out.Truncated {
		t.Fatalf("task.output = %+v", out)
	}

	// Terminal transfer jobs reject input and repeated cancellation.
	wantCode(t, call(t, h.cli, ctx, "task.input", map[string]any{"task_id": id, "input": "x"}, nil), errcode.CodeInvalidArgument)
	wantCode(t, call(t, h.cli, ctx, "task.cancel", map[string]any{"task_id": id}, nil), errcode.CodeInvalidArgument)

	// Another authenticated client cannot observe or control the job through
	// either the transfer or the generic task surface.
	var other []wire.TaskInfo
	mustCall(t, h.mcp, ctx, "task.list", nil, &other)
	if containsTask(other, id) {
		t.Fatalf("another client saw a transfer job: %+v", other)
	}
	for _, method := range []string{"task.get", "task.wait", "task.cancel", "task.output", "task.input"} {
		params := map[string]any{"task_id": id}
		if method == "task.input" {
			params["input"] = "x"
		}
		wantCode(t, call(t, h.mcp, ctx, method, params, nil), errcode.CodeNotFound)
	}
	// Queries never re-execute a completed transfer: the destination stays
	// byte-identical even after the source is changed.
	writeTaskFile(t, src, []byte("changed after completion"))
	for i := 0; i < 3; i++ {
		var again wire.TaskInfo
		mustCall(t, h.cli, ctx, "task.get", map[string]any{"task_id": id}, &again)
		if again.Status != "succeeded" || again.Progress == nil || again.Progress.SHA256 != p.SHA256 {
			t.Fatalf("repeated task.get changed the job: %+v", again)
		}
	}
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("repeated queries rewrote the destination: %v", err)
	}
}

func TestTaskCancelStopsAsyncTransferJob(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	root := t.TempDir()
	src := filepath.Join(root, "slow-source.bin")
	dst := filepath.Join(root, "slow-dest.bin")
	payload := bytes.Repeat([]byte("slow-transfer-"), 16*1024) // 224 KiB
	writeTaskFile(t, src, payload)

	// 16 KiB/s keeps the job running long enough to observe progress.
	id := startAsyncCopy(t, h, src, dst, map[string]any{"rate_limit": 16 * 1024})
	var progressed *wire.TaskInfo
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var cur wire.TaskInfo
		mustCall(t, h.cli, ctx, "task.get", map[string]any{"task_id": id}, &cur)
		if cur.Progress != nil && cur.Progress.Bytes > 0 && cur.Progress.Bytes < int64(len(payload)) {
			progressed = &cur
			break
		}
		if cur.Status == "failed" || cur.Status == "succeeded" {
			t.Fatalf("rate-limited job finished before progress could be observed: %+v", cur)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if progressed == nil {
		t.Fatalf("transfer task %s never reported partial progress", id)
	}
	if progressed.Status != "running" {
		t.Fatalf("status while copying = %q", progressed.Status)
	}
	if progressed.Progress.Percent <= 0 || progressed.Progress.Percent >= 100 {
		t.Fatalf("partial percent = %v", progressed.Progress.Percent)
	}
	if !progressed.Progress.Resumable || !progressed.Progress.Pausable {
		t.Fatalf("running transfer capabilities = %+v", progressed.Progress)
	}
	if progressed.Progress.Total != int64(len(payload)) {
		t.Fatalf("total = %d, want %d", progressed.Progress.Total, len(payload))
	}
	var out wire.TaskOutput
	mustCall(t, h.cli, ctx, "task.output", map[string]any{"task_id": id}, &out)
	if len(out.Bytes) != 0 || out.Done {
		t.Fatalf("running transfer output = %+v", out)
	}

	// Another client cannot cancel the transfer through the generic surface.
	wantCode(t, call(t, h.mcp, ctx, "task.cancel", map[string]any{"task_id": id}, nil), errcode.CodeNotFound)

	// detach has no meaning for a transfer job; refuse instead of pretending.
	wantCode(t, call(t, h.cli, ctx, "task.cancel", map[string]any{"task_id": id, "mode": "detach"}, nil), errcode.CodeCapabilityUnavailable)
	var still wire.TaskInfo
	mustCall(t, h.cli, ctx, "task.get", map[string]any{"task_id": id}, &still)
	if still.Status != "running" {
		t.Fatalf("rejected detach changed the job: %+v", still)
	}

	var cancelled wire.TaskInfo
	mustCall(t, h.cli, ctx, "task.cancel", map[string]any{"task_id": id}, &cancelled)
	if cancelled.ID != id || cancelled.Status != "cancelled" {
		t.Fatalf("task.cancel = %+v", cancelled)
	}
	if cancelled.Progress == nil || cancelled.Progress.Pausable || cancelled.Progress.Bytes >= int64(len(payload)) {
		t.Fatalf("cancelled progress = %+v", cancelled.Progress)
	}
	var waited wire.TaskInfo
	mustCall(t, h.cli, ctx, "task.wait", map[string]any{"task_id": id, "timeout_seconds": 5}, &waited)
	if waited.Status != "cancelled" {
		t.Fatalf("task.wait after cancel = %+v", waited)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("cancelled transfer left a destination: %v", err)
	}
	// A second cancel is refused and the cancelled job stays put.
	wantCode(t, call(t, h.cli, ctx, "task.cancel", map[string]any{"task_id": id}, nil), errcode.CodeInvalidArgument)
	for i := 0; i < 3; i++ {
		var again wire.TaskInfo
		mustCall(t, h.cli, ctx, "task.get", map[string]any{"task_id": id}, &again)
		if again.Status != "cancelled" {
			t.Fatalf("cancelled job changed after repeated queries: %+v", again)
		}
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("cancelled transfer restarted and wrote a destination: %v", err)
	}
}

func TestTaskQueryFailedTransferIsNotReexecuted(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	root := t.TempDir()
	src := filepath.Join(root, "missing-later.bin")
	dst := filepath.Join(root, "failed-dest.bin")

	id := startAsyncCopy(t, h, src, dst, nil)
	info := waitTaskResult(t, h, id)
	if info.Status != "failed" || info.Error == "" {
		t.Fatalf("missing-source task = %+v", info)
	}
	if info.Progress == nil || info.Progress.Kind != "copy" {
		t.Fatalf("failed task progress = %+v", info.Progress)
	}
	failedError := info.Error

	// Creating the source after the failure must not cause any query to run
	// the job again.
	writeTaskFile(t, src, []byte("created later"))
	for i := 0; i < 3; i++ {
		var again wire.TaskInfo
		mustCall(t, h.cli, ctx, "task.get", map[string]any{"task_id": id}, &again)
		if again.Status != "failed" || again.Error != failedError {
			t.Fatalf("failed task changed after repeated task.get: %+v", again)
		}
	}
	var waited wire.TaskInfo
	mustCall(t, h.cli, ctx, "task.wait", map[string]any{"task_id": id, "timeout_seconds": 5}, &waited)
	if waited.Status != "failed" || waited.Error != failedError {
		t.Fatalf("task.wait changed the failed job: %+v", waited)
	}
	var listed []wire.TaskInfo
	mustCall(t, h.cli, ctx, "task.list", map[string]any{"status": "failed"}, &listed)
	if !containsTask(listed, id) {
		t.Fatalf("task.list(failed) missing job: %+v", listed)
	}
	var out wire.TaskOutput
	mustCall(t, h.cli, ctx, "task.output", map[string]any{"task_id": id}, &out)
	if len(out.Bytes) != 0 || !out.Done {
		t.Fatalf("failed transfer output = %+v", out)
	}
	// Failed is terminal for the generic task API; the transfer-specific
	// surface still owns discarding resumable state.
	wantCode(t, call(t, h.cli, ctx, "task.cancel", map[string]any{"task_id": id}, nil), errcode.CodeInvalidArgument)
	for i := 0; i < 3; i++ {
		var again wire.TaskInfo
		mustCall(t, h.cli, ctx, "task.get", map[string]any{"task_id": id}, &again)
		if again.Status != "failed" {
			t.Fatalf("failed job changed after rejected cancel: %+v", again)
		}
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("failed transfer was executed again and wrote the destination: %v", err)
	}
	// Unknown ids still map to NOT_FOUND on every generic entry point.
	for _, method := range []string{"task.get", "task.wait", "task.cancel", "task.output", "task.input"} {
		params := map[string]any{"task_id": "job-does-not-exist"}
		if method == "task.input" {
			params["input"] = "x"
		}
		wantCode(t, call(t, h.cli, ctx, method, params, nil), errcode.CodeNotFound)
	}
}

func containsTask(list []wire.TaskInfo, id string) bool {
	for i := range list {
		if list[i].ID == id {
			return true
		}
	}
	return false
}
