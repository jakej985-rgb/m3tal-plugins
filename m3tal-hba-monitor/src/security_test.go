package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSecuritySmartctlRejectsMaliciousDevicePaths(t *testing.T) {
	called := false
	runner := &fakeSmartctlRunner{}
	probe := smartctlProbe{runner: runner, timeout: time.Second}
	badNames := []string{
		"",
		"sda1",
		"../etc/passwd",
		"sda;id",
		"sda && rm -rf /",
		"--test=short",
		"-a",
		"nvme0n1",
		"sda\x00evil",
		"../../dev/sda",
		"SDA",
	}
	for _, name := range badNames {
		t.Run(name, func(t *testing.T) {
			dev := BlockDevice{
				KernelName:    name,
				DriveEvidence: DriveEvidence{Protocol: driveProtocolSAS},
			}
			health := probe.Probe(context.Background(), dev, sasHealthTestObservedAt())
			if health.Availability != AvailabilityUnsupported {
				t.Fatalf("kernel name %q yielded %q, want unsupported", name, health.Availability)
			}
			if runner.calls != 0 {
				called = true
				t.Fatalf("smartctl must not execute for invalid name %q: %#v", name, runner.args)
			}
		})
	}
	if called {
		t.Fatal("malicious device path reached smartctl runner")
	}
}

func TestSecurityRejectsMutatingActions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	mutating := []string{
		"flash_firmware",
		"raid_rebuild",
		"create_partition",
		"format_disk",
		"mount_share",
		"run_selftest",
		"smart_selftest",
		"exec",
		"shell",
	}
	for _, action := range mutating {
		t.Run(action, func(t *testing.T) {
			raw := hbaRequest(`{"jsonrpc":"2.0","id":1,"method":"m3tal.action","params":{"action_id":"` + action + `"}}`)
			responses := runRawHbaRPC(t, raw)
			if len(responses) != 1 || responses[0].Error != nil {
				t.Fatalf("unexpected RPC envelope for %s: %#v", action, responses)
			}
			result := hbaResultOf(t, responses[0])
			if success, _ := result["success"].(bool); success {
				t.Fatalf("mutating action %q unexpectedly succeeded: %#v", action, result)
			}
			errMsg, _ := result["error"].(string)
			if !strings.Contains(errMsg, "unsupported action") {
				t.Fatalf("unexpected error for %q: %q", action, errMsg)
			}
		})
	}
}

func TestSecuritySmartctlArgsAreReadOnly(t *testing.T) {
	args := smartctlArgs("/dev/sda")
	joined := strings.Join(args, " ")
	for _, forbidden := range []string{"-t", "--test", "--smart=", "--offlineauto", "--saveauto", "--set="} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("smartctl args contain mutating flag %q: %#v", forbidden, args)
		}
	}
}
