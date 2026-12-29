package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/logsource"
	"mssh/internal/redact"
)

func TestRedactQueryEventsRemovesSecretsRecursively(t *testing.T) {
	r := redact.New()
	events := []logsource.Event{{
		Raw:     "ERROR password=hunter2 Authorization: Bearer tok123",
		Message: "login api_key=sk-test-secret failed",
		File:    "/var/log/token=filesecret.log",
		Fields: map[string]any{
			"password": "hunter2",
			"nested":   map[string]any{"token": "Bearer tok123"},
			"items":    []any{"api_key=sk-test-secret", map[string]any{"secret": "hunter2"}},
		},
		Lines: []logsource.Entry{{
			Raw:     "ERROR password=hunter2",
			Message: "Authorization: Bearer tok123",
			File:    "/var/log/api_key=sk-test-secret.log",
			Fields:  map[string]any{"password": "hunter2", "list": []string{"token=tok123"}},
		}},
	}}
	redactQueryEvents(r, events)
	ev := events[0]
	all := ev.Raw + ev.Message + ev.File
	for _, secret := range []string{"hunter2", "tok123", "sk-test-secret", "filesecret"} {
		if strings.Contains(all, secret) {
			t.Fatalf("secret %q survived in event text: %q", secret, all)
		}
	}
	if !strings.Contains(ev.Raw, redact.DefaultPlaceholder) {
		t.Fatalf("placeholder missing: %q", ev.Raw)
	}
	if !strings.Contains(ev.Lines[0].Raw, redact.DefaultPlaceholder) || !strings.Contains(ev.Lines[0].Message, redact.DefaultPlaceholder) {
		t.Fatalf("line not redacted: %+v", ev.Lines[0])
	}
	if !strings.Contains(ev.Lines[0].File, redact.DefaultPlaceholder) {
		t.Fatalf("line file not redacted: %q", ev.Lines[0].File)
	}
	fields := ev.Fields
	if fields["password"] == "hunter2" || strings.Contains(fields["password"].(string), "hunter2") {
		t.Fatalf("top-level field leaked: %#v", fields["password"])
	}
	nested := fields["nested"].(map[string]any)
	if strings.Contains(nested["token"].(string), "tok123") {
		t.Fatalf("nested token leaked: %#v", nested["token"])
	}
	items := fields["items"].([]any)
	if strings.Contains(items[0].(string), "sk-test-secret") {
		t.Fatalf("slice item leaked: %#v", items[0])
	}
	m := items[1].(map[string]any)
	if strings.Contains(m["secret"].(string), "hunter2") {
		t.Fatalf("nested slice map leaked: %#v", m)
	}
	lineFields := ev.Lines[0].Fields
	if strings.Contains(lineFields["password"].(string), "hunter2") {
		t.Fatalf("line field leaked: %#v", lineFields["password"])
	}
	lineList := lineFields["list"].([]string)
	if strings.Contains(lineList[0], "tok123") {
		t.Fatalf("line string slice leaked: %#v", lineList)
	}
	// Idempotence: redacting an already redacted event must not corrupt it.
	before := events[0].Raw
	redactQueryEvents(r, events)
	if events[0].Raw != before {
		t.Fatalf("redaction not idempotent: %q != %q", events[0].Raw, before)
	}
}

func TestClassifyQueryErrorCodes(t *testing.T) {
	if code := errcode.Code(classifyQueryError(context.Background(), errors.New("logsource: invalid log query mode"))); code != errcode.CodeInvalidArgument {
		t.Fatalf("invalid mode code %s", code)
	}
	if code := errcode.Code(classifyQueryError(context.Background(), errors.New("logsource: query app.log: stat failed"))); code != errcode.CodeConnectionFailed {
		t.Fatalf("connection code %s", code)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := classifyQueryError(ctx, context.Canceled)
	if code := errcode.Code(err); code != errcode.CodeCommandTimeout {
		t.Fatalf("cancel code %s", code)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel cause not preserved: %v", err)
	}
}
