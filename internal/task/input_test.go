package task

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
)

type inputExec struct {
	*fakeExec
	inputs  chan []byte
	started chan ID
	mu      sync.Mutex
	secret  []bool
	closed  chan struct{}
}

func newInputExec() *inputExec {
	return &inputExec{fakeExec: newFakeExec(), inputs: make(chan []byte, 4), started: make(chan ID, 4), closed: make(chan struct{})}
}

func (f *inputExec) ExecStream(ctx context.Context, _ Spec, out io.Writer) (Result, error) {
	id, _ := IDFromContext(ctx)
	f.started <- id
	_, _ = out.Write([]byte("Password: "))
	select {
	case b := <-f.inputs:
		_, _ = out.Write(append([]byte("got:"), b...))
		zero := 0
		return Result{ExitCode: &zero}, nil
	case <-ctx.Done():
		return Result{Unknown: true, Error: ctx.Err()}, nil
	case <-f.closed:
		return Result{Unknown: true}, nil
	}
}

func (f *inputExec) SendInput(_ ID, b []byte, secret bool) error {
	f.mu.Lock()
	f.secret = append(f.secret, secret)
	f.mu.Unlock()
	select {
	case f.inputs <- append([]byte(nil), b...):
		return nil
	default:
		return errors.New("input buffer full")
	}
}

func TestInputWaitingAndSecretRedaction(t *testing.T) {
	ex := newInputExec()
	e, err := New(Options{Executor: ex})
	if err != nil {
		t.Fatal(err)
	}
	task, err := e.Submit(context.Background(), Request{Approved: true, Schedule: ScheduleAsync, Spec: Spec{Command: "ask", InputPattern: `Password: `, Interactive: true}})
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, e, task.ID, StatusWaitingInput)
	if _, err := e.Output(task.ID, ViewSpec{Mode: ViewFull}); err != nil {
		t.Fatal(err)
	}
	if err := e.Input(context.Background(), task.ID, "hunter2\n", true); err != nil {
		t.Fatalf("Input: %v", err)
	}
	waitStatus(t, e, task.ID, StatusSucceeded)
	v, err := e.Output(task.ID, ViewSpec{Mode: ViewFull})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(v.Bytes), "hunter2") {
		t.Fatalf("secret leaked into output: %q", v.Bytes)
	}
	if !strings.Contains(string(v.Bytes), "[input hidden]") {
		t.Fatalf("secret was not replaced: %q", v.Bytes)
	}
	got, _ := e.Get(task.ID)
	if got.CompletedBy != "exit" {
		t.Fatalf("CompletedBy = %q, want exit", got.CompletedBy)
	}
	ex.mu.Lock()
	secret := append([]bool(nil), ex.secret...)
	ex.mu.Unlock()
	if len(secret) != 1 || !secret[0] {
		t.Fatalf("executor secret flags = %v, want [true]", secret)
	}
	if err := e.Input(context.Background(), task.ID, "late", false); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("Input after finish = %v, want ErrInvalidState", err)
	}
	if err := e.Input(context.Background(), "t-000000000000", "x", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Input unknown id = %v, want ErrNotFound", err)
	}
}

func TestCompletionPatternReceiptAndValidation(t *testing.T) {
	fx := newFakeExec()
	zero := 0
	fx.auto = &Result{Unknown: true, CompletedBy: "pattern", ExitCode: &zero}
	e, err := New(Options{Executor: fx})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Submit(context.Background(), Request{Approved: true, Schedule: ScheduleSync, Spec: Spec{Command: "x", CompletePattern: "done"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusSucceeded || got.CompletedBy != "pattern" {
		t.Fatalf("status/completed = %s/%q, want succeeded/pattern", got.Status, got.CompletedBy)
	}
	if _, err := e.Submit(context.Background(), Request{Approved: true, Spec: Spec{Command: "x", CompletePattern: "("}}); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("invalid pattern = %v, want ErrInvalidSpec", err)
	}
	if _, err := e.Submit(context.Background(), Request{Approved: true, Spec: Spec{Command: "x", InputPattern: "["}}); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("invalid input pattern = %v, want ErrInvalidSpec", err)
	}
}
