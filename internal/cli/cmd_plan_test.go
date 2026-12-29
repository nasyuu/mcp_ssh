package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"mssh/internal/wire"
)

type planCLIBackend struct {
	wire.Backend
	calls  []string
	create wire.PlanCreateRequest
}

func (b *planCLIBackend) PlanCreate(_ context.Context, req wire.PlanCreateRequest) (*wire.PlanInfo, error) {
	b.calls = append(b.calls, "create")
	b.create = req
	return &wire.PlanInfo{ID: "plan_1", Kind: req.Kind, Status: "pending", ApprovalID: "ap-1", Hash: "sha256:x"}, nil
}

func (b *planCLIBackend) PlanGet(_ context.Context, id string) (*wire.PlanInfo, error) {
	b.calls = append(b.calls, "get")
	return &wire.PlanInfo{ID: id, Kind: "sync", Status: "pending"}, nil
}

func (b *planCLIBackend) PlanList(_ context.Context) ([]wire.PlanInfo, error) {
	b.calls = append(b.calls, "list")
	return []wire.PlanInfo{{ID: "plan_1", Kind: "sync", Status: "pending"}}, nil
}

func (b *planCLIBackend) PlanApply(_ context.Context, id string) (*wire.PlanInfo, error) {
	b.calls = append(b.calls, "apply")
	return &wire.PlanInfo{ID: id, Kind: "sync", Status: "applied"}, nil
}

func (b *planCLIBackend) PlanCancel(_ context.Context, id string) (*wire.PlanInfo, error) {
	b.calls = append(b.calls, "cancel")
	return &wire.PlanInfo{ID: id, Kind: "sync", Status: "cancelled"}, nil
}

func runPlanCLI(t *testing.T, be *planCLIBackend, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	e := newEnv(&globalFlags{output: "json"}, strings.NewReader(""), &out, &errOut, be)
	cmd := e.newPlanCmd()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	return out.String(), err
}

func TestPlanCLICommands(t *testing.T) {
	be := &planCLIBackend{}
	out, err := runPlanCLI(t, be, "create", "--source", "/src", "--to", "/dst", "--recursive", "--include", "*.txt")
	if err != nil {
		t.Fatalf("plan create: %v", err)
	}
	var created wire.PlanInfo
	if err := json.Unmarshal([]byte(out), &created); err != nil || created.ID != "plan_1" {
		t.Fatalf("plan create output %q: %v", out, err)
	}
	if be.create.Kind != "sync" || be.create.Sync == nil || be.create.Sync.Source.Path != "/src" || be.create.Sync.Destination.Path != "/dst" || !be.create.Sync.Recursive || len(be.create.Sync.Include) != 1 {
		t.Fatalf("plan create request: %+v", be.create)
	}
	for _, action := range []string{"show", "apply", "cancel"} {
		out, err := runPlanCLI(t, be, action, "plan_1")
		if err != nil {
			t.Fatalf("plan %s: %v", action, err)
		}
		var got wire.PlanInfo
		if err := json.Unmarshal([]byte(out), &got); err != nil || got.ID != "plan_1" {
			t.Fatalf("plan %s output %q: %v", action, out, err)
		}
	}
	out, err = runPlanCLI(t, be, "list")
	if err != nil {
		t.Fatalf("plan list: %v", err)
	}
	var list []wire.PlanInfo
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 1 {
		t.Fatalf("plan list output %q: %v", out, err)
	}
	if got := strings.Join(be.calls, ","); got != "create,get,apply,cancel,list" {
		t.Fatalf("calls = %s", got)
	}
}

func TestPlanCLIRejectsMissingArguments(t *testing.T) {
	be := &planCLIBackend{}
	if _, err := runPlanCLI(t, be, "create", "--source", "/src"); err == nil {
		t.Fatal("plan create without --to accepted")
	}
	if _, err := runPlanCLI(t, be, "create", "--source", "/src", "--to", "/dst", "--kind", "hosts"); err == nil {
		t.Fatal("plan create with unsupported kind accepted")
	}
	if _, err := runPlanCLI(t, be, "show"); err == nil {
		t.Fatal("plan show without id accepted")
	}
	if len(be.calls) != 0 {
		t.Fatalf("backend called on invalid CLI input: %v", be.calls)
	}
}

func TestPlanCreatePreservesRemoteTargets(t *testing.T) {
	be := &planCLIBackend{}
	_, err := runPlanCLI(t, be, "create", "--source", "lab:/opt/src", "--to", "sink:/opt/dst")
	if err != nil {
		t.Fatal(err)
	}
	s := be.create.Sync
	if s == nil || s.Source.Host != "lab" || s.Source.Path != "/opt/src" || s.Destination.Host != "sink" || s.Destination.Path != "/opt/dst" {
		t.Fatalf("plan lost target identity: %+v", s)
	}
}
