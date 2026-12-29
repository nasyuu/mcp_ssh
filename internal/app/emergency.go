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

// ClientPauseResult reports the effect of pausing or resuming one client
// (Q133). Tasks are the queued tasks paused or the paused tasks resumed;
// Changed reports whether the client's pause state actually changed.
type ClientPauseResult struct {
	Client  string      `json:"client"`
	Paused  bool        `json:"paused"`
	Changed bool        `json:"changed"`
	Reason  string      `json:"reason,omitempty"`
	Tasks   []task.Task `json:"-"`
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

// PauseClient pauses a client (Q133): its queued tasks become paused and it
// may not submit new work or send input until ResumeClient. Running tasks
// continue because no portable remote suspend primitive exists.
func (a *App) PauseClient(client, reason string) (ClientPauseResult, error) {
	return a.pauseClient(client, reason, false)
}

// PauseClientOnDisconnect is the automatic pause applied when a client's
// last IPC session ends (Q133). It does not replace an explicit pause.
func (a *App) PauseClientOnDisconnect(client, reason string) (ClientPauseResult, error) {
	return a.pauseClient(client, reason, true)
}

func (a *App) pauseClient(client, reason string, auto bool) (ClientPauseResult, error) {
	res := ClientPauseResult{Client: client, Reason: reason}
	if a.tasks == nil {
		return res, nil
	}
	was := a.tasks.ClientPaused(client)
	var ts []task.Task
	var err error
	if auto {
		ts, err = a.tasks.PauseClientOnDisconnect(client, reason)
	} else {
		ts, err = a.tasks.PauseClient(client, reason)
	}
	if err != nil {
		return res, err
	}
	res.Tasks = ts
	res.Paused = a.tasks.ClientPaused(client)
	res.Changed = !was && res.Paused
	if res.Reason == "" {
		res.Reason = a.tasks.PausedReason(client)
	}
	return res, nil
}

// ResumeClient clears a client's paused state and requeues its paused tasks
// (Q133). Resuming a client that is not paused is a no-op.
func (a *App) ResumeClient(client string) (ClientPauseResult, error) {
	return a.resumeClient(client, false)
}

// ResumeClientAuto clears only an automatic disconnect pause (Q133). An
// explicit pause stays in force until ResumeClient is called.
func (a *App) ResumeClientAuto(client string) (ClientPauseResult, error) {
	return a.resumeClient(client, true)
}

func (a *App) resumeClient(client string, autoOnly bool) (ClientPauseResult, error) {
	res := ClientPauseResult{Client: client}
	if a.tasks == nil {
		return res, nil
	}
	was := a.tasks.ClientPaused(client)
	res.Reason = a.tasks.PausedReason(client)
	var ts []task.Task
	var err error
	if autoOnly {
		ts, err = a.tasks.ResumeClientAuto(client)
	} else {
		ts, err = a.tasks.ResumeClient(client)
	}
	if err != nil {
		return res, err
	}
	res.Tasks = ts
	res.Paused = a.tasks.ClientPaused(client)
	res.Changed = was && !res.Paused
	return res, nil
}
