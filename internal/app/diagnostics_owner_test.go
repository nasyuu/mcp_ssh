package app

import (
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/transfer"
	"mssh/internal/wire"
)

func TestCaptureIsolatedByRegistration(t *testing.T) {
	a := localApp(t)
	d := a.Diagnostics()
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	alice := transfer.WithOwner(t.Context(), "registered-id-1")
	bob := transfer.WithOwner(t.Context(), "registered-id-2")
	first, err := d.Capture(alice, who, wire.CaptureRequest{Action: "start", Name: "private"})
	if err != nil {
		t.Fatal(err)
	}
	id := first.Capture.ID
	list, err := d.Capture(bob, who, wire.CaptureRequest{Action: "list"})
	if err != nil || len(list.Summaries) != 0 {
		t.Errorf("other registration sees capture: %+v %v", list, err)
	}
	second, err := d.Capture(bob, who, wire.CaptureRequest{Action: "start", Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"get", "summary", "stop", "mark", "export", "add_events", "compare"} {
		req := wire.CaptureRequest{Action: action, CaptureID: id, Name: "mark", OutDir: t.TempDir()}
		if action == "compare" {
			req.CaptureID = second.Capture.ID
			req.CompareID = id
		}
		if _, err := d.Capture(bob, who, req); errcode.Code(err) != errcode.CodeNotFound {
			t.Errorf("%s: %v", action, err)
		}
	}
	for _, action := range []string{"get", "stop"} {
		got, err := d.Capture(alice, who, wire.CaptureRequest{Action: action, CaptureID: id})
		if err != nil || got.Capture == nil || got.Summary == nil || got.Summary.ID != id {
			t.Errorf("%s: missing capture summary %v", action, err)
		}
	}
}
