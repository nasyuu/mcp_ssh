package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"mssh/internal/errcode"
)

// ApplyOptions controls kubectl apply/diff.
type ApplyOptions struct {
	DryRun       string `json:"dry_run,omitempty"` // "" | "none" | "client" | "server"
	ServerSide   bool   `json:"server_side,omitempty"`
	Force        bool   `json:"force,omitempty"`
	FieldManager string `json:"field_manager,omitempty"`
}

func applyFlags(opts ApplyOptions) []string {
	var args []string
	if opts.ServerSide {
		args = append(args, "--server-side")
	}
	if opts.Force {
		args = append(args, "--force-conflicts")
	}
	if opts.FieldManager != "" {
		args = append(args, "--field-manager", opts.FieldManager)
	}
	if opts.DryRun != "" && opts.DryRun != "none" {
		args = append(args, "--dry-run="+opts.DryRun)
	}
	return args
}

// ApplyResult summarizes an apply run.
type ApplyResult struct {
	Output    string           `json:"output"`
	Resources []map[string]any `json:"resources,omitempty"`
}

// Apply sends manifests to kubectl apply -f -. Multi-document YAML is
// validated locally first so an empty or malformed stream is rejected.
func (c *Client) Apply(ctx context.Context, t Target, manifests []byte, opts ApplyOptions) (ApplyResult, error) {
	docs, err := ParseDocuments(manifests)
	if err != nil {
		return ApplyResult{}, err
	}
	args := append([]string{"apply", "-f", "-"}, applyFlags(opts)...)
	stdout, stderr, exit, err := c.run(ctx, t, manifests, args...)
	if err != nil {
		return ApplyResult{}, errcode.Wrap(errcode.CodeUnavailable, "kubectl unavailable", err)
	}
	if exit != 0 {
		return ApplyResult{}, kubectlError(args, exit, stderr)
	}
	res := ApplyResult{Output: string(stdout), Resources: docs}
	return res, nil
}

// Diff runs kubectl diff -f - and reports whether differences exist. Exit
// code 1 with diff text means differences; other non-zero codes are errors.
func (c *Client) Diff(ctx context.Context, t Target, manifests []byte, opts ApplyOptions) (string, bool, error) {
	if _, err := ParseDocuments(manifests); err != nil {
		return "", false, err
	}
	args := append([]string{"diff", "-f", "-"}, applyFlags(opts)...)
	stdout, stderr, exit, err := c.run(ctx, t, manifests, args...)
	if err != nil {
		return "", false, errcode.Wrap(errcode.CodeUnavailable, "kubectl unavailable", err)
	}
	out := string(stdout)
	if exit == 0 {
		return out, false, nil
	}
	if exit == 1 && strings.TrimSpace(out) != "" {
		return out, true, nil
	}
	return out, false, newErr(errcode.CodeUnavailable, "kubectl diff exited with code %d: %s", exit, strings.TrimSpace(string(stderr)))
}

// Patch applies a patch to one resource.
func (c *Client) Patch(ctx context.Context, t Target, namespace, kind, name, patchType string, patch []byte) (string, error) {
	if kind == "" || name == "" || len(patch) == 0 {
		return "", newErr(errcode.CodeInvalidArgument, "kind, name and patch are required")
	}
	if patchType == "" {
		patchType = "strategic"
	}
	switch patchType {
	case "strategic", "merge", "json":
	default:
		return "", newErr(errcode.CodeInvalidArgument, "unknown patch type %q", patchType)
	}
	t = t.namespace(namespace)
	args := []string{"patch", kind, name, "--type", patchType, "-p", string(patch)}
	if t.Namespace != "" && !isClusterScoped(kind) {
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

func workloadArgs(verb, kind, name, namespace string) (Target, []string, error) {
	if kind == "" || name == "" {
		return Target{}, nil, newErr(errcode.CodeInvalidArgument, "kind and name are required")
	}
	return Target{Namespace: namespace}, []string{verb, kind, name}, nil
}

func (c *Client) workloadRun(ctx context.Context, t Target, namespace, kind, name string, extra ...string) (string, error) {
	if kind == "" || name == "" {
		return "", newErr(errcode.CodeInvalidArgument, "kind and name are required")
	}
	args := []string{"scale", kind, name, "--replicas=" + extra[0]}
	if namespace != "" {
		args = append(args, "-n", namespace)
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

// Scale sets replicas for a workload.
func (c *Client) Scale(ctx context.Context, t Target, namespace, kind, name string, replicas int) (string, error) {
	if replicas < 0 {
		return "", newErr(errcode.CodeInvalidArgument, "replicas must not be negative")
	}
	return c.workloadRun(ctx, t, namespace, kind, name, strconv.Itoa(replicas))
}

// Restart triggers a rolling restart.
func (c *Client) Restart(ctx context.Context, t Target, namespace, kind, name string) (string, error) {
	if kind == "" || name == "" {
		return "", newErr(errcode.CodeInvalidArgument, "kind and name are required")
	}
	args := []string{"rollout", "restart", kind, name}
	if namespace != "" {
		args = append(args, "-n", namespace)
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

// RolloutStatus waits for a rollout to complete.
func (c *Client) RolloutStatus(ctx context.Context, t Target, namespace, kind, name string, timeout time.Duration) (string, error) {
	if kind == "" || name == "" {
		return "", newErr(errcode.CodeInvalidArgument, "kind and name are required")
	}
	args := []string{"rollout", "status", kind, name}
	if namespace != "" {
		args = append(args, "-n", namespace)
	}
	if timeout > 0 {
		args = append(args, "--timeout="+timeout.String())
	}
	stdout, stderr, exit, err := c.run(ctx, t, nil, args...)
	if err != nil {
		return "", errcode.Wrap(errcode.CodeUnavailable, "kubectl unavailable", err)
	}
	if exit != 0 {
		return string(stdout), kubectlError(args, exit, stderr)
	}
	return string(stdout), nil
}

// RolloutHistory lists deployment revisions.
func (c *Client) RolloutHistory(ctx context.Context, t Target, namespace, kind, name string, revision int64) (string, error) {
	if kind == "" || name == "" {
		return "", newErr(errcode.CodeInvalidArgument, "kind and name are required")
	}
	args := []string{"rollout", "history", kind, name}
	if revision > 0 {
		args = append(args, "--revision="+strconv.FormatInt(revision, 10))
	}
	if namespace != "" {
		args = append(args, "-n", namespace)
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

// RolloutUndo rolls back to a revision (0 means previous).
func (c *Client) RolloutUndo(ctx context.Context, t Target, namespace, kind, name string, revision int64) (string, error) {
	if kind == "" || name == "" {
		return "", newErr(errcode.CodeInvalidArgument, "kind and name are required")
	}
	args := []string{"rollout", "undo", kind, name}
	if revision > 0 {
		args = append(args, "--to-revision="+strconv.FormatInt(revision, 10))
	}
	if namespace != "" {
		args = append(args, "-n", namespace)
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

// DeleteOptions controls resource deletion.
type DeleteOptions struct {
	Force       bool   `json:"force,omitempty"`
	GracePeriod *int64 `json:"grace_period,omitempty"`
	Cascade     string `json:"cascade,omitempty"` // background|foreground|orphan
	All         bool   `json:"all,omitempty"`
	Selector    string `json:"selector,omitempty"`
	DryRun      string `json:"dry_run,omitempty"`
}

// Delete removes resources.
func (c *Client) Delete(ctx context.Context, t Target, namespace, kind, name string, opts DeleteOptions) (string, error) {
	if kind == "" {
		return "", newErr(errcode.CodeInvalidArgument, "kind is required")
	}
	args := []string{"delete", kind}
	if name != "" {
		args = append(args, name)
	}
	if namespace != "" && !isClusterScoped(kind) {
		args = append(args, "-n", namespace)
	}
	if opts.All {
		args = append(args, "--all")
	}
	if opts.Selector != "" {
		args = append(args, "-l", opts.Selector)
	}
	if opts.Force {
		args = append(args, "--force")
	}
	if opts.GracePeriod != nil {
		args = append(args, "--grace-period="+strconv.FormatInt(*opts.GracePeriod, 10))
	}
	if opts.Cascade != "" {
		args = append(args, "--cascade="+opts.Cascade)
	}
	if opts.DryRun != "" {
		args = append(args, "--dry-run="+opts.DryRun)
	}
	if name == "" && !opts.All && opts.Selector == "" {
		return "", newErr(errcode.CodeInvalidArgument, "name, selector or all is required")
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

// Wait waits for a condition on resources.
func (c *Client) Wait(ctx context.Context, t Target, namespace, kind, name, condition string, timeout time.Duration) (string, error) {
	if kind == "" || name == "" {
		return "", newErr(errcode.CodeInvalidArgument, "kind and name are required")
	}
	if condition == "" {
		condition = "condition=Ready"
	}
	args := []string{"wait", kind + "/" + name, "--for=" + condition}
	if namespace != "" && !isClusterScoped(kind) {
		args = append(args, "-n", namespace)
	}
	if timeout > 0 {
		args = append(args, "--timeout="+timeout.String())
	}
	stdout, stderr, exit, err := c.run(ctx, t, nil, args...)
	if err != nil {
		return "", errcode.Wrap(errcode.CodeUnavailable, "kubectl unavailable", err)
	}
	if exit != 0 {
		return string(stdout), kubectlError(args, exit, stderr)
	}
	return string(stdout), nil
}

// CheckResult is one deployment readiness check.
type CheckResult struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Desired   int    `json:"desired"`
	Ready     int    `json:"ready"`
	Available bool   `json:"available"`
	Message   string `json:"message,omitempty"`
}

// CheckWorkloads checks every workload declared in manifests for readiness.
func (c *Client) CheckWorkloads(ctx context.Context, t Target, docs []map[string]any) []CheckResult {
	var out []CheckResult
	for _, d := range docs {
		kind := nestedString(d, "kind")
		name := nestedString(d, "metadata", "name")
		ns := nestedString(d, "metadata", "namespace")
		lk := strings.ToLower(kind)
		if lk != "deployment" && lk != "statefulset" && lk != "daemonset" {
			continue
		}
		item := CheckResult{Kind: kind, Namespace: ns, Name: name}
		res, err := c.Get(ctx, t, ResourceRef{Kind: kind, Name: name, Namespace: ns})
		if err != nil {
			item.Message = err.Error()
			out = append(out, item)
			continue
		}
		if len(res.Items) == 0 {
			item.Message = "resource not found"
			out = append(out, item)
			continue
		}
		obj := res.Items[0]
		switch lk {
		case "deployment":
			desired := nestedInt(obj, "spec", "replicas")
			if desired == 0 && nestedMap(obj, "spec")["replicas"] == nil {
				desired = 1
			}
			item.Desired = desired
			item.Ready = nestedInt(obj, "status", "readyReplicas")
			avail := nestedInt(obj, "status", "availableReplicas")
			item.Available = desired == 0 || (item.Ready >= desired && avail >= desired)
		case "statefulset":
			item.Desired = nestedInt(obj, "spec", "replicas")
			item.Ready = nestedInt(obj, "status", "readyReplicas")
			item.Available = item.Ready >= item.Desired
		case "daemonset":
			item.Desired = nestedInt(obj, "status", "desiredNumberScheduled")
			item.Ready = nestedInt(obj, "status", "numberReady")
			item.Available = item.Ready >= item.Desired
		}
		if !item.Available {
			item.Message = fmt.Sprintf("ready %d/%d", item.Ready, item.Desired)
		}
		out = append(out, item)
	}
	return out
}

// CollectFailure gathers unhealthy pods and warning events after a failed
// deploy so the caller can show evidence.
func (c *Client) CollectFailure(ctx context.Context, t Target, namespace string) ([]PodRef, []map[string]any) {
	var unhealthy []PodRef
	if pods, err := c.Pods(ctx, t, namespace, "", false); err == nil {
		for _, p := range pods {
			if p.Phase != "Running" || !p.Ready || p.RestartCount > 0 {
				unhealthy = append(unhealthy, p)
			}
		}
	}
	res, _ := c.Get(ctx, t, ResourceRef{Kind: "events", Namespace: namespace, FieldSelector: "type=Warning"})
	return unhealthy, res.Items
}

// ConfigMapInfo is the non-secret content of a ConfigMap.
type ConfigMapInfo struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace"`
	Data            map[string]string `json:"data"`
	BinaryData      []string          `json:"binary_data,omitempty"`
	Labels          map[string]string `json:"labels,omitempty"`
	Annotations     map[string]string `json:"annotations,omitempty"`
	ResourceVersion string            `json:"resource_version,omitempty"`
	Immutable       bool              `json:"immutable,omitempty"`
	CreatedAt       string            `json:"created_at,omitempty"`
}

func configMapFromObject(obj map[string]any) ConfigMapInfo {
	cm := ConfigMapInfo{
		Name:            nestedString(obj, "metadata", "name"),
		Namespace:       nestedString(obj, "metadata", "namespace"),
		Data:            stringMap(nestedMap(obj, "data")),
		Labels:          stringMap(nestedMap(obj, "metadata", "labels")),
		Annotations:     stringMap(nestedMap(obj, "metadata", "annotations")),
		ResourceVersion: nestedString(obj, "metadata", "resourceVersion"),
		CreatedAt:       nestedString(obj, "metadata", "creationTimestamp"),
	}
	if b, _ := nestedMap(obj, "immutable")["immutable"].(bool); b {
		cm.Immutable = true
	}
	for k := range nestedMap(obj, "binaryData") {
		cm.BinaryData = append(cm.BinaryData, k)
	}
	sort.Strings(cm.BinaryData)
	if cm.Data == nil {
		cm.Data = map[string]string{}
	}
	return cm
}

// ConfigMaps lists ConfigMaps (or one when name is set).
func (c *Client) ConfigMaps(ctx context.Context, t Target, namespace, name string) ([]ConfigMapInfo, error) {
	res, err := c.Get(ctx, t, ResourceRef{Kind: "configmaps", Name: name, Namespace: namespace})
	if err != nil {
		return nil, err
	}
	out := make([]ConfigMapInfo, 0, len(res.Items))
	for _, it := range res.Items {
		out = append(out, configMapFromObject(it))
	}
	return out, nil
}

// EditConfigMap replaces the ConfigMap data. When expectedResourceVersion is
// set the patch carries a resourceVersion precondition (optimistic lock).
func (c *Client) EditConfigMap(ctx context.Context, t Target, namespace, name string, data map[string]string, expectedResourceVersion string) (ConfigMapInfo, error) {
	if name == "" {
		return ConfigMapInfo{}, newErr(errcode.CodeInvalidArgument, "configmap name is required")
	}
	if data == nil {
		data = map[string]string{}
	}
	meta := map[string]any{}
	if expectedResourceVersion != "" {
		meta["resourceVersion"] = expectedResourceVersion
	}
	// Merge-patch cannot delete keys by omission; set removed keys to null so
	// the edited data is the complete new document.
	current, err := c.ConfigMaps(ctx, t, namespace, name)
	if err != nil {
		return ConfigMapInfo{}, err
	}
	if len(current) == 0 {
		return ConfigMapInfo{}, newErr(errcode.CodeNotFound, "configmap %q not found", name)
	}
	patchData := map[string]any{}
	for k, v := range data {
		patchData[k] = v
	}
	for k := range current[0].Data {
		if _, ok := data[k]; !ok {
			patchData[k] = nil
		}
	}
	patch := map[string]any{"data": patchData}
	if expectedResourceVersion != "" {
		patch["metadata"] = meta
	}
	body, _ := json.Marshal(patch)
	if _, err := c.Patch(ctx, t, namespace, "configmap", name, "merge", body); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "conflict") {
			return ConfigMapInfo{}, errcode.New(errcode.CodeFileConflict, err.Error())
		}
		return ConfigMapInfo{}, err
	}
	list, err := c.ConfigMaps(ctx, t, namespace, name)
	if err != nil {
		return ConfigMapInfo{}, err
	}
	if len(list) == 0 {
		return ConfigMapInfo{}, newErr(errcode.CodeNotFound, "configmap %q not found after edit", name)
	}
	return list[0], nil
}

// ConfigMapChange reports an edited key.
type ConfigMapChange struct {
	Key    string `json:"key"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// ConfigMapDiff compares two ConfigMaps.
type ConfigMapDiff struct {
	A       string            `json:"a"`
	B       string            `json:"b"`
	OnlyA   []string          `json:"only_in_a,omitempty"`
	OnlyB   []string          `json:"only_in_b,omitempty"`
	Changed []ConfigMapChange `json:"changed,omitempty"`
	Equal   bool              `json:"equal"`
}

// CompareConfigMaps compares the data of two ConfigMaps in a namespace.
func (c *Client) CompareConfigMaps(ctx context.Context, t Target, namespace, a, b string) (ConfigMapDiff, error) {
	la, err := c.ConfigMaps(ctx, t, namespace, a)
	if err != nil {
		return ConfigMapDiff{}, err
	}
	lb, err := c.ConfigMaps(ctx, t, namespace, b)
	if err != nil {
		return ConfigMapDiff{}, err
	}
	if len(la) == 0 || len(lb) == 0 {
		return ConfigMapDiff{}, newErr(errcode.CodeNotFound, "configmap not found")
	}
	return diffConfigMaps(la[0], lb[0]), nil
}

func diffConfigMaps(a, b ConfigMapInfo) ConfigMapDiff {
	d := ConfigMapDiff{A: a.Name, B: b.Name}
	for k, va := range a.Data {
		vb, ok := b.Data[k]
		if !ok {
			d.OnlyA = append(d.OnlyA, k)
		} else if va != vb {
			d.Changed = append(d.Changed, ConfigMapChange{Key: k, Before: va, After: vb})
		}
	}
	for k := range b.Data {
		if _, ok := a.Data[k]; !ok {
			d.OnlyB = append(d.OnlyB, k)
		}
	}
	sort.Strings(d.OnlyA)
	sort.Strings(d.OnlyB)
	sort.Slice(d.Changed, func(i, j int) bool { return d.Changed[i].Key < d.Changed[j].Key })
	d.Equal = len(d.OnlyA) == 0 && len(d.OnlyB) == 0 && len(d.Changed) == 0
	return d
}

// ConfigMapRef describes how a workload or pod references a ConfigMap.
type ConfigMapRef struct {
	ResourceKind string `json:"resource_kind"`
	ResourceName string `json:"resource_name"`
	Pod          string `json:"pod,omitempty"`
	Reference    string `json:"reference"` // volume | envFrom | env
	Key          string `json:"key,omitempty"`
}

// ConfigMapReferences scans workloads and pods in namespace for references to
// the named ConfigMap.
func (c *Client) ConfigMapReferences(ctx context.Context, t Target, namespace, name string) ([]ConfigMapRef, error) {
	var refs []ConfigMapRef
	for _, kind := range []string{"deployments", "statefulsets", "daemonsets"} {
		res, err := c.Get(ctx, t, ResourceRef{Kind: kind, Namespace: namespace})
		if err != nil {
			return nil, err
		}
		for _, obj := range res.Items {
			rname := nestedString(obj, "metadata", "name")
			podSpec := nestedMap(obj, "spec", "template", "spec")
			refs = append(refs, scanPodSpec(kind, rname, "", podSpec, name)...)
		}
	}
	res, err := c.Get(ctx, t, ResourceRef{Kind: "pods", Namespace: namespace})
	if err != nil {
		return nil, err
	}
	for _, obj := range res.Items {
		refs = append(refs, scanPodSpec("pod", nestedString(obj, "metadata", "name"), nestedString(obj, "metadata", "name"), nestedMap(obj, "spec"), name)...)
	}
	return refs, nil
}

func scanPodSpec(kind, name, pod string, spec map[string]any, target string) []ConfigMapRef {
	var refs []ConfigMapRef
	add := func(reference, key string) {
		refs = append(refs, ConfigMapRef{ResourceKind: kind, ResourceName: name, Pod: pod, Reference: reference, Key: key})
	}
	for _, v := range nestedSlice(spec, "volumes") {
		m, _ := v.(map[string]any)
		if m == nil {
			continue
		}
		if cm, ok := m["configMap"].(map[string]any); ok {
			if cm["name"] == target {
				add("volume", fmt.Sprint(m["name"]))
			}
		}
		if proj, ok := m["projected"].(map[string]any); ok {
			for _, s := range nestedSlice(proj, "sources") {
				sm, _ := s.(map[string]any)
				if cm, ok := sm["configMap"].(map[string]any); ok && cm["name"] == target {
					add("volume", fmt.Sprint(m["name"]))
				}
			}
		}
	}
	for _, ck := range []string{"containers", "initContainers", "ephemeralContainers"} {
		for _, cv := range nestedSlice(spec, ck) {
			cm, _ := cv.(map[string]any)
			if cm == nil {
				continue
			}
			for _, ef := range nestedSlice(cm, "envFrom") {
				em, _ := ef.(map[string]any)
				if ref, ok := em["configMapRef"].(map[string]any); ok && ref["name"] == target {
					add("envFrom", fmt.Sprint(em["prefix"]))
				}
			}
			for _, ev := range nestedSlice(cm, "env") {
				em, _ := ev.(map[string]any)
				vf, _ := em["valueFrom"].(map[string]any)
				if ref, ok := vf["configMapKeyRef"].(map[string]any); ok && ref["name"] == target {
					add("env", fmt.Sprint(em["name"]))
				}
			}
		}
	}
	return refs
}

// SecretMeta exposes Secret metadata and key names only; values are never
// decoded or returned (Q114).
type SecretMeta struct {
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Type      string   `json:"type,omitempty"`
	Keys      []string `json:"keys"`
	CreatedAt string   `json:"created_at,omitempty"`
}

// SecretMetadata lists Secret metadata without data.
func (c *Client) SecretMetadata(ctx context.Context, t Target, namespace, name string) ([]SecretMeta, error) {
	res, err := c.Get(ctx, t, ResourceRef{Kind: "secrets", Name: name, Namespace: namespace})
	if err != nil {
		return nil, err
	}
	out := make([]SecretMeta, 0, len(res.Items))
	for _, it := range res.Items {
		m := SecretMeta{
			Name:      nestedString(it, "metadata", "name"),
			Namespace: nestedString(it, "metadata", "namespace"),
			Type:      nestedString(it, "type"),
			CreatedAt: nestedString(it, "metadata", "creationTimestamp"),
		}
		for k := range nestedMap(it, "data") {
			m.Keys = append(m.Keys, k)
		}
		sort.Strings(m.Keys)
		out = append(out, m)
	}
	return out, nil
}

// SecretValues reports values for a Secret; it is never exposed by default and
// exists only so callers can explicitly refuse.
func SecretValues(meta SecretMeta) error {
	return newErr(errcode.CodePermissionDenied, "secret %s/%s data is hidden by default; only metadata is available", meta.Namespace, meta.Name)
}
