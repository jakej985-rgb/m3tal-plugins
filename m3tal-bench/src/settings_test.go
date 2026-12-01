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

// writeBenchSettings persists a raw settings file, creating its directory.
func writeBenchSettings(t *testing.T, home, payload string) {
	t.Helper()
	t.Setenv("HOME", home)
	path := benchSettingsPath()
	if path == "" {
		t.Fatal("settings path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create settings directory: %v", err)
	}
	if err := os.WriteFile(path, []byte(payload), 0o600); err != nil {
		t.Fatalf("write settings file: %v", err)
	}
}

func TestEnvironmentOverridesSavedSettings(t *testing.T) {
	t.Setenv("M3TAL_BENCH_DISK_TARGET", "")
	writeBenchSettings(t, t.TempDir(), `{"cpu_threads":4,"disk_target":"/var/tmp"}`)
	t.Setenv("M3TAL_BENCH_CPU_THREADS", "3")

	settings := loadBenchSettings()
	if settings.CPUThreads != 3 {
		t.Fatalf("environment override lost after load: %#v", settings)
	}
	if settings.DiskTarget != "/var/tmp" {
		t.Fatalf("saved setting dropped by environment override: %#v", settings)
	}
}

func TestInvalidSavedSettingsFallBackToDefaults(t *testing.T) {
	for name, payload := range map[string]string{
		"undecodable": `{"cpu_threads":`,
		"invalid":     `{"cpu_threads":0,"disk_target":"relative"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("M3TAL_BENCH_CPU_THREADS", "")
			t.Setenv("M3TAL_BENCH_DISK_TARGET", "")
			writeBenchSettings(t, t.TempDir(), payload)

			settings := loadBenchSettings()
			if settings.CPUThreads != 8 || settings.DiskTarget != "/tmp" {
				t.Fatalf("invalid saved settings became active: %#v", settings)
			}
		})
	}
}

func TestUndecodableActionParametersAreRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("M3TAL_BENCH_CPU_THREADS", "")
	t.Setenv("M3TAL_BENCH_DISK_TARGET", "")

	var writer bytes.Buffer
	runServer(strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.action","params":{"action_id":"set_settings","args":"nope"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
	}, "\n")+"\n"), &writer)

	lines := strings.Split(strings.TrimSpace(writer.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected two responses, got %q", writer.String())
	}
	var rejected struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &rejected); err != nil {
		t.Fatalf("invalid RPC response %q: %v", lines[0], err)
	}
	if rejected.Error == nil || rejected.Error.Code != -32602 {
		t.Fatalf("undecodable action parameters were not rejected: %s", lines[0])
	}
	var response struct {
		Result rpcResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &response); err != nil {
		t.Fatalf("invalid RPC response %q: %v", lines[1], err)
	}
	if settings := resultSettings(t, response.Result); settings["cpu_threads"] != float64(8) {
		t.Fatalf("rejected request changed settings: %#v", settings)
	}
}

func TestSettingsRoundTripAppliesAndPersists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("M3TAL_BENCH_CPU_THREADS", "")
	t.Setenv("M3TAL_BENCH_DISK_TARGET", "")

	results := runRPC(t,
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"set_settings","args":{"cpu_threads":4,"disk_target":"/var/tmp/"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"m3tal.collect"}`,
	)

	if _, ok := results[0]["settings"]; ok {
		t.Fatalf("m3tal.init must not return a settings object: %#v", results[0])
	}
	initial := resultSettings(t, results[1])
	if initial["cpu_threads"] != float64(8) || initial["disk_target"] != "/tmp" {
		t.Fatalf("unexpected default settings: %#v", initial)
	}

	if results[2]["success"] != true {
		t.Fatalf("set_settings did not succeed: %#v", results[2])
	}
	updated := resultSettings(t, results[2])
	if updated["cpu_threads"] != float64(4) || updated["disk_target"] != "/var/tmp" {
		t.Fatalf("set_settings did not apply values: %#v", updated)
	}

	if got := resultSettings(t, results[3]); got["cpu_threads"] != float64(4) {
		t.Fatalf("get_settings returned %#v", got)
	}

	telemetry, ok := results[4]["telemetry"].(map[string]interface{})
	if !ok {
		t.Fatalf("collect returned no telemetry: %#v", results[4])
	}
	if telemetry["benchmark_threads"] != float64(4) || telemetry["disk_target"] != "/var/tmp" {
		t.Fatalf("collector did not apply settings: %#v", telemetry)
	}

	data, err := os.ReadFile(filepath.Join(home, ".config", "m3tal", "plugins", "bench", "config.json"))
	if err != nil {
		t.Fatalf("settings were not persisted: %v", err)
	}
	var persisted benchSettings
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatalf("persisted settings are not valid JSON: %v", err)
	}
	if persisted.CPUThreads != 4 || persisted.DiskTarget != "/var/tmp" {
		t.Fatalf("persisted settings = %#v", persisted)
	}
}

func TestStartupConfigurationIsApplied(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	results := runRPC(t, `{"jsonrpc":"2.0","id":1,"method":"m3tal.init","params":{"config":{"cpu_threads":2,"disk_target":"/mnt/bench"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
	)
	result := results[0]
	if result["status"] != "ok" {
		t.Fatalf("init status = %v (error %v)", result["status"], result["settings_error"])
	}
	if _, ok := result["settings"]; ok {
		t.Fatalf("m3tal.init must not return a settings object: %#v", result)
	}
	settings := resultSettings(t, results[1])
	if settings["cpu_threads"] != float64(2) || settings["disk_target"] != "/mnt/bench" {
		t.Fatalf("startup configuration was not applied: %#v", settings)
	}
}

func TestInvalidSettingsAndUnknownActionsAreRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	results := runRPC(t,
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.action","params":{"action_id":"set_settings","args":{"cpu_threads":0}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"set_settings","args":{"disk_target":"relative/path"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"run_benchmark"}}`,
	)
	if results[0]["success"] != false || !strings.Contains(resultError(t, results[0]), "cpu_threads") {
		t.Fatalf("invalid thread count was not rejected: %#v", results[0])
	}
	if results[1]["success"] != false || !strings.Contains(resultError(t, results[1]), "disk_target") {
		t.Fatalf("relative disk target was not rejected: %#v", results[1])
	}
	if results[2]["success"] != false || !strings.Contains(resultError(t, results[2]), "unsupported action") {
		t.Fatalf("unknown action was not rejected: %#v", results[2])
	}
}
