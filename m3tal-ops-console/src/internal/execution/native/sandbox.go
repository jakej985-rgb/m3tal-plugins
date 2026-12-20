package native

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
)

// SandboxSpec holds the prepared ephemeral filesystem and Bubblewrap arguments for a session.
type SandboxSpec struct {
	TempDir   string
	EtcDir    string
	WorkDir   string
	BwrapArgs []string
	Shell     string
}

// BuildSandboxSpec constructs a minimal isolated filesystem view and bwrap argv.
// Host root '/', '/etc/shadow', '/sys', and '/var/run/docker.sock' are never exposed.
func BuildSandboxSpec(cfg execution.SessionConfig, hostDirExists func(string) bool) (*SandboxSpec, error) {
	if hostDirExists == nil {
		hostDirExists = func(p string) bool {
			info, err := os.Stat(p)
			return err == nil && info.IsDir()
		}
	}

	tempDir, err := os.MkdirTemp("", "m3tal-ops-sbx-"+sanitizeTag(cfg.SessionID)+"-")
	if err != nil {
		return nil, fmt.Errorf("create sandbox staging dir: %w", err)
	}
	if err := os.Chmod(tempDir, 0o700); err != nil {
		removeValidatedTempDir(tempDir)
		return nil, err
	}

	etcDir := filepath.Join(tempDir, "etc")
	workDir := filepath.Join(tempDir, "workspace")
	if err := os.MkdirAll(etcDir, 0o755); err != nil {
		removeValidatedTempDir(tempDir)
		return nil, err
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		removeValidatedTempDir(tempDir)
		return nil, err
	}

	if err := writeSanitizedEtc(etcDir); err != nil {
		removeValidatedTempDir(tempDir)
		return nil, err
	}

	shell := cfg.Shell
	if shell == "" {
		shell = "/bin/sh"
	}

	args := []string{
		"--unshare-user",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
		"--die-with-parent",
		"--new-session",
		"--clearenv",
		"--setenv", "TERM", "xterm-256color",
		"--setenv", "PATH", "/usr/local/bin:/usr/bin:/bin",
		"--setenv", "HOME", "/workspace",
		"--setenv", "LANG", "C.UTF-8",
		"--setenv", "PS1", "[ops-sandbox:\\w]$ ",
	}

	if cfg.NetworkPolicy != "allowed" {
		args = append(args, "--unshare-net")
	}

	// Read-only runtime directories (never host '/', '/sys', '/etc/shadow', or docker.sock).
	for _, sysPath := range []string{"/usr", "/bin", "/lib", "/lib64"} {
		if hostDirExists(sysPath) {
			args = append(args, "--ro-bind", sysPath, sysPath)
		}
	}

	// Minimal sanitized /etc and private /tmp, /dev, /proc.
	args = append(args,
		"--ro-bind", etcDir, "/etc",
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
		"--bind", workDir, "/workspace",
	)

	// Explicitly allowlisted workspaces only (RO or RW).
	for _, ws := range cfg.Workspaces {
		if !ws.Enabled {
			continue
		}
		target := filepath.Join("/workspace", ws.ID)
		if ws.Mode == "rw" {
			args = append(args, "--bind", ws.RootPath, target)
		} else {
			args = append(args, "--ro-bind", ws.RootPath, target)
		}
	}

	args = append(args, "--chdir", "/workspace", shell, "-i")

	return &SandboxSpec{
		TempDir:   tempDir,
		EtcDir:    etcDir,
		WorkDir:   workDir,
		BwrapArgs: args,
		Shell:     shell,
	}, nil
}

func writeSanitizedEtc(etcDir string) error {
	files := map[string]string{
		"passwd":   "root:x:0:0:root:/root:/bin/sh\nops:x:1000:1000:M3tal Sandbox:/workspace:/bin/sh\n",
		"group":    "root:x:0:\nops:x:1000:\n",
		"hostname": "m3tal-ops-sandbox\n",
		"hosts":    "127.0.0.1 localhost m3tal-ops-sandbox\n",
		"nsswitch.conf": "passwd: files\ngroup: files\nhosts: files dns\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(etcDir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func sanitizeTag(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "sess"
	}
	return b.String()
}

// Cleanup removes the ephemeral sandbox staging directory.
func (s *SandboxSpec) Cleanup() {
	if s != nil && s.TempDir != "" {
		removeValidatedTempDir(s.TempDir)
	}
}

func removeValidatedTempDir(rawDir string) {
	target, ok := cleanStagingTempDir(rawDir)
	if !ok {
		return
	}
	if err := os.RemoveAll(target); err != nil {
		fmt.Fprintf(os.Stderr, "[m3tal-ops-console] staging cleanup %s: %v\n", target, err)
	}
}

func cleanStagingTempDir(rawDir string) (string, bool) {
	if rawDir == "" {
		return "", false
	}
	base := filepath.Clean(os.TempDir())
	cleaned := filepath.Clean(rawDir)
	rel, err := filepath.Rel(base, cleaned)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.Join(base, rel), true
}

// FilterAuthorizedWorkspaces returns only enabled workspaces from cfg.
func FilterAuthorizedWorkspaces(all []config.WorkspaceProfile) []config.WorkspaceProfile {
	var out []config.WorkspaceProfile
	for _, ws := range all {
		if ws.Enabled {
			out = append(out, ws)
		}
	}
	return out
}
