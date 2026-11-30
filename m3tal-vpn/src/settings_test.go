package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type rpcResult map[string]interface{}

func runRPC(t *testing.T, requests ...string) []rpcResult {
	t.Helper()
	var writer bytes.Buffer
	runServer(strings.NewReader(strings.Join(requests, "\n")+"\n"), &writer)
	var results []rpcResult
	for _, line := range strings.Split(strings.TrimSpace(writer.String()), "\n") {
		var resp struct {
			Result rpcResult   `json:"result"`
			Error  interface{} `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("invalid RPC response %q: %v", line, err)
		}
		if resp.Error != nil {
			t.Fatalf("unexpected RPC error: %v", resp.Error)
		}
		results = append(results, resp.Result)
	}
	return results
}

func resultSettings(t *testing.T, result rpcResult) map[string]interface{} {
	t.Helper()
	settings, ok := result["settings"].(map[string]interface{})
	if !ok {
		t.Fatalf("result has no settings object: %#v", result)
	}
	return settings
}

func resultError(t *testing.T, result rpcResult) string {
	t.Helper()
	message, ok := result["error"].(string)
	if !ok {
		t.Fatalf("result has no error message: %#v", result)
	}
	return message
}

func TestSettingsRoundTripAppliesAndPersists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("M3TAL_VPN_CONTROL_PORT", "")

	results := runRPC(t,
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"set_settings","args":{"control_port":9999}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"m3tal.collect"}`,
	)

	initial := resultSettings(t, results[0])
	if initial["control_port"] != float64(8000) {
		t.Fatalf("unexpected default settings: %#v", initial)
	}

	if results[1]["success"] != true {
		t.Fatalf("set_settings did not succeed: %#v", results[1])
	}
	updated := resultSettings(t, results[1])
	if updated["control_port"] != float64(9999) || updated["status_url"] != "http://127.0.0.1:9999/v1/publicip/ip" {
		t.Fatalf("set_settings did not apply values: %#v", updated)
	}

	if got := resultSettings(t, results[2]); got["control_port"] != float64(9999) {
		t.Fatalf("get_settings returned %#v", got)
	}

	telemetry, ok := results[3]["telemetry"].(map[string]interface{})
	if !ok {
		t.Fatalf("collect returned no telemetry: %#v", results[3])
	}
	if telemetry["control_port"] != float64(9999) || telemetry["status_url"] != "http://127.0.0.1:9999/v1/publicip/ip" {
		t.Fatalf("collector did not apply settings: %#v", telemetry)
	}

	data, err := os.ReadFile(filepath.Join(home, ".config", "m3tal", "plugins", "vpn", "config.json"))
	if err != nil {
		t.Fatalf("settings were not persisted: %v", err)
	}
	var persisted vpnSettings
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatalf("persisted settings are not valid JSON: %v", err)
	}
	if persisted.ControlPort != 9999 {
		t.Fatalf("persisted settings = %#v", persisted)
	}
}

func TestStartupConfigurationIsApplied(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	result := runRPC(t, `{"jsonrpc":"2.0","id":1,"method":"m3tal.init","params":{"config":{"control_port":8050}}}`)[0]
	if result["status"] != "ok" {
		t.Fatalf("init status = %v (error %v)", result["status"], result["settings_error"])
	}
	settings := resultSettings(t, result)
	if settings["control_port"] != float64(8050) {
		t.Fatalf("startup configuration was not applied: %#v", settings)
	}
}

func TestInvalidSettingsAndUnknownActionsAreRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	results := runRPC(t,
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.action","params":{"action_id":"set_settings","args":{"control_port":70000}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"reconnect_tunnel"}}`,
	)
	if results[0]["success"] != false || !strings.Contains(resultError(t, results[0]), "control_port") {
		t.Fatalf("invalid control port was not rejected: %#v", results[0])
	}
	if results[1]["success"] != false || !strings.Contains(resultError(t, results[1]), "unsupported action") {
		t.Fatalf("unknown action was not rejected: %#v", results[1])
	}
}
