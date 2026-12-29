package api

import (
	"context"

	"mssh/internal/daemon"
	"mssh/internal/task"
	"mssh/internal/wire"
)

// handleClientRevoked stops the revoked client's tasks and its write leases
// after the daemon has closed its IPC sessions (Q133). Its fields are merged
// into the client.revoke response.
func (s *API) handleClientRevoked(ctx context.Context, rec daemon.ClientRecord) map[string]any {
	name := rec.Name
	if name == "" {
		name = rec.ID
	}
	res, err := s.a.RevokeClient(ctx, name, "client revoked")
	if err != nil {
		return map[string]any{"pause_error": err.Error()}
	}
	fields := map[string]any{"revoked_leases": res.RevokedLeases}
	return mergeTaskFields(fields, res.Tasks)
}

// mergeTaskFields adds the affected and still-unconfirmed tasks to fields.
// Both lists are always present (possibly empty) so callers can rely on the
// response shape.
func mergeTaskFields(fields map[string]any, tasks []task.Task) map[string]any {
	affected := make([]wire.TaskInfo, 0, len(tasks))
	unconfirmed := []wire.TaskInfo{}
	for _, t := range tasks {
		info := taskInfo(t)
		affected = append(affected, info)
		if t.Status == task.StatusUnknown && t.RemoteState == task.RemoteUnconfirmed {
			unconfirmed = append(unconfirmed, info)
		}
	}
	fields["affected_tasks"] = affected
	fields["unconfirmed_tasks"] = unconfirmed
	return fields
}
