package core

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/health"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/terminal"
)

func TestPluginHandlerJSONRPCMethodsAndErrors(t *testing.T) {
	cfg := config.Default()
	updateCfg := func(m map[string]any) error {
		return cfg.ApplySettingsMap(m)
	}
	auth := security.NewAuthManager()
	audit := security.NewAuditLogger(nil)
	router := execution.NewExecutionRouter()
	sm := terminal.NewSessionManager(router, func() config.Config { return cfg }, audit)
	defer sm.ShutdownAll()
	hc := health.NewCollector(func() config.Config { return cfg }, router, sm, nil, nil, nil)

	shutdownCalled := false
	h := NewPluginHandler(func() config.Config { return cfg }, updateCfg, auth, sm, hc, audit, func() {
		shutdownCalled = true
	})

	input := strings.Join([]string{
		`{bad json}`,
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init","params":{"core_version":"0.25.0","config":{"memory_limit_mb":640}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"set_settings","args":{"ssh_enabled":true}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"m3tal.action","params":{"action_id":"unknown_act"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"m3tal.unknown"}`,
		`{"jsonrpc":"2.0","id":6,"method":"m3tal.shutdown"}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := h.ServeStdio(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	if !shutdownCalled {
		t.Fatal("expected shutdown callback to run")
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 7 {
		t.Fatalf("expected 7 JSON-RPC responses, got %d:\n%s", len(lines), out.String())
	}

	var parseErr rpcResponse
	_ = json.Unmarshal([]byte(lines[0]), &parseErr)
	if parseErr.Error == nil || parseErr.Error.Code != -32700 {
		t.Fatalf("expected -32700 parse error, got %+v", parseErr)
	}

	if cfg.MemoryLimitMB != 640 || !cfg.SSHEnabled {
		t.Fatalf("expected init & set_settings to apply config, got mem=%d ssh=%v", cfg.MemoryLimitMB, cfg.SSHEnabled)
	}

	var unkMethod rpcResponse
	_ = json.Unmarshal([]byte(lines[5]), &unkMethod)
	if unkMethod.Error == nil || unkMethod.Error.Code != -32601 {
		t.Fatalf("expected -32601 method not found, got %+v", unkMethod)
	}
}
