package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"unsafe"
)

const (
	CanonicalProcessName = "m3tal-docker"
	PluginName           = "docker-monitor"
)

// PluginVersion defaults to the manifest version and can be overridden at build time via -ldflags.
var PluginVersion = "0.10.4"

// RPCRequest represents standard JSON-RPC 2.0 request.
type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCResponse represents standard JSON-RPC 2.0 response.
type RPCResponse struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      interface{} `json:"id"`
	Result  interface{} `json:"result,omitempty"`
	Error   *RPCError   `json:"error,omitempty"`
}

// RPCError represents standard JSON-RPC 2.0 error.
type RPCError struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    interface{} `json:"data,omitempty"`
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

	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}

		var req RPCRequest
		if err := json.Unmarshal(line, &req); err != nil {
			sendError(0, -32700, "Parse error: "+err.Error())
			continue
		}

		handleRequest(&req)
	}
}

func handleRequest(req *RPCRequest) {
	switch req.Method {
	case "m3tal.init":
		var initParams struct {
			Config map[string]interface{} `json:"config"`
		}
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &initParams) == nil && len(initParams.Config) > 0 {
			_ = SetPluginSettings(initParams.Config)
		}

		sendResult(req.ID, map[string]interface{}{
			"name":         PluginName,
			"version":      PluginVersion,
			"process_name": CanonicalProcessName,
			"capabilities": []string{
				"collector",
				"actions",
				"ui_view",
				"ui_widget",
				"settings",
			},
			"widgets": []map[string]interface{}{
				{
					"id":    "docker-fleet",
					"title": "Containers",
					"size":  []int{2, 1},
					"type":  "card",
				},
			},
			"tabs": []map[string]interface{}{
				{
					"id":             "docker_containers",
					"title":          "Fleet",
					"category":       "containers",
					"category_title": "Containers",
					"order":          20,
					"shortcut":       "f",
					"description":    "Docker container fleet monitor and lifecycle controls",
				},
				{
					"id":             "compose_editor",
					"title":          "Compose",
					"category":       "containers",
					"category_title": "Containers",
					"order":          25,
					"shortcut":       "c",
					"description":    "Docker Compose visual editor, syntax validator, and stack lifecycle manager",
				},
				{
					"id":             "stacks_templates",
					"title":          "Templates",
					"category":       "containers",
					"category_title": "Containers",
					"order":          30,
					"shortcut":       "t",
					"description":    "Curated database of verified Docker Compose templates and community stacks",
				},
			},
			"settings": []map[string]interface{}{
				{
					"id":          "docker_config",
					"title":       "Docker Host Engine",
					"description": "Docker daemon socket path and monitoring preferences",
					"category":    "containers",
					"fields": []map[string]interface{}{
						{
							"key":         "docker_host",
							"label":       "Docker Host Endpoint",
							"type":        "text",
							"default":     "unix:///var/run/docker.sock",
							"description": "UNIX domain socket or remote HTTP URL for Docker daemon communication",
						},
						{
							"key":         "log_tail",
							"label":       "Default Log Tail Lines",
							"type":        "number",
							"default":     100,
							"description": "Number of log lines to query when inspecting container logs",
						},
						{
							"key":         "show_all",
							"label":       "Show Stopped Containers",
							"type":        "boolean",
							"default":     true,
							"description": "Include exited, created, and paused containers in fleet listings",
						},
					},
				},
				{
					"id":          "compose_settings",
					"title":       "Compose Projects",
					"description": "Project discovery and new stack storage settings",
					"category":    "containers",
					"fields": []map[string]interface{}{
						{
							"key":         "compose_dir",
							"label":       "Search folder",
							"type":        "text",
							"default":     "~/docker",
							"description": "Recursively search for Compose projects in this folder.",
						},
						{
							"key":         "new_stack_layout",
							"label":       "New stack layout",
							"type":        "select",
							"default":     "per_stack_folder",
							"options":     []string{"per_stack_folder", "flat"},
							"description": "Choose how new stack files are arranged under the search folder.",
						},
						{
							"key":         "backup_on_save",
							"label":       "Back up before saving",
							"type":        "boolean",
							"default":     true,
							"description": "Keep a .bak copy when replacing an existing Compose file.",
						},
					},
				},
			},
			"actions": []map[string]interface{}{
				{"id": "start_container", "label": "Start Container", "description": "Start a stopped Docker container", "confirm": false},
				{"id": "stop_container", "label": "Stop Container", "description": "Gracefully stop a running Docker container", "confirm": true},
				{"id": "restart_container", "label": "Restart Container", "description": "Restart a container", "confirm": false},
				{"id": "prune_images", "label": "Prune Images", "description": "Remove unused or dangling Docker images", "confirm": true},
				{"id": "get_logs", "label": "Get Logs", "description": "Fetch container logs", "confirm": false},
				{"id": "inspect_container", "label": "Inspect Container", "description": "Inspect detailed container configuration, mounts, networks, and environment", "confirm": false},
				{"id": "compose_up", "label": "Deploy Stack", "description": "Deploy stack in detached mode (docker compose up -d)", "confirm": false},
				{"id": "compose_down", "label": "Stop Stack", "description": "Stop and remove stack containers (docker compose down)", "confirm": true},
				{"id": "compose_restart", "label": "Restart Stack", "description": "Restart stack services (docker compose restart)", "confirm": false},
				{"id": "save_stack", "label": "Save Compose File", "description": "Save YAML content to the stack file", "confirm": false},
				{"id": "validate_yaml", "label": "Validate YAML", "description": "Validate Compose file syntax", "confirm": false},
				{"id": "list_templates", "label": "List Templates", "description": "List curated Compose templates", "confirm": false},
				{"id": "launch_template", "label": "Launch Template", "description": "Create new stack from curated template", "confirm": false},
			},
		})

	case "m3tal.collect":
		containers, _ := GetContainers()
		stacks, _ := ListStacks()
		templates := ListTemplates()

		running := 0
		stopped := 0
		rows := make([][]string, 0, len(containers))
		for _, c := range containers {
			if c.State == "running" || strings.HasPrefix(strings.ToLower(c.Status), "up") {
				running++
			} else {
				stopped++
			}
			rows = append(rows, []string{
				c.ID,
				c.Name,
				c.Image,
				c.Status,
				c.Ports,
				c.State,
				c.CPU,
				c.Memory,
			})
		}

		runningStacks := 0
		stackRows := make([][]string, 0, len(stacks))
		for _, s := range stacks {
			if s.Status == "running" {
				runningStacks++
			}
			stackRows = append(stackRows, []string{
				s.Name,
				s.Path,
				fmt.Sprintf("%d/%d", s.RunningCount, s.ServicesCount),
				s.Status,
				s.UpdatedAt,
			})
		}

		sendResult(req.ID, map[string]interface{}{
			"status": "ok",
			"metrics": []map[string]interface{}{
				{
					"name":     "containers_total",
					"value":    float64(len(containers)),
					"unit":     "containers",
					"category": "docker",
					"status":   "ok",
				},
				{
					"name":     "containers_running",
					"value":    float64(running),
					"unit":     "containers",
					"category": "docker",
					"status":   "ok",
				},
				{
					"name":     "containers_stopped",
					"value":    float64(stopped),
					"unit":     "containers",
					"category": "docker",
					"status":   "ok",
				},
				{
					"name":     "stacks_total",
					"value":    float64(len(stacks)),
					"unit":     "stacks",
					"category": "compose",
					"status":   "ok",
				},
				{
					"name":     "stacks_running",
					"value":    float64(runningStacks),
					"unit":     "stacks",
					"category": "compose",
					"status":   "ok",
				},
				{
					"name":     "templates_available",
					"value":    float64(len(templates)),
					"unit":     "templates",
					"category": "stacks",
					"status":   "ok",
				},
			},
			"tables": []map[string]interface{}{
				{
					"id":      "docker_ps",
					"title":   "🐳 Docker Containers",
					"headers": []string{"ID", "Name", "Image", "Status", "Ports", "State", "CPU", "Memory"},
					"rows":    rows,
				},
				{
					"id":      "compose_stacks",
					"title":   "📦 Compose Stacks",
					"headers": []string{"Name", "Path", "Services Running", "Status", "Updated"},
					"rows":    stackRows,
				},
			},
		})

	case "m3tal.action":
		var params struct {
			ActionID   string                 `json:"action_id"`
			Target     string                 `json:"target"`
			Stack      string                 `json:"stack"`
			Path       string                 `json:"path"`
			Content    string                 `json:"content"`
			TemplateID string                 `json:"template_id"`
			StackName  string                 `json:"stack_name"`
			Args       map[string]interface{} `json:"args"`
		}
		if len(req.Params) > 0 {
			// Reject the whole request on a decode error: partially decoded values
			// must never be dispatched as an action.
			if err := json.Unmarshal(req.Params, &params); err != nil {
				sendError(req.ID, -32602, "Invalid action parameters: "+err.Error())
				return
			}
		}

		targetStack := params.Stack
		if targetStack == "" {
			targetStack = params.Path
		}
		if targetStack == "" {
			targetStack = params.Target
		}

		switch params.ActionID {
		// Docker Container Actions
		case "start_container":
			if err := StartContainer(params.Target); err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "message": "Failed to start container", "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "message": fmt.Sprintf("Container %s started successfully", params.Target)})
			}

		case "stop_container":
			if err := StopContainer(params.Target); err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "message": "Failed to stop container", "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "message": fmt.Sprintf("Container %s stopped successfully", params.Target)})
			}

		case "restart_container":
			if err := RestartContainer(params.Target); err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "message": "Failed to restart container", "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "message": fmt.Sprintf("Container %s restarted successfully", params.Target)})
			}

		case "prune_images":
			msg, err := PruneImages()
			if err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "message": "Failed to prune images", "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "message": msg})
			}

		case "get_logs":
			tail := 50
			if params.Args != nil {
				if t, ok := params.Args["tail"].(float64); ok {
					tail = int(t)
				}
			}
			logs, err := GetLogs(params.Target, tail)
			if err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "message": "Failed to read logs", "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "message": "Logs retrieved", "logs": logs})
			}

		case "inspect_container":
			info, err := InspectContainer(params.Target)
			if err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "message": "Failed to inspect container", "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "message": "Container inspected", "data": info})
			}

		// Compose Actions
		case "compose_up":
			msg, err := ComposeUp(targetStack)
			if err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "message": "Deploy failed", "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "message": msg})
			}

		case "compose_down":
			msg, err := ComposeDown(targetStack)
			if err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "message": "Stop failed", "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "message": msg})
			}

		case "compose_restart":
			msg, err := ComposeRestart(targetStack)
			if err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "message": "Restart failed", "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "message": msg})
			}

		case "save_stack":
			savedPath, err := SaveStack(targetStack, params.Content)
			if err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "message": "Save failed", "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{
					"success": true,
					"message": "Stack saved successfully",
					"path":    savedPath,
					"id":      stackIDForSave(targetStack, savedPath),
				})
			}

		case "validate_yaml":
			valid, msg, err := ValidateStackContent(targetStack, params.Content)
			errs := []string{}
			if err != nil {
				errs = append(errs, err.Error())
			} else if msg != "" {
				errs = append(errs, msg)
			}
			sendResult(req.ID, map[string]interface{}{
				"valid":  valid,
				"errors": errs,
			})

		case "get_stack_logs":
			logs, err := ComposeLogs(targetStack, 100)
			if err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "message": "Failed to read stack logs", "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "logs": logs})
			}

		case "list_stacks", "discover_stacks":
			stacks, err := ListStacks()
			if err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "stacks": stacks})
			}

		// Stacks Template Actions
		case "list_templates":
			templates := ListTemplates()
			sendResult(req.ID, map[string]interface{}{"success": true, "templates": templates})

		case "get_template":
			tmpl, err := GetTemplate(params.TemplateID)
			if err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "template": tmpl})
			}

		case "launch_template":
			path, err := LaunchTemplate(params.TemplateID, params.StackName)
			if err != nil {
				sendResult(req.ID, map[string]interface{}{"success": false, "error": err.Error()})
			} else {
				sendResult(req.ID, map[string]interface{}{"success": true, "message": "Template instantiated into stack", "path": path})
			}

		case "set_settings":
			settings := params.Args
			if nested, ok := params.Args["config"].(map[string]interface{}); ok {
				settings = nested
			}
			if err := SetPluginSettings(settings); err != nil {
				sendResult(req.ID, map[string]interface{}{
					"success": false,
					"message": "Failed to update settings",
					"error":   err.Error(),
				})
			} else {
				sendResult(req.ID, map[string]interface{}{
					"success": true,
					"message": "Settings updated successfully",
				})
			}

		default:
			sendResult(req.ID, map[string]interface{}{
				"success": false,
				"message": "Unknown action: " + params.ActionID,
			})
		}

	case "m3tal.shutdown":
		sendResult(req.ID, map[string]interface{}{
			"status": "terminating",
		})
		os.Exit(0)

	default:
		sendError(req.ID, -32601, "Method not found: "+req.Method)
	}
}

func sendResult(id interface{}, result interface{}) {
	resBytes, _ := json.Marshal(result)
	resp := RPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  json.RawMessage(resBytes),
	}
	data, _ := json.Marshal(resp)
	fmt.Println(string(data))
}

func sendError(id interface{}, code int, message string) {
	resp := RPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &RPCError{
			Code:    code,
			Message: message,
		},
	}
	data, _ := json.Marshal(resp)
	fmt.Println(string(data))
}
