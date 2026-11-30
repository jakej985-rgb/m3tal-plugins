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

func runDaemonRPC(t *testing.T, requests ...string) []rpcResult {
	t.Helper()
	var writer bytes.Buffer
	if err := runDaemon(strings.NewReader(strings.Join(requests, "\n")+"\n"), &writer); err != nil {
		t.Fatalf("daemon failed: %v", err)
	}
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

func TestDaemonSettingsRoundTripAppliesAndPersists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("M3TAL_API_URL", "")
	t.Setenv("M3TAL_LLM_URL", "")

	results := runDaemonRPC(t,
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"set_settings","args":{"llm_url":"http://127.0.0.1:11434","api_url":"http://127.0.0.1:5050"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"m3tal.collect"}`,
	)

	initial := resultSettings(t, results[0])
	if initial["llm_url"] != "http://127.0.0.1:8080" || initial["api_url"] != "http://localhost:5050" {
		t.Fatalf("unexpected default settings: %#v", initial)
	}

	if results[1]["success"] != true {
		t.Fatalf("set_settings did not succeed: %#v", results[1])
	}
	updated := resultSettings(t, results[1])
	if updated["llm_url"] != "http://127.0.0.1:11434" || updated["api_url"] != "http://127.0.0.1:5050" {
		t.Fatalf("set_settings did not apply values: %#v", updated)
	}

	if got := resultSettings(t, results[2]); got["llm_url"] != "http://127.0.0.1:11434" {
		t.Fatalf("get_settings returned %#v", got)
	}

	engine, ok := results[3]["engine"].(map[string]interface{})
	if !ok {
		t.Fatalf("collect returned no engine status: %#v", results[3])
	}
	if engine["llm_url"] != "http://127.0.0.1:11434" || engine["api_url"] != "http://127.0.0.1:5050" {
		t.Fatalf("collector did not apply settings: %#v", engine)
	}

	data, err := os.ReadFile(filepath.Join(home, ".config", "m3tal", "plugins", "assistant", "config.json"))
	if err != nil {
		t.Fatalf("settings were not persisted: %v", err)
	}
	var persisted assistantSettings
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatalf("persisted settings are not valid JSON: %v", err)
	}
	if persisted.LLMURL != "http://127.0.0.1:11434" || persisted.APIURL != "http://127.0.0.1:5050" {
		t.Fatalf("persisted settings = %#v", persisted)
	}
}

func TestDaemonStartupConfigurationIsApplied(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	result := runDaemonRPC(t, `{"jsonrpc":"2.0","id":1,"method":"m3tal.init","params":{"config":{"llm_url":"http://127.0.0.1:1234","api_url":"http://localhost:6060"}}}`)[0]
	if result["status"] != "ok" {
		t.Fatalf("init status = %v (error %v)", result["status"], result["settings_error"])
	}
	settings := resultSettings(t, result)
	if settings["llm_url"] != "http://127.0.0.1:1234" || settings["api_url"] != "http://localhost:6060" {
		t.Fatalf("startup configuration was not applied: %#v", settings)
	}
}

func TestDaemonRejectsInvalidSettingsAndUnknownActions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	results := runDaemonRPC(t,
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.action","params":{"action_id":"set_settings","args":{"api_url":"http://core.example.com:5050"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"set_settings","args":{"llm_url":"not a url"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"summarize_logs"}}`,
	)
	if results[0]["success"] != false || !strings.Contains(resultError(t, results[0]), "api_url") {
		t.Fatalf("non-TLS remote API URL was not rejected: %#v", results[0])
	}
	if results[1]["success"] != false || !strings.Contains(resultError(t, results[1]), "llm_url") {
		t.Fatalf("invalid LLM URL was not rejected: %#v", results[1])
	}
	if results[2]["success"] != false || !strings.Contains(resultError(t, results[2]), "unsupported action") {
		t.Fatalf("unknown action was not rejected: %#v", results[2])
	}
}
