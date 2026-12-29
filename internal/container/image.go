package container

import (
	"context"
	"encoding/json"
	"strings"

	"mssh/internal/errcode"
)

// Image is one local image row (Q106).
type Image struct {
	ID           string `json:"id"`
	Repository   string `json:"repository"`
	Tag          string `json:"tag"`
	Digest       string `json:"digest,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
	CreatedSince string `json:"created_since,omitempty"`
	Size         string `json:"size,omitempty"`
	Runtime      string `json:"runtime"`
}

// Images lists local images.
func (c *Client) Images(ctx context.Context, all bool) ([]Image, error) {
	args := []string{"images", "--format", "{{json .}}"}
	if all {
		args = append(args, "-a")
	}
	out, err := c.run(ctx, nil, args...)
	if err != nil {
		return nil, err
	}
	var list []Image
	for _, line := range splitLines(out) {
		var row map[string]string
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, err
		}
		list = append(list, Image{
			ID: row["ID"], Repository: row["Repository"], Tag: row["Tag"], Digest: row["Digest"],
			CreatedAt: row["CreatedAt"], CreatedSince: row["CreatedSince"], Size: row["Size"], Runtime: c.Runtime,
		})
	}
	return list, nil
}

// ImageInspect is a detailed image record.
type ImageInspect struct {
	ID           string            `json:"id"`
	RepoTags     []string          `json:"repo_tags,omitempty"`
	RepoDigests  []string          `json:"repo_digests,omitempty"`
	Created      string            `json:"created,omitempty"`
	Size         int64             `json:"size,omitempty"`
	Architecture string            `json:"architecture,omitempty"`
	OS           string            `json:"os,omitempty"`
	User         string            `json:"user,omitempty"`
	Entrypoint   []string          `json:"entrypoint,omitempty"`
	Cmd          []string          `json:"cmd,omitempty"`
	Env          []string          `json:"env,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	Runtime      string            `json:"runtime"`
}

// InspectImage returns image metadata for ref.
func (c *Client) InspectImage(ctx context.Context, ref string) (ImageInspect, error) {
	out, err := c.run(ctx, nil, "image", "inspect", ref)
	if err != nil {
		return ImageInspect{}, err
	}
	var raws []struct {
		ID           string   `json:"Id"`
		RepoTags     []string `json:"RepoTags"`
		RepoDigests  []string `json:"RepoDigests"`
		Created      string   `json:"Created"`
		Size         int64    `json:"Size"`
		Architecture string   `json:"Architecture"`
		Os           string   `json:"Os"`
		Config       struct {
			User       string            `json:"User"`
			Entrypoint []string          `json:"Entrypoint"`
			Cmd        []string          `json:"Cmd"`
			Env        []string          `json:"Env"`
			Labels     map[string]string `json:"Labels"`
		} `json:"Config"`
	}
	if err := json.Unmarshal(out, &raws); err != nil {
		return ImageInspect{}, err
	}
	if len(raws) == 0 {
		return ImageInspect{}, errcode.New(errcode.CodeNotFound, "image not found")
	}
	r := raws[0]
	return ImageInspect{
		ID: r.ID, RepoTags: r.RepoTags, RepoDigests: r.RepoDigests, Created: r.Created, Size: r.Size,
		Architecture: r.Architecture, OS: r.Os, User: r.Config.User, Entrypoint: r.Config.Entrypoint,
		Cmd: r.Config.Cmd, Env: r.Config.Env, Labels: r.Config.Labels, Runtime: c.Runtime,
	}, nil
}

// ImageHistoryEntry is one layer/build step row.
type ImageHistoryEntry struct {
	ID           string `json:"id"`
	CreatedSince string `json:"created_since,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
	CreatedBy    string `json:"created_by,omitempty"`
	Size         string `json:"size,omitempty"`
	Comment      string `json:"comment,omitempty"`
}

// ImageHistory returns build history for ref.
func (c *Client) ImageHistory(ctx context.Context, ref string) ([]ImageHistoryEntry, error) {
	out, err := c.run(ctx, nil, "image", "history", "--no-trunc", "--format", "{{json .}}", ref)
	if err != nil {
		return nil, err
	}
	var list []ImageHistoryEntry
	for _, line := range splitLines(out) {
		var row map[string]string
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, err
		}
		list = append(list, ImageHistoryEntry{
			ID: row["ID"], CreatedSince: row["CreatedSince"], CreatedAt: row["CreatedAt"],
			CreatedBy: row["CreatedBy"], Size: row["Size"], Comment: row["Comment"],
		})
	}
	return list, nil
}

// TagImage tags src as dst.
func (c *Client) TagImage(ctx context.Context, src, dst string) error {
	if strings.TrimSpace(src) == "" || strings.TrimSpace(dst) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "tag requires source and destination")
	}
	return c.simple(ctx, "tag", src, dst)
}

// PullImage pulls ref from its registry.
func (c *Client) PullImage(ctx context.Context, ref string) error {
	if strings.TrimSpace(ref) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "pull requires an image reference")
	}
	return c.simple(ctx, "pull", ref)
}

// PushImage pushes ref to its registry.
func (c *Client) PushImage(ctx context.Context, ref string) error {
	if strings.TrimSpace(ref) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "push requires an image reference")
	}
	return c.simple(ctx, "push", ref)
}

// RemoveImage removes an image.
func (c *Client) RemoveImage(ctx context.Context, ref string, force bool) error {
	args := []string{"rmi"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, ref)
	return c.simple(ctx, args...)
}

// SaveImage exports ref as a tar archive and returns the bytes.
func (c *Client) SaveImage(ctx context.Context, ref string) ([]byte, error) {
	if strings.TrimSpace(ref) == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "save requires an image reference")
	}
	return c.run(ctx, nil, "image", "save", ref)
}

// SaveImages exports several images.
func (c *Client) SaveImages(ctx context.Context, refs []string) ([]byte, error) {
	if len(refs) == 0 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "save requires at least one image")
	}
	args := append([]string{"image", "save"}, refs...)
	return c.run(ctx, nil, args...)
}

// LoadImageData imports an image tar from data via stdin.
func (c *Client) LoadImageData(ctx context.Context, data []byte) (string, error) {
	if len(data) == 0 {
		return "", errcode.New(errcode.CodeInvalidArgument, "load requires archive data")
	}
	stdout, stderr, exit, err := c.Runner.Run(ctx, []string{c.Runtime, "image", "load", "-i", "-"}, data)
	if err != nil {
		return "", errcode.Wrap(errcode.CodeUnavailable, "container runtime unavailable", err)
	}
	if exit != 0 {
		return "", &CommandError{Runtime: c.Runtime, Op: "image load", Exit: exit, Stderr: string(stderr)}
	}
	return string(stdout), nil
}

// LoadImageFile imports an image tar already present on the target machine.
func (c *Client) LoadImageFile(ctx context.Context, path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "load requires an archive path")
	}
	out, err := c.run(ctx, nil, "image", "load", "-i", path)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// DigestOf extracts the RepoDigest for a repository from an inspect result.
func (in ImageInspect) DigestOf(repository string) string {
	for _, d := range in.RepoDigests {
		repo, dig, ok := strings.Cut(d, "@")
		if ok && (repository == "" || repo == repository) {
			return dig
		}
	}
	return ""
}

// CompareDigests returns true when two references resolve to the same
// repository digest (image ID comparison when neither has a digest).
func CompareDigests(a, b ImageInspect) bool {
	da, db := a.DigestOf(""), b.DigestOf("")
	if da != "" && db != "" {
		return da == db
	}
	return a.ID != "" && a.ID == b.ID
}
