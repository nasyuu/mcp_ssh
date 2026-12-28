package vault

import "fmt"

// Windows Credential Manager constants from wincred.h. They live in a
// platform-neutral file so the record layout can be tested everywhere.
const (
	credentialTypeGeneric         = 1       // CRED_TYPE_GENERIC
	credentialPersistLocalMachine = 2       // CRED_PERSIST_LOCAL_MACHINE
	maxCredentialBlob             = 5 * 512 // CRED_MAX_CREDENTIAL_BLOB_SIZE
)

// credentialRecord is the platform-neutral description of one Windows
// credential; it lets the layout be tested without the real API.
type credentialRecord struct {
	TargetName string
	Type       uint32
	Persist    uint32
	Blob       []byte
}

// ErrCredentialTooLarge reports a secret that exceeds the Credential
// Manager blob limit.
var ErrCredentialTooLarge = fmt.Errorf("vault: secret exceeds the %d-byte limit of the Windows Credential Manager; use the encrypted file store", maxCredentialBlob)

// newCredentialRecord builds the record stored for account under service.
// The target name is <service>/<account>; Type is generic and Persist is
// local machine so the entry survives reboots for the same user.
func newCredentialRecord(service, account string, payload []byte) (credentialRecord, error) {
	if len(payload) > maxCredentialBlob {
		return credentialRecord{}, ErrCredentialTooLarge
	}
	return credentialRecord{
		TargetName: service + "/" + account,
		Type:       credentialTypeGeneric,
		Persist:    credentialPersistLocalMachine,
		Blob:       payload,
	}, nil
}
