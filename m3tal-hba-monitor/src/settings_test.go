package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type hbaRPCResult map[string]interface{}

// hbaInitRequest builds a handshake request without startup configuration.
func hbaInitRequest(id int) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"m3tal.init"}`, id)
}

// hbaActionRequest builds an action request with no arguments.
func hbaActionRequest(id int, actionID string) string {
	return hbaActionWithParams(id, fmt.Sprintf(`{"action_id":"%s"}`, actionID))
}

// hbaSetSettingsRequest builds a set_settings request whose args object body is
// supplied as raw JSON members.
func hbaSetSettingsRequest(id int, args string) string {
	return hbaActionWithParams(id, fmt.Sprintf(`{"action_id":"set_settings","args":{%s}}`, args))
}

// hbaActionWithParams wraps pre-encoded action parameters in a JSON-RPC request.
func hbaActionWithParams(id int, params string) string {
	return fmt.Sprintf(
		`{"jsonrpc":"2.0","id":%d,"method":"m3tal.action","params":%s}`,
		id,
		params,
	)
}

func runHbaRPC(t *testing.T, requests ...string) []hbaRPCResult {
	t.Helper()
	var writer bytes.Buffer
	runServer(strings.NewReader(strings.Join(requests, "\n")+"\n"), &writer)
	var results []hbaRPCResult
	for _, line := range strings.Split(strings.TrimSpace(writer.String()), "\n") {
		var resp struct {
			Result hbaRPCResult `json:"result"`
			Error  interface{}  `json:"error"`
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

func hbaResultSettings(t *testing.T, result hbaRPCResult) map[string]interface{} {
	t.Helper()
	settings, ok := result["settings"].(map[string]interface{})
	if !ok {
		t.Fatalf("result has no settings object: %#v", result)
	}
	return settings
}

func hbaResultError(t *testing.T, result hbaRPCResult) string {
	t.Helper()
	message, ok := result["error"].(string)
	if !ok {
		t.Fatalf("result has no error message: %#v", result)
	}
	return message
}

// hbaFlag reads a boolean field out of an RPC result or a settings payload.
func hbaFlag(t *testing.T, values hbaRPCResult, key string) bool {
	t.Helper()
	flag, ok := values[key].(bool)
	if !ok {
		t.Fatalf("%s is not a boolean in %#v", key, values)
	}
	return flag
}

func clearHbaEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"M3TAL_HBA_SAMPLE_INTERVAL",
		"M3TAL_HBA_RETENTION_DAYS",
		"M3TAL_HBA_COLLECT_SMART",
		"M3TAL_HBA_COLLECT_EVENTS",
		"M3TAL_HBA_ALERTS_ENABLED",
		"M3TAL_HBA_ALERT_COOLDOWN",
	} {
		t.Setenv(key, "")
	}
}

// isolateHbaSettings points settings persistence at a temporary home directory
// and clears the documented environment overrides.
func isolateHbaSettings(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	clearHbaEnv(t)
	return home
}

func TestSettingsDefaults(t *testing.T) {
	isolateHbaSettings(t)

	results := runHbaRPC(t, hbaActionRequest(1, "get_settings"))
	settings := hbaResultSettings(t, results[0])

	expectations := map[string]interface{}{
		"sample_interval":         "30s",
		"retention_days":          float64(30),
		"collect_smart":           true,
		"smart_interval":          "5m",
		"collect_events":          true,
		"event_interval":          "10s",
		"alerts_enabled":          true,
		"alert_cooldown":          "15m",
		"alert_cooldown_seconds":  float64(900),
		"ui_refresh_seconds":      float64(30),
		"ui_show_empty_phys":      false,
		"sample_interval_seconds": float64(30),
		"smart_interval_seconds":  float64(300),
	}
	for key, want := range expectations {
		if settings[key] != want {
			t.Fatalf("default %s = %v, want %v (settings %#v)", key, settings[key], want, settings)
		}
	}
}

func TestSettingsRoundTripAppliesAndPersists(t *testing.T) {
	home := isolateHbaSettings(t)

	results := runHbaRPC(t,
		hbaInitRequest(1),
		hbaSetSettingsRequest(2, `"sample_interval":"45s","retention_days":90,`+
			`"collect_smart":false,"smart_interval":"10m","collect_events":false,`+
			`"event_interval":"20s","ui_refresh_seconds":60,"ui_show_empty_phys":true`),
		hbaActionRequest(3, "get_settings"),
		`{"jsonrpc":"2.0","id":4,"method":"m3tal.collect"}`,
	)

	if !hbaFlag(t, results[1], "success") {
		t.Fatalf("set_settings did not succeed: %#v", results[1])
	}
	updated := hbaResultSettings(t, results[1])
	if updated["sample_interval"] != "45s" || updated["retention_days"] != float64(90) ||
		!hbaFlag(t, updated, "ui_show_empty_phys") {
		t.Fatalf("set_settings did not apply values: %#v", updated)
	}

	refreshed := hbaResultSettings(t, results[2])
	if refreshed["smart_interval"] != "10m0s" || hbaFlag(t, refreshed, "collect_events") {
		t.Fatalf("get_settings returned %#v", refreshed)
	}

	telemetry, ok := results[3]["telemetry"].(map[string]interface{})
	if !ok {
		t.Fatalf("collect returned no telemetry: %#v", results[3])
	}
	if telemetry["sample_interval_seconds"] != float64(45) || hbaFlag(t, telemetry, "collect_smart") {
		t.Fatalf("collector did not apply settings: %#v", telemetry)
	}

	data, err := os.ReadFile(filepath.Join(home, ".config", "m3tal", "plugins", "hba-monitor", "config.json"))
	if err != nil {
		t.Fatalf("settings were not persisted: %v", err)
	}
	var persisted hbaSettings
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatalf("persisted settings are not valid JSON: %v", err)
	}
	if persisted.SampleInterval != "45s" || persisted.RetentionDays != 90 || persisted.UIRefreshSeconds != 60 {
		t.Fatalf("persisted settings = %#v", persisted)
	}
}

func TestStartupConfigurationIsApplied(t *testing.T) {
	isolateHbaSettings(t)

	results := runHbaRPC(t,
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init",`+
			`"params":{"config":{"sample_interval":"15s","retention_days":7}}}`,
		hbaActionRequest(2, "get_settings"),
	)
	result := results[0]
	if result["status"] != "ok" {
		t.Fatalf("init status = %v (error %v)", result["status"], result["settings_error"])
	}
	if _, ok := result["settings"]; ok {
		t.Fatalf("m3tal.init must not return a settings object: %#v", result)
	}
	settings := hbaResultSettings(t, results[1])
	if settings["sample_interval"] != "15s" || settings["retention_days"] != float64(7) {
		t.Fatalf("startup configuration was not applied: %#v", settings)
	}
}

func TestInvalidSettingsAreRejected(t *testing.T) {
	isolateHbaSettings(t)

	results := runHbaRPC(t,
		hbaSetSettingsRequest(1, `"sample_interval":"soon"`),
		hbaSetSettingsRequest(2, `"retention_days":0`),
		hbaSetSettingsRequest(3, `"retention_days":5000`),
		hbaSetSettingsRequest(4, `"smart_interval":"5s"`),
		hbaSetSettingsRequest(5, `"ui_refresh_seconds":1`),
		hbaSetSettingsRequest(6, `"collect_smart":"yes"`),
		hbaActionRequest(7, "restart_services"),
	)

	cases := []struct {
		index int
		key   string
	}{
		{0, "sample_interval"},
		{1, "retention_days"},
		{2, "retention_days"},
		{3, "smart_interval"},
		{4, "ui_refresh_seconds"},
		{5, "collect_smart"},
		{6, "unsupported action"},
	}
	for _, tc := range cases {
		if hbaFlag(t, results[tc.index], "success") {
			t.Fatalf("case %d was accepted: %#v", tc.index, results[tc.index])
		}
		if message := hbaResultError(t, results[tc.index]); !strings.Contains(message, tc.key) {
			t.Fatalf("case %d error %q does not mention %q", tc.index, message, tc.key)
		}
	}
}

func TestEnvironmentOverridesWinOverSavedSettings(t *testing.T) {
	isolateHbaSettings(t)

	results := runHbaRPC(t,
		hbaInitRequest(1),
		hbaSetSettingsRequest(2, `"sample_interval":"45s","retention_days":90`),
	)
	if !hbaFlag(t, results[1], "success") {
		t.Fatalf("set_settings did not succeed: %#v", results[1])
	}

	t.Setenv("M3TAL_HBA_SAMPLE_INTERVAL", "20s")
	initHbaSettings()
	settings := currentHbaSettings()
	if settings.SampleInterval != "20s" {
		t.Fatalf("environment override was not applied after loading saved settings: %#v", settings)
	}
	if settings.RetentionDays != 90 {
		t.Fatalf("saved settings were lost: %#v", settings)
	}
}

func TestInvalidSavedSettingsFallBackToDefaults(t *testing.T) {
	home := isolateHbaSettings(t)

	path := filepath.Join(home, ".config", "m3tal", "plugins", "hba-monitor", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create config dir: %v", err)
	}
	invalid := `{"sample_interval":"soon","retention_days":0,"smart_interval":"5m",` +
		`"event_interval":"10s","ui_refresh_seconds":30}`
	if err := os.WriteFile(path, []byte(invalid), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	initHbaSettings()
	settings := currentHbaSettings()
	if settings.SampleInterval != "30s" || settings.RetentionDays != 30 {
		t.Fatalf("invalid saved settings became active: %#v", settings)
	}
}
