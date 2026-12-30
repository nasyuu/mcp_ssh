package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/sftp"

	"mssh/internal/cluster"
	"mssh/internal/config"
	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/filex"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/sshx"
)

// Files is the Phase 08 facade for local and remote file management,
// structured configuration editing, transfers and synchronisation
// (Q76–Q98). Every operation is authorised with the policy engine, bounded
// by the configured roots and redacted before it leaves the process.
//
// Host "" or "local" targets the machine running MSSH. Any other value is a
// configured host name resolved through the host registry; remote operations
// run over the SFTP subsystem of an authenticated connection and, by default,
// act as the login user of that host.
type Files struct {
	a       *App
	history *files.History
}

func newFiles(a *App, dataDir string) *Files {
	keep := config.DefaultFileHistoryKeep
	if snap := a.configSnapshot(); a.cfg != nil {
		if snap.Files.HistoryKeep > 0 {
			keep = snap.Files.HistoryKeep
		}
		_ = snap
	}
	return &Files{
		a:       a,
		history: files.NewHistory(filepath.Join(dataDir, "files", "history"), keep),
	}
}

// Files returns the application's file management facade.
func (a *App) Files() *Files { return a.files }

// Target identifies a file or directory on the local machine or a host.
type Target struct {
	Host string `json:"host,omitempty"`
	User string `json:"user,omitempty"`
	Port int    `json:"port,omitempty"`
	Path string `json:"path"`
	// Session names an existing SSH session whose authenticated identity
	// should carry the operation (Q90). When empty, User is the explicit ssh
	// user and, when also empty, the host's configured login user applies.
	// A session target is never silently downgraded to the login user.
	Session string `json:"session,omitempty"`
	// Pod selects a Kubernetes Pod as the file store (Q92). Host is the
	// machine running kubectl (empty or "local" for this daemon), Namespace,
	// Context and Kubeconfig select the cluster, Container picks the
	// container inside the Pod, and Path is an absolute path inside it.
	Pod        string `json:"pod,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
	Context    string `json:"context,omitempty"`
	Kubeconfig string `json:"kubeconfig,omitempty"`
	// Container selects a container runtime filesystem when Pod is empty
	// (Q92). Runtime defaults to the first available docker/podman/nerdctl.
	Container string `json:"container,omitempty"`
	Runtime   string `json:"runtime,omitempty"`
}

func (t Target) local() bool {
	h := strings.TrimSpace(t.Host)
	return h == "" || h == "local" || h == "localhost"
}

func (f *Files) settings() config.FileSettings {
	snap := f.a.configSnapshot()
	s := snap.Files
	if len(s.LocalRoots) == 0 {
		s.LocalRoots = []string{"/"}
	}
	if len(s.RemoteRoots) == 0 {
		s.RemoteRoots = []string{"/"}
	}
	if s.MaxReadBytes <= 0 {
		s.MaxReadBytes = config.DefaultMaxFileReadBytes
	}
	if s.MaxWriteBytes <= 0 {
		s.MaxWriteBytes = 4 * 1024 * 1024
	}
	if s.MaxSearchResults <= 0 {
		s.MaxSearchResults = config.DefaultMaxFileSearchResults
	}
	if s.MaxDepth <= 0 {
		s.MaxDepth = config.DefaultMaxFileDepth
	}
	if s.HistoryKeep <= 0 {
		s.HistoryKeep = config.DefaultFileHistoryKeep
	}
	return s
}

func (f *Files) clientOf(ctx context.Context, client policy.ClientInfo) policy.ClientInfo {
	if client.Name == "" {
		if c, ok := ClientFromContext(ctx); ok {
			return c
		}
	}
	return client
}

// Check before dispatching by host. An omitted host otherwise selects the daemon filesystem.
func (t Target) checkSession(supported bool) error {
	if t.Session == "" {
		return nil
	}
	if t.local() || strings.TrimSpace(t.Session) != t.Session || t.Port != 0 {
		return errcode.New(errcode.CodeInvalidArgument, "a session target requires a remote host and cannot override port")
	}
	if supported && t.Container == "" && t.Pod == "" {
		return nil
	}
	return errcode.New(errcode.CodeCapabilityUnavailable, "session-scoped file operation unavailable")
}

// authorize checks policy for a file action against a target.
func (f *Files) authorize(ctx context.Context, client policy.ClientInfo, action string, t Target, detail map[string]string, approvalID string) error {
	if err := t.checkSession(false); err != nil {
		return err
	}
	client = f.clientOf(ctx, client)
	hostName := "local"
	var hostInfo policy.HostInfo
	if !t.local() {
		hostName = t.Host
		if hosts := f.a.Hosts(); hosts != nil {
			if resolved, err := hosts.Resolve(t.Host, host.Call{User: t.User, Port: t.Port}); err == nil {
				hostName = resolved.Name
				hostInfo = policy.HostInfo{Name: resolved.Name, Groups: resolved.Groups, Address: resolved.Address}
			}
		}
	}
	d := map[string]string{"host": hostName, "path": t.Path}
	if t.Pod != "" {
		d["pod"] = t.Pod
		if t.Namespace != "" {
			d["namespace"] = t.Namespace
		}
		if t.Container != "" {
			d["container"] = t.Container
		}
	} else if t.Container != "" {
		d["container"] = t.Container
		if t.Runtime != "" {
			d["runtime"] = t.Runtime
		}
	}
	for k, v := range detail {
		d[k] = v
	}
	_, err := f.a.Authorize(ctx, policy.Request{
		Action:   action,
		Client:   client,
		Host:     hostInfo,
		Resource: t.Path,
	}, Subject{Action: action, Target: t.Path, Detail: d}, AuthorizeOptions{ApprovalID: approvalID, Reason: detail["reason"]})
	return err
}

// openSession uses the original login connection and a lease-bound channel.
func (f *Files) openSession(ctx context.Context, client policy.ClientInfo, t Target, action, op, approvalID string, fn func(files.FS, string) error) error {
	if t.User != "" {
		return f.openLayerSession(ctx, client, t, action, op, approvalID, fn)
	}
	if strings.TrimSpace(t.Path) == "" {
		return errcode.ErrInvalidArgument
	}
	target, err := f.a.Hosts().Resolve(t.Host, host.Call{})
	if err != nil || target.Temporary || target.Name != t.Host {
		return errcode.ErrPermissionDenied
	}
	req := policy.Request{Action: action, Client: client, Host: policy.HostInfo{Name: target.Name, Address: target.Address, Groups: target.Groups}, Resource: t.Path, Identity: target.Params.User}
	detail := map[string]string{"session": t.Session, "host": t.Host, "user": target.Params.User, "operation": op, "path": t.Path}
	if _, err := f.a.Authorize(ctx, req, Subject{Action: req.Action, Target: t.Path, Detail: detail}, AuthorizeOptions{ApprovalID: approvalID}); err != nil {
		return err
	}
	writing := action == policy.ActionFileWrite || op == "transfer-destination"
	return classifyFileError(f.a.Sessions().WithLoginFiles(ctx, session.ID(t.Session), client, target, writing, func(ch *sftp.Client, uid uint32, guard func() error) error {
		fs, err := files.NewSFTP(ch, target.Name, target.Params.User, f.settings().RemoteRoots, uid)
		if err != nil {
			return err
		}
		if writing {
			fs.GuardStagedWrites(guard)
		}
		if op == "transfer-source" {
			return fn(sessionSource{FS: fs, check: guard}, target.Name)
		}
		return fn(fs, target.Name)
	}))
}

// open resolves the filesystem for a target, authorises the action and runs
// fn. The filesystem is closed when fn returns.
func (f *Files) open(ctx context.Context, client policy.ClientInfo, t Target, action, op string, approvalID string, fn func(fsys files.FS, hostName string) error) error {
	edit := action == policy.ActionFileWrite && (op == "edit" || op == "structured_edit")
	copyFile := action == policy.ActionFileTransfer && (op == "transfer-source" || op == "transfer-destination")
	if err := t.checkSession(action == policy.ActionFileRead || edit || copyFile); err != nil {
		return err
	}
	if t.Session != "" {
		return f.openSession(ctx, f.clientOf(ctx, client), t, action, op, approvalID, fn)
	}
	client = f.clientOf(ctx, client)
	if strings.TrimSpace(t.Path) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "path is required")
	}
	// Authorise before opening any remote connection (policy first, then dial).
	if t.local() {
		if err := f.authorize(ctx, client, action, t, map[string]string{"operation": op}, approvalID); err != nil {
			return err
		}
	} else {
		hosts := f.a.Hosts()
		if hosts == nil {
			return errcode.New(errcode.CodeUnavailable, "services not ready")
		}
		resolved, err := hosts.Resolve(t.Host, host.Call{User: t.User, Port: t.Port})
		if err != nil {
			return classifyFileTargetError(err)
		}
		t.Host = resolved.Name
		if err := f.authorize(ctx, client, action, t, map[string]string{"operation": op}, approvalID); err != nil {
			return err
		}
		if err := f.authorizeTransferHops(ctx, client, resolved); err != nil {
			return err
		}
	}
	return f.openNoAuth(WithClient(ctx, client), t, fn)
}

// openNoAuth resolves and opens the filesystem for an already-authorised
// target. Asynchronous jobs call it with a fresh context after their
// authorisation was checked at submission time.
func (f *Files) openNoAuth(ctx context.Context, t Target, fn func(fsys files.FS, hostName string) error) error {
	client, _ := ClientFromContext(ctx)
	if err := t.checkSession(false); err != nil {
		return err
	}
	if strings.TrimSpace(t.Path) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "path is required")
	}
	settings := f.settings()
	if strings.TrimSpace(t.Pod) != "" {
		return classifyFileError(f.openPodFile(ctx, t, settings, fn))
	}
	if strings.TrimSpace(t.Container) != "" {
		return classifyFileError(f.openContainerFile(ctx, t, settings, fn))
	}
	if t.local() {
		home, _ := os.UserHomeDir()
		local, err := files.NewLocal(settings.LocalRoots, home)
		if err != nil {
			return errcode.Wrap(errcode.CodeUnavailable, "open local filesystem", err)
		}
		defer func() { _ = local.Close() }()
		return classifyFileError(fn(local, "local"))
	}
	hosts := f.a.Hosts()
	if hosts == nil {
		return errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	resolved, err := hosts.Resolve(t.Host, host.Call{User: t.User, Port: t.Port})
	if err != nil {
		return classifyFileTargetError(err)
	}
	t.Host = resolved.Name
	conn, err := f.a.Connect().Dial(ctx, t.Host, host.Call{User: t.User, Port: t.Port}, client)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Release() }()
	// Q91: every hop of the route must match the authorised chain before a
	// transfer channel is opened.
	if err := verifyTransferRoute(conn, resolved); err != nil {
		return err
	}
	if transferChannelOf(ctx) == TransferChannelSCP {
		return f.openSCPChannel(ctx, conn, resolved, fn)
	}
	sftp, sftpErr := filex.OpenSFTP(conn.Conn.Client())
	if sftpErr != nil {
		// Q85/Q91: SFTP is preferred, but when the host does not offer the
		// subsystem fall back to the SSH exec stream. Probe the stream first:
		// a host offering neither channel stops the transfer here instead of
		// failing later with a misleading filesystem error. The channel is
		// still subject to the same resolved host, login user, policy and
		// roots.
		probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		pres, perr := conn.Exec(probeCtx, "true", nil)
		cancel()
		if perr != nil || pres.ExitCode == nil || *pres.ExitCode != 0 {
			return errcode.Wrap(errcode.CodeCapabilityUnavailable,
				fmt.Sprintf("no authorised transfer channel at hop %d (%s): SFTP and the exec stream are unavailable", len(conn.Path), resolved.Name), errors.Join(sftpErr, perr))
		}
		execCall := func(ctx context.Context, script string, args []string, stdin []byte) ([]byte, []byte, int, error) {
			argv := append([]string{"sh", "-c", script, "mssh"}, args...)
			res, xerr := conn.Exec(ctx, container.Quote(argv), nil, sshx.WithInput(stdin))
			if xerr != nil {
				return nil, nil, -1, errcode.Wrap(errcode.CodeCapabilityUnavailable, "remote exec stream unavailable", xerr)
			}
			if res.StdoutTruncated || res.StderrTruncated {
				return nil, nil, -1, errcode.New(errcode.CodeUnavailable, "remote exec stream output exceeded the bounded buffer")
			}
			code := -1
			if res.ExitCode != nil {
				code = *res.ExitCode
			}
			return []byte(res.Stdout), []byte(res.Stderr), code, nil
		}
		fsys := files.NewExec(execCall, settings.RemoteRoots, nil)
		if fsys == nil {
			return errcode.Wrap(errcode.CodeCapabilityUnavailable, "remote host does not offer SFTP or an exec stream", sftpErr)
		}
		defer func() { _ = fsys.Close() }()
		return classifyFileError(fn(fsys, resolved.Name))
	}
	var uid uint32
	if res, uerr := conn.Exec(ctx, "id -u", nil); uerr == nil && res.ExitCode != nil && *res.ExitCode == 0 {
		if n, perr := strconv.ParseUint(strings.TrimSpace(res.Stdout), 10, 32); perr == nil {
			uid = uint32(n)
		}
	}
	sf, err := files.NewSFTP(sftp, resolved.Name, resolved.Params.User, settings.RemoteRoots, uid)
	if err != nil {
		_ = sftp.Close()
		return classifyFileError(err)
	}
	defer func() { _ = sf.Close() }()
	return classifyFileError(fn(sf, resolved.Name))
}

// fileExecRunner resolves the execution host for a container or Pod file
// target. Remote hosts use the same stdin staging runner as cluster commands.
func (f *Files) fileExecRunner(ctx context.Context, t Target) (container.Runner, string, func(), error) {
	if strings.TrimSpace(t.Session) != "" {
		return nil, "", nil, errcode.New(errcode.CodeCapabilityUnavailable, "session-scoped file targets are not available; name the ssh user explicitly")
	}
	if t.local() {
		return clusterRunner{}, "local", func() {}, nil
	}
	client, _ := ClientFromContext(ctx)
	hosts := f.a.Hosts()
	if hosts == nil {
		return nil, "", nil, errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	resolved, err := hosts.Resolve(t.Host, host.Call{User: t.User, Port: t.Port})
	if err != nil {
		return nil, "", nil, classifyFileTargetError(err)
	}
	conn, err := f.a.Connect().Dial(ctx, resolved.Name, host.Call{User: t.User, Port: t.Port}, client)
	if err != nil {
		return nil, "", nil, err
	}
	return clusterRunner{conn: conn}, resolved.Name, func() { _ = conn.Release() }, nil
}

func pathUnderDest(p, dest string) bool {
	dest = path.Clean(dest)
	if dest == "." || dest == "" {
		return false
	}
	if p == dest {
		return true
	}
	if dest == "/" {
		return strings.HasPrefix(p, "/")
	}
	return strings.HasPrefix(p, dest+"/")
}

// containerReadOnly reports whether realPath is on a read-only mount or a
// read-only root filesystem. The longest matching mount wins.
func containerReadOnly(info container.Inspect, realPath string) (bool, string) {
	ro := info.ReadOnlyRootfs
	reason := "container root filesystem is read-only"
	best := -1
	for _, m := range info.Mounts {
		if !pathUnderDest(realPath, m.Destination) {
			continue
		}
		if n := len(path.Clean(m.Destination)); n > best {
			best = n
			ro = !m.RW
			if ro {
				reason = "mount " + path.Clean(m.Destination) + " is read-only"
			} else {
				reason = ""
			}
		}
	}
	return ro, reason
}

// podReadOnly applies the volumeMount readOnly flags of the selected Pod
// container. The longest matching mount path wins.
func podReadOnly(mounts []cluster.PodVolumeMount, realPath string) (bool, string) {
	best := -1
	for _, m := range mounts {
		if !m.ReadOnly || !pathUnderDest(realPath, m.MountPath) {
			continue
		}
		if n := len(path.Clean(m.MountPath)); n > best {
			best = n
		}
	}
	if best < 0 {
		return false, ""
	}
	for _, m := range mounts {
		if m.ReadOnly && len(path.Clean(m.MountPath)) == best && pathUnderDest(realPath, m.MountPath) {
			return true, "mount " + path.Clean(m.MountPath) + " is read-only"
		}
	}
	return true, "pod volume mount is read-only"
}

func (f *Files) openContainerFile(ctx context.Context, t Target, settings config.FileSettings, fn func(fsys files.FS, hostName string) error) error {
	runner, hostName, release, err := f.fileExecRunner(ctx, t)
	if err != nil {
		return err
	}
	defer release()
	probes := container.NewDetector(runner).Detect(ctx, hostName)
	chosen := ""
	for _, p := range probes {
		if !p.Available {
			continue
		}
		if t.Runtime == "" || p.Runtime == t.Runtime {
			chosen = p.Runtime
			break
		}
	}
	if chosen == "" {
		if t.Runtime != "" {
			return errcode.New(errcode.CodeUnavailable, fmt.Sprintf("container runtime %q is not available on %s", t.Runtime, hostName))
		}
		return errcode.New(errcode.CodeUnavailable, fmt.Sprintf("no supported container runtime (docker, podman, nerdctl) is available on %s", hostName))
	}
	client := container.NewClient(chosen, runner)
	info, err := client.InspectContainer(ctx, t.Container)
	if err != nil {
		return err
	}
	execCall := func(ctx context.Context, script string, args []string, stdin []byte) ([]byte, []byte, int, error) {
		cmd := append([]string{"sh", "-c", script, "mssh"}, args...)
		argv := client.ExecCommand(t.Container, cmd, container.ExecOptions{Input: stdin}, false, len(stdin) > 0)
		return runner.Run(ctx, argv, stdin)
	}
	fsys := files.NewExec(execCall, settings.RemoteRoots, func(_ context.Context, realPath string) (bool, string, error) {
		ro, reason := containerReadOnly(info, realPath)
		return ro, reason, nil
	})
	if fsys == nil {
		return errcode.New(errcode.CodeUnavailable, "container file store is unavailable")
	}
	defer func() { _ = fsys.Close() }()
	return fn(fsys, hostName)
}

func (f *Files) openPodFile(ctx context.Context, t Target, settings config.FileSettings, fn func(fsys files.FS, hostName string) error) error {
	runner, hostName, release, err := f.fileExecRunner(ctx, t)
	if err != nil {
		return err
	}
	defer release()
	client := cluster.NewClient(runner)
	target := cluster.Target{Kubeconfig: t.Kubeconfig, Context: t.Context, Namespace: t.Namespace}
	mounts, err := client.PodVolumeMounts(ctx, target, t.Namespace, t.Pod, t.Container)
	if err != nil {
		return err
	}
	execCall := func(ctx context.Context, script string, args []string, stdin []byte) ([]byte, []byte, int, error) {
		cmd := append([]string{"sh", "-c", script, "mssh"}, args...)
		res, err := client.Exec(ctx, target, "", t.Pod, cmd, cluster.ExecOptions{Container: t.Container, Stdin: stdin, NoShell: true})
		if err != nil {
			return nil, nil, -1, err
		}
		return []byte(res.Stdout), []byte(res.Stderr), res.ExitCode, nil
	}
	fsys := files.NewExec(execCall, settings.RemoteRoots, func(_ context.Context, realPath string) (bool, string, error) {
		ro, reason := podReadOnly(mounts, realPath)
		return ro, reason, nil
	})
	if fsys == nil {
		return errcode.New(errcode.CodeUnavailable, "pod file store is unavailable")
	}
	defer func() { _ = fsys.Close() }()
	return fn(fsys, hostName)
}

func classifyFileTargetError(err error) error {
	if errors.Is(err, host.ErrNotFound) {
		return errcode.Wrap(errcode.CodeHostNotFound, "host not found", err)
	}
	if errcode.Code(err) != "" {
		return err
	}
	return errcode.Wrap(errcode.CodePermissionDenied, "host is not accessible", err)
}

func classifyFileError(err error) error {
	if err == nil {
		return nil
	}
	if code := errcode.Code(err); code != "" {
		return err
	}
	switch {
	case errors.Is(err, files.ErrNotAuthorized):
		return errcode.Wrap(errcode.CodePermissionDenied, "path is outside the authorised roots", err)
	case errors.Is(err, files.ErrNotAbsolute):
		return errcode.Wrap(errcode.CodeInvalidArgument, "path must be absolute", err)
	case errors.Is(err, files.ErrConflict):
		return errcode.Wrap(errcode.CodeFileConflict, "file changed or already exists", err)
	case errors.Is(err, files.ErrValidation):
		return errcode.Wrap(errcode.CodeInvalidArgument, err.Error(), err)
	case errors.Is(err, files.ErrLimit):
		return errcode.Wrap(errcode.CodeInvalidArgument, err.Error(), err)
	case errors.Is(err, files.ErrUnavailable):
		return errcode.Wrap(errcode.CodeUnavailable, err.Error(), err)
	case errors.Is(err, files.ErrReadOnly):
		return errcode.Wrap(errcode.CodePermissionDenied, "path is on a read-only mount", err)
	case errors.Is(err, os.ErrNotExist):
		return errcode.Wrap(errcode.CodeNotFound, "path does not exist", err)
	case errors.Is(err, os.ErrPermission):
		return errcode.Wrap(errcode.CodePermissionDenied, "permission denied", err)
	}
	return errcode.Wrap(errcode.CodeUnavailable, err.Error(), err)
}

// --- request types -------------------------------------------------------

// FileListRequest is a file-operation request handled by the file facade.
type FileListRequest struct {
	Target        Target
	Recursive     bool
	MaxDepth      int
	Limit         int
	Offset        int
	IncludeHidden bool
	ApprovalID    string
}

// FilePreviewRequest is a file-operation request handled by the file facade.
type FilePreviewRequest struct {
	ApprovalID string
	Target     Target
	Mode       string // auto|head|tail|lines|bytes
	Lines      int
	FromLine   int
	ToLine     int
	Offset     int64
	Length     int64
	MaxBytes   int
}

// FileEditRequest is a file-operation request handled by the file facade.
type FileEditRequest struct {
	Target         Target
	Operations     []files.EditOperation
	ExpectedSHA256 string
	Overwrite      bool
	Content        []byte
	Backup         bool
	IncludeChanges bool
	ApprovalID     string
}

// FileStructuredEditRequest is a file-operation request handled by the file facade.
type FileStructuredEditRequest struct {
	Target Target
	// KeyPath is the dotted path of the value inside the document. When empty
	// the request keeps the historical behaviour of using Target.Path.
	KeyPath        string
	Value          any
	Delete         bool
	Format         string
	ExpectedSHA256 string
	Backup         bool
	IncludeChanges bool
	ApprovalID     string
}

// FileDeleteRequest is a file-operation request handled by the file facade.
type FileDeleteRequest struct {
	Target     Target
	Recursive  bool
	ApprovalID string
}

// FileMkdirRequest is a file-operation request handled by the file facade.
type FileMkdirRequest struct {
	Target     Target
	All        bool
	Mode       string
	ApprovalID string
}

// FileMoveRequest is a file-operation request handled by the file facade.
type FileMoveRequest struct {
	From       Target
	To         Target
	Overwrite  bool
	ApprovalID string
}

// FileSearchRequest is a file-operation request handled by the file facade.
type FileSearchRequest struct {
	Target        Target
	Pattern       string
	Regex         bool
	IgnoreCase    bool
	MaxDepth      int
	MaxResults    int
	Include       []string
	Exclude       []string
	IncludeHidden bool
	ApprovalID    string
}

// FileHistoryRequest is a file-operation request handled by the file facade.
type FileHistoryRequest struct {
	Target  Target
	Version string
}

// FileRestoreRequest is a file-operation request handled by the file facade.
type FileRestoreRequest struct {
	Target     Target
	Version    string
	ApprovalID string
}

// --- operations -----------------------------------------------------------

// List returns the entries of a directory.
func (f *Files) List(ctx context.Context, client policy.ClientInfo, req FileListRequest) (*files.ListResult, error) {
	var res files.ListResult
	err := f.open(ctx, client, req.Target, policy.ActionFileRead, "list", req.ApprovalID, func(fsys files.FS, _ string) error {
		opt := files.ListOptions{Recursive: req.Recursive, MaxDepth: req.MaxDepth, Limit: req.Limit, Offset: req.Offset, IncludeHidden: req.IncludeHidden}
		r, lerr := files.List(ctx, fsys, req.Target.Path, opt)
		if lerr != nil {
			return lerr
		}
		res = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// Stat returns metadata of one path.
func (f *Files) Stat(ctx context.Context, client policy.ClientInfo, req FileHistoryRequest) (*files.Entry, error) {
	var entry files.Entry
	err := f.open(ctx, client, req.Target, policy.ActionFileRead, "stat", "", func(fsys files.FS, _ string) error {
		e, serr := fsys.Stat(ctx, req.Target.Path, true)
		if serr != nil {
			return serr
		}
		entry = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

// Preview reads a bounded, decoded preview of a file. Binary content is
// returned base64-encoded and sensitive text values are redacted.
func (f *Files) Preview(ctx context.Context, client policy.ClientInfo, req FilePreviewRequest) (*files.Preview, error) {
	var preview *files.Preview
	maxBytes := req.MaxBytes
	limit := f.settings().MaxReadBytes
	if maxBytes <= 0 || int64(maxBytes) > limit {
		maxBytes = int(limit)
	}
	opt := files.PreviewOptions{Mode: req.Mode, Lines: req.Lines, FromLine: req.FromLine, ToLine: req.ToLine, Offset: req.Offset, Length: req.Length, MaxBytes: int64(maxBytes)}
	if req.Target.Session != "" && req.Target.User != "" {
		return f.previewLayer(ctx, f.clientOf(ctx, client), req, opt)
	}
	err := f.open(ctx, client, req.Target, policy.ActionFileRead, "read", req.ApprovalID, func(fsys files.FS, _ string) error {
		p, perr := files.PreviewFile(ctx, fsys, req.Target.Path, opt)
		if perr != nil {
			return perr
		}
		if !p.Binary && f.a.Redactor() != nil {
			p.Content = f.a.Redactor().Text(p.Content)
		}
		preview = &p
		return nil
	})
	if err != nil {
		return nil, err
	}
	return preview, nil
}

// Search greps file contents below a directory (Q80).
func (f *Files) Search(ctx context.Context, client policy.ClientInfo, req FileSearchRequest) (*files.SearchResult, error) {
	var res files.SearchResult
	settings := f.settings()
	maxDepth := req.MaxDepth
	if maxDepth <= 0 || maxDepth > settings.MaxDepth {
		maxDepth = settings.MaxDepth
	}
	err := f.open(ctx, client, req.Target, policy.ActionFileRead, "search", req.ApprovalID, func(fsys files.FS, _ string) error {
		r, serr := files.Search(ctx, fsys, req.Target.Path, files.SearchOptions{
			Pattern: req.Pattern, Regex: req.Regex, IgnoreCase: req.IgnoreCase, MaxDepth: maxDepth,
			MaxResults: req.MaxResults, Include: req.Include, Exclude: req.Exclude, IncludeHidden: req.IncludeHidden,
		})
		if serr != nil {
			return serr
		}
		if f.a.Redactor() != nil {
			for i := range r.Matches {
				r.Matches[i].Text = f.a.Redactor().Text(r.Matches[i].Text)
			}
		}
		res = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// historyFor isolates versioned file backups by target identity (host,
// container, pod, namespace, context) so identical paths on different hosts or
// workloads never collide while history remains reachable after a session
// closes (Q83).
func (f *Files) historyFor(t Target) *files.History {
	if t.local() && t.Session == "" {
		return f.history.Scope("local")
	}
	hostName := t.Host
	if hostName == "" && t.Session != "" && f.a != nil && f.a.Sessions() != nil {
		if sess, err := f.a.Sessions().Get(session.ID(t.Session)); err == nil {
			hostName = sess.Snapshot().Host
		}
	}
	parts := []string{
		"host=" + hostName,
		"runtime=" + t.Runtime,
		"container=" + t.Container,
		"context=" + t.Context,
		"namespace=" + t.Namespace,
		"pod=" + t.Pod,
		"kubeconfig=" + t.Kubeconfig,
	}
	return f.history.Scope(strings.Join(parts, "\x00"))
}

// Edit applies guarded text edits to a file (Q82, Q85). The file is only
// written when the content hash, syntax and validation checks pass; a backup
// version is kept according to the request and configuration.
func (f *Files) Edit(ctx context.Context, client policy.ClientInfo, req FileEditRequest) (*files.EditResult, error) {
	if req.Target.Session != "" && req.Target.User != "" {
		return f.editLayer(ctx, client, req)
	}
	var res files.EditResult
	settings := f.settings()
	err := f.open(ctx, client, req.Target, policy.ActionFileWrite, "edit", req.ApprovalID, func(fsys files.FS, _ string) error {
		var validate func([]byte) error
		if req.Overwrite && len(req.Operations) == 0 && strings.TrimSpace(req.Target.Path) != "" {
			validate = func(b []byte) error { return files.ValidateSyntax(req.Target.Path, b) }
		}
		filesReq := files.EditRequest{
			ExpectedSHA256: req.ExpectedSHA256,
			Operations:     req.Operations,
			Overwrite:      req.Overwrite,
			Content:        req.Content,
			Validate:       validate,
			History:        f.historyFor(req.Target),
			Backup:         req.Backup,
			IncludeChanges: req.IncludeChanges,
			MaxBytes:       settings.MaxWriteBytes,
		}
		if f.a.Redactor() != nil {
			filesReq.Redact = f.a.Redactor().Text
		}
		r, eerr := files.EditFile(ctx, fsys, req.Target.Path, filesReq)
		if eerr != nil {
			return eerr
		}
		res = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// StructuredEdit edits one value of a JSON, YAML, TOML, INI, properties,
// XML or .env document while preserving formatting and comments.
func (f *Files) StructuredEdit(ctx context.Context, client policy.ClientInfo, req FileStructuredEditRequest) (*files.EditResult, error) {
	if req.Target.Session != "" && req.Target.User != "" {
		return f.structuredEditLayer(ctx, client, req)
	}
	var res files.EditResult
	settings := f.settings()
	err := f.open(ctx, client, req.Target, policy.ActionFileWrite, "structured_edit", req.ApprovalID, func(fsys files.FS, _ string) error {
		keyPath := req.KeyPath
		if keyPath == "" {
			keyPath = strings.TrimPrefix(req.Target.Path, "/")
		}
		r, eerr := files.StructuredEdit(ctx, fsys, req.Target.Path, files.StructuredEditRequest{
			Path: keyPath, Value: req.Value, Delete: req.Delete, Format: req.Format,
			EditRequest: files.EditRequest{
				ExpectedSHA256: req.ExpectedSHA256,
				History:        f.historyFor(req.Target),
				Backup:         req.Backup,
				IncludeChanges: req.IncludeChanges,
				MaxBytes:       settings.MaxWriteBytes,
				Redact:         f.a.Redactor().Text,
			},
		})
		if eerr != nil {
			return eerr
		}
		res = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// Delete removes a file or directory (Q81). Missing paths are reported as
// not found.
func (f *Files) Delete(ctx context.Context, client policy.ClientInfo, req FileDeleteRequest) error {
	return f.open(ctx, client, req.Target, policy.ActionFileDelete, "delete", req.ApprovalID, func(fsys files.FS, _ string) error {
		return fsys.Remove(ctx, req.Target.Path, req.Recursive)
	})
}

// Mkdir creates a directory.
func (f *Files) Mkdir(ctx context.Context, client policy.ClientInfo, req FileMkdirRequest) error {
	mode, err := parseFileMode(req.Mode)
	if err != nil {
		return errcode.New(errcode.CodeInvalidArgument, err.Error())
	}
	return f.open(ctx, client, req.Target, policy.ActionFileWrite, "mkdir", req.ApprovalID, func(fsys files.FS, _ string) error {
		if err := fsys.Mkdir(ctx, req.Target.Path, req.All, mode); err != nil {
			if errors.Is(err, os.ErrExist) && !req.All {
				return errcode.Wrap(errcode.CodeFileConflict, "directory already exists", err)
			}
			return err
		}
		return nil
	})
}

// Move renames or moves a file or directory. A single filesystem is used:
// moving across hosts or between the local machine and a host is rejected.
func (f *Files) Move(ctx context.Context, client policy.ClientInfo, req FileMoveRequest) error {
	if err := req.To.checkSession(false); err != nil {
		return err
	}
	if req.From.local() != req.To.local() || (!req.From.local() && (req.From.Host != req.To.Host)) {
		return errcode.New(errcode.CodeInvalidArgument, "move requires source and destination on the same filesystem; use transfer for cross-host copies")
	}
	settings := f.settings()
	_ = settings
	return f.open(ctx, client, req.From, policy.ActionFileWrite, "move", req.ApprovalID, func(fsys files.FS, _ string) error {
		from, err := fsys.RealPath(ctx, req.From.Path)
		if err != nil {
			return err
		}
		to, err := fsys.RealPath(ctx, req.To.Path)
		if err != nil {
			// A move normally creates a new destination name. Resolve the
			// parent directory instead so a non-existent target can still be
			// validated under the same confinement rules as an existing one.
			parent, perr := fsys.RealPath(ctx, path.Dir(req.To.Path))
			if perr != nil {
				return err
			}
			to = path.Join(parent, path.Base(req.To.Path))
		}
		if !req.Overwrite {
			if _, serr := fsys.Stat(ctx, to, false); serr == nil {
				return errcode.New(errcode.CodeFileConflict, "destination already exists")
			}
		}
		return fsys.Rename(ctx, from, to)
	})
}

// History lists the saved versions of a file, newest first.
func (f *Files) History(ctx context.Context, client policy.ClientInfo, req FileHistoryRequest) ([]files.HistoryVersion, error) {
	if err := f.authorize(ctx, client, policy.ActionFileRead, req.Target, map[string]string{"operation": "history"}, ""); err != nil {
		return nil, err
	}
	versions, err := f.historyFor(req.Target).List(req.Target.Path)
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeUnavailable, "read file history", err)
	}
	return versions, nil
}

// Restore writes a previous version back after the usual conflict and syntax
// checks.
func (f *Files) Restore(ctx context.Context, client policy.ClientInfo, req FileRestoreRequest) (*files.EditResult, error) {
	var res files.EditResult
	settings := f.settings()
	err := f.open(ctx, client, req.Target, policy.ActionFileWrite, "restore", req.ApprovalID, func(fsys files.FS, _ string) error {
		r, rerr := f.historyFor(req.Target).Restore(ctx, fsys, req.Target.Path, req.Version, func(b []byte) error {
			return files.ValidateSyntax(req.Target.Path, b)
		})
		if rerr != nil {
			return rerr
		}
		if r.Bytes > settings.MaxWriteBytes {
			return errcode.New(errcode.CodeInvalidArgument, "restored content exceeds the write limit")
		}
		if r.Diff != "" {
			r.Diff = f.a.Redactor().Text(r.Diff)
		}
		res = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// Diff renders a preview diff of two local contents without touching a file.
func (f *Files) Diff(_ context.Context, before, after string, contextLines int) string {
	return files.DiffText(before, after, contextLines)
}

func parseFileMode(s string) (os.FileMode, error) {
	if strings.TrimSpace(s) == "" {
		// Directories need the traversal bit; 0644 would make a freshly
		// created directory unusable to its owner (and break MkdirAll).
		return 0o755, nil
	}
	u, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimSpace(s), "0o"), 8, 32)
	if err != nil || u > 0o7777 {
		return 0, fmt.Errorf("invalid file mode %q", s)
	}
	return os.FileMode(u), nil
}

// Ensure path import is used for future transfer helpers.
var _ = path.Join
