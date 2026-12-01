package execution

import (
	"context"
	"io"
	"syscall"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
)

// PTYStream represents an interactive bidirectional terminal stream with resize and signal support.
type PTYStream interface {
	io.ReadWriteCloser
	Resize(cols, rows uint16) error
	Signal(sig syscall.Signal) error
	Wait() (int, error)
}

// SessionConfig contains validated parameters passed to an ExecutionBackend.
type SessionConfig struct {
	SessionID         string
	OwnerSubject      string
	Backend           string // "native", "docker", "ssh"
	Shell             string
	Cols              uint16
	Rows              uint16
	NetworkPolicy     string
	MemoryLimitMB     int
	CPUQuotaPercent   int
	MaxPIDs           int
	Workspaces        []config.WorkspaceProfile
	DockerImage       string
	DockerContainerID string // For constrained container exec
	SSHProfileID      string
}

// ExecutionHandle tracks backend-owned runtime state for a session.
type ExecutionHandle struct {
	SessionID string
	Backend   string
	PID       int
	TempDir   string
	Target    string
	Stream    PTYStream
	Metadata  map[string]string
}

// BackendStatus describes probe results for a single execution backend.
type BackendStatus struct {
	Name      string   `json:"name"`
	Available bool     `json:"available"`
	Enabled   bool     `json:"enabled"`
	Details   string   `json:"details,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
	Errors    []string `json:"errors,omitempty"`
}

// SystemCapabilities summarizes host sandbox and optional runtime readiness.
type SystemCapabilities struct {
	BubblewrapAvailable bool            `json:"bubblewrap_available"`
	BubblewrapVersion   string          `json:"bubblewrap_version,omitempty"`
	UserNamespaces      bool            `json:"user_namespaces"`
	CgroupsV2           bool            `json:"cgroups_v2"`
	SystemdRunAvailable bool            `json:"systemd_run_available"`
	SeccompSupported    bool            `json:"seccomp_supported"`
	DockerAvailable     bool            `json:"docker_available"`
	Backends            []BackendStatus `json:"backends"`
}

// ExecutionBackend defines the backend-agnostic terminal runtime contract.
type ExecutionBackend interface {
	Name() string
	Probe(ctx context.Context) BackendStatus
	CreateSession(ctx context.Context, cfg SessionConfig) (*ExecutionHandle, error)
	StartSession(ctx context.Context, handle *ExecutionHandle) (PTYStream, error)
	ResizeSession(ctx context.Context, handle *ExecutionHandle, cols, rows uint16) error
	SignalSession(ctx context.Context, handle *ExecutionHandle, sig syscall.Signal) error
	StopSession(ctx context.Context, handle *ExecutionHandle) error
}
