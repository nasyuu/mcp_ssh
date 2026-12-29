package app

import (
	"context"

	"mssh/internal/task"
)

// RevokeResult reports the effect of revoking one client (Q133): the leases
// released and the affected tasks (including unknown/unconfirmed ones).
type RevokeResult struct {
	Client        string      `json:"client"`
	RevokedLeases int         `json:"revoked_leases"`
	Tasks         []task.Task `json:"-"`
}

// EmergencyResult reports the effect of an emergency stop (Q133).
type EmergencyResult struct {
	RevokedLeases int         `json:"revoked_leases"`
	Tasks         []task.Task `json:"-"`
}

// RevokeClient revokes the write leases held by the named client and stops
// its non-terminal tasks without halting other clients (Q133). The order is
// leases first, then best-effort task stops, so no new input can be
// injected while the stop is in flight.
func (a *App) RevokeClient(ctx context.Context, client, reason string) (RevokeResult, error) {
	if reason == "" {
		reason = "client revoked"
	}
	res := RevokeResult{Client: client}
	if a.sessions != nil {
		res.RevokedLeases = a.sessions.RevokeClient(client, reason)
	}
	if a.tasks != nil {
		ts, err := a.tasks.StopClient(ctx, client, reason)
		if err != nil {
			return res, err
		}
		res.Tasks = ts
	}
	return res, nil
}

// EmergencyStop freezes new dispatch, revokes every write lease and then
// best-effort stops every non-terminal task (Q133). Unconfirmed stops stay
// in the returned Tasks with StatusUnknown/RemoteUnconfirmed. Submission
// remains frozen until ResumeTasks.
func (a *App) EmergencyStop(ctx context.Context, reason string) (EmergencyResult, error) {
	if reason == "" {
		reason = "emergency stop"
	}
	res := EmergencyResult{}
	if a.tasks != nil {
		a.tasks.Freeze()
	}
	if a.sessions != nil {
		res.RevokedLeases = a.sessions.RevokeAllLeases(reason)
	}
	if a.tasks != nil {
		ts, err := a.tasks.EmergencyStop(ctx, reason)
		if err != nil {
			return res, err
		}
		res.Tasks = ts
	}
	return res, nil
}

// ResumeTasks clears the emergency-stop freeze so new tasks are accepted
// again. It reports whether the engine was frozen.
func (a *App) ResumeTasks() bool {
	if a.tasks == nil {
		return false
	}
	return a.tasks.Resume()
}
