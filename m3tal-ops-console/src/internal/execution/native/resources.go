package native

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// WrapWithSystemdScope wraps command argv with `systemd-run --user --scope` when cgroups v2
// delegation is active, enforcing MemoryMax, CPUQuota, and TasksMax at the cgroup layer.
func WrapWithSystemdScope(sessionID string, memMB, cpuPercent, maxPIDs int, cmdPath string, cmdArgs []string) (string, []string, bool) {
	systemdRun, err := exec.LookPath("systemd-run")
	if err != nil {
		return cmdPath, cmdArgs, false
	}
	// Probe quickly whether user systemd manager is reachable in this environment.
	if err := exec.Command(systemdRun, "--user", "--scope", "--quiet", "/bin/true").Run(); err != nil {
		return cmdPath, cmdArgs, false
	}

	unit := "m3tal-ops-" + sanitizeTag(sessionID)
	scopeArgs := []string{
		"--user",
		"--scope",
		"--quiet",
		"--unit=" + unit,
		"-p", fmt.Sprintf("MemoryMax=%dM", memMB),
		"-p", fmt.Sprintf("CPUQuota=%d%%", cpuPercent),
		"-p", fmt.Sprintf("TasksMax=%d", maxPIDs),
		cmdPath,
	}
	scopeArgs = append(scopeArgs, cmdArgs...)
	return systemdRun, scopeArgs, true
}

// BuildUlimitCommandPrefix returns a shell wrapper enforcing POSIX memory/PID limits
// inside the sandbox as defense-in-depth when systemd scope delegation is unavailable.
func BuildUlimitShellWrapper(memMB, maxPIDs int, innerShell string) string {
	kb := memMB * 1024
	var parts []string
	if maxPIDs > 0 {
		parts = append(parts, "ulimit -u "+strconv.Itoa(maxPIDs)+" 2>/dev/null || true")
	}
	if kb > 0 {
		parts = append(parts, "ulimit -v "+strconv.Itoa(kb)+" 2>/dev/null || true")
	}
	parts = append(parts, "exec "+innerShell+" -i")
	return strings.Join(parts, "; ")
}
