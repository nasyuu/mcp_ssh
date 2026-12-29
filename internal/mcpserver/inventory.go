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

func addInventoryTools(c map[string]toolDef) {
	c[ToolHost] = toolDef{
		name: ToolHost,
		desc: "List authorised hosts or their group names. Read-only, without opening SSH connections.",
		schema: NewSchema("Registered hosts and groups.").
			Prop("action", "string", "list returns hosts, group returns distinct group names", "list", "group").
			Prop("name", "string", "exact registered name").
			Prop("group", "string", "required membership, including inherited groups").
			Prop("offset", "integer", "zero-based offset after filtering").
			Prop("limit", "integer", "page size (default 50, maximum 500)").
			Require("action").Build(),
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
		Action, Name, Group string
		Offset, Limit       int
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolHost, err)
	}
	if (in.Action != "list" && in.Action != "group") || in.Offset < 0 || in.Limit < 0 || in.Limit > 500 {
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
