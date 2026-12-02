package ssh

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Profile defines an explicitly allowlisted SSH host connection profile.
type Profile struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Host      string     `json:"host"`
	Port      int        `json:"port"`
	Username  string     `json:"username"`
	AuthMode  string     `json:"auth_mode"` // "key" or "agent"
	KeyID     string     `json:"key_id,omitempty"`
	Enabled   bool       `json:"enabled"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// ProfileStore manages persisted SSH profiles.
type ProfileStore struct {
	mu       sync.Mutex
	path     string
	profiles map[string]Profile
}

// NewProfileStore loads or creates an SSH profile store.
func NewProfileStore(path string) (*ProfileStore, error) {
	ps := &ProfileStore{
		path:     path,
		profiles: make(map[string]Profile),
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ps, nil
		}
		return nil, err
	}
	var list []Profile
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	for _, p := range list {
		ps.profiles[p.ID] = p
	}
	return ps, nil
}

func (ps *ProfileStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(ps.path), 0o700); err != nil {
		return err
	}
	list := make([]Profile, 0, len(ps.profiles))
	for _, p := range ps.profiles {
		list = append(list, p)
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := ps.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, ps.path)
}

// Upsert validates and persists an SSH profile.
func (ps *ProfileStore) Upsert(p Profile) (Profile, error) {
	p.Host = strings.TrimSpace(p.Host)
	p.Username = strings.TrimSpace(p.Username)
	p.Name = strings.TrimSpace(p.Name)
	if p.Host == "" || strings.ContainsAny(p.Host, " \t\n/@") {
		return Profile{}, errors.New("invalid SSH host")
	}
	if p.Username == "" || strings.ContainsAny(p.Username, " \t\n@:") {
		return Profile{}, errors.New("invalid SSH username")
	}
	if p.Port <= 0 {
		p.Port = 22
	}
	if p.Port > 65535 {
		return Profile{}, errors.New("invalid SSH port")
	}
	if p.AuthMode == "" {
		p.AuthMode = "key"
	}
	if p.AuthMode != "key" && p.AuthMode != "agent" {
		return Profile{}, fmt.Errorf("invalid auth_mode %q", p.AuthMode)
	}
	if p.AuthMode == "key" && p.KeyID == "" {
		return Profile{}, errors.New("key_id is required when auth_mode is 'key'")
	}
	if p.ID == "" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		p.ID = "ssh_" + hex.EncodeToString(b[:])
	}
	if p.Name == "" {
		p.Name = fmt.Sprintf("%s@%s:%d", p.Username, p.Host, p.Port)
	}

	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.profiles[p.ID] = p
	if err := ps.saveLocked(); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// Get retrieves an authorized, non-expired SSH profile.
func (ps *ProfileStore) Get(id string) (Profile, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	p, ok := ps.profiles[id]
	if !ok {
		return Profile{}, errors.New("SSH profile not found")
	}
	if !p.Enabled {
		return Profile{}, errors.New("SSH profile is disabled")
	}
	if p.ExpiresAt != nil && time.Now().UTC().After(*p.ExpiresAt) {
		return Profile{}, errors.New("SSH profile has expired")
	}
	return p, nil
}

// Delete removes an SSH profile.
func (ps *ProfileStore) Delete(id string) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	delete(ps.profiles, id)
	return ps.saveLocked()
}

// List returns all profiles.
func (ps *ProfileStore) List() []Profile {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	out := make([]Profile, 0, len(ps.profiles))
	for _, p := range ps.profiles {
		out = append(out, p)
	}
	return out
}

// HostPort formats host:port cleanly for IPv4, IPv6, and hostnames.
func (p Profile) HostPort() string {
	return net.JoinHostPort(p.Host, fmt.Sprintf("%d", p.Port))
}
