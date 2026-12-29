package api

import (
	"context"

	"fmt"

	"mssh/internal/daemon"
	"mssh/internal/errcode"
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

// handleClientDisconnected pauses tasks owned by a client whose last IPC
// session ended without revocation (Q133).
func (s *API) handleClientDisconnected(_ context.Context, rec daemon.ClientRecord) {
	name := rec.Name
	if name == "" {
		name = rec.ID
	}
	_, _ = s.a.PauseClientOnDisconnect(name, "client disconnected")
}

// handleClientConnected clears an automatic disconnect pause when the client
// reconnects; an explicit pause stays in force (Q133).
func (s *API) handleClientConnected(_ context.Context, rec daemon.ClientRecord) {
	name := rec.Name
	if name == "" {
		name = rec.ID
	}
	_, _ = s.a.ResumeClientAuto(name)
}

// clientName resolves a task-owning client name from an id or a name.
func (s *API) clientName(ctx context.Context, ref string) (string, error) {
	if ref == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "client is required")
	}
	list, err := s.d.Clients().List(ctx)
	if err != nil {
		return "", err
	}
	for _, rec := range list {
		if rec.ID == ref {
			if rec.Name != "" {
				return rec.Name, nil
			}
			return rec.ID, nil
		}
	}
	for _, rec := range list {
		if rec.Name == ref {
			return rec.Name, nil
		}
	}
	return "", errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("unknown client %q", ref))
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
