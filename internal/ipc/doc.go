// Package ipc implements the local-only transport between MSSH entry points
// (CLI, MCP server) and the per-user Daemon. It is a POC (POC-05): the
// protocol shape is fixed here; Windows runtime behaviour is not yet verified.
//
// # Framing
//
// Every frame is a 4-byte big-endian length followed by that many bytes of
// UTF-8 JSON. The length does not include the header. The default maximum
// frame size is 4 MiB (DefaultMaxFrame) and no frame may exceed 64 MiB
// (HardMaxFrame). A peer that receives a frame larger than the limit it
// announced gets ErrFrameTooLarge locally and the connection is closed; the
// remote side observes the close as ErrClosed.
//
// A Frame carries one of the following types:
//
//   - "hello":    client → daemon, the handshake (see Hello).
//   - "welcome":  daemon → client, the handshake result (see Welcome) or the
//     rejection (Error set).
//   - "request":  a call. ID is non-empty for calls that expect a "response"
//     and empty for notifications.
//   - "response": answers a request with the same ID. Exactly one of Result
//     and Error is set.
//   - "event":    a server push addressed by Method with optional Params.
//
// # Handshake
//
// The client sends a single "hello" frame immediately after connecting. The
// daemon checks the peer identity reported by the operating system
// (PEER_REJECTED when it does not match the allowed uid), the protocol
// version (VERSION_MISMATCH) and finally asks the configured Authenticator
// to validate the client registration (UNAUTHORIZED). Only after a
// "welcome" has been sent are "request" frames accepted; any earlier request
// is a protocol error and the connection is closed.
//
// # Concurrency
//
// A Conn supports one concurrent reader. Writes are serialized internally, so
// WriteFrame may be called from several goroutines, but a blocked writer
// delays every other writer on the same connection.
package ipc
