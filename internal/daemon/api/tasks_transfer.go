package api

import (
	"context"

	"mssh/internal/errcode"
	"mssh/internal/task"
	"mssh/internal/transfer"
	"mssh/internal/wire"
)

// taskBackendTransfer marks task records projected from asynchronous transfer
// jobs (Q88).
const taskBackendTransfer = "transfer"

// transferJobForTask resolves an asynchronous transfer job visible to the
// caller. ok is false when the job does not exist or belongs to another
// registration; those two cases are indistinguishable to the caller.
func (s *API) transferJobForTask(ctx context.Context, id string) (transfer.Job, bool, error) {
	job, err := s.a.TransferJob(id)
	if err != nil {
		switch errcode.Code(err) {
		case errcode.CodeNotFound, errcode.CodeUnavailable:
			return transfer.Job{}, false, nil
		default:
			return transfer.Job{}, false, err
		}
	}
	if !job.OwnedBy(ctx) {
		return transfer.Job{}, false, nil
	}
	return job, true, nil
}

// unifiedTransferStatus translates the transfer manager vocabulary into the
// generic task statuses. Unknown or future states stay visible as "unknown"
// instead of being reported as a success or silently dropped.
func unifiedTransferStatus(status transfer.JobStatus) string {
	switch status {
	case transfer.StatusPending:
		return string(task.StatusPending)
	case transfer.StatusRunning:
		return string(task.StatusRunning)
	case transfer.StatusPaused:
		return string(task.StatusPaused)
	case transfer.StatusCompleted:
		return string(task.StatusSucceeded)
	case transfer.StatusFailed:
		return string(task.StatusFailed)
	case transfer.StatusCancelled:
		return string(task.StatusCancelled)
	default:
		return string(task.StatusUnknown)
	}
}

// transferTaskInfo projects a job snapshot onto the generic task record.
// Callers must have checked job.OwnedBy; client is the authenticated client
// display name, never a job-supplied label.
func transferTaskInfo(job transfer.Job, client string) *wire.TaskInfo {
	info := &wire.TaskInfo{
		ID:          job.ID,
		Client:      client,
		Command:     job.Kind,
		Backend:     taskBackendTransfer,
		Status:      unifiedTransferStatus(job.Status),
		RemoteState: task.RemoteUnknown,
		CreatedAt:   job.CreatedAt,
		Error:       job.Error,
		Progress: &wire.TaskProgress{
			Kind:        job.Kind,
			Label:       job.Label,
			Source:      job.Source,
			Destination: job.Destination,
			Bytes:       job.Bytes,
			Total:       job.Total,
			Percent:     transferPercent(job.Bytes, job.Total),
			SpeedBPS:    job.Speed,
			ETASeconds:  job.ETA,
			SHA256:      job.SHA256,
			Resumable:   job.Resumable,
			Pausable:    job.Pausable,
		},
	}
	if !job.StartedAt.IsZero() {
		started := job.StartedAt
		info.StartedAt = &started
	}
	if !job.FinishedAt.IsZero() {
		finished := job.FinishedAt
		info.FinishedAt = &finished
	}
	return info
}

func transferPercent(bytes, total int64) float64 {
	if bytes <= 0 || total <= 0 {
		return 0
	}
	percent := float64(bytes) / float64(total) * 100
	if percent > 100 {
		return 100
	}
	return percent
}

// transferTaskOutput represents a transfer job's empty output stream. There
// are no bytes to follow; the reader is done once the job is terminal.
func transferTaskOutput(job transfer.Job) *wire.TaskOutput {
	switch unifiedTransferStatus(job.Status) {
	case string(task.StatusSucceeded), string(task.StatusFailed), string(task.StatusCancelled):
		return &wire.TaskOutput{Bytes: []byte{}, Done: true}
	default:
		return &wire.TaskOutput{Bytes: []byte{}, Done: false}
	}
}
