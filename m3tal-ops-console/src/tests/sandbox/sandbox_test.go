package sandbox_test

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution/native"
)

func TestNativeSandboxIsolationAndFailClosed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Fail closed when bwrap is unavailable
	missingBackend := native.NewNativeBackend("/nonexistent/missing-bwrap")
	if st := missingBackend.Probe(ctx); st.Available {
		t.Fatal("expected unavailable when bwrap is missing")
	}
	if _, err := missingBackend.CreateSession(ctx, execution.SessionConfig{SessionID: "fail-closed"}); err == nil {
		t.Fatal("expected CreateSession to fail closed when bwrap is missing")
	}

	// 2. Real Bubblewrap sandbox probe (independent of Docker)
	b := native.NewNativeBackend("")
	st := b.Probe(ctx)
	if !st.Available {
		t.Skipf("bubblewrap/userns not permitted in current environment: %v", st.Errors)
	}

	wsDir := t.TempDir()
	if err := os.WriteFile(wsDir+"/hello.txt", []byte("workspace-ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	scfg := execution.SessionConfig{
		SessionID:       "sbx-test-1",
		Backend:         "native",
		Shell:           "/bin/sh",
		Cols:            80,
		Rows:            24,
		NetworkPolicy:   "none",
		MemoryLimitMB:   256,
		CPUQuotaPercent: 100,
		MaxPIDs:         64,
		Workspaces: []config.WorkspaceProfile{
			{ID: "proj", Name: "Proj", RootPath: wsDir, Mode: "ro", Enabled: true},
		},
	}

	handle, err := b.CreateSession(ctx, scfg)
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	stream, err := b.StartSession(ctx, handle)
	if err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}
	tempDir := handle.TempDir
	defer func() {
		_ = b.StopSession(context.Background(), handle)
		if _, err := os.Stat(tempDir); !os.IsNotExist(err) {
			t.Fatalf("expected sandbox tempDir %s to be cleaned up", tempDir)
		}
	}()

	var out bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 4096)
		for {
			n, rerr := stream.Read(buf)
			if n > 0 {
				out.Write(buf[:n])
			}
			if rerr != nil {
				return
			}
		}
	}()

	// Probe inside sandbox: /etc/shadow denied, docker.sock absent, RO workspace readable, RO write denied, Seccomp filter active.
	cmds := strings.Join([]string{
		"cat /etc/shadow 2>&1 | head -n 1",
		"ls /var/run/docker.sock 2>&1",
		"grep -i '^Seccomp:' /proc/self/status",
		"cat /workspace/proj/hello.txt; echo",
		"touch /workspace/proj/mut.txt 2>&1",
		"echo MARKER_A\"\"MARKER_B",
		"exit",
	}, "\n") + "\n"
	if _, err := stream.Write([]byte(cmds)); err != nil {
		t.Fatalf("write to PTY failed: %v", err)
	}

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for sandbox output; got so far:\n%s", out.String())
	}

	output := out.String()
	if !strings.Contains(output, "MARKER_AMARKER_B") {
		t.Fatalf("sandbox shell did not execute commands cleanly:\n%s", output)
	}
	if !strings.Contains(output, "Seccomp:\t2") && !strings.Contains(output, "Seccomp: 2") {
		t.Fatalf("expected Seccomp filter mode (2) inside sandbox:\n%s", output)
	}
	if strings.Contains(output, "root:*:") || strings.Contains(output, "root:$") {
		t.Fatalf("sandbox leaked host /etc/shadow content:\n%s", output)
	}
	if !strings.Contains(output, "workspace-ok") {
		t.Fatalf("expected RO workspace file to be readable inside sandbox:\n%s", output)
	}
	if _, err := os.Stat(wsDir + "/mut.txt"); !os.IsNotExist(err) {
		t.Fatal("RO workspace mount allowed file creation!")
	}
	if err := b.StopSession(ctx, handle); err != nil {
		t.Fatalf("StopSession failed: %v", err)
	}
}
