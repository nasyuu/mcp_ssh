package task

// Event kinds published through Options.Events. The field map always carries
// the keys below; see the Field* constants.
const (
	// EventSubmitted is published when a task is registered.
	EventSubmitted = "task.submitted"
	// EventQueued is published when a task is admitted to the run queue.
	EventQueued = "task.queued"
	// EventWaitingApproval is published when a task needs approval.
	EventWaitingApproval = "task.waiting_approval"
	// EventStarted is published right before the executor is called.
	EventStarted = "task.started"
	// EventCompleted is published for StatusSucceeded.
	EventCompleted = "task.completed"
	// EventFailed is published for StatusFailed, StatusTimedOut and
	// StatusDenied (the status field tells them apart).
	EventFailed = "task.failed"
	// EventCancelled is published for StatusCancelled.
	EventCancelled = "task.cancelled"
	// EventUnknown is published for StatusUnknown.
	EventUnknown = "task.unknown"
)

// Event field keys.
const (
	FieldID       = "id"
	FieldStatus   = "status"
	FieldExitCode = "exit_code"
	FieldDuration = "duration_ms"
	FieldClient   = "client"
	FieldTarget   = "target"
	FieldParent   = "parent"
	FieldBackend  = "backend"
	FieldReason   = "reason"
	FieldRemote   = "remote_state"
	FieldQueueLen = "queue_len"
	FieldResolved = "resolved"
)
