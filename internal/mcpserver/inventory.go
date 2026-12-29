package mcpserver

import (
	"context"
	"encoding/json"
	"slices"
	"sort"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// ToolHost lists registered hosts and groups visible to the caller.
const ToolHost = "mssh_host"

// ToolCredentialList exposes filtered reference metadata only.
const ToolCredentialList = "mssh_credential_list"

func addInventoryTools(c map[string]toolDef) {
	c[ToolCredentialList] = toolDef{
		name: ToolCredentialList,
		desc: "List authorised credential reference metadata. No secret values or credential changes.",
		schema: NewSchema("Credential references.").
			Prop("target", "string", "exact registered target").
			Prop("stage", "string", "authentication stage, for example ssh").
			Prop("offset", "integer", "zero-based offset after filtering").
			Prop("limit", "integer", "page size (default 50, maximum 500)").Build(),
		handler: (*Server).toolCredentialList,
	}
	hostSchema := NewSchema("Registered hosts, groups and managed host changes (Q7–Q9, Q10, Q150). list and group are read-only. "+
		"import, add, update and delete preview a managed-catalog diff first; without approval_id they only return the diff and request "+
		"a trusted human approval. With approval_id they apply the exact previewed change after re-checking policy and the configuration "+
		"revision; conflicts with hosts defined outside the managed catalog are never overwritten.").
		Prop("action", "string", "list or group (read-only); import, add, update or delete (preview or apply with approval_id)", "list", "group", "import", "add", "update", "delete").
		Prop("name", "string", "list/group: exact registered name; delete: host name to remove").
		Prop("group", "string", "list/group: required membership, including inherited groups").
		Prop("offset", "integer", "list/group: zero-based offset after filtering").
		Prop("limit", "integer", "list/group: page size (default 50, maximum 500)").
		Prop("host", "object", "add/update: full desired host definition").
		Prop("hosts", "array", "import: host definitions to add or update").
		Prop("approval_id", "string", "apply a previewed change using the human approval id returned by the preview").
		Require("action").Build()
	hostSchema["properties"].(map[string]any)["host"] = hostObjectSchema()
	hostSchema["properties"].(map[string]any)["hosts"] = map[string]any{
		"type": "array", "description": "import: host definitions to add or update", "items": hostObjectSchema(),
	}
	c[ToolHost] = toolDef{
		name:    ToolHost,
		desc:    "List authorised hosts or groups; preview, approve and apply managed host imports, additions, updates and deletions.",
		schema:  hostSchema,
		handler: (*Server).toolHost,
	}
}

func inventoryPage[T any](items []T, offset, limit int) []T {
	if limit == 0 {
		limit = 50
	}
	offset = min(offset, len(items))
	return items[offset : offset+min(limit, len(items)-offset)]
}

func (s *Server) toolHost(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Action     string          `json:"action"`
		Name       string          `json:"name"`
		Group      string          `json:"group"`
		ApprovalID string          `json:"approval_id"`
		Offset     int             `json:"offset"`
		Limit      int             `json:"limit"`
		Host       json.RawMessage `json:"host"`
		Hosts      json.RawMessage `json:"hosts"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolHost, err)
	}
	switch in.Action {
	case "list", "group":
		if len(in.Host) > 0 || len(in.Hosts) > 0 || in.ApprovalID != "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "read actions do not accept host, hosts or approval_id")
		}
	case "import", "add", "update", "delete":
		if in.Group != "" || in.Offset != 0 || in.Limit != 0 {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "host change actions do not accept group, offset or limit")
		}
		return s.hostChangeTool(ctx, in.Action, in.Name, in.ApprovalID, in.Host, in.Hosts)
	default:
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "invalid host action")
	}
	if in.Offset < 0 || in.Limit < 0 || in.Limit > 500 {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "invalid host action or page")
	}
	hosts, err := s.backend.HostList(ctx)
	if err != nil {
		return nil, nil, err
	}
	filtered := make([]wire.HostInfo, 0, len(hosts))
	for _, h := range hosts {
		if in.Name != "" && h.Name != in.Name || in.Group != "" && !slices.Contains(h.Groups, in.Group) {
			continue
		}
		filtered = append(filtered, h)
	}
	if in.Action == "group" {
		groups := []string{}
		for _, h := range filtered {
			groups = append(groups, h.Groups...)
		}
		sort.Strings(groups)
		groups = slices.Compact(groups)
		return map[string]any{"groups": inventoryPage(groups, in.Offset, in.Limit), "total": len(groups)}, nil, nil
	}
	return map[string]any{"hosts": inventoryPage(filtered, in.Offset, in.Limit), "total": len(filtered)}, nil, nil
}

func (s *Server) toolCredentialList(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Target, Stage string
		Offset, Limit int
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolCredentialList, err)
	}
	if in.Offset < 0 || in.Limit < 0 || in.Limit > 500 {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "invalid credential page")
	}
	refs, err := s.backend.CredentialList(ctx)
	if err != nil {
		return nil, nil, err
	}
	filtered := make([]wire.CredentialInfo, 0, len(refs))
	for _, ref := range refs {
		if in.Target != "" && ref.Target != in.Target || in.Stage != "" && ref.Stage != in.Stage {
			continue
		}
		filtered = append(filtered, ref)
	}
	return map[string]any{"credentials": inventoryPage(filtered, in.Offset, in.Limit), "total": len(filtered)}, nil, nil
}
