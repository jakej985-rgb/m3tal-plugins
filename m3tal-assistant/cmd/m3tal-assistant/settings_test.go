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

// writeAssistantSettings persists a raw settings file, creating its directory.
func writeAssistantSettings(t *testing.T, home, payload string) {
	t.Helper()
	t.Setenv("HOME", home)
	path := assistantSettingsPath()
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
	t.Setenv("M3TAL_API_URL", "")
	writeAssistantSettings(t, t.TempDir(), `{"llm_url":"http://127.0.0.1:11434","api_url":"http://127.0.0.1:6060"}`)
	t.Setenv("M3TAL_LLM_URL", "http://127.0.0.1:9999")

	settings := loadAssistantSettings()
	if settings.LLMURL != "http://127.0.0.1:9999" {
		t.Fatalf("environment override lost after load: %#v", settings)
	}
	if settings.APIURL != "http://127.0.0.1:6060" {
		t.Fatalf("saved setting dropped by environment override: %#v", settings)
	}
}

func TestInvalidSavedSettingsFallBackToDefaults(t *testing.T) {
	for name, payload := range map[string]string{
		"undecodable": `{"llm_url":`,
		"invalid":     `{"llm_url":"not a url","api_url":"http://localhost:5050"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("M3TAL_LLM_URL", "")
			t.Setenv("M3TAL_API_URL", "")
			writeAssistantSettings(t, t.TempDir(), payload)

			settings := loadAssistantSettings()
			if settings.LLMURL != "http://127.0.0.1:8080" || settings.APIURL != "http://localhost:5050" {
				t.Fatalf("invalid saved settings became active: %#v", settings)
			}
		})
	}
}

func TestUndecodableActionParametersAreRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("M3TAL_LLM_URL", "")
	t.Setenv("M3TAL_API_URL", "")

	var writer bytes.Buffer
	if err := runDaemon(strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.action","params":{"action_id":"set_settings","args":"nope"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
	}, "\n")+"\n"), &writer); err != nil {
		t.Fatalf("daemon failed: %v", err)
	}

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
	if settings := resultSettings(t, response.Result); settings["llm_url"] != "http://127.0.0.1:8080" {
		t.Fatalf("rejected request changed settings: %#v", settings)
	}
}

func TestDaemonSettingsRoundTripAppliesAndPersists(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("M3TAL_API_URL", "")
	t.Setenv("M3TAL_LLM_URL", "")

	results := runDaemonRPC(t,
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"set_settings","args":{"llm_url":"http://127.0.0.1:11434","api_url":"http://127.0.0.1:5050"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"m3tal.collect"}`,
	)

	if _, ok := results[0]["settings"]; ok {
		t.Fatalf("m3tal.init must not return a settings object: %#v", results[0])
	}
	initial := resultSettings(t, results[1])
	if initial["llm_url"] != "http://127.0.0.1:8080" || initial["api_url"] != "http://localhost:5050" {
		t.Fatalf("unexpected default settings: %#v", initial)
	}

	if results[2]["success"] != true {
		t.Fatalf("set_settings did not succeed: %#v", results[2])
	}
	updated := resultSettings(t, results[2])
	if updated["llm_url"] != "http://127.0.0.1:11434" || updated["api_url"] != "http://127.0.0.1:5050" {
		t.Fatalf("set_settings did not apply values: %#v", updated)
	}

	if got := resultSettings(t, results[3]); got["llm_url"] != "http://127.0.0.1:11434" {
		t.Fatalf("get_settings returned %#v", got)
	}

	engine, ok := results[4]["engine"].(map[string]interface{})
	if !ok {
		t.Fatalf("collect returned no engine status: %#v", results[4])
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

	results := runDaemonRPC(t, `{"jsonrpc":"2.0","id":1,"method":"m3tal.init","params":{"config":{"llm_url":"http://127.0.0.1:1234","api_url":"http://localhost:6060"}}}`,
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
