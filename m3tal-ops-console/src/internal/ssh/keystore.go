package ssh

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	gossh "golang.org/x/crypto/ssh"
)

var (
	ErrKeyNotFound = errors.New("SSH key not found")
	ErrKeyRevoked  = errors.New("SSH key has been revoked")
)

// KeyMetadata is the sanitized key record safe for UI/API responses (never contains private key bytes).
type KeyMetadata struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Algorithm   string     `json:"algorithm"`
	Fingerprint string     `json:"fingerprint"`
	PublicKey   string     `json:"public_key"`
	CreatedAt   time.Time  `json:"created_at"`
	RotatedAt   *time.Time `json:"rotated_at,omitempty"`
	Revoked     bool       `json:"revoked"`
}

type storedKeyRecord struct {
	Meta              KeyMetadata `json:"meta"`
	EncryptedPrivPEM  string      `json:"encrypted_priv_pem"`
}

type keystoreDisk struct {
	Version int               `json:"version"`
	Keys    []storedKeyRecord `json:"keys"`
}

// KeyStore manages Ed25519/imported SSH private keys encrypted at rest with AES-256-GCM.
type KeyStore struct {
	mu      sync.Mutex
	path    string
	aesKey  []byte
	records map[string]storedKeyRecord
}

// NewKeyStore opens or initializes an AES-256-GCM encrypted keystore inside stateDir.
func NewKeyStore(path string, masterKey []byte) (*KeyStore, error) {
	if len(masterKey) != 32 {
		return nil, errors.New("masterKey must be 32 bytes for AES-256-GCM")
	}
	ks := &KeyStore{
		path:    path,
		aesKey:  append([]byte(nil), masterKey...),
		records: make(map[string]storedKeyRecord),
	}
	if err := ks.load(); err != nil {
		return nil, err
	}
	return ks, nil
}

func (k *KeyStore) load() error {
	data, err := os.ReadFile(k.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var disk keystoreDisk
	if err := json.Unmarshal(data, &disk); err != nil {
		return fmt.Errorf("parse keystore: %w", err)
	}
	for _, r := range disk.Keys {
		k.records[r.Meta.ID] = r
	}
	return nil
}

func (k *KeyStore) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(k.path), 0o700); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(k.path), 0o700); err != nil {
		return err
	}
	disk := keystoreDisk{Version: 1}
	for _, r := range k.records {
		disk.Keys = append(disk.Keys, r)
	}
	raw, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}
	tmp := k.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, k.path)
}

// GenerateEd25519 generates a new Ed25519 keypair, encrypts the private key, and returns sanitized metadata.
func (k *KeyStore) GenerateEd25519(name string) (KeyMetadata, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return KeyMetadata{}, err
	}
	sshPub, err := gossh.NewPublicKey(pub)
	if err != nil {
		return KeyMetadata{}, err
	}
	pemBlock, err := gossh.MarshalPrivateKey(priv, "m3tal-ops-console")
	if err != nil {
		return KeyMetadata{}, err
	}
	privBytes := pem.EncodeToMemory(pemBlock)
	defer zeroBytes(privBytes)

	enc, err := k.encrypt(privBytes)
	if err != nil {
		return KeyMetadata{}, err
	}

	var idBytes [6]byte
	_, _ = rand.Read(idBytes[:])
	meta := KeyMetadata{
		ID:          "key_" + hex.EncodeToString(idBytes[:]),
		Name:        name,
		Algorithm:   sshPub.Type(),
		Fingerprint: gossh.FingerprintSHA256(sshPub),
		PublicKey:   string(gossh.MarshalAuthorizedKey(sshPub)),
		CreatedAt:   time.Now().UTC(),
	}

	k.mu.Lock()
	defer k.mu.Unlock()
	k.records[meta.ID] = storedKeyRecord{Meta: meta, EncryptedPrivPEM: enc}
	if err := k.saveLocked(); err != nil {
		return KeyMetadata{}, err
	}
	return meta, nil
}

// ImportPrivateKey parses, decrypts (if passphrase provided), re-encrypts at rest, and stores a private key.
func (k *KeyStore) ImportPrivateKey(name string, privatePEM []byte, passphrase string) (KeyMetadata, error) {
	var signer gossh.Signer
	var err error
	if passphrase != "" {
		signer, err = gossh.ParsePrivateKeyWithPassphrase(privatePEM, []byte(passphrase))
	} else {
		signer, err = gossh.ParsePrivateKey(privatePEM)
	}
	if err != nil {
		return KeyMetadata{}, fmt.Errorf("invalid SSH private key: %w", err)
	}

	// If imported key had a passphrase, keep original raw bytes only if unencrypted, else store decrypted OpenSSH key encrypted under AES-GCM.
	plainBytes := privatePEM
	if passphrase != "" {
		rawKey, rerr := gossh.ParseRawPrivateKeyWithPassphrase(privatePEM, []byte(passphrase))
		if rerr == nil {
			if block, merr := gossh.MarshalPrivateKey(rawKey, "m3tal-ops-console"); merr == nil {
				plainBytes = pem.EncodeToMemory(block)
				defer zeroBytes(plainBytes)
			}
		}
	}

	enc, err := k.encrypt(plainBytes)
	if err != nil {
		return KeyMetadata{}, err
	}

	var idBytes [6]byte
	_, _ = rand.Read(idBytes[:])
	pub := signer.PublicKey()
	meta := KeyMetadata{
		ID:          "key_" + hex.EncodeToString(idBytes[:]),
		Name:        name,
		Algorithm:   pub.Type(),
		Fingerprint: gossh.FingerprintSHA256(pub),
		PublicKey:   string(gossh.MarshalAuthorizedKey(pub)),
		CreatedAt:   time.Now().UTC(),
	}

	k.mu.Lock()
	defer k.mu.Unlock()
	k.records[meta.ID] = storedKeyRecord{Meta: meta, EncryptedPrivPEM: enc}
	if err := k.saveLocked(); err != nil {
		return KeyMetadata{}, err
	}
	return meta, nil
}

// RotateKey replaces keyID with a fresh Ed25519 keypair while keeping its ID.
func (k *KeyStore) RotateKey(keyID string) (KeyMetadata, error) {
	k.mu.Lock()
	rec, ok := k.records[keyID]
	k.mu.Unlock()
	if !ok {
		return KeyMetadata{}, ErrKeyNotFound
	}
	if rec.Meta.Revoked {
		return KeyMetadata{}, ErrKeyRevoked
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return KeyMetadata{}, err
	}
	sshPub, err := gossh.NewPublicKey(pub)
	if err != nil {
		return KeyMetadata{}, err
	}
	pemBlock, err := gossh.MarshalPrivateKey(priv, "m3tal-ops-console")
	if err != nil {
		return KeyMetadata{}, err
	}
	privBytes := pem.EncodeToMemory(pemBlock)
	defer zeroBytes(privBytes)

	enc, err := k.encrypt(privBytes)
	if err != nil {
		return KeyMetadata{}, err
	}
	now := time.Now().UTC()

	k.mu.Lock()
	defer k.mu.Unlock()
	rec.Meta.Algorithm = sshPub.Type()
	rec.Meta.Fingerprint = gossh.FingerprintSHA256(sshPub)
	rec.Meta.PublicKey = string(gossh.MarshalAuthorizedKey(sshPub))
	rec.Meta.RotatedAt = &now
	rec.EncryptedPrivPEM = enc
	k.records[keyID] = rec
	if err := k.saveLocked(); err != nil {
		return KeyMetadata{}, err
	}
	return rec.Meta, nil
}

// RevokeKey marks a key revoked and wipes its encrypted private material.
func (k *KeyStore) RevokeKey(keyID string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	rec, ok := k.records[keyID]
	if !ok {
		return ErrKeyNotFound
	}
	rec.Meta.Revoked = true
	rec.EncryptedPrivPEM = ""
	k.records[keyID] = rec
	return k.saveLocked()
}

// List returns sanitized metadata for all stored keys.
func (k *KeyStore) List() []KeyMetadata {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := make([]KeyMetadata, 0, len(k.records))
	for _, r := range k.records {
		out = append(out, r.Meta)
	}
	return out
}

// Signer decrypts the private key in-memory solely for initiating an SSH handshake.
func (k *KeyStore) Signer(keyID string) (gossh.Signer, error) {
	k.mu.Lock()
	rec, ok := k.records[keyID]
	k.mu.Unlock()
	if !ok {
		return nil, ErrKeyNotFound
	}
	if rec.Meta.Revoked || rec.EncryptedPrivPEM == "" {
		return nil, ErrKeyRevoked
	}
	plain, err := k.decrypt(rec.EncryptedPrivPEM)
	if err != nil {
		return nil, err
	}
	defer zeroBytes(plain)
	return gossh.ParsePrivateKey(plain)
}

func (k *KeyStore) encrypt(plain []byte) (string, error) {
	block, err := aes.NewCipher(k.aesKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plain, nil)
	return hex.EncodeToString(sealed), nil
}

func (k *KeyStore) decrypt(cipherHex string) ([]byte, error) {
	raw, err := hex.DecodeString(cipherHex)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k.aesKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, errors.New("corrupt ciphertext")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ct, nil)
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
