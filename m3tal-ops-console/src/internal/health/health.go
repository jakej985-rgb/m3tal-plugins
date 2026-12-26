package health

import (
	"context"
	"time"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution/native"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/ssh"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/terminal"
)

// Version defaults to the manifest version and can be overridden at build time via -ldflags.
var Version = "0.1.4"

// Report is a sanitized operational health & diagnostics snapshot (never exposes secrets).
type Report struct {
	Status          string                       `json:"status"` // "ok" or "degraded"
	Version         string                       `json:"version"`
	Timestamp       time.Time                    `json:"timestamp"`
	ListenAddr      string                       `json:"listen_addr"`
	DefaultBackend  string                       `json:"default_backend"`
	ActiveSessions  int                          `json:"active_sessions"`
	WorkspacesCount int                          `json:"workspaces_count"`
	SSHEnabled      bool                         `json:"ssh_enabled"`
	SSHProfiles     int                          `json:"ssh_profiles"`
	SSHKeys         int                          `json:"ssh_keys"`
	PinnedHosts     int                          `json:"pinned_hosts"`
	DockerEnabled   bool                         `json:"docker_enabled"`
	Capabilities    execution.SystemCapabilities `json:"capabilities"`
}

// Collector aggregates sanitized health across all subsystems.
type Collector struct {
	cfgFn      func() config.Config
	router     *execution.ExecutionRouter
	sessions   *terminal.SessionManager
	profiles   *ssh.ProfileStore
	keystore   *ssh.KeyStore
	knownHosts *ssh.KnownHostsStore
}

// NewCollector builds a health Collector.
func NewCollector(
	cfgFn func() config.Config,
	router *execution.ExecutionRouter,
	sessions *terminal.SessionManager,
	profiles *ssh.ProfileStore,
	keystore *ssh.KeyStore,
	knownHosts *ssh.KnownHostsStore,
) *Collector {
	return &Collector{
		cfgFn:      cfgFn,
		router:     router,
		sessions:   sessions,
		profiles:   profiles,
		keystore:   keystore,
		knownHosts: knownHosts,
	}
}

// Collect probes subsystem health without leaking credentials.
func (c *Collector) Collect(ctx context.Context) Report {
	cfg := c.cfgFn()
	caps := native.DetectCapabilities(ctx, native.ProbeOptions{})
	if c.router != nil {
		caps.Backends = c.router.ProbeAll(ctx)
	}

	status := "ok"
	for _, b := range caps.Backends {
		if b.Name == cfg.DefaultBackend && !b.Available {
			status = "degraded"
			break
		}
	}

	wsCount := 0
	for _, w := range cfg.Workspaces {
		if w.Enabled {
			wsCount++
		}
	}

	activeSess := 0
	if c.sessions != nil {
		activeSess = c.sessions.ActiveCount()
	}

	var sshProfs, sshKeys, pinned int
	if c.profiles != nil {
		sshProfs = len(c.profiles.List())
	}
	if c.keystore != nil {
		sshKeys = len(c.keystore.List())
	}
	if c.knownHosts != nil {
		pinned = len(c.knownHosts.List())
	}

	return Report{
		Status:          status,
		Version:         Version,
		Timestamp:       time.Now().UTC(),
		ListenAddr:      cfg.ListenAddr,
		DefaultBackend:  cfg.DefaultBackend,
		ActiveSessions:  activeSess,
		WorkspacesCount: wsCount,
		SSHEnabled:      cfg.SSHEnabled,
		SSHProfiles:     sshProfs,
		SSHKeys:         sshKeys,
		PinnedHosts:     pinned,
		DockerEnabled:   cfg.DockerEnabled,
		Capabilities:    caps,
	}
}
