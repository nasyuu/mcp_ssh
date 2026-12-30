// Package api implements the daemon's business methods (wire.Backend
// semantics) over the local IPC transport and binds them to the application
// core. Every method authenticates the caller from the IPC session (never
// from request fields), enforces client isolation (Q34) and converts errors
// to stable errcode values without leaking secrets.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"mssh/internal/app"
	"mssh/internal/approval"
	"mssh/internal/connect"
	"mssh/internal/cred"
	"mssh/internal/daemon"
	"mssh/internal/errcode"
	"mssh/internal/event"
	"mssh/internal/host"
	"mssh/internal/ipc"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/storage"
	"mssh/internal/task"
	"mssh/internal/transfer"
	"mssh/internal/vault"
	"mssh/internal/wire"
)

const (
	defaultEventLimit = 100
	maxEventLimit     = 1000
	journalCap        = 10000
)

// API is the registered business surface of a daemon. Close releases its
// background subscriptions and terminal buffers.
type API struct {
	d *daemon.Daemon
	a *app.App

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	once   sync.Once

	journal *eventJournal
	sub     *event.Subscription

	feedsMu sync.Mutex
	feeds   map[session.ID]*screenFeed
}

// Register wires the business methods into d and returns the API handle.
// The daemon must not be started yet.
func Register(d *daemon.Daemon, a *app.App) *API {
	ctx, cancel := context.WithCancel(context.Background())
	s := &API{d: d, a: a, ctx: ctx, cancel: cancel, feeds: map[session.ID]*screenFeed{}}
	s.journal = &eventJournal{}
	if bus := a.Events(); bus != nil {
		if sub, err := bus.Subscribe(ctx, event.Filter{}); err == nil {
			s.sub = sub
			s.wg.Add(1)
			go s.collectEvents(ctx, sub)
		}
	}
	s.routes()
	d.OnClientRevoked(s.handleClientRevoked)
	d.OnClientDisconnected(s.handleClientDisconnected)
	d.OnClientConnected(s.handleClientConnected)
	return s
}

// Close stops the event collector and detaches every terminal observer. It
// is idempotent.
func (s *API) Close() {
	s.once.Do(func() {
		s.cancel()
		if s.sub != nil {
			_ = s.sub.Close()
		}
		s.wg.Wait()
		s.feedsMu.Lock()
		feeds := s.feeds
		s.feeds = map[session.ID]*screenFeed{}
		s.feedsMu.Unlock()
		for _, f := range feeds {
			f.close()
		}
	})
}

func (s *API) collectEvents(ctx context.Context, sub *event.Subscription) {
	defer s.wg.Done()
	var lastDropped uint64
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub.Events():
			if !ok {
				return
			}
			if d := sub.Dropped(); d > lastDropped {
				s.journal.recordDropped(int(d - lastDropped))
				lastDropped = d
			}
			s.journal.append(ev)
		}
	}
}

// --- event journal -------------------------------------------------------

type journalEntry struct {
	seq uint64
	ev  event.Event
}

type eventJournal struct {
	mu      sync.Mutex
	entries []journalEntry
	next    uint64
	dropped int
}

func (j *eventJournal) append(ev event.Event) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.next++
	j.entries = append(j.entries, journalEntry{seq: j.next, ev: ev})
	if len(j.entries) > journalCap {
		n := len(j.entries) - journalCap
		j.entries = append([]journalEntry(nil), j.entries[n:]...)
	}
}

func (j *eventJournal) recordDropped(n int) {
	j.mu.Lock()
	j.dropped += n
	j.mu.Unlock()
}

// page returns the events after cursor, oldest first.
func (j *eventJournal) page(cursor string, limit int) (*wire.EventPage, error) {
	return j.pageFiltered(cursor, limit, nil)
}

func (j *eventJournal) pageFiltered(cursor string, limit int, allow func(event.Event) bool) (*wire.EventPage, error) {
	var after uint64
	if cursor != "" {
		v, err := strconv.ParseUint(cursor, 10, 64)
		if err != nil {
			return nil, errcode.New(errcode.CodeInvalidArgument, "invalid cursor")
		}
		after = v
	}
	if limit <= 0 {
		limit = defaultEventLimit
	}
	if limit > maxEventLimit {
		limit = maxEventLimit
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	out := wire.EventPage{Events: make([]wire.EventInfo, 0), Cursor: cursor, Dropped: j.dropped}
	if after > j.next {
		after = j.next
		out.Cursor = strconv.FormatUint(after, 10)
	}
	if len(j.entries) > 0 && after+1 < j.entries[0].seq {
		out.Dropped += int(j.entries[0].seq - after - 1)
	}
	for _, e := range j.entries {
		if e.seq <= after {
			continue
		}
		out.Cursor = strconv.FormatUint(e.seq, 10)
		if allow != nil && !allow(e.ev) {
			continue
		}
		out.Events = append(out.Events, eventInfo(e.ev))
		if len(out.Events) >= limit {
			break
		}
	}
	return &out, nil
}

func eventInfo(ev event.Event) wire.EventInfo {
	data := make(map[string]any, len(ev.Payload))
	for k, v := range ev.Payload {
		data[k] = v
	}
	if len(data) == 0 {
		data = nil
	}
	return wire.EventInfo{
		ID:     ev.ID,
		Stream: ev.Stream,
		Seq:    ev.Seq,
		Time:   ev.Time,
		Kind:   string(ev.Kind),
		Data:   data,
	}
}

// --- routing -------------------------------------------------------------

type handlerFunc func(ctx context.Context, who policy.ClientInfo, params json.RawMessage) (any, error)

func (s *API) route(method string, humanOnly bool, fn handlerFunc) {
	s.d.Handle(method, humanOnly, func(ctx context.Context, req *ipc.Request, params json.RawMessage) (any, error) {
		rec, ok := s.d.RequestClient(ctx, req)
		if !ok {
			return nil, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "client is not authenticated"}
		}
		who := policy.ClientInfo{ID: rec.ID, Name: rec.Name, Kind: rec.Kind, Human: rec.Human}
		ctx = app.WithClient(ctx, who)
		ctx = transfer.WithOwner(ctx, rec.ID)
		out, err := fn(ctx, who, params)
		if err != nil {
			return nil, toIPCError(err)
		}
		return out, nil
	})
}

// decode strictly decodes params into T. Missing or null params yield the
// zero value.
func decode[T any](params json.RawMessage) (T, error) {
	var v T
	if len(params) == 0 || string(params) == "null" {
		return v, nil
	}
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return v, &ipc.Error{Code: ipc.CodeInvalidParams, Message: "invalid parameters: " + err.Error()}
	}
	if dec.More() {
		return v, &ipc.Error{Code: ipc.CodeInvalidParams, Message: "invalid parameters: trailing data"}
	}
	return v, nil
}

// toIPCError converts an application error into the transport error form
// with a stable code and a message that never carries secrets.
func toIPCError(err error) error {
	if err == nil {
		return nil
	}
	var ie *ipc.Error
	if errors.As(err, &ie) {
		return ie
	}
	var ae *app.ApprovalRequiredError
	if errors.As(err, &ae) {
		return &ipc.Error{
			Code:    errcode.CodeApprovalRequired,
			Message: "approval required: " + ae.Item.Action,
			Data:    map[string]any{"approval_id": ae.ApprovalID},
		}
	}
	var ce *errcode.Error
	if errors.As(err, &ce) {
		msg := ce.Message
		if msg == "" && ce.Cause != nil {
			msg = ce.Cause.Error()
		}
		if msg == "" {
			msg = ce.Code
		}
		return &ipc.Error{Code: ce.Code, Message: msg, Retryable: ce.RetryableHint()}
	}
	code := ""
	msg := "internal error"
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		code, msg = ipc.CodeTimeout, "request timed out"
	case errors.Is(err, context.Canceled):
		code, msg = ipc.CodeCanceled, "request canceled"
	default:
		code = ipc.CodeInternal
	}
	return &ipc.Error{Code: code, Message: msg, Retryable: true}
}

func notFound(msg string) error { return errcode.New(errcode.CodeNotFound, msg) }

// --- routes --------------------------------------------------------------

func (s *API) routes() {
	s.route("daemon.status", false, func(ctx context.Context, _ policy.ClientInfo, _ json.RawMessage) (any, error) {
		return s.status(ctx), nil
	})
	s.route("daemon.lock", true, func(_ context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			Reason string `json:"reason"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return nil, s.lock(p.Reason)
	})
	s.route("daemon.unlock", true, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.UnlockRequest](raw)
		if err != nil {
			return nil, err
		}
		return nil, s.unlock(ctx, who, p.Passphrase)
	})
	s.route("daemon.emergency_stop", true, func(ctx context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			Reason string `json:"reason"`
		}](raw)
		if err != nil {
			return nil, err
		}
		res, err := s.a.EmergencyStop(ctx, p.Reason)
		if err != nil {
			return nil, err
		}
		fields := map[string]any{"halted": true, "revoked_leases": res.RevokedLeases}
		return mergeTaskFields(fields, res.Tasks), nil
	})
	s.route("daemon.resume", true, func(_ context.Context, _ policy.ClientInfo, _ json.RawMessage) (any, error) {
		return map[string]any{"resumed": s.a.ResumeTasks()}, nil
	})
	s.route("client.pause", true, func(ctx context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			Client string `json:"client"`
			Reason string `json:"reason"`
		}](raw)
		if err != nil {
			return nil, err
		}
		name, err := s.clientName(ctx, p.Client)
		if err != nil {
			return nil, err
		}
		res, err := s.a.PauseClient(name, p.Reason)
		if err != nil {
			return nil, err
		}
		fields := map[string]any{
			"client": res.Client, "paused": res.Paused, "changed": res.Changed, "reason": res.Reason,
		}
		return mergeTaskFields(fields, res.Tasks), nil
	})
	s.route("client.resume", true, func(ctx context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			Client string `json:"client"`
		}](raw)
		if err != nil {
			return nil, err
		}
		name, err := s.clientName(ctx, p.Client)
		if err != nil {
			return nil, err
		}
		res, err := s.a.ResumeClient(name)
		if err != nil {
			return nil, err
		}
		fields := map[string]any{
			"client": res.Client, "paused": res.Paused, "resumed": res.Changed, "changed": res.Changed,
		}
		return mergeTaskFields(fields, res.Tasks), nil
	})
	s.route("host.list", false, func(_ context.Context, who policy.ClientInfo, _ json.RawMessage) (any, error) {
		return s.hostList(who), nil
	})
	for _, op := range []string{"add", "rotate", "delete"} {
		s.route("credential."+op, true, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
			p, err := decode[cred.ChangeRequest](raw)
			defer p.Wipe()
			if err != nil {
				return nil, errcode.New(errcode.CodeInvalidArgument, "invalid credential parameters")
			}
			return nil, s.a.ChangeCredential(ctx, who, op, p)
		})
	}
	s.route("credential.list", false, func(ctx context.Context, who policy.ClientInfo, _ json.RawMessage) (any, error) {
		return s.credentialList(ctx, who)
	})
	s.route("credential.backend", true, func(_ context.Context, _ policy.ClientInfo, _ json.RawMessage) (any, error) {
		return map[string]string{"backend": s.a.CredentialBackend()}, nil
	})
	s.route("approval.list", false, func(ctx context.Context, who policy.ClientInfo, _ json.RawMessage) (any, error) {
		return s.approvalList(ctx, who)
	})
	s.route("approval.get", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			ID string `json:"id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.approvalGet(ctx, who, p.ID)
	})
	s.route("events", false, func(_ context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			Cursor string `json:"cursor"`
			Limit  int    `json:"limit"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.eventsFor(who, p.Cursor, p.Limit)
	})

	s.sessionRoutes()
	s.terminalRoutes()
	s.taskRoutes()
	s.diagnosticRoutes()
	s.fileRoutes()
	s.transferRoutes()
	s.planRoutes()
	s.auditRoutes()
	s.hostChangeRoutes()
	s.containerRoutes()
	s.clusterRoutes()
	s.automationRoutes()
}

// --- status, lock, hosts, credentials, approvals --------------------------

func (s *API) status(ctx context.Context) *wire.DaemonStatus {
	info := s.d.Info()
	st := &wire.DaemonStatus{
		PID:        info.PID,
		Version:    info.Version,
		InstanceID: info.InstanceID,
		StartedAt:  info.StartedAt,
		DataDir:    info.DataDir,
		Locked:     s.a.Locked(),
		Mode:       string(s.a.Config().Mode),
	}
	if clients, err := s.d.Clients().List(ctx); err == nil {
		for _, c := range clients {
			if c.Active() {
				st.Clients++
			}
		}
	}
	for _, rec := range s.a.Sessions().List(session.Filter{}) {
		if rec.Status != session.StatusClosed {
			st.Sessions++
		}
	}
	if eng := s.a.Tasks(); eng != nil {
		st.Tasks = len(eng.List(task.Filter{}))
	}
	if ap := s.a.Approvals(); ap != nil {
		if pending, err := ap.Pending(ctx); err == nil {
			st.Approvals = len(pending)
		}
	}
	return st
}

func (s *API) lock(reason string) error {
	if reason == "" {
		reason = cred.ReasonManual
	}
	if err := s.a.Lock(reason); err != nil {
		if errors.Is(err, cred.ErrAlreadyLocked) {
			return nil
		}
		if errors.Is(err, cred.ErrLockReason) {
			return errcode.New(errcode.CodeInvalidArgument, "unknown lock reason")
		}
		return err
	}
	return nil
}

func (s *API) unlock(ctx context.Context, who policy.ClientInfo, passphrase string) error {
	if err := s.a.Unlock(ctx, []byte(passphrase), who.Human); err != nil {
		if errors.Is(err, vault.ErrWrongPassphrase) || errors.Is(err, cred.ErrUnattended) {
			return errcode.New(errcode.CodeAuthFailed, "unlock failed")
		}
		return err
	}
	return nil
}

func (s *API) hostList(who policy.ClientInfo) []wire.HostInfo {
	reg, engine := s.a.InventoryPolicy()
	if reg == nil || engine == nil {
		return []wire.HostInfo{}
	}
	hosts := reg.List()
	out := make([]wire.HostInfo, 0, len(hosts))
	visible := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		groups := reg.GroupsFor(h.Name)
		req := policy.Request{Action: policy.ActionHostRead, Client: who, Host: policy.HostInfo{Name: h.Name, Address: h.Address, Groups: groups}, Identity: h.User}
		if engine.Decide(req).Effect != policy.Allow {
			continue
		}
		visible[h.Name] = true
		out = append(out, wire.HostInfo{
			Name:    h.Name,
			Address: h.Address,
			Port:    h.Port,
			User:    h.User,
			Groups:  groups,
			Tags:    cloneTags(h.Tags),
			Jump:    append([]string(nil), h.Jump...),
			Profile: h.LoginProfile,
		})
	}
	// A visible destination may use a jump host that is not visible.
	for i, h := range out {
		for _, name := range h.Jump {
			if !visible[name] {
				out[i].Jump = nil
				break
			}
		}
	}
	return out
}

func cloneTags(tags map[string]string) map[string]string {
	if len(tags) == 0 {
		return nil
	}
	out := make(map[string]string, len(tags))
	for k, v := range tags {
		out[k] = v
	}
	return out
}

func (s *API) credentialList(ctx context.Context, who policy.ClientInfo) ([]wire.CredentialInfo, error) {
	if err := s.a.Credentials().CheckLock(); err != nil {
		return nil, errcode.New(errcode.CodeCredentialLocked, "credential store is locked")
	}
	metas, err := s.a.Credentials().Describe(ctx)
	if err != nil {
		if errors.Is(err, vault.ErrLocked) {
			return nil, errcode.New(errcode.CodeCredentialLocked, "credential store is locked")
		}
		return nil, err
	}
	out := make([]wire.CredentialInfo, 0, len(metas))
	reg, engine := s.a.InventoryPolicy()
	for _, m := range metas {
		if !who.Human && !visibleCredential(reg, engine, who, m.Ref) {
			continue
		}
		out = append(out, wire.CredentialInfo{
			Name:      m.Ref.Name,
			Kind:      string(m.Ref.Kind),
			Target:    m.Ref.Target,
			User:      m.Ref.User,
			Stage:     m.Ref.Stage,
			UpdatedAt: m.UpdatedAt,
		})
	}
	return out, nil
}

func (s *API) canSeeEvent(who policy.ClientInfo, ev event.Event) bool {
	if who.Human {
		return true
	}
	if c, ok := ev.Payload["client"].(string); ok && c != "" {
		return c == who.Name || (who.ID != "" && c == who.ID)
	}
	if strings.HasPrefix(ev.Stream, "session:") {
		sid := session.ID(strings.TrimPrefix(ev.Stream, "session:"))
		if sess, err := s.a.Sessions().Get(sid); err == nil {
			c := sess.Client()
			return c.Name == who.Name || (who.ID != "" && c.ID == who.ID)
		}
		return false
	}
	if strings.HasPrefix(ev.Stream, "task:") {
		tid := task.ID(strings.TrimPrefix(ev.Stream, "task:"))
		if eng := s.a.Tasks(); eng != nil {
			if t, ok := eng.Get(tid); ok {
				return t.Client == who.Name || (who.ID != "" && t.Client == who.ID)
			}
		}
		return false
	}
	return false
}

func (s *API) eventsFor(who policy.ClientInfo, cursor string, limit int) (*wire.EventPage, error) {
	return s.journal.pageFiltered(cursor, limit, func(ev event.Event) bool {
		return s.canSeeEvent(who, ev)
	})
}

func canAccessApprovalInfo(who policy.ClientInfo, it approval.Item) bool {
	if who.Human {
		return true
	}
	return it.Requester == who.Name || (who.ID != "" && it.Requester == who.ID)
}

func (s *API) approvalList(ctx context.Context, who policy.ClientInfo) ([]wire.ApprovalInfo, error) {
	ap := s.a.Approvals()
	if ap == nil {
		return []wire.ApprovalInfo{}, nil
	}
	items, err := ap.Pending(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]wire.ApprovalInfo, 0, len(items))
	for _, it := range items {
		if !canAccessApprovalInfo(who, it) {
			continue
		}
		out = append(out, approvalInfo(it))
	}
	return out, nil
}

func (s *API) approvalGet(ctx context.Context, who policy.ClientInfo, id string) (*wire.ApprovalInfo, error) {
	if id == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "approval id is required")
	}
	ap := s.a.Approvals()
	if ap == nil {
		return nil, notFound("approval " + id + " not found")
	}
	it, err := ap.Get(ctx, id)
	if err != nil {
		if errors.Is(err, approval.ErrNotFound) || errors.Is(err, storage.ErrNotFound) {
			return nil, notFound("approval " + id + " not found")
		}
		return nil, err
	}
	if !canAccessApprovalInfo(who, it) {
		return nil, errcode.New(errcode.CodePermissionDenied, "approval belongs to another client")
	}
	info := approvalInfo(it)
	return &info, nil
}

func approvalInfo(it approval.Item) wire.ApprovalInfo {
	out := wire.ApprovalInfo{
		ID:             it.ID,
		Requester:      it.Requester,
		Approver:       it.Approver,
		Action:         it.Action,
		Subject:        it.Subject,
		Reason:         it.Reason,
		Scope:          string(it.Scope),
		Status:         string(it.Status),
		CreatedAt:      it.CreatedAt,
		ExpiresAt:      it.ExpiresAt,
		DecisionReason: it.DecisionReason,
	}
	if !it.DecidedAt.IsZero() {
		t := it.DecidedAt
		out.DecidedAt = &t
	}
	return out
}

// --- sessions and handover ------------------------------------------------

func (s *API) sessionRoutes() {
	s.route("session.open", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.ConnectRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.connect(ctx, who, p)
	})
	s.route("session.list", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.SessionFilter](raw)
		if err != nil {
			return nil, err
		}
		return s.sessionList(ctx, who, p), nil
	})
	s.route("session.get", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			SessionID string `json:"session_id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.sessionGet(ctx, who, p.SessionID)
	})
	s.route("session.enter", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.EnterRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.sessionEnter(ctx, who, p)
	})
	s.route("session.exit", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			SessionID string `json:"session_id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.sessionExit(ctx, who, p.SessionID)
	})
	s.route("session.release", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			SessionID string `json:"session_id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.sessionRelease(ctx, who, p.SessionID)
	})
	s.route("session.close", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			SessionID string `json:"session_id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return nil, s.sessionClose(ctx, who, p.SessionID)
	})
	s.route("handover.request", false, func(_ context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.HandoverRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.handoverRequest(who, p)
	})
	s.route("handover.status", false, func(_ context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			SessionID string `json:"session_id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.handoverStatus(who, p.SessionID)
	})
	s.route("handover.cancel", false, func(_ context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			RequestID string `json:"request_id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return nil, s.handoverCancel(who, p.RequestID)
	})
}

// connect opens a session for who. The named credential must be one of the
// host's assigned references (Q14): a reference that is not assigned is
// refused before any credential resolution takes place.
func (s *API) connect(ctx context.Context, who policy.ClientInfo, req wire.ConnectRequest) (*wire.SessionInfo, error) {
	call := host.Call{User: req.User, Port: req.Port, Jump: req.Jump, LoginProfile: req.LoginProfile}
	// Resolve accepts temporary raw IPs only when a credential reference is
	// already populated on call (Q7-1). Pre-populate for unregistered IPs so
	// temporary connections do not fail before we inspect target.Temporary.
	target, err := s.a.Hosts().Resolve(req.Spec, call)
	if errors.Is(err, host.ErrCredentialRequired) && req.Credential != "" {
		call.Credential.Password = req.Credential
		target, err = s.a.Hosts().Resolve(req.Spec, call)
	}
	if err != nil {
		return nil, connect.ClassifyTargetError(err)
	}
	if call.LoginProfile == "" {
		call.LoginProfile = target.Params.LoginProfile
	}
	if req.Credential != "" {
		if target.Temporary {
			call.Credential.Password = req.Credential
		} else {
			refs := target.CredentialRefs
			switch req.Credential {
			case refs.Password:
				call.Credential.Password = req.Credential
			case refs.PrivateKey:
				call.Credential.PrivateKey = req.Credential
			case refs.KeyPassphrase:
				call.Credential.KeyPassphrase = req.Credential
			case refs.Agent:
				call.Credential.Agent = req.Credential
			case refs.Certificate:
				call.Credential.Certificate = req.Credential
			case refs.Interactive:
				call.Credential.Interactive = req.Credential
			case refs.MFA:
				call.Credential.MFA = req.Credential
			default:
				return nil, errcode.New(errcode.CodePermissionDenied, "credential reference is not assigned to host "+target.Name)
			}
		}
	}
	sess, err := s.a.NewSession(ctx, app.SessionRequest{
		Spec:         req.Spec,
		Call:         call,
		Client:       who,
		Name:         req.Name,
		Purpose:      req.Purpose,
		Tags:         req.Tags,
		Pinned:       req.Pinned,
		TTL:          time.Duration(req.TTLSeconds) * time.Second,
		Encoding:     "",
		Tmux:         req.Tmux,
		LoginProfile: call.LoginProfile,
		ApprovalID:   req.ApprovalID,
	})
	if err != nil {
		return nil, err
	}
	info := s.sessionInfo(sess, who, s.clientIndex(ctx))
	return &info, nil
}

func (s *API) sessionList(ctx context.Context, who policy.ClientInfo, f wire.SessionFilter) []wire.SessionInfo {
	mgr := s.a.Sessions()
	recs := mgr.List(session.Filter{Client: f.Client, Host: f.Host, Status: session.Status(f.Status)})
	clients := s.clientIndex(ctx)
	out := make([]wire.SessionInfo, 0, len(recs))
	for _, rec := range recs {
		if err := mgr.CheckAccess(rec.ID, who); err != nil {
			continue
		}
		sess, err := mgr.Get(rec.ID)
		if err != nil {
			continue
		}
		out = append(out, s.sessionInfo(sess, who, clients))
	}
	return out
}

func (s *API) sessionGet(ctx context.Context, who policy.ClientInfo, id string) (*wire.SessionInfo, error) {
	sess, err := s.liveSession(id)
	if err != nil {
		return nil, err
	}
	if err := s.a.Sessions().CheckAccess(sess.Snapshot().ID, who); err != nil {
		return nil, err
	}
	info := s.sessionInfo(sess, who, s.clientIndex(ctx))
	return &info, nil
}

func (s *API) sessionEnter(ctx context.Context, who policy.ClientInfo, req wire.EnterRequest) (*wire.SessionInfo, error) {
	sess, err := s.liveSession(req.SessionID)
	if err != nil {
		return nil, err
	}
	if err := s.a.Sessions().CheckAccess(sess.Snapshot().ID, who); err != nil {
		return nil, err
	}
	if err := sess.EnterLayer(ctx, session.EnterRequest{Kind: req.Kind, User: req.User, CredentialRef: req.Credential}); err != nil {
		return nil, err
	}
	info := s.sessionInfo(sess, who, s.clientIndex(ctx))
	return &info, nil
}

func (s *API) sessionExit(ctx context.Context, who policy.ClientInfo, id string) (*wire.SessionInfo, error) {
	sess, err := s.liveSession(id)
	if err != nil {
		return nil, err
	}
	if err := s.a.Sessions().CheckAccess(sess.Snapshot().ID, who); err != nil {
		return nil, err
	}
	if err := sess.ExitLayer(ctx); err != nil {
		return nil, err
	}
	info := s.sessionInfo(sess, who, s.clientIndex(ctx))
	return &info, nil
}

func (s *API) sessionRelease(ctx context.Context, who policy.ClientInfo, id string) (*wire.SessionInfo, error) {
	sess, err := s.liveSession(id)
	if err != nil {
		return nil, err
	}
	if err := s.a.Sessions().CheckAccess(sess.Snapshot().ID, who); err != nil {
		return nil, err
	}
	if err := s.a.Sessions().ReleaseControl(sess.Snapshot().ID, who); err != nil {
		return nil, err
	}
	info := s.sessionInfo(sess, who, s.clientIndex(ctx))
	return &info, nil
}

func (s *API) sessionClose(_ context.Context, who policy.ClientInfo, id string) error {
	sess, err := s.liveSession(id)
	if err != nil {
		return err
	}
	if err := s.a.Sessions().CheckAccess(sess.Snapshot().ID, who); err != nil {
		return err
	}
	if err := sess.Close(); err != nil {
		return err
	}
	s.dropFeed(sess.Snapshot().ID)
	return nil
}

// liveSession returns the session unless it is missing or closed.
func (s *API) liveSession(id string) (*session.Session, error) {
	if id == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "session_id is required")
	}
	sess, err := s.a.Sessions().Get(session.ID(id))
	if err != nil {
		if errcode.Code(err) == errcode.CodeNotFound {
			return nil, notFound("session " + id + " not found")
		}
		return nil, err
	}
	if sess.Status() == session.StatusClosed {
		return nil, notFound("session " + id + " not found")
	}
	return sess, nil
}

// clientIndex maps client names to their registration records.
func (s *API) clientIndex(ctx context.Context) map[string]daemon.ClientRecord {
	out := map[string]daemon.ClientRecord{}
	clients, err := s.d.Clients().List(ctx)
	if err != nil {
		return out
	}
	for _, c := range clients {
		out[c.Name] = c
	}
	return out
}

func (s *API) sessionInfo(sess *session.Session, who policy.ClientInfo, clients map[string]daemon.ClientRecord) wire.SessionInfo {
	mgr := s.a.Sessions()
	rec := sess.Snapshot()
	info := wire.SessionInfo{
		ID:          string(rec.ID),
		Name:        rec.Name,
		Purpose:     rec.Purpose,
		Spec:        rec.Spec,
		Host:        rec.Host,
		Address:     rec.Address,
		Client:      rec.Client,
		Status:      string(rec.Status),
		Layers:      layerInfos(rec.Layers),
		LostLayers:  layerInfos(sess.LostLayers()),
		Pending:     mgr.PendingControllers(rec.ID),
		TmuxSession: rec.TmuxSession,
		CreatedAt:   rec.CreatedAt,
		LastActive:  rec.LastActive,
		CloseReason: rec.CloseReason,
	}
	if len(rec.Layers) > 0 {
		info.User = rec.Layers[len(rec.Layers)-1].User
	}
	if !rec.ExpiresAt.IsZero() {
		t := rec.ExpiresAt
		info.ExpiresAt = &t
	}
	if l, ok := sess.Lease(); ok && !l.Released && mgr.Now().Before(l.ExpiresAt) {
		info.Control = l.Holder
		info.ControlHuman = clients[l.Holder].Human
		info.CanWrite = l.Holder == who.Name
	}
	return info
}

func layerInfos(layers []session.Layer) []wire.LayerInfo {
	if len(layers) == 0 {
		return nil
	}
	out := make([]wire.LayerInfo, 0, len(layers))
	for _, l := range layers {
		out = append(out, wire.LayerInfo{
			Index:         l.Index,
			Kind:          l.Kind,
			User:          l.User,
			Host:          l.Host,
			Cwd:           l.Cwd,
			IdentityKnown: l.IdentityKnown,
			VerifiedAt:    l.VerifiedAt,
		})
	}
	return out
}

func (s *API) handoverRequest(who policy.ClientInfo, req wire.HandoverRequest) (*wire.ControlRequestInfo, error) {
	switch req.Mode {
	case "", "queue":
		who.Human = false
	case "force":
		if !who.Human {
			return nil, errcode.New(errcode.CodePermissionDenied, "forced takeover requires operator verification")
		}
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, "mode must be queue or force")
	}
	if req.SessionID == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "session_id is required")
	}
	cr, err := s.a.Sessions().RequestControl(session.ID(req.SessionID), who, req.Reason)
	if err != nil {
		return nil, err
	}
	info := controlRequestInfo(*cr)
	return &info, nil
}

func (s *API) handoverStatus(who policy.ClientInfo, id string) ([]wire.ControlRequestInfo, error) {
	if id == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "session_id is required")
	}
	mgr := s.a.Sessions()
	if _, err := mgr.Get(session.ID(id)); err != nil {
		if errcode.Code(err) == errcode.CodeNotFound {
			return nil, notFound("session " + id + " not found")
		}
		return nil, err
	}
	if err := mgr.CheckAccess(session.ID(id), who); err != nil {
		return nil, err
	}
	reqs := mgr.ControlRequests(session.ID(id))
	out := make([]wire.ControlRequestInfo, 0, len(reqs))
	for _, r := range reqs {
		out = append(out, controlRequestInfo(r))
	}
	return out, nil
}

func (s *API) handoverCancel(who policy.ClientInfo, requestID string) error {
	if requestID == "" {
		return errcode.New(errcode.CodeInvalidArgument, "request_id is required")
	}
	mgr := s.a.Sessions()
	for _, rec := range mgr.List(session.Filter{}) {
		for _, r := range mgr.ControlRequests(rec.ID) {
			if r.ID != requestID {
				continue
			}
			if err := mgr.CancelControlRequest(rec.ID, requestID, who); err != nil {
				return err
			}
			return nil
		}
	}
	return notFound("control request " + requestID + " not found")
}

func controlRequestInfo(r session.ControlRequest) wire.ControlRequestInfo {
	return wire.ControlRequestInfo{
		ID:        r.ID,
		Session:   string(r.Session),
		Requester: r.Requester,
		Reason:    r.Reason,
		Status:    r.Status,
		Mode:      r.Mode,
		CreatedAt: r.CreatedAt,
		ExpiresAt: r.ExpiresAt,
	}
}

// visibleCredential checks the stored binding, never client-supplied filters.
// Enumeration is read-only and must not enqueue an approval.
func visibleCredential(reg *host.Registry, engine *policy.Engine, who policy.ClientInfo, ref vault.Ref) bool {
	if reg == nil || engine == nil || ref.Target == "" || ref.User == "" || ref.Name == "" {
		return false
	}
	h, ok := reg.Get(ref.Target)
	if !ok {
		return false
	}
	req := policy.Request{Action: policy.ActionHostRead, Client: who, Host: policy.HostInfo{Name: h.Name, Address: h.Address, Groups: reg.GroupsFor(h.Name)}, Identity: h.User}
	if engine.Decide(req).Effect != policy.Allow {
		return false
	}
	req.Identity = ref.User
	req.Credential = string(ref.Kind) + ":" + ref.Name
	req.Resource = ref.Stage
	switch ref.Stage {
	case "ssh":
		t, err := reg.Resolve(ref.Target, host.Call{User: ref.User})
		if err != nil {
			return false
		}
		refs := t.CredentialRefs
		switch ref.Kind {
		case vault.KindPassword:
			if ref.Name != refs.Password && ref.Name != refs.Interactive {
				return false
			}
			if ref.Name == refs.Interactive {
				req.Credential = "interactive:" + ref.Name
			}
		case vault.KindKeyboardInteractive:
			if ref.Name != refs.Interactive {
				return false
			}
			req.Credential = "interactive:" + ref.Name
		case vault.KindPrivateKey:
			if ref.Name != refs.PrivateKey {
				return false
			}
		case vault.KindKeyPassphrase:
			if ref.Name != refs.KeyPassphrase {
				return false
			}
		case vault.KindToken:
			switch ref.Name {
			case refs.MFA:
				req.Credential = "mfa:" + ref.Name
			case refs.Certificate:
				req.Credential = "certificate:" + ref.Name
			default:
				return false
			}
		default:
			return false
		}
		req.Action = policy.ActionSessionOpen
	case "su", "sudo":
		if ref.Stage == "su" {
			req.Action, req.Privilege = policy.ActionPrivilegeSu, policy.PrivilegeSu
		} else {
			req.Action, req.Privilege = policy.ActionPrivilegeSudo, policy.PrivilegeSudo
		}
	default:
		return false
	}
	return engine.Decide(req).Effect == policy.Allow
}
