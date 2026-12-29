package api_test

import (
	"context"
	"testing"
	"time"

	"mssh/internal/wire"
)

func TestEmergencyStopFreezesTasksAndResumeRestores(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	var running wire.TaskInfo
	if err := h.mcp.Call(ctx, "task.exec", wire.ExecRequest{
		Target: "node", Command: "sleep 30", Mode: "async",
	}, &running); err != nil {
		t.Fatalf("submit sleep: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for running.Status != "running" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		if err := h.mcp.Call(ctx, "task.get", map[string]any{"task_id": running.ID}, &running); err != nil {
			t.Fatalf("task.get: %v", err)
		}
	}
	if running.Status != "running" {
		t.Fatalf("task did not reach running: %+v", running)
	}

	// Automation clients cannot trigger an emergency stop.
	if err := h.mcp.Call(ctx, "daemon.emergency_stop", map[string]any{"reason": "nope"}, nil); err == nil {
		t.Fatal("automation client performed emergency stop")
	}

	var res struct {
		Halted        bool            `json:"halted"`
		RevokedLeases int             `json:"revoked_leases"`
		Affected      []wire.TaskInfo `json:"affected_tasks"`
		Unconfirmed   []wire.TaskInfo `json:"unconfirmed_tasks"`
	}
	if err := h.cli.Call(ctx, "daemon.emergency_stop", map[string]any{"reason": "maintenance"}, &res); err != nil {
		t.Fatalf("emergency_stop: %v", err)
	}
	if !res.Halted {
		t.Fatal("emergency stop did not report halted")
	}
	found := false
	for _, task := range res.Affected {
		if task.ID == running.ID {
			found = true
			if task.Status != "unknown" && task.Status != "cancelled" {
				t.Errorf("stopped task status = %q, want unknown or cancelled", task.Status)
			}
			if task.Status == "unknown" && task.RemoteState != "unconfirmed" {
				t.Errorf("unknown task remote state = %q, want unconfirmed", task.RemoteState)
			}
		}
	}
	if !found {
		t.Fatalf("affected_tasks = %+v, want task %s", res.Affected, running.ID)
	}

	// New submissions stay frozen while halted, including for other clients.
	var blocked wire.TaskInfo
	if err := h.mcp.Call(ctx, "task.exec", wire.ExecRequest{Target: "node", Command: "whoami", Mode: "async"}, &blocked); err == nil {
		t.Fatal("task submission succeeded while engine was halted")
	}

	var resumed struct {
		Resumed bool `json:"resumed"`
	}
	if err := h.cli.Call(ctx, "daemon.resume", nil, &resumed); err != nil || !resumed.Resumed {
		t.Fatalf("daemon.resume = %+v, %v", resumed, err)
	}
	var after wire.TaskInfo
	if err := h.mcp.Call(ctx, "task.exec", wire.ExecRequest{Target: "node", Command: "whoami", Mode: "async"}, &after); err != nil {
		t.Fatalf("submit after resume: %v", err)
	}
	deadline = time.Now().Add(10 * time.Second)
	for after.Status != "succeeded" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		if err := h.mcp.Call(ctx, "task.get", map[string]any{"task_id": after.ID}, &after); err != nil {
			t.Fatalf("task.get after resume: %v", err)
		}
	}
	if after.Status != "succeeded" {
		t.Fatalf("task after resume = %+v, want succeeded", after)
	}
}

func TestClientRevokeStopsClientTasksAndReportsThem(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	var running wire.TaskInfo
	if err := h.mcp.Call(ctx, "task.exec", wire.ExecRequest{
		Target: "node", Command: "sleep 30", Mode: "async",
	}, &running); err != nil {
		t.Fatalf("submit sleep: %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for running.Status != "running" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		if err := h.mcp.Call(ctx, "task.get", map[string]any{"task_id": running.ID}, &running); err != nil {
			t.Fatalf("task.get: %v", err)
		}
	}
	if running.Status != "running" {
		t.Fatalf("task did not reach running: %+v", running)
	}
	var res struct {
		ID            string          `json:"id"`
		RevokedLeases int             `json:"revoked_leases"`
		Affected      []wire.TaskInfo `json:"affected_tasks"`
		Unconfirmed   []wire.TaskInfo `json:"unconfirmed_tasks"`
	}
	if err := h.cli.Call(ctx, "client.revoke", map[string]any{"id": h.mcpID}, &res); err != nil {
		t.Fatalf("client.revoke: %v", err)
	}
	if res.ID != h.mcpID {
		t.Fatalf("revoked id = %q, want %q", res.ID, h.mcpID)
	}
	if len(res.Affected) != 1 || res.Affected[0].ID != running.ID {
		t.Fatalf("affected_tasks = %+v, want running task %s", res.Affected, running.ID)
	}
	if got := res.Affected[0].Status; got != "cancelled" && got != "unknown" {
		t.Errorf("revoked client's task status = %q, want cancelled or unknown", got)
	}
	if err := h.cli.Call(ctx, "task.get", map[string]any{"task_id": running.ID}, &running); err != nil {
		t.Fatalf("task.get after revoke: %v", err)
	}
	if running.Status != "cancelled" && running.Status != "unknown" {
		t.Errorf("stored task status after revoke = %q", running.Status)
	}
}
