package core

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/health"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/terminal"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// PluginHandler bridges M3tal Core JSON-RPC 2.0 stdio lifecycle with Ops Console subsystems.
type PluginHandler struct {
	cfgFn      func() config.Config
	updateCfg  func(map[string]any) error
	auth       *security.AuthManager
	sessions   *terminal.SessionManager
	health     *health.Collector
	audit      *security.AuditLogger
	onShutdown func()
}

// NewPluginHandler creates a PluginHandler.
func NewPluginHandler(
	cfgFn func() config.Config,
	updateCfg func(map[string]any) error,
	auth *security.AuthManager,
	sessions *terminal.SessionManager,
	health *health.Collector,
	audit *security.AuditLogger,
	onShutdown func(),
) *PluginHandler {
	return &PluginHandler{
		cfgFn:      cfgFn,
		updateCfg:  updateCfg,
		auth:       auth,
		sessions:   sessions,
		health:     health,
		audit:      audit,
		onShutdown: onShutdown,
	}
}

// ServeStdio reads newline-delimited JSON-RPC 2.0 requests from in and writes responses to out.
func (h *PluginHandler) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(out)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      nil,
				Error:   &rpcError{Code: -32700, Message: "Parse error", Data: err.Error()},
			})
			continue
		}

		resp, shouldExit := h.dispatch(ctx, req)
		_ = enc.Encode(resp)
		if shouldExit {
			if h.onShutdown != nil {
				h.onShutdown()
			}
			return nil
		}
	}
	return scanner.Err()
}

func (h *PluginHandler) dispatch(ctx context.Context, req rpcRequest) (rpcResponse, bool) {
	switch req.Method {
	case "m3tal.init":
		var params struct {
			CoreVersion string         `json:"core_version"`
			Config      map[string]any `json:"config"`
		}
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				fmt.Fprintf(os.Stderr, "[m3tal-ops-console] init params decode error: %v\n", err)
			}
		}
		if len(params.Config) > 0 && h.updateCfg != nil {
			if err := h.updateCfg(params.Config); err != nil {
				fmt.Fprintf(os.Stderr, "[m3tal-ops-console] config override rejected: %v\n", err)
			}
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"name":         "ops-console",
				"version":      health.Version,
				"capabilities": []string{"collector", "actions", "ui_view", "settings"},
				"tabs": []map[string]any{
					{
						"id":             "ops_console",
						"title":          "Ops Console",
						"description":    "Secure remote terminal, workspaces, SSH, and container troubleshooting",
						"order":          65,
						"plugin":         "ops-console",
						"url":            "/plugins/ops-console/",
						"category":       "operations",
						"category_title": "Operations",
					},
				},
				"actions": []map[string]any{
					{"id": "issue_session_ticket", "label": "Issue Ops Console Ticket", "description": "Mint single-use session bootstrap ticket"},
					{"id": "health_check", "label": "Health Check", "description": "Inspect sandbox and adapter readiness"},
					{"id": "revoke_session", "label": "Revoke Principal Sessions", "description": "Terminate active sessions for subject", "confirm": true},
					{"id": "get_settings", "label": "Get Settings", "description": "Return sanitized Ops Console settings"},
					{"id": "set_settings", "label": "Update Settings", "description": "Validate and apply Ops Console settings", "confirm": true},
				},
			},
		}, false

	case "m3tal.collect":
		rep := h.health.Collect(ctx)
		cfg := h.cfgFn()
		status := rep.Status
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"status": status,
				"metrics": []map[string]any{
					{"name": "ops_console_active_sessions", "value": rep.ActiveSessions, "unit": "sessions", "category": "operations", "status": "ok"},
					{"name": "ops_console_workspaces", "value": rep.WorkspacesCount, "unit": "profiles", "category": "operations", "status": "ok"},
					{"name": "ops_console_ssh_profiles", "value": rep.SSHProfiles, "unit": "profiles", "category": "operations", "status": "ok"},
				},
				"tables": []map[string]any{
					{
						"id":      "ops_console_backends",
						"title":   "Execution Backends",
						"headers": []string{"Backend", "Enabled", "Available", "Details"},
						"rows":    backendRows(rep),
					},
				},
				"message": fmt.Sprintf("listen=%s backend=%s bwrap=%v", cfg.ListenAddr, cfg.DefaultBackend, rep.Capabilities.BubblewrapAvailable),
			},
		}, false

	case "m3tal.action":
		var params struct {
			ActionID string         `json:"action_id"`
			Target   string         `json:"target"`
			Args     map[string]any `json:"args"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "Invalid params"}}, false
		}
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: h.handleAction(ctx, params.ActionID, params.Target, params.Args)}, false

	case "m3tal.shutdown":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"status": "ok"},
		}, true

	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "Method not found", Data: req.Method},
		}, false
	}
}

func (h *PluginHandler) handleAction(ctx context.Context, actionID, target string, args map[string]any) map[string]any {
	cfg := h.cfgFn()
	switch actionID {
	case "issue_session_ticket":
		subject, _ := args["subject"].(string)
		if strings.TrimSpace(subject) == "" {
			subject = "core-admin"
		}
		roleStr, _ := args["role"].(string)
		role := security.RoleAdmin
		if roleStr == string(security.RoleOperator) {
			role = security.RoleOperator
		} else if roleStr == string(security.RoleViewer) {
			role = security.RoleViewer
		}
		ticket, exp, err := h.auth.IssueTicket(subject, role, 60*time.Second)
		if err != nil {
			return map[string]any{"success": false, "error": err.Error()}
		}
		endpoint := buildEndpointURL(cfg)
		h.audit.Log(security.AuditEvent{
			Category: "auth",
			Action:   "core.issue_ticket",
			Actor:    subject,
			Outcome:  "allow",
			Metadata: map[string]any{"role": role},
		})
		return map[string]any{
			"success": true,
			"message": "Session bootstrap ticket issued",
			"payload": map[string]any{
				"ticket":     ticket,
				"expires_at": exp,
				"api_base":   endpoint,
			},
		}

	case "health_check":
		rep := h.health.Collect(ctx)
		return map[string]any{
			"success": true,
			"message": "Health check completed",
			"payload": rep,
		}

	case "revoke_session":
		subj := target
		if subj == "" {
			subj, _ = args["subject"].(string)
		}
		if subj == "" {
			return map[string]any{"success": false, "error": "subject is required"}
		}
		h.auth.RevokeSubject(subj)
		return map[string]any{
			"success": true,
			"message": "Revoked sessions for " + subj,
		}

	case "get_settings":
		return map[string]any{
			"success": true,
			"payload": map[string]any{
				"listen_addr":               cfg.ListenAddr,
				"base_path":                 cfg.BasePath,
				"allowed_origins":           cfg.AllowedOrigins,
				"default_backend":           cfg.DefaultBackend,
				"network_policy":            cfg.NetworkPolicy,
				"default_shell":             cfg.DefaultShell,
				"memory_limit_mb":           cfg.MemoryLimitMB,
				"cpu_quota_percent":         cfg.CPUQuotaPercent,
				"max_pids":                  cfg.MaxPIDs,
				"max_concurrent_sessions":   cfg.MaxConcurrentSessions,
				"idle_timeout_minutes":      cfg.IdleTimeoutMinutes,
				"max_duration_minutes":      cfg.MaxDurationMinutes,
				"workspaces":                cfg.Workspaces,
				"ssh_enabled":               cfg.SSHEnabled,
				"ssh_agent_enabled":         cfg.SSHAgentEnabled,
				"docker_enabled":            cfg.DockerEnabled,
				"docker_terminal_enabled":   cfg.DockerTerminalEnabled,
				"docker_lifecycle_enabled":  cfg.DockerLifecycleEnabled,
				"docker_exec_enabled":       cfg.DockerExecEnabled,
				"docker_allowed_containers": cfg.DockerAllowedContainers,
			},
		}

	case "set_settings":
		if h.updateCfg == nil {
			return map[string]any{"success": false, "error": "settings updater not configured"}
		}
		prev := h.cfgFn()
		if err := h.updateCfg(args); err != nil {
			h.audit.Log(security.AuditEvent{Category: "config", Action: "settings.update", Actor: "core", Outcome: "deny", Reason: err.Error()})
			return map[string]any{"success": false, "error": err.Error()}
		}
		next := h.cfgFn()
		restartRequired := prev.ListenAddr != next.ListenAddr ||
			prev.BasePath != next.BasePath ||
			prev.TLSCertFile != next.TLSCertFile ||
			prev.TLSKeyFile != next.TLSKeyFile
		h.audit.Log(security.AuditEvent{Category: "config", Action: "settings.update", Actor: "core", Outcome: "allow"})
		msg := "Settings updated"
		if restartRequired {
			msg = "Settings updated (restart required for listener/TLS changes to take effect)"
		}
		return map[string]any{
			"success": true,
			"message": msg,
			"payload": map[string]any{"restart_required": restartRequired},
		}

	default:
		return map[string]any{
			"success": false,
			"error":   "unknown action_id: " + actionID,
		}
	}
}

func buildEndpointURL(cfg config.Config) string {
	scheme := "http"
	if cfg.TLSCertFile != "" {
		scheme = "https"
	}
	base := strings.TrimSuffix(cfg.BasePath, "/")
	if base == "/" {
		base = ""
	}
	return fmt.Sprintf("%s://%s%s", scheme, cfg.ListenAddr, base)
}

func backendRows(rep health.Report) [][]string {
	rows := make([][]string, 0, len(rep.Capabilities.Backends))
	for _, b := range rep.Capabilities.Backends {
		rows = append(rows, []string{
			b.Name,
			fmt.Sprintf("%v", b.Enabled),
			fmt.Sprintf("%v", b.Available),
			b.Details,
		})
	}
	return rows
}
