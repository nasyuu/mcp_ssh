package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// newCompletionCmd writes shell completion scripts. Host, session, credential
// and target candidates are produced by the __complete mechanism using the
// same backend and permission checks as the commands themselves.
func (e *env) newCompletionCmd(root *cobra.Command) *cobra.Command {
	return &cobra.Command{
		Use:       "completion <shell>",
		Short:     "Print a completion script for zsh, bash, fish or powershell",
		ValidArgs: []string{"zsh", "bash", "fish", "powershell"},
		Args:      cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch args[0] {
			case "zsh":
				return root.GenZshCompletion(e.stdout)
			case "bash":
				return root.GenBashCompletionV2(e.stdout, true)
			case "fish":
				return root.GenFishCompletion(e.stdout, true)
			case "powershell":
				return root.GenPowerShellCompletionWithDesc(e.stdout)
			default:
				return errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("unsupported shell %q", args[0]))
			}
		},
	}
}

func (e *env) completeHosts(_ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	b, closeFn, err := e.backendFor()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	defer closeFn()
	hosts, err := b.HostList(context.Background())
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	aliases := e.configuredAliases()
	var out []string
	seen := map[string]bool{}
	for _, h := range hosts {
		desc := h.Address
		if h.User != "" {
			desc = h.User + "@" + h.Address
		}
		if toComplete == "" || hasPrefix(h.Name, toComplete) {
			out = append(out, h.Name+"\t"+desc)
			seen[h.Name] = true
		}
		for _, a := range aliases[h.Name] {
			if seen[a] {
				continue
			}
			if toComplete == "" || hasPrefix(a, toComplete) {
				out = append(out, a+"\t"+desc+" (alias)")
				seen[a] = true
			}
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// configuredAliases maps host names to their configured aliases. Only hosts
// already returned by the backend are offered as completion candidates.
func (e *env) configuredAliases() map[string][]string {
	l := config.NewLoader(config.LoaderOptions{DataDir: config.DataDir(e.g.dataDir), Env: environ(), Set: e.g.sets})
	snap, err := l.Load(context.Background())
	if err != nil {
		return nil
	}
	out := map[string][]string{}
	for _, h := range snap.Config.Hosts {
		out[h.Name] = append([]string(nil), h.Aliases...)
	}
	return out
}

// completeUsers offers the configured primary and allowed users of the target
// host for the --user flag.
func (e *env) completeUsers(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) == 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	l := config.NewLoader(config.LoaderOptions{DataDir: config.DataDir(e.g.dataDir), Env: environ(), Set: e.g.sets})
	snap, err := l.Load(context.Background())
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	target := args[0]
	var out []string
	for _, h := range snap.Config.Hosts {
		match := h.Name == target
		for _, a := range h.Aliases {
			if a == target {
				match = true
			}
		}
		if !match {
			continue
		}
		users := append([]string{}, h.AllowedUsers...)
		if h.User != "" {
			users = append(users, h.User)
		}
		for _, u := range users {
			if toComplete == "" || hasPrefix(u, toComplete) {
				out = append(out, u)
			}
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

// registerUserCompletion wires --user completion for commands that carry the
// shared target flags.
func (e *env) registerUserCompletion(cmd *cobra.Command) {
	_ = cmd.RegisterFlagCompletionFunc("user", e.completeUsers)
}

func (e *env) completeSessionArg(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	return e.completeSessions(args, toComplete)
}

func (e *env) completeSessions(_ []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	b, closeFn, err := e.backendFor()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	defer closeFn()
	list, err := b.SessionList(context.Background(), wire.SessionFilter{})
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []string
	for _, s := range list {
		if toComplete == "" || hasPrefix(s.ID, toComplete) {
			out = append(out, s.ID+"\t"+s.Status+" "+s.Host)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func hasPrefix(s, prefix string) bool {
	if len(prefix) == 0 {
		return true
	}
	return len(s) >= len(prefix) && s[:len(prefix)] == prefix
}
