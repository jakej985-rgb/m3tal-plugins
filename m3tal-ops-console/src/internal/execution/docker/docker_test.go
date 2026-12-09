package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
)

func TestDockerAdapterReadOnlyLifecycleAndAllowlist(t *testing.T) {
	var restarted bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/_ping":
			_, _ = w.Write([]byte("OK"))
		case r.URL.Path == "/containers/json":
			_ = json.NewEncoder(w).Encode([]rawDockerContainer{
				{
					ID:     "abcdef1234567890",
					Names:  []string{"/web-api"},
					Image:  "nginx:latest",
					State:  "running",
					Status: "Up 2 hours",
					Labels: map[string]string{
						"com.docker.compose.project": "prod-stack",
						"com.docker.compose.service": "web",
					},
				},
			})
		case r.URL.Path == "/containers/web-api/logs":
			_, _ = w.Write([]byte("2026-12-01T10:00:00Z server started\n"))
		case r.URL.Path == "/containers/web-api/restart":
			restarted = true
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfg := config.Default()
	client := NewClient(srv.URL)
	adapter := NewAdapter(func() config.Config { return cfg }, client, security.NewAuditLogger(nil))

	// Disabled by default
	if _, err := adapter.ListContainers(context.Background(), "alice"); !errors.Is(err, ErrDockerDisabled) {
		t.Fatalf("expected ErrDockerDisabled, got %v", err)
	}

	// Enable read-only Docker diagnostics
	cfg.DockerEnabled = true
	list, err := adapter.ListContainers(context.Background(), "alice")
	if err != nil || len(list) != 1 || list[0].ComposeProject != "prod-stack" {
		t.Fatalf("unexpected container list: %+v err=%v", list, err)
	}
	logs, err := adapter.ContainerLogs(context.Background(), "alice", "web-api", 50)
	if err != nil || !strings.Contains(logs, "server started") {
		t.Fatalf("unexpected logs: %q err=%v", logs, err)
	}

	// Lifecycle still blocked while docker_lifecycle_enabled=false
	if err := adapter.LifecycleAction(context.Background(), "alice", "web-api", "restart", true); !errors.Is(err, ErrDockerLifecycleDisabled) {
		t.Fatalf("expected ErrDockerLifecycleDisabled, got %v", err)
	}

	// Enable lifecycle, still require confirmation & allowlist
	cfg.DockerLifecycleEnabled = true
	if err := adapter.LifecycleAction(context.Background(), "alice", "web-api", "restart", false); !errors.Is(err, ErrConfirmationRequired) {
		t.Fatalf("expected ErrConfirmationRequired, got %v", err)
	}
	if err := adapter.LifecycleAction(context.Background(), "alice", "web-api", "restart", true); !errors.Is(err, ErrTargetNotAllowlisted) {
		t.Fatalf("expected ErrTargetNotAllowlisted, got %v", err)
	}

	cfg.DockerAllowedContainers = []string{"web-api"}
	if err := adapter.LifecycleAction(context.Background(), "alice", "web-api", "restart", true); err != nil || !restarted {
		t.Fatalf("expected allowlisted confirmed restart to succeed, err=%v", err)
	}
}

func TestHardenedContainerSpecNeverMountsDockerSocket(t *testing.T) {
	cfg := config.Default()
	spec := BuildHardenedContainerSpec(cfg, execution.SessionConfig{
		SessionID:       "s1",
		MemoryLimitMB:   512,
		CPUQuotaPercent: 100,
		MaxPIDs:         128,
		NetworkPolicy:   "none",
	})
	if spec.HostConfig.Privileged || !spec.HostConfig.ReadonlyRootfs {
		t.Fatalf("expected unprivileged + ReadonlyRootfs, got %+v", spec.HostConfig)
	}
	if !slices.Contains(spec.HostConfig.CapDrop, "ALL") || !slices.Contains(spec.HostConfig.SecurityOpt, "no-new-privileges:true") {
		t.Fatalf("expected CapDrop=ALL and no-new-privileges, got %+v", spec.HostConfig)
	}
	if spec.HostConfig.NetworkMode != "none" || spec.User == "0" || spec.User == "root" {
		t.Fatalf("unexpected network/user policy: %+v", spec)
	}
	for _, b := range spec.HostConfig.Binds {
		if strings.Contains(b, "docker.sock") {
			t.Fatalf("container spec must never bind docker.sock: %s", b)
		}
	}

	// Non-loopback HTTP docker_host must be rejected (SSRF protection)
	badClient := NewClient("http://169.254.169.254/latest/meta-data")
	if err := badClient.Ping(context.Background()); err == nil {
		t.Fatal("expected non-loopback docker_host to be rejected")
	}
}
