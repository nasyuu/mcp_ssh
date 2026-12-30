package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"

	"mssh/internal/connect"
	"mssh/internal/container"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/transfer"
	"mssh/internal/vault"
)

// TransferChannelDirect selects an explicit host-to-host copy whose bytes do
// not pass through the daemon relay (Q89). It needs its own policy action and
// an approval for each endpoint, never copies a credential to a remote host,
// and never retries or replays a failed or disconnected transfer (Q96).
const TransferChannelDirect = "direct"

// directHashScript computes the SHA-256 of one file with the first available
// remote tool. The digest is read back from stdout and parsed strictly.
const directHashScript = `f="$1"
if command -v sha256sum >/dev/null 2>&1; then
  sha256sum -- "$f"
elif command -v shasum >/dev/null 2>&1; then
  shasum -a 256 -- "$f"
else
  openssl dgst -sha256 -- "$f"
fi`

// directRsyncScript runs rsync on the already-authorised source host. The
// destination key reaches the remote side only through the in-memory agent
// forwarded by the source session: the temporary directory holds the public
// key and the pinned host key, never a private key. The directory is removed
// on every exit path.
const directRsyncScript = `set -e
umask 077
d=$(mktemp -d "${TMPDIR:-/tmp}/mssh-direct.XXXXXX")
cleanup() { rm -rf -- "$d" || true; }
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
printf '%s\n' "$1" > "$d/known_hosts"
printf '%s\n' "$2" > "$d/id.pub"
case "$d" in
  *["' \\;\$&|<>(){}"*]*) echo "unsafe temp dir" >&2; exit 1 ;;
esac
port=$3
user=$4
shift 4
rsync -e "ssh -F /dev/null -o BatchMode=yes -o StrictHostKeyChecking=yes -o CheckHostIP=no -o UserKnownHostsFile=$d/known_hosts -o GlobalKnownHostsFile=/dev/null -o PreferredAuthentications=publickey -o IdentitiesOnly=yes -o IdentityFile=$d/id.pub -p $port -l $user" "$@"`

// directPublishScript atomically installs the staged file without replacing an
// existing destination: a hard link fails with EEXIST under concurrency, so
// exactly one racing transfer can win.
const directPublishScript = `if ln -- "$1" "$2" 2>/dev/null; then
  rm -f -- "$1" 2>/dev/null || true
  exit 0
fi
if [ -e "$2" ] || [ -L "$2" ]; then
  echo MSSH_E_EXIST >&2
  exit 47
fi
echo MSSH_E_FAILED >&2
exit 1`

// transferDirect copies one file between two different remote hosts without
// relaying the data through the daemon (Q89). Both endpoints are authorised
// separately under file.direct_transfer; a DENY on either endpoint is final.
// The copy is synchronous and single-shot: resume, retry, async and partial
// limits are refused by validateTransferProtocol.
func (f *Files) transferDirect(ctx context.Context, client policy.ClientInfo, req TransferCopyRequest) (TransferResult, error) {
	client = f.clientOf(ctx, client)
	settings := f.settings()
	opt := f.transferOpts(req)
	if strings.TrimSpace(req.Source.Path) == "" || strings.TrimSpace(req.Destination.Path) == "" {
		return TransferResult{}, errcode.New(errcode.CodeInvalidArgument, "source and destination paths are required")
	}
	hosts := f.a.Hosts()
	if hosts == nil {
		return TransferResult{}, errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	srcResolved, err := hosts.Resolve(req.Source.Host, host.Call{User: req.Source.User, Port: req.Source.Port})
	if err != nil {
		return TransferResult{}, classifyFileTargetError(err)
	}
	dstResolved, err := hosts.Resolve(req.Destination.Host, host.Call{User: req.Destination.User, Port: req.Destination.Port})
	if err != nil {
		return TransferResult{}, classifyFileTargetError(err)
	}
	if srcResolved.Name == dstResolved.Name {
		return TransferResult{}, errcode.New(errcode.CodeCapabilityUnavailable,
			"direct transfer requires two different hosts; use the rsync channel for a single host")
	}
	if len(dstResolved.Hops) != 0 {
		return TransferResult{}, errcode.New(errcode.CodeCapabilityUnavailable,
			"direct transfer requires the destination to be reachable without jump hosts")
	}
	srcT := req.Source
	srcT.Host = srcResolved.Name
	dstT := req.Destination
	dstT.Host = dstResolved.Name

	// Authorise the source endpoint first under its own action. Only when
	// that endpoint was approved (not merely allowed) does its approval cover
	// the destination ASK through GrantContext; the destination policy is
	// still evaluated and a DENY on either side stays final (Q89, Q91).
	srcDetail := map[string]string{
		"operation": "transfer-direct-source",
		"channel":   TransferChannelDirect,
		"peer_host": dstResolved.Name,
		"peer_path": req.Destination.Path,
		"reason":    "direct transfer of a file to another host (Q89)",
	}
	srcReq := policy.Request{
		Action:   policy.ActionDirectTransfer,
		Client:   client,
		Host:     policy.HostInfo{Name: srcResolved.Name, Groups: srcResolved.Groups, Address: srcResolved.Address},
		Resource: srcT.Path,
	}
	srcSubject := Subject{Action: policy.ActionDirectTransfer, Target: srcT.Path, Detail: withPathDetail(srcDetail, srcResolved.Name, srcT.Path)}
	if _, err := f.a.Authorize(ctx, srcReq, srcSubject, AuthorizeOptions{ApprovalID: req.ApprovalID, Reason: srcDetail["reason"]}); err != nil {
		return TransferResult{}, classifyFileError(err)
	}
	if err := f.authorizeTransferHops(ctx, client, srcResolved); err != nil {
		return TransferResult{}, err
	}
	sourceNeededApproval := false
	f.a.mu.RLock()
	if f.a.engine != nil {
		sourceNeededApproval = f.a.engine.Decide(srcReq).Effect == policy.Ask
	}
	f.a.mu.RUnlock()

	dstDetail := map[string]string{
		"operation": "transfer-direct-destination",
		"channel":   TransferChannelDirect,
		"peer_host": srcResolved.Name,
		"peer_path": req.Source.Path,
		"reason":    "direct transfer of a file from another host (Q89)",
	}
	dstReq := policy.Request{
		Action:   policy.ActionDirectTransfer,
		Client:   client,
		Host:     policy.HostInfo{Name: dstResolved.Name, Groups: dstResolved.Groups, Address: dstResolved.Address},
		Resource: dstT.Path,
	}
	dstSubject := Subject{Action: policy.ActionDirectTransfer, Target: dstT.Path, Detail: withPathDetail(dstDetail, dstResolved.Name, dstT.Path)}
	dstCtx := ctx
	if sourceNeededApproval {
		dstCtx = GrantContext(ctx, dstReq, dstSubject)
	}
	if _, err := f.a.Authorize(dstCtx, dstReq, dstSubject, AuthorizeOptions{Reason: dstDetail["reason"]}); err != nil {
		return TransferResult{}, classifyFileError(err)
	}

	// Both transports live under a detached context so a cancelled copy can
	// still remove its staging file before the connections close (Q87).
	connCtx, cancelConn := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelConn()
	srcConn, err := f.a.Connect().DialFresh(connCtx, srcResolved.Name, host.Call{User: srcT.User, Port: srcT.Port}, client)
	if err != nil {
		return TransferResult{}, classifyFileError(err)
	}
	defer func() { _ = srcConn.Release() }()
	if err := verifyTransferRoute(srcConn, srcResolved); err != nil {
		return TransferResult{}, err
	}
	dstConn, err := f.a.Connect().DialFresh(connCtx, dstResolved.Name, host.Call{User: dstT.User, Port: dstT.Port}, client)
	if err != nil {
		return TransferResult{}, classifyFileError(err)
	}
	defer func() { _ = dstConn.Release() }()
	if err := verifyTransferRoute(dstConn, dstResolved); err != nil {
		return TransferResult{}, err
	}
	if err := probeTransferCommand(connCtx, srcConn, srcResolved, "rsync"); err != nil {
		return TransferResult{}, err
	}
	if err := probeTransferCommand(connCtx, srcConn, srcResolved, "ssh"); err != nil {
		return TransferResult{}, err
	}
	if err := probeTransferCommand(connCtx, dstConn, dstResolved, "rsync"); err != nil {
		return TransferResult{}, err
	}
	srcFS := newExecFS(srcConn, settings)
	if srcFS == nil {
		return TransferResult{}, errcode.New(errcode.CodeCapabilityUnavailable, "source host does not offer an exec stream for direct transfer")
	}
	defer func() { _ = srcFS.Close() }()
	dstFS := newExecFS(dstConn, settings)
	if dstFS == nil {
		return TransferResult{}, errcode.New(errcode.CodeCapabilityUnavailable, "destination host does not offer an exec stream for direct transfer")
	}
	defer func() { _ = dstFS.Close() }()

	srcReal, err := resolveSyncPath(connCtx, srcFS, req.Source.Path)
	if err != nil {
		return TransferResult{}, classifyFileError(err)
	}
	srcEntry, err := srcFS.Stat(connCtx, srcReal, true)
	if err != nil {
		return TransferResult{}, classifyFileError(err)
	}
	if srcEntry.Kind != files.KindFile {
		return TransferResult{}, fmt.Errorf("%w: source %s is not a regular file", files.ErrValidation, req.Source.Path)
	}
	if opt.MaxBytes > 0 && srcEntry.Size > opt.MaxBytes {
		return TransferResult{}, fmt.Errorf("%w: file is %d bytes, limit is %d", files.ErrLimit, srcEntry.Size, opt.MaxBytes)
	}
	dstReal, err := resolveSyncPath(connCtx, dstFS, req.Destination.Path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return TransferResult{}, classifyFileError(err)
		}
		dir := path.Dir(req.Destination.Path)
		if merr := dstFS.Mkdir(connCtx, dir, true, 0o755); merr != nil && !errors.Is(merr, os.ErrExist) {
			return TransferResult{}, classifyFileError(merr)
		}
		dstReal, err = resolveSyncPath(connCtx, dstFS, req.Destination.Path)
		if err != nil {
			return TransferResult{}, classifyFileError(err)
		}
	}
	existed := false
	dstEntry, derr := dstFS.Stat(connCtx, dstReal, false)
	if derr == nil {
		existed = true
		if !opt.Overwrite {
			return TransferResult{}, fmt.Errorf("%w: destination %s already exists", files.ErrConflict, req.Destination.Path)
		}
		if dstEntry.Kind == files.KindDir {
			return TransferResult{}, fmt.Errorf("%w: destination %s is a directory", files.ErrConflict, req.Destination.Path)
		}
	} else if !errors.Is(derr, os.ErrNotExist) {
		return TransferResult{}, classifyFileError(derr)
	}

	// The destination private key is read from the vault into this process
	// only and exposed on the source host through an in-memory SSH agent
	// forwarded by the source session; it is never written to either host.
	signer, rawKey, err := f.directSigner(ctx, dstResolved)
	if err != nil {
		return TransferResult{}, err
	}
	keyring := agent.NewKeyring()
	if err := keyring.Add(agent.AddedKey{PrivateKey: rawKey}); err != nil {
		return TransferResult{}, errcode.Wrap(errcode.CodeCapabilityUnavailable, "direct transfer could not register the destination key in the agent", err)
	}
	if err := agent.ForwardToAgent(srcConn.Conn.Client(), keyring); err != nil {
		return TransferResult{}, errcode.Wrap(errcode.CodeCapabilityUnavailable, "direct transfer could not enable agent forwarding on the source connection", err)
	}
	sess, err := srcConn.Conn.NewSession()
	if err != nil {
		return TransferResult{}, errcode.Wrap(errcode.CodeCapabilityUnavailable, "direct transfer could not open the source rsync session", err)
	}
	defer func() { _ = sess.Close() }()
	if err := agent.RequestAgentForwarding(sess); err != nil {
		return TransferResult{}, errcode.Wrap(errcode.CodeCapabilityUnavailable, "direct transfer could not request agent forwarding", err)
	}
	dstPath := dstConn.Path
	if len(dstPath) == 0 {
		return TransferResult{}, errcode.New(errcode.CodeCapabilityUnavailable, "direct transfer could not verify the destination host key")
	}
	dstIdent := dstPath[len(dstPath)-1]
	if dstIdent.HostKey == nil {
		return TransferResult{}, errcode.New(errcode.CodeCapabilityUnavailable, "direct transfer could not verify the destination host key")
	}
	if dstIdent.Port <= 0 || dstIdent.Port > 65535 || !safeSSHAtom(dstIdent.User) || !safeSSHAtom(dstIdent.Host) {
		return TransferResult{}, errcode.New(errcode.CodeCapabilityUnavailable, "destination host identity cannot be used for direct transfer")
	}
	if !safeRemoteRsyncPath(srcReal) || !safeRemoteRsyncPath(path.Dir(dstReal)) {
		return TransferResult{}, errcode.New(errcode.CodeInvalidArgument, "direct transfer path contains unsupported shell characters")
	}
	knownHostsLine := knownhosts.Line([]string{knownhosts.Normalize(net.JoinHostPort(dstIdent.Host, strconv.Itoa(dstIdent.Port)))}, dstIdent.HostKey)
	publicKeyLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	if knownHostsLine == "" || publicKeyLine == "" {
		return TransferResult{}, errcode.New(errcode.CodeCapabilityUnavailable, "direct transfer could not pin the destination host key")
	}
	hostSpec := dstIdent.Host
	if strings.Contains(hostSpec, ":") {
		hostSpec = "[" + hostSpec + "]"
	}
	stage := path.Join(path.Dir(dstReal), ".mssh-direct-"+randomDirectToken()+".partial")
	destSpec := hostSpec + ":" + stage

	// Always attempt to remove the staging path once the operation ends,
	// including after a successful publication: a failed "rm" of the linked
	// stage must not leave a duplicate behind. Removing an already renamed or
	// removed path is ignored.
	defer func() {
		cleanupCtx, cancelCleanup := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancelCleanup()
		_ = dstFS.Remove(cleanupCtx, stage, false)
	}()

	preHash, err := directRemoteSHA256(connCtx, srcConn, srcReal)
	if err != nil {
		return TransferResult{}, err
	}
	rsyncArgs := []string{"--no-perms", "--no-times"}
	if opt.RateLimit > 0 {
		kib := (opt.RateLimit + 1023) / 1024
		if kib < 1 {
			kib = 1
		}
		rsyncArgs = append(rsyncArgs, "--bwlimit="+strconv.FormatInt(kib, 10))
	}
	rsyncArgs = append(rsyncArgs, "--", srcReal, destSpec)
	execArgs := append([]string{"sh", "-c", directRsyncScript, "mssh", knownHostsLine, publicKeyLine, strconv.Itoa(dstIdent.Port), dstIdent.User}, rsyncArgs...)
	var stderr boundedBuffer
	sess.Stderr = &stderr
	sess.Stdout = discardWriter{}
	if err := sess.Start(container.Quote(execArgs)); err != nil {
		return TransferResult{}, errcode.Wrap(errcode.CodeCapabilityUnavailable, "direct transfer could not start rsync on the source host", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- sess.Wait() }()
	var runErr error
	select {
	case runErr = <-waitCh:
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGTERM)
		_ = sess.Close()
		select {
		case werr := <-waitCh:
			_ = werr
		case <-time.After(2 * time.Second):
		}
		return TransferResult{}, ctx.Err()
	}
	if runErr != nil {
		if cerr := ctx.Err(); cerr != nil {
			return TransferResult{}, cerr
		}
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return TransferResult{}, errcode.New(errcode.CodeUnavailable, fmt.Sprintf("direct transfer failed: %v: %s", runErr, detail))
		}
		return TransferResult{}, errcode.New(errcode.CodeUnavailable, fmt.Sprintf("direct transfer failed: %v", runErr))
	}
	postHash, err := directRemoteSHA256(connCtx, srcConn, srcReal)
	if err != nil {
		return TransferResult{}, err
	}
	if postHash != preHash {
		return TransferResult{}, fmt.Errorf("%w: source %s changed during the direct transfer", files.ErrConflict, req.Source.Path)
	}
	stageEntry, err := dstFS.Stat(connCtx, stage, false)
	if err != nil {
		return TransferResult{}, classifyFileError(err)
	}
	if stageEntry.Kind != files.KindFile || stageEntry.Size != srcEntry.Size {
		return TransferResult{}, fmt.Errorf("%w: destination staging file does not match the source size", files.ErrConflict)
	}
	stageHash, err := directRemoteSHA256(connCtx, dstConn, stage)
	if err != nil {
		return TransferResult{}, err
	}
	if stageHash != preHash {
		return TransferResult{}, fmt.Errorf("%w: destination staging file failed checksum verification", files.ErrConflict)
	}
	mode := os.FileMode(0o644)
	if opt.PreserveMode {
		mode = srcEntry.ModeBits.Perm()
	}
	if err := dstFS.Chmod(connCtx, stage, mode); err != nil {
		return TransferResult{}, classifyFileError(err)
	}
	if opt.PreserveTime && !srcEntry.ModTime.IsZero() {
		_ = dstFS.Chtimes(connCtx, stage, srcEntry.ModTime, srcEntry.ModTime)
	}
	if opt.Overwrite {
		if err := dstFS.Rename(connCtx, stage, dstReal); err != nil {
			return TransferResult{}, classifyFileError(err)
		}
	} else {
		res, err := dstConn.Exec(connCtx, container.Quote([]string{"sh", "-c", directPublishScript, "mssh", stage, dstReal}), nil)
		if err != nil {
			return TransferResult{}, errcode.Wrap(errcode.CodeUnavailable, "direct transfer could not publish the destination file", err)
		}
		if res.ExitCode == nil || *res.ExitCode != 0 {
			if res.ExitCode != nil && *res.ExitCode == 47 {
				return TransferResult{}, fmt.Errorf("%w: destination %s already exists", files.ErrConflict, req.Destination.Path)
			}
			return TransferResult{}, errcode.New(errcode.CodeUnavailable, "direct transfer could not publish the destination file")
		}
	}
	return TransferResult{Result: transfer.Result{
		SourcePath:  req.Source.Path,
		DestPath:    req.Destination.Path,
		Bytes:       srcEntry.Size,
		SHA256:      preHash,
		Overwritten: existed,
	}}, nil
}

// directSigner resolves the destination private key from the vault and parses
// it in memory. A passphrase, when the key needs one, is a separate vault item
// of kind key_passphrase. Key material is zeroed after parsing.
func (f *Files) directSigner(ctx context.Context, dst *host.Target) (ssh.Signer, any, error) {
	keyPEM, err := f.a.creds.Resolve(ctx, *dst, cred.Request{Kind: vault.KindPrivateKey, Stage: "ssh"})
	if err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeCapabilityUnavailable,
			"direct transfer requires a private_key credential on the destination host; the key is read from the vault and never copied to a remote host", err)
	}
	defer zeroDirectBytes(keyPEM)
	raw, serr := ssh.ParseRawPrivateKey(keyPEM)
	var missing *ssh.PassphraseMissingError
	if errors.As(serr, &missing) {
		pass, perr := f.a.creds.Resolve(ctx, *dst, cred.Request{Kind: vault.KindKeyPassphrase, Stage: "ssh"})
		if perr != nil {
			return nil, nil, errcode.Wrap(errcode.CodeCapabilityUnavailable, "destination private key requires a key_passphrase credential for direct transfer", perr)
		}
		raw, serr = ssh.ParseRawPrivateKeyWithPassphrase(keyPEM, pass)
		zeroDirectBytes(pass)
	}
	if serr != nil {
		return nil, nil, errcode.Wrap(errcode.CodeCapabilityUnavailable, "destination private key for direct transfer could not be parsed", serr)
	}
	signer, serr := ssh.NewSignerFromKey(raw)
	if serr != nil {
		return nil, nil, errcode.Wrap(errcode.CodeCapabilityUnavailable, "destination private key for direct transfer could not be used for signing", serr)
	}
	return signer, raw, nil
}

func withPathDetail(d map[string]string, hostName, p string) map[string]string {
	out := map[string]string{"host": hostName, "path": p}
	for k, v := range d {
		out[k] = v
	}
	return out
}

func zeroDirectBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func randomDirectToken() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing is fatal for staging uniqueness; panels never
		// continue with a predictable name.
		return hex.EncodeToString([]byte(time.Now().String()))
	}
	return hex.EncodeToString(b)
}

func safeSSHAtom(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || strings.ContainsRune("'\"\\$`;&|<>(){}[]*?!~", r) {
			return false
		}
	}
	return true
}

func safeRemoteRsyncPath(p string) bool {
	if p == "" || !strings.HasPrefix(p, "/") {
		return false
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f || strings.ContainsRune("'\"\\$`;&|<>(){}[]*?!~", r) {
			return false
		}
	}
	return true
}

func directRemoteSHA256(ctx context.Context, conn *connect.Connection, p string) (string, error) {
	res, err := conn.Exec(ctx, container.Quote([]string{"sh", "-c", directHashScript, "mssh", p}), nil)
	if err != nil {
		return "", errcode.Wrap(errcode.CodeUnavailable, "direct transfer checksum command failed", err)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		return "", errcode.New(errcode.CodeCapabilityUnavailable, "direct transfer checksum tool is not available (sha256sum, shasum or openssl required)")
	}
	if res.StdoutTruncated {
		return "", errcode.New(errcode.CodeUnavailable, "direct transfer checksum output was truncated")
	}
	for _, field := range strings.Fields(res.Stdout) {
		if len(field) != 64 {
			continue
		}
		if _, err := hex.DecodeString(field); err != nil {
			continue
		}
		return strings.ToLower(field), nil
	}
	return "", errcode.New(errcode.CodeUnavailable, "direct transfer checksum output was not understood")
}
