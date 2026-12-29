package wire

import (
	"encoding/json"
	"time"
)

// PlanCreateRequest asks the daemon to preview an operation and freeze it
// into a change plan with an approval bound to its content hash (Q97, Q150).
type PlanCreateRequest struct {
	Kind string       `json:"kind"`
	Sync *SyncRequest `json:"sync,omitempty"`
}

// PlanInfo is the wire form of a change plan. The frozen payload stays in the
// daemon; clients see the previewed diff, lifecycle state and result.
type PlanInfo struct {
	ID              string          `json:"id"`
	Kind            string          `json:"kind"`
	Owner           string          `json:"owner"`
	Status          string          `json:"status"`
	Hash            string          `json:"hash"`
	Revision        string          `json:"revision,omitempty"`
	ApprovalID      string          `json:"approval_id,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	ExpiresAt       time.Time       `json:"expires_at,omitempty"`
	StartedAt       time.Time       `json:"started_at,omitempty"`
	FinishedAt      time.Time       `json:"finished_at,omitempty"`
	CancelRequested bool            `json:"cancel_requested,omitempty"`
	Diff            json.RawMessage `json:"diff,omitempty"`
	Result          json.RawMessage `json:"result,omitempty"`
	Error           string          `json:"error,omitempty"`
}
