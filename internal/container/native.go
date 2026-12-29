package container

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"mssh/internal/errcode"
)

// NativeClient talks to a local container engine's HTTP API over a Unix
// socket (Q100, Q140). It only performs operations the caller explicitly
// asks for; it never negotiates, elevates or expands permissions.
//
// The socket path is supplied by the local operator through configuration.
// When the socket is missing, unreadable, refused or the engine reports an
// authorisation failure, the error is reported as-is and no fallback to the
// CLI or to another socket is attempted.
type NativeClient struct {
	Runtime string
	Socket  string

	// Now is injectable for deterministic relative timestamps in tests.
	Now func() time.Time

	http *http.Client
}

// NewNativeClient returns a client for the local engine at socket. An empty
// runtime defaults to docker.
func NewNativeClient(runtime, socket string) *NativeClient {
	if strings.TrimSpace(runtime) == "" {
		runtime = "docker"
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		DisableCompression: true,
		MaxIdleConns:       1,
		IdleConnTimeout:    30 * time.Second,
	}
	return &NativeClient{
		Runtime: runtime,
		Socket:  socket,
		Now:     time.Now,
		http:    &http.Client{Transport: transport},
	}
}

func (n *NativeClient) runtime() string {
	if strings.TrimSpace(n.Runtime) == "" {
		return "docker"
	}
	return n.Runtime
}

func (n *NativeClient) now() time.Time {
	if n.Now == nil {
		return time.Now()
	}
	return n.Now()
}

// get performs a GET against the engine API and returns the response body.
func (n *NativeClient) get(ctx context.Context, path string, query url.Values) ([]byte, string, error) {
	return n.do(ctx, http.MethodGet, path, query, nil)
}

// do performs one request against the configured engine socket and returns
// the response body and content type. It never tries another socket.
func (n *NativeClient) do(ctx context.Context, method, path string, query url.Values, payload []byte) ([]byte, string, error) {
	if strings.TrimSpace(n.Socket) == "" {
		return nil, "", errcode.New(errcode.CodeCapabilityUnavailable, "container native API socket is not configured")
	}
	if !filepath.IsAbs(n.Socket) {
		return nil, "", errcode.New(errcode.CodeInvalidArgument, "container native API socket must be an absolute path")
	}
	u := "http://localhost" + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var requestBody io.Reader
	if payload != nil {
		requestBody = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, requestBody)
	if err != nil {
		return nil, "", errcode.Wrap(errcode.CodeInvalidArgument, "build container native API request", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := n.http.Do(req)
	if err != nil {
		return nil, "", nativeTransportError(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", nativeTransportError(ctx, err)
	}
	contentType := resp.Header.Get("Content-Type")
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, contentType, nativeStatusError(resp.StatusCode, responseBody)
	}
	return responseBody, contentType, nil
}

// nativeTransportError classifies dial, DNS-less Unix socket and context
// failures without ever attempting a fallback connection.
func nativeTransportError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return errcode.Wrap(errcode.CodeCommandTimeout, "container native API request timed out", ctxErr)
		}
		return ctxErr
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errcode.Wrap(errcode.CodeCommandTimeout, "container native API request timed out", err)
	}
	switch {
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ENOTSOCK), errors.Is(err, syscall.ENOTDIR):
		return errcode.New(errcode.CodeCapabilityUnavailable, "container native API socket is not available")
	case errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return errcode.New(errcode.CodePermissionDenied, "container native API socket is not accessible")
	case errors.Is(err, syscall.ECONNREFUSED):
		return errcode.New(errcode.CodeUnavailable, "container native API socket refused the connection")
	}
	return errcode.New(errcode.CodeUnavailable, "container native API is unavailable")
}

func nativeStatusError(status int, body []byte) error {
	var e struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &e)
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = fmt.Sprintf("container native API returned status %d", status)
	}
	switch {
	case status == http.StatusNotFound:
		return errcode.New(errcode.CodeNotFound, msg)
	case status == http.StatusUnauthorized, status == http.StatusForbidden:
		return errcode.New(errcode.CodePermissionDenied, msg)
	case status >= 400 && status < 500:
		return errcode.New(errcode.CodeInvalidArgument, msg)
	case status >= 500:
		return errcode.New(errcode.CodeUnavailable, msg)
	default:
		return errcode.New(errcode.CodeInternal, msg)
	}
}

func decodeNativeJSON(data []byte, out any) error {
	if err := json.Unmarshal(data, out); err != nil {
		return errcode.Wrap(errcode.CodeUnavailable, "invalid container native API response", err)
	}
	return nil
}

// Probe checks whether the local engine API is reachable and reports its
// version and rootless mode. It does not attempt to change permissions.
func (n *NativeClient) Probe(ctx context.Context) (Probe, error) {
	body, _, err := n.get(ctx, "/version", nil)
	if err != nil {
		return Probe{}, err
	}
	var ver struct {
		Version    string `json:"Version"`
		APIVersion string `json:"ApiVersion"`
		Os         string `json:"Os"`
		Arch       string `json:"Arch"`
	}
	if err := decodeNativeJSON(body, &ver); err != nil {
		return Probe{}, err
	}
	p := Probe{
		Runtime:    n.runtime(),
		Available:  true,
		Version:    ver.Version,
		DetectedAt: n.now().UTC().Format(time.RFC3339),
	}
	infoBody, _, err := n.get(ctx, "/info", nil)
	if err != nil {
		return Probe{}, err
	}
	var info struct {
		SecurityOptions []string `json:"SecurityOptions"`
		OperatingSystem string   `json:"OperatingSystem"`
	}
	if err := decodeNativeJSON(infoBody, &info); err != nil {
		return Probe{}, err
	}
	for _, opt := range info.SecurityOptions {
		if strings.TrimSpace(opt) == "name=rootless" {
			p.Rootless = true
		}
	}
	return p, nil
}

// ListContainers lists containers from GET /containers/json.
func (n *NativeClient) ListContainers(ctx context.Context, all bool) ([]Summary, error) {
	q := url.Values{}
	if all {
		q.Set("all", "1")
	}
	body, _, err := n.get(ctx, "/containers/json", q)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID      string   `json:"Id"`
		Names   []string `json:"Names"`
		Image   string   `json:"Image"`
		Command string   `json:"Command"`
		Created int64    `json:"Created"`
		State   string   `json:"State"`
		Status  string   `json:"Status"`
		Ports   []struct {
			IP          string `json:"IP"`
			PrivatePort int    `json:"PrivatePort"`
			PublicPort  int    `json:"PublicPort"`
			Type        string `json:"Type"`
		} `json:"Ports"`
		Labels map[string]string `json:"Labels"`
	}
	if err := decodeNativeJSON(body, &rows); err != nil {
		return nil, err
	}
	list := make([]Summary, 0, len(rows))
	for _, r := range rows {
		name := ""
		if len(r.Names) > 0 {
			name = strings.TrimPrefix(r.Names[0], "/")
		}
		var ports []string
		for _, p := range r.Ports {
			proto := p.Type
			if proto == "" {
				proto = "tcp"
			}
			if p.PublicPort > 0 {
				host := p.IP
				if host == "" {
					host = "0.0.0.0"
				}
				ports = append(ports, fmt.Sprintf("%s:%d->%d/%s", host, p.PublicPort, p.PrivatePort, proto))
			} else {
				ports = append(ports, fmt.Sprintf("%d/%s", p.PrivatePort, proto))
			}
		}
		list = append(list, Summary{
			ID:        r.ID,
			Name:      name,
			Image:     r.Image,
			Command:   r.Command,
			State:     r.State,
			Status:    r.Status,
			CreatedAt: unixCreatedAt(r.Created),
			Ports:     strings.Join(ports, ", "),
			Labels:    sortedLabels(r.Labels),
			Runtime:   n.runtime(),
		})
	}
	return list, nil
}

// InspectContainer returns a parsed snapshot from GET /containers/{id}/json.
func (n *NativeClient) InspectContainer(ctx context.Context, id string) (Inspect, error) {
	body, _, err := n.get(ctx, "/containers/"+url.PathEscape(id)+"/json", nil)
	if err != nil {
		return Inspect{}, err
	}
	var r rawInspect
	if err := decodeNativeJSON(body, &r); err != nil {
		return Inspect{}, err
	}
	return buildInspect(r, n.runtime()), nil
}

// Logs fetches container logs from GET /containers/{id}/logs and decodes the
// Docker stream multiplexing when the engine uses it.
func (n *NativeClient) Logs(ctx context.Context, id string, tail int, timestamps bool) (string, error) {
	q := url.Values{}
	q.Set("stdout", "1")
	q.Set("stderr", "1")
	if tail > 0 {
		q.Set("tail", strconv.Itoa(tail))
	}
	if timestamps {
		q.Set("timestamps", "1")
	}
	body, contentType, err := n.get(ctx, "/containers/"+url.PathEscape(id)+"/logs", q)
	if err != nil {
		return "", err
	}
	if strings.Contains(contentType, "multiplexed") {
		return demuxDockerStream(body), nil
	}
	return string(body), nil
}

// demultiplexes Docker's 8-byte framed stream format. Non-frame input is
// returned unchanged so raw TTY streams survive.
func demuxDockerStream(data []byte) string {
	var out strings.Builder
	for len(data) > 0 {
		if len(data) < 8 || (data[0] != 1 && data[0] != 2) || data[1] != 0 || data[2] != 0 || data[3] != 0 {
			out.Write(data)
			break
		}
		size := int(binary.BigEndian.Uint32(data[4:8]))
		if size < 0 || size > len(data)-8 {
			out.Write(data)
			break
		}
		out.Write(data[8 : 8+size])
		data = data[8+size:]
	}
	return out.String()
}

// Networks lists engine networks from GET /networks.
func (n *NativeClient) Networks(ctx context.Context) ([]NetworkInfo, error) {
	body, _, err := n.get(ctx, "/networks", nil)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID       string            `json:"Id"`
		Name     string            `json:"Name"`
		Driver   string            `json:"Driver"`
		Scope    string            `json:"Scope"`
		IPv6     bool              `json:"IPv6"`
		Internal bool              `json:"Internal"`
		Labels   map[string]string `json:"Labels"`
	}
	if err := decodeNativeJSON(body, &rows); err != nil {
		return nil, err
	}
	networks := make([]NetworkInfo, 0, len(rows))
	for _, r := range rows {
		ni := NetworkInfo{
			ID: r.ID, Name: r.Name, Driver: r.Driver, Scope: r.Scope,
			IPv6: r.IPv6, Internal: r.Internal, Labels: sortedLabels(r.Labels),
		}
		if ni.ID == "" {
			ni.Missing = append(ni.Missing, "id")
		}
		if ni.Name == "" {
			ni.Missing = append(ni.Missing, "name")
		}
		if ni.Driver == "" {
			ni.Missing = append(ni.Missing, "driver")
		}
		if ni.Scope == "" {
			ni.Missing = append(ni.Missing, "scope")
		}
		networks = append(networks, ni)
	}
	return networks, nil
}

// Images lists local images from GET /images/json, expanding each repo tag
// into its own row to match the CLI output shape.
func (n *NativeClient) Images(ctx context.Context, all bool) ([]Image, error) {
	q := url.Values{}
	if all {
		q.Set("all", "1")
	}
	body, _, err := n.get(ctx, "/images/json", q)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID          string   `json:"Id"`
		RepoTags    []string `json:"RepoTags"`
		RepoDigests []string `json:"RepoDigests"`
		Created     int64    `json:"Created"`
		Size        int64    `json:"Size"`
	}
	if err := decodeNativeJSON(body, &rows); err != nil {
		return nil, err
	}
	now := n.now()
	list := make([]Image, 0, len(rows))
	for _, r := range rows {
		digest := "<none>"
		if len(r.RepoDigests) > 0 {
			if i := strings.Index(r.RepoDigests[0], "@"); i >= 0 && i+1 < len(r.RepoDigests[0]) {
				digest = r.RepoDigests[0][i+1:]
			}
		}
		base := Image{
			ID:           shortImageID(r.ID),
			Digest:       digest,
			CreatedAt:    unixCreatedAt(r.Created),
			CreatedSince: humanSince(now.Sub(time.Unix(r.Created, 0))),
			Size:         humanSize(float64(r.Size)),
			Runtime:      n.runtime(),
		}
		tags := r.RepoTags
		if len(tags) == 0 {
			row := base
			row.Repository = "<none>"
			row.Tag = "<none>"
			list = append(list, row)
			continue
		}
		for _, tag := range tags {
			row := base
			row.Repository, row.Tag = splitImageTag(tag)
			list = append(list, row)
		}
	}
	return list, nil
}

// InspectImage returns image metadata from GET /images/{ref}/json.
func (n *NativeClient) InspectImage(ctx context.Context, ref string) (ImageInspect, error) {
	body, _, err := n.get(ctx, "/images/"+url.PathEscape(ref)+"/json", nil)
	if err != nil {
		return ImageInspect{}, err
	}
	var r struct {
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
	if err := decodeNativeJSON(body, &r); err != nil {
		return ImageInspect{}, err
	}
	return ImageInspect{
		ID: r.ID, RepoTags: r.RepoTags, RepoDigests: r.RepoDigests, Created: r.Created, Size: r.Size,
		Architecture: r.Architecture, OS: r.Os, User: r.Config.User, Entrypoint: r.Config.Entrypoint,
		Cmd: r.Config.Cmd, Env: r.Config.Env, Labels: r.Config.Labels, Runtime: n.runtime(),
	}, nil
}

// ImageHistory returns build history from GET /images/{ref}/history.
func (n *NativeClient) ImageHistory(ctx context.Context, ref string) ([]ImageHistoryEntry, error) {
	body, _, err := n.get(ctx, "/images/"+url.PathEscape(ref)+"/history", nil)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID        string `json:"Id"`
		Created   int64  `json:"Created"`
		CreatedBy string `json:"CreatedBy"`
		Size      int64  `json:"Size"`
		Comment   string `json:"Comment"`
	}
	if err := decodeNativeJSON(body, &rows); err != nil {
		return nil, err
	}
	now := n.now()
	list := make([]ImageHistoryEntry, 0, len(rows))
	for _, r := range rows {
		list = append(list, ImageHistoryEntry{
			ID:           r.ID,
			CreatedSince: humanSince(now.Sub(time.Unix(r.Created, 0))),
			CreatedAt:    unixCreatedAt(r.Created),
			CreatedBy:    r.CreatedBy,
			Size:         humanSize(float64(r.Size)),
			Comment:      r.Comment,
		})
	}
	return list, nil
}

func shortImageID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		id = id[:12]
	}
	return id
}

func splitImageTag(tag string) (repository, version string) {
	if i := strings.LastIndex(tag, ":"); i > strings.LastIndex(tag, "/") {
		return tag[:i], tag[i+1:]
	}
	return tag, "<none>"
}

func sortedLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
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

func unixCreatedAt(sec int64) string {
	return time.Unix(sec, 0).UTC().Format("2006-01-02 15:04:05 -0700 MST")
}

// humanSize mirrors the CLI's 4-significant-digit, base-1000 sizes.
func humanSize(n float64) string {
	units := []string{"B", "kB", "MB", "GB", "TB", "PB"}
	i := 0
	for n >= 1000 && i < len(units)-1 {
		n /= 1000
		i++
	}
	return strconv.FormatFloat(n, 'g', 4, 64) + units[i]
}

func humanSince(d time.Duration) string {
	sec := d.Seconds()
	switch {
	case sec < 2:
		return "Less than a second ago"
	case sec < 60:
		return fmt.Sprintf("%d seconds ago", int(sec))
	case sec < 120:
		return "About a minute ago"
	case sec < 3600:
		return fmt.Sprintf("%d minutes ago", int(sec/60))
	case sec < 7200:
		return "About an hour ago"
	case sec < 86400:
		return fmt.Sprintf("%d hours ago", int(sec/3600))
	case sec < 172800:
		return "About a day ago"
	case sec < 14*86400:
		return fmt.Sprintf("%d days ago", int(sec/86400))
	case sec < 60*86400:
		return fmt.Sprintf("%d weeks ago", int(sec/(7*86400)))
	case sec < 2*365*86400:
		return fmt.Sprintf("%d months ago", int(sec/(30*86400)))
	default:
		return fmt.Sprintf("%d years ago", int(sec/(365*86400)))
	}
}
