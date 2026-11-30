package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLaunchTemplateActionRejectsTraversal exercises the RPC action the UI
// calls, so a stack_name containing ".." cannot create or replace files outside
// the configured compose directory.
func TestLaunchTemplateActionRejectsTraversal(t *testing.T) {
	SetComposeMockMode(false)
	origDir := getBaseComposeDir()
	composeDir := filepath.Join(t.TempDir(), "compose")
	if err := SetPluginSettings(map[string]interface{}{"compose_dir": composeDir}); err != nil {
		t.Fatalf("SetPluginSettings failed: %v", err)
	}
	defer func() { _ = SetPluginSettings(map[string]interface{}{"compose_dir": origDir}) }()

	outside := filepath.Join(filepath.Dir(composeDir), "other-project")
	params, err := json.Marshal(map[string]interface{}{
		"action_id":   "launch_template",
		"template_id": "plex",
		"stack_name":  "../other-project",
	})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}

	output := captureStdout(t, func() {
		handleRequest(&RPCRequest{JSONRPC: "2.0", ID: 1, Method: "m3tal.action", Params: params})
	})

	var response struct {
		Result struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(output)), &response); err != nil {
		t.Fatalf("invalid action response %q: %v", output, err)
	}
	if response.Result.Success {
		t.Fatalf("launch_template accepted a traversing stack name: %s", output)
	}
	if !strings.Contains(response.Result.Error, "invalid stack name") {
		t.Fatalf("unexpected error for traversing stack name: %q", response.Result.Error)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Fatalf("launch_template created %s outside the compose directory", outside)
	}
}

func captureStdout(t *testing.T, run func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create pipe: %v", err)
	}
	original := os.Stdout
	os.Stdout = writer
	defer func() { os.Stdout = original }()

	run()

	if err := writer.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read captured stdout: %v", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("close pipe reader: %v", err)
	}
	return string(data)
}
