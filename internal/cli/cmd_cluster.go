package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

func (e *env) clusterCall(ctx context.Context, req wire.ClusterRequest) (*wire.ClusterResponse, error) {
	var res *wire.ClusterResponse
	err := e.withBackend(func(b wire.Backend) error {
		var err error
		res, err = b.ClusterExecute(ctx, req)
		return err
	})
	return res, err
}

// clusterTarget holds the flags every cluster command shares.
type clusterTarget struct {
	host, kubeconfig, kctx, namespace, approval string
}

func (t *clusterTarget) apply(req *wire.ClusterRequest) {
	req.Host, req.Kubeconfig, req.Context, req.Namespace, req.ApprovalID = t.host, t.kubeconfig, t.kctx, t.namespace, t.approval
}

func (e *env) printCluster(_ *cobra.Command, res *wire.ClusterResponse) error {
	if isTextOutput(e.g.output) {
		switch {
		case res.Text != "":
			_, _ = fmt.Fprintln(e.stdout, strings.TrimRight(res.Text, "\n"))
			return nil
		case res.Logs != "":
			_, _ = fmt.Fprint(e.stdout, res.Logs)
			return nil
		}
	}
	return e.render(res)
}

func (e *env) newK8sCmd() *cobra.Command {
	k := &cobra.Command{Use: "k8s", Aliases: []string{"kubectl"}, Short: "Kubernetes operations through kubectl"}
	t := &clusterTarget{}
	k.PersistentFlags().StringVar(&t.host, "host", "", "host running kubectl")
	k.PersistentFlags().StringVar(&t.kubeconfig, "kubeconfig", "", "kubeconfig path")
	k.PersistentFlags().StringVar(&t.kctx, "context", "", "kube context")
	k.PersistentFlags().StringVar(&t.namespace, "namespace", "", "namespace")
	k.PersistentFlags().StringVar(&t.approval, "approval", "", "approval id")

	simple := func(use, action string) *cobra.Command {
		return &cobra.Command{Use: use, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
			req := wire.ClusterRequest{Action: action}
			t.apply(&req)
			res, err := e.clusterCall(cmd.Context(), req)
			if err != nil {
				return err
			}
			return e.render(res)
		}}
	}
	k.AddCommand(simple("probe", "probe"))
	ctxC := simple("contexts", "contexts")
	ctxC.RunE = func(cmd *cobra.Command, _ []string) error {
		req := wire.ClusterRequest{Action: "contexts"}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res.Contexts)
	}
	k.AddCommand(ctxC)
	nsC := simple("namespaces", "namespaces")
	nsC.RunE = func(cmd *cobra.Command, _ []string) error {
		req := wire.ClusterRequest{Action: "namespaces"}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res.Namespaces)
	}
	k.AddCommand(nsC)

	var selector, fieldSelector, contToken string
	var allNamespaces bool
	var limit int
	get := &cobra.Command{Use: "get <kind> [name...]", Short: "List or get resources", Args: cobra.MinimumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		req := wire.ClusterRequest{Action: "get", ResourceKind: args[0], Selector: selector, FieldSelector: fieldSelector, AllNamespaces: allNamespaces, Limit: limit, Continue: contToken}
		if len(args) > 1 {
			req.ResourceName = args[1]
		}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		if isTextOutput(e.g.output) && res.List != nil {
			return e.render(res.List.Items)
		}
		return e.printCluster(cmd, res)
	}}
	get.Flags().StringVar(&selector, "selector", "", "label selector")
	get.Flags().StringVar(&fieldSelector, "field-selector", "", "field selector")
	get.Flags().BoolVar(&allNamespaces, "all-namespaces", false, "all namespaces")
	get.Flags().IntVar(&limit, "limit", 0, "maximum items per page")
	get.Flags().StringVar(&contToken, "continue", "", "pagination continue token")
	k.AddCommand(get)

	desc := &cobra.Command{Use: "describe <kind> <name>", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		req := wire.ClusterRequest{Action: "describe", ResourceKind: args[0], ResourceName: args[1]}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.printCluster(cmd, res)
	}}
	k.AddCommand(desc)

	events := &cobra.Command{Use: "events", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		req := wire.ClusterRequest{Action: "events", FieldSelector: fieldSelector, AllNamespaces: allNamespaces}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res.List)
	}}
	events.Flags().StringVar(&fieldSelector, "field-selector", "", "field selector")
	events.Flags().BoolVar(&allNamespaces, "all-namespaces", false, "all namespaces")
	k.AddCommand(events)

	var container, since, execUser string
	var previous, timestamps, noShell bool
	var tail int64
	var maxBytes int64
	logs := &cobra.Command{Use: "logs <pod>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		req := wire.ClusterRequest{Action: "logs", Pod: args[0], Container: container, Previous: previous, Since: since, Tail: tail, Timestamps: timestamps, MaxBytes: maxBytes}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		if isTextOutput(e.g.output) {
			_, _ = fmt.Fprint(e.stdout, res.Logs)
			return nil
		}
		return e.render(res)
	}}
	logs.Flags().StringVar(&container, "container", "", "container name")
	logs.Flags().BoolVar(&previous, "previous", false, "previous instance")
	logs.Flags().StringVar(&since, "since", "", "since duration or time")
	logs.Flags().Int64Var(&tail, "tail", 0, "tail lines")
	logs.Flags().BoolVar(&timestamps, "timestamps", false, "include timestamps")
	logs.Flags().Int64Var(&maxBytes, "max-bytes", 0, "max bytes")
	k.AddCommand(logs)

	execC := &cobra.Command{Use: "exec <pod> -- <command...>", Args: cobra.MinimumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		req := wire.ClusterRequest{Action: "exec", Pod: args[0], Container: container, Command: args[1:], NoShell: noShell, ExecUser: execUser}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		if isTextOutput(e.g.output) && res.Exec != nil {
			_, _ = fmt.Fprint(e.stdout, res.Exec.Stdout)
			_, _ = fmt.Fprint(e.stderr, res.Exec.Stderr)
			return nil
		}
		return e.render(res.Exec)
	}}
	execC.Flags().StringVar(&container, "container", "", "container name")
	execC.Flags().BoolVar(&noShell, "no-shell", false, "run argv directly without a shell")
	execC.Flags().StringVar(&execUser, "user", "", "exec user")
	k.AddCommand(execC)

	var manifestFile, dryRun, fieldManager string
	var serverSide, force bool
	apply := &cobra.Command{Use: "apply -f <file|manifest>", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		manifests, err := readClusterInput(manifestFile, cmd.InOrStdin())
		if err != nil {
			return err
		}
		req := wire.ClusterRequest{Action: "apply", Manifests: manifests, DryRun: dryRun, ServerSide: serverSide, Force: force, FieldManager: fieldManager}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res)
	}}
	apply.Flags().StringVarP(&manifestFile, "file", "f", "", "manifest file or inline YAML")
	apply.Flags().StringVar(&dryRun, "dry-run", "", "dry-run mode")
	apply.Flags().BoolVar(&serverSide, "server-side", false, "server-side apply")
	apply.Flags().BoolVar(&force, "force", false, "force apply")
	apply.Flags().StringVar(&fieldManager, "field-manager", "", "field manager")
	k.AddCommand(apply)

	var cascade string
	var grace int64
	del := &cobra.Command{Use: "delete <kind> <name>", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		req := wire.ClusterRequest{Action: "delete", ResourceKind: args[0], ResourceName: args[1], Force: force, Cascade: cascade}
		if cmd.Flags().Changed("grace-period") {
			req.GracePeriod = &grace
		}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res)
	}}
	del.Flags().BoolVar(&force, "force", false, "force delete")
	del.Flags().StringVar(&cascade, "cascade", "", "cascade policy")
	del.Flags().Int64Var(&grace, "grace-period", 0, "grace period seconds")
	k.AddCommand(del)

	var replicas int
	scale := &cobra.Command{Use: "scale <kind> <name>", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		if !cmd.Flags().Changed("replicas") {
			return errcode.New(errcode.CodeInvalidArgument, "--replicas is required")
		}
		req := wire.ClusterRequest{Action: "scale", ResourceKind: args[0], ResourceName: args[1], Replicas: &replicas}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res)
	}}
	scale.Flags().IntVar(&replicas, "replicas", 0, "desired replicas")
	k.AddCommand(scale)

	var patchBody, patchType string
	patch := &cobra.Command{Use: "patch <kind> <name>", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		req := wire.ClusterRequest{Action: "patch", ResourceKind: args[0], ResourceName: args[1], Patch: patchBody, PatchType: patchType}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res)
	}}
	patch.Flags().StringVar(&patchBody, "patch", "", "patch body")
	patch.Flags().StringVar(&patchType, "type", "strategic", "patch type")
	k.AddCommand(patch)

	var revision int64
	rollout := &cobra.Command{Use: "rollout <status|history|undo|restart> <kind> <name>", Args: cobra.ExactArgs(3), RunE: func(cmd *cobra.Command, args []string) error {
		action := map[string]string{"status": "rollout.status", "history": "rollout.history", "undo": "rollout.undo", "restart": "restart"}[args[0]]
		if action == "" {
			return errcode.New(errcode.CodeInvalidArgument, "unsupported rollout action "+args[0])
		}
		req := wire.ClusterRequest{Action: action, ResourceKind: args[1], ResourceName: args[2], Revision: revision}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.printCluster(cmd, res)
	}}
	rollout.Flags().Int64Var(&revision, "to-revision", 0, "revision to roll back to")
	k.AddCommand(rollout)

	var inspectPod, traceService, traceIngress string
	diagnose := &cobra.Command{Use: "diagnose <pod>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		req := wire.ClusterRequest{Action: "diagnose", Pod: args[0]}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res)
	}}
	k.AddCommand(diagnose)
	_ = inspectPod
	inspect := &cobra.Command{Use: "inspect <pod|workload>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		req := wire.ClusterRequest{Action: "inspect", Pod: args[0], ResourceKind: "pod", ResourceName: args[0]}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res)
	}}
	k.AddCommand(inspect)
	trace := &cobra.Command{Use: "trace <service>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		req := wire.ClusterRequest{Action: "trace", Service: args[0], Ingress: traceIngress}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res)
	}}
	trace.Flags().StringVar(&traceIngress, "ingress", "", "ingress to trace")
	k.AddCommand(trace)
	_ = traceService

	cm := &cobra.Command{Use: "configmap", Short: "ConfigMap operations"}
	cmGet := &cobra.Command{Use: "get <name>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		req := wire.ClusterRequest{Action: "configmap.get", ResourceKind: "configmap", ResourceName: args[0]}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res)
	}}
	cm.AddCommand(cmGet)
	cm.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		req := wire.ClusterRequest{Action: "configmap.list", ResourceKind: "configmap"}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res)
	}})
	var cmCompare string
	cmCmp := &cobra.Command{Use: "compare <name>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		req := wire.ClusterRequest{Action: "configmap.compare", ResourceKind: "configmap", ResourceName: args[0], CompareTo: cmCompare}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res)
	}}
	cmCmp.Flags().StringVar(&cmCompare, "compare-to", "", "compare target")
	cm.AddCommand(cmCmp)
	k.AddCommand(cm)

	k.AddCommand(&cobra.Command{Use: "secret-metadata", Short: "List secret metadata (never values)", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		req := wire.ClusterRequest{Action: "secret.metadata"}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res)
	}})
	return k
}

func (e *env) newHelmCmd() *cobra.Command {
	h := &cobra.Command{Use: "helm", Short: "Helm release operations"}
	t := &clusterTarget{}
	h.PersistentFlags().StringVar(&t.host, "host", "", "host running helm")
	h.PersistentFlags().StringVar(&t.kubeconfig, "kubeconfig", "", "kubeconfig path")
	h.PersistentFlags().StringVar(&t.kctx, "context", "", "kube context")
	h.PersistentFlags().StringVar(&t.namespace, "namespace", "", "namespace")
	h.PersistentFlags().StringVar(&t.approval, "approval", "", "approval id")
	h.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		req := wire.ClusterRequest{Action: "helm.list"}
		t.apply(&req)
		res, err := e.clusterCall(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res)
	}})
	for _, act := range []struct{ name, action string }{{"status", "helm.status"}, {"history", "helm.history"}, {"values", "helm.values"}} {
		a := act
		var allValues bool
		cmd := &cobra.Command{Use: a.name + " <release>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			req := wire.ClusterRequest{Action: a.action, Release: args[0], AllValues: allValues}
			t.apply(&req)
			res, err := e.clusterCall(cmd.Context(), req)
			if err != nil {
				return err
			}
			return e.render(res)
		}}
		if a.name == "values" {
			cmd.Flags().BoolVar(&allValues, "all", false, "show computed values too")
		}
		h.AddCommand(cmd)
	}
	mk := func(use, action string, needChart bool) *cobra.Command {
		var chartFlag, values, chartVersion, release string
		var revision int64
		var createNS, wait, atomic, keepHistory bool
		cmd := &cobra.Command{Use: use, RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && release == "" {
				release = args[0]
			}
			chart := chartFlag
			if len(args) > 1 && chart == "" {
				chart = args[1]
			}
			vals, err := readClusterInput(values, cmd.InOrStdin())
			if err != nil {
				return err
			}
			req := wire.ClusterRequest{Action: action, Release: release, Chart: chart, Values: vals, ChartVersion: chartVersion, CreateNamespace: createNS, Wait: wait, Atomic: atomic, KeepHistory: keepHistory}
			if action == "helm.rollback" && revision > 0 {
				req.Revision = revision
			}
			t.apply(&req)
			res, err := e.clusterCall(cmd.Context(), req)
			if err != nil {
				return err
			}
			return e.printCluster(cmd, res)
		}}
		cmd.Flags().StringVar(&chartFlag, "chart", "", "chart reference or path")
		cmd.Flags().StringVar(&release, "release", "", "release name")
		cmd.Flags().StringVar(&values, "values", "", "values file")
		cmd.Flags().StringVar(&chartVersion, "version", "", "chart version")
		cmd.Flags().BoolVar(&createNS, "create-namespace", false, "create namespace")
		cmd.Flags().BoolVar(&wait, "wait", false, "wait for readiness")
		cmd.Flags().BoolVar(&atomic, "atomic", false, "roll back atomically on failure")
		cmd.Flags().BoolVar(&keepHistory, "keep-history", false, "keep history")
		if action == "helm.rollback" {
			cmd.Flags().Int64Var(&revision, "to-revision", 0, "revision")
		}
		_ = needChart
		return cmd
	}
	h.AddCommand(mk("install [release] [chart]", "helm.install", true))
	h.AddCommand(mk("upgrade [release] [chart]", "helm.upgrade", true))
	h.AddCommand(mk("template [release] [chart]", "helm.template", true))
	h.AddCommand(mk("rollback <release>", "helm.rollback", false))
	h.AddCommand(mk("uninstall <release>", "helm.uninstall", false))
	return h
}

func (e *env) newKustomizeCmd() *cobra.Command {
	k := &cobra.Command{Use: "kustomize", Short: "Kustomize build, diff and apply"}
	t := &clusterTarget{}
	k.PersistentFlags().StringVar(&t.host, "host", "", "host running kubectl/kustomize")
	k.PersistentFlags().StringVar(&t.kubeconfig, "kubeconfig", "", "kubeconfig path")
	k.PersistentFlags().StringVar(&t.kctx, "context", "", "kube context")
	k.PersistentFlags().StringVar(&t.namespace, "namespace", "", "namespace")
	k.PersistentFlags().StringVar(&t.approval, "approval", "", "approval id")
	for _, act := range []string{"build", "diff", "apply"} {
		a := act
		cmd := &cobra.Command{Use: a + " <dir>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			req := wire.ClusterRequest{Action: "kustomize." + a, Dir: args[0]}
			t.apply(&req)
			res, err := e.clusterCall(cmd.Context(), req)
			if err != nil {
				return err
			}
			if isTextOutput(e.g.output) && res.Text != "" {
				_, _ = fmt.Fprintln(e.stdout, strings.TrimRight(res.Text, "\n"))
				return nil
			}
			return e.render(res)
		}}
		k.AddCommand(cmd)
	}
	return k
}

func (e *env) newTunnelCmd() *cobra.Command {
	c := &cobra.Command{Use: "tunnel", Short: "Manage local, remote and socks5 port forwards"}
	list := &cobra.Command{Use: "list", Aliases: []string{"status"}, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		var res *wire.ForwardResponse
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			res, err = b.ForwardExecute(cmd.Context(), wire.ForwardRequest{Action: "list"})
			return err
		}); err != nil {
			return err
		}
		return e.render(res.Tunnels)
	}}
	c.AddCommand(list)
	var mode, host, namespace, kubeconfig, kctx, pod, service, target, listen, localTarget, remoteListen, approval string
	var port, ttl int
	open := &cobra.Command{Use: "open", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		req := wire.ForwardRequest{Action: "open", Mode: mode, Host: host, Namespace: namespace, Kubeconfig: kubeconfig, Context: kctx, Pod: pod, Service: service, Target: target, Listen: listen, LocalTarget: localTarget, RemoteListen: remoteListen, Port: port, TTLSeconds: ttl, ApprovalID: approval}
		var res *wire.ForwardResponse
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			res, err = b.ForwardExecute(cmd.Context(), req)
			return err
		}); err != nil {
			return err
		}
		return e.render(res.Tunnel)
	}}
	of := open.Flags()
	of.StringVar(&mode, "mode", "local", "tunnel mode: local, remote, socks5")
	of.StringVar(&host, "host", "", "SSH host")
	of.StringVar(&namespace, "namespace", "", "Kubernetes namespace")
	of.StringVar(&kubeconfig, "kubeconfig", "", "kubeconfig path")
	of.StringVar(&kctx, "context", "", "Kubernetes context")
	of.StringVar(&pod, "pod", "", "target pod")
	of.StringVar(&service, "service", "", "target service")
	of.StringVar(&target, "target", "", "forward target host:port")
	of.StringVar(&listen, "listen", "", "local listen address")
	of.StringVar(&localTarget, "local-target", "", "local target")
	of.StringVar(&remoteListen, "remote-listen", "", "remote listen address")
	of.IntVar(&port, "port", 0, "target port")
	of.IntVar(&ttl, "ttl", 0, "time to live in seconds")
	of.StringVar(&approval, "approval", "", "approval id")
	c.AddCommand(open)
	c.AddCommand(&cobra.Command{Use: "close <id>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		var res *wire.ForwardResponse
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			res, err = b.ForwardExecute(cmd.Context(), wire.ForwardRequest{Action: "close", ID: args[0]})
			return err
		}); err != nil {
			return err
		}
		return e.render(res)
	}})
	return c
}

// readClusterInput loads inline YAML/values, stdin ("-"), or an existing local
// file path so `mssh k8s apply -f file.yaml` and `mssh helm --values vals.yaml`
// send file contents instead of a literal filename string (Q113-1).
func readClusterInput(spec string, stdin io.Reader) (string, error) {
	if spec == "" {
		return "", nil
	}
	if spec == "-" {
		b, err := io.ReadAll(io.LimitReader(stdin, 4<<20))
		if err != nil {
			return "", errcode.Wrap(errcode.CodeInvalidArgument, "read stdin", err)
		}
		return string(b), nil
	}
	if !strings.ContainsAny(spec, "\n\r") {
		if info, err := os.Stat(spec); err == nil && !info.IsDir() {
			if info.Size() > 4<<20 {
				return "", errcode.New(errcode.CodeInvalidArgument, "input file exceeds 4 MiB limit")
			}
			b, err := os.ReadFile(spec)
			if err != nil {
				return "", errcode.Wrap(errcode.CodeInvalidArgument, "read input file", err)
			}
			return string(b), nil
		}
	}
	return spec, nil
}
