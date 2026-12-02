package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultConfigIsSecureAndValid(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default() should be valid, got: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:7685" {
		t.Fatalf("expected localhost-first listen_addr, got %q", cfg.ListenAddr)
	}
	if cfg.DefaultBackend != "native" {
		t.Fatalf("expected native default backend, got %q", cfg.DefaultBackend)
	}
	if cfg.SSHEnabled || cfg.DockerEnabled || cfg.DockerExecEnabled || cfg.DockerLifecycleEnabled {
		t.Fatal("SSH and Docker capabilities must default to disabled")
	}
	if len(cfg.Workspaces) != 0 {
		t.Fatal("workspaces must default to empty (zero mounts)")
	}
}

func TestConfigValidationRejectsUnsafeSettings(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Config)
	}{
		{"wildcard_origin", func(c *Config) { c.AllowedOrigins = []string{"*"} }},
		{"bad_backend", func(c *Config) { c.DefaultBackend = "host" }},
		{"relative_shell", func(c *Config) { c.DefaultShell = "sh" }},
		{"ssh_agent_forwarding", func(c *Config) { c.SSHAgentForwarding = true }},
		{"forbidden_workspace_root", func(c *Config) {
			c.Workspaces = []WorkspaceProfile{{ID: "root", Name: "root", RootPath: "/", Mode: "ro", Enabled: true}}
		}},
		{"forbidden_workspace_etc", func(c *Config) {
			c.Workspaces = []WorkspaceProfile{{ID: "etc", Name: "etc", RootPath: "/etc", Mode: "ro", Enabled: true}}
		}},
		{"tls_mismatch", func(c *Config) { c.TLSCertFile = "/tmp/cert.pem" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.mut(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestParseAndMigrateRejectsEmbeddedSecretsAndUpgradesV0(t *testing.T) {
	if _, err := ParseAndMigrate([]byte(`{"private_key":"secret"}`)); err == nil {
		t.Fatal("expected error when secret key is embedded in config")
	}
	cfg, err := ParseAndMigrate([]byte(`{"listen_addr":"127.0.0.1:7690","memory_limit_mb":768}`))
	if err != nil {
		t.Fatalf("unexpected v0 migration error: %v", err)
	}
	if cfg.SchemaVersion != CurrentSchemaVersion || cfg.ListenAddr != "127.0.0.1:7690" || cfg.MemoryLimitMB != 768 {
		t.Fatalf("unexpected migrated config: %+v", cfg)
	}
}

func TestSaveAndLoadPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	path := filepath.Join(dir, "config.json")
	cfg := Default()
	if err := SaveToFile(path, cfg); err != nil {
		t.Fatalf("SaveToFile failed: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 config file mode, got %o", info.Mode().Perm())
	}
	loaded, err := LoadFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ListenAddr != cfg.ListenAddr {
		t.Fatalf("mismatch after reload: %q vs %q", loaded.ListenAddr, cfg.ListenAddr)
	}
}
