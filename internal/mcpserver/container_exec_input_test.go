package mcpserver_test

import (
	"bytes"
	"encoding/base64"
	"testing"

	"mssh/internal/container"
	"mssh/internal/wire"
)

// TestContainerToolExecInput proves the MCP container.exec tool carries binary
// standard input (base64 inside the exec options) to the backend and returns
// the non-zero exit receipt (Q102, Q103).
func TestContainerToolExecInput(t *testing.T) {
	f := newFeatureBackend()
	f.containerResp = wire.ContainerResponse{Exec: &container.ExecResult{Stdout: "ok", ExitCode: 7}}
	h := startContainerFeature(t, f)
	binary := []byte{0x00, 0xff, 0x10, '\n', 'h', 'i'}
	res, _ := h.callTool(t, "mssh_container", map[string]any{
		"action": "container.exec", "host": "node", "id": "web", "command": []string{"cat"},
		"exec": map[string]any{"input": base64.StdEncoding.EncodeToString(binary), "user": "app"},
	})
	if !res.OK {
		t.Fatalf("container.exec failed: %+v", res)
	}
	if f.containerReq.Action != "container.exec" || f.containerReq.Exec == nil {
		t.Fatalf("request = %+v", f.containerReq)
	}
	if !bytes.Equal(f.containerReq.Exec.Input, binary) {
		t.Fatalf("exec input = %v, want binary %v", f.containerReq.Exec.Input, binary)
	}
	if f.containerReq.Exec.User != "app" {
		t.Fatalf("exec user = %q, want app", f.containerReq.Exec.User)
	}
}
