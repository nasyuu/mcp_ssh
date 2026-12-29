package wire

import "mssh/internal/config"

// HostChangeRequest asks to preview or apply a change to the managed host
// catalog (Q7–Q9, Q10, Q150). Kind is one of import, add, update or delete.
// Preview returns the diff and, when applicable, the approval that binds it;
// Apply carries the ApprovalID returned by Preview.
type HostChangeRequest struct {
	Kind       string        `json:"kind"`
	Host       *config.Host  `json:"host,omitempty"`
	Hosts      []config.Host `json:"hosts,omitempty"`
	Name       string        `json:"name,omitempty"`
	ApprovalID string        `json:"approval_id,omitempty"`
}

// HostFieldChange is one differing field between two versions of a host.
type HostFieldChange struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// HostChange describes a planned add, update or delete of one host.
type HostChange struct {
	Name   string            `json:"name"`
	Action string            `json:"action"`
	Before *config.Host      `json:"before,omitempty"`
	After  *config.Host      `json:"after,omitempty"`
	Fields []HostFieldChange `json:"fields,omitempty"`
}

// HostConflict reports a host that a managed change refuses to touch
// because it is defined outside the managed catalog.
type HostConflict struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// HostChangePreview is the diff, conflict list and approval binding for a
// host change. Applied is true only on the result of an applied change.
type HostChangePreview struct {
	Kind       string         `json:"kind"`
	Revision   string         `json:"revision"`
	Hash       string         `json:"hash"`
	ApprovalID string         `json:"approval_id,omitempty"`
	Changes    []HostChange   `json:"changes,omitempty"`
	Conflicts  []HostConflict `json:"conflicts,omitempty"`
	Added      int            `json:"added"`
	Updated    int            `json:"updated"`
	Unchanged  int            `json:"unchanged"`
	Deleted    int            `json:"deleted"`
	Applied    bool           `json:"applied"`
}
