package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	CanonicalProcessName = "m3tal-hba-monitor"
	PluginName           = "hba-monitor"
	PluginVersion        = "0.1.0"
)

// RPCRequest represents a standard JSON-RPC 2.0 request.
type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCResponse represents a standard JSON-RPC 2.0 response.
type RPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError represents a standard JSON-RPC 2.0 error.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

// setProcessName sets the kernel process name shown by ps and top.
// prctl(PR_SET_NAME) expects a C string, so the null-terminated name has to
// cross into syscall territory with unsafe, as every m3tal daemon does.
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

// sampler tracks the sampling cadence the daemon advertises. Topology and drive
// discovery arrive in later tasks; this sampler only records that a collection
// pass is due, so shutdown has real state to stop.
type sampler struct {
	stop      chan struct{}
	reset     chan struct{}
	done      chan struct{}
	closeOnce sync.Once
	mu        sync.RWMutex
	last      time.Time
}

func startSampler() *sampler {
	s := &sampler{stop: make(chan struct{}), reset: make(chan struct{}, 1), done: make(chan struct{})}
	go s.loop()
	return s
}

// resetInterval wakes the sampler so a changed sample interval takes effect
// immediately instead of after the previously armed timer fires.
func (s *sampler) resetInterval() {
	select {
	case s.reset <- struct{}{}:
	default:
	}
}

func (s *sampler) loop() {
	defer close(s.done)
	for {
		interval, err := time.ParseDuration(currentHbaSettings().SampleInterval)
		if err != nil || interval <= 0 {
			interval = 30 * time.Second
		}
		timer := time.NewTimer(interval)
		select {
		case <-s.stop:
			timer.Stop()
			return
		case <-s.reset:
			timer.Stop()
			continue
		case <-timer.C:
			s.mu.Lock()
			s.last = time.Now()
			s.mu.Unlock()
		}
	}
}

func (s *sampler) lastSample() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.last
}

// close stops the sampler and waits for its loop to exit. It is safe to call
// more than once.
func (s *sampler) close() {
	s.closeOnce.Do(func() { close(s.stop) })
	<-s.done
}

// runServer serves newline-delimited JSON-RPC 2.0 requests. Only protocol
// responses are written to writer; diagnostics belong on stderr.
func runServer(reader io.Reader, writer io.Writer) {
	initHbaSettings()
	sample := startSampler()
	defer sample.close()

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

		if handleRequest(writer, &req, sample) {
			return
		}
	}
}

// handleRequest dispatches one request and reports whether the daemon should
// stop serving.
func handleRequest(writer io.Writer, req *RPCRequest, sample *sampler) bool {
	switch req.Method {
	case "m3tal.init":
		handleInit(writer, req, sample)
	case "m3tal.collect":
		handleCollect(writer, req, sample)
	case "m3tal.action":
		handleAction(writer, req, sample)
	case "m3tal.shutdown":
		handleShutdown(writer, req, sample)
		return true
	default:
		sendError(writer, req.ID, -32601, fmt.Sprintf("Method not found: %s", req.Method))
	}
	return false
}

func handleInit(writer io.Writer, req *RPCRequest, sample *sampler) {
	result := map[string]interface{}{
		"name":         PluginName,
		"version":      PluginVersion,
		"process_name": CanonicalProcessName,
		"status":       "ok",
		"capabilities": []string{"collector", "settings", "ui_view", "ui_widget"},
	}
	if values, err := settingsFromInitParams(req.Params); err != nil {
		result["status"] = "degraded"
		result["settings_error"] = err.Error()
	} else if values != nil {
		settings, applyErr := validateHbaSettings(currentHbaSettings(), values)
		if applyErr != nil {
			result["status"] = "degraded"
			result["settings_error"] = applyErr.Error()
		} else {
			storeHbaSettings(settings)
			sample.resetInterval()
		}
	}
	sendResult(writer, req.ID, result)
}

// hbaMetric builds one collector metric in the shape Core expects.
func hbaMetric(name string, value interface{}, unit string) map[string]interface{} {
	return map[string]interface{}{
		"name":     name,
		"value":    value,
		"unit":     unit,
		"category": "hba",
		"status":   "ok",
	}
}

func handleCollect(writer io.Writer, req *RPCRequest, sample *sampler) {
	settings := currentHbaSettings()
	payload := hbaSettingsPayload(settings)

	lastSample := sample.lastSample()
	var lastSampleUnix float64
	if !lastSample.IsZero() {
		lastSampleUnix = float64(lastSample.Unix())
	}

	sendResult(writer, req.ID, map[string]interface{}{
		"status":    "ok",
		"timestamp": time.Now().Unix(),
		"healthy":   true,
		"metrics": []map[string]interface{}{
			hbaMetric("hba_sample_interval_seconds", payload["sample_interval_seconds"], "seconds"),
			hbaMetric("hba_retention_days", float64(settings.RetentionDays), "days"),
			hbaMetric("hba_last_sample_timestamp", lastSampleUnix, "unix"),
		},
		"tables": []map[string]interface{}{
			{
				"id":      "hba_controllers",
				"title":   "HBA Controllers",
				"headers": []string{"Controller", "Model", "Driver", "Firmware", "PHYs", "Drives", "Status"},
				"rows":    [][]string{},
			},
			{
				"id":      "hba_links",
				"title":   "SAS/SATA Links",
				"headers": []string{"Controller", "PHY", "State", "Negotiated Speed", "Attached Device"},
				"rows":    [][]string{},
			},
			{
				"id":      "hba_drives",
				"title":   "Attached Drives",
				"headers": []string{"Device", "Model", "Serial", "Protocol", "Health", "Temperature"},
				"rows":    [][]string{},
			},
		},
		"telemetry": payload,
		"message":   "HBA topology discovery lands in HBA-02; this collector reports sampling configuration only.",
	})
}

func handleAction(writer io.Writer, req *RPCRequest, sample *sampler) {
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
			"settings": hbaSettingsPayload(currentHbaSettings()),
		})
	case "set_settings":
		values := params.Args
		if values == nil {
			values = params.Config
		}
		if nested, ok := values["config"].(map[string]interface{}); ok {
			values = nested
		}
		settings, err := validateHbaSettings(currentHbaSettings(), values)
		if err != nil {
			sendResult(writer, req.ID, map[string]interface{}{"success": false, "error": err.Error()})
			return
		}
		if err := saveHbaSettings(settings); err != nil {
			message := "failed to persist settings: " + err.Error()
			sendResult(writer, req.ID, map[string]interface{}{"success": false, "error": message})
			return
		}
		storeHbaSettings(settings)
		sample.resetInterval()
		sendResult(writer, req.ID, map[string]interface{}{
			"success":  true,
			"settings": hbaSettingsPayload(settings),
		})
	default:
		sendResult(writer, req.ID, map[string]interface{}{
			"success": false,
			"error":   fmt.Sprintf("unsupported action: %s", params.ActionID),
		})
	}
}

func handleShutdown(writer io.Writer, req *RPCRequest, sample *sampler) {
	sample.close()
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
	writeResponse(writer, resp)
}

// writeResponse writes a single JSON-RPC response line to the client.
func writeResponse(writer io.Writer, resp RPCResponse) {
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
	writeResponse(writer, resp)
}
