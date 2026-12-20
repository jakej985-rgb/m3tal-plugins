package docker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
)

var (
	ErrDockerDisabled          = errors.New("Docker operations are disabled by configuration")
	ErrDockerLifecycleDisabled = errors.New("Docker lifecycle mutations are disabled by configuration")
	ErrDockerExecDisabled      = errors.New("Docker container exec is disabled by configuration")
	ErrConfirmationRequired    = errors.New("explicit user confirmation is required for container lifecycle actions")
	ErrTargetNotAllowlisted    = errors.New("container target is not in docker_allowed_containers allowlist")
)

// Adapter enforces read-only-first Docker troubleshooting policies and explicit allowlists.
type Adapter struct {
	cfgFn        func() config.Config
	client       *Client
	audit        *security.AuditLogger
	clientMu     sync.Mutex
	cachedClient *Client
	cachedHost   string
}

// NewAdapter constructs a Docker Adapter with optional custom Client (for mock API testing).
func NewAdapter(cfgFn func() config.Config, client *Client, audit *security.AuditLogger) *Adapter {
	return &Adapter{
		cfgFn:  cfgFn,
		client: client,
		audit:  audit,
	}
}

func (a *Adapter) getClient() *Client {
	if a.client != nil {
		return a.client
	}
	host := a.cfgFn().DockerHost
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	if a.cachedClient != nil && a.cachedHost == host {
		return a.cachedClient
	}
	a.cachedClient = NewClient(host)
	a.cachedHost = host
	return a.cachedClient
}

// Ping checks whether Docker is enabled and reachable.
func (a *Adapter) Ping(ctx context.Context) error {
	cfg := a.cfgFn()
	if !cfg.DockerEnabled {
		return ErrDockerDisabled
	}
	return a.getClient().Ping(ctx)
}

// ListContainers returns read-only container inventory.
func (a *Adapter) ListContainers(ctx context.Context, actor string) ([]ContainerSummary, error) {
	if !a.cfgFn().DockerEnabled {
		return nil, ErrDockerDisabled
	}
	list, err := a.getClient().ListContainers(ctx, true)
	if err != nil {
		a.logAudit("docker.list", actor, "", "error", err.Error())
		return nil, err
	}
	a.logAudit("docker.list", actor, "", "allow", "")
	return list, nil
}

// InspectContainer returns read-only container inspection data with secret-looking Env values redacted.
func (a *Adapter) InspectContainer(ctx context.Context, actor, containerID string) (map[string]any, error) {
	if !a.cfgFn().DockerEnabled {
		return nil, ErrDockerDisabled
	}
	data, err := a.getClient().InspectContainer(ctx, containerID)
	if err != nil {
		a.logAudit("docker.inspect", actor, containerID, "error", err.Error())
		return nil, err
	}
	redactDockerInspectEnv(data)
	a.logAudit("docker.inspect", actor, containerID, "allow", "")
	return data, nil
}

// ContainerLogs returns bounded read-only container logs.
func (a *Adapter) ContainerLogs(ctx context.Context, actor, containerID string, tail int) (string, error) {
	if !a.cfgFn().DockerEnabled {
		return "", ErrDockerDisabled
	}
	logs, err := a.getClient().ContainerLogs(ctx, containerID, tail)
	if err != nil {
		a.logAudit("docker.logs", actor, containerID, "error", err.Error())
		return "", err
	}
	a.logAudit("docker.logs", actor, containerID, "allow", "")
	return logs, nil
}

// LifecycleAction performs allowlisted start/stop/restart only with explicit confirmation.
func (a *Adapter) LifecycleAction(ctx context.Context, actor, containerID, action string, confirm bool) error {
	cfg := a.cfgFn()
	if !cfg.DockerEnabled {
		return ErrDockerDisabled
	}
	if !cfg.DockerLifecycleEnabled {
		a.logAudit("docker.lifecycle."+action, actor, containerID, "deny", ErrDockerLifecycleDisabled.Error())
		return ErrDockerLifecycleDisabled
	}
	if !confirm {
		a.logAudit("docker.lifecycle."+action, actor, containerID, "deny", ErrConfirmationRequired.Error())
		return ErrConfirmationRequired
	}
	if !isContainerAllowlisted(containerID, cfg.DockerAllowedContainers) {
		a.logAudit("docker.lifecycle."+action, actor, containerID, "deny", ErrTargetNotAllowlisted.Error())
		return fmt.Errorf("%w: %s", ErrTargetNotAllowlisted, containerID)
	}
	if err := a.getClient().LifecycleAction(ctx, containerID, action); err != nil {
		a.logAudit("docker.lifecycle."+action, actor, containerID, "error", err.Error())
		return err
	}
	a.logAudit("docker.lifecycle."+action, actor, containerID, "allow", "")
	return nil
}

// ValidateExecTarget verifies Docker exec policy and target allowlist before starting a constrained exec session.
func (a *Adapter) ValidateExecTarget(actor, containerID string) error {
	cfg := a.cfgFn()
	if !cfg.DockerEnabled {
		return ErrDockerDisabled
	}
	if !cfg.DockerExecEnabled {
		a.logAudit("docker.exec", actor, containerID, "deny", ErrDockerExecDisabled.Error())
		return ErrDockerExecDisabled
	}
	if !isContainerAllowlisted(containerID, cfg.DockerAllowedContainers) {
		a.logAudit("docker.exec", actor, containerID, "deny", ErrTargetNotAllowlisted.Error())
		return fmt.Errorf("%w: %s", ErrTargetNotAllowlisted, containerID)
	}
	return nil
}

func isContainerAllowlisted(target string, allowlist []string) bool {
	if len(allowlist) == 0 {
		return false
	}
	for _, allowed := range allowlist {
		if strings.TrimSpace(allowed) == target {
			return true
		}
	}
	return false
}

func redactDockerInspectEnv(data map[string]any) {
	cfgObj, ok := data["Config"].(map[string]any)
	if !ok {
		return
	}
	envSlice, ok := cfgObj["Env"].([]any)
	if !ok {
		return
	}
	for i, item := range envSlice {
		s, ok := item.(string)
		if !ok {
			continue
		}
		parts := strings.SplitN(s, "=", 2)
		if len(parts) != 2 {
			continue
		}
		k := strings.ToLower(parts[0])
		if strings.Contains(k, "secret") || strings.Contains(k, "token") || strings.Contains(k, "password") || strings.Contains(k, "key") {
			envSlice[i] = parts[0] + "=[REDACTED]"
		}
	}
}

func (a *Adapter) logAudit(action, actor, target, outcome, reason string) {
	if a.audit == nil {
		return
	}
	a.audit.Log(security.AuditEvent{
		Category: "docker",
		Action:   action,
		Actor:    actor,
		Target:   target,
		Outcome:  outcome,
		Reason:   reason,
	})
}
