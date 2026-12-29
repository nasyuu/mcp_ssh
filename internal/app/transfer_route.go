package app

import (
	"context"
	"fmt"

	"mssh/internal/connect"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
)

// Transfer channels in the order they are preferred (Q85). The final hop
// offers SFTP first and the SSH exec stream as the fallback; intermediate
// hops only need to forward the next hop's transport.
const (
	TransferChannelSFTP  = "sftp"
	TransferChannelExec  = "exec-stream"
	TransferRelayForward = "ssh-forward"
)

// verifyTransferRoute checks every hop of the established connection against
// the resolved, authorised target chain (Q91): the identities must line up
// hop by hop before any transfer channel is opened. Intermediate hops are
// relays proven by the successful direct-tcpip dial; the final hop's channel
// is selected separately from its advertised capability.
func verifyTransferRoute(conn *connect.Connection, resolved *host.Target) error {
	if conn == nil || conn.Conn == nil || resolved == nil {
		return errcode.New(errcode.CodeCapabilityUnavailable, "transfer route could not be verified")
	}
	expected := make([]*host.Target, 0, len(resolved.Hops)+1)
	expected = append(expected, resolved.Hops...)
	expected = append(expected, resolved)
	if len(conn.Path) != len(expected) {
		return errcode.New(errcode.CodeCapabilityUnavailable,
			fmt.Sprintf("transfer route mismatch: connected %d hops but the authorised target has %d", len(conn.Path), len(expected)))
	}
	for i, hop := range expected {
		id := conn.Path[i]
		port := hop.Params.Port
		if port == 0 {
			port = 22
		}
		if id.Host != hop.Address || id.Port != port || id.User != hop.Params.User {
			return errcode.New(errcode.CodeCapabilityUnavailable,
				fmt.Sprintf("transfer route mismatch at hop %d (%s): the connected identity does not match the authorised hop", i+1, hop.Name))
		}
	}
	return nil
}

// authorizeTransferHops checks the policy for every intermediate hop before
// a transfer dials (Q91): a jump host the client may not use stops the whole
// route, even when the final host would be allowed. Each hop is authorised
// on its own subject so an approval cannot be shared between hops.
func (f *Files) authorizeTransferHops(ctx context.Context, client policy.ClientInfo, resolved *host.Target) error {
	if resolved == nil {
		return nil
	}
	client = f.clientOf(ctx, client)
	total := len(resolved.Hops)
	for i, hop := range resolved.Hops {
		if _, err := f.a.Authorize(ctx, policy.Request{
			Action: policy.ActionSessionOpen,
			Client: client,
			Host:   policy.HostInfo{Name: hop.Name, Groups: hop.Groups, Address: hop.Address},
		}, Subject{
			Action: policy.ActionSessionOpen,
			Target: hop.Name,
			User:   hop.Params.User,
			Detail: map[string]string{
				"operation": "transfer-hop",
				"hop":       fmt.Sprintf("%d/%d", i+1, total+1),
			},
		}, AuthorizeOptions{Reason: "transfer needs the jump host"}); err != nil {
			return err
		}
	}
	return nil
}
