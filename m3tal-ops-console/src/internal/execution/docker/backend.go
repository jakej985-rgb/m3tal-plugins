package docker

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"syscall"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
)

// BuildHardenedContainerSpec builds a least-privilege container payload for isolated Docker terminal sessions.
// It never mounts /var/run/docker.sock, never enables Privileged, drops all capabilities,
// enforces no-new-privileges, uses a read-only rootfs, and runs as non-root.
func BuildHardenedContainerSpec(cfg config.Config, scfg execution.SessionConfig) CreateContainerRequest {
	image := scfg.DockerImage
	if image == "" {
		image = cfg.DockerDefaultImage
	}
	if image == "" {
		image = "alpine:3.20"
	}
	shell := scfg.Shell
	if shell == "" {
		shell = "/bin/sh"
	}
	netMode := "none"
	if scfg.NetworkPolicy == "allowed" {
		netMode = "bridge"
	}

	var binds []string
	for _, ws := range scfg.Workspaces {
		if !ws.Enabled {
			continue
		}
		mode := "ro"
		if ws.Mode == "rw" {
			mode = "rw"
		}
		binds = append(binds, fmt.Sprintf("%s:/workspace/%s:%s", ws.RootPath, ws.ID, mode))
	}

	memBytes := int64(scfg.MemoryLimitMB) * 1024 * 1024
	if memBytes <= 0 {
		memBytes = 512 * 1024 * 1024
	}
	nanoCPUs := int64(scfg.CPUQuotaPercent) * 10_000_000
	if nanoCPUs <= 0 {
		nanoCPUs = 1_000_000_000
	}
	pids := int64(scfg.MaxPIDs)
	if pids <= 0 {
		pids = 128
	}

	return CreateContainerRequest{
		Image:        image,
		Cmd:          []string{shell, "-i"},
		User:         "65534:65534", // nobody non-root user
		Tty:          true,
		OpenStdin:    true,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Env:          []string{"TERM=xterm-256color", "HOME=/tmp"},
		Labels: map[string]string{
			"io.m3tal.plugin":     "ops-console",
			"io.m3tal.session_id": scfg.SessionID,
		},
		HostConfig: HostConfig{
			ReadonlyRootfs: true,
			CapDrop:        []string{"ALL"},
			SecurityOpt:    []string{"no-new-privileges:true"},
			Privileged:     false,
			Memory:         memBytes,
			NanoCpus:       nanoCPUs,
			PidsLimit:      pids,
			NetworkMode:    netMode,
			Binds:          binds,
			Tmpfs:          map[string]string{"/tmp": "rw,noexec,nosuid,size=64m"},
			AutoRemove:     true,
		},
	}
}

// DockerBackend implements execution.ExecutionBackend for isolated Docker sandbox terminals (disabled by default).
type DockerBackend struct {
	cfgFn   func() config.Config
	adapter *Adapter
}

// NewDockerBackend creates an optional DockerBackend.
func NewDockerBackend(cfgFn func() config.Config, adapter *Adapter) *DockerBackend {
	return &DockerBackend{cfgFn: cfgFn, adapter: adapter}
}

func (b *DockerBackend) Name() string { return "docker" }

func (b *DockerBackend) Probe(ctx context.Context) execution.BackendStatus {
	cfg := b.cfgFn()
	st := execution.BackendStatus{
		Name:    "docker",
		Enabled: cfg.DockerEnabled && cfg.DockerTerminalEnabled,
	}
	if !cfg.DockerEnabled || !cfg.DockerTerminalEnabled {
		st.Available = false
		st.Details = "Disabled by policy (optional backend; enable docker_enabled & docker_terminal_enabled)"
		return st
	}
	if err := b.adapter.Ping(ctx); err != nil {
		st.Available = false
		st.Errors = append(st.Errors, err.Error())
		return st
	}
	st.Available = true
	st.Details = "Docker Engine reachable via controlled adapter"
	return st
}

func (b *DockerBackend) CreateSession(ctx context.Context, scfg execution.SessionConfig) (*execution.ExecutionHandle, error) {
	cfg := b.cfgFn()
	if !cfg.DockerEnabled || !cfg.DockerTerminalEnabled {
		return nil, errors.New("docker terminal backend is disabled by policy")
	}
	client := b.adapter.getClient()
	spec := BuildHardenedContainerSpec(cfg, scfg)
	cid, err := client.CreateContainer(ctx, "m3tal-ops-"+scfg.SessionID, spec)
	if err != nil {
		return nil, err
	}
	return &execution.ExecutionHandle{
		SessionID: scfg.SessionID,
		Backend:   b.Name(),
		Target:    cid,
		Metadata:  map[string]string{"container_id": cid, "image": spec.Image},
		Stream: &dockerPTYStream{
			client:      client,
			dockerHost:  cfg.DockerHost,
			containerID: cid,
			cols:        scfg.Cols,
			rows:        scfg.Rows,
		},
	}, nil
}

func (b *DockerBackend) StartSession(ctx context.Context, handle *execution.ExecutionHandle) (execution.PTYStream, error) {
	stream, ok := handle.Stream.(*dockerPTYStream)
	if !ok {
		return nil, errors.New("unexpected docker stream type")
	}
	if err := stream.start(ctx); err != nil {
		_ = b.StopSession(ctx, handle)
		return nil, err
	}
	return stream, nil
}

func (b *DockerBackend) ResizeSession(ctx context.Context, handle *execution.ExecutionHandle, cols, rows uint16) error {
	return b.adapter.getClient().ResizeContainer(ctx, handle.Target, cols, rows)
}

func (b *DockerBackend) SignalSession(_ context.Context, handle *execution.ExecutionHandle, sig syscall.Signal) error {
	if handle == nil || handle.Stream == nil {
		return nil
	}
	return handle.Stream.Signal(sig)
}

func (b *DockerBackend) StopSession(ctx context.Context, handle *execution.ExecutionHandle) error {
	if handle == nil {
		return nil
	}
	if handle.Stream != nil {
		_ = handle.Stream.Close()
	}
	if handle.Target != "" {
		return b.adapter.getClient().RemoveContainer(ctx, handle.Target)
	}
	return nil
}

// DockerExecBackend implements constrained exec into allowlisted existing containers (disabled by default).
type DockerExecBackend struct {
	cfgFn   func() config.Config
	adapter *Adapter
}

// NewDockerExecBackend creates a constrained DockerExecBackend.
func NewDockerExecBackend(cfgFn func() config.Config, adapter *Adapter) *DockerExecBackend {
	return &DockerExecBackend{cfgFn: cfgFn, adapter: adapter}
}

func (b *DockerExecBackend) Name() string { return "docker-exec" }

func (b *DockerExecBackend) Probe(ctx context.Context) execution.BackendStatus {
	cfg := b.cfgFn()
	st := execution.BackendStatus{
		Name:    "docker-exec",
		Enabled: cfg.DockerEnabled && cfg.DockerExecEnabled,
	}
	if !st.Enabled {
		st.Available = false
		st.Details = "Disabled by policy (requires docker_enabled + docker_exec_enabled + target allowlist)"
		return st
	}
	if err := b.adapter.Ping(ctx); err != nil {
		st.Available = false
		st.Errors = append(st.Errors, err.Error())
		return st
	}
	st.Available = true
	st.Details = fmt.Sprintf("allowlisted_targets=%d", len(cfg.DockerAllowedContainers))
	return st
}

func (b *DockerExecBackend) CreateSession(ctx context.Context, scfg execution.SessionConfig) (*execution.ExecutionHandle, error) {
	if err := b.adapter.ValidateExecTarget(scfg.OwnerSubject, scfg.DockerContainerID); err != nil {
		return nil, err
	}
	cfg := b.cfgFn()
	client := b.adapter.getClient()
	shell := scfg.Shell
	if shell == "" {
		shell = "/bin/sh"
	}
	execID, err := client.CreateExec(ctx, scfg.DockerContainerID, []string{shell}, "65534:65534")
	if err != nil {
		return nil, err
	}
	return &execution.ExecutionHandle{
		SessionID: scfg.SessionID,
		Backend:   b.Name(),
		Target:    scfg.DockerContainerID,
		Metadata:  map[string]string{"exec_id": execID, "container_id": scfg.DockerContainerID},
		Stream: &dockerExecStream{
			client:     client,
			dockerHost: cfg.DockerHost,
			execID:     execID,
			cols:       scfg.Cols,
			rows:       scfg.Rows,
		},
	}, nil
}

func (b *DockerExecBackend) StartSession(ctx context.Context, handle *execution.ExecutionHandle) (execution.PTYStream, error) {
	stream, ok := handle.Stream.(*dockerExecStream)
	if !ok {
		return nil, errors.New("unexpected exec stream")
	}
	if err := stream.start(ctx); err != nil {
		return nil, err
	}
	return stream, nil
}

func (b *DockerExecBackend) ResizeSession(ctx context.Context, handle *execution.ExecutionHandle, cols, rows uint16) error {
	return handle.Stream.Resize(cols, rows)
}

func (b *DockerExecBackend) SignalSession(_ context.Context, handle *execution.ExecutionHandle, sig syscall.Signal) error {
	if handle == nil || handle.Stream == nil {
		return nil
	}
	return handle.Stream.Signal(sig)
}

func (b *DockerExecBackend) StopSession(_ context.Context, handle *execution.ExecutionHandle) error {
	if handle == nil || handle.Stream == nil {
		return nil
	}
	return handle.Stream.Close()
}

type dockerPTYStream struct {
	client      *Client
	dockerHost  string
	containerID string
	cols        uint16
	rows        uint16

	mu     sync.Mutex
	conn   *HijackedConn
	closed bool
}

func (s *dockerPTYStream) start(ctx context.Context) error {
	hc, err := s.client.AttachContainer(ctx, s.dockerHost, s.containerID)
	if err != nil {
		return err
	}
	if err := s.client.StartContainer(ctx, s.containerID); err != nil {
		_ = hc.Conn.Close()
		return err
	}
	if s.cols > 0 && s.rows > 0 {
		_ = s.client.ResizeContainer(ctx, s.containerID, s.cols, s.rows)
	}
	s.mu.Lock()
	s.conn = hc
	s.mu.Unlock()
	return nil
}

func (s *dockerPTYStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	c := s.conn
	s.mu.Unlock()
	if c == nil {
		return 0, errors.New("not attached")
	}
	return c.Reader.Read(p)
}

func (s *dockerPTYStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	c := s.conn
	s.mu.Unlock()
	if c == nil {
		return 0, errors.New("not attached")
	}
	return c.Conn.Write(p)
}

func (s *dockerPTYStream) Resize(cols, rows uint16) error {
	return s.client.ResizeContainer(context.Background(), s.containerID, cols, rows)
}

func (s *dockerPTYStream) Signal(sig syscall.Signal) error {
	return sendTTYSignal(s.Write, sig)
}
func (s *dockerPTYStream) Wait() (int, error)            { return 0, nil }
func (s *dockerPTYStream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	c := s.conn
	s.mu.Unlock()
	if c != nil {
		return c.Conn.Close()
	}
	return nil
}

type dockerExecStream struct {
	client     *Client
	dockerHost string
	execID     string
	cols       uint16
	rows       uint16

	mu     sync.Mutex
	conn   *HijackedConn
	closed bool
}

func (s *dockerExecStream) start(ctx context.Context) error {
	hc, err := s.client.StartExecAttach(ctx, s.dockerHost, s.execID)
	if err != nil {
		return err
	}
	if s.cols > 0 && s.rows > 0 {
		_ = s.client.ResizeExec(ctx, s.execID, s.cols, s.rows)
	}
	s.mu.Lock()
	s.conn = hc
	s.mu.Unlock()
	return nil
}

func (s *dockerExecStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	c := s.conn
	s.mu.Unlock()
	if c == nil {
		return 0, errors.New("exec not attached")
	}
	return c.Reader.Read(p)
}

func (s *dockerExecStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	c := s.conn
	s.mu.Unlock()
	if c == nil {
		return 0, errors.New("exec not attached")
	}
	return c.Conn.Write(p)
}

func (s *dockerExecStream) Resize(cols, rows uint16) error {
	return s.client.ResizeExec(context.Background(), s.execID, cols, rows)
}

func (s *dockerExecStream) Signal(sig syscall.Signal) error {
	return sendTTYSignal(s.Write, sig)
}

func sendTTYSignal(writeFn func([]byte) (int, error), sig syscall.Signal) error {
	var b byte
	switch sig {
	case syscall.SIGINT:
		b = 0x03 // ETX (^C)
	case syscall.SIGQUIT:
		b = 0x1c // FS (^\)
	case syscall.SIGTSTP:
		b = 0x1a // SUB (^Z)
	default:
		return nil
	}
	_, err := writeFn([]byte{b})
	return err
}
func (s *dockerExecStream) Wait() (int, error)            { return 0, nil }
func (s *dockerExecStream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	c := s.conn
	s.mu.Unlock()
	if c != nil {
		return c.Conn.Close()
	}
	return nil
}
