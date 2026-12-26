package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	CanonicalProcessName = "m3tal-traefik"
	PluginName           = "traefik-gateway"
)

// PluginVersion defaults to the manifest version and can be overridden at build time via -ldflags.
var PluginVersion = "0.2.2"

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
	bytes := append([]byte(name), 0)
	// PR_SET_NAME = 15
	syscall.Syscall6(syscall.SYS_PRCTL, 15, uintptr(unsafe.Pointer(&bytes[0])), 0, 0, 0, 0)
}

func main() {
	setProcessName(CanonicalProcessName)

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigChan
		os.Exit(0)
	}()

	runServer(os.Stdin, os.Stdout)
}

func runServer(reader io.Reader, writer io.Writer) {
	initTraefikSettings()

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

		handleRequest(writer, &req)
	}
}

func handleRequest(writer io.Writer, req *RPCRequest) {
	switch req.Method {
	case "m3tal.init":
		handleInit(writer, req)
	case "m3tal.collect":
		handleCollect(writer, req)
	case "m3tal.action":
		handleAction(writer, req)
	case "m3tal.shutdown":
		handleShutdown(writer, req)
	default:
		sendError(writer, req.ID, -32601, fmt.Sprintf("Method not found: %s", req.Method))
	}
}

func handleInit(writer io.Writer, req *RPCRequest) {
	var caps []string
	_ = json.Unmarshal([]byte(`["collector", "actions", "settings"]`), &caps)
	result := map[string]interface{}{
		"name":         PluginName,
		"version":      PluginVersion,
		"process_name": CanonicalProcessName,
		"status":       "ok",
		"capabilities": caps,
	}
	if values, err := settingsFromInitParams(req.Params); err != nil {
		result["status"] = "degraded"
		result["settings_error"] = err.Error()
	} else if values != nil {
		settings, applyErr := validateTraefikSettings(currentTraefikSettings(), values)
		if applyErr != nil {
			result["status"] = "degraded"
			result["settings_error"] = applyErr.Error()
		} else {
			storeTraefikSettings(settings)
		}
	}
	sendResult(writer, req.ID, result)
}

func handleCollect(writer io.Writer, req *RPCRequest) {
	settings := currentTraefikSettings()
	metrics := map[string]interface{}{
		"status":    "ok",
		"timestamp": time.Now().Unix(),
		"healthy":   true,
		"telemetry": map[string]interface{}{
			"process":       CanonicalProcessName,
			"api_url":       settings.APIURL,
			"dashboard_url": settings.APIURL + "/dashboard/",
		},
	}
	sendResult(writer, req.ID, metrics)
}

func handleAction(writer io.Writer, req *RPCRequest) {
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
			"settings": traefikSettingsPayload(currentTraefikSettings()),
		})
	case "set_settings":
		values := params.Args
		if values == nil {
			values = params.Config
		}
		if nested, ok := values["config"].(map[string]interface{}); ok {
			values = nested
		}
		settings, err := validateTraefikSettings(currentTraefikSettings(), values)
		if err != nil {
			sendResult(writer, req.ID, map[string]interface{}{"success": false, "error": err.Error()})
			return
		}
		if err := saveTraefikSettings(settings); err != nil {
			sendResult(writer, req.ID, map[string]interface{}{"success": false, "error": "failed to persist settings: " + err.Error()})
			return
		}
		storeTraefikSettings(settings)
		sendResult(writer, req.ID, map[string]interface{}{
			"success":  true,
			"settings": traefikSettingsPayload(settings),
		})
	default:
		sendResult(writer, req.ID, map[string]interface{}{
			"success": false,
			"error":   fmt.Sprintf("unsupported action: %s", params.ActionID),
		})
	}
}

func handleShutdown(writer io.Writer, req *RPCRequest) {
	sendResult(writer, req.ID, map[string]string{"status": "ok"})
	go func() {
		time.Sleep(50 * time.Millisecond)
		os.Exit(0)
	}()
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
	data, _ := json.Marshal(resp)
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
	data, _ := json.Marshal(resp)
	fmt.Fprintf(writer, "%s\n", data)
}
