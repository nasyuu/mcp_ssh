// Package sshtest provides an in-process, loopback-only SSH server fixture for
// isolated tests. It emulates a small Linux estate without root:
//
//   - password and public-key authentication per user,
//   - interactive shells backed by a real local PTY (echo, window size,
//     control characters behave like a real terminal),
//   - exec requests with exit-status / exit-signal delivery,
//   - an SFTP subsystem rooted at each user's home directory,
//   - direct-tcpip channels restricted to loopback (for jump-host paths),
//   - PATH shims (`su`, `whoami`, `hostname`, `ssh`, `crash`) that emulate
//     multi-user hops (password + verification-code prompts, identity
//     switching) and interactive second-hop SSH using the real ssh binary
//     with an isolated, fixture-owned known_hosts file.
//
// Every server binds 127.0.0.1 on an ephemeral port and writes all files under
// the test's temporary directory. The fixture never touches the user's real
// ~/.ssh, agent, or known_hosts.
//
// The fixture needs a Unix host (/bin/sh, PTY, su shims); on other systems
// NewEnv skips the calling test.
package sshtest
