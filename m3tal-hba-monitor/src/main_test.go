package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestJSONRPCServerLifecycle(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.collect"}`,
		`{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"test_action"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"m3tal.shutdown"}`,
	}, "\n") + "\n"

	var writer bytes.Buffer
	runServer(strings.NewReader(input), &writer)

	lines := strings.Split(strings.TrimSpace(writer.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 responses, got %d: %v", len(lines), lines)
	}

	for i, line := range lines {
		var resp RPCResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("line %d: invalid JSON: %v", i, err)
		}
		if resp.Error != nil {
			t.Fatalf("line %d: unexpected error %v", i, resp.Error)
		}
	}
}

func TestInitReturnsIdentityAndCapabilities(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	results := runHbaRPC(t, `{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}`)
	result := results[0]
	if result["name"] != "hba-monitor" || result["process_name"] != "m3tal-hba-monitor" {
		t.Fatalf("unexpected identity: %#v", result)
	}
	if result["version"] != "0.1.0" {
		t.Fatalf("unexpected version: %#v", result["version"])
	}
	if result["status"] != "ok" {
		t.Fatalf("init status = %v (error %v)", result["status"], result["settings_error"])
	}
	if _, ok := result["settings"]; ok {
		t.Fatalf("m3tal.init must not return a settings object: %#v", result)
	}
	capabilities, ok := result["capabilities"].([]interface{})
	if !ok {
		t.Fatalf("init returned no capabilities: %#v", result)
	}
	want := map[string]bool{"collector": true, "settings": true, "ui_view": true, "ui_widget": true}
	for _, capability := range capabilities {
		delete(want, capability.(string))
	}
	if len(want) != 0 {
		t.Fatalf("init is missing capabilities %v: %#v", want, capabilities)
	}
}

func TestCollectReturnsMetricsTablesAndMessage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	results := runHbaRPC(t,
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.collect"}`,
	)
	result := results[1]
	if result["status"] != "ok" {
		t.Fatalf("collect status = %v", result["status"])
	}
	if message, _ := result["message"].(string); message == "" {
		t.Fatalf("collect returned no message: %#v", result)
	}
	metrics, ok := result["metrics"].([]interface{})
	if !ok || len(metrics) == 0 {
		t.Fatalf("collect returned no metrics: %#v", result)
	}
	for _, raw := range metrics {
		metric := raw.(map[string]interface{})
		for _, key := range []string{"name", "value", "unit", "category", "status"} {
			if _, ok := metric[key]; !ok {
				t.Fatalf("metric %#v is missing %q", metric, key)
			}
		}
	}
	tables, ok := result["tables"].([]interface{})
	if !ok || len(tables) == 0 {
		t.Fatalf("collect returned no tables: %#v", result)
	}
	for _, raw := range tables {
		table := raw.(map[string]interface{})
		if _, ok := table["headers"]; !ok {
			t.Fatalf("table %#v is missing headers", table)
		}
		if _, ok := table["rows"]; !ok {
			t.Fatalf("table %#v is missing rows", table)
		}
	}
	telemetry, ok := result["telemetry"].(map[string]interface{})
	if !ok || telemetry["sample_interval_seconds"] != float64(30) {
		t.Fatalf("collector did not apply defaults: %#v", telemetry)
	}
}

func TestUnknownMethodAndParseErrors(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	var writer bytes.Buffer
	runServer(strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"m3tal.unknown\"}\nnot json\n"), &writer)

	lines := strings.Split(strings.TrimSpace(writer.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 responses, got %v", lines)
	}
	var methodError RPCResponse
	if err := json.Unmarshal([]byte(lines[0]), &methodError); err != nil {
		t.Fatalf("invalid response %q: %v", lines[0], err)
	}
	if methodError.Error == nil || methodError.Error.Code != -32601 {
		t.Fatalf("unknown method did not return -32601: %s", lines[0])
	}
	var parseError RPCResponse
	if err := json.Unmarshal([]byte(lines[1]), &parseError); err != nil {
		t.Fatalf("invalid response %q: %v", lines[1], err)
	}
	if parseError.Error == nil || parseError.Error.Code != -32700 {
		t.Fatalf("invalid JSON did not return -32700: %s", lines[1])
	}
}

func TestSamplerStopsOnClose(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	initHbaSettings()

	sample := startSampler()
	sample.close()
	sample.close()
	select {
	case <-sample.stop:
	default:
		t.Fatal("sampler stop channel is still open")
	}
}

func TestShutdownStopsServing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.shutdown"}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.collect"}`,
	}, "\n") + "\n"

	var writer bytes.Buffer
	runServer(strings.NewReader(input), &writer)

	if lines := strings.Split(strings.TrimSpace(writer.String()), "\n"); len(lines) != 1 {
		t.Fatalf("requests after shutdown were served: %v", lines)
	}
}

func TestInvalidActionParametersAreRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.action","params":{"action_id":"set_settings","args":{"retention_days":90},"config":42}}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
	}, "\n") + "\n"

	var writer bytes.Buffer
	runServer(strings.NewReader(input), &writer)
	lines := strings.Split(strings.TrimSpace(writer.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 responses, got %v", lines)
	}

	var paramsError RPCResponse
	if err := json.Unmarshal([]byte(lines[0]), &paramsError); err != nil {
		t.Fatalf("invalid response %q: %v", lines[0], err)
	}
	if paramsError.Error == nil || paramsError.Error.Code != -32602 {
		t.Fatalf("undecodable action parameters did not return -32602: %s", lines[0])
	}

	var settingsResponse struct {
		Result hbaRPCResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &settingsResponse); err != nil {
		t.Fatalf("invalid response %q: %v", lines[1], err)
	}
	settings := hbaResultSettings(t, settingsResponse.Result)
	if settings["retention_days"] != float64(30) {
		t.Fatalf("invalid request changed settings: %#v", settings)
	}
}

func TestSamplerPicksUpShorterIntervalAfterReset(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	initHbaSettings()
	slow := currentHbaSettings()
	slow.SampleInterval = "1h"
	storeHbaSettings(slow)

	sample := startSampler()
	defer sample.close()

	fast := currentHbaSettings()
	fast.SampleInterval = "10ms"
	storeHbaSettings(fast)
	sample.resetInterval()

	deadline := time.Now().Add(2 * time.Second)
	for sample.lastSample().IsZero() {
		if time.Now().After(deadline) {
			t.Fatal("sampler did not apply the shorter interval after reset")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
