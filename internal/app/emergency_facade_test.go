package app

import (
	"context"
	"testing"
)

func TestEmergencyAndRevokeFacades(t *testing.T) {
	ctx := context.Background()
	a := localApp(t)

	res, err := a.EmergencyStop(ctx, "")
	if err != nil {
		t.Fatalf("emergency stop: %v", err)
	}
	if len(res.Tasks) != 0 {
		t.Fatalf("unexpected tasks: %+v", res.Tasks)
	}
	if !a.ResumeTasks() {
		t.Fatal("first resume must clear the freeze")
	}
	if a.ResumeTasks() {
		t.Fatal("second resume must report no change")
	}

	rev, err := a.RevokeClient(ctx, "ghost", "because")
	if err != nil {
		t.Fatalf("revoke client: %v", err)
	}
	if rev.Client != "ghost" || rev.RevokedLeases != 0 {
		t.Fatalf("revoke result = %+v", rev)
	}

	// Zero-value App: every facade is a safe no-op.
	empty := &App{}
	if r, err := empty.RevokeClient(ctx, "", ""); err != nil || r.Client != "" {
		t.Fatalf("empty revoke = %+v, %v", r, err)
	}
	if r, err := empty.EmergencyStop(ctx, ""); err != nil || r.RevokedLeases != 0 {
		t.Fatalf("empty emergency = %+v, %v", r, err)
	}
	if empty.ResumeTasks() {
		t.Fatal("empty app cannot resume tasks")
	}
	for _, fn := range []func() (ClientPauseResult, error){
		func() (ClientPauseResult, error) { return empty.PauseClient("c", "") },
		func() (ClientPauseResult, error) { return empty.PauseClientOnDisconnect("c", "") },
		func() (ClientPauseResult, error) { return empty.ResumeClient("c") },
		func() (ClientPauseResult, error) { return empty.ResumeClientAuto("c") },
	} {
		if r, err := fn(); err != nil || r.Client != "c" || r.Changed || r.Paused {
			t.Fatalf("empty pause facade = %+v, %v", r, err)
		}
	}
}

func TestClientPauseAndResumeFacades(t *testing.T) {
	a := localApp(t)

	first, err := a.PauseClient("alice", "")
	if err != nil {
		t.Fatalf("pause: %v", err)
	}
	if !first.Paused || !first.Changed || first.Reason == "" {
		t.Fatalf("first pause = %+v", first)
	}
	again, err := a.PauseClient("alice", "hold")
	if err != nil {
		t.Fatalf("pause again: %v", err)
	}
	if !again.Paused || again.Changed || again.Reason != "hold" {
		t.Fatalf("second pause = %+v", again)
	}

	// Automatic disconnect pause must never replace an explicit pause.
	auto, err := a.PauseClientOnDisconnect("alice", "disconnected")
	if err != nil {
		t.Fatalf("auto pause: %v", err)
	}
	if !auto.Paused || auto.Changed {
		t.Fatalf("auto pause on explicit state = %+v", auto)
	}
	still, err := a.ResumeClientAuto("alice")
	if err != nil {
		t.Fatalf("resume auto: %v", err)
	}
	if !still.Paused || still.Changed {
		t.Fatalf("explicit pause must survive auto resume: %+v", still)
	}
	explicit, err := a.ResumeClient("alice")
	if err != nil {
		t.Fatalf("resume: %v", err)
	}
	if explicit.Paused || !explicit.Changed {
		t.Fatalf("resume = %+v", explicit)
	}
	noop, err := a.ResumeClient("alice")
	if err != nil {
		t.Fatalf("resume again: %v", err)
	}
	if noop.Paused || noop.Changed {
		t.Fatalf("second resume = %+v", noop)
	}

	autoPause, err := a.PauseClientOnDisconnect("bob", "gone")
	if err != nil {
		t.Fatalf("auto pause bob: %v", err)
	}
	if !autoPause.Paused || !autoPause.Changed {
		t.Fatalf("auto pause bob = %+v", autoPause)
	}
	autoResume, err := a.ResumeClientAuto("bob")
	if err != nil {
		t.Fatalf("auto resume bob: %v", err)
	}
	if autoResume.Paused || !autoResume.Changed {
		t.Fatalf("auto resume bob = %+v", autoResume)
	}
	againAuto, err := a.ResumeClientAuto("bob")
	if err != nil {
		t.Fatalf("auto resume again: %v", err)
	}
	if againAuto.Changed {
		t.Fatalf("second auto resume = %+v", againAuto)
	}
}
