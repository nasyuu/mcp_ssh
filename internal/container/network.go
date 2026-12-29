package container

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// NetworkInfo summarizes one container runtime network (Q105).
type NetworkInfo struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Driver   string   `json:"driver,omitempty"`
	Scope    string   `json:"scope,omitempty"`
	IPv6     bool     `json:"ipv6,omitempty"`
	Internal bool     `json:"internal,omitempty"`
	Labels   string   `json:"labels,omitempty"`
	Missing  []string `json:"missing,omitempty"`
}

// Networks lists networks known to the runtime. Fields absent from a runtime
// row are reported in Missing instead of being silently defaulted.
func (c *Client) Networks(ctx context.Context) ([]NetworkInfo, error) {
	out, err := c.run(ctx, "network", "ls", "--format", "{{json .}}")
	if err != nil {
		return nil, err
	}
	networks := make([]NetworkInfo, 0)
	for _, line := range splitLines(out) {
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, fmt.Errorf("parse network list row: %w", err)
		}
		n := NetworkInfo{
			ID: rowString(row["ID"]), Name: rowString(row["Name"]),
			Driver: rowString(row["Driver"]), Scope: rowString(row["Scope"]),
			IPv6: rowBool(row["IPv6"]), Internal: rowBool(row["Internal"]),
			Labels: rowString(row["Labels"]),
		}
		if n.ID == "" {
			n.Missing = append(n.Missing, "id")
		}
		if n.Name == "" {
			n.Missing = append(n.Missing, "name")
		}
		if n.Driver == "" {
			n.Missing = append(n.Missing, "driver")
		}
		if n.Scope == "" {
			n.Missing = append(n.Missing, "scope")
		}
		networks = append(networks, n)
	}
	return networks, nil
}

func rowString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	default:
		return fmt.Sprint(t)
	}
}

func rowBool(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(strings.TrimSpace(t), "true")
	default:
		return false
	}
}

// MountUse identifies one container mounting a matching host path or volume
// name (Q105).
type MountUse struct {
	ContainerID string `json:"container_id"`
	Container   string `json:"container"`
	Mount       Mount  `json:"mount"`
}

// MountLookup finds containers whose mount source or volume name matches
// source. It inspects the containers returned by ps because the volume filter
// is not uniform across Docker, Podman and nerdctl.
func (c *Client) MountLookup(ctx context.Context, source string, all bool) ([]MountUse, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, fmt.Errorf("mount source is required")
	}
	containers, err := c.ListContainers(ctx, all)
	if err != nil {
		return nil, err
	}
	uses := make([]MountUse, 0)
	for _, summary := range containers {
		info, err := c.InspectContainer(ctx, summary.ID)
		if err != nil {
			return nil, err
		}
		for _, m := range info.Mounts {
			if mountMatches(m, source) {
				name := info.Name
				if name == "" {
					name = summary.Name
				}
				uses = append(uses, MountUse{ContainerID: info.ID, Container: name, Mount: m})
			}
		}
	}
	return uses, nil
}

func mountMatches(m Mount, source string) bool {
	if m.Source == source || m.Name == source || m.Destination == source {
		return true
	}
	trim := func(s string) string {
		if s == "/" {
			return s
		}
		return strings.TrimRight(s, "/")
	}
	return trim(m.Source) == trim(source) || trim(m.Destination) == trim(source)
}
