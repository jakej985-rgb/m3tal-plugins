package native

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
)

// ProbeOptions controls binary paths for capability detection (injectable for tests).
type ProbeOptions struct {
	BwrapPath      string
	SystemdRunPath string
}

// DetectCapabilities inspects host Linux sandbox readiness (Bubblewrap, namespaces, cgroups v2, seccomp, systemd-run).
func DetectCapabilities(ctx context.Context, opts ProbeOptions) execution.SystemCapabilities {
	caps := execution.SystemCapabilities{}

	bwrap, ok := validateBwrapBinary(opts.BwrapPath)
	if ok {
		if info, err := os.Stat(bwrap); err == nil && !info.IsDir() {
			pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			out, err := exec.CommandContext(pctx, "bwrap", "--version").CombinedOutput()
			if err == nil {
				caps.BubblewrapAvailable = true
				caps.BubblewrapVersion = strings.TrimSpace(string(out))
			}
			// Verify user/mount/PID namespace creation actually works on this kernel.
			testCmd := exec.CommandContext(pctx, "bwrap",
				"--unshare-user", "--unshare-pid",
				"--ro-bind", "/", "/",
				"--dev", "/dev",
				"--proc", "/proc",
				"/bin/true",
			)
			if err := testCmd.Run(); err == nil {
				caps.UserNamespaces = true
			}
		}
	}

	if _, err := os.Stat("/sys/fs/cgroup/cgroup.controllers"); err == nil {
		caps.CgroupsV2 = true
	}

	systemdRun := opts.SystemdRunPath
	if systemdRun == "" {
		if resolved, err := exec.LookPath("systemd-run"); err == nil {
			systemdRun = resolved
		}
	}
	if systemdRun != "" {
		caps.SystemdRunAvailable = true
	}

	if data, err := os.ReadFile("/proc/self/status"); err == nil {
		if strings.Contains(string(data), "Seccomp:") {
			caps.SeccompSupported = true
		}
	}
	if _, err := exec.LookPath("docker"); err == nil {
		caps.DockerAvailable = true
	}

	return caps
}

// EvaluateNativeStatus converts SystemCapabilities into a BackendStatus.
func EvaluateNativeStatus(caps execution.SystemCapabilities) execution.BackendStatus {
	st := execution.BackendStatus{
		Name:    "native",
		Enabled: true,
	}
	if !caps.BubblewrapAvailable {
		st.Available = false
		st.Errors = append(st.Errors, "bubblewrap (bwrap) binary not found or not executable; native sandbox refuses to start (fail closed)")
		return st
	}
	if !caps.UserNamespaces {
		st.Available = false
		st.Errors = append(st.Errors, "Linux user/PID namespace isolation failed probe; check kernel unprivileged_userns_clone or AppArmor bwrap profile")
		return st
	}
	st.Available = true
	st.Details = fmt.Sprintf("%s (namespaces=ok, cgroups_v2=%v, seccomp=%v, systemd_run=%v)",
		caps.BubblewrapVersion, caps.CgroupsV2, caps.SeccompSupported, caps.SystemdRunAvailable)
	if !caps.CgroupsV2 {
		st.Warnings = append(st.Warnings, "cgroups v2 controller file not detected; falling back to POSIX rlimits")
	}
	return st
}

func validateBwrapBinary(rawPath string) (string, bool) {
	bwrap := rawPath
	if bwrap == "" {
		resolved, err := exec.LookPath("bwrap")
		if err != nil {
			return "", false
		}
		bwrap = resolved
	}
	if bwrap == "bwrap" || strings.HasSuffix(bwrap, "/bwrap") {
		return bwrap, true
	}
	return "", false
}
