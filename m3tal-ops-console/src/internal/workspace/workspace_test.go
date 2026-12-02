package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
)

func TestContainmentBlocksTraversalAndSymlinkEscape(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "ws")
	outside := filepath.Join(outer, "secret.txt")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("topsecret"), 0o600); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(root, "escape")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatal(err)
	}

	if _, err := ResolveContainedPath(root, "../secret.txt", false); err == nil {
		t.Fatal("expected traversal path to be rejected")
	}
	if _, err := ResolveContainedPath(root, "escape", false); !errors.Is(err, ErrSymlinkEscape) {
		t.Fatalf("expected ErrSymlinkEscape, got %v", err)
	}
}

func TestReadOnlyEnforcementAndBoundedTransfer(t *testing.T) {
	roDir := t.TempDir()
	rwDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(roDir, "readme.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.MaxFileUploadBytes = 16
	cfg.Workspaces = []config.WorkspaceProfile{
		{ID: "ro", Name: "RO", RootPath: roDir, Mode: "ro", Enabled: true},
		{ID: "rw", Name: "RW", RootPath: rwDir, Mode: "rw", Enabled: true},
	}

	svc := NewService(func() config.Config { return cfg }, security.NewAuditLogger(nil))

	if err := svc.WriteFile("alice", "ro", "readme.txt", "mutated"); !errors.Is(err, ErrWorkspaceReadOnly) {
		t.Fatalf("expected ErrWorkspaceReadOnly on RO workspace, got %v", err)
	}
	if err := svc.WriteFile("alice", "rw", "note.txt", "saved!"); err != nil {
		t.Fatalf("expected RW write to succeed, got %v", err)
	}
	got, err := svc.ReadFile("alice", "rw", "note.txt")
	if err != nil || got.Content != "saved!" {
		t.Fatalf("unexpected read back: %+v err=%v", got, err)
	}

	// Exceeding upload byte limit fails and cleans temp state.
	if _, err := svc.SaveUpload(context.Background(), "alice", "rw", "", "big.bin", bytes.NewReader([]byte(strings.Repeat("A", 32)))); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("expected ErrFileTooLarge, got %v", err)
	}
}
