package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	gossh "golang.org/x/crypto/ssh"
)

func TestKeyStoreAESGCMEncryptionRotationRevocation(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "keys.enc.json")
	master := make([]byte, 32)
	_, _ = rand.Read(master)

	ks, err := NewKeyStore(keyPath, master)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := ks.GenerateEd25519("prod-bastion")
	if err != nil {
		t.Fatal(err)
	}

	// Sanitized JSON must never contain private key headers.
	metaJSON, _ := json.Marshal(ks.List())
	if strings.Contains(string(metaJSON), "PRIVATE KEY") {
		t.Fatal("List() leaked private key material")
	}

	// On-disk file must be 0600 and encrypted (no plaintext OPENSSH PRIVATE KEY).
	diskBytes, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diskBytes), "OPENSSH PRIVATE KEY") {
		t.Fatal("keystore stored unencrypted private key on disk")
	}

	if _, err := ks.Signer(meta.ID); err != nil {
		t.Fatalf("expected Signer to decrypt valid key: %v", err)
	}

	rotated, err := ks.RotateKey(meta.ID)
	if err != nil || rotated.Fingerprint == meta.Fingerprint {
		t.Fatalf("expected rotated key fingerprint to change, err=%v", err)
	}

	if err := ks.RevokeKey(meta.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ks.Signer(meta.ID); err == nil {
		t.Fatal("expected revoked key Signer to fail")
	}
}

func TestKnownHostsPinningAndMismatch(t *testing.T) {
	kh, err := NewKnownHostsStore(filepath.Join(t.TempDir(), "known_hosts.json"))
	if err != nil {
		t.Fatal(err)
	}

	pub1, _, _ := ed25519.GenerateKey(rand.Reader)
	sshPub1, _ := gossh.NewPublicKey(pub1)
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)
	sshPub2, _ := gossh.NewPublicKey(pub2)

	cb := kh.HostKeyCallback("10.0.0.5:22")
	// Untrusted host must fail.
	if err := cb("10.0.0.5:22", nil, sshPub1); err == nil {
		t.Fatal("expected untrusted host key to be rejected")
	}

	// Approve host key -> passes.
	if _, err := kh.Approve("10.0.0.5:22", string(gossh.MarshalAuthorizedKey(sshPub1)), "admin"); err != nil {
		t.Fatal(err)
	}
	if err := cb("10.0.0.5:22", nil, sshPub1); err != nil {
		t.Fatalf("expected pinned host key to succeed: %v", err)
	}

	// Changed host key -> must reject!
	if err := cb("10.0.0.5:22", nil, sshPub2); err == nil {
		t.Fatal("expected changed host key to be rejected")
	}
}

func TestSSHBackendDisabledByDefault(t *testing.T) {
	dir := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	ks, _ := NewKeyStore(filepath.Join(dir, "k"), master)
	kh, _ := NewKnownHostsStore(filepath.Join(dir, "kh"))
	ps, _ := NewProfileStore(filepath.Join(dir, "p"))

	cfg := config.Default()
	b := NewSSHTerminalBackend(func() config.Config { return cfg }, ps, ks, kh)
	if st := b.Probe(context.Background()); st.Enabled || st.Available {
		t.Fatalf("expected SSH backend disabled by default, got %+v", st)
	}
	if _, err := b.CreateSession(context.Background(), execution.SessionConfig{SSHProfileID: "any"}); err == nil {
		t.Fatal("expected CreateSession to reject when ssh_enabled=false")
	}
}
