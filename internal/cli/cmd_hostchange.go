package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// hostChangeColumns is the default table view of a host change preview.
var hostChangeColumns = []string{"kind", "revision", "hash", "approval_id", "added", "updated", "unchanged", "deleted", "applied"}

const maxHostChangeFileBytes = 1 << 20

// hostChangeCmds adds preview/apply entries for the managed host catalog
// (Q7–Q9, Q10, Q150). Each command previews by default and applies only when
// given the approval id returned by the preview.
func (e *env) hostChangeCmds() []*cobra.Command {
	return []*cobra.Command{
		e.hostChangeFileCmd("import", "Preview or apply an import of hosts from a YAML hosts file", "import"),
		e.hostChangeFileCmd("add", "Preview or apply adding one host from a YAML file", "add"),
		e.hostChangeFileCmd("update", "Preview or apply updating one managed host from a YAML file", "update"),
		e.hostChangeDeleteCmd(),
	}
}

func (e *env) hostChangeFileCmd(kind, short, use string) *cobra.Command {
	var approval string
	cmd := &cobra.Command{
		Use:   use + " <file>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			body, err := os.ReadFile(args[0])
			if err != nil {
				return errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("read host file: %v", err))
			}
			if len(body) > maxHostChangeFileBytes {
				return errcode.New(errcode.CodeInvalidArgument, "host file is too large")
			}
			req := wire.HostChangeRequest{Kind: kind, ApprovalID: approval}
			switch kind {
			case "import":
				var doc struct {
					Hosts []config.Host `yaml:"hosts"`
				}
				if err := decodeStrictHostYAML(body, &doc); err != nil {
					return errcode.New(errcode.CodeInvalidArgument, "invalid host import file: "+err.Error())
				}
				if len(doc.Hosts) == 0 {
					return errcode.New(errcode.CodeInvalidArgument, "host import file contains no hosts")
				}
				req.Hosts = doc.Hosts
			default:
				var host config.Host
				if err := decodeStrictHostYAML(body, &host); err != nil {
					return errcode.New(errcode.CodeInvalidArgument, "invalid host file: "+err.Error())
				}
				if host.Name == "" {
					return errcode.New(errcode.CodeInvalidArgument, "host file requires a name")
				}
				req.Host = &host
			}
			var out *wire.HostChangePreview
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				if approval != "" {
					out, err = b.HostChangeApply(cmd.Context(), req)
				} else {
					out, err = b.HostChangePreview(cmd.Context(), req)
				}
				return err
			}); err != nil {
				return err
			}
			return e.render(out, hostChangeColumns...)
		},
	}
	cmd.Flags().StringVar(&approval, "approval", "", "human approval id from the preview; applies the change instead of previewing")
	return cmd
}

func (e *env) hostChangeDeleteCmd() *cobra.Command {
	var approval string
	cmd := &cobra.Command{
		Use:   "delete <name>",
		Short: "Preview or apply deleting one managed host",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := wire.HostChangeRequest{Kind: "delete", Name: args[0], ApprovalID: approval}
			var out *wire.HostChangePreview
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				if approval != "" {
					out, err = b.HostChangeApply(cmd.Context(), req)
				} else {
					out, err = b.HostChangePreview(cmd.Context(), req)
				}
				return err
			}); err != nil {
				return err
			}
			return e.render(out, hostChangeColumns...)
		},
	}
	cmd.Flags().StringVar(&approval, "approval", "", "human approval id from the preview; applies the change instead of previewing")
	return cmd
}

// decodeStrictHostYAML rejects unknown fields and trailing documents so a
// typo or an extra host cannot be silently ignored.
func decodeStrictHostYAML(body []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(body))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		return err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		if err != nil {
			return err
		}
		return fmt.Errorf("host file must contain a single YAML document")
	}
	return nil
}
