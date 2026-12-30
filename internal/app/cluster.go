package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mssh/internal/cluster"
	"mssh/internal/connect"
	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/filex"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

// Cluster is the Phase 10 facade for Kubernetes, Helm and Kustomize
// operations (Q92, Q108–Q117, Q120, Q121, Q204). Every call is authorised by
// policy, targets an explicit connection/kubeconfig/context/namespace and is
// redacted before results leave the process.
type Cluster struct {
	a *App
}

func newCluster(a *App) *Cluster { return &Cluster{a: a} }

// Cluster returns the application's cluster facade.
func (a *App) Cluster() *Cluster { return a.cluster }

func (c *Cluster) clientOf(ctx context.Context, client policy.ClientInfo) policy.ClientInfo {
	return c.a.Containers().clientOf(ctx, client)
}

// clusterRunner executes commands locally or on a remote host. For remote
// commands with stdin, the input is staged to a temporary file over SFTP so
// secrets never appear in a remote command line.
type clusterRunner struct {
	conn *connect.Connection
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (r clusterRunner) Run(ctx context.Context, argv []string, stdin []byte) ([]byte, []byte, int, error) {
	if r.conn == nil {
		return osRunner{}.Run(ctx, argv, stdin)
	}
	cmd := containerQuote(argv)
	var tmp string
	if len(stdin) > 0 {
		sclient, err := filex.OpenSFTP(r.conn.Conn.Client())
		if err != nil {
			return nil, nil, -1, errcode.Wrap(errcode.CodeCapabilityUnavailable, "sftp unavailable for stdin staging", err)
		}
		var rb [8]byte
		_, _ = rand.Read(rb[:])
		tmp = "/tmp/mssh-stdin-" + hex.EncodeToString(rb[:])
		f, err := sclient.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if err != nil {
			_ = sclient.Close()
			return nil, nil, -1, errcode.Wrap(errcode.CodeUnavailable, "cannot stage command input on target", err)
		}
		_ = f.Chmod(0o600)
		_, werr := f.Write(stdin)
		cerr := f.Close()
		_ = sclient.Close()
		if werr != nil || cerr != nil {
			_, _, _, _ = runRemoteArgv(ctx, r.conn, []string{"rm", "-f", "--", tmp})
			if werr == nil {
				werr = cerr
			}
			return nil, nil, -1, errcode.Wrap(errcode.CodeUnavailable, "cannot stage command input on target", werr)
		}
		defer func() { _, _, _, _ = runRemoteArgv(ctx, r.conn, []string{"rm", "-f", "--", tmp}) }()
		cmd = cmd + " < " + shellQuote(tmp)
	}
	return runRemoteCommand(ctx, r.conn, cmd)
}

// containerQuote delegates to the container package's argument quoting.
func containerQuote(argv []string) string { return container.Quote(argv) }

func runRemoteArgv(ctx context.Context, conn *connect.Connection, argv []string) ([]byte, []byte, int, error) {
	return runRemoteCommand(ctx, conn, containerQuote(argv))
}

func runRemoteCommand(ctx context.Context, conn *connect.Connection, cmd string) ([]byte, []byte, int, error) {
	res, err := conn.Exec(ctx, cmd, nil)
	if err != nil {
		return nil, nil, -1, err
	}
	exit := 0
	if res.ExitCode != nil {
		exit = *res.ExitCode
	} else if res.Signaled {
		exit = 128
	}
	return []byte(res.Stdout), []byte(res.Stderr), exit, nil
}

// openCluster authorises the action and returns a client with the runner and
// release function for the resolved target.
func (c *Cluster) openCluster(ctx context.Context, client policy.ClientInfo, req wire.ClusterRequest, action, resource, reason string) (*cluster.Client, cluster.Target, func(), error) {
	client = c.clientOf(ctx, client)
	hostName := strings.TrimSpace(req.Host)
	isLocal := hostName == "" || hostName == "local" || hostName == "localhost"
	resolved := "local"
	hi := policy.HostInfo{Name: "local"}
	if !isLocal {
		hosts := c.a.Hosts()
		if hosts == nil {
			return nil, cluster.Target{}, nil, clusterErr(errcode.CodeUnavailable, "services not ready")
		}
		res, err := hosts.Resolve(hostName, host.Call{})
		if err != nil {
			if errors.Is(err, host.ErrNotFound) {
				return nil, cluster.Target{}, nil, errcode.Wrap(errcode.CodeHostNotFound, "host not found", err)
			}
			return nil, cluster.Target{}, nil, errcode.Wrap(errcode.CodePermissionDenied, "host is not accessible", err)
		}
		resolved = res.Name
		hi = policy.HostInfo{Name: res.Name, Groups: res.Groups, Address: res.Address}
	}
	server := req.Kubeconfig
	if server == "" {
		server = req.Context
	}
	display := "cluster"
	if server != "" {
		display += ":" + server
	}
	if req.Namespace != "" {
		display += "/" + req.Namespace
	}
	display += "/" + resource
	detail := map[string]string{"host": resolved, "operation": req.Action}
	for _, k := range []string{"namespace", "context", "kind", "name", "workload_kind", "workload_name", "service", "pod", "ingress", "release"} {
		var v string
		switch k {
		case "namespace":
			v = req.Namespace
		case "context":
			v = req.Context
		case "kind":
			v = req.Kind
		case "name":
			v = req.Name
		case "workload_kind":
			v = req.WorkloadKind
		case "workload_name":
			v = req.WorkloadName
		case "service":
			v = req.Service
		case "pod":
			v = req.Pod
		case "ingress":
			v = req.Ingress
		case "release":
			v = req.Release
		}
		if v != "" {
			detail[k] = v
		}
	}
	if reason == "" {
		reason = detail["operation"]
	}
	_, err := c.a.Authorize(ctx, policy.Request{Action: action, Client: client, Host: hi, Resource: display},
		Subject{Action: action, Target: resolved + ":" + display, Detail: detail},
		AuthorizeOptions{ApprovalID: req.ApprovalID, Reason: reason})
	if err != nil {
		return nil, cluster.Target{}, nil, err
	}
	release := func() {}
	var runner container.Runner
	if isLocal {
		runner = clusterRunner{}
	} else {
		conn, derr := c.a.Connect().Dial(ctx, resolved, host.Call{}, client)
		if derr != nil {
			return nil, cluster.Target{}, nil, derr
		}
		runner = clusterRunner{conn: conn}
		release = func() { _ = conn.Release() }
	}
	target := cluster.Target{Host: resolved, Kubeconfig: req.Kubeconfig, Context: req.Context, Namespace: req.Namespace}
	return cluster.NewClient(runner), target, release, nil
}

// actionPolicy returns the policy action for a cluster action.
func clusterAction(action string) string {
	switch action {
	case "probe", "contexts", "namespaces", "get", "describe", "events", "logs", "pods",
		"watch", "wait", "rollout.status", "rollout.history", "diagnose", "inspect", "trace",
		"configmap.list", "configmap.get", "configmap.compare", "configmap.references", "configmap.history",
		"secret.metadata", "helm.list", "helm.status", "helm.values", "helm.history", "helm.template",
		"kustomize.build", "diff", "kustomize.diff":
		return policy.ActionK8sRead
	case "exec":
		return policy.ActionK8sExec
	case "helm.install", "helm.upgrade", "helm.uninstall", "helm.rollback":
		return policy.ActionDeploy
	default:
		return policy.ActionK8sWrite
	}
}

func (c *Cluster) redact(s string) string {
	if r := c.a.Redactor(); r != nil {
		return r.Text(s)
	}
	return s
}

// Execute runs one cluster action. It is the single entry point used by the
// daemon, MCP server and CLI.
func (c *Cluster) Execute(ctx context.Context, client policy.ClientInfo, req wire.ClusterRequest) (*wire.ClusterResponse, error) {
	action := strings.TrimSpace(req.Action)
	if action == "" {
		return nil, clusterErr(errcode.CodeInvalidArgument, "action is required")
	}
	res := &wire.ClusterResponse{}
	switch action {
	case "probe":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "probe", "probe")
		if err != nil {
			return nil, err
		}
		defer release()
		p := cl.Probe(ctx, t)
		// Probe errors are part of the result, not a failure: callers need
		// to distinguish "kubectl missing" from a failed request.
		res.Probe = &p
		return res, nil
	case "contexts":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "contexts", "list contexts")
		if err != nil {
			return nil, err
		}
		defer release()
		list, err := cl.Contexts(ctx, t)
		if err != nil {
			return nil, err
		}
		res.Contexts = list
		return res, nil
	case "namespaces":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "namespaces", "list namespaces")
		if err != nil {
			return nil, err
		}
		defer release()
		list, err := cl.Namespaces(ctx, t)
		if err != nil {
			return nil, err
		}
		res.Namespaces = list
		return res, nil
	case "get", "describe":
		if action == "get" && isSecretKind(req.Kind) {
			return nil, errcode.New(errcode.CodePermissionDenied, "reading Kubernetes Secret contents via get is denied by default; use secret.metadata")
		}
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), resourceLabel(req), action+" "+resourceLabel(req))
		if err != nil {
			return nil, err
		}
		defer release()
		ref := resourceRef(req)
		if action == "get" {
			list, err := cl.Get(ctx, t, ref)
			if err != nil {
				return nil, err
			}
			for i := range list.Items {
				if kind, _ := list.Items[i]["kind"].(string); isSecretKind(kind) {
					return nil, errcode.New(errcode.CodePermissionDenied, "reading Kubernetes Secret contents via get is denied by default; use secret.metadata")
				}
				list.Items[i] = c.redactMap(list.Items[i])
			}
			res.List = &list
			return res, nil
		}
		text, err := cl.Describe(ctx, t, ref)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "events":
		ref := resourceRef(req)
		ref.Kind = "events"
		if req.Kind != "" {
			ref.FieldSelector = "involvedObject.kind=" + req.Kind
			if req.Name != "" {
				ref.FieldSelector += ",involvedObject.name=" + req.Name
			}
		}
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "events", "list events")
		if err != nil {
			return nil, err
		}
		defer release()
		list, err := cl.Get(ctx, t, ref)
		if err != nil {
			return nil, err
		}
		res.List = &list
		return res, nil
	case "watch":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), resourceLabel(req), "watch "+resourceLabel(req))
		if err != nil {
			return nil, err
		}
		defer release()
		timeout := time.Duration(req.TimeoutSeconds) * time.Second
		if timeout <= 0 || timeout > 5*time.Minute {
			timeout = 30 * time.Second
		}
		limit := req.Limit
		if limit <= 0 || limit > 200 {
			limit = 50
		}
		var events []cluster.WatchEvent
		var watchErr error
		wctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		watchErr = cl.Watch(wctx, t, resourceRef(req), timeout, func(ev cluster.WatchEvent) error {
			events = append(events, ev)
			if len(events) >= limit {
				return errClusterWatchDone
			}
			return nil
		})
		if watchErr != nil && !errors.Is(watchErr, errClusterWatchDone) && !errors.Is(watchErr, context.DeadlineExceeded) {
			return nil, watchErr
		}
		res.Events = events
		return res, nil
	case "pods":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "pods", "resolve pods")
		if err != nil {
			return nil, err
		}
		defer release()
		pods, err := cl.ResolvePods(ctx, t, cluster.PodSelector{
			Namespace: req.Namespace, Pod: req.Pod, WorkloadKind: req.WorkloadKind, WorkloadName: req.WorkloadName,
			Service: req.Service, Selector: req.Selector, AllNamespaces: req.AllNamespaces,
		})
		if err != nil {
			return nil, err
		}
		res.Pods = pods
		return res, nil
	case "logs":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "logs", "read pod logs")
		if err != nil {
			return nil, err
		}
		defer release()
		return c.clusterLogs(ctx, cl, t, req, res)
	case "exec":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "exec/"+req.Pod, "exec in pod "+req.Pod)
		if err != nil {
			return nil, err
		}
		defer release()
		pod, err := c.singlePod(ctx, cl, t, req, req.Pod)
		if err != nil {
			return nil, err
		}
		if len(req.Command) == 0 {
			return nil, clusterErr(errcode.CodeInvalidArgument, "command is required")
		}
		opts := cluster.ExecOptions{Container: req.Container, User: req.ExecUser, Stdin: req.Stdin, NoShell: req.NoShell}
		out, err := cl.Exec(ctx, t, pod.Namespace, pod.Name, req.Command, opts)
		if err != nil {
			return nil, err
		}
		out.Stdout = c.redact(out.Stdout)
		out.Stderr = c.redact(out.Stderr)
		res.Exec = &out
		return res, nil
	case "diagnose":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "diagnose/"+req.Pod, "diagnose pod "+req.Pod)
		if err != nil {
			return nil, err
		}
		defer release()
		pod, err := c.singlePod(ctx, cl, t, req, req.Pod)
		if err != nil {
			return nil, err
		}
		diag, err := cl.DiagnosePod(ctx, t, pod.Namespace, pod.Name)
		if err != nil {
			return nil, err
		}
		redactDiagnosis(&diag, c.redact)
		res.Diagnosis = &diag
		return res, nil
	case "inspect":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "inspect/"+req.Namespace, "inspect namespace "+req.Namespace)
		if err != nil {
			return nil, err
		}
		defer release()
		inspection, err := cl.InspectNamespace(ctx, t, req.Namespace)
		if err != nil {
			return nil, err
		}
		for i := range inspection.Items {
			inspection.Items[i].Details = c.redact(inspection.Items[i].Details)
		}
		res.Inspection = &inspection
		return res, nil
	case "trace":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "trace/"+req.Ingress, "trace ingress "+req.Ingress)
		if err != nil {
			return nil, err
		}
		defer release()
		trace, err := cl.TraceIngress(ctx, t, req.Namespace, req.Ingress, req.Service)
		if err != nil {
			return nil, err
		}
		redactTrace(&trace, c.redact)
		res.Trace = &trace
		return res, nil
	case "configmap.list", "configmap.get", "configmap.edit", "configmap.compare", "configmap.references", "configmap.history", "configmap.rollback":
		return c.configmapAction(ctx, client, req, res)
	case "secret.metadata":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "secrets/"+req.Name, "list secret metadata")
		if err != nil {
			return nil, err
		}
		defer release()
		metas, err := cl.SecretMetadata(ctx, t, req.Namespace, req.Name)
		if err != nil {
			return nil, err
		}
		res.Secrets = metas
		return res, nil
	case "apply", "diff":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "manifests", action+" manifests")
		if err != nil {
			return nil, err
		}
		defer release()
		if strings.TrimSpace(req.Manifests) == "" {
			return nil, clusterErr(errcode.CodeInvalidArgument, "manifests are required")
		}
		opts := cluster.ApplyOptions{DryRun: req.DryRun, ServerSide: req.ServerSide, Force: req.Force, FieldManager: req.FieldManager}
		if action == "diff" {
			text, has, err := cl.Diff(ctx, t, []byte(req.Manifests), opts)
			if err != nil {
				return nil, err
			}
			res.Text, res.HasDiff = c.redact(text), has
			return res, nil
		}
		out, err := cl.Apply(ctx, t, []byte(req.Manifests), opts)
		if err != nil {
			return nil, err
		}
		// Refresh workload status after a real deployment.
		if req.DryRun == "" {
			if docs, perr := cluster.ParseDocuments([]byte(req.Manifests)); perr == nil {
				res.Checks = cl.CheckWorkloads(ctx, t, docs)
			}
		}
		res.Apply = &out
		res.Text = c.redact(out.Output)
		return res, nil
	case "patch":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), resourceLabel(req), "patch "+resourceLabel(req))
		if err != nil {
			return nil, err
		}
		defer release()
		text, err := cl.Patch(ctx, t, req.Namespace, req.Kind, req.Name, req.PatchType, []byte(req.Patch))
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "scale":
		if req.Replicas == nil || *req.Replicas < 0 {
			return nil, clusterErr(errcode.CodeInvalidArgument, "replicas is required and must be >= 0")
		}
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), resourceLabel(req), "scale "+resourceLabel(req))
		if err != nil {
			return nil, err
		}
		defer release()
		text, err := cl.Scale(ctx, t, req.Namespace, req.Kind, req.Name, *req.Replicas)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "restart":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), resourceLabel(req), "restart "+resourceLabel(req))
		if err != nil {
			return nil, err
		}
		defer release()
		text, err := cl.Restart(ctx, t, req.Namespace, req.Kind, req.Name)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "rollout.status":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), resourceLabel(req), "rollout status "+resourceLabel(req))
		if err != nil {
			return nil, err
		}
		defer release()
		text, err := cl.RolloutStatus(ctx, t, req.Namespace, req.Kind, req.Name, time.Duration(req.TimeoutSeconds)*time.Second)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "rollout.history":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), resourceLabel(req), "rollout history "+resourceLabel(req))
		if err != nil {
			return nil, err
		}
		defer release()
		text, err := cl.RolloutHistory(ctx, t, req.Namespace, req.Kind, req.Name, req.Revision)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "rollout.undo":
		if req.Revision < 0 {
			return nil, clusterErr(errcode.CodeInvalidArgument, "revision must be >= 0")
		}
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), resourceLabel(req), "rollout undo "+resourceLabel(req))
		if err != nil {
			return nil, err
		}
		defer release()
		text, err := cl.RolloutUndo(ctx, t, req.Namespace, req.Kind, req.Name, req.Revision)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "delete":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), resourceLabel(req), "delete "+resourceLabel(req))
		if err != nil {
			return nil, err
		}
		defer release()
		text, err := cl.Delete(ctx, t, req.Namespace, req.Kind, req.Name, cluster.DeleteOptions{
			Force: req.Force, GracePeriod: req.GracePeriod, Cascade: req.Cascade, All: req.All,
			Selector: req.Selector, DryRun: req.DryRun,
		})
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "wait":
		cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), resourceLabel(req), "wait "+resourceLabel(req))
		if err != nil {
			return nil, err
		}
		defer release()
		text, err := cl.Wait(ctx, t, req.Namespace, req.Kind, req.Name, req.Condition, time.Duration(req.TimeoutSeconds)*time.Second)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "helm.list", "helm.status", "helm.values", "helm.template", "helm.install", "helm.upgrade", "helm.uninstall", "helm.history", "helm.rollback":
		return c.helmAction(ctx, client, req, res)
	case "kustomize.build", "kustomize.apply", "kustomize.diff":
		return c.kustomizeAction(ctx, client, req, res)
	default:
		return nil, clusterErr(errcode.CodeInvalidArgument, "%s", "unknown cluster action "+action)
	}
}

var errClusterWatchDone = errors.New("watch limit reached")

func isSecretKind(kind string) bool {
	k := strings.ToLower(strings.TrimSpace(kind))
	if idx := strings.LastIndexByte(k, '/'); idx >= 0 {
		k = k[idx+1:]
	}
	return k == "secret" || k == "secrets"
}

func (c *Cluster) redactMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if looksSensitiveKey(k) {
			out[k] = "[REDACTED]"
			continue
		}
		out[k] = c.redactValue(v)
	}
	return out
}

func (c *Cluster) redactValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		return c.redactMap(tv)
	case []any:
		out := make([]any, len(tv))
		for i, x := range tv {
			out[i] = c.redactValue(x)
		}
		return out
	case string:
		return c.redact(tv)
	default:
		return v
	}
}

func looksSensitiveKey(k string) bool {
	lk := strings.ToLower(k)
	for _, needle := range []string{"token", "password", "passwd", "secret", "apikey", "api_key", "private_key", "authorization", "credential"} {
		if strings.Contains(lk, needle) {
			return true
		}
	}
	return false
}

func resourceLabel(req wire.ClusterRequest) string {
	parts := []string{}
	if req.Kind != "" {
		parts = append(parts, req.Kind)
	}
	if req.Name != "" {
		parts = append(parts, req.Name)
	}
	if req.WorkloadKind != "" {
		parts = append(parts, req.WorkloadKind+"/"+req.WorkloadName)
	}
	if req.Service != "" {
		parts = append(parts, "svc/"+req.Service)
	}
	if req.Pod != "" {
		parts = append(parts, "pod/"+req.Pod)
	}
	if len(parts) == 0 {
		return "resources"
	}
	return strings.Join(parts, "/")
}

func resourceRef(req wire.ClusterRequest) cluster.ResourceRef {
	kind := req.Kind
	if kind == "" {
		kind = req.ResourceKind
	}
	if kind == "" {
		if req.WorkloadKind != "" {
			kind, req.Name = req.WorkloadKind, req.WorkloadName
		} else if req.Service != "" {
			kind = "service"
		} else if req.Pod != "" {
			kind, req.Name = "pod", req.Pod
		}
	}
	name := req.Name
	if name == "" {
		name = req.ResourceName
	}
	ref := cluster.ResourceRef{Kind: kind, Name: name, AllNamespaces: req.AllNamespaces, Limit: req.Limit, Continue: req.Continue}
	if req.Selector != "" {
		ref.Selector = req.Selector
	}
	if req.FieldSelector != "" {
		ref.FieldSelector = req.FieldSelector
	}
	return ref
}

func (c *Cluster) singlePod(ctx context.Context, cl *cluster.Client, t cluster.Target, req wire.ClusterRequest, podName string) (cluster.PodRef, error) {
	if podName != "" && req.WorkloadKind == "" && req.WorkloadName == "" && req.Service == "" && req.Selector == "" {
		pods, err := cl.ResolvePods(ctx, t, cluster.PodSelector{Namespace: req.Namespace, Pod: podName})
		if err != nil {
			return cluster.PodRef{}, err
		}
		if len(pods) == 0 {
			return cluster.PodRef{}, clusterErr(errcode.CodeNotFound, "pod %q not found", podName)
		}
		return pods[0], nil
	}
	pods, err := cl.ResolvePods(ctx, t, cluster.PodSelector{
		Namespace: req.Namespace, Pod: podName, WorkloadKind: req.WorkloadKind, WorkloadName: req.WorkloadName,
		Service: req.Service, Selector: req.Selector,
	})
	if err != nil {
		return cluster.PodRef{}, err
	}
	return cluster.SinglePod(pods)
}

func (c *Cluster) clusterLogs(ctx context.Context, cl *cluster.Client, t cluster.Target, req wire.ClusterRequest, res *wire.ClusterResponse) (*wire.ClusterResponse, error) {
	opts := cluster.LogsOptions{Container: req.Container, Previous: req.Previous, Init: req.Init, AllContainers: req.AllContainers, Tail: req.Tail, Timestamps: req.Timestamps, Since: req.Since, MaxBytes: req.MaxBytes}
	// Single explicit pod with no workload selector: read directly.
	if req.Pod != "" && req.WorkloadKind == "" && req.WorkloadName == "" && req.Service == "" && req.Selector == "" {
		text, err := cl.Logs(ctx, t, req.Namespace, req.Pod, opts)
		if err != nil {
			return nil, err
		}
		res.Logs = c.redact(text)
		return res, nil
	}
	pods, err := cl.ResolvePods(ctx, t, cluster.PodSelector{
		Namespace: req.Namespace, Pod: req.Pod, WorkloadKind: req.WorkloadKind, WorkloadName: req.WorkloadName,
		Service: req.Service, Selector: req.Selector, AllNamespaces: req.AllNamespaces,
	})
	if err != nil {
		return nil, err
	}
	if len(pods) == 0 {
		return nil, clusterErr(errcode.CodeNotFound, "no pods matched")
	}
	results := cl.LogsForPods(ctx, t, pods, opts)
	for i := range results {
		results[i].Text = c.redact(results[i].Text)
		results[i].Error = c.redact(results[i].Error)
	}
	res.PodLogs = results
	if len(results) == 1 {
		res.Logs = results[0].Text
	}
	return res, nil
}

func (c *Cluster) helmAction(ctx context.Context, client policy.ClientInfo, req wire.ClusterRequest, res *wire.ClusterResponse) (*wire.ClusterResponse, error) {
	action := req.Action
	if action == "helm.template" && req.Release == "" {
		return nil, clusterErr(errcode.CodeInvalidArgument, "release is required")
	}
	if (action == "helm.install" || action == "helm.upgrade" || action == "helm.template") && req.Chart == "" {
		return nil, clusterErr(errcode.CodeInvalidArgument, "chart is required")
	}
	if (action == "helm.upgrade" || action == "helm.uninstall" || action == "helm.status" || action == "helm.values" || action == "helm.history" || action == "helm.rollback") && req.Release == "" {
		return nil, clusterErr(errcode.CodeInvalidArgument, "release is required")
	}
	cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "helm/"+req.Release, action)
	if err != nil {
		return nil, err
	}
	defer release()
	// openCluster builds a kubectl client; construct a helm client over the
	// same runner.
	runner := cl.CommandRunner()
	hc := cluster.NewHelmClient(runner)
	switch action {
	case "helm.list":
		releases, err := hc.ListReleases(ctx, t, req.AllNamespaces)
		if err != nil {
			return nil, err
		}
		res.HelmReleases = releases
		return res, nil
	case "helm.status":
		text, err := hc.Status(ctx, t, req.Release)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "helm.values":
		text, err := hc.Values(ctx, t, req.Release, req.AllValues, req.Revision)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "helm.history":
		text, err := hc.History(ctx, t, req.Release)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "helm.rollback":
		text, err := hc.Rollback(ctx, t, req.Release, req.Revision, req.Wait, req.DryRun != "", time.Duration(req.TimeoutSeconds)*time.Second)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "helm.uninstall":
		text, err := hc.Uninstall(ctx, t, req.Release, req.KeepHistory)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "helm.template", "helm.install", "helm.upgrade":
		opts := cluster.HelmOptions{
			Namespace: req.Namespace, CreateNamespace: req.CreateNamespace, Wait: req.Wait, Atomic: req.Atomic,
			DryRun: req.DryRun != "", Values: []byte(req.Values), ChartVersion: req.ChartVersion,
			Timeout: time.Duration(req.TimeoutSeconds) * time.Second, Offline: req.Offline,
		}
		if action == "helm.upgrade" && req.Chart == "" {
			// upgrade with only --reuse-values is not supported; chart required.
			return nil, clusterErr(errcode.CodeInvalidArgument, "chart is required for helm.upgrade")
		}
		if action == "helm.template" {
			text, err := hc.Template(ctx, t, req.Release, req.Chart, opts)
			if err != nil {
				return nil, err
			}
			res.Text = c.redact(text)
			return res, nil
		}
		var text string
		var err error
		if action == "helm.install" {
			text, err = hc.Install(ctx, t, req.Release, req.Chart, opts)
		} else {
			text, err = hc.Upgrade(ctx, t, req.Release, req.Chart, opts)
		}
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	}
	return nil, clusterErr(errcode.CodeInvalidArgument, "unknown helm action")
}

func (c *Cluster) kustomizeAction(ctx context.Context, client policy.ClientInfo, req wire.ClusterRequest, res *wire.ClusterResponse) (*wire.ClusterResponse, error) {
	action := req.Action
	if strings.TrimSpace(req.Dir) == "" {
		return nil, clusterErr(errcode.CodeInvalidArgument, "dir is required")
	}
	cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "kustomize/"+req.Dir, action)
	if err != nil {
		return nil, err
	}
	defer release()
	kopts := cluster.KustomizeOptions{LoadRestrictorNone: req.LoadRestrictorNone, EnableHelm: req.EnableHelm}
	aopts := cluster.ApplyOptions{DryRun: req.DryRun, ServerSide: req.ServerSide, Force: req.Force, FieldManager: req.FieldManager}
	switch action {
	case "kustomize.build":
		text, err := cl.KustomizeBuild(ctx, t, req.Dir, kopts)
		if err != nil {
			return nil, err
		}
		res.Text = c.redact(text)
		return res, nil
	case "kustomize.diff":
		text, has, err := cl.KustomizeDiff(ctx, t, req.Dir, kopts, aopts)
		if err != nil {
			return nil, err
		}
		res.Text, res.HasDiff = c.redact(text), has
		return res, nil
	case "kustomize.apply":
		out, err := cl.KustomizeApply(ctx, t, req.Dir, kopts, aopts)
		if err != nil {
			return nil, err
		}
		if req.DryRun == "" {
			if docs, _, perr := cl.KustomizeManifests(ctx, t, req.Dir, kopts); perr == nil {
				res.Checks = cl.CheckWorkloads(ctx, t, docs)
			}
		}
		res.Apply = &out
		res.Text = c.redact(out.Output)
		return res, nil
	}
	return nil, clusterErr(errcode.CodeInvalidArgument, "unknown kustomize action")
}

func (c *Cluster) historyDir() string {
	dir := filepath.Join(c.a.opts.DataDir, "k8s-configmaps")
	_ = os.MkdirAll(dir, 0o700)
	return dir
}

// ConfigMap history snapshots are stored per namespace/name under the data
// directory. Each entry keeps the full data map plus the resourceVersion and
// the time it was replaced, enabling rollback (Q114).
type configMapSnapshot struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace"`
	Data            map[string]string `json:"data"`
	ResourceVersion string            `json:"resource_version"`
	CreatedAt       time.Time         `json:"created_at"`
}

func (c *Cluster) configmapAction(ctx context.Context, client policy.ClientInfo, req wire.ClusterRequest, res *wire.ClusterResponse) (*wire.ClusterResponse, error) {
	action := req.Action
	cl, t, release, err := c.openCluster(ctx, client, req, clusterAction(action), "configmap/"+req.Name, action)
	if err != nil {
		return nil, err
	}
	defer release()
	switch action {
	case "configmap.list", "configmap.get":
		list, err := cl.ConfigMaps(ctx, t, req.Namespace, req.Name)
		if err != nil {
			return nil, err
		}
		for i := range list {
			redactMap(list[i].Data, c.redact)
			redactMap(list[i].Annotations, c.redact)
		}
		res.ConfigMaps = list
		return res, nil
	case "configmap.edit":
		if req.Name == "" {
			return nil, clusterErr(errcode.CodeInvalidArgument, "name is required")
		}
		current, err := cl.ConfigMaps(ctx, t, req.Namespace, req.Name)
		if err != nil {
			return nil, err
		}
		if len(current) == 0 {
			return nil, clusterErr(errcode.CodeNotFound, "configmap %q not found", req.Name)
		}
		snap := configMapSnapshot{Name: req.Name, Namespace: t.Namespace, Data: copyMap(current[0].Data), ResourceVersion: current[0].ResourceVersion, CreatedAt: time.Now().UTC()}
		edited, err := cl.EditConfigMap(ctx, t, req.Namespace, req.Name, req.Data, req.ExpectedResourceVersion)
		if err != nil {
			return nil, err
		}
		if err := c.appendHistory("cm", t, snap); err != nil {
			return nil, errcode.Wrap(errcode.CodeInternal, "configmap updated but history could not be saved", err)
		}
		redactMap(edited.Data, c.redact)
		res.ConfigMaps = []cluster.ConfigMapInfo{edited}
		return res, nil
	case "configmap.history":
		snaps, err := c.loadHistory("cm", t, req.Name)
		if err != nil {
			return nil, err
		}
		for _, s := range snaps {
			data := copyMap(s.Data)
			redactMap(data, c.redact)
			res.ConfigMaps = append(res.ConfigMaps, cluster.ConfigMapInfo{Name: s.Name, Namespace: s.Namespace, Data: data, ResourceVersion: s.ResourceVersion, CreatedAt: s.CreatedAt.Format(time.RFC3339)})
		}
		return res, nil
	case "configmap.rollback":
		snaps, err := c.loadHistory("cm", t, req.Name)
		if err != nil {
			return nil, err
		}
		if len(snaps) == 0 {
			return nil, clusterErr(errcode.CodeNotFound, "no history for configmap %q", req.Name)
		}
		target := snaps[len(snaps)-1]
		if req.Revision != 0 {
			if req.Revision < 1 || req.Revision > int64(len(snaps)) {
				return nil, clusterErr(errcode.CodeInvalidArgument, "configmap revision %d out of range (1..%d)", req.Revision, len(snaps))
			}
			target = snaps[req.Revision-1]
		}
		current, err := cl.ConfigMaps(ctx, t, req.Namespace, req.Name)
		if err != nil {
			return nil, err
		}
		if len(current) == 0 {
			return nil, clusterErr(errcode.CodeNotFound, "configmap %q not found", req.Name)
		}
		pre := configMapSnapshot{Name: req.Name, Namespace: t.Namespace, Data: copyMap(current[0].Data), ResourceVersion: current[0].ResourceVersion, CreatedAt: time.Now().UTC()}
		edited, err := cl.EditConfigMap(ctx, t, req.Namespace, req.Name, copyMap(target.Data), current[0].ResourceVersion)
		if err != nil {
			return nil, err
		}
		if err := c.appendHistory("cm", t, pre); err != nil {
			return nil, errcode.Wrap(errcode.CodeInternal, "configmap rolled back but history could not be saved", err)
		}
		redactMap(edited.Data, c.redact)
		res.ConfigMaps = []cluster.ConfigMapInfo{edited}
		return res, nil
	case "configmap.compare":
		if req.CompareTo == "" {
			return nil, clusterErr(errcode.CodeInvalidArgument, "compare_to is required")
		}
		diff, err := cl.CompareConfigMaps(ctx, t, req.Namespace, req.Name, req.CompareTo)
		if err != nil {
			return nil, err
		}
		for i := range diff.Changed {
			diff.Changed[i].Before = c.redact(diff.Changed[i].Before)
			diff.Changed[i].After = c.redact(diff.Changed[i].After)
		}
		res.ConfigMapDiff = &diff
		return res, nil
	case "configmap.references":
		refs, err := cl.ConfigMapReferences(ctx, t, req.Namespace, req.Name)
		if err != nil {
			return nil, err
		}
		res.ConfigMapRefs = refs
		return res, nil
	}
	return nil, clusterErr(errcode.CodeInvalidArgument, "unknown configmap action")
}

func redactMap(m map[string]string, redact func(string) string) {
	for k, v := range m {
		if v != "" && sensitiveMapKey(k) {
			m[k] = "[REDACTED]"
			continue
		}
		m[k] = redact(v)
	}
}

// sensitiveMapKey reports whether a ConfigMap/annotation key names a
// credential-like value that must be masked even when the value itself does
// not match a textual secret pattern.
func sensitiveMapKey(k string) bool {
	l := strings.ToLower(k)
	for _, part := range []string{"token", "password", "passwd", "secret", "credential", "private_key", "private-key", "api_key", "api-key", "apikey", "access_key", "access-key", "authorization"} {
		if strings.Contains(l, part) {
			return true
		}
	}
	return false
}

func copyMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (c *Cluster) historyPath(kind string, t cluster.Target, name string) string {
	// Include kubeconfig and context hash so identically named ConfigMaps on
	// different clusters never collide in local history (Q114-1).
	scopeSum := sha256.Sum256([]byte(t.Host + "\x00" + t.Kubeconfig + "\x00" + t.Context + "\x00" + t.Namespace + "\x00" + name))
	safe := fmt.Sprintf("%s-%s-%s-%s-%s.json", kind, sanitizeFile(t.Host), sanitizeFile(t.Namespace), sanitizeFile(name), hex.EncodeToString(scopeSum[:6]))
	return filepath.Join(c.historyDir(), safe)
}

func sanitizeFile(s string) string {
	if s == "" {
		return "_"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func (c *Cluster) loadHistory(kind string, t cluster.Target, name string) ([]configMapSnapshot, error) {
	raw, err := os.ReadFile(c.historyPath(kind, t, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeInternal, "read configmap history", err)
	}
	var snaps []configMapSnapshot
	if err := json.Unmarshal(raw, &snaps); err != nil {
		return nil, errcode.Wrap(errcode.CodeInternal, "parse configmap history", err)
	}
	return snaps, nil
}

func (c *Cluster) appendHistory(kind string, t cluster.Target, snap configMapSnapshot) error {
	snaps, err := c.loadHistory(kind, t, snap.Name)
	if err != nil {
		return err
	}
	snaps = append(snaps, snap)
	if len(snaps) > 50 {
		snaps = snaps[len(snaps)-50:]
	}
	raw, err := json.Marshal(snaps)
	if err != nil {
		return err
	}
	path := c.historyPath(kind, t, snap.Name)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func redactDiagnosis(d *cluster.PodDiagnosis, redact func(string) string) {
	for i := range d.Logs {
		d.Logs[i].Text = redact(d.Logs[i].Text)
		d.Logs[i].Error = redact(d.Logs[i].Error)
	}
	for i := range d.Previous {
		d.Previous[i].Text = redact(d.Previous[i].Text)
		d.Previous[i].Error = redact(d.Previous[i].Error)
	}
	for i := range d.Findings {
		d.Findings[i].Summary = redact(d.Findings[i].Summary)
		for j := range d.Findings[i].Evidence {
			d.Findings[i].Evidence[j] = redact(d.Findings[i].Evidence[j])
		}
	}
	if d.Events != nil {
		redactAnyMap(d.Events, redact)
	}
}

func redactTrace(tr *cluster.IngressTrace, redact func(string) string) {
	for i := range tr.Issues {
		tr.Issues[i].Summary = redact(tr.Issues[i].Summary)
		for j := range tr.Issues[i].Evidence {
			tr.Issues[i].Evidence[j] = redact(tr.Issues[i].Evidence[j])
		}
	}
	for i := range tr.Nodes {
		tr.Nodes[i].Details = redact(tr.Nodes[i].Details)
	}
	for i := range tr.Chain {
		tr.Chain[i].Details = redact(tr.Chain[i].Details)
	}
}

func redactAnyMap(v any, redact func(string) string) {
	switch m := v.(type) {
	case map[string]any:
		for k, val := range m {
			if s, ok := val.(string); ok {
				m[k] = redact(s)
			} else {
				redactAnyMap(val, redact)
			}
		}
	case []map[string]any:
		for _, item := range m {
			redactAnyMap(item, redact)
		}
	case []any:
		for i := range m {
			if s, ok := m[i].(string); ok {
				m[i] = redact(s)
			} else {
				redactAnyMap(m[i], redact)
			}
		}
	}
}

func clusterErr(code, format string, args ...any) error {
	if len(args) == 0 {
		return errcode.New(code, format)
	}
	return errcode.New(code, fmt.Sprintf(format, args...))
}
