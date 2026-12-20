package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const CurrentSchemaVersion = 1

var workspaceIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// WorkspaceProfile configures an explicitly allowlisted host directory exposed to Ops Console.
type WorkspaceProfile struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	RootPath string `json:"root_path"`
	Mode     string `json:"mode"` // "ro" or "rw"
	Enabled  bool   `json:"enabled"`
}

// Config holds the full versioned configuration for m3tal-ops-console.
type Config struct {
	SchemaVersion int    `json:"schema_version"`
	ListenAddr    string `json:"listen_addr"`
	BasePath      string `json:"base_path"`
	TLSCertFile   string `json:"tls_cert_file"`
	TLSKeyFile    string `json:"tls_key_file"`

	AllowedOrigins []string `json:"allowed_origins"`

	DefaultBackend string `json:"default_backend"` // "native" or "docker"
	NetworkPolicy  string `json:"network_policy"`  // "none" or "allowed"
	DefaultShell   string `json:"default_shell"`

	MemoryLimitMB         int `json:"memory_limit_mb"`
	CPUQuotaPercent       int `json:"cpu_quota_percent"`
	MaxPIDs               int `json:"max_pids"`
	MaxConcurrentSessions int `json:"max_concurrent_sessions"`
	IdleTimeoutMinutes    int `json:"idle_timeout_minutes"`
	MaxDurationMinutes    int `json:"max_duration_minutes"`

	MaxFileViewBytes   int64 `json:"max_file_view_bytes"`
	MaxFileUploadBytes int64 `json:"max_file_upload_bytes"`

	Workspaces []WorkspaceProfile `json:"workspaces"`

	SSHEnabled         bool `json:"ssh_enabled"`
	SSHAgentEnabled    bool `json:"ssh_agent_enabled"`
	SSHAgentForwarding bool `json:"ssh_agent_forwarding"`

	DockerEnabled           bool     `json:"docker_enabled"`
	DockerTerminalEnabled   bool     `json:"docker_terminal_enabled"`
	DockerLifecycleEnabled  bool     `json:"docker_lifecycle_enabled"`
	DockerExecEnabled       bool     `json:"docker_exec_enabled"`
	DockerHost              string   `json:"docker_host"`
	DockerDefaultImage      string   `json:"docker_default_image"`
	DockerAllowedContainers []string `json:"docker_allowed_containers"`

	StateDir string `json:"state_dir"`
}

// Default returns a hardened, default-deny configuration.
func Default() Config {
	return Config{
		SchemaVersion:         CurrentSchemaVersion,
		ListenAddr:            "127.0.0.1:7685",
		BasePath:              "/",
		AllowedOrigins:        []string{},
		DefaultBackend:        "native",
		NetworkPolicy:         "none",
		DefaultShell:          "/bin/sh",
		MemoryLimitMB:         512,
		CPUQuotaPercent:       100,
		MaxPIDs:               128,
		MaxConcurrentSessions: 3,
		IdleTimeoutMinutes:    30,
		MaxDurationMinutes:    120,
		MaxFileViewBytes:      2 * 1024 * 1024,
		MaxFileUploadBytes:    50 * 1024 * 1024,
		Workspaces:            []WorkspaceProfile{},
		SSHEnabled:            false,
		SSHAgentEnabled:       false,
		SSHAgentForwarding:    false,
		DockerEnabled:         false,
		DockerTerminalEnabled: false,
		DockerLifecycleEnabled: false,
		DockerExecEnabled:     false,
		DockerHost:            "unix:///var/run/docker.sock",
		DockerDefaultImage:    "alpine:3.20",
		DockerAllowedContainers: []string{},
		StateDir:              defaultStateDir(),
	}
}

func defaultStateDir() string {
	if env := strings.TrimSpace(os.Getenv("M3TAL_OPS_STATE_DIR")); env != "" {
		return env
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "m3tal", "ops-console")
	}
	return "/var/lib/m3tal-ops-console"
}

// Validate checks all configuration fields against security and operational invariants.
func (c *Config) Validate() error {
	if c.SchemaVersion != CurrentSchemaVersion {
		return fmt.Errorf("unsupported schema_version %d (expected %d)", c.SchemaVersion, CurrentSchemaVersion)
	}
	if strings.TrimSpace(c.ListenAddr) == "" {
		return errors.New("listen_addr must not be empty")
	}
	if _, _, err := net.SplitHostPort(c.ListenAddr); err != nil {
		return fmt.Errorf("invalid listen_addr %q: %w", c.ListenAddr, err)
	}
	if c.BasePath == "" || !strings.HasPrefix(c.BasePath, "/") {
		return fmt.Errorf("base_path %q must start with '/'", c.BasePath)
	}
	if (c.TLSCertFile != "") != (c.TLSKeyFile != "") {
		return errors.New("tls_cert_file and tls_key_file must be configured together")
	}
	for _, origin := range c.AllowedOrigins {
		o := strings.TrimSpace(origin)
		if o == "*" || o == "" {
			return fmt.Errorf("invalid allowed_origin %q: wildcard or empty origin is forbidden", origin)
		}
		if !strings.HasPrefix(o, "http://") && !strings.HasPrefix(o, "https://") {
			return fmt.Errorf("invalid allowed_origin %q: must include scheme", origin)
		}
	}
	if c.DefaultBackend != "native" && c.DefaultBackend != "docker" {
		return fmt.Errorf("invalid default_backend %q: must be 'native' or 'docker'", c.DefaultBackend)
	}
	if c.NetworkPolicy != "none" && c.NetworkPolicy != "allowed" {
		return fmt.Errorf("invalid network_policy %q: must be 'none' or 'allowed'", c.NetworkPolicy)
	}
	if !filepath.IsAbs(c.DefaultShell) || strings.ContainsAny(c.DefaultShell, " \t\n;") {
		return fmt.Errorf("invalid default_shell %q: must be an absolute binary path", c.DefaultShell)
	}
	if c.MemoryLimitMB < 64 || c.MemoryLimitMB > 16384 {
		return fmt.Errorf("memory_limit_mb %d out of range [64, 16384]", c.MemoryLimitMB)
	}
	if c.CPUQuotaPercent < 10 || c.CPUQuotaPercent > 1600 {
		return fmt.Errorf("cpu_quota_percent %d out of range [10, 1600]", c.CPUQuotaPercent)
	}
	if c.MaxPIDs < 16 || c.MaxPIDs > 4096 {
		return fmt.Errorf("max_pids %d out of range [16, 4096]", c.MaxPIDs)
	}
	if c.MaxConcurrentSessions < 1 || c.MaxConcurrentSessions > 32 {
		return fmt.Errorf("max_concurrent_sessions %d out of range [1, 32]", c.MaxConcurrentSessions)
	}
	if c.IdleTimeoutMinutes < 1 || c.IdleTimeoutMinutes > 1440 {
		return fmt.Errorf("idle_timeout_minutes %d out of range [1, 1440]", c.IdleTimeoutMinutes)
	}
	if c.MaxDurationMinutes < 5 || c.MaxDurationMinutes > 1440 {
		return fmt.Errorf("max_duration_minutes %d out of range [5, 1440]", c.MaxDurationMinutes)
	}
	if c.MaxFileViewBytes <= 0 || c.MaxFileUploadBytes <= 0 {
		return errors.New("file size limits must be positive")
	}
	if c.SSHAgentForwarding {
		return errors.New("ssh_agent_forwarding must remain disabled by policy")
	}

	seenWS := make(map[string]bool)
	for _, ws := range c.Workspaces {
		if !workspaceIDRe.MatchString(ws.ID) {
			return fmt.Errorf("invalid workspace id %q", ws.ID)
		}
		if seenWS[ws.ID] {
			return fmt.Errorf("duplicate workspace id %q", ws.ID)
		}
		seenWS[ws.ID] = true
		if ws.Mode != "ro" && ws.Mode != "rw" {
			return fmt.Errorf("workspace %q has invalid mode %q", ws.ID, ws.Mode)
		}
		clean := filepath.Clean(ws.RootPath)
		if !filepath.IsAbs(clean) || isForbiddenWorkspaceRoot(clean) {
			return fmt.Errorf("workspace %q root_path %q is unsafe", ws.ID, ws.RootPath)
		}
	}
	return nil
}

func isForbiddenWorkspaceRoot(clean string) bool {
	forbidden := []string{"/", "/etc", "/proc", "/sys", "/dev", "/boot", "/root", "/var/run"}
	for _, f := range forbidden {
		if clean == f {
			return true
		}
	}
	return clean == "/var/run/docker.sock"
}

// ParseAndMigrate parses raw JSON config, upgrades v0/unversioned configs to v1, and validates.
func ParseAndMigrate(raw []byte) (Config, error) {
	cfg := Default()
	var probe map[string]any
	if err := json.Unmarshal(raw, &probe); err != nil {
		return cfg, fmt.Errorf("invalid config JSON: %w", err)
	}
	// Reject plaintext secret keys inside persisted config files.
	for _, forbiddenKey := range []string{"private_key", "api_key", "api_token", "master_secret", "passphrase"} {
		if v, exists := probe[forbiddenKey]; exists && v != "" && v != nil {
			return cfg, fmt.Errorf("secret field %q must not be stored in config file", forbiddenKey)
		}
	}
	// Migrate legacy v0 config (missing schema_version) -> v1.
	if _, hasVer := probe["schema_version"]; !hasVer {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return cfg, err
		}
		cfg.SchemaVersion = CurrentSchemaVersion
	} else {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return cfg, err
		}
	}
	if cfg.NetworkPolicy == "restricted" {
		cfg.NetworkPolicy = "none"
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// LoadFromFile loads config if present, otherwise returns Default().
func LoadFromFile(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg := Default()
			return cfg, cfg.Validate()
		}
		return Default(), err
	}
	return ParseAndMigrate(data)
}

// SaveToFile atomically writes config with 0600 permissions inside a 0700 directory.
func SaveToFile(path string, cfg Config) error {
	if cfg.NetworkPolicy == "restricted" {
		cfg.NetworkPolicy = "none"
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ApplySettingsMap applies M3tal Core settings key/value pairs onto cfg and validates.
func (c *Config) ApplySettingsMap(settings map[string]any) error {
	if len(settings) == 0 {
		return nil
	}
	next := *c
	for k, v := range settings {
		switch k {
		case "listen_addr":
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				next.ListenAddr = strings.TrimSpace(s)
			}
		case "base_path":
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				next.BasePath = strings.TrimSpace(s)
			}
		case "allowed_origins":
			next.AllowedOrigins = parseStringList(v)
		case "default_backend":
			if s, ok := v.(string); ok {
				next.DefaultBackend = strings.TrimSpace(s)
			}
		case "network_policy":
			if s, ok := v.(string); ok {
				next.NetworkPolicy = strings.TrimSpace(s)
			}
		case "default_shell":
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				next.DefaultShell = strings.TrimSpace(s)
			}
		case "tls_cert_file":
			if s, ok := v.(string); ok {
				next.TLSCertFile = strings.TrimSpace(s)
			}
		case "tls_key_file":
			if s, ok := v.(string); ok {
				next.TLSKeyFile = strings.TrimSpace(s)
			}
		case "memory_limit_mb":
			n, ok := toInt(v)
			if !ok {
				return fmt.Errorf("invalid integer for %s", k)
			}
			next.MemoryLimitMB = n
		case "cpu_quota_percent":
			n, ok := toInt(v)
			if !ok {
				return fmt.Errorf("invalid integer for %s", k)
			}
			next.CPUQuotaPercent = n
		case "max_pids":
			n, ok := toInt(v)
			if !ok {
				return fmt.Errorf("invalid integer for %s", k)
			}
			next.MaxPIDs = n
		case "max_concurrent_sessions":
			n, ok := toInt(v)
			if !ok {
				return fmt.Errorf("invalid integer for %s", k)
			}
			next.MaxConcurrentSessions = n
		case "idle_timeout_minutes":
			n, ok := toInt(v)
			if !ok {
				return fmt.Errorf("invalid integer for %s", k)
			}
			next.IdleTimeoutMinutes = n
		case "max_duration_minutes":
			n, ok := toInt(v)
			if !ok {
				return fmt.Errorf("invalid integer for %s", k)
			}
			next.MaxDurationMinutes = n
		case "max_file_view_bytes":
			n, ok := toInt64(v)
			if !ok {
				return fmt.Errorf("invalid integer for %s", k)
			}
			next.MaxFileViewBytes = n
		case "max_file_upload_bytes":
			n, ok := toInt64(v)
			if !ok {
				return fmt.Errorf("invalid integer for %s", k)
			}
			next.MaxFileUploadBytes = n
		case "workspaces":
			if wsList, ok := parseWorkspaces(v); ok {
				next.Workspaces = wsList
			} else {
				return errors.New("invalid workspaces configuration")
			}
		case "ssh_enabled":
			b, ok := toBool(v)
			if !ok {
				return fmt.Errorf("invalid boolean for %s", k)
			}
			next.SSHEnabled = b
		case "ssh_agent_enabled":
			b, ok := toBool(v)
			if !ok {
				return fmt.Errorf("invalid boolean for %s", k)
			}
			next.SSHAgentEnabled = b
		case "docker_enabled":
			b, ok := toBool(v)
			if !ok {
				return fmt.Errorf("invalid boolean for %s", k)
			}
			next.DockerEnabled = b
		case "docker_terminal_enabled":
			b, ok := toBool(v)
			if !ok {
				return fmt.Errorf("invalid boolean for %s", k)
			}
			next.DockerTerminalEnabled = b
		case "docker_lifecycle_enabled":
			b, ok := toBool(v)
			if !ok {
				return fmt.Errorf("invalid boolean for %s", k)
			}
			next.DockerLifecycleEnabled = b
		case "docker_exec_enabled":
			b, ok := toBool(v)
			if !ok {
				return fmt.Errorf("invalid boolean for %s", k)
			}
			next.DockerExecEnabled = b
		case "docker_host":
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				next.DockerHost = strings.TrimSpace(s)
			}
		case "docker_default_image":
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				next.DockerDefaultImage = strings.TrimSpace(s)
			}
		case "docker_allowed_containers":
			next.DockerAllowedContainers = parseStringList(v)
		}
	}
	if err := next.Validate(); err != nil {
		return err
	}
	*c = next
	return nil
}

func parseStringList(v any) []string {
	var out []string
	switch val := v.(type) {
	case string:
		for _, part := range strings.Split(val, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	case []string:
		for _, item := range val {
			if p := strings.TrimSpace(item); p != "" {
				out = append(out, p)
			}
		}
	case []any:
		for _, item := range val {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	}
	if out == nil {
		return []string{}
	}
	return out
}

func parseWorkspaces(v any) ([]WorkspaceProfile, bool) {
	rawBytes, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" {
			return []WorkspaceProfile{}, true
		}
		rawBytes = []byte(s)
	}
	var out []WorkspaceProfile
	if err := json.Unmarshal(rawBytes, &out); err != nil {
		return nil, false
	}
	return out, true
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(n))
		return parsed, err == nil
	default:
		return 0, false
	}
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		return int64(n), true
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func toBool(v any) (bool, bool) {
	switch b := v.(type) {
	case bool:
		return b, true
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(b))
		return parsed, err == nil
	default:
		return false, false
	}
}

// LoadOrCreateLocalSecret reads a 32-byte key from envVar or a 0600 file inside stateDir.
func LoadOrCreateLocalSecret(stateDir, envVar, filename string) ([]byte, error) {
	if raw := strings.TrimSpace(os.Getenv(envVar)); raw != "" {
		if decoded, err := hex.DecodeString(raw); err == nil && len(decoded) >= 32 {
			return decoded[:32], nil
		}
		if len(raw) >= 32 {
			return []byte(raw[:32]), nil
		}
		return nil, fmt.Errorf("%s must be at least 32 bytes (or 64 hex chars)", envVar)
	}
	if !filepath.IsLocal(filename) || strings.ContainsAny(filename, "/\\") {
		return nil, fmt.Errorf("invalid secret filename %q", filename)
	}
	cleanState := filepath.Clean(stateDir)
	if err := os.MkdirAll(cleanState, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(cleanState, 0o700); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(cleanState, filepath.Base(filename))
	if rel, err := filepath.Rel(cleanState, keyPath); err != nil || !filepath.IsLocal(rel) {
		return nil, errors.New("secret path escapes state directory")
	}
	if data, err := os.ReadFile(keyPath); err == nil {
		if decoded, err := hex.DecodeString(strings.TrimSpace(string(data))); err == nil && len(decoded) == 32 {
			return decoded, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(buf)), 0o600); err != nil {
		return nil, err
	}
	return buf, nil
}
