package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// hostObjectSchema is the strict JSON shape of one host definition
// accepted by mssh_host change actions. It mirrors config.Host.
func hostObjectSchema() map[string]any {
	props := map[string]any{
		"name":          map[string]any{"type": "string"},
		"address":       map[string]any{"type": "string"},
		"port":          map[string]any{"type": "integer"},
		"user":          map[string]any{"type": "string"},
		"aliases":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"allowed_users": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"groups":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"jump":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"init":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"fail_on":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"log_profiles":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"tags":          map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
		"attributes":    map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
		"tmux":          map[string]any{"type": "string", "enum": []string{"off", "auto", "required"}},
		"login_profile": map[string]any{"type": "string"},
		"shell":         map[string]any{"type": "string"},
		"encoding":      map[string]any{"type": "string"},
		"login":         map[string]any{"type": "string"},
		"permissions": map[string]any{
			"type": "object", "additionalProperties": false,
			"properties": map[string]any{
				"su":            map[string]any{"type": "boolean"},
				"sudo":          map[string]any{"type": "boolean"},
				"root":          map[string]any{"type": "boolean"},
				"shell":         map[string]any{"type": "boolean"},
				"agent_forward": map[string]any{"type": "boolean"},
			},
		},
		"credentials": map[string]any{
			"type": "object", "additionalProperties": false,
			"properties": map[string]any{
				"password":       map[string]any{"type": "string"},
				"private_key":    map[string]any{"type": "string"},
				"key_passphrase": map[string]any{"type": "string"},
				"agent":          map[string]any{"type": "string"},
				"certificate":    map[string]any{"type": "string"},
				"interactive":    map[string]any{"type": "string"},
				"mfa":            map[string]any{"type": "string"},
			},
		},
	}
	return map[string]any{"type": "object", "description": "host definition: name, address, port, user, groups, aliases, permissions and credential references", "additionalProperties": false, "properties": props}
}

// decodeHostStrict rejects unknown host fields and trailing JSON so the
// schema and the handler agree on the same strict contract.
func decodeHostStrict(raw json.RawMessage) (config.Host, error) {
	var h config.Host
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		return h, err
	}
	if dec.More() {
		return h, errcode.New(errcode.CodeInvalidArgument, "invalid host definition: trailing data")
	}
	return h, nil
}

func (s *Server) hostChangeTool(ctx context.Context, kind, name, approvalID string, rawHost, rawHosts json.RawMessage) (any, map[string]any, error) {
	invalid := func(msg string) (any, map[string]any, error) {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, msg)
	}
	req := wire.HostChangeRequest{Kind: kind, ApprovalID: approvalID}
	switch kind {
	case "import":
		if name != "" || len(rawHost) > 0 {
			return invalid("import accepts only hosts and approval_id")
		}
		if len(rawHosts) == 0 || strings.TrimSpace(string(rawHosts)) == "null" {
			return invalid("import requires hosts")
		}
		var items []json.RawMessage
		if err := json.Unmarshal(rawHosts, &items); err != nil {
			return invalid("hosts must be an array of host objects")
		}
		if len(items) == 0 {
			return invalid("import requires at least one host")
		}
		for _, item := range items {
			h, err := decodeHostStrict(item)
			if err != nil {
				return invalid("invalid host definition: " + err.Error())
			}
			req.Hosts = append(req.Hosts, h)
		}
	case "add", "update":
		if name != "" || len(rawHosts) > 0 {
			return invalid(kind + " accepts only host and approval_id")
		}
		if len(rawHost) == 0 || strings.TrimSpace(string(rawHost)) == "null" {
			return invalid(kind + " requires host")
		}
		h, err := decodeHostStrict(rawHost)
		if err != nil {
			return invalid("invalid host definition: " + err.Error())
		}
		req.Host = &h
	case "delete":
		if len(rawHost) > 0 || len(rawHosts) > 0 {
			return invalid("delete accepts only name and approval_id")
		}
		if strings.TrimSpace(name) == "" {
			return invalid("delete requires name")
		}
		req.Name = name
	}
	var (
		out *wire.HostChangePreview
		err error
	)
	if approvalID != "" {
		out, err = s.backend.HostChangeApply(ctx, req)
	} else {
		out, err = s.backend.HostChangePreview(ctx, req)
	}
	if err != nil {
		return nil, nil, err
	}
	return out, nil, nil
}
