package cluster

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"mssh/internal/container"
	"mssh/internal/errcode"
)

// HelmClient drives the helm binary. It shares the explicit target binding.
type HelmClient struct {
	Binary string
	Runner container.Runner
}

// NewHelmClient returns a helm client with the default binary name.
func NewHelmClient(runner container.Runner) *HelmClient {
	return &HelmClient{Binary: "helm", Runner: runner}
}

func (h *HelmClient) run(ctx context.Context, t Target, stdin []byte, args ...string) (string, error) {
	argv := append([]string{h.Binary}, t.helmFlags()...)
	argv = append(argv, args...)
	stdout, stderr, exit, err := h.Runner.Run(ctx, argv, stdin)
	if err != nil {
		return "", errcode.Wrap(errcode.CodeUnavailable, "helm unavailable", err)
	}
	if exit != 0 {
		msg := strings.TrimSpace(string(stderr))
		if msg == "" {
			msg = "helm command failed"
		}
		low := strings.ToLower(msg)
		switch {
		case strings.Contains(low, "not found"):
			return "", errcode.New(errcode.CodeNotFound, msg)
		case strings.Contains(low, "forbidden") || strings.Contains(low, "unauthorized") || strings.Contains(low, "permission"):
			return "", errcode.New(errcode.CodePermissionDenied, msg)
		case strings.Contains(low, "invalid") || strings.Contains(low, "required"):
			return "", errcode.New(errcode.CodeInvalidArgument, msg)
		}
		return "", errcode.New(errcode.CodeUnavailable, msg)
	}
	return string(stdout), nil
}

// HelmRelease is a release summary.
type HelmRelease struct {
	Name       string `json:"name"`
	Namespace  string `json:"namespace"`
	Revision   string `json:"revision"`
	Updated    string `json:"updated,omitempty"`
	Status     string `json:"status"`
	Chart      string `json:"chart"`
	AppVersion string `json:"app_version,omitempty"`
}

// ListReleases lists releases; allNamespaces overrides the target namespace.
func (h *HelmClient) ListReleases(ctx context.Context, t Target, allNamespaces bool) ([]HelmRelease, error) {
	args := []string{"list", "-o", "json"}
	if allNamespaces {
		args = append(args, "-A")
	} else if t.Namespace != "" {
		args = append(args, "-n", t.Namespace)
	}
	out, err := h.run(ctx, t, nil, args...)
	if err != nil {
		return nil, err
	}
	var raw []map[string]any
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		return nil, errcode.Wrap(errcode.CodeInternal, "decode helm list output", err)
	}
	releases := make([]HelmRelease, 0, len(raw))
	for _, m := range raw {
		releases = append(releases, HelmRelease{
			Name: fmtString(m["name"]), Namespace: fmtString(m["namespace"]), Revision: fmtString(m["revision"]),
			Updated: fmtString(m["updated"]), Status: fmtString(m["status"]), Chart: fmtString(m["chart"]), AppVersion: fmtString(m["app_version"]),
		})
	}
	return releases, nil
}

// Status returns a release's status document.
func (h *HelmClient) Status(ctx context.Context, t Target, release string) (string, error) {
	if release == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "release name is required")
	}
	args := []string{"status", release, "-o", "json"}
	if t.Namespace != "" {
		args = append(args, "-n", t.Namespace)
	}
	return h.run(ctx, t, nil, args...)
}

// Values returns the user-supplied values for a release.
func (h *HelmClient) Values(ctx context.Context, t Target, release string, all bool, revision int64) (string, error) {
	if release == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "release name is required")
	}
	args := []string{"get", "values", release, "-o", "yaml"}
	if all {
		args = append(args, "-a")
	}
	if revision > 0 {
		args = append(args, "--revision", strconv.FormatInt(revision, 10))
	}
	if t.Namespace != "" {
		args = append(args, "-n", t.Namespace)
	}
	return h.run(ctx, t, nil, args...)
}

// HelmOptions controls install/upgrade/template.
type HelmOptions struct {
	Namespace       string        `json:"namespace,omitempty"`
	CreateNamespace bool          `json:"create_namespace,omitempty"`
	Wait            bool          `json:"wait,omitempty"`
	Atomic          bool          `json:"atomic,omitempty"`
	DryRun          bool          `json:"dry_run,omitempty"`
	Values          []byte        `json:"-"`
	ChartVersion    string        `json:"chart_version,omitempty"`
	Timeout         time.Duration `json:"timeout,omitempty"`
	Offline         bool          `json:"offline,omitempty"`
	Description     string        `json:"description,omitempty"`
}

func (o HelmOptions) flags(namespaced bool) []string {
	var args []string
	ns := o.Namespace
	if namespaced && ns != "" {
		args = append(args, "-n", ns)
	}
	if o.CreateNamespace {
		args = append(args, "--create-namespace")
	}
	if o.Wait {
		args = append(args, "--wait")
	}
	if o.Atomic {
		args = append(args, "--atomic")
	}
	if o.DryRun {
		args = append(args, "--dry-run")
	}
	if o.ChartVersion != "" {
		args = append(args, "--version", o.ChartVersion)
	}
	if o.Timeout > 0 {
		args = append(args, "--timeout", o.Timeout.String())
	}
	if o.Description != "" {
		args = append(args, "--description", o.Description)
	}
	return args
}

func validChartRef(chart string) error {
	if strings.TrimSpace(chart) == "" || strings.HasPrefix(chart, "-") {
		return errcode.New(errcode.CodeInvalidArgument, "chart is required")
	}
	return nil
}

// offlineChart rejects remote references for offline installs.
func offlineChart(chart string) error {
	low := strings.ToLower(chart)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		return errcode.New(errcode.CodeInvalidArgument, "offline install requires a local chart path, not a URL")
	}
	if !strings.Contains(chart, "/") && !strings.HasPrefix(chart, ".") {
		return newErr(errcode.CodeInvalidArgument, "offline install requires a local chart path (got repo reference %q)", chart)
	}
	return nil
}

// Template renders a release locally.
func (h *HelmClient) Template(ctx context.Context, t Target, release, chart string, opts HelmOptions) (string, error) {
	if release == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "release name is required")
	}
	if err := validChartRef(chart); err != nil {
		return "", err
	}
	args := []string{"template", release, chart}
	args = append(args, opts.flags(false)...)
	if t.Namespace != "" {
		args = append(args, "-n", t.Namespace)
	}
	if len(opts.Values) > 0 {
		args = append(args, "-f", "-")
	}
	return h.run(ctx, t, opts.Values, args...)
}

// Install installs a release. Offline requires a local chart directory or
// archive; repositories are never contacted when Offline is set.
func (h *HelmClient) Install(ctx context.Context, t Target, release, chart string, opts HelmOptions) (string, error) {
	if release == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "release name is required")
	}
	if err := validChartRef(chart); err != nil {
		return "", err
	}
	if opts.Offline {
		if err := offlineChart(chart); err != nil {
			return "", err
		}
	}
	args := []string{"install", release, chart}
	args = append(args, opts.flags(true)...)
	if len(opts.Values) > 0 {
		args = append(args, "-f", "-")
	}
	return h.run(ctx, t, opts.Values, args...)
}

// Upgrade upgrades a release.
func (h *HelmClient) Upgrade(ctx context.Context, t Target, release, chart string, opts HelmOptions) (string, error) {
	if release == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "release name is required")
	}
	if err := validChartRef(chart); err != nil {
		return "", err
	}
	if opts.Offline {
		if err := offlineChart(chart); err != nil {
			return "", err
		}
	}
	args := []string{"upgrade", release, chart}
	args = append(args, opts.flags(true)...)
	if len(opts.Values) > 0 {
		args = append(args, "-f", "-")
	}
	return h.run(ctx, t, opts.Values, args...)
}

// Uninstall removes a release.
func (h *HelmClient) Uninstall(ctx context.Context, t Target, release string, keepHistory bool) (string, error) {
	if release == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "release name is required")
	}
	args := []string{"uninstall", release}
	if t.Namespace != "" {
		args = append(args, "-n", t.Namespace)
	}
	if keepHistory {
		args = append(args, "--keep-history")
	}
	return h.run(ctx, t, nil, args...)
}

// History lists release revisions.
func (h *HelmClient) History(ctx context.Context, t Target, release string) (string, error) {
	if release == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "release name is required")
	}
	args := []string{"history", release, "-o", "json"}
	if t.Namespace != "" {
		args = append(args, "-n", t.Namespace)
	}
	return h.run(ctx, t, nil, args...)
}

// Rollback rolls a release back to a revision.
func (h *HelmClient) Rollback(ctx context.Context, t Target, release string, revision int64, wait, dryRun bool, timeout time.Duration) (string, error) {
	if release == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "release name is required")
	}
	if revision <= 0 {
		return "", errcode.New(errcode.CodeInvalidArgument, "rollback revision must be positive")
	}
	args := []string{"rollback", release, strconv.FormatInt(revision, 10)}
	if t.Namespace != "" {
		args = append(args, "-n", t.Namespace)
	}
	if wait {
		args = append(args, "--wait")
	}
	if dryRun {
		args = append(args, "--dry-run")
	}
	if timeout > 0 {
		args = append(args, "--timeout", timeout.String())
	}
	return h.run(ctx, t, nil, args...)
}

func fmtString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}
