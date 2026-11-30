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
	t.Setenv("M3TAL_BENCH_CPU_THREADS", "")
	t.Setenv("M3TAL_BENCH_DISK_TARGET", "")

	results := runRPC(t,
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"set_settings","args":{"cpu_threads":4,"disk_target":"/var/tmp/"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"m3tal.collect"}`,
	)

	initial := resultSettings(t, results[0])
	if initial["cpu_threads"] != float64(8) || initial["disk_target"] != "/tmp" {
		t.Fatalf("unexpected default settings: %#v", initial)
	}

	if results[1]["success"] != true {
		t.Fatalf("set_settings did not succeed: %#v", results[1])
	}
	updated := resultSettings(t, results[1])
	if updated["cpu_threads"] != float64(4) || updated["disk_target"] != "/var/tmp" {
		t.Fatalf("set_settings did not apply values: %#v", updated)
	}

	if got := resultSettings(t, results[2]); got["cpu_threads"] != float64(4) {
		t.Fatalf("get_settings returned %#v", got)
	}

	telemetry, ok := results[3]["telemetry"].(map[string]interface{})
	if !ok {
		t.Fatalf("collect returned no telemetry: %#v", results[3])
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

	result := runRPC(t, `{"jsonrpc":"2.0","id":1,"method":"m3tal.init","params":{"config":{"cpu_threads":2,"disk_target":"/mnt/bench"}}}`)[0]
	if result["status"] != "ok" {
		t.Fatalf("init status = %v (error %v)", result["status"], result["settings_error"])
	}
	settings := resultSettings(t, result)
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
