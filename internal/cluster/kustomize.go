package cluster

import (
	"context"
	"strings"

	"mssh/internal/errcode"
)

// KustomizeOptions controls kustomize rendering.
type KustomizeOptions struct {
	LoadRestrictorNone bool `json:"load_restrictor_none,omitempty"`
	EnableHelm         bool `json:"enable_helm,omitempty"`
}

// KustomizeBuild renders a kustomization directory with kubectl kustomize.
func (c *Client) KustomizeBuild(ctx context.Context, t Target, dir string, opts KustomizeOptions) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", newErr(errcode.CodeInvalidArgument, "kustomize directory is required")
	}
	args := []string{"kustomize", dir}
	if opts.LoadRestrictorNone {
		args = append(args, "--load-restrictor=LoadRestrictionsNone")
	}
	if opts.EnableHelm {
		args = append(args, "--enable-helm")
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

// KustomizeManifests renders and parses kustomize output into documents.
func (c *Client) KustomizeManifests(ctx context.Context, t Target, dir string, opts KustomizeOptions) ([]map[string]any, string, error) {
	text, err := c.KustomizeBuild(ctx, t, dir, opts)
	if err != nil {
		return nil, "", err
	}
	docs, err := ParseDocuments([]byte(text))
	if err != nil {
		return nil, text, err
	}
	return docs, text, nil
}

// KustomizeApply renders the directory and applies the result.
func (c *Client) KustomizeApply(ctx context.Context, t Target, dir string, kopts KustomizeOptions, aopts ApplyOptions) (ApplyResult, error) {
	text, err := c.KustomizeBuild(ctx, t, dir, kopts)
	if err != nil {
		return ApplyResult{}, err
	}
	return c.Apply(ctx, t, []byte(text), aopts)
}

// KustomizeDiff renders the directory and diffs it against the cluster.
func (c *Client) KustomizeDiff(ctx context.Context, t Target, dir string, kopts KustomizeOptions, aopts ApplyOptions) (string, bool, error) {
	text, err := c.KustomizeBuild(ctx, t, dir, kopts)
	if err != nil {
		return "", false, err
	}
	return c.Diff(ctx, t, []byte(text), aopts)
}
