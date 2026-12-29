package cli

import (
	"bytes"
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/vault"
)

func (e *env) credentialChange(op string) *cobra.Command {
	var ref vault.Ref
	var kind string
	cmd := &cobra.Command{Use: op + " NAME", Short: op + " a bound credential from an interactive terminal", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		ref.Name = args[0]
		ref.Kind = vault.Kind(kind)
		p := cred.ChangeRequest{Ref: ref}
		defer func() { p.Wipe() }()
		if !p.ValidBinding() {
			return errcode.New(errcode.CodeInvalidArgument, "provide --target, --user, a valid --kind and --stage ssh, su or sudo")
		}
		if err := cred.RequireTerminal(e.stdin); err != nil {
			return err
		}
		client, closeFn, err := e.rawClient()
		if err != nil {
			return err
		}
		defer closeFn()
		backend, err := credentialBackend(cmd.Context(), client)
		if err != nil {
			return err
		}
		if backend == "file" {
			p.Passphrase, err = cred.ReadSecret(e.stdin, e.stderr, "Vault passphrase: ", true)
			if err != nil {
				return err
			}
		}
		if op == "delete" {
			prompt := fmt.Sprintf("\nDelete %q (%q) for %q@%q stage %q if unreferenced? Type DELETE: ", ref.Name, kind, ref.User, ref.Target, ref.Stage)
			answer, readErr := cred.ReadSecret(e.stdin, e.stderr, prompt, true)
			defer cred.Wipe(answer)
			if readErr != nil {
				return readErr
			}
			if !bytes.Equal(answer, []byte("DELETE")) {
				return errcode.New(errcode.CodeInvalidArgument, "deletion cancelled")
			}
			p.Confirm = true
		} else if p.Secret, err = e.readCredential(kind); err != nil {
			return err
		}
		return client.Call(cmd.Context(), "credential."+op, p, nil)
	}}
	f := cmd.Flags()
	f.StringVar(&ref.Target, "target", "", "registered host")
	f.StringVar(&ref.User, "user", "", "bound user")
	f.StringVar(&ref.Stage, "stage", "ssh", "ssh, su or sudo")
	f.StringVar(&kind, "kind", "password", "password, private_key, key_passphrase, token or keyboard_interactive")
	return cmd
}

// credentialBackend asks the daemon which store backs credential changes.
// The system keychain needs no vault passphrase; the file vault does. A
// daemon that predates the route only supports the file vault, so the
// lookup falls back to "file" for METHOD_NOT_FOUND (mapped to UNAVAILABLE).
func credentialBackend(ctx context.Context, client rawCaller) (string, error) {
	var info struct {
		Backend string `json:"backend"`
	}
	if err := client.Call(ctx, "credential.backend", nil, &info); err != nil {
		if errcode.Code(err) == errcode.CodeUnavailable {
			return "file", nil
		}
		return "", err
	}
	switch info.Backend {
	case "file", "system":
		return info.Backend, nil
	default:
		return "", errcode.New(errcode.CodeUnavailable, "daemon reported an unknown credential backend")
	}
}

func (e *env) readCredential(kind string) ([]byte, error) {
	if kind != string(vault.KindPrivateKey) {
		return cred.ReadSecret(e.stdin, e.stderr, "\nNew secret: ", true)
	}
	key := make([]byte, 0, 65536)
	for len(key) < 65536 {
		line, err := cred.ReadSecret(e.stdin, e.stderr, "\nPEM line: ", true)
		if err != nil {
			cred.Wipe(key)
			return nil, err
		}
		if len(line)+len(key)+1 > cap(key) {
			cred.Wipe(line)
			break
		}
		done := bytes.HasPrefix(line, []byte("-----END "))
		key = append(key, line...)
		key = append(key, '\n')
		cred.Wipe(line)
		if done && len(key) <= 65536 {
			return key, nil
		}
	}
	cred.Wipe(key)
	return nil, errcode.New(errcode.CodeInvalidArgument, "private key exceeds 64 KiB")
}
