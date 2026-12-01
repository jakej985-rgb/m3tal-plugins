package docker

import (
	"bufio"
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
	"strings"
	"time"
)

// Client communicates with the Docker Engine REST API over a validated Unix socket or loopback HTTP endpoint.
type Client struct {
	httpClient *http.Client
	parsedBase *url.URL
	initErr    error
}

// validateDockerEndpoint restricts Docker Engine connections to local Unix sockets or loopback HTTP (for tests).
func validateDockerEndpoint(dockerHost string) (isUnix bool, sockPath string, base *url.URL, err error) {
	if dockerHost == "" {
		dockerHost = "unix:///var/run/docker.sock"
	}
	if strings.HasPrefix(dockerHost, "unix://") {
		p := filepath.Clean(strings.TrimPrefix(dockerHost, "unix://"))
		if !filepath.IsAbs(p) || strings.Contains(p, "..") {
			return false, "", nil, fmt.Errorf("invalid docker unix socket path %q", p)
		}
		return true, p, &url.URL{Scheme: "http", Host: "docker"}, nil
	}
	u, perr := url.Parse(strings.TrimRight(dockerHost, "/"))
	if perr != nil {
		return false, "", nil, fmt.Errorf("invalid docker_host URL: %w", perr)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false, "", nil, fmt.Errorf("unsupported docker_host scheme %q", u.Scheme)
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return false, "", nil, fmt.Errorf("docker_host %q must be unix:// or loopback HTTP", dockerHost)
	}
	return false, "", &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}

// NewClient constructs a Docker Engine API Client from a validated host URI.
func NewClient(dockerHost string) *Client {
	isUnix, sockPath, base, err := validateDockerEndpoint(dockerHost)
	if err != nil {
		return &Client{initErr: err}
	}
	if isUnix {
		tr := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sockPath)
			},
		}
		return &Client{
			httpClient: &http.Client{Transport: tr, Timeout: 30 * time.Second},
			parsedBase: base,
		}
	}
	return &Client{
		httpClient: &http.Client{Timeout: 30 * time.Second},
		parsedBase: base,
	}
}

func (c *Client) newRequest(ctx context.Context, method, endpointPath, rawQuery string, body []byte) (*http.Request, error) {
	if c.initErr != nil {
		return nil, c.initErr
	}
	if c.parsedBase == nil {
		return nil, errors.New("docker client not initialized")
	}
	u := &url.URL{
		Scheme:   c.parsedBase.Scheme,
		Host:     c.parsedBase.Host,
		Path:     endpointPath,
		RawQuery: rawQuery,
	}
	req := (&http.Request{
		Method: method,
		URL:    u,
		Host:   c.parsedBase.Host,
		Header: make(http.Header),
	}).WithContext(ctx)
	if body != nil {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(body)), nil
		}
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func (c *Client) doStatus(ctx context.Context, method, endpointPath, rawQuery string, body []byte, allowNotFound bool) ([]byte, error) {
	req, err := c.newRequest(ctx, method, endpointPath, rawQuery, body)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		if allowNotFound && resp.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		return nil, readDockerError(resp)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
}

// ContainerSummary represents sanitized container metadata for diagnostics.
type ContainerSummary struct {
	ID             string            `json:"id"`
	ShortID        string            `json:"short_id"`
	Name           string            `json:"name"`
	Image          string            `json:"image"`
	State          string            `json:"state"`
	Status         string            `json:"status"`
	ComposeProject string            `json:"compose_project,omitempty"`
	ComposeService string            `json:"compose_service,omitempty"`
	Labels         map[string]string `json:"labels,omitempty"`
}

type rawDockerContainer struct {
	ID     string            `json:"Id"`
	Names  []string          `json:"Names"`
	Image  string            `json:"Image"`
	State  string            `json:"State"`
	Status string            `json:"Status"`
	Labels map[string]string `json:"Labels"`
}

// Ping verifies daemon connectivity.
func (c *Client) Ping(ctx context.Context) error {
	_, err := c.doStatus(ctx, http.MethodGet, "/_ping", "", nil, false)
	return err
}

// ListContainers returns container inventory with Compose project labels.
func (c *Client) ListContainers(ctx context.Context, all bool) ([]ContainerSummary, error) {
	rawBytes, err := c.doStatus(ctx, http.MethodGet, "/containers/json", fmt.Sprintf("all=%v", all), nil, false)
	if err != nil {
		return nil, err
	}
	var raw []rawDockerContainer
	if err := json.Unmarshal(rawBytes, &raw); err != nil {
		return nil, err
	}
	out := make([]ContainerSummary, 0, len(raw))
	for _, item := range raw {
		name := item.ID
		if len(item.Names) > 0 {
			name = strings.TrimPrefix(item.Names[0], "/")
		}
		short := item.ID
		if len(short) > 12 {
			short = short[:12]
		}
		out = append(out, ContainerSummary{
			ID:             item.ID,
			ShortID:        short,
			Name:           name,
			Image:          item.Image,
			State:          item.State,
			Status:         item.Status,
			ComposeProject: item.Labels["com.docker.compose.project"],
			ComposeService: item.Labels["com.docker.compose.service"],
			Labels:         item.Labels,
		})
	}
	return out, nil
}

// InspectContainer returns sanitized container inspect metadata.
func (c *Client) InspectContainer(ctx context.Context, idOrName string) (map[string]any, error) {
	rawBytes, err := c.doStatus(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/json", "", nil, false)
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal(rawBytes, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// ContainerLogs fetches bounded stdout/stderr logs for a container, stripping Docker 8-byte multiplex headers when present.
func (c *Client) ContainerLogs(ctx context.Context, idOrName string, tail int) (string, error) {
	if tail <= 0 || tail > 2000 {
		tail = 200
	}
	raw, err := c.doStatus(ctx, http.MethodGet, "/containers/"+url.PathEscape(idOrName)+"/logs",
		fmt.Sprintf("stdout=1&stderr=1&timestamps=1&tail=%d", tail), nil, false)
	if err != nil {
		return "", err
	}
	return demuxDockerStream(raw), nil
}

func demuxDockerStream(raw []byte) string {
	if len(raw) < 8 || (raw[0] != 1 && raw[0] != 2 && raw[0] != 0) {
		return string(raw)
	}
	var out bytes.Buffer
	pos := 0
	for pos+8 <= len(raw) {
		size := int(binary.BigEndian.Uint32(raw[pos+4 : pos+8]))
		if size < 0 || pos+8+size > len(raw) {
			return string(raw)
		}
		out.Write(raw[pos+8 : pos+8+size])
		pos += 8 + size
	}
	if out.Len() == 0 {
		return string(raw)
	}
	return out.String()
}

// LifecycleAction invokes start, stop, or restart on a container.
func (c *Client) LifecycleAction(ctx context.Context, idOrName, action string) error {
	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unsupported lifecycle action %q", action)
	}
	_, err := c.doStatus(ctx, http.MethodPost, "/containers/"+url.PathEscape(idOrName)+"/"+action, "", nil, false)
	return err
}

// CreateContainerRequest defines the hardened Docker container payload.
type CreateContainerRequest struct {
	Image        string            `json:"Image"`
	Cmd          []string          `json:"Cmd"`
	User         string            `json:"User"`
	Tty          bool              `json:"Tty"`
	OpenStdin    bool              `json:"OpenStdin"`
	AttachStdin  bool              `json:"AttachStdin"`
	AttachStdout bool              `json:"AttachStdout"`
	AttachStderr bool              `json:"AttachStderr"`
	Env          []string          `json:"Env,omitempty"`
	Labels       map[string]string `json:"Labels,omitempty"`
	HostConfig   HostConfig        `json:"HostConfig"`
}

// HostConfig enforces container security defaults.
type HostConfig struct {
	ReadonlyRootfs bool              `json:"ReadonlyRootfs"`
	CapDrop        []string          `json:"CapDrop"`
	SecurityOpt    []string          `json:"SecurityOpt"`
	Privileged     bool              `json:"Privileged"`
	Memory         int64             `json:"Memory"`
	NanoCpus       int64             `json:"NanoCpus"`
	PidsLimit      int64             `json:"PidsLimit"`
	NetworkMode    string            `json:"NetworkMode"`
	Binds          []string          `json:"Binds,omitempty"`
	Tmpfs          map[string]string `json:"Tmpfs,omitempty"`
	AutoRemove     bool              `json:"AutoRemove"`
}

// CreateContainer creates a container and returns its ID.
func (c *Client) CreateContainer(ctx context.Context, name string, payload CreateContainerRequest) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	respBytes, err := c.doStatus(ctx, http.MethodPost, "/containers/create", "name="+url.QueryEscape(name), raw, false)
	if err != nil {
		return "", err
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// StartContainer starts a created container.
func (c *Client) StartContainer(ctx context.Context, id string) error {
	_, err := c.doStatus(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", "", nil, false)
	return err
}

// RemoveContainer force-removes a sandbox container.
func (c *Client) RemoveContainer(ctx context.Context, id string) error {
	_, err := c.doStatus(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id), "force=1", nil, true)
	return err
}

// ResizeContainer resizes a TTY container.
func (c *Client) ResizeContainer(ctx context.Context, id string, cols, rows uint16) error {
	_, err := c.doStatus(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/resize",
		fmt.Sprintf("h=%d&w=%d", rows, cols), nil, false)
	return err
}

// HijackedConn wraps an upgraded Docker attach/exec connection.
type HijackedConn struct {
	Conn   net.Conn
	Reader *bufio.Reader
}

// AttachContainer attaches to a TTY container via HTTP connection upgrade.
func (c *Client) AttachContainer(ctx context.Context, dockerHost, id string) (*HijackedConn, error) {
	return c.hijackPost(ctx, dockerHost, "/containers/"+url.PathEscape(id)+"/attach", "stream=1&stdin=1&stdout=1&stderr=1", nil)
}

// CreateExec creates a constrained exec instance inside an existing container.
func (c *Client) CreateExec(ctx context.Context, containerID string, cmd []string, user string) (string, error) {
	body := map[string]any{
		"AttachStdin":  true,
		"AttachStdout": true,
		"AttachStderr": true,
		"Tty":          true,
		"Privileged":   false,
		"User":         user,
		"Cmd":          cmd,
	}
	raw, _ := json.Marshal(body)
	respBytes, err := c.doStatus(ctx, http.MethodPost, "/containers/"+url.PathEscape(containerID)+"/exec", "", raw, false)
	if err != nil {
		return "", err
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// StartExecAttach hijacks an exec session with TTY enabled.
func (c *Client) StartExecAttach(ctx context.Context, dockerHost, execID string) (*HijackedConn, error) {
	raw, _ := json.Marshal(map[string]any{"Detach": false, "Tty": true})
	return c.hijackPost(ctx, dockerHost, "/exec/"+url.PathEscape(execID)+"/start", "", raw)
}

// ResizeExec resizes an active exec TTY.
func (c *Client) ResizeExec(ctx context.Context, execID string, cols, rows uint16) error {
	_, err := c.doStatus(ctx, http.MethodPost, "/exec/"+url.PathEscape(execID)+"/resize",
		fmt.Sprintf("h=%d&w=%d", rows, cols), nil, false)
	return err
}

func (c *Client) hijackPost(ctx context.Context, dockerHost, endpointPath, rawQuery string, body []byte) (*HijackedConn, error) {
	isUnix, sockPath, base, err := validateDockerEndpoint(dockerHost)
	if err != nil {
		return nil, err
	}
	var conn net.Conn
	if isUnix {
		conn, err = (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sockPath)
	} else {
		conn, err = (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", base.Host)
	}
	if err != nil {
		return nil, err
	}

	req := (&http.Request{
		Method: http.MethodPost,
		URL:    &url.URL{Scheme: base.Scheme, Host: base.Host, Path: endpointPath, RawQuery: rawQuery},
		Host:   base.Host,
		Header: make(http.Header),
	}).WithContext(ctx)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	if len(body) > 0 {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
		req.Header.Set("Content-Type", "application/json")
	}
	if err := req.Write(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols && resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("docker attach returned HTTP %d", resp.StatusCode)
	}
	return &HijackedConn{Conn: conn, Reader: br}, nil
}

func readDockerError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		msg = resp.Status
	}
	return errors.New(msg)
}
