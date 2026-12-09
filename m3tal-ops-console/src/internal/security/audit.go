package security

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// AuditEvent represents a structured, redacted operational security event.
type AuditEvent struct {
	Timestamp string         `json:"timestamp"`
	EventID   string         `json:"event_id"`
	Category  string         `json:"category"` // auth, session, workspace, ssh, docker, config
	Action    string         `json:"action"`
	Actor     string         `json:"actor"`
	SourceIP  string         `json:"source_ip,omitempty"`
	Target    string         `json:"target,omitempty"`
	Outcome   string         `json:"outcome"` // allow, deny, error
	Reason    string         `json:"reason,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

var sensitiveAuditKeys = []string{
	"token", "secret", "password", "passphrase", "private_key",
	"ticket", "cookie", "authorization", "stdin", "stdout", "output", "content",
}

// AuditLogger writes structured audit events without ever recording terminal I/O or secrets.
type AuditLogger struct {
	mu     sync.Mutex
	writer io.Writer
	recent []AuditEvent
	maxMem int
}

// NewAuditLogger creates an AuditLogger writing to w (plus an optional 0600 file).
func NewAuditLogger(w io.Writer) *AuditLogger {
	return &AuditLogger{
		writer: w,
		maxMem: 250,
	}
}

// OpenAuditFile opens or creates a 0600 audit log file inside stateDir.
func OpenAuditFile(stateDir string) (*os.File, error) {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(stateDir, "audit.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}

// Log records an AuditEvent after sanitizing sensitive metadata keys.
func (a *AuditLogger) Log(ev AuditEvent) {
	if a == nil {
		return
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if ev.EventID == "" {
		ev.EventID = newEventID()
	}
	ev.Metadata = sanitizeMetadata(ev.Metadata)

	line, err := json.Marshal(ev)
	if err != nil {
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.writer != nil {
		_, _ = a.writer.Write(append(line, '\n'))
	}
	a.recent = append(a.recent, ev)
	if len(a.recent) > a.maxMem {
		a.recent = a.recent[len(a.recent)-a.maxMem:]
	}
}

// Recent returns the most recent audit events (newest last).
func (a *AuditLogger) Recent(limit int) []AuditEvent {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if limit <= 0 || limit >= len(a.recent) {
		out := make([]AuditEvent, len(a.recent))
		copy(out, a.recent)
		return out
	}
	out := make([]AuditEvent, limit)
	copy(out, a.recent[len(a.recent)-limit:])
	return out
}

func sanitizeMetadata(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		lower := strings.ToLower(k)
		redacted := false
		for _, bad := range sensitiveAuditKeys {
			if strings.Contains(lower, bad) {
				redacted = true
				break
			}
		}
		if redacted {
			out[k] = "[REDACTED]"
		} else {
			out[k] = v
		}
	}
	return out
}

func newEventID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "evt_" + hex.EncodeToString(b[:])
}
