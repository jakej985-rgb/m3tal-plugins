package opsconsole

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIFlagsVersionValidateAndStdioOnly(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("M3TAL_OPS_STATE_DIR", stateDir)
	cfgPath := filepath.Join(stateDir, "config.json")
	_ = os.WriteFile(cfgPath, []byte(`{"schema_version":1,"listen_addr":"127.0.0.1:0"}`), 0o600)

	var out, errOut bytes.Buffer
	if err := Run([]string{"--version"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("--version failed: %v", err)
	}
	if !strings.Contains(out.String(), "m3tal-ops-console") {
		t.Fatalf("unexpected --version output: %q", out.String())
	}

	out.Reset()
	if err := Run([]string{"--config", cfgPath, "--validate-config"}, strings.NewReader(""), &out, &errOut); err != nil {
		t.Fatalf("--validate-config failed: %v", err)
	}
	if !strings.Contains(out.String(), "config valid") {
		t.Fatalf("unexpected --validate-config output: %q", out.String())
	}

	out.Reset()
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"m3tal.shutdown"}` + "\n")
	if err := Run([]string{"--config", cfgPath, "--stdio-only"}, in, &out, &errOut); err != nil {
		t.Fatalf("--stdio-only failed: %v", err)
	}
	if !strings.Contains(out.String(), `"status":"ok"`) {
		t.Fatalf("unexpected --stdio-only output: %q", out.String())
	}
}
