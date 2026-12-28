//go:build windows

package vault

import (
	"context"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modAdvapi32        = windows.NewLazySystemDLL("advapi32.dll")
	procCredWriteW     = modAdvapi32.NewProc("CredWriteW")
	procCredReadW      = modAdvapi32.NewProc("CredReadW")
	procCredDeleteW    = modAdvapi32.NewProc("CredDeleteW")
	procCredEnumerateW = modAdvapi32.NewProc("CredEnumerateW")
	procCredFree       = modAdvapi32.NewProc("CredFree")
)

// credential mirrors the CREDENTIALW structure of wincred.h.
type credential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        windows.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

func isNotFound(err error) bool {
	return err == windows.ERROR_NOT_FOUND
}

// windowsBackend stores items in the Windows Credential Manager through
// advapi32!CredWriteW/CredReadW/CredDeleteW/CredEnumerateW.
type windowsBackend struct {
	service string
}

func (b *windowsBackend) available() bool { return true }

func (b *windowsBackend) target(account string) (*uint16, error) {
	return windows.UTF16PtrFromString(b.service + "/" + account)
}

func (b *windowsBackend) put(ctx context.Context, account string, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rec, err := newCredentialRecord(b.service, account, payload)
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(rec.TargetName)
	if err != nil {
		return fmt.Errorf("vault: credential target: %w", err)
	}
	// The API keeps the pointer only for the duration of the call; a
	// writable copy keeps the payload untouched.
	blob := append([]byte(nil), rec.Blob...)
	defer Wipe(blob)
	cred := &credential{
		Type:               rec.Type,
		TargetName:         target,
		CredentialBlobSize: uint32(len(blob)),
		Persist:            rec.Persist,
	}
	if len(blob) > 0 {
		cred.CredentialBlob = &blob[0]
	}
	ok, _, callErr := procCredWriteW.Call(uintptr(unsafe.Pointer(cred)), 0)
	if ok == 0 {
		return fmt.Errorf("vault: CredWriteW: %w", callErr)
	}
	return nil
}

func (b *windowsBackend) get(ctx context.Context, account string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target, err := b.target(account)
	if err != nil {
		return nil, fmt.Errorf("vault: credential target: %w", err)
	}
	var cred *credential
	ok, _, callErr := procCredReadW.Call(uintptr(unsafe.Pointer(target)), credentialTypeGeneric, 0, uintptr(unsafe.Pointer(&cred)))
	if ok == 0 {
		if isNotFound(callErr) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("vault: CredReadW: %w", callErr)
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(cred)))
	if cred == nil {
		return nil, fmt.Errorf("vault: CredReadW returned no credential")
	}
	// Wipe the buffer the API allocated before it is freed; the returned
	// copy is the caller's to wipe.
	blob := append([]byte(nil), unsafe.Slice(cred.CredentialBlob, cred.CredentialBlobSize)...)
	Wipe(unsafe.Slice(cred.CredentialBlob, cred.CredentialBlobSize))
	return blob, nil
}

func (b *windowsBackend) delete(ctx context.Context, account string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := b.target(account)
	if err != nil {
		return fmt.Errorf("vault: credential target: %w", err)
	}
	ok, _, callErr := procCredDeleteW.Call(uintptr(unsafe.Pointer(target)), credentialTypeGeneric, 0)
	if ok == 0 {
		if isNotFound(callErr) {
			return ErrNotFound
		}
		return fmt.Errorf("vault: CredDeleteW: %w", callErr)
	}
	return nil
}

// list enumerates every credential whose target name starts with
// <service>/, as produced by put.
func (b *windowsBackend) list(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	filter, err := windows.UTF16PtrFromString(b.service + "/*")
	if err != nil {
		return nil, fmt.Errorf("vault: credential filter: %w", err)
	}
	var (
		count uint32
		creds **credential
	)
	ok, _, callErr := procCredEnumerateW.Call(uintptr(unsafe.Pointer(filter)), 0, uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&creds)))
	if ok == 0 {
		if isNotFound(callErr) {
			return nil, nil // no credential matches the filter
		}
		return nil, fmt.Errorf("vault: CredEnumerateW: %w", callErr)
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(creds)))
	accounts := make([]string, 0, count)
	for _, cred := range unsafe.Slice(creds, count) {
		if cred == nil {
			continue
		}
		if account, found := strings.CutPrefix(windows.UTF16PtrToString(cred.TargetName), b.service+"/"); found {
			accounts = append(accounts, account)
		}
	}
	return accounts, nil
}

// newSystemBackend returns the Credential Manager backend on Windows.
func newSystemBackend(service string) keychainBackend {
	return &windowsBackend{service: service}
}
