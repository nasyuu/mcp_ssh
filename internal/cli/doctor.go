package cli

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"mssh/internal/doctor"
	"mssh/internal/errcode"
)

func newDoctorCmd(g *globalFlags, stdout io.Writer) *cobra.Command {
	var remote bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check protocol, permissions, tools, credentials and login paths",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := validateOutput(g.output); err != nil {
				return err
			}
			snap, err := g.load(cmd)
			if err != nil {
				return err
			}
			cl, err := doctorClient(g)
			if err != nil {
				return err
			}
			defer func() { _ = cl.Close() }()
			report := doctor.Run(cmd.Context(), doctor.Options{
				Backend:     cl,
				Config:      snap.Config,
				Preset:      "full",
				Version:     Version,
				RemoteProbe: remote,
				Timeout:     timeout,
			})
			if g.output == "json" {
				if err := writeJSON(stdout, report); err != nil {
					return err
				}
			} else {
				for _, c := range report.Checks {
					if _, err := fmt.Fprintf(stdout, "%-12s %-7s %s\n", c.ID, c.Status, c.Detail); err != nil {
						return err
					}
				}
			}
			if !report.OK {
				failed := 0
				for _, c := range report.Checks {
					if c.Status == doctor.StatusFail {
						failed++
					}
				}
				return errcode.New(errcode.CodeUnavailable, fmt.Sprintf("doctor found %d failing check(s)", failed))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&remote, "remote-probe", false, "also open a TCP connection to each configured host (explicit opt-in)")
	cmd.Flags().DurationVar(&timeout, "timeout", 3*time.Second, "timeout for each remote probe")
	return cmd
}
