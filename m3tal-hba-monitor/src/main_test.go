package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// hbaRequest joins request documents into a newline-terminated stdin stream.
func hbaRequest(requests ...string) string {
	return strings.Join(requests, "\n") + "\n"
}

// runRawHbaRPC serves raw stdin input and returns the decoded responses in
// order.
func runRawHbaRPC(t *testing.T, input string) []RPCResponse {
	t.Helper()

	var writer bytes.Buffer
	runServer(strings.NewReader(input), &writer)

	var responses []RPCResponse
	for _, line := range strings.Split(strings.TrimSpace(writer.String()), "\n") {
		var resp RPCResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("invalid response %q: %v", line, err)
		}
		responses = append(responses, resp)
	}
	return responses
}

// requireRPCError asserts that a response carries the expected JSON-RPC code.
func requireRPCError(t *testing.T, resp RPCResponse, code int) {
	t.Helper()

	if resp.Error == nil {
		t.Fatalf("expected JSON-RPC error %d, got %#v", code, resp)
	}
	if resp.Error.Code != code {
		t.Fatalf("error code = %d, want %d (%s)", resp.Error.Code, code, resp.Error.Message)
	}
}

// hbaResultOf decodes the result object carried by a single response.
func hbaResultOf(t *testing.T, resp RPCResponse) hbaRPCResult {
	t.Helper()

	var result hbaRPCResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatalf("invalid result %q: %v", resp.Result, err)
	}
	return result
}

func TestJSONRPCServerLifecycle(t *testing.T) {
	input := hbaRequest(
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.collect"}`,
		`{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"test_action"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"m3tal.shutdown"}`,
	)

	responses := runRawHbaRPC(t, input)
	if len(responses) != 4 {
		t.Fatalf("expected 4 responses, got %d: %v", len(responses), responses)
	}

	for i, resp := range responses {
		if resp.Error != nil {
			t.Fatalf("line %d: unexpected error %v", i, resp.Error)
		}
	}
}

func TestInitReturnsIdentityAndCapabilities(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	results := runHbaRPC(t, hbaInitRequest(1))
	result := results[0]
	if result["name"] != "hba-monitor" || result["process_name"] != "m3tal-hba-monitor" {
		t.Fatalf("unexpected identity: %#v", result)
	}
	if result["version"] != PluginVersion {
		t.Fatalf("unexpected version: %#v (want %q)", result["version"], PluginVersion)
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
		hbaInitRequest(1),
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
	lastCollect := 0.0
	for _, raw := range metrics {
		metric := raw.(map[string]interface{})
		for _, key := range []string{"name", "value", "unit", "category", "status"} {
			if _, ok := metric[key]; !ok {
				t.Fatalf("metric %#v is missing %q", metric, key)
			}
		}
		if metric["name"] == "hba_last_collect_timestamp" {
			lastCollect, _ = metric["value"].(float64)
		}
	}
	if lastCollect <= 0 {
		t.Fatalf("collect did not report a real completion time: %#v", result["metrics"])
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

	input := `{"jsonrpc":"2.0","id":1,"method":"m3tal.unknown"}` + "\nnot json\n"

	responses := runRawHbaRPC(t, input)
	if len(responses) != 2 {
		t.Fatalf("expected 2 responses, got %v", responses)
	}
	requireRPCError(t, responses[0], -32601)
	requireRPCError(t, responses[1], -32700)
}

func TestShutdownStopsServing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	responses := runRawHbaRPC(t, hbaRequest(
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.shutdown"}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.collect"}`,
	))

	if len(responses) != 1 {
		t.Fatalf("requests after shutdown were served: %v", responses)
	}
}

func TestInvalidActionParametersAreRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	input := hbaRequest(
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.action",`+
			`"params":{"action_id":"set_settings","args":{"retention_days":90},"config":42}}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"get_settings"}}`,
	)

	responses := runRawHbaRPC(t, input)
	if len(responses) != 2 {
		t.Fatalf("expected 2 responses, got %v", responses)
	}
	requireRPCError(t, responses[0], -32602)

	settings := hbaResultSettings(t, hbaResultOf(t, responses[1]))
	if settings["retention_days"] != float64(30) {
		t.Fatalf("invalid request changed settings: %#v", settings)
	}
}

// TestCollectReportsRealCollectionTime pins that the metric is the completion
// time recorded by a real pass, not a timer tick or the discovery start time.
func TestCollectReportsRealCollectionTime(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	initHbaSettings()

	clock := &collectClock{}
	settings := currentHbaSettings()
	found := discoverHardware(sasFixture(), fixtureTime(), "linux")

	before := metricValues(hbaCollectMetrics(settings, clock, found))
	if before["hba_last_collect_timestamp"] != 0 {
		t.Fatalf("last collection before any pass = %v, want 0", before["hba_last_collect_timestamp"])
	}

	completed := time.Unix(1765500000, 0).UTC()
	clock.record(completed)
	after := metricValues(hbaCollectMetrics(settings, clock, found))
	requireMetric(t, after, "hba_last_collect_timestamp", float64(completed.Unix()))
	// The old name stays as an alias for consumers that already read it.
	requireMetric(t, after, "hba_last_sample_timestamp", float64(completed.Unix()))
}
