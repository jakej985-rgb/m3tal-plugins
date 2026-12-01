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

// TestLaunchTemplateRejectsSymlinkedStackDir covers a pre-existing
// compose_dir/<name> entry that is a symlink: the lexical path check passes,
// so the writer must refuse rather than follow the link out of the root.
func TestLaunchTemplateRejectsSymlinkedStackDir(t *testing.T) {
	SetComposeMockMode(false)
	origDir := getBaseComposeDir()
	base := t.TempDir()
	composeDir := filepath.Join(base, "compose")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(composeDir, 0o755); err != nil {
		t.Fatalf("create compose dir: %v", err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("create outside dir: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(composeDir, "plex")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := SetPluginSettings(map[string]interface{}{"compose_dir": composeDir}); err != nil {
		t.Fatalf("SetPluginSettings failed: %v", err)
	}
	defer func() { _ = SetPluginSettings(map[string]interface{}{"compose_dir": origDir}) }()

	if _, err := LaunchTemplate("plex", "plex"); err == nil {
		t.Fatal("LaunchTemplate followed a symlinked stack directory")
	}
	if _, err := os.Lstat(filepath.Join(outside, "compose.yaml")); !os.IsNotExist(err) {
		t.Fatalf("LaunchTemplate wrote outside the compose directory (stat err=%v)", err)
	}
}

// TestSaveStackRejectsSymlinkedStackDir covers the same redirection through a
// symlinked stack folder when a new stack is saved.
func TestSaveStackRejectsSymlinkedStackDir(t *testing.T) {
	SetComposeMockMode(false)
	origDir := getBaseComposeDir()
	base := t.TempDir()
	composeDir := filepath.Join(base, "compose")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(composeDir, 0o755); err != nil {
		t.Fatalf("create compose dir: %v", err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatalf("create outside dir: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(composeDir, "evil")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := SetPluginSettings(map[string]interface{}{"compose_dir": composeDir}); err != nil {
		t.Fatalf("SetPluginSettings failed: %v", err)
	}
	defer func() { _ = SetPluginSettings(map[string]interface{}{"compose_dir": origDir}) }()

	if _, err := SaveStack("evil", "services:\n  app:\n    image: nginx:alpine\n"); err == nil {
		t.Fatal("SaveStack followed a symlinked stack directory")
	}
	if _, err := os.Lstat(filepath.Join(outside, "compose.yaml")); !os.IsNotExist(err) {
		t.Fatalf("SaveStack wrote outside the compose directory (stat err=%v)", err)
	}
}

// TestDockerActionRejectsUndecodableParams covers a request whose typed params
// cannot be decoded: it must fail with -32602 instead of dispatching a partially
// decoded action.
func TestDockerActionRejectsUndecodableParams(t *testing.T) {
	output := captureStdout(t, func() {
		handleRequest(&RPCRequest{
			JSONRPC: "2.0",
			ID:      1,
			Method:  "m3tal.action",
			Params:  json.RawMessage(`{"action_id":"start_container","target":123}`),
		})
	})

	var response RPCResponse
	if err := json.Unmarshal([]byte(strings.TrimSpace(output)), &response); err != nil {
		t.Fatalf("invalid action response %q: %v", output, err)
	}
	if response.Error == nil || response.Error.Code != -32602 {
		t.Fatalf("undecodable action parameters did not return -32602: %s", output)
	}
}

// TestLaunchTemplateCreatesFirstStackUnderSymlinkedParent covers the compose
// root itself not existing yet: resolving the root after creating the stack
// directory must not reject the legitimate first stack.
func TestLaunchTemplateCreatesFirstStackUnderSymlinkedParent(t *testing.T) {
	SetComposeMockMode(false)
	origDir := getBaseComposeDir()
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "docker")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	composeDir := filepath.Join(link, "compose")
	if err := SetPluginSettings(map[string]interface{}{"compose_dir": composeDir}); err != nil {
		t.Fatalf("SetPluginSettings failed: %v", err)
	}
	defer func() { _ = SetPluginSettings(map[string]interface{}{"compose_dir": origDir}) }()

	got, err := LaunchTemplate("plex", "plex")
	if err != nil {
		t.Fatalf("first template launch under a symlinked parent failed: %v", err)
	}
	want := canonicalPath(filepath.Join(target, "compose", "plex", "compose.yaml"))
	if canonicalPath(got) != want {
		t.Fatalf("launch path mismatch: got %q, want %q", got, want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("template stack was not created: %v", err)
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
