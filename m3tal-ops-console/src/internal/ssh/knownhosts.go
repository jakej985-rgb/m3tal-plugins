package ssh

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	gossh "golang.org/x/crypto/ssh"
)

var (
	ErrHostKeyUntrusted = errors.New("SSH host key is not pinned in known_hosts")
	ErrHostKeyMismatch  = errors.New("SSH host key CHANGED — connection aborted")
)

// PinnedHostKey records an explicitly approved SSH host key fingerprint.
type PinnedHostKey struct {
	HostPort    string    `json:"host_port"`
	Algorithm   string    `json:"algorithm"`
	Fingerprint string    `json:"fingerprint"`
	PublicKey   string    `json:"public_key"`
	ApprovedBy  string    `json:"approved_by"`
	ApprovedAt  time.Time `json:"approved_at"`
}

// KnownHostsStore enforces strict host-key pinning without silent TOFU or insecure skip-check.
type KnownHostsStore struct {
	mu      sync.Mutex
	path    string
	entries map[string]PinnedHostKey
}

// NewKnownHostsStore loads or creates a pinned known_hosts store.
func NewKnownHostsStore(path string) (*KnownHostsStore, error) {
	s := &KnownHostsStore{
		path:    path,
		entries: make(map[string]PinnedHostKey),
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, err
	}
	var list []PinnedHostKey
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	for _, e := range list {
		s.entries[e.HostPort] = e
	}
	return s, nil
}

func (s *KnownHostsStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	list := make([]PinnedHostKey, 0, len(s.entries))
	for _, e := range s.entries {
		list = append(list, e)
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Approve pins a host key explicitly reviewed by an operator.
func (s *KnownHostsStore) Approve(hostPort, authorizedKey, actor string) (PinnedHostKey, error) {
	pub, _, _, _, err := gossh.ParseAuthorizedKey([]byte(authorizedKey))
	if err != nil {
		return PinnedHostKey{}, fmt.Errorf("invalid SSH public key: %w", err)
	}
	entry := PinnedHostKey{
		HostPort:    hostPort,
		Algorithm:   pub.Type(),
		Fingerprint: gossh.FingerprintSHA256(pub),
		PublicKey:   string(gossh.MarshalAuthorizedKey(pub)),
		ApprovedBy:  actor,
		ApprovedAt:  time.Now().UTC(),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[hostPort] = entry
	if err := s.saveLocked(); err != nil {
		return PinnedHostKey{}, err
	}
	return entry, nil
}

// Remove deletes a pinned host key.
func (s *KnownHostsStore) Remove(hostPort string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, hostPort)
	return s.saveLocked()
}

// List returns all pinned host keys.
func (s *KnownHostsStore) List() []PinnedHostKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PinnedHostKey, 0, len(s.entries))
	for _, e := range s.entries {
		out = append(out, e)
	}
	return out
}

// HostKeyCallback returns a strict gossh.HostKeyCallback verifying pinned fingerprints.
func (s *KnownHostsStore) HostKeyCallback(expectedHostPort string) gossh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key gossh.PublicKey) error {
		fp := gossh.FingerprintSHA256(key)
		s.mu.Lock()
		pinned, ok := s.entries[expectedHostPort]
		s.mu.Unlock()
		if !ok {
			return fmt.Errorf("%w: %s presented %s (%s)", ErrHostKeyUntrusted, expectedHostPort, key.Type(), fp)
		}
		if pinned.Fingerprint != fp || pinned.Algorithm != key.Type() {
			return fmt.Errorf("%w: expected %s got %s", ErrHostKeyMismatch, pinned.Fingerprint, fp)
		}
		return nil
	}
}
