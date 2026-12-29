package api_test

import (
	"context"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/wire"
)

func TestClientPauseAndResumeThroughAPI(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()

	// Only a human client may pause/resume other clients.
	err := h.mcp.Call(ctx, "client.pause", map[string]any{"client": h.mcpID, "reason": "nope"}, nil)
	wantCode(t, err, ipc.CodeUnauthorized)

	var paused struct {
		Client   string          `json:"client"`
		Paused   bool            `json:"paused"`
		Changed  bool            `json:"changed"`
		Reason   string          `json:"reason"`
		Affected []wire.TaskInfo `json:"affected_tasks"`
	}
	mustCall(t, h.cli, ctx, "client.pause", map[string]any{"client": h.mcpID, "reason": "operator pause"}, &paused)
	if paused.Client != "agent-a" || !paused.Paused || !paused.Changed || paused.Reason != "operator pause" {
		t.Fatalf("pause response = %+v", paused)
	}
	if paused.Affected == nil || len(paused.Affected) != 0 {
		t.Fatalf("affected_tasks = %+v, want empty list", paused.Affected)
	}
	var blocked wire.TaskInfo
	err = h.mcp.Call(ctx, "task.exec", wire.ExecRequest{Target: "node", Command: "whoami", Mode: "async"}, &blocked)
	wantCode(t, err, errcode.CodeUnavailable)

	// Pausing again is a no-op with changed=false.
	var again struct {
		Paused  bool `json:"paused"`
		Changed bool `json:"changed"`
	}
	mustCall(t, h.cli, ctx, "client.pause", map[string]any{"client": "agent-a", "reason": "again"}, &again)
	if !again.Paused || again.Changed {
		t.Fatalf("second pause = %+v, want paused=true changed=false", again)
	}

	// Other clients keep working while agent-a is paused.
	var other wire.TaskInfo
	if err := h.cli.Call(ctx, "task.exec", wire.ExecRequest{Target: "node", Command: "whoami", Mode: "async"}, &other); err != nil {
		t.Fatalf("task from another client: %v", err)
	}

	var resumed struct {
		Client   string          `json:"client"`
		Paused   bool            `json:"paused"`
		Resumed  bool            `json:"resumed"`
		Changed  bool            `json:"changed"`
		Affected []wire.TaskInfo `json:"affected_tasks"`
	}
	mustCall(t, h.cli, ctx, "client.resume", map[string]any{"client": "agent-a"}, &resumed)
	if resumed.Client != "agent-a" || resumed.Paused || !resumed.Resumed || !resumed.Changed {
		t.Fatalf("resume response = %+v", resumed)
	}
	var okTask wire.TaskInfo
	if err := h.mcp.Call(ctx, "task.exec", wire.ExecRequest{Target: "node", Command: "whoami", Mode: "async"}, &okTask); err != nil {
		t.Fatalf("task after resume: %v", err)
	}

	// Resuming an active client is a no-op.
	mustCall(t, h.cli, ctx, "client.resume", map[string]any{"client": h.mcpID}, &resumed)
	if resumed.Resumed || resumed.Changed {
		t.Fatalf("second resume = %+v, want resumed=false", resumed)
	}
	// Unknown and empty refs are rejected.
	wantCode(t, h.cli.Call(ctx, "client.pause", map[string]any{"client": "missing"}, nil), errcode.CodeInvalidArgument)
	wantCode(t, h.cli.Call(ctx, "client.pause", map[string]any{}, nil), errcode.CodeInvalidArgument)
	wantCode(t, h.cli.Call(ctx, "client.resume", map[string]any{"client": ""}, nil), errcode.CodeInvalidArgument)
}

func TestClientDisconnectAutoPausesUntilResumed(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	id, tok := register(t, h.d.Addr(), "drop-agent", "mcp", true)
	c := mustDial(t, h.d.Addr(), id, tok)
	if err := c.Call(ctx, "client.list", nil, nil); err != nil {
		t.Fatalf("client.list: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("close client: %v", err)
	}

	// The daemon pauses the disconnected client asynchronously. Resume is a
	// human-only admin call; poll it until the auto-pause has landed.
	deadline := time.Now().Add(5 * time.Second)
	resumedSeen := false
	for time.Now().Before(deadline) {
		var res struct {
			Paused  bool `json:"paused"`
			Resumed bool `json:"resumed"`
		}
		if err := h.cli.Call(ctx, "client.resume", map[string]any{"client": id}, &res); err != nil {
			t.Fatalf("client.resume: %v", err)
		}
		if res.Resumed && !res.Paused {
			resumedSeen = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !resumedSeen {
		t.Fatal("disconnecting the client's last session did not auto-pause it")
	}

	// The client can reconnect and work again after the human resumed it.
	c2 := mustDial(t, h.d.Addr(), id, tok)
	defer func() { _ = c2.Close() }()
	var tk wire.TaskInfo
	if err := c2.Call(ctx, "task.exec", wire.ExecRequest{Target: "node", Command: "whoami", Mode: "async"}, &tk); err != nil {
		t.Fatalf("task after reconnect and resume: %v", err)
	}
}

func TestReconnectAutoResumesOnlyDisconnectPause(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	id, tok := register(t, h.d.Addr(), "drop-agent", "mcp", true)
	c := mustDial(t, h.d.Addr(), id, tok)
	if err := c.Call(ctx, "client.list", nil, nil); err != nil {
		t.Fatalf("client.list: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("close client: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !h.app.Tasks().ClientPaused("drop-agent") {
		time.Sleep(10 * time.Millisecond)
	}
	if !h.app.Tasks().ClientPaused("drop-agent") {
		t.Fatal("disconnecting the last session did not auto-pause the client")
	}
	c2 := mustDial(t, h.d.Addr(), id, tok)
	if err := c2.Call(ctx, "client.list", nil, nil); err != nil {
		t.Fatalf("client.list after reconnect: %v", err)
	}
	if h.app.Tasks().ClientPaused("drop-agent") {
		t.Fatal("reconnect did not clear the automatic disconnect pause")
	}
	var tk wire.TaskInfo
	if err := c2.Call(ctx, "task.exec", wire.ExecRequest{Target: "node", Command: "whoami", Mode: "async"}, &tk); err != nil {
		t.Fatalf("task after reconnect: %v", err)
	}

	// An explicit pause is not cleared by reconnecting.
	if err := h.cli.Call(ctx, "client.pause", map[string]any{"client": id, "reason": "operator pause"}, nil); err != nil {
		t.Fatalf("client.pause: %v", err)
	}
	if err := c2.Close(); err != nil {
		t.Fatalf("close c2: %v", err)
	}
	c3 := mustDial(t, h.d.Addr(), id, tok)
	defer func() { _ = c3.Close() }()
	if err := c3.Call(ctx, "client.list", nil, nil); err != nil {
		t.Fatalf("client.list after explicit pause reconnect: %v", err)
	}
	if !h.app.Tasks().ClientPaused("drop-agent") || h.app.Tasks().PausedReason("drop-agent") != "operator pause" {
		t.Fatalf("explicit pause after reconnect: paused=%v reason=%q", h.app.Tasks().ClientPaused("drop-agent"), h.app.Tasks().PausedReason("drop-agent"))
	}
	err := c3.Call(ctx, "task.exec", wire.ExecRequest{Target: "node", Command: "whoami", Mode: "async"}, &tk)
	wantCode(t, err, errcode.CodeUnavailable)
	if err := h.cli.Call(ctx, "client.resume", map[string]any{"client": id}, nil); err != nil {
		t.Fatalf("client.resume: %v", err)
	}
	if err := c3.Call(ctx, "task.exec", wire.ExecRequest{Target: "node", Command: "whoami", Mode: "async"}, &tk); err != nil {
		t.Fatalf("task after explicit resume: %v", err)
	}
}
