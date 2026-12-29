package cred

import "mssh/internal/vault"

// ChangeRequest is restricted to the local CLI control channel.
type ChangeRequest struct {
	Confirm    bool      `json:"confirm,omitempty"`
	Ref        vault.Ref `json:"ref"`
	Passphrase []byte    `json:"passphrase"`
	Secret     []byte    `json:"secret,omitempty"`
}

// Wipe clears the decoded secret buffers.
func (p ChangeRequest) Wipe() {
	Wipe(p.Passphrase)
	Wipe(p.Secret)
}

// ValidBinding checks the mandatory reference fields.
func (p ChangeRequest) ValidBinding() bool {
	r := p.Ref
	return r.Name != "" && r.Target != "" && r.User != "" && r.Kind.Valid() && (r.Stage == "ssh" || r.Stage == "sudo" || r.Stage == "su")
}
