package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const (
	CanonicalProcessName = "m3tal-smart"
	PluginName           = "smart-disk"
)

// PluginVersion defaults to the manifest version and can be overridden at build time via -ldflags.
var PluginVersion = "0.3.0"

// RPCRequest represents standard JSON-RPC 2.0 request.
type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCResponse represents standard JSON-RPC 2.0 response.
type RPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError represents standard JSON-RPC 2.0 error.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

func setProcessName(name string) {
	if len(name) > 15 {
		name = name[:15]
	}
	if err := os.WriteFile("/proc/self/comm", []byte(name), 0o644); err != nil {
		return
	}
}

func main() {
	setProcessName(CanonicalProcessName)

	collector := NewSmartCollector("/sys/block")
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigChan
		collector.Stop()
		os.Exit(0)
	}()

	runServerWithCollector(os.Stdin, os.Stdout, collector, true)
}

func runServer(reader io.Reader, writer io.Writer) {
	runServerWithCollector(reader, writer, NewSmartCollector("/sys/block"), false)
}

func runServerWithCollector(reader io.Reader, writer io.Writer, collector *SmartCollector, startSampler bool) {
	initSmartSettings()
	if startSampler && collector != nil {
		collector.Start()
		defer collector.Stop()
	}

	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}

		var req RPCRequest
		if err := json.Unmarshal(line, &req); err != nil {
			sendError(writer, nil, -32700, "Parse error: "+err.Error())
			continue
		}

		if handleRequest(writer, &req, collector) {
			return
		}
	}
}

func handleRequest(writer io.Writer, req *RPCRequest, collector *SmartCollector) bool {
	switch req.Method {
	case "m3tal.init":
		handleInit(writer, req)
	case "m3tal.collect":
		handleCollect(writer, req, collector)
	case "m3tal.action":
		handleAction(writer, req, collector)
	case "m3tal.shutdown":
		handleShutdown(writer, req, collector)
		return true
	default:
		sendError(writer, req.ID, -32601, fmt.Sprintf("Method not found: %s", req.Method))
	}
	return false
}

func handleInit(writer io.Writer, req *RPCRequest) {
	result := map[string]interface{}{
		"name":         PluginName,
		"version":      PluginVersion,
		"process_name": CanonicalProcessName,
		"status":       "ok",
		"capabilities": []string{"collector", "actions", "settings", "ui_widget", "ui_view"},
		"actions": []map[string]interface{}{
			{"id": "get_settings", "label": "Get Settings", "description": "Inspect Smart Disk settings", "confirm": false},
			{"id": "set_settings", "label": "Save Settings", "description": "Update scan interval and self-test flag", "confirm": true},
			{"id": "refresh_now", "label": "Refresh SMART", "description": "Run an immediate read-only NVMe and SATA SMART scan", "confirm": false},
		},
	}
	if values, err := settingsFromInitParams(req.Params); err != nil {
		result["status"] = "degraded"
		result["settings_error"] = err.Error()
	} else if values != nil {
		settings, applyErr := validateSmartSettings(currentSmartSettings(), values)
		if applyErr != nil {
			result["status"] = "degraded"
			result["settings_error"] = applyErr.Error()
		} else {
			storeSmartSettings(settings)
		}
	}
	sendResult(writer, req.ID, result)
}

func handleCollect(writer io.Writer, req *RPCRequest, collector *SmartCollector) {
	settings := currentSmartSettings()
	interval, err := time.ParseDuration(settings.ScanInterval)
	if err != nil || interval <= 0 {
		interval = time.Minute
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	snap := collector.LatestOrCollect(ctx)

	healthy := snap.Summary.CriticalCount == 0
	maxTemp := 0.0
	if snap.Summary.MaxTempCelsius != nil {
		maxTemp = *snap.Summary.MaxTempCelsius
	}
	avgWear := 0.0
	if snap.Summary.AvgNVMeWearUsedPct != nil {
		avgWear = *snap.Summary.AvgNVMeWearUsedPct
	}

	metrics := map[string]interface{}{
		"status":    "ok",
		"timestamp": time.Now().Unix(),
		"healthy":   healthy,
		"message": fmt.Sprintf(
			"Monitored %d drive(s): %d NVMe, %d SATA (%d healthy, %d warning, %d critical, %d permission_denied, %d unavailable; %d out-of-scope SAS/SCSI).",
			snap.Summary.MonitoredDrives, snap.Summary.NVMeCount, snap.Summary.SATACount,
			snap.Summary.HealthyCount, snap.Summary.WarningCount, snap.Summary.CriticalCount,
			snap.Summary.PermissionDenied, snap.Summary.UnavailableCount, snap.Summary.OutOfScopeCount,
		),
		"metrics": []map[string]interface{}{
			{"category": "smart", "name": "smart_drives_total", "value": snap.Summary.MonitoredDrives, "unit": "count", "status": "ok"},
			{"category": "smart", "name": "smart_nvme_total", "value": snap.Summary.NVMeCount, "unit": "count", "status": "ok"},
			{"category": "smart", "name": "smart_sata_total", "value": snap.Summary.SATACount, "unit": "count", "status": "ok"},
			{"category": "smart", "name": "smart_drives_healthy", "value": snap.Summary.HealthyCount, "unit": "count", "status": "ok"},
			{"category": "smart", "name": "smart_drives_warning", "value": snap.Summary.WarningCount, "unit": "count", "status": "ok"},
			{"category": "smart", "name": "smart_drives_critical", "value": snap.Summary.CriticalCount, "unit": "count", "status": "ok"},
			{"category": "smart", "name": "smart_drives_permission_denied", "value": snap.Summary.PermissionDenied, "unit": "count", "status": "ok"},
			{"category": "smart", "name": "smart_max_temp_celsius", "value": maxTemp, "unit": "celsius", "status": "ok"},
			{"category": "smart", "name": "smart_avg_nvme_wear_pct", "value": avgWear, "unit": "%", "status": "ok"},
		},
		"telemetry": map[string]interface{}{
			"process":               CanonicalProcessName,
			"scan_interval":         settings.ScanInterval,
			"scan_interval_seconds": interval.Seconds(),
			"selftest_enabled":      settings.EnableSelftest,
			"smart":                 snap,
		},
	}
	sendResult(writer, req.ID, metrics)
}

func handleAction(writer io.Writer, req *RPCRequest, collector *SmartCollector) {
	var params struct {
		ActionID string                 `json:"action_id"`
		Args     map[string]interface{} `json:"args"`
		Config   map[string]interface{} `json:"config"`
	}
	if len(req.Params) > 0 {
		// Reject the whole request on a decode error: partially decoded values
		// must never be applied as a settings change.
		if err := json.Unmarshal(req.Params, &params); err != nil {
			sendError(writer, req.ID, -32602, "Invalid action parameters: "+err.Error())
			return
		}
	}

	switch params.ActionID {
	case "get_settings":
		sendResult(writer, req.ID, map[string]interface{}{
			"success":  true,
			"settings": smartSettingsPayload(currentSmartSettings()),
		})
	case "set_settings":
		values := params.Args
		if values == nil {
			values = params.Config
		}
		if nested, ok := values["config"].(map[string]interface{}); ok {
			values = nested
		}
		settings, err := validateSmartSettings(currentSmartSettings(), values)
		if err != nil {
			sendResult(writer, req.ID, map[string]interface{}{"success": false, "error": err.Error()})
			return
		}
		if err := saveSmartSettings(settings); err != nil {
			sendResult(writer, req.ID, map[string]interface{}{"success": false, "error": "failed to persist settings: " + err.Error()})
			return
		}
		storeSmartSettings(settings)
		sendResult(writer, req.ID, map[string]interface{}{
			"success":  true,
			"settings": smartSettingsPayload(settings),
		})
	case "refresh_now":
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		snap := collector.CollectOnce(ctx)
		sendResult(writer, req.ID, map[string]interface{}{
			"success": true,
			"smart":   snap,
		})
	default:
		sendResult(writer, req.ID, map[string]interface{}{
			"success": false,
			"error":   fmt.Sprintf("unsupported action: %s", params.ActionID),
		})
	}
}

func handleShutdown(writer io.Writer, req *RPCRequest, collector *SmartCollector) {
	if collector != nil {
		collector.Stop()
	}
	sendResult(writer, req.ID, map[string]string{"status": "ok"})
}

func sendResult(writer io.Writer, id interface{}, result interface{}) {
	raw, err := json.Marshal(result)
	if err != nil {
		sendError(writer, id, -32603, "Internal error: "+err.Error())
		return
	}
	resp := RPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  raw,
	}
	data, merr := json.Marshal(resp)
	if merr != nil {
		sendError(writer, id, -32603, "Marshal response error: "+merr.Error())
		return
	}
	fmt.Fprintf(writer, "%s\n", data)
}

func sendError(writer io.Writer, id interface{}, code int, message string) {
	resp := RPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &RPCError{
			Code:    code,
			Message: message,
		},
	}
	data, merr := json.Marshal(resp)
	if merr != nil {
		fmt.Fprintf(writer, `{"jsonrpc":"2.0","error":{"code":-32603,"message":"internal marshal error"}}`+"\n")
		return
	}
	fmt.Fprintf(writer, "%s\n", data)
}
