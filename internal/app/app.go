// Package app wires the business services of MSSH into one facade shared by
// every entry point (daemon, CLI, TUI, REPL and MCP server).
//
// The facade owns the lifecycle of configuration, the credential store,
// storage, audit, events, policy, approvals, connections and sessions. It
// rebuilds the derived services (host registry, policy engine, connection
// settings) when the configuration changes and keeps the credential store
// locked until an operator unlocks it. Entry points call the use cases here
// instead of assembling services themselves, so the decision path
// policy → approval → execution and the audit trail are identical for
// every client (Q229).
package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"mssh/internal/approval"
	"mssh/internal/audit"
	"mssh/internal/changeplan"
	"mssh/internal/config"
	"mssh/internal/connect"
	"mssh/internal/connpool"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/event"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/redact"
	"mssh/internal/session"
	"mssh/internal/sshx"
	"mssh/internal/storage"
	"mssh/internal/task"
	"mssh/internal/transfer"
	"mssh/internal/vault"
)

// ConfirmHostKey is asked on first contact with an unknown host key. A
// nil hook refuses the connection with HUMAN_REQUIRED; interactive entry
// points install a hook that asks the operator (Q139).
type ConfirmHostKey func(ctx context.Context, ch sshx.HostKeyChallenge) error

// SetConfirmHostKey installs the first-contact confirmation hook.
func (a *App) SetConfirmHostKey(fn ConfirmHostKey) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.confirmHostKey = fn
}

func (a *App) askHostKey(ctx context.Context, ch sshx.HostKeyChallenge) error {
	a.mu.RLock()
	fn := a.confirmHostKey
	a.mu.RUnlock()
	if fn == nil {
		return errcode.New(errcode.CodeHumanRequired, "host key for "+ch.Host+" is not known; a human must confirm it")
	}
	return fn(ctx, ch)
}

// Options configures Open.
type Options struct {
	DataDir string
	Config  *config.Manager
	Logger  *slog.Logger
	Version string
	Now     func() time.Time
	// Vault overrides the credential store opened from Config.CredentialStore.
	// It exists for isolated tests and embedders that supply their own store
	// (for example a system keychain over a simulated backend). A nil Vault
	// keeps the configured store.
	Vault vault.Store
}

// App is the facade over every business service.
type App struct {
	opts   Options
	cfg    *config.Manager
	log    *slog.Logger
	now    func() time.Time
	redact *redact.Redactor

	store  *storage.Store
	vault  credVault
	creds  *cred.Service
	audit  *audit.Logger
	events *event.Bus
	plans  *changeplan.Manager

	mu        sync.RWMutex
	snap      *config.Snapshot
	hosts     *host.Registry
	engine    *policy.Engine
	approvals *approval.Service
	connect   *connect.Service
	sessions  *session.Manager

	taskExec   *TaskExecutor
	tasks      *task.Engine
	history    *taskHistory
	diag       *Diagnostics
	files      *Files
	containers *Containers
	cluster    *Cluster
	forward    *Forward
	jobs       *transfer.Manager

	hostChangeMu sync.Mutex

	confirmHostKey ConfirmHostKey
	confirmHuman   ConfirmHuman
	closeOnce      sync.Once
	closeErr       error
}

// credVault is the credential store the facade relies on.
type credVault = vault.Store

// Open builds every service from the current configuration snapshot.
func Open(ctx context.Context, opts Options) (*App, error) {
	if opts.Config == nil {
		return nil, errors.New("app: config manager is required")
	}
	if opts.DataDir == "" {
		return nil, errors.New("app: data directory is required")
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	a := &App{opts: opts, cfg: opts.Config, log: log, now: now}

	snap := opts.Config.Snapshot()
	if snap == nil {
		return nil, errors.New("app: configuration is not loaded")
	}
	a.redact = buildRedactor(*snap.Config)

	st, err := storage.Open(ctx, filepath.Join(opts.DataDir, "state.db"))
	if err != nil {
		return nil, fmt.Errorf("app: open storage: %w", err)
	}
	if err := st.Migrate(ctx); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("app: migrate storage: %w", err)
	}
	a.store = st

	plans, err := changeplan.Open(ctx, changeplan.Options{
		Now:   now,
		Store: &planStore{prefix: "plan/", put: st.PutKV, list: st.ListKV},
	})
	if err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("app: open change plans: %w", err)
	}
	a.plans = plans

	var vs credVault
	if opts.Vault != nil {
		vs = opts.Vault
	} else {
		opened, err := cred.Open(ctx, opts.DataDir, snap.Config.CredentialStore)
		if err != nil {
			_ = st.Close()
			return nil, fmt.Errorf("app: open credential store: %w", err)
		}
		vs = opened
	}
	a.vault = vs
	a.creds = cred.New(vs, snap.Config.Security.Lock, cred.WithClock(now), cred.WithUnattended(snap.Config.Security.Unattended))

	cfg := *snap.Config
	auditDir := cfg.Audit.Dir
	if auditDir == "" {
		auditDir = filepath.Join(opts.DataDir, "audit")
	}
	retention := map[audit.Class]time.Duration{}
	for k, v := range cfg.Audit.Retention {
		retention[audit.Class(k)] = v.Duration
	}
	al, err := audit.Open(audit.Options{
		Dir:          auditDir,
		MaxSizeBytes: cfg.Audit.MaxSize,
		MinFreeBytes: cfg.Audit.MinFree,
		Retention:    retention,
		Redact:       a.redact.Text,
		Now:          now,
		Logger:       log,
		VerifyOnOpen: true,
	})
	if err != nil {
		_ = st.Close()
		_ = vs.Close()
		return nil, fmt.Errorf("app: open audit log: %w", err)
	}
	a.audit = al
	a.events = event.New(event.Options{Now: now, Redact: a.redact.Text, Logger: log})
	hist, err := newTaskHistory(filepath.Join(opts.DataDir, historyDir), func() *task.Engine { return a.tasks }, log)
	if err != nil {
		_ = a.Close()
		return nil, fmt.Errorf("app: open task history: %w", err)
	}
	a.history = hist
	diag, err := newDiagnostics(a, opts.DataDir)
	if err != nil {
		_ = a.Close()
		return nil, fmt.Errorf("app: open diagnostics: %w", err)
	}
	a.diag = diag
	a.files = newFiles(a, opts.DataDir)
	a.containers = newContainers(a)
	a.cluster = newCluster(a)
	a.forward = newForward(a)
	a.jobs = transfer.NewManager()

	if err := a.rebind(snap); err != nil {
		_ = a.Close()
		return nil, err
	}
	if a.sessions != nil {
		if recs := a.sessions.Recover(); len(recs) > 0 {
			a.log.Info("app: marked persisted sessions interrupted after restart", "count", len(recs))
		}
	}
	if recovered, err := a.Recover(); err != nil {
		a.log.Warn("app: task recovery failed", "err", err)
	} else if len(recovered) > 0 {
		a.log.Info("app: marked unfinished tasks unknown after restart", "count", len(recovered))
	}
	return a, nil
}

func buildRedactor(cfg config.Config) *redact.Redactor {
	opts := []redact.Option{}
	for _, r := range cfg.Redaction.Rules {
		re, err := regexp.Compile(r.Pattern)
		if err != nil {
			continue
		}
		opts = append(opts, redact.WithExtraRules(redact.Rule{Name: r.Name, Pattern: re}))
	}
	return redact.New(opts...)
}

// DefaultDialTimeout bounds the connection handshake when the configuration
// does not carry a value.
const DefaultDialTimeout = 15 * time.Second

// rebind rebuilds the services that derive from the configuration.
func (a *App) rebind(snap *config.Snapshot) error {
	cfg := *snap.Config
	hosts, err := host.New(cfg)
	if err != nil {
		return errcode.Wrap(errcode.CodeConfigInvalid, "invalid host definitions", err)
	}
	engine, err := policy.NewEngine(cfg)
	if err != nil {
		return errcode.Wrap(errcode.CodeConfigInvalid, "invalid policy rules", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.snap = snap
	a.hosts = hosts
	a.engine = engine
	if a.approvals == nil {
		a.approvals = approval.NewService(newApprovalStore(a.store))
		a.approvals.SetClock(a.now)
	}
	conn := connect.New(connect.Options{
		Hosts:             hosts,
		Creds:             a.creds,
		Policy:            engine,
		KnownHostsFile:    filepath.Join(a.opts.DataDir, "known_hosts"),
		ConfirmHostKey:    a.askHostKey,
		Approve:           a.approveDecision,
		Pool:              connpool.New(connpool.Options{MaxIdle: cfg.Limits.MaxSessionsPerClient, MaxPerHost: cfg.Limits.MaxSessionsPerHost, IdleTimeout: cfg.Sessions.IdleConnection.Duration}),
		Timeout:           DefaultDialTimeout,
		Keepalive:         cfg.Sessions.Keepalive.Duration,
		KeepaliveFailures: cfg.Sessions.KeepaliveFailures,
		Logger:            a.log,
	})
	a.connect = conn
	if a.sessions == nil {
		a.sessions = session.NewManager(session.Options{
			Connect:          conn,
			Creds:            a.creds,
			Store:            session.NewFileStore(filepath.Join(a.opts.DataDir, "sessions")),
			Limits:           cfg.Limits,
			Settings:         cfg.Sessions,
			Timeout:          DefaultDialTimeout,
			Now:              a.now,
			Logger:           a.log,
			Poll:             10 * time.Second,
			ApprovePrivilege: a.approvePrivilege,
			Redact:           a.redact.Text,
		})
		a.sessions.SetTransferAuthorizer(a.authorizeTransfer)
	} else {
		a.sessions.SetConnect(conn)
	}
	if a.tasks == nil {
		a.taskExec = NewTaskExecutor(a)
		var err error
		a.tasks, err = task.New(task.Options{
			Executor: a.taskExec,
			Limits:   taskLimits(cfg.Limits),
			Now:      a.now,
			Logger:   a.log,
			Events:   a,
		})
		if err != nil {
			return errcode.Wrap(errcode.CodeConfigInvalid, "task engine", err)
		}
	}
	return nil
}

// taskLimits maps the configured concurrency ceilings to task engine
// limits. Unset values (0) take the engine defaults (Q52).
func taskLimits(l config.Limits) task.Limits {
	out := task.Limits{
		GlobalRunning: l.MaxConcurrentTasks,
		PerHost:       l.MaxTasksPerHost,
		PerClient:     l.MaxTasksPerClient,
		QueueMax:      l.MaxTaskQueue,
	}
	if len(l.MaxTasksPerBackend) > 0 {
		out.PerBackend = make(map[task.Backend]int, len(l.MaxTasksPerBackend))
		for k, v := range l.MaxTasksPerBackend {
			out.PerBackend[task.Backend(k)] = v
		}
	}
	return out
}
