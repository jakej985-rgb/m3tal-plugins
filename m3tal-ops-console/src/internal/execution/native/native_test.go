package native

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
)

func TestBuildSandboxSpecIsolationDefaults(t *testing.T) {
	spec, err := BuildSandboxSpec(execution.SessionConfig{
		SessionID:     "sess-123",
		Shell:         "/bin/sh",
		NetworkPolicy: "none",
		Workspaces: []config.WorkspaceProfile{
			{ID: "proj", Name: "Project", RootPath: "/tmp", Mode: "ro", Enabled: true},
			{ID: "disabled", Name: "Disabled", RootPath: "/tmp", Mode: "rw", Enabled: false},
		},
	}, func(p string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	defer spec.Cleanup()

	joined := strings.Join(spec.BwrapArgs, " ")
	if !strings.Contains(joined, "--unshare-net") {
		t.Fatal("expected --unshare-net when network policy is none")
	}
	if strings.Contains(joined, "/sys") || strings.Contains(joined, "docker.sock") {
		t.Fatalf("sandbox args must not expose /sys or docker.sock: %s", joined)
	}
	if !slices.Contains(spec.BwrapArgs, "/workspace/proj") {
		t.Fatal("expected enabled workspace to be mounted at /workspace/proj")
	}
	if slices.Contains(spec.BwrapArgs, "/workspace/disabled") {
		t.Fatal("disabled workspace must not be mounted")
	}
}

func TestFailClosedWhenBwrapMissing(t *testing.T) {
	b := NewNativeBackend("/nonexistent/bwrap-binary-missing")
	status := b.Probe(context.Background())
	if status.Available {
		t.Fatal("expected Probe to report unavailable when bwrap is missing")
	}
	if _, err := b.CreateSession(context.Background(), execution.SessionConfig{SessionID: "test"}); err == nil {
		t.Fatal("expected CreateSession to fail closed when bwrap is missing")
	}
}
