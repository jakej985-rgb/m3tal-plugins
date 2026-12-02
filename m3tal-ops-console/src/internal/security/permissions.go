package security

import (
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
)

// Capability identifies a fine-grained authorization grant inside Ops Console.
type Capability string

const (
	CapTerminalNative  Capability = "terminal.native"
	CapTerminalDocker  Capability = "terminal.docker"
	CapWorkspaceRead   Capability = "workspace.read"
	CapWorkspaceWrite  Capability = "workspace.write"
	CapSSHConnect      Capability = "ssh.connect"
	CapSSHKeysManage   Capability = "ssh.keys.manage"
	CapDockerRead      Capability = "docker.read"
	CapDockerLifecycle Capability = "docker.lifecycle"
	CapDockerExec      Capability = "docker.exec"
)

// Role defines the coarse access tier granted via M3tal Core.
type Role string

const (
	RoleViewer   Role = "viewer"
	RoleOperator Role = "operator"
	RoleAdmin    Role = "admin"
)

// Principal represents an authenticated user/session context.
type Principal struct {
	Subject      string       `json:"subject"`
	Role         Role         `json:"role"`
	Capabilities []Capability `json:"capabilities"`
	SessionID    string       `json:"session_id"`
}

// RoleCapabilities returns the default capability set for a given role.
func RoleCapabilities(role Role) []Capability {
	switch role {
	case RoleAdmin:
		return []Capability{
			CapTerminalNative, CapTerminalDocker,
			CapWorkspaceRead, CapWorkspaceWrite,
			CapSSHConnect, CapSSHKeysManage,
			CapDockerRead, CapDockerLifecycle, CapDockerExec,
		}
	case RoleOperator:
		return []Capability{
			CapTerminalNative, CapWorkspaceRead, CapSSHConnect, CapDockerRead,
		}
	default:
		return []Capability{}
	}
}

// Authorize checks both principal grant and config default-deny feature toggles.
func Authorize(p Principal, cap Capability, cfg config.Config) (bool, string) {
	hasGrant := false
	for _, c := range p.Capabilities {
		if c == cap {
			hasGrant = true
			break
		}
	}
	if !hasGrant {
		return false, "principal lacks capability " + string(cap)
	}

	switch cap {
	case CapTerminalNative:
		return true, ""
	case CapTerminalDocker:
		if !cfg.DockerEnabled || !cfg.DockerTerminalEnabled {
			return false, "docker terminal backend is disabled by configuration"
		}
	case CapWorkspaceRead:
		if len(cfg.Workspaces) == 0 {
			return false, "no workspaces configured"
		}
	case CapWorkspaceWrite:
		if len(cfg.Workspaces) == 0 {
			return false, "no workspaces configured"
		}
	case CapSSHConnect, CapSSHKeysManage:
		if !cfg.SSHEnabled {
			return false, "SSH host access is disabled by configuration"
		}
	case CapDockerRead:
		if !cfg.DockerEnabled {
			return false, "Docker operations are disabled by configuration"
		}
	case CapDockerLifecycle:
		if !cfg.DockerEnabled || !cfg.DockerLifecycleEnabled {
			return false, "Docker lifecycle operations are disabled by configuration"
		}
	case CapDockerExec:
		if !cfg.DockerEnabled || !cfg.DockerExecEnabled {
			return false, "Docker exec is disabled by configuration"
		}
	default:
		return false, "unknown capability"
	}
	return true, ""
}
