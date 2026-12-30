package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// ToolCluster is the Kubernetes/Helm/Kustomize tool (Phase 10).
const ToolCluster = "mssh_k8s"

// ToolTunnel is the port forwarding tool (Phase 10d).
const ToolTunnel = "mssh_tunnel"

func clusterCatalog(c map[string]toolDef) {
	schema := NewSchema("Kubernetes, Helm and Kustomize operations through kubectl/helm: probe, contexts, namespaces, get/describe/events/watch/pods, pod logs and exec, diagnose, namespace inspect, ingress trace, ConfigMap edit/compare/references/history/rollback, Secret metadata (never values), kubectl apply/diff/patch/scale/restart/rollout/delete/wait, Helm list/status/values/template/install/upgrade/uninstall/history/rollback, and Kustomize build/apply/diff. "+
		"Every request binds host, kubeconfig, context and namespace explicitly; the shared current-context is never modified. Writes and exec require a single resolved pod. Policy actions k8s.read/k8s.exec/k8s.write/deploy.run apply; helm deploy mutations can ASK for human approval.").
		Prop("action", "string", "cluster action: probe, contexts, namespaces, get, describe, events, watch, pods, logs, exec, diagnose, inspect, trace, configmap.list, configmap.get, configmap.edit, configmap.compare, configmap.references, configmap.history, configmap.rollback, secret.metadata, apply, diff, patch, scale, restart, rollout.status, rollout.history, rollout.undo, delete, wait, helm.list, helm.status, helm.values, helm.template, helm.install, helm.upgrade, helm.uninstall, helm.history, helm.rollback, kustomize.build, kustomize.apply, kustomize.diff",
			"probe", "contexts", "namespaces", "get", "describe", "events", "watch", "pods", "logs", "exec", "diagnose", "inspect", "trace",
			"configmap.list", "configmap.get", "configmap.edit", "configmap.compare", "configmap.references", "configmap.history", "configmap.rollback", "secret.metadata",
			"apply", "diff", "patch", "scale", "restart", "rollout.status", "rollout.history", "rollout.undo", "delete", "wait",
			"helm.list", "helm.status", "helm.values", "helm.template", "helm.install", "helm.upgrade", "helm.uninstall", "helm.history", "helm.rollback",
			"kustomize.build", "kustomize.apply", "kustomize.diff").
		Prop("host", "string", "configured SSH host running kubectl/helm; omit or local to run on this machine").
		Prop("kubeconfig", "string", "kubeconfig path on the target host").
		Prop("context", "string", "kubeconfig context name").
		Prop("namespace", "string", "namespace for this request").
		Prop("kind", "string", "resource kind (pod, deployment, service, node, CRD kind...)").
		Prop("name", "string", "resource name (ConfigMap/Secret/Ingress/release helper)").
		Prop("selector", "string", "label selector").
		Prop("field_selector", "string", "field selector").
		Prop("all_namespaces", "boolean", "list/watch across namespaces where the kind allows it").
		Prop("limit", "integer", "list/watch: maximum items").
		Prop("continue", "string", "list: pagination continue token from a previous result").
		Prop("pod", "string", "pod name, or selector field for logs/diagnose/exec/tunnel").
		Prop("workload_kind", "string", "deployment, statefulset or daemonset").
		Prop("workload_name", "string", "workload name for pod resolution").
		Prop("service", "string", "service name whose selector resolves pods").
		Prop("container", "string", "container name for logs/exec (required when a pod has several containers)").
		Prop("previous", "boolean", "logs: previous terminated container instance").
		Prop("init", "boolean", "logs: init containers").
		Prop("all_containers", "boolean", "logs: include every container with markers").
		Prop("tail", "integer", "logs: trailing lines per container").
		Prop("timestamps", "boolean", "logs: include timestamps").
		Prop("since", "string", "logs: duration or RFC3339 start time").
		Prop("command", "array", "exec: command and arguments").
		Prop("stdin", "string", "exec/helm: base64-encoded standard input").
		Prop("no_shell", "boolean", "exec: run the command without a shell").
		Prop("manifests", "string", "multi-document YAML for apply/diff").
		Prop("dry_run", "string", "apply/delete/helm: none, client or server").
		Prop("server_side", "boolean", "apply: server-side apply").
		Prop("force", "boolean", "apply/delete: force").
		Prop("field_manager", "string", "apply: field manager").
		Prop("patch_type", "string", "patch: strategic, merge or json").
		Prop("patch", "string", "patch: JSON/YAML patch document").
		Prop("replicas", "integer", "scale: target replicas (0 allowed)").
		Prop("revision", "integer", "rollout/configmap/helm history revision").
		Prop("timeout_seconds", "integer", "rollout/wait/helm/watch timeout in seconds").
		Prop("condition", "string", "wait: condition, e.g. condition=Available or jsonpath=...").
		Prop("grace_period", "integer", "delete: grace period seconds").
		Prop("cascade", "string", "delete: background, foreground or orphan").
		Prop("all", "boolean", "delete: all resources of the kind").
		Prop("dir", "string", "kustomize: directory on the target host").
		Prop("load_restrictor_none", "boolean", "kustomize: allow references outside the root").
		Prop("enable_helm", "boolean", "kustomize: enable helm chart inflation").
		Prop("data", "object", "configmap.edit: complete new data map (removed keys are deleted)").
		Prop("expected_resource_version", "string", "configmap.edit: optimistic concurrency precondition").
		Prop("compare_to", "string", "configmap.compare: second ConfigMap name or namespace/name").
		Prop("release", "string", "helm: release name").
		Prop("chart", "string", "helm: chart reference or local path").
		Prop("values", "string", "helm: YAML values passed on stdin").
		Prop("create_namespace", "boolean", "helm: create the namespace").
		Prop("wait", "boolean", "helm/rollout: wait for readiness").
		Prop("atomic", "boolean", "helm: roll back automatically on failure").
		Prop("offline", "boolean", "helm: require a local chart path (no repository access)").
		Prop("chart_version", "string", "helm: chart version constraint").
		Prop("keep_history", "boolean", "helm uninstall: keep release history").
		Prop("all_values", "boolean", "helm values: include computed defaults").
		Prop("ingress", "string", "trace: ingress name").
		Prop("resource_kind", "string", "resource kind override for targeted operations").
		Prop("resource_name", "string", "resource name override for targeted operations").
		Prop("max_bytes", "integer", "logs: maximum bytes returned").
		Prop("exec_user", "string", "exec: Kubernetes API --as impersonation user (not container OS user)").
		Prop("approval_id", "string", "approval id returned by a previous approval_required error").
		Require("action").Build()
	c[ToolCluster] = toolDef{
		name:    ToolCluster,
		desc:    "Kubernetes/Helm/Kustomize operations with explicit connection bindings, single-pod write safety, redacted evidence and policy approvals.",
		schema:  schema,
		handler: (*Server).toolCluster,
	}

	tunnelSchema := NewSchema("Open, list or close port-forwarding tunnels. Modes: local (SSH host or local dialer), remote (requires forwarding.allow_remote and scope) and socks5 (requires forwarding.allow_socks5 and scope). Kubernetes targeting (pod/service) spawns kubectl port-forward and tears it down with the tunnel. Listeners default to loopback and tunnels expire after TTL. Policy actions tunnel.open/tunnel.remote/tunnel.socks5 apply.").
		Prop("action", "string", "open, status or close", "open", "status", "close").
		Prop("id", "string", "close: tunnel id").
		Prop("mode", "string", "open: local, remote or socks5", "local", "remote", "socks5").
		Prop("host", "string", "SSH host for the tunnel, or the host running kubectl for kubernetes forwarding; omit/local for this machine").
		Prop("target", "string", "local mode: destination host:port").
		Prop("listen", "string", "loopback listen address, e.g. 127.0.0.1:0 (default random port)").
		Prop("local_target", "string", "remote mode: local destination host:port").
		Prop("remote_listen", "string", "remote mode: remote bind address").
		Prop("pod", "string", "kubernetes forwarding: pod name").
		Prop("service", "string", "kubernetes forwarding: service name (resolved to a single pod)").
		Prop("namespace", "string", "kubernetes forwarding: namespace (default default)").
		Prop("kubeconfig", "string", "kubernetes forwarding: kubeconfig path").
		Prop("context", "string", "kubernetes forwarding: context").
		Prop("port", "integer", "kubernetes forwarding: remote port in the pod").
		Prop("ttl_seconds", "integer", "tunnel lifetime in seconds (bounded by configuration)").
		Prop("approval_id", "string", "approval id returned by a previous approval_required error").
		Require("action").Build()
	c[ToolTunnel] = toolDef{
		name:    ToolTunnel,
		desc:    "Open, list or close bounded port-forwarding tunnels (local, remote, SOCKS5, Kubernetes pod/service).",
		schema:  tunnelSchema,
		handler: (*Server).toolTunnel,
	}
}

func (s *Server) toolCluster(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var req wire.ClusterRequest
	if err := parse(args, &req); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolCluster, err)
	}
	req.Action = strings.TrimSpace(req.Action)
	if req.Action == "" {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "action is required")
	}
	if !actionAllowed(ToolCluster, req.Action) {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "unknown cluster action "+req.Action)
	}
	return toolResult(s.backend.ClusterExecute(ctx, req))
}

type tunnelToolArgs struct {
	Action       string `json:"action"`
	ID           string `json:"id"`
	Mode         string `json:"mode"`
	Host         string `json:"host"`
	Namespace    string `json:"namespace"`
	Kubeconfig   string `json:"kubeconfig"`
	Context      string `json:"context"`
	Pod          string `json:"pod"`
	Service      string `json:"service"`
	Target       string `json:"target"`
	Listen       string `json:"listen"`
	LocalTarget  string `json:"local_target"`
	RemoteListen string `json:"remote_listen"`
	Port         int    `json:"port"`
	TTLSeconds   int    `json:"ttl_seconds"`
	ApprovalID   string `json:"approval_id"`
}

func (s *Server) toolTunnel(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in tunnelToolArgs
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolTunnel, err)
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	switch action {
	case "status", "list", "":
		action = "list"
	case "open", "close":
	default:
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "unknown tunnel action "+in.Action)
	}
	req := wire.ForwardRequest{
		Action: action, ID: in.ID, Mode: in.Mode, Host: in.Host, Namespace: in.Namespace,
		Kubeconfig: in.Kubeconfig, Context: in.Context, Pod: in.Pod, Service: in.Service,
		Target: in.Target, Listen: in.Listen, LocalTarget: in.LocalTarget, RemoteListen: in.RemoteListen,
		Port: in.Port, TTLSeconds: in.TTLSeconds, ApprovalID: in.ApprovalID,
	}
	return toolResult(s.backend.ForwardExecute(ctx, req))
}
