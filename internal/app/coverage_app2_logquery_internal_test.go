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

func TestCovApp2LogQueryRedaction(t *testing.T) {
	r := redact.New()
	events := []logsource.Event{{
		Raw:     "token=abc123 value",
		Message: "password=hunter2 leaked",
		File:    "/var/log/secret-token=filetoken.log",
		Fields: map[string]any{
			"password":      "p@ss",
			"empty_token":   "",
			"nested":        map[string]any{"api_key": "k1", "list": []any{"token=abc123", 42, map[string]any{"credential": "c1"}}},
			"tags":          []string{"token=abc123", "plain"},
			"authorization": "Bearer xyz",
			"count":         3,
		},
		Lines: []logsource.Entry{{
			Raw:     "Authorization: Bearer xyz",
			Message: "password=hunter2",
			File:    "filetoken",
			Fields:  map[string]any{"private_key": "pk", "visible": "ok"},
		}},
	}}
	redactQueryEvents(r, events)
	ev := events[0]
	if strings.Contains(ev.Raw, "abc123") || strings.Contains(ev.Message, "hunter2") || strings.Contains(ev.File, "filetoken") {
		t.Fatalf("event text not redacted: %+v", ev)
	}
	if ev.Fields["password"] != redact.DefaultPlaceholder || ev.Fields["authorization"] != redact.DefaultPlaceholder {
		t.Fatalf("sensitive fields not replaced: %+v", ev.Fields)
	}
	if ev.Fields["empty_token"] != "" {
		t.Fatalf("empty sensitive field should stay empty: %+v", ev.Fields["empty_token"])
	}
	if ev.Fields["count"] != 3 {
		t.Fatalf("non-sensitive scalar changed: %+v", ev.Fields["count"])
	}
	nested := ev.Fields["nested"].(map[string]any)
	if nested["api_key"] != redact.DefaultPlaceholder {
		t.Fatalf("nested sensitive field: %+v", nested)
	}
	list := nested["list"].([]any)
	if strings.Contains(list[0].(string), "abc123") || list[1] != 42 {
		t.Fatalf("nested list not redacted properly: %+v", list)
	}
	if strings.Contains(list[2].(map[string]any)["credential"].(string), "c1") {
		t.Fatalf("deeply nested map not redacted: %+v", list[2])
	}
	tags := ev.Fields["tags"].([]string)
	if strings.Contains(tags[0], "abc123") || tags[1] != "plain" {
		t.Fatalf("string slice not redacted: %+v", tags)
	}
	line := ev.Lines[0]
	if strings.Contains(line.Raw, "xyz") || strings.Contains(line.Message, "hunter2") || line.Fields["private_key"] != redact.DefaultPlaceholder || line.Fields["visible"] != "ok" {
		t.Fatalf("line not redacted: %+v", line)
	}
	if got := redactQueryFields(r, nil); got != nil {
		t.Fatalf("nil fields must stay nil, got %+v", got)
	}

	// A nil redactor is a no-op guard.
	untouched := []logsource.Event{{Raw: "password=hunter2"}}
	redactQueryEvents(nil, untouched)
	if untouched[0].Raw != "password=hunter2" {
		t.Fatal("nil redactor must not modify events")
	}
}

func TestCovApp2SensitiveQueryField(t *testing.T) {
	for _, name := range []string{"Password", "db_passwd", "client_secret", "access_token", "api_key", "APIKEY", "Authorization", "Set-Cookie", "credential", "private_key"} {
		if !sensitiveQueryField(name) {
			t.Fatalf("%q should be sensitive", name)
		}
	}
	for _, name := range []string{"user", "level", "message", "count"} {
		if sensitiveQueryField(name) {
			t.Fatalf("%q should not be sensitive", name)
		}
	}
}

func TestCovApp2ClassifyQueryError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := classifyQueryError(ctx, errors.New("anything")); errcode.Code(err) != errcode.CodeCommandTimeout {
		t.Fatalf("cancelled context: %v", err)
	}
	for _, msg := range []string{"invalid log query x", "invalid log filter y", "cannot be combined", "size exceeds limit", "negative window"} {
		if err := classifyQueryError(context.Background(), errors.New(msg)); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("%q: %v", msg, err)
		}
	}
	if err := classifyQueryError(context.Background(), errors.New("dial failed")); errcode.Code(err) != errcode.CodeConnectionFailed {
		t.Fatalf("other query failure: %v", err)
	}
}
