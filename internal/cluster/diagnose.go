package cluster

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"mssh/internal/errcode"
)

// Finding is one evidence-backed diagnosis item.
type Finding struct {
	Severity string   `json:"severity"` // critical | warning | info
	Code     string   `json:"code"`
	Summary  string   `json:"summary"`
	Evidence []string `json:"evidence,omitempty"`
}

// PodDiagnosis collects events, exit/restart history, logs, probes, resources,
// mounts and node evidence for one pod. Missing metrics are reported as
// missing, never as healthy.
type PodDiagnosis struct {
	Namespace  string            `json:"namespace"`
	Pod        string            `json:"pod"`
	UID        string            `json:"uid,omitempty"`
	Node       string            `json:"node,omitempty"`
	Phase      string            `json:"phase,omitempty"`
	Containers []ContainerStatus `json:"containers,omitempty"`
	Conditions []Condition       `json:"conditions,omitempty"`
	Logs       []PodLogsResult   `json:"logs,omitempty"`
	Previous   []PodLogsResult   `json:"previous_logs,omitempty"`
	Events     []map[string]any  `json:"events,omitempty"`
	Mounts     []string          `json:"mounts,omitempty"`
	NodeInfo   map[string]any    `json:"node_info,omitempty"`
	Findings   []Finding         `json:"findings"`
	Missing    []string          `json:"missing,omitempty"`
}

// ContainerStatus captures exit and restart facts.
type ContainerStatus struct {
	Name         string `json:"name"`
	Init         bool   `json:"init,omitempty"`
	Ready        bool   `json:"ready"`
	Restarts     int    `json:"restarts"`
	State        string `json:"state,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Message      string `json:"message,omitempty"`
	ExitCode     *int   `json:"exit_code,omitempty"`
	Signal       *int   `json:"signal,omitempty"`
	LastState    string `json:"last_state,omitempty"`
	LastReason   string `json:"last_reason,omitempty"`
	LastExitCode *int   `json:"last_exit_code,omitempty"`
	LastSignal   *int   `json:"last_signal,omitempty"`
	Image        string `json:"image,omitempty"`
}

// Condition is a pod/node condition.
type Condition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// DiagnosePod gathers evidence for one pod.
func (c *Client) DiagnosePod(ctx context.Context, t Target, namespace, pod string) (PodDiagnosis, error) {
	if pod == "" {
		return PodDiagnosis{}, errcode.New(errcode.CodeInvalidArgument, "pod is required")
	}
	res, err := c.Get(ctx, t, ResourceRef{Kind: "pod", Name: pod, Namespace: namespace})
	if err != nil {
		return PodDiagnosis{}, err
	}
	if len(res.Items) == 0 {
		return PodDiagnosis{}, errcode.New(errcode.CodeNotFound, "pod not found: "+pod)
	}
	obj := res.Items[0]
	ns := nestedString(obj, "metadata", "namespace")
	pr := podFromObject(obj)
	diag := PodDiagnosis{Namespace: ns, Pod: pr.Name, UID: pr.UID, Node: pr.Node, Phase: pr.Phase}

	specByContainer := map[string]map[string]any{}
	for _, ck := range []string{"containers", "initContainers"} {
		for _, cv := range nestedSlice(obj, "spec", ck) {
			m, _ := cv.(map[string]any)
			if m == nil {
				continue
			}
			if name, ok := m["name"].(string); ok {
				specByContainer[name] = m
			}
		}
	}
	for _, ck := range []string{"initContainerStatuses", "containerStatuses"} {
		for _, sv := range nestedSlice(obj, "status", ck) {
			m, _ := sv.(map[string]any)
			if m == nil {
				continue
			}
			cs := containerStatusFrom(m, ck == "initContainerStatuses")
			if spec, ok := specByContainer[cs.Name]; ok {
				if img, ok := spec["image"].(string); ok {
					cs.Image = img
				}
			}
			diag.Containers = append(diag.Containers, cs)
		}
	}
	for _, cv := range nestedSlice(obj, "status", "conditions") {
		m, _ := cv.(map[string]any)
		if m == nil {
			continue
		}
		diag.Conditions = append(diag.Conditions, Condition{Type: fmtString(m["type"]), Status: fmtString(m["status"]), Reason: fmtString(m["reason"]), Message: fmtString(m["message"])})
	}
	for _, vv := range nestedSlice(obj, "spec", "volumes") {
		m, _ := vv.(map[string]any)
		if m == nil {
			continue
		}
		name := fmtString(m["name"])
		switch {
		case m["configMap"] != nil:
			diag.Mounts = append(diag.Mounts, "volume "+name+" <- configMap "+nestedString(m, "configMap", "name"))
		case m["secret"] != nil:
			diag.Mounts = append(diag.Mounts, "volume "+name+" <- secret "+nestedString(m, "secret", "secretName"))
		case m["persistentVolumeClaim"] != nil:
			diag.Mounts = append(diag.Mounts, "volume "+name+" <- pvc "+nestedString(m, "persistentVolumeClaim", "claimName"))
		case m["projected"] != nil:
			diag.Mounts = append(diag.Mounts, "volume "+name+" <- projected")
		default:
			diag.Mounts = append(diag.Mounts, "volume "+name)
		}
	}
	for _, ck := range []string{"containers", "initContainers"} {
		for _, cv := range nestedSlice(obj, "spec", ck) {
			m, _ := cv.(map[string]any)
			if m == nil {
				continue
			}
			for _, mv := range nestedSlice(m, "volumeMounts") {
				mm, _ := mv.(map[string]any)
				if mm != nil {
					diag.Mounts = append(diag.Mounts, fmtString(m["name"])+" mounts "+fmtString(mm["mountPath"])+" (from "+fmtString(mm["name"])+")")
				}
			}
		}
	}
	// Events.
	if ev, err := c.Get(ctx, t, ResourceRef{Kind: "events", Namespace: ns, FieldSelector: "involvedObject.name=" + pr.Name}); err == nil {
		diag.Events = ev.Items
	} else {
		diag.Missing = append(diag.Missing, "events: "+err.Error())
	}
	// Logs: current and previous per container, with explicit errors kept.
	for _, cs := range diag.Containers {
		if cs.Init {
			continue
		}
		cur := PodLogsResult{Pod: pr.Name, Namespace: ns, UID: pr.UID, RestartCount: int32(cs.Restarts), Container: cs.Name}
		if text, err := c.Logs(ctx, t, ns, pr.Name, LogsOptions{Container: cs.Name, Tail: 100}); err != nil {
			cur.Error = err.Error()
			diag.Missing = append(diag.Missing, "logs "+cs.Name+": "+err.Error())
		} else {
			cur.Text = text
		}
		diag.Logs = append(diag.Logs, cur)
		if cs.Restarts > 0 || cs.LastReason != "" {
			prev := PodLogsResult{Pod: pr.Name, Namespace: ns, UID: pr.UID, RestartCount: int32(cs.Restarts), Container: cs.Name, Previous: true}
			if text, err := c.Logs(ctx, t, ns, pr.Name, LogsOptions{Container: cs.Name, Previous: true, Tail: 100}); err != nil {
				prev.Error = err.Error()
			} else {
				prev.Text = text
			}
			diag.Previous = append(diag.Previous, prev)
		}
	}
	// Node evidence.
	if pr.Node != "" {
		if node, err := c.Get(ctx, t, ResourceRef{Kind: "node", Name: pr.Node}); err == nil && len(node.Items) > 0 {
			n := node.Items[0]
			info := map[string]any{"name": pr.Node, "conditions": nestedSlice(n, "status", "conditions"), "capacity": nestedMap(n, "status", "capacity"), "allocatable": nestedMap(n, "status", "allocatable")}
			// Keep node conditions compact.
			var conds []Condition
			for _, cv := range nestedSlice(n, "status", "conditions") {
				m, _ := cv.(map[string]any)
				if m != nil {
					conds = append(conds, Condition{Type: fmtString(m["type"]), Status: fmtString(m["status"]), Reason: fmtString(m["reason"]), Message: fmtString(m["message"])})
				}
			}
			info["conditions"] = conds
			diag.NodeInfo = info
			for _, cond := range conds {
				if cond.Type == "Ready" && cond.Status != "True" {
					diag.Findings = append(diag.Findings, Finding{Severity: "critical", Code: "NODE_NOT_READY", Summary: fmt.Sprintf("node %s is not Ready", pr.Node), Evidence: []string{cond.Reason + " " + cond.Message}})
				}
			}
		} else if err != nil {
			diag.Missing = append(diag.Missing, "node "+pr.Node+": "+err.Error())
		}
	}
	// Metrics: kubectl top missing is explicit.
	if _, _, _, err := c.run(ctx, t, nil, "top", "pod", pr.Name, "-n", ns, "--no-headers"); err != nil {
		diag.Missing = append(diag.Missing, "metrics: kubectl top unavailable")
	} else if out, _, exit, err := c.run(ctx, t, nil, "top", "pod", pr.Name, "-n", ns, "--no-headers"); err != nil || exit != 0 {
		_ = out
		diag.Missing = append(diag.Missing, "metrics: kubectl top returned no data")
	}
	diag.Findings = append(diag.Findings, diagnoseFindings(pr, diag)...)
	if len(diag.Findings) == 0 {
		diag.Findings = append(diag.Findings, Finding{Severity: "info", Code: "NO_ANOMALY_DETECTED", Summary: "no known anomaly detected from collected evidence", Evidence: []string{fmt.Sprintf("phase=%s ready=%v restarts=%d", pr.Phase, pr.Ready, pr.RestartCount)}})
	}
	return diag, nil
}

func containerStatusFrom(m map[string]any, init bool) ContainerStatus {
	cs := ContainerStatus{Name: fmtString(m["name"]), Init: init, Ready: m["ready"] == true, Restarts: intFrom(m["restartCount"])}
	state := nestedMap(m, "state")
	if w, ok := state["waiting"].(map[string]any); ok {
		cs.State, cs.Reason, cs.Message = "waiting", fmtString(w["reason"]), fmtString(w["message"])
	} else if t, ok := state["terminated"].(map[string]any); ok {
		cs.State, cs.Reason, cs.Message = "terminated", fmtString(t["reason"]), fmtString(t["message"])
		code := intFrom(t["exitCode"])
		cs.ExitCode = &code
		if s, ok := t["signal"]; ok {
			sig := intFrom(s)
			cs.Signal = &sig
		}
	} else if state["running"] != nil {
		cs.State = "running"
	}
	last := nestedMap(m, "lastState")
	if t, ok := last["terminated"].(map[string]any); ok {
		cs.LastState, cs.LastReason = "terminated", fmtString(t["reason"])
		code := intFrom(t["exitCode"])
		cs.LastExitCode = &code
		if s, ok := t["signal"]; ok {
			sig := intFrom(s)
			cs.LastSignal = &sig
		}
	} else if w, ok := last["waiting"].(map[string]any); ok {
		cs.LastState, cs.LastReason = "waiting", fmtString(w["reason"])
	}
	return cs
}

func intFrom(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case float64:
		return int(x)
	}
	return 0
}

func diagnoseFindings(pr PodRef, diag PodDiagnosis) []Finding {
	var out []Finding
	for _, cs := range diag.Containers {
		prefix := "container " + cs.Name + ": "
		switch {
		case cs.Reason == "CrashLoopBackOff" || (cs.LastReason == "Error" && cs.Restarts >= 3):
			ev := []string{}
			if cs.LastExitCode != nil {
				ev = append(ev, fmt.Sprintf("last exit code %d", *cs.LastExitCode))
			}
			ev = append(ev, fmt.Sprintf("restart count %d", cs.Restarts))
			out = append(out, Finding{Severity: "critical", Code: "CRASH_LOOP_BACK_OFF", Summary: prefix + "repeated crashes", Evidence: ev})
		case strings.Contains(cs.Reason, "ImagePull") || strings.Contains(cs.Reason, "ErrImagePull") || strings.Contains(cs.Reason, "InvalidImageName"):
			out = append(out, Finding{Severity: "critical", Code: "IMAGE_PULL_FAILED", Summary: prefix + "image cannot be pulled", Evidence: []string{cs.Reason + " " + cs.Message}})
		case cs.LastReason == "OOMKilled":
			ev := []string{"last termination reason OOMKilled"}
			if cs.LastExitCode != nil {
				ev = append(ev, fmt.Sprintf("last exit code %d", *cs.LastExitCode))
			}
			out = append(out, Finding{Severity: "critical", Code: "OOM_KILLED", Summary: prefix + "killed by OOM", Evidence: ev})
		}
	}
	for _, cond := range diag.Conditions {
		if cond.Type == "PodScheduled" && cond.Status == "False" {
			out = append(out, Finding{Severity: "critical", Code: "POD_UNSCHEDULABLE", Summary: "pod cannot be scheduled", Evidence: []string{cond.Reason + " " + cond.Message}})
		}
	}
	for _, ev := range diag.Events {
		reason := nestedString(ev, "reason")
		msg := nestedString(ev, "message")
		low := strings.ToLower(reason + " " + msg)
		switch {
		case strings.Contains(low, "failedscheduling"):
			out = append(out, Finding{Severity: "critical", Code: "FAILED_SCHEDULING", Summary: "scheduler rejected the pod", Evidence: []string{reason + ": " + msg}})
		case strings.Contains(low, "unhealthy"):
			out = append(out, Finding{Severity: "warning", Code: "PROBE_FAILED", Summary: "liveness/readiness probe failed", Evidence: []string{reason + ": " + msg}})
		case strings.Contains(low, "backoff") && strings.Contains(low, "restart"):
			out = append(out, Finding{Severity: "warning", Code: "RESTART_BACKOFF", Summary: "container restart backoff", Evidence: []string{reason + ": " + msg}})
		}
	}
	if pr.RestartCount >= 5 {
		out = append(out, Finding{Severity: "warning", Code: "MANY_RESTARTS", Summary: fmt.Sprintf("pod restarted %d times", pr.RestartCount)})
	}
	return dedupeFindings(out)
}

func dedupeFindings(in []Finding) []Finding {
	seen := map[string]bool{}
	var out []Finding
	for _, f := range in {
		key := f.Code + "|" + f.Summary
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, f)
	}
	return out
}

// InspectionItem is one check outcome. Checked=false marks an unchecked area.
type InspectionItem struct {
	Category  string `json:"category"`
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Status    string `json:"status"` // ok | warning | critical | unchecked
	Details   string `json:"details,omitempty"`
}

// InspectionResult is a scoped namespace health report.
type InspectionResult struct {
	Namespace   string           `json:"namespace"`
	GeneratedAt string           `json:"generated_at"`
	Items       []InspectionItem `json:"items"`
	Unchecked   []string         `json:"unchecked,omitempty"`
	Findings    []Finding        `json:"findings,omitempty"`
}

// InspectNamespace checks replicas, readiness, restarts, warning events,
// storage, resources and endpoints. Areas that could not be checked are listed
// in Unchecked instead of being reported healthy.
func (c *Client) InspectNamespace(ctx context.Context, t Target, namespace string) (InspectionResult, error) {
	res := InspectionResult{Namespace: namespace, GeneratedAt: time.Now().UTC().Format(time.RFC3339)}
	unchecked := func(category string, err error) {
		res.Unchecked = append(res.Unchecked, category+": "+err.Error())
		res.Items = append(res.Items, InspectionItem{Category: category, Status: "unchecked", Details: err.Error()})
	}
	// Workloads.
	for _, kind := range []string{"deployments", "statefulsets", "daemonsets"} {
		lst, err := c.Get(ctx, t, ResourceRef{Kind: kind, Namespace: namespace})
		if err != nil {
			unchecked(kind, err)
			continue
		}
		for _, obj := range lst.Items {
			name := nestedString(obj, "metadata", "name")
			item := InspectionItem{Category: "workload", Name: name, Namespace: namespace, Status: "ok"}
			switch kind {
			case "deployments":
				desired := nestedInt(obj, "spec", "replicas")
				if desired == 0 && nestedMap(obj, "spec")["replicas"] == nil {
					desired = 1
				}
				ready := nestedInt(obj, "status", "readyReplicas")
				avail := nestedInt(obj, "status", "availableReplicas")
				item.Details = fmt.Sprintf("ready %d/%d available %d", ready, desired, avail)
				if ready < desired || avail < desired {
					item.Status = "critical"
					res.Findings = append(res.Findings, Finding{Severity: "critical", Code: "REPLICAS_UNAVAILABLE", Summary: fmt.Sprintf("deployment %s ready %d/%d", name, ready, desired)})
				}
			case "statefulsets":
				desired := nestedInt(obj, "spec", "replicas")
				ready := nestedInt(obj, "status", "readyReplicas")
				item.Details = fmt.Sprintf("ready %d/%d", ready, desired)
				if ready < desired {
					item.Status = "critical"
					res.Findings = append(res.Findings, Finding{Severity: "critical", Code: "REPLICAS_UNAVAILABLE", Summary: fmt.Sprintf("statefulset %s ready %d/%d", name, ready, desired)})
				}
			case "daemonsets":
				desired := nestedInt(obj, "status", "desiredNumberScheduled")
				ready := nestedInt(obj, "status", "numberReady")
				item.Details = fmt.Sprintf("ready %d/%d", ready, desired)
				if ready < desired {
					item.Status = "critical"
					res.Findings = append(res.Findings, Finding{Severity: "critical", Code: "REPLICAS_UNAVAILABLE", Summary: fmt.Sprintf("daemonset %s ready %d/%d", name, ready, desired)})
				}
			}
			res.Items = append(res.Items, item)
		}
	}
	// Pods: Ready and restarts.
	if pods, err := c.Pods(ctx, t, namespace, "", false); err != nil {
		unchecked("pods", err)
	} else {
		for _, p := range pods {
			item := InspectionItem{Category: "pod", Name: p.Name, Namespace: namespace, Status: "ok", Details: fmt.Sprintf("phase=%s ready=%v restarts=%d", p.Phase, p.Ready, p.RestartCount)}
			if !p.Ready || p.RestartCount > 0 || p.Phase != "Running" {
				item.Status = "warning"
				if !p.Ready || p.Phase == "Pending" {
					item.Status = "critical"
				}
				res.Findings = append(res.Findings, Finding{Severity: item.Status, Code: "POD_UNHEALTHY", Summary: fmt.Sprintf("pod %s phase=%s ready=%v restarts=%d", p.Name, p.Phase, p.Ready, p.RestartCount)})
			}
			res.Items = append(res.Items, item)
		}
	}
	// Warning events (alert source).
	if ev, err := c.Get(ctx, t, ResourceRef{Kind: "events", Namespace: namespace, FieldSelector: "type=Warning"}); err != nil {
		unchecked("alerts", err)
	} else {
		counts := map[string]int{}
		for _, e := range ev.Items {
			counts[nestedString(e, "reason")]++
		}
		if len(counts) == 0 {
			res.Items = append(res.Items, InspectionItem{Category: "alerts", Name: "warning-events", Status: "ok", Details: "no warning events observed in this namespace"})
		} else {
			keys := make([]string, 0, len(counts))
			for k := range counts {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			var parts []string
			for _, k := range keys {
				parts = append(parts, fmt.Sprintf("%s=%d", k, counts[k]))
			}
			res.Items = append(res.Items, InspectionItem{Category: "alerts", Name: "warning-events", Status: "warning", Details: strings.Join(parts, ", ")})
			res.Findings = append(res.Findings, Finding{Severity: "warning", Code: "WARNING_EVENTS", Summary: "warning events present in namespace", Evidence: parts})
		}
	}
	// Storage.
	if pvcs, err := c.Get(ctx, t, ResourceRef{Kind: "persistentvolumeclaims", Namespace: namespace}); err != nil {
		unchecked("storage", err)
	} else {
		for _, obj := range pvcs.Items {
			name := nestedString(obj, "metadata", "name")
			phase := nestedString(obj, "status", "phase")
			capacity := nestedString(obj, "status", "capacity", "storage")
			storageClass := nestedString(obj, "spec", "storageClassName")
			item := InspectionItem{Category: "storage", Name: name, Namespace: namespace, Status: "ok", Details: fmt.Sprintf("phase=%s capacity=%s class=%s", phase, capacity, storageClass)}
			if phase != "Bound" {
				item.Status = "critical"
				res.Findings = append(res.Findings, Finding{Severity: "critical", Code: "PVC_UNBOUND", Summary: fmt.Sprintf("pvc %s is %s", name, phase)})
			}
			res.Items = append(res.Items, item)
		}
	}
	// Endpoints.
	if eps, err := c.Get(ctx, t, ResourceRef{Kind: "endpoints", Namespace: namespace}); err != nil {
		unchecked("endpoints", err)
	} else {
		for _, obj := range eps.Items {
			name := nestedString(obj, "metadata", "name")
			subsets := nestedSlice(obj, "subsets")
			item := InspectionItem{Category: "endpoints", Name: name, Namespace: namespace, Status: "ok", Details: fmt.Sprintf("subsets=%d", len(subsets))}
			if len(subsets) == 0 {
				item.Status = "warning"
				res.Findings = append(res.Findings, Finding{Severity: "warning", Code: "ENDPOINTS_EMPTY", Summary: fmt.Sprintf("endpoints %s has no ready addresses", name)})
			}
			res.Items = append(res.Items, item)
		}
	}
	// Resources: node capacity and allocation.
	if nodes, err := c.Get(ctx, t, ResourceRef{Kind: "nodes"}); err != nil {
		unchecked("resources", err)
	} else {
		for _, obj := range nodes.Items {
			name := nestedString(obj, "metadata", "name")
			ready := "unknown"
			for _, cv := range nestedSlice(obj, "status", "conditions") {
				m, _ := cv.(map[string]any)
				if m != nil && fmtString(m["type"]) == "Ready" {
					ready = fmtString(m["status"])
				}
			}
			item := InspectionItem{Category: "resources", Name: name, Status: "ok", Details: fmt.Sprintf("node ready=%s allocatable.cpu=%s allocatable.memory=%s", ready, nestedString(obj, "status", "allocatable", "cpu"), nestedString(obj, "status", "allocatable", "memory"))}
			if ready != "True" {
				item.Status = "critical"
				res.Findings = append(res.Findings, Finding{Severity: "critical", Code: "NODE_NOT_READY", Summary: "node " + name + " Ready=" + ready})
			}
			res.Items = append(res.Items, item)
		}
	}
	// Metrics.
	if out, stderr, exit, err := c.run(ctx, t, nil, "top", "pods", "-n", namespace, "--no-headers"); err != nil || exit != 0 || strings.TrimSpace(string(out)) == "" {
		reason := "metrics-server unavailable"
		if err != nil {
			reason = err.Error()
		} else if strings.TrimSpace(string(stderr)) != "" {
			reason = strings.TrimSpace(string(stderr))
		} else if exit == 0 {
			reason = "kubectl top returned no rows"
		}
		res.Unchecked = append(res.Unchecked, "metrics: "+reason)
		res.Items = append(res.Items, InspectionItem{Category: "metrics", Status: "unchecked", Details: reason})
	} else {
		res.Items = append(res.Items, InspectionItem{Category: "metrics", Name: "pods", Status: "ok", Details: fmt.Sprintf("%d pods reported by kubectl top", len(strings.Split(strings.TrimSpace(string(out)), "\n")))})
	}
	return res, nil
}

// IngressTrace describes the chain Ingress -> Service -> Pods -> config,
// storage and node.
type IngressTrace struct {
	Namespace string      `json:"namespace"`
	Ingress   string      `json:"ingress,omitempty"`
	Service   string      `json:"service,omitempty"`
	Chain     []Relation  `json:"chain"`
	Nodes     []TraceNode `json:"nodes"`
	Issues    []Finding   `json:"issues,omitempty"`
}

// Relation is one edge in the trace.
type Relation struct {
	From    string `json:"from"`
	Rel     string `json:"rel"`
	To      string `json:"to"`
	Details string `json:"details,omitempty"`
}

// TraceNode is one linked object.
type TraceNode struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
	Details   string `json:"details,omitempty"`
	Missing   bool   `json:"missing,omitempty"`
}

// TraceIngress builds the relationship chain from an Ingress (or Service) to
// backends, config, storage and nodes.
func (c *Client) TraceIngress(ctx context.Context, t Target, namespace, ingressName, serviceName string) (IngressTrace, error) {
	if ingressName == "" && serviceName == "" {
		return IngressTrace{}, errcode.New(errcode.CodeInvalidArgument, "ingress or service name is required")
	}
	tr := IngressTrace{Namespace: namespace}
	type svcPort struct{ name, port string }
	services := map[string][]svcPort{}
	if ingressName != "" {
		tr.Ingress = ingressName
		res, err := c.Get(ctx, t, ResourceRef{Kind: "ingress", Name: ingressName, Namespace: namespace})
		if err != nil {
			return tr, err
		}
		if len(res.Items) == 0 {
			return tr, errcode.New(errcode.CodeNotFound, "ingress not found: "+ingressName)
		}
		ing := res.Items[0]
		tr.Nodes = append(tr.Nodes, TraceNode{Kind: "Ingress", Name: ingressName, Namespace: namespace, Details: "class=" + nestedString(ing, "spec", "ingressClassName")})
		for _, rv := range nestedSlice(ing, "spec", "rules") {
			rm, _ := rv.(map[string]any)
			if rm == nil {
				continue
			}
			host := fmtString(rm["host"])
			for _, pv := range nestedSlice(rm, "http", "paths") {
				pm, _ := pv.(map[string]any)
				if pm == nil {
					continue
				}
				svc, _ := nestedMap(pm, "backend")["service"].(map[string]any)
				if svc == nil {
					continue
				}
				name := fmtString(svc["name"])
				port := ""
				if p, ok := svc["port"].(map[string]any); ok {
					port = fmtString(p["number"]) + fmtString(p["name"])
				}
				services[name] = append(services[name], svcPort{name: port})
				tr.Chain = append(tr.Chain, Relation{From: "Ingress/" + ingressName, Rel: "routes " + host + fmtString(pm["path"]) + " to", To: "Service/" + name, Details: "pathType=" + fmtString(pm["pathType"]) + " port=" + port})
			}
		}
		if len(services) == 0 {
			tr.Issues = append(tr.Issues, Finding{Severity: "warning", Code: "INGRESS_NO_BACKEND", Summary: "ingress has no service backend rules"})
		}
	}
	if serviceName != "" {
		services[serviceName] = append(services[serviceName], svcPort{})
	}
	for name := range services {
		tr.Service = name
		sres, err := c.Get(ctx, t, ResourceRef{Kind: "service", Name: name, Namespace: namespace})
		if err != nil || len(sres.Items) == 0 {
			msg := "service not found"
			if err != nil {
				msg = err.Error()
			}
			tr.Nodes = append(tr.Nodes, TraceNode{Kind: "Service", Name: name, Namespace: namespace, Missing: true, Details: msg})
			tr.Issues = append(tr.Issues, Finding{Severity: "critical", Code: "SERVICE_MISSING", Summary: "service " + name + " does not exist", Evidence: []string{msg}})
			continue
		}
		svc := sres.Items[0]
		tr.Nodes = append(tr.Nodes, TraceNode{Kind: "Service", Name: name, Namespace: namespace, Details: "type=" + nestedString(svc, "spec", "type") + " clusterIP=" + nestedString(svc, "spec", "clusterIP")})
		// Ports.
		for _, sp := range services[name] {
			matched := false
			var ports []string
			for _, pv := range nestedSlice(svc, "spec", "ports") {
				pm, _ := pv.(map[string]any)
				if pm == nil {
					continue
				}
				pname, pnum := fmtString(pm["name"]), fmtString(pm["port"])
				ports = append(ports, fmt.Sprintf("%s/%s->%s", pname, pnum, fmtString(pm["targetPort"])))
				if sp.name == "" || sp.name == pname || sp.name == pnum || sp.name == fmtString(pm["targetPort"]) {
					matched = true
				}
			}
			if sp.name != "" && !matched {
				tr.Issues = append(tr.Issues, Finding{Severity: "critical", Code: "SERVICE_PORT_MISMATCH", Summary: fmt.Sprintf("ingress backend port %s not found on service %s", sp.name, name), Evidence: ports})
			}
		}
		sel := stringMap(nestedMap(svc, "spec", "selector"))
		if len(sel) == 0 {
			tr.Issues = append(tr.Issues, Finding{Severity: "warning", Code: "SERVICE_NO_SELECTOR", Summary: "service " + name + " has no selector (manual endpoints)"})
			continue
		}
		pods, err := c.Pods(ctx, t, namespace, joinSelector(sel), false)
		if err != nil {
			tr.Issues = append(tr.Issues, Finding{Severity: "warning", Code: "PODS_UNREADABLE", Summary: "cannot list pods for service " + name, Evidence: []string{err.Error()}})
			continue
		}
		if len(pods) == 0 {
			tr.Issues = append(tr.Issues, Finding{Severity: "critical", Code: "SERVICE_NO_PODS", Summary: fmt.Sprintf("service %s selector %s matches no pods", name, joinSelector(sel))})
		}
		for _, p := range pods {
			tr.Chain = append(tr.Chain, Relation{From: "Service/" + name, Rel: "selects", To: "Pod/" + p.Name, Details: "phase=" + p.Phase + " ready=" + fmt.Sprintf("%v", p.Ready)})
			tr.Nodes = append(tr.Nodes, TraceNode{Kind: "Pod", Name: p.Name, Namespace: namespace, Details: fmt.Sprintf("node=%s uid=%s ready=%v restarts=%d", p.Node, p.UID, p.Ready, p.RestartCount)})
			if !p.Ready {
				tr.Issues = append(tr.Issues, Finding{Severity: "critical", Code: "POD_NOT_READY", Summary: fmt.Sprintf("backend pod %s is not ready", p.Name)})
			}
			if p.Node != "" {
				tr.Chain = append(tr.Chain, Relation{From: "Pod/" + p.Name, Rel: "scheduled on", To: "Node/" + p.Node})
				if node, err := c.Get(ctx, t, ResourceRef{Kind: "node", Name: p.Node}); err == nil && len(node.Items) > 0 {
					ready := ""
					for _, cv := range nestedSlice(node.Items[0], "status", "conditions") {
						m, _ := cv.(map[string]any)
						if m != nil && fmtString(m["type"]) == "Ready" {
							ready = fmtString(m["status"])
						}
					}
					tr.Nodes = append(tr.Nodes, TraceNode{Kind: "Node", Name: p.Node, Details: "Ready=" + ready})
					if ready != "True" {
						tr.Issues = append(tr.Issues, Finding{Severity: "critical", Code: "NODE_NOT_READY", Summary: "node " + p.Node + " is not Ready"})
					}
				}
			}
			// Config, secrets, storage referenced by the pod.
			pres, err := c.Get(ctx, t, ResourceRef{Kind: "pod", Name: p.Name, Namespace: namespace})
			if err != nil || len(pres.Items) == 0 {
				continue
			}
			obj := pres.Items[0]
			spec := nestedMap(obj, "spec")
			for _, vv := range nestedSlice(spec, "volumes") {
				vm, _ := vv.(map[string]any)
				if vm == nil {
					continue
				}
				if cm, ok := vm["configMap"].(map[string]any); ok {
					cname := fmtString(cm["name"])
					node := TraceNode{Kind: "ConfigMap", Name: cname, Namespace: namespace}
					if cres, err := c.ConfigMaps(ctx, t, namespace, cname); err != nil || len(cres) == 0 {
						node.Missing = true
						tr.Issues = append(tr.Issues, Finding{Severity: "critical", Code: "CONFIGMAP_MISSING", Summary: fmt.Sprintf("configmap %s referenced by pod %s is missing", cname, p.Name)})
					}
					tr.Nodes = append(tr.Nodes, node)
					tr.Chain = append(tr.Chain, Relation{From: "Pod/" + p.Name, Rel: "mounts config", To: "ConfigMap/" + cname, Details: "volume " + fmtString(vm["name"])})
				}
				if sc, ok := vm["secret"].(map[string]any); ok {
					sname := fmtString(sc["secretName"])
					node := TraceNode{Kind: "Secret", Name: sname, Namespace: namespace, Details: "metadata only"}
					if sm, err := c.SecretMetadata(ctx, t, namespace, sname); err != nil || len(sm) == 0 {
						node.Missing = true
						tr.Issues = append(tr.Issues, Finding{Severity: "critical", Code: "SECRET_MISSING", Summary: fmt.Sprintf("secret %s referenced by pod %s is missing", sname, p.Name)})
					}
					tr.Nodes = append(tr.Nodes, node)
					tr.Chain = append(tr.Chain, Relation{From: "Pod/" + p.Name, Rel: "mounts secret (metadata only)", To: "Secret/" + sname, Details: "volume " + fmtString(vm["name"])})
				}
				if pvc, ok := vm["persistentVolumeClaim"].(map[string]any); ok {
					cname := fmtString(pvc["claimName"])
					node := TraceNode{Kind: "PersistentVolumeClaim", Name: cname, Namespace: namespace}
					if cres, err := c.Get(ctx, t, ResourceRef{Kind: "pvc", Name: cname, Namespace: namespace}); err != nil || len(cres.Items) == 0 {
						node.Missing = true
						tr.Issues = append(tr.Issues, Finding{Severity: "critical", Code: "PVC_MISSING", Summary: fmt.Sprintf("pvc %s referenced by pod %s is missing", cname, p.Name)})
					} else {
						phase := nestedString(cres.Items[0], "status", "phase")
						node.Details = "phase=" + phase
						if phase != "Bound" {
							tr.Issues = append(tr.Issues, Finding{Severity: "critical", Code: "PVC_UNBOUND", Summary: fmt.Sprintf("pvc %s is %s", cname, phase)})
						}
					}
					tr.Nodes = append(tr.Nodes, node)
					tr.Chain = append(tr.Chain, Relation{From: "Pod/" + p.Name, Rel: "mounts pvc", To: "PersistentVolumeClaim/" + cname, Details: "volume " + fmtString(vm["name"])})
				}
			}
			// envFrom / env configMapKeyRef / secretKeyRef references.
			for _, ck := range []string{"containers", "initContainers"} {
				for _, cv := range nestedSlice(spec, ck) {
					cm, _ := cv.(map[string]any)
					if cm == nil {
						continue
					}
					for _, ef := range nestedSlice(cm, "envFrom") {
						em, _ := ef.(map[string]any)
						if ref, ok := em["configMapRef"].(map[string]any); ok {
							cname := fmtString(ref["name"])
							tr.Nodes = append(tr.Nodes, TraceNode{Kind: "ConfigMap", Name: cname, Namespace: namespace, Details: "envFrom"})
							tr.Chain = append(tr.Chain, Relation{From: "Container/" + fmtString(cm["name"]), Rel: "envFrom config", To: "ConfigMap/" + cname})
						}
						if ref, ok := em["secretRef"].(map[string]any); ok {
							sname := fmtString(ref["name"])
							tr.Nodes = append(tr.Nodes, TraceNode{Kind: "Secret", Name: sname, Namespace: namespace, Details: "envFrom, metadata only"})
							tr.Chain = append(tr.Chain, Relation{From: "Container/" + fmtString(cm["name"]), Rel: "envFrom secret (metadata only)", To: "Secret/" + sname})
						}
					}
					for _, ev := range nestedSlice(cm, "env") {
						em, _ := ev.(map[string]any)
						vf, _ := em["valueFrom"].(map[string]any)
						if ref, ok := vf["configMapKeyRef"].(map[string]any); ok {
							cname := fmtString(ref["name"])
							tr.Chain = append(tr.Chain, Relation{From: "Container/" + fmtString(cm["name"]), Rel: "env " + fmtString(em["name"]) + " from", To: "ConfigMap/" + cname, Details: "key " + fmtString(ref["key"])})
						}
						if ref, ok := vf["secretKeyRef"].(map[string]any); ok {
							sname := fmtString(ref["name"])
							tr.Chain = append(tr.Chain, Relation{From: "Container/" + fmtString(cm["name"]), Rel: "env " + fmtString(em["name"]) + " from", To: "Secret/" + sname, Details: "key " + fmtString(ref["key"]) + " (metadata only)"})
						}
					}
				}
			}
		}
	}
	return tr, nil
}
