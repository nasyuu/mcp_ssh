// Package cluster adapts kubectl, helm and kustomize to MSSH. Every call binds
// its kubeconfig, context and namespace explicitly so multiple clusters can be
// used side by side without mutating the shared current-context.
package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"mssh/internal/container"
	"mssh/internal/errcode"
)

// Target binds one explicit cluster selection. Empty fields mean the CLI
// defaults (kubeconfig from the environment, current context).
type Target struct {
	Host       string `json:"host,omitempty"`
	Kubeconfig string `json:"kubeconfig,omitempty"`
	Context    string `json:"context,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
}

func (t Target) flags() []string {
	var out []string
	if t.Kubeconfig != "" {
		out = append(out, "--kubeconfig", t.Kubeconfig)
	}
	if t.Context != "" {
		out = append(out, "--context", t.Context)
	}
	return out
}

func (t Target) helmFlags() []string {
	var out []string
	if t.Kubeconfig != "" {
		out = append(out, "--kubeconfig", t.Kubeconfig)
	}
	if t.Context != "" {
		out = append(out, "--kube-context", t.Context)
	}
	return out
}

func (t Target) namespace(s string) Target {
	if s != "" {
		t.Namespace = s
	}
	return t
}

// Client drives kubectl through a runner.
type Client struct {
	Kubectl string
	Runner  container.Runner
}

// CommandRunner exposes the runner so Helm and Kustomize clients can share
// the same local or SSH execution target.
func (c *Client) CommandRunner() container.Runner { return c.Runner }

// NewClient returns a kubectl client using the default binary name.
func NewClient(runner container.Runner) *Client {
	return &Client{Kubectl: "kubectl", Runner: runner}
}

// run executes kubectl with the target's explicit flags plus args. stdin is
// passed through untouched (used by apply/diff/patch -f -).
func (c *Client) run(ctx context.Context, t Target, stdin []byte, args ...string) (stdout, stderr []byte, exit int, err error) {
	argv := append([]string{c.Kubectl}, t.flags()...)
	argv = append(argv, args...)
	return c.Runner.Run(ctx, argv, stdin)
}

func kubectlError(args []string, exit int, stderr []byte) error {
	msg := strings.TrimSpace(string(stderr))
	if msg == "" {
		msg = "command failed"
	}
	op := strings.Join(args, " ")
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "not found") || strings.Contains(low, "notfound"):
		return newErr(errcode.CodeNotFound, "%s", op+": "+msg)
	case strings.Contains(low, "forbidden") || strings.Contains(low, "unauthorized") || strings.Contains(low, "cannot ") || strings.Contains(low, "permission denied"):
		return newErr(errcode.CodePermissionDenied, "%s", op+": "+msg)
	case strings.Contains(low, "invalid") || strings.Contains(low, "required flag") || strings.Contains(low, "unknown flag"):
		return newErr(errcode.CodeInvalidArgument, "%s", op+": "+msg)
	}
	return newErr(errcode.CodeUnavailable, "%s", fmt.Sprintf("kubectl exited with code %d: %s", exit, msg))
}

// Probe is a read-only detection result for one cluster client.
type Probe struct {
	Available bool   `json:"available"`
	Version   string `json:"version,omitempty"`
	Server    string `json:"server,omitempty"`
	// Distribution names the Kubernetes distribution behind the API server:
	// "kubernetes", "k3s", "rke2" or "openshift". Empty means it could not
	// be determined (for example when kubectl is unavailable).
	Distribution string   `json:"distribution,omitempty"`
	Context      string   `json:"context,omitempty"`
	Contexts     []string `json:"contexts,omitempty"`
	Helm         bool     `json:"helm,omitempty"`
	Kustomize    bool     `json:"kustomize,omitempty"`
	Error        string   `json:"error,omitempty"`
	DetectedAt   string   `json:"detected_at,omitempty"`
}

// Probe detects kubectl (and helm/kustomize) without causing writes.
func (c *Client) Probe(ctx context.Context, t Target) Probe {
	p := Probe{DetectedAt: time.Now().UTC().Format(time.RFC3339)}
	stdout, stderr, exit, err := c.run(ctx, t, nil, "version", "-o", "json")
	if err != nil {
		p.Error = err.Error()
		return p
	}
	if exit != 0 {
		p.Error = strings.TrimSpace(string(stderr))
		if p.Error == "" {
			p.Error = "kubectl version failed"
		}
		// client-only output may still be present
	}
	var v struct {
		ClientVersion struct {
			GitVersion string `json:"gitVersion"`
		} `json:"clientVersion"`
		ServerVersion struct {
			GitVersion string `json:"gitVersion"`
		} `json:"serverVersion"`
	}
	if len(stdout) > 0 {
		_ = json.Unmarshal(stdout, &v)
	}
	p.Version = v.ClientVersion.GitVersion
	p.Server = v.ServerVersion.GitVersion
	if p.Version == "" && p.Error != "" {
		return p
	}
	p.Available = p.Version != ""
	if p.Available {
		p.Distribution = distributionFromVersion(p.Server)
		if p.Distribution == "" {
			p.Distribution = "kubernetes"
			if out, _, code, err := c.run(ctx, t, nil, "get", "--raw", "/apis"); err == nil && code == 0 && isOpenShiftAPIs(out) {
				p.Distribution = "openshift"
			}
		}
	}
	if out, _, code, err := c.run(ctx, t, nil, "config", "current-context"); err == nil && code == 0 {
		p.Context = strings.TrimSpace(string(out))
	}
	if out, _, code, err := c.run(ctx, t, nil, "config", "get-contexts", "-o", "name"); err == nil && code == 0 {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				p.Contexts = append(p.Contexts, line)
			}
		}
	}
	if _, _, code, err := c.runnerFor(ctx, t, "helm", "version", "--short"); err == nil && code == 0 {
		p.Helm = true
	}
	if _, _, code, err := c.run(ctx, t, nil, "kustomize", "--help"); err == nil && code == 0 {
		p.Kustomize = true
	}
	return p
}

// distributionFromVersion recognises distributions that advertise themselves
// in the API server gitVersion (K3s adds "+k3sN", RKE2 "+rke2rN").
func distributionFromVersion(server string) string {
	lower := strings.ToLower(server)
	switch {
	case strings.Contains(lower, "k3s"):
		return "k3s"
	case strings.Contains(lower, "rke2"):
		return "rke2"
	}
	return ""
}

// isOpenShiftAPIs reports whether the API group list exposes the OpenShift
// groups. Only the groups needed to tell OpenShift apart are inspected; the
// full list is never retained.
func isOpenShiftAPIs(raw []byte) bool {
	var doc struct {
		Groups []struct {
			Name string `json:"name"`
		} `json:"groups"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	for _, g := range doc.Groups {
		switch g.Name {
		case "route.openshift.io", "project.openshift.io", "apps.openshift.io":
			return true
		}
	}
	return false
}

// runnerFor is used for probing helm through the same runner.
func (c *Client) runnerFor(ctx context.Context, _ Target, binary string, args ...string) ([]byte, []byte, int, error) {
	argv := append([]string{binary}, args...)
	return c.Runner.Run(ctx, argv, nil)
}

// Contexts lists kubeconfig context names.
func (c *Client) Contexts(ctx context.Context, t Target) ([]string, error) {
	stdout, stderr, exit, err := c.run(ctx, t, nil, "config", "get-contexts", "-o", "name")
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeUnavailable, "kubectl unavailable", err)
	}
	if exit != 0 {
		return nil, kubectlError([]string{"config", "get-contexts"}, exit, stderr)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(stdout)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out, nil
}

// Namespaces lists namespace names.
func (c *Client) Namespaces(ctx context.Context, t Target) ([]string, error) {
	res, err := c.Get(ctx, t, ResourceRef{Kind: "namespaces"})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, it := range res.Items {
		if n := nestedString(it, "metadata", "name"); n != "" {
			out = append(out, n)
		}
	}
	return out, nil
}

// ResourceRef identifies a resource for get/describe/watch. Kind is passed
// verbatim to kubectl so short names, CRDs, kind.group and all work.
type ResourceRef struct {
	Kind          string `json:"kind"`
	Name          string `json:"name,omitempty"`
	Namespace     string `json:"namespace,omitempty"`
	Selector      string `json:"selector,omitempty"`
	FieldSelector string `json:"field_selector,omitempty"`
	AllNamespaces bool   `json:"all_namespaces,omitempty"`
	Limit         int    `json:"limit,omitempty"`
	Continue      string `json:"continue,omitempty"`
	Output        string `json:"output,omitempty"`
}

func (r ResourceRef) args() ([]string, error) {
	kind := strings.TrimSpace(r.Kind)
	if kind == "" || strings.HasPrefix(kind, "-") {
		return nil, newErr(errcode.CodeInvalidArgument, "resource kind is required")
	}
	args := []string{"get", kind}
	if strings.TrimSpace(r.Name) != "" {
		if strings.HasPrefix(r.Name, "-") {
			return nil, newErr(errcode.CodeInvalidArgument, "invalid resource name %q", r.Name)
		}
		args = append(args, r.Name)
	}
	if r.Namespace != "" {
		args = append(args, "-n", r.Namespace)
	}
	if r.AllNamespaces {
		args = append(args, "-A")
	}
	if r.Selector != "" {
		args = append(args, "-l", r.Selector)
	}
	if r.FieldSelector != "" {
		args = append(args, "--field-selector", r.FieldSelector)
	}
	if r.Limit > 0 {
		args = append(args, "--limit", strconv.Itoa(r.Limit))
	}
	if r.Continue != "" {
		args = append(args, "--continue", r.Continue)
	}
	args = append(args, "-o", "json")
	return args, nil
}

// ListResult is a paged list response.
type ListResult struct {
	Items           []map[string]any `json:"items"`
	Continue        string           `json:"continue,omitempty"`
	ResourceVersion string           `json:"resource_version,omitempty"`
}

// Get lists or fetches resources as JSON objects.
func (c *Client) Get(ctx context.Context, t Target, ref ResourceRef) (ListResult, error) {
	if ref.Namespace != "" {
		t = t.namespace(ref.Namespace)
	}
	args, err := ref.args()
	if err != nil {
		return ListResult{}, err
	}
	if ref.Namespace == "" && t.Namespace != "" && !ref.AllNamespaces && !isClusterScoped(ref.Kind) {
		args = append(args, "-n", t.Namespace)
	}
	stdout, stderr, exit, err := c.run(ctx, t, nil, args...)
	if err != nil {
		return ListResult{}, errcode.Wrap(errcode.CodeUnavailable, "kubectl unavailable", err)
	}
	if exit != 0 {
		return ListResult{}, kubectlError(args, exit, stderr)
	}
	var doc map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(stdout), &doc); err != nil {
		return ListResult{}, errcode.Wrap(errcode.CodeInternal, "decode kubectl output", err)
	}
	if items, ok := doc["items"].([]any); ok {
		res := ListResult{ResourceVersion: nestedString(doc, "metadata", "resourceVersion")}
		if meta, ok := doc["metadata"].(map[string]any); ok {
			if cont, ok := meta["continue"].(string); ok {
				res.Continue = cont
			}
		}
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				res.Items = append(res.Items, m)
			}
		}
		return res, nil
	}
	// Single object.
	return ListResult{Items: []map[string]any{doc}, ResourceVersion: nestedString(doc, "metadata", "resourceVersion")}, nil
}

func isClusterScoped(kind string) bool {
	switch strings.ToLower(kind) {
	case "node", "nodes", "no", "namespace", "namespaces", "ns", "clusterrole", "clusterroles", "clusterrolebinding", "clusterrolebindings", "storageclass", "storageclasses", "sc", "persistentvolume", "persistentvolumes", "pv", "customresourcedefinition", "customresourcedefinitions", "crd", "crds", "ingressclass", "ingressclasses", "priorityclass", "priorityclasses":
		return true
	}
	return false
}

// Describe returns human-readable describe output.
func (c *Client) Describe(ctx context.Context, t Target, ref ResourceRef) (string, error) {
	if ref.Namespace != "" {
		t = t.namespace(ref.Namespace)
	}
	if strings.TrimSpace(ref.Kind) == "" {
		return "", newErr(errcode.CodeInvalidArgument, "resource kind is required")
	}
	args := []string{"describe", ref.Kind}
	if ref.Name != "" {
		args = append(args, ref.Name)
	}
	if ref.Selector != "" {
		args = append(args, "-l", ref.Selector)
	}
	if t.Namespace != "" && !isClusterScoped(ref.Kind) {
		args = append(args, "-n", t.Namespace)
	}
	stdout, stderr, exit, err := c.run(ctx, t, nil, args...)
	if err != nil {
		return "", errcode.Wrap(errcode.CodeUnavailable, "kubectl unavailable", err)
	}
	if exit != 0 {
		return "", kubectlError(args, exit, stderr)
	}
	return string(stdout), nil
}

// WatchEvent is one watch event delivered by kubectl.
type WatchEvent struct {
	Type   string          `json:"type"`
	Object json.RawMessage `json:"object"`
}

// Watch streams watch events until timeout or ctx cancellation.
func (c *Client) Watch(ctx context.Context, t Target, ref ResourceRef, timeout time.Duration, emit func(WatchEvent) error) error {
	if ref.Namespace != "" {
		t = t.namespace(ref.Namespace)
	}
	args, err := ref.args()
	if err != nil {
		return err
	}
	args = append(args, "--watch-only")
	if t.Namespace != "" && !ref.AllNamespaces && !isClusterScoped(ref.Kind) {
		args = append(args, "-n", t.Namespace)
	}
	if timeout > 0 {
		args = append(args, "--request-timeout", strconv.Itoa(int(timeout.Seconds()))+"s")
	}
	wctx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		wctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	stdout, stderr, exit, err := c.run(wctx, t, nil, args...)
	if err != nil {
		return errcode.Wrap(errcode.CodeUnavailable, "kubectl unavailable", err)
	}
	if exit != 0 {
		return kubectlError(args, exit, stderr)
	}
	for _, line := range strings.Split(string(stdout), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ev WatchEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if emit != nil {
			if err := emit(ev); err != nil {
				return err
			}
		}
	}
	return nil
}

// PodRef is the pod metadata needed to address logs, exec and diagnostics.
type PodRef struct {
	Name         string            `json:"name"`
	Namespace    string            `json:"namespace"`
	UID          string            `json:"uid,omitempty"`
	Node         string            `json:"node,omitempty"`
	Phase        string            `json:"phase,omitempty"`
	PodIP        string            `json:"pod_ip,omitempty"`
	Containers   []string          `json:"containers,omitempty"`
	Init         []string          `json:"init_containers,omitempty"`
	RestartCount int32             `json:"restart_count"`
	Ready        bool              `json:"ready"`
	Labels       map[string]string `json:"labels,omitempty"`
}

// Pods lists pods matching selector in namespace.
func (c *Client) Pods(ctx context.Context, t Target, namespace, selector string, allNamespaces bool) ([]PodRef, error) {
	res, err := c.Get(ctx, t, ResourceRef{Kind: "pods", Namespace: namespace, Selector: selector, AllNamespaces: allNamespaces})
	if err != nil {
		return nil, err
	}
	var out []PodRef
	for _, it := range res.Items {
		out = append(out, podFromObject(it))
	}
	return out, nil
}

func podFromObject(it map[string]any) PodRef {
	p := PodRef{
		Name:      nestedString(it, "metadata", "name"),
		Namespace: nestedString(it, "metadata", "namespace"),
		UID:       nestedString(it, "metadata", "uid"),
		Node:      nestedString(it, "spec", "nodeName"),
		Phase:     nestedString(it, "status", "phase"),
		PodIP:     nestedString(it, "status", "podIP"),
		Labels:    stringMap(nestedMap(it, "metadata", "labels")),
	}
	statuses := nestedSlice(it, "status", "containerStatuses")
	ready := len(statuses) > 0
	var restarts int32
	for _, s := range statuses {
		m, _ := s.(map[string]any)
		if m == nil {
			continue
		}
		if name, ok := m["name"].(string); ok {
			p.Containers = append(p.Containers, name)
		}
		if r, ok := m["restartCount"].(float64); ok {
			restarts += int32(r)
		}
		if rd, _ := m["ready"].(bool); !rd {
			ready = false
		}
	}
	p.RestartCount = restarts
	p.Ready = ready
	for _, s := range nestedSlice(it, "spec", "initContainers") {
		if m, ok := s.(map[string]any); ok {
			if name, ok := m["name"].(string); ok {
				p.Init = append(p.Init, name)
			}
		}
	}
	if len(p.Containers) == 0 {
		for _, s := range nestedSlice(it, "spec", "containers") {
			if m, ok := s.(map[string]any); ok {
				if name, ok := m["name"].(string); ok {
					p.Containers = append(p.Containers, name)
				}
			}
		}
	}
	return p
}

// PodSelector locates pods by workload, service or label selector. Writes and
// interactive operations never pick randomly among multiple matches.
type PodSelector struct {
	Namespace     string `json:"namespace,omitempty"`
	Pod           string `json:"pod,omitempty"`
	WorkloadKind  string `json:"workload_kind,omitempty"`
	WorkloadName  string `json:"workload_name,omitempty"`
	Service       string `json:"service,omitempty"`
	Selector      string `json:"selector,omitempty"`
	AllNamespaces bool   `json:"all_namespaces,omitempty"`
	MaxReplicas   int    `json:"max_replicas,omitempty"` // informational only
}

// ResolvePods resolves a selector to pod metadata.
func (c *Client) ResolvePods(ctx context.Context, t Target, sel PodSelector) ([]PodRef, error) {
	if sel.Pod != "" {
		res, err := c.Get(ctx, t, ResourceRef{Kind: "pod", Name: sel.Pod, Namespace: sel.Namespace})
		if err != nil {
			return nil, err
		}
		if len(res.Items) == 0 {
			return nil, newErr(errcode.CodeNotFound, "pod %q not found", sel.Pod)
		}
		return []PodRef{podFromObject(res.Items[0])}, nil
	}
	selector := sel.Selector
	switch {
	case sel.WorkloadKind != "" && sel.WorkloadName != "":
		res, err := c.Get(ctx, t, ResourceRef{Kind: sel.WorkloadKind, Name: sel.WorkloadName, Namespace: sel.Namespace})
		if err != nil {
			return nil, err
		}
		if len(res.Items) == 0 {
			return nil, newErr(errcode.CodeNotFound, "%s %q not found", sel.WorkloadKind, sel.WorkloadName)
		}
		match := stringMap(nestedMap(res.Items[0], "spec", "selector", "matchLabels"))
		selector = joinSelector(match)
		if selector == "" {
			return nil, newErr(errcode.CodeUnavailable, "%s %q has no label selector", sel.WorkloadKind, sel.WorkloadName)
		}
	case sel.Service != "":
		res, err := c.Get(ctx, t, ResourceRef{Kind: "service", Name: sel.Service, Namespace: sel.Namespace})
		if err != nil {
			return nil, err
		}
		if len(res.Items) == 0 {
			return nil, newErr(errcode.CodeNotFound, "service %q not found", sel.Service)
		}
		specSel := stringMap(nestedMap(res.Items[0], "spec", "selector"))
		if len(specSel) == 0 {
			return nil, newErr(errcode.CodeUnavailable, "service %q has no pod selector", sel.Service)
		}
		selector = joinSelector(specSel)
	case selector == "":
		return nil, newErr(errcode.CodeInvalidArgument, "pod, workload, service or selector is required")
	}
	return c.Pods(ctx, t, sel.Namespace, selector, sel.AllNamespaces)
}

// SinglePod requires exactly one pod match; ambiguity is rejected rather than
// resolved arbitrarily.
func SinglePod(pods []PodRef) (PodRef, error) {
	switch len(pods) {
	case 0:
		return PodRef{}, newErr(errcode.CodeNotFound, "no pod matches the selector")
	case 1:
		return pods[0], nil
	}
	names := make([]string, 0, len(pods))
	for _, p := range pods {
		names = append(names, p.Namespace+"/"+p.Name)
	}
	return PodRef{}, newErr(errcode.CodeInvalidArgument, "selector matches %d pods (%s); specify a single pod explicitly", len(pods), strings.Join(names, ", "))
}

// LogsOptions selects what to read from a pod.
type LogsOptions struct {
	Container     string `json:"container,omitempty"`
	Previous      bool   `json:"previous,omitempty"`
	Init          bool   `json:"init,omitempty"`
	AllContainers bool   `json:"all_containers,omitempty"`
	Tail          int64  `json:"tail,omitempty"`
	Timestamps    bool   `json:"timestamps,omitempty"`
	Since         string `json:"since,omitempty"`
	MaxBytes      int64  `json:"max_bytes,omitempty"`
}

// PodLogsResult preserves the pod identity, restarts and any per-pod gap.
type PodLogsResult struct {
	Pod          string `json:"pod"`
	Namespace    string `json:"namespace"`
	UID          string `json:"uid,omitempty"`
	RestartCount int32  `json:"restart_count"`
	Container    string `json:"container,omitempty"`
	Previous     bool   `json:"previous,omitempty"`
	Text         string `json:"text,omitempty"`
	Error        string `json:"error,omitempty"`
}

// Logs reads container logs, refusing silently mixed multi-container output.
func (c *Client) Logs(ctx context.Context, t Target, namespace, pod string, opts LogsOptions) (string, error) {
	if pod == "" {
		return "", newErr(errcode.CodeInvalidArgument, "pod is required")
	}
	t = t.namespace(namespace)
	if opts.Init && opts.Container == "" {
		pr, err := c.getPod(ctx, t, pod)
		if err != nil {
			return "", err
		}
		if len(pr.Init) == 0 {
			return "", nil
		}
		var b strings.Builder
		for i, name := range pr.Init {
			sub := opts
			sub.Init = false
			sub.Container = name
			sub.AllContainers = false
			chunk, err := c.Logs(ctx, t, "", pod, sub)
			if err != nil {
				return "", err
			}
			if len(pr.Init) > 1 {
				if i > 0 {
					b.WriteByte('\n')
				}
				fmt.Fprintf(&b, "==> initContainer: %s <==\n", name)
			}
			b.WriteString(chunk)
		}
		out := b.String()
		if opts.MaxBytes > 0 && int64(len(out)) > opts.MaxBytes {
			out = out[int64(len(out))-opts.MaxBytes:]
		}
		return out, nil
	}
	if opts.Container == "" && !opts.AllContainers {
		pr, err := c.getPod(ctx, t, pod)
		if err != nil {
			return "", err
		}
		if len(pr.Containers) > 1 {
			return "", newErr(errcode.CodeInvalidArgument, "pod %q has %d containers (%s); specify --container or all_containers", pod, len(pr.Containers), strings.Join(pr.Containers, ", "))
		}
	}
	args := []string{"logs", pod}
	if t.Namespace != "" {
		args = append(args, "-n", t.Namespace)
	}
	if opts.Container != "" {
		args = append(args, "-c", opts.Container)
	}
	if opts.Previous {
		args = append(args, "--previous")
	}
	if opts.AllContainers {
		args = append(args, "--all-containers=true", "--prefix")
	}
	if opts.Tail > 0 {
		args = append(args, "--tail", strconv.FormatInt(opts.Tail, 10))
	}
	if opts.Timestamps {
		args = append(args, "--timestamps")
	}
	if opts.Since != "" {
		args = append(args, "--since", opts.Since)
	}
	stdout, stderr, exit, err := c.run(ctx, t, nil, args...)
	if err != nil {
		return "", errcode.Wrap(errcode.CodeUnavailable, "kubectl unavailable", err)
	}
	if exit != 0 {
		return "", kubectlError(args, exit, stderr)
	}
	out := stdout
	if opts.MaxBytes > 0 && int64(len(out)) > opts.MaxBytes {
		out = out[int64(len(out))-opts.MaxBytes:]
	}
	return string(out), nil
}

// LogsForPods reads logs for every pod, preserving per-pod gaps instead of
// dropping failures.
func (c *Client) LogsForPods(ctx context.Context, t Target, pods []PodRef, opts LogsOptions) []PodLogsResult {
	out := make([]PodLogsResult, 0, len(pods))
	for _, p := range pods {
		res := PodLogsResult{Pod: p.Name, Namespace: p.Namespace, UID: p.UID, RestartCount: p.RestartCount, Container: opts.Container, Previous: opts.Previous}
		text, err := c.Logs(ctx, t, p.Namespace, p.Name, opts)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.Text = text
		}
		out = append(out, res)
	}
	return out
}

func (c *Client) getPod(ctx context.Context, t Target, pod string) (PodRef, error) {
	res, err := c.Get(ctx, t, ResourceRef{Kind: "pod", Name: pod})
	if err != nil {
		return PodRef{}, err
	}
	if len(res.Items) == 0 {
		return PodRef{}, newErr(errcode.CodeNotFound, "pod %q not found", pod)
	}
	return podFromObject(res.Items[0]), nil
}

// ExecOptions configures a non-interactive pod exec.
type ExecOptions struct {
	Container   string `json:"container,omitempty"`
	User        string `json:"user,omitempty"`
	Stdin       []byte `json:"-"`
	NoShell     bool   `json:"no_shell,omitempty"`
	TTY         bool   `json:"tty,omitempty"`
	Interactive bool   `json:"interactive,omitempty"`
}

// ExecResult is the outcome of a pod command.
type ExecResult struct {
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
	ExitCode int    `json:"exit_code"`
}

// PodVolumeMount is one volumeMount declared by a Pod container. The file
// facade uses it to reject writes to read-only mounts before running a shell
// inside the Pod (Q92).
type PodVolumeMount struct {
	Name      string `json:"name"`
	MountPath string `json:"mount_path"`
	ReadOnly  bool   `json:"read_only,omitempty"`
}

// PodVolumeMounts returns the volumeMounts of one container in a Pod. An
// empty container selects the only container; multi-container Pods require an
// explicit container name.
func (c *Client) PodVolumeMounts(ctx context.Context, t Target, namespace, pod, container string) ([]PodVolumeMount, error) {
	if strings.TrimSpace(pod) == "" {
		return nil, newErr(errcode.CodeInvalidArgument, "pod is required")
	}
	t = t.namespace(namespace)
	res, err := c.Get(ctx, t, ResourceRef{Kind: "pod", Name: pod})
	if err != nil {
		return nil, err
	}
	if len(res.Items) == 0 {
		return nil, newErr(errcode.CodeNotFound, "pod %q not found", pod)
	}
	containers := nestedSlice(res.Items[0], "spec", "containers")
	if container == "" && len(containers) > 1 {
		return nil, newErr(errcode.CodeInvalidArgument, "pod %q has %d containers; specify container", pod, len(containers))
	}
	var chosen map[string]any
	for _, item := range containers {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		name, _ := m["name"].(string)
		if container == "" || name == container {
			chosen = m
			break
		}
	}
	if chosen == nil {
		if container != "" {
			return nil, newErr(errcode.CodeInvalidArgument, "container %q not found in pod %q", container, pod)
		}
		return nil, newErr(errcode.CodeNotFound, "pod %q has no containers", pod)
	}
	raw, _ := chosen["volumeMounts"].([]any)
	mounts := make([]PodVolumeMount, 0, len(raw))
	for _, item := range raw {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		name, _ := m["name"].(string)
		mountPath, _ := m["mountPath"].(string)
		readOnly, _ := m["readOnly"].(bool)
		if mountPath == "" {
			continue
		}
		mounts = append(mounts, PodVolumeMount{Name: name, MountPath: mountPath, ReadOnly: readOnly})
	}
	return mounts, nil
}

// Exec runs a command in a pod container. Multi-container pods require an
// explicit container. Shell degradation: without a shell, run the argv
// directly with NoShell.
func (c *Client) Exec(ctx context.Context, t Target, namespace, pod string, cmd []string, opts ExecOptions) (ExecResult, error) {
	if pod == "" || len(cmd) == 0 {
		return ExecResult{}, newErr(errcode.CodeInvalidArgument, "pod and command are required")
	}
	t = t.namespace(namespace)
	pr, err := c.getPod(ctx, t, pod)
	if err != nil {
		return ExecResult{}, err
	}
	if opts.Container == "" && len(pr.Containers) > 1 {
		return ExecResult{}, newErr(errcode.CodeInvalidArgument, "pod %q has %d containers (%s); specify container", pod, len(pr.Containers), strings.Join(pr.Containers, ", "))
	}
	args := []string{"exec", pod}
	if t.Namespace != "" {
		args = append(args, "-n", t.Namespace)
	}
	if opts.Container != "" {
		args = append(args, "-c", opts.Container)
	}
	if opts.User != "" {
		args = append(args, "--as", opts.User)
	}
	if opts.Stdin != nil || opts.Interactive {
		args = append(args, "-i")
	}
	if opts.TTY {
		args = append(args, "-t")
	}
	args = append(args, "--")
	args = append(args, cmd...)
	stdout, stderr, exit, err := c.run(ctx, t, opts.Stdin, args...)
	if err != nil {
		return ExecResult{}, errcode.Wrap(errcode.CodeUnavailable, "kubectl unavailable", err)
	}
	res := ExecResult{Stdout: string(stdout), Stderr: string(stderr), ExitCode: exit}
	if exit != 0 && strings.Contains(strings.ToLower(string(stderr)), "executable file not found") {
		return res, newErr(errcode.CodeUnavailable, "pod container has no shell or executable: %s", strings.TrimSpace(string(stderr)))
	}
	return res, nil
}

// --- generic JSON helpers ---

func nestedMap(m map[string]any, keys ...string) map[string]any {
	cur := m
	for _, k := range keys {
		next, ok := cur[k].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func nestedString(m map[string]any, keys ...string) string {
	if len(keys) == 0 {
		return ""
	}
	parent := nestedMap(m, keys[:len(keys)-1]...)
	if parent == nil {
		return ""
	}
	s, _ := parent[keys[len(keys)-1]].(string)
	return s
}

func nestedInt(m map[string]any, keys ...string) int {
	if len(keys) == 0 {
		return 0
	}
	parent := nestedMap(m, keys[:len(keys)-1]...)
	if parent == nil {
		return 0
	}
	switch v := parent[keys[len(keys)-1]].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

func nestedSlice(m map[string]any, keys ...string) []any {
	if len(keys) == 0 {
		return nil
	}
	parent := nestedMap(m, keys[:len(keys)-1]...)
	if parent == nil {
		return nil
	}
	s, _ := parent[keys[len(keys)-1]].([]any)
	return s
}

func stringMap(m map[string]any) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

func joinSelector(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+labels[k])
	}
	return strings.Join(parts, ",")
}

// ParseDocuments decodes a multi-document YAML stream into JSON-like maps.
func ParseDocuments(data []byte) ([]map[string]any, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var out []map[string]any
	for {
		var doc any
		err := dec.Decode(&doc)
		if err != nil {
			if strings.Contains(err.Error(), "EOF") {
				break
			}
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "invalid YAML document", err)
		}
		if doc == nil {
			continue
		}
		m, ok := normalizeYAML(doc).(map[string]any)
		if !ok {
			return nil, newErr(errcode.CodeInvalidArgument, "YAML document is not an object")
		}
		if len(m) > 0 {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil, newErr(errcode.CodeInvalidArgument, "no YAML documents found")
	}
	return out, nil
}

func normalizeYAML(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeYAML(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[fmt.Sprint(k)] = normalizeYAML(val)
		}
		return out
	case []any:
		for i := range x {
			x[i] = normalizeYAML(x[i])
		}
		return x
	}
	return v
}

func newErr(code, format string, args ...any) error {
	if len(args) == 0 {
		return errcode.New(code, format)
	}
	return errcode.New(code, fmt.Sprintf(format, args...))
}
