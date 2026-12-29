package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"sync"

	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/lease"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/termkeys"
	"mssh/internal/wire"
)

const (
	screenRingCap      = 256 * 1024
	defaultScreenBytes = 64 * 1024
)

// screenFeed keeps the recent terminal output of one session with an
// absolute byte cursor so clients can poll from where they stopped. The
// termx shell has no cursor API, so the API owns this buffer.
type screenFeed struct {
	sess *session.Session
	obs  *session.Observation

	mu     sync.Mutex
	buf    []byte
	total  uint64
	closed bool

	stop chan struct{}
	once sync.Once
}

func (s *API) ensureFeed(sess *session.Session, who policy.ClientInfo) (*screenFeed, error) {
	id := sess.Snapshot().ID
	s.feedsMu.Lock()
	if f, ok := s.feeds[id]; ok && !f.isClosed() {
		s.feedsMu.Unlock()
		return f, nil
	}
	s.feedsMu.Unlock()

	obs, err := s.a.Sessions().Observe(id, who)
	if err != nil {
		return nil, mapAccessError(err)
	}
	f := &screenFeed{sess: sess, obs: obs, stop: make(chan struct{})}

	s.feedsMu.Lock()
	if cur, ok := s.feeds[id]; ok && !cur.isClosed() {
		s.feedsMu.Unlock()
		obs.Detach()
		return cur, nil
	}
	s.feeds[id] = f
	s.wg.Add(1)
	s.feedsMu.Unlock()

	go func() {
		defer s.wg.Done()
		defer obs.Detach()
		ch := obs.Output()
		for {
			select {
			case <-s.ctx.Done():
				f.markClosed()
				return
			case <-f.stop:
				f.markClosed()
				return
			case b, ok := <-ch:
				if !ok {
					f.markClosed()
					return
				}
				f.append(b)
			}
		}
	}()
	return f, nil
}

// dropFeed detaches a session's terminal buffer. Called when the session
// closes so a later session with the same id never reuses stale output.
func (s *API) dropFeed(id session.ID) {
	s.feedsMu.Lock()
	f, ok := s.feeds[id]
	if ok {
		delete(s.feeds, id)
	}
	s.feedsMu.Unlock()
	if ok {
		f.close()
	}
}

func (f *screenFeed) close() {
	f.once.Do(func() { close(f.stop) })
}

func (f *screenFeed) markClosed() {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
}

func (f *screenFeed) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func (f *screenFeed) append(b []byte) {
	if len(b) == 0 {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	f.buf = append(f.buf, b...)
	if len(f.buf) > screenRingCap {
		n := len(f.buf) - screenRingCap
		f.buf = append([]byte(nil), f.buf[n:]...)
	}
	f.total += uint64(len(b))
}

func (f *screenFeed) cursor() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.total
}

// read returns up to maxBytes after absolute cursor since. Bytes that have
// already fallen out of the ring are skipped.
func (f *screenFeed) read(since uint64, maxBytes int) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	total := f.total
	if since > total {
		since = total
	}
	oldest := uint64(0)
	if total > uint64(len(f.buf)) {
		oldest = total - uint64(len(f.buf))
	}
	if since < oldest {
		since = oldest
	}
	if maxBytes <= 0 {
		maxBytes = defaultScreenBytes
	}
	n := total - since
	if n > uint64(maxBytes) {
		n = uint64(maxBytes)
	}
	if n == 0 {
		return nil
	}
	off := since - oldest
	out := make([]byte, n)
	copy(out, f.buf[off:off+n])
	return out
}

// --- handlers -------------------------------------------------------------

func (s *API) terminalRoutes() {
	s.route("terminal.screen", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.TerminalRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.terminalScreen(ctx, who, p)
	})
	s.route("terminal.input", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[terminalInputParams](raw)
		if err != nil {
			return nil, err
		}
		var data []byte
		switch {
		case p.DataBase64 != "":
			b, derr := base64.StdEncoding.DecodeString(p.DataBase64)
			if derr != nil {
				return nil, errcode.New(errcode.CodeInvalidArgument, "data_base64 is not valid base64")
			}
			data = b
		default:
			data = []byte(p.Data)
		}
		return s.terminalWrite(ctx, who, p.TerminalRequest, func(att *session.Attachment) error {
			return att.Write(data)
		})
	})
	s.route("terminal.key", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[terminalKeyParams](raw)
		if err != nil {
			return nil, err
		}
		data, ok := termkeys.Bytes(p.Key)
		if !ok {
			return nil, errcode.New(errcode.CodeInvalidArgument, "unknown key "+strconv.Quote(p.Key))
		}
		return s.terminalWrite(ctx, who, p.TerminalRequest, func(att *session.Attachment) error {
			return att.Write(data)
		})
	})
	s.route("terminal.resize", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.TerminalRequest](raw)
		if err != nil {
			return nil, err
		}
		if p.Rows <= 0 || p.Cols <= 0 || p.Rows > 65535 || p.Cols > 65535 {
			return nil, errcode.New(errcode.CodeInvalidArgument, "rows and cols must be between 1 and 65535")
		}
		return s.terminalResize(ctx, who, p)
	})
}

type terminalInputParams struct {
	wire.TerminalRequest
	Data       string `json:"data"`
	DataBase64 string `json:"data_base64"`
}

type terminalKeyParams struct {
	wire.TerminalRequest
	Key string `json:"key"`
}

// terminalScreen returns the output since req.Since. A client that can
// acquire the writer lease gets it (renewing its own lease); a client that
// is only allowed to observe gets a read-only view of the screen without a
// lease. Observing other clients' sessions is refused by CheckAccess (Q34).
func (s *API) terminalScreen(_ context.Context, who policy.ClientInfo, req wire.TerminalRequest) (*wire.TerminalScreen, error) {
	sess, err := s.liveSession(req.SessionID)
	if err != nil {
		return nil, err
	}
	id := sess.Snapshot().ID
	mgr := s.a.Sessions()
	if err := mgr.CheckAccess(id, who); err != nil {
		return nil, mapAccessError(err)
	}
	feed, err := s.ensureFeed(sess, who)
	if err != nil {
		return nil, err
	}
	// Try the writer lease first: a free or own lease is acquired/renewed.
	att, aerr := mgr.Attach(id, session.AttachOptions{Viewer: who.Name, Write: true, Info: who})
	if aerr == nil {
		defer att.Detach()
		return &wire.TerminalScreen{
			Bytes:   feed.read(req.Since, req.MaxBytes),
			Cursor:  feed.cursor(),
			Lease:   strconv.FormatUint(att.Lease.Epoch, 10),
			Holder:  att.Lease.Holder,
			Waiting: contains(mgr.PendingControllers(id), who.Name),
		}, nil
	}
	if !errors.Is(aerr, lease.ErrTaken) {
		return nil, mapAccessError(aerr)
	}
	// Someone else holds the lease: read-only screen, no lease.
	holder := ""
	if cur, ok := sess.Lease(); ok && !cur.Released && mgr.Now().Before(cur.ExpiresAt) {
		holder = cur.Holder
	}
	return &wire.TerminalScreen{
		Bytes:   feed.read(req.Since, req.MaxBytes),
		Cursor:  feed.cursor(),
		Holder:  holder,
		Waiting: contains(mgr.PendingControllers(id), who.Name),
	}, nil
}

func (s *API) terminalWrite(_ context.Context, who policy.ClientInfo, req wire.TerminalRequest, write func(*session.Attachment) error) (*wire.TerminalScreen, error) {
	if req.Lease == "" {
		return nil, errcode.New(errcode.CodePermissionDenied, "a control lease is required to write to the terminal")
	}
	epoch, perr := strconv.ParseUint(req.Lease, 10, 64)
	if perr != nil {
		return nil, errcode.New(errcode.CodePermissionDenied, "invalid control lease")
	}
	sess, err := s.liveSession(req.SessionID)
	if err != nil {
		return nil, err
	}
	id := sess.Snapshot().ID
	mgr := s.a.Sessions()
	if err := mgr.CheckAccess(id, who); err != nil {
		return nil, mapAccessError(err)
	}
	cur, ok := sess.Lease()
	if !ok || cur.Released || !mgr.Now().Before(cur.ExpiresAt) {
		return nil, errcode.New(errcode.CodePermissionDenied, "no active control lease for this session")
	}
	if epoch < cur.Epoch {
		return nil, errcode.New(errcode.CodeSessionTakenOver, "control lease is stale")
	}
	if cur.Holder != who.Name || epoch != cur.Epoch {
		return nil, errcode.New(errcode.CodePermissionDenied, "the control lease is held by another client")
	}
	feed, ferr := s.ensureFeed(sess, who)
	att, err := mgr.Attach(id, session.AttachOptions{Viewer: who.Name, Write: true, Info: who})
	if err != nil {
		return nil, mapAccessError(err)
	}
	defer att.Detach()
	var cursor uint64
	if ferr == nil && feed != nil {
		cursor = feed.cursor()
	}
	if err := write(att); err != nil {
		return nil, mapAccessError(err)
	}
	return &wire.TerminalScreen{
		Cursor:  cursor,
		Lease:   strconv.FormatUint(att.Lease.Epoch, 10),
		Holder:  att.Lease.Holder,
		Waiting: contains(mgr.PendingControllers(id), who.Name),
	}, nil
}

func (s *API) terminalResize(ctx context.Context, who policy.ClientInfo, req wire.TerminalRequest) (*wire.TerminalScreen, error) {
	return s.terminalWrite(ctx, who, req, func(att *session.Attachment) error {
		sh := att.Session.Shell()
		if sh == nil {
			return errcode.New(errcode.CodeSessionExpired, "terminal is not attached")
		}
		_ = sh.Resize(uint16(req.Rows), uint16(req.Cols))
		return nil
	})
}

func contains(list []string, name string) bool {
	for _, v := range list {
		if v == name {
			return true
		}
	}
	return false
}

// mapAccessError converts raw lease/session errors into stable coded
// errors with messages safe to show to clients.
func mapAccessError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, lease.ErrTaken), errors.Is(err, lease.ErrNotHolder):
		return errcode.Wrap(errcode.CodePermissionDenied, "the control lease is held by another client", err)
	case errors.Is(err, lease.ErrStale):
		return errcode.Wrap(errcode.CodeSessionTakenOver, "control lease is stale", err)
	case errors.Is(err, lease.ErrExpired), errors.Is(err, lease.ErrReleased):
		return errcode.Wrap(errcode.CodeSessionTakenOver, "control lease expired", err)
	}
	var ie *ipc.Error
	if errors.As(err, &ie) {
		return err
	}
	return err
}
