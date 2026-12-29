//go:build windows

package vault

import (
	"context"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	credUI            = windows.NewLazySystemDLL("credui.dll")
	promptCredentials = credUI.NewProc("CredUIPromptForWindowsCredentialsW")
	unpackCredentials = credUI.NewProc("CredUnPackAuthenticationBufferW")
	logonUser         = modAdvapi32.NewProc("LogonUserW")
)

type credUIInfo struct {
	size             uint32
	parent           windows.Handle
	message, caption *uint16
	banner           windows.Handle
}

func newSystemOperatorVerifier() OperatorVerifier {
	return accountOperator{verify: verifyWindowsAccount}
}

func verifyWindowsAccount(ctx context.Context, action OperatorAction) (string, string, error) {
	if promptCredentials.Find() != nil || unpackCredentials.Find() != nil || logonUser.Find() != nil {
		return "", "", ErrOperatorUnavailable
	}
	self, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", "", ErrOperatorUnavailable
	}
	// Only action values validated by accountOperator reach the prompt.
	caption, _ := windows.UTF16PtrFromString("MSSH")
	message, _ := windows.UTF16PtrFromString("Confirm credential change (" + string(action) + ") with your Windows account password.")
	info := credUIInfo{caption: caption, message: message}
	info.size = uint32(unsafe.Sizeof(info))
	var pkg, size uint32
	var blob *byte
	const securePrompt = 0x1000 // CREDUIWIN_SECURE_PROMPT, no save checkbox
	status, _, _ := promptCredentials.Call(uintptr(unsafe.Pointer(&info)), 0, uintptr(unsafe.Pointer(&pkg)), 0, 0,
		uintptr(unsafe.Pointer(&blob)), uintptr(unsafe.Pointer(&size)), 0, securePrompt)
	runtime.KeepAlive(info)
	if status == uintptr(windows.ERROR_CANCELLED) {
		return "", "", ErrOperatorCancelled
	}
	if status != 0 || blob == nil {
		return "", "", ErrOperatorUnavailable
	}
	defer func() {
		Wipe(unsafe.Slice(blob, size))
		windows.CoTaskMemFree(unsafe.Pointer(blob))
	}()
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	token, err := authenticateWindowsBlob(ctx, blob, size)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = token.Close() }()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", "", ErrOperatorFailed
	}
	return self.User.Sid.String(), user.User.Sid.String(), nil
}

func authenticateWindowsBlob(ctx context.Context, blob *byte, size uint32) (windows.Token, error) {
	// Bound all buffers. Unsupported providers and oversized input fail closed.
	var user, domain, password [1024]uint16
	defer func() {
		clear(password[:])
		runtime.KeepAlive(&password)
	}()
	nu, nd, np := uint32(len(user)), uint32(len(domain)), uint32(len(password))
	const protectedCredentials = 1
	ok, _, _ := unpackCredentials.Call(protectedCredentials, uintptr(unsafe.Pointer(blob)), uintptr(size),
		uintptr(unsafe.Pointer(&user[0])), uintptr(unsafe.Pointer(&nu)),
		uintptr(unsafe.Pointer(&domain[0])), uintptr(unsafe.Pointer(&nd)),
		uintptr(unsafe.Pointer(&password[0])), uintptr(unsafe.Pointer(&np)))
	if ok == 0 || user[0] == 0 || password[0] == 0 {
		return 0, ErrOperatorFailed
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	name, realm := windows.UTF16ToString(user[:]), windows.UTF16ToString(domain[:])
	if prefix, account, found := strings.Cut(name, `\`); found {
		if prefix == "" || account == "" || (realm != "" && !strings.EqualFold(prefix, realm)) {
			return 0, ErrOperatorFailed
		}
		name, realm = account, prefix
	}
	var realmPtr *uint16
	if !strings.Contains(name, "@") {
		if realm == "" {
			realm = "."
		}
		realmPtr, _ = windows.UTF16PtrFromString(realm)
	}
	namePtr, _ := windows.UTF16PtrFromString(name)
	var token windows.Token
	const interactiveLogon = 2
	ok, _, _ = logonUser.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(unsafe.Pointer(realmPtr)),
		uintptr(unsafe.Pointer(&password[0])), interactiveLogon, 0, uintptr(unsafe.Pointer(&token)))
	if ok == 0 {
		return 0, ErrOperatorFailed
	}
	return token, nil
}
