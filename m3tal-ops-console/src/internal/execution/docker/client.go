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
	"strings"
	"time"
)

// Client communicates with the Docker Engine REST API over Unix socket or HTTP (for testing).
type Client struct {
	httpClient *http.Client
	baseURL    string
}

// NewClient constructs a Docker Engine API Client from a host URI (e.g. unix:///var/run/docker.sock).
func NewClient(dockerHost string) *Client {
	if dockerHost == "" {
		dockerHost = "unix:///var/run/docker.sock"
	}
	if strings.HasPrefix(dockerHost, "unix://") {
		sockPath := strings.TrimPrefix(dockerHost, "unix://")
		tr := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sockPath)
			},
		}
		return &Client{
			httpClient: &http.Client{Transport: tr, Timeout: 30 * time.Second},
			baseURL:    "http://docker",
		}
	}
	return &Client{
		httpClient: &http.Client{Timeout: 30 * time.Second},
		baseURL:    strings.TrimRight(dockerHost, "/"),
	}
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/_ping", nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("docker ping returned HTTP %d", resp.StatusCode)
	}
	return nil
}

// ListContainers returns container inventory with Compose project labels.
func (c *Client) ListContainers(ctx context.Context, all bool) ([]ContainerSummary, error) {
	u := fmt.Sprintf("%s/containers/json?all=%v", c.baseURL, all)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, readDockerError(resp)
	}
	var raw []rawDockerContainer
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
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
	u := fmt.Sprintf("%s/containers/%s/json", c.baseURL, url.PathEscape(idOrName))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, readDockerError(resp)
	}
	var data map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	return data, nil
}

// ContainerLogs fetches bounded stdout/stderr logs for a container, stripping Docker 8-byte multiplex headers when present.
func (c *Client) ContainerLogs(ctx context.Context, idOrName string, tail int) (string, error) {
	if tail <= 0 || tail > 2000 {
		tail = 200
	}
	u := fmt.Sprintf("%s/containers/%s/logs?stdout=1&stderr=1&timestamps=1&tail=%d", c.baseURL, url.PathEscape(idOrName), tail)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", readDockerError(resp)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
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
	u := fmt.Sprintf("%s/containers/%s/%s", c.baseURL, url.PathEscape(idOrName), action)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return readDockerError(resp)
	}
	return nil
}

// CreateContainerRequest defines the hardened Docker container payload.
type CreateContainerRequest struct {
	Image       string            `json:"Image"`
	Cmd         []string          `json:"Cmd"`
	User        string            `json:"User"`
	Tty         bool              `json:"Tty"`
	OpenStdin   bool              `json:"OpenStdin"`
	AttachStdin bool              `json:"AttachStdin"`
	AttachStdout bool             `json:"AttachStdout"`
	AttachStderr bool             `json:"AttachStderr"`
	Env         []string          `json:"Env,omitempty"`
	Labels      map[string]string `json:"Labels,omitempty"`
	HostConfig  HostConfig        `json:"HostConfig"`
}

// HostConfig enforces container security defaults.
type HostConfig struct {
	ReadonlyRootfs bool     `json:"ReadonlyRootfs"`
	CapDrop        []string `json:"CapDrop"`
	SecurityOpt    []string `json:"SecurityOpt"`
	Privileged     bool     `json:"Privileged"`
	Memory         int64    `json:"Memory"`
	NanoCpus       int64    `json:"NanoCpus"`
	PidsLimit      int64    `json:"PidsLimit"`
	NetworkMode    string   `json:"NetworkMode"`
	Binds          []string `json:"Binds,omitempty"`
	Tmpfs          map[string]string `json:"Tmpfs,omitempty"`
	AutoRemove     bool     `json:"AutoRemove"`
}

// CreateContainer creates a container and returns its ID.
func (c *Client) CreateContainer(ctx context.Context, name string, payload CreateContainerRequest) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	u := fmt.Sprintf("%s/containers/create?name=%s", c.baseURL, url.QueryEscape(name))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", readDockerError(resp)
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// StartContainer starts a created container.
func (c *Client) StartContainer(ctx context.Context, id string) error {
	u := fmt.Sprintf("%s/containers/%s/start", c.baseURL, url.PathEscape(id))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return readDockerError(resp)
	}
	return nil
}

// RemoveContainer force-removes a sandbox container.
func (c *Client) RemoveContainer(ctx context.Context, id string) error {
	u := fmt.Sprintf("%s/containers/%s?force=1", c.baseURL, url.PathEscape(id))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		return readDockerError(resp)
	}
	return nil
}

// ResizeContainer resizes a TTY container.
func (c *Client) ResizeContainer(ctx context.Context, id string, cols, rows uint16) error {
	u := fmt.Sprintf("%s/containers/%s/resize?h=%d&w=%d", c.baseURL, url.PathEscape(id), rows, cols)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return readDockerError(resp)
	}
	return nil
}

// HijackedConn wraps an upgraded Docker attach/exec connection.
type HijackedConn struct {
	Conn   net.Conn
	Reader *bufio.Reader
}

// AttachContainer attaches to a TTY container via HTTP connection upgrade.
func (c *Client) AttachContainer(ctx context.Context, dockerHost, id string) (*HijackedConn, error) {
	return c.hijackPost(ctx, dockerHost, fmt.Sprintf("/containers/%s/attach?stream=1&stdin=1&stdout=1&stderr=1", url.PathEscape(id)), nil)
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
	u := fmt.Sprintf("%s/containers/%s/exec", c.baseURL, url.PathEscape(containerID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", readDockerError(resp)
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", err
	}
	return out.ID, nil
}

// StartExecAttach hijacks an exec session with TTY enabled.
func (c *Client) StartExecAttach(ctx context.Context, dockerHost, execID string) (*HijackedConn, error) {
	raw, _ := json.Marshal(map[string]any{"Detach": false, "Tty": true})
	return c.hijackPost(ctx, dockerHost, fmt.Sprintf("/exec/%s/start", url.PathEscape(execID)), raw)
}

// ResizeExec resizes an active exec TTY.
func (c *Client) ResizeExec(ctx context.Context, execID string, cols, rows uint16) error {
	u := fmt.Sprintf("%s/exec/%s/resize?h=%d&w=%d", c.baseURL, url.PathEscape(execID), rows, cols)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return readDockerError(resp)
	}
	return nil
}

func (c *Client) hijackPost(ctx context.Context, dockerHost, path string, body []byte) (*HijackedConn, error) {
	if dockerHost == "" {
		dockerHost = "unix:///var/run/docker.sock"
	}
	var conn net.Conn
	var err error
	if strings.HasPrefix(dockerHost, "unix://") {
		sockPath := strings.TrimPrefix(dockerHost, "unix://")
		conn, err = (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", sockPath)
	} else {
		u, perr := url.Parse(dockerHost)
		if perr != nil {
			return nil, perr
		}
		conn, err = (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", u.Host)
	}
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker"+path, bytes.NewReader(body))
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
		req.ContentLength = int64(len(body))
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
