// Package filex implements the remote file channel used for transfers.
//
// A Channel is always bound to an execution identity (host, user, login
// stage) established by the session layer. It never resolves credentials
// itself and only operates inside the roots that identity is authorised
// for. Transfers go through the SFTP subsystem of the connection the
// session already owns, so no second authentication is performed (Q92-Q96).
package filex

import (
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Identity is the execution context a channel is bound to.
type Identity struct {
	Host  string
	User  string
	Stage int // login layer index: 0 = login user, 1 = first su, ...
}

// String identifies the layer without exposing any credential.
func (id Identity) String() string {
	return fmt.Sprintf("%s@%s#%d", id.User, id.Host, id.Stage)
}

// Channel performs remote file operations for one identity.
type Channel struct {
	Identity Identity
	// Roots are absolute remote directories the identity may touch.
	Roots  []string
	client *sftp.Client
	// UID of the remote identity when known (0 = unknown, skip owner check).
	UID uint32
}

// Errors reported by channel operations. They never contain secrets.
var (
	ErrNoChannel         = errors.New("filex: no transfer channel for this identity")
	ErrPathNotAuthorized = errors.New("filex: path is outside the authorised roots")
	ErrOwnerMismatch     = errors.New("filex: path is not owned by the channel identity")
	ErrNotAbsolute       = errors.New("filex: remote path must be absolute")
	ErrClosed            = errors.New("filex: channel is closed")
	ErrCapability        = errors.New("filex: remote does not offer the sftp subsystem")
)

// OpenSFTP requests the sftp subsystem on an authenticated connection. A
// server that does not offer the subsystem is reported as ErrCapability so
// callers can choose another transfer method or report the limitation.
func OpenSFTP(client *ssh.Client) (*sftp.Client, error) {
	c, err := sftp.NewClient(client)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCapability, err)
	}
	return c, nil
}

// NewChannel wraps an SFTP client with the identity and authorisation data.
// The channel takes ownership of client: Close closes it.
func NewChannel(id Identity, roots []string, client *sftp.Client) *Channel {
	return &Channel{Identity: id, Roots: roots, client: client}
}

// Close releases the SFTP channel. Operations on a closed channel fail
// with ErrClosed.
func (c *Channel) Close() error {
	if c.client == nil {
		return ErrClosed
	}
	err := c.client.Close()
	c.client = nil
	return err
}

// Closed reports whether the channel can still be used.
func (c *Channel) Closed() bool { return c == nil || c.client == nil }

// authorize resolves remote against the roots. Symlinks are not followed
// here: the final path must still be checked by the remote-side owner
// check (see Upload).
func (c *Channel) authorize(remote string) (string, error) {
	if !strings.HasPrefix(remote, "/") {
		return "", ErrNotAbsolute
	}
	clean := path.Clean(remote)
	for _, root := range c.Roots {
		root = path.Clean(root)
		if clean == root || strings.HasPrefix(clean, root+"/") {
			return clean, nil
		}
	}
	return "", ErrPathNotAuthorized
}

// Upload streams local to remote. The parent directory must exist and must
// be owned by the channel identity when the identity's UID is known, so
// a channel for user A cannot drop files into user B's directories.
func (c *Channel) Upload(local io.Reader, remote string) (int64, error) {
	if c.Closed() {
		return 0, ErrNoChannel
	}
	dst, err := c.authorize(remote)
	if err != nil {
		return 0, err
	}
	dir := path.Dir(dst)
	if err := c.checkOwner(dir); err != nil {
		return 0, err
	}
	f, err := c.client.Create(dst)
	if err != nil {
		return 0, fmt.Errorf("filex: create %s: %w", dst, err)
	}
	n, err := io.Copy(f, local)
	cerr := f.Close()
	if err != nil {
		return n, fmt.Errorf("filex: write %s: %w", dst, err)
	}
	if cerr != nil {
		return n, fmt.Errorf("filex: close %s: %w", dst, cerr)
	}
	return n, nil
}

// Download streams remote to w. Only regular files inside the roots can be
// read.
func (c *Channel) Download(remote string, w io.Writer) (int64, error) {
	if c.Closed() {
		return 0, ErrNoChannel
	}
	src, err := c.authorize(remote)
	if err != nil {
		return 0, err
	}
	info, err := c.client.Stat(src)
	if err != nil {
		return 0, fmt.Errorf("filex: stat %s: %w", src, err)
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("filex: %s is not a regular file", src)
	}
	f, err := c.client.Open(src)
	if err != nil {
		return 0, fmt.Errorf("filex: open %s: %w", src, err)
	}
	n, err := io.Copy(w, f)
	cerr := f.Close()
	if err != nil {
		return n, fmt.Errorf("filex: read %s: %w", src, err)
	}
	if cerr != nil {
		return n, fmt.Errorf("filex: close %s: %w", src, cerr)
	}
	return n, nil
}

// checkOwner verifies that p is owned by the channel identity. When the
// identity's UID is unknown (0) the check is skipped, because a wrong
// owner can then not be distinguished from a right one.
func (c *Channel) checkOwner(p string) error {
	if c.UID == 0 {
		return nil
	}
	info, err := c.client.Stat(p)
	if err != nil {
		return fmt.Errorf("filex: stat %s: %w", p, err)
	}
	sys, ok := info.Sys().(*sftp.FileStat)
	if !ok || sys == nil {
		return fmt.Errorf("filex: %s: ownership information unavailable", p)
	}
	if sys.UID != c.UID {
		return fmt.Errorf("%w: %s is owned by uid %d, channel uid %d", ErrOwnerMismatch, p, sys.UID, c.UID)
	}
	return nil
}
