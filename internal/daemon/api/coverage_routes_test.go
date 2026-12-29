package api_test

import (
	"context"
	"encoding/json"
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/wire"
)

// TestCoverageDiagnosticRoutes exercises every diagnostics route through IPC,
// checking both the decode failure branch and the service dispatch branch.
func TestCoverageDiagnosticRoutes(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()

	var raw json.RawMessage
	wantCode(t, call(t, h.cli, ctx, "host.inspect", wire.InspectRequest{}, &raw), errcode.CodeInvalidArgument)
	wantCode(t, call(t, h.cli, ctx, "log.query", wire.LogQueryRequest{}, &raw), errcode.CodeInvalidArgument)
	wantCode(t, call(t, h.cli, ctx, "log.watch", wire.LogWatchRequest{}, &raw), errcode.CodeInvalidArgument)

	// Local capture lifecycle without any host connection.
	var started wire.CaptureResult
	mustCall(t, h.cli, ctx, "capture", wire.CaptureRequest{Action: "start", Name: "coverage", Purpose: "test"}, &started)
	if started.Capture == nil || started.Capture.ID == "" {
		t.Fatalf("capture start = %+v", started)
	}
	var listed wire.CaptureResult
	mustCall(t, h.cli, ctx, "capture", wire.CaptureRequest{Action: "list"}, &listed)
	if len(listed.Summaries) != 1 || listed.Summaries[0].ID != started.Capture.ID {
		t.Fatalf("capture list = %+v", listed)
	}

	var diag json.RawMessage
	mustCall(t, h.cli, ctx, "diagnose", wire.DiagnoseRequest{Host: "node", SkipInspect: true, SkipLogs: true}, &diag)

	// Malformed payloads are rejected by decode before reaching the service.
	for _, method := range []string{"host.inspect", "log.query", "log.watch", "capture", "diagnose"} {
		var out struct{}
		wantCode(t, call(t, h.cli, ctx, method, "not-an-object", &out), ipc.CodeInvalidParams)
	}
}

// TestCoverageClusterAndForwardRoutes covers the route-level decoding and
// service dispatch for cluster.execute and forward.execute.
func TestCoverageClusterAndForwardRoutes(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()

	for _, tc := range []struct {
		method string
		code   string
	}{
		{"cluster.execute", "INVALID_ARGUMENT"},
		{"forward.execute", "INVALID_ARGUMENT"},
	} {
		var out struct{}
		err := call(t, h.cli, ctx, tc.method, "not-an-object", &out)
		if err == nil {
			t.Fatalf("%s accepted non-object", tc.method)
		}
		ie, ok := err.(*ipc.Error)
		if !ok || ie.Code != tc.code {
			t.Fatalf("%s decode error = %v", tc.method, err)
		}
	}

	var clusterOut wire.ClusterResponse
	wantCode(t, call(t, h.cli, ctx, "cluster.execute", wire.ClusterRequest{Action: "bogus"}, &clusterOut), errcode.CodeInvalidArgument)

	var forwardOut wire.ForwardResponse
	mustCall(t, h.cli, ctx, "forward.execute", wire.ForwardRequest{Action: "list"}, &forwardOut)
	if len(forwardOut.Tunnels) != 0 {
		t.Fatalf("forward tunnels = %+v", forwardOut.Tunnels)
	}
}
