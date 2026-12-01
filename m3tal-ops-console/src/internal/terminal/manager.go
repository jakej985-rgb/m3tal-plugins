package terminal

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
)

// CreateRequest describes a new terminal session request.
type CreateRequest struct {
	Title             string
	Backend           string
	Cols              uint16
	Rows              uint16
	WorkspaceIDs      []string
	SSHProfileID      string
	DockerContainerID string
	DockerImage       string
}

// SessionManager supervises terminal session creation, ownership, timeouts, revocation, and shutdown.
type SessionManager struct {
	mu       sync.RWMutex
	sessions map[string]*Session
	router   *execution.ExecutionRouter
	cfgFn    func() config.Config
	audit    *security.AuditLogger
	stopCh   chan struct{}
}

// NewSessionManager creates a SessionManager and starts background timeout reaper.
func NewSessionManager(router *execution.ExecutionRouter, cfgFn func() config.Config, audit *security.AuditLogger) *SessionManager {
	sm := &SessionManager{
		sessions: make(map[string]*Session),
		router:   router,
		cfgFn:    cfgFn,
		audit:    audit,
		stopCh:   make(chan struct{}),
	}
	go sm.reapLoop()
	return sm
}

// CreateSession validates limits/ownership, instantiates the backend session, and starts its PTY pump.
func (m *SessionManager) CreateSession(ctx context.Context, principal security.Principal, req CreateRequest) (*Session, error) {
	cfg := m.cfgFn()

	m.mu.RLock()
	activeForUser := 0
	for _, s := range m.sessions {
		if s.OwnerSubject == principal.Subject && s.IsActive() {
			activeForUser++
		}
	}
	m.mu.RUnlock()

	if activeForUser >= cfg.MaxConcurrentSessions {
		m.logAudit("session.create", principal.Subject, "", "deny", "max concurrent sessions reached", map[string]any{"backend": req.Backend})
		return nil, fmt.Errorf("max concurrent sessions (%d) reached", cfg.MaxConcurrentSessions)
	}

	backend, err := m.router.Resolve(req.Backend, cfg)
	if err != nil {
		m.logAudit("session.create", principal.Subject, "", "deny", err.Error(), map[string]any{"backend": req.Backend})
		return nil, err
	}

	selectedWS, err := selectWorkspaces(req.WorkspaceIDs, cfg.Workspaces)
	if err != nil {
		return nil, err
	}

	cols := req.Cols
	if cols == 0 {
		cols = 80
	}
	rows := req.Rows
	if rows == 0 {
		rows = 24
	}
	sessID := newSessionID()
	title := req.Title
	if title == "" {
		title = fmt.Sprintf("%s (%s)", backend.Name(), sessID[5:11])
	}

	scfg := execution.SessionConfig{
		SessionID:         sessID,
		OwnerSubject:      principal.Subject,
		Backend:           backend.Name(),
		Shell:             cfg.DefaultShell,
		Cols:              cols,
		Rows:              rows,
		NetworkPolicy:     cfg.NetworkPolicy,
		MemoryLimitMB:     cfg.MemoryLimitMB,
		CPUQuotaPercent:   cfg.CPUQuotaPercent,
		MaxPIDs:           cfg.MaxPIDs,
		Workspaces:        selectedWS,
		DockerImage:       req.DockerImage,
		DockerContainerID: req.DockerContainerID,
		SSHProfileID:      req.SSHProfileID,
	}

	handle, err := backend.CreateSession(ctx, scfg)
	if err != nil {
		m.logAudit("session.create", principal.Subject, sessID, "error", err.Error(), map[string]any{"backend": backend.Name()})
		return nil, err
	}
	stream, err := backend.StartSession(ctx, handle)
	if err != nil {
		_ = backend.StopSession(ctx, handle)
		m.logAudit("session.create", principal.Subject, sessID, "error", err.Error(), map[string]any{"backend": backend.Name()})
		return nil, err
	}

	now := time.Now().UTC()
	sess := &Session{
		ID:           sessID,
		Title:        title,
		BackendName:  backend.Name(),
		Target:       handle.Target,
		OwnerSubject: principal.Subject,
		Cols:         cols,
		Rows:         rows,
		CreatedAt:    now,
		LastActiveAt: now,
		ExpiresAt:    now.Add(time.Duration(cfg.MaxDurationMinutes) * time.Minute),
		IdleTimeout:  time.Duration(cfg.IdleTimeoutMinutes) * time.Minute,
		backend:      backend,
		handle:       handle,
		stream:       stream,
		ring:         NewRingBuffer(256 * 1024),
		state:        StateCreated,
		subscribers:  make(map[string]*Subscriber),
	}

	m.mu.Lock()
	m.sessions[sess.ID] = sess
	m.mu.Unlock()

	sess.startPump(func(id string) {
		m.logAudit("session.exit", principal.Subject, id, "allow", "process exited", map[string]any{"backend": backend.Name()})
	})

	m.logAudit("session.create", principal.Subject, sess.ID, "allow", "", map[string]any{"backend": backend.Name(), "target": handle.Target})
	return sess, nil
}

// GetAuthorized retrieves a session only if owned by principal (or principal is admin viewing metadata? No: strict ownership for attach).
func (m *SessionManager) GetAuthorized(sessionID string, principal security.Principal) (*Session, error) {
	m.mu.RLock()
	sess, ok := m.sessions[sessionID]
	m.mu.RUnlock()
	if !ok {
		return nil, errors.New("session not found")
	}
	if sess.OwnerSubject != principal.Subject {
		m.logAudit("session.access", principal.Subject, sessionID, "deny", "ownership mismatch", nil)
		return nil, errors.New("forbidden: session belongs to another user")
	}
	return sess, nil
}

// ListForPrincipal returns summaries for sessions owned by principal (or all for admin listing).
func (m *SessionManager) ListForPrincipal(principal security.Principal) []SessionSummary {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]SessionSummary, 0, len(m.sessions))
	for _, s := range m.sessions {
		if principal.Role == security.RoleAdmin || s.OwnerSubject == principal.Subject {
			out = append(out, s.Summary())
		}
	}
	return out
}

// CloseSession closes an authorized session.
func (m *SessionManager) CloseSession(sessionID string, principal security.Principal) error {
	sess, err := m.GetAuthorized(sessionID, principal)
	if err != nil {
		return err
	}
	sess.Close(StateClosed)
	m.logAudit("session.close", principal.Subject, sessionID, "allow", "", nil)
	return nil
}

// RevokeSubject terminates all sessions belonging to subject.
func (m *SessionManager) RevokeSubject(subject string) {
	m.mu.RLock()
	var targets []*Session
	for _, s := range m.sessions {
		if s.OwnerSubject == subject && s.IsActive() {
			targets = append(targets, s)
		}
	}
	m.mu.RUnlock()

	for _, s := range targets {
		s.Close(StateRevoked)
		m.logAudit("session.revoke", subject, s.ID, "allow", "principal revoked", nil)
	}
}

// ActiveCount returns the number of currently active sessions.
func (m *SessionManager) ActiveCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, s := range m.sessions {
		if s.IsActive() {
			n++
		}
	}
	return n
}

// ShutdownAll deterministically closes all sessions and stops the reaper.
func (m *SessionManager) ShutdownAll() {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}

	m.mu.RLock()
	all := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		all = append(all, s)
	}
	m.mu.RUnlock()

	for _, s := range all {
		s.Close(StateClosed)
	}
}

func (m *SessionManager) reapLoop() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case now := <-ticker.C:
			m.Reconcile(now.UTC())
		}
	}
}

// Reconcile expires timed-out or idle sessions and prunes old closed metadata.
func (m *SessionManager) Reconcile(now time.Time) {
	m.mu.Lock()
	var expire []*Session
	for id, s := range m.sessions {
		if s.IsActive() {
			s.mu.Lock()
			expired := now.After(s.ExpiresAt) || (s.IdleTimeout > 0 && now.Sub(s.LastActiveAt) > s.IdleTimeout)
			s.mu.Unlock()
			if expired {
				expire = append(expire, s)
			}
		} else {
			// Retain closed metadata briefly, prune after 15 minutes.
			s.mu.Lock()
			stale := now.Sub(s.LastActiveAt) > 15*time.Minute
			s.mu.Unlock()
			if stale {
				delete(m.sessions, id)
			}
		}
	}
	m.mu.Unlock()

	for _, s := range expire {
		s.Close(StateExpired)
		m.logAudit("session.expire", s.OwnerSubject, s.ID, "allow", "timeout reached", nil)
	}
}

func (m *SessionManager) logAudit(action, actor, target, outcome, reason string, meta map[string]any) {
	if m.audit == nil {
		return
	}
	m.audit.Log(security.AuditEvent{
		Category: "session",
		Action:   action,
		Actor:    actor,
		Target:   target,
		Outcome:  outcome,
		Reason:   reason,
		Metadata: meta,
	})
}

func selectWorkspaces(ids []string, configured []config.WorkspaceProfile) ([]config.WorkspaceProfile, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	byID := make(map[string]config.WorkspaceProfile, len(configured))
	for _, ws := range configured {
		if ws.Enabled {
			byID[ws.ID] = ws
		}
	}
	selected := make([]config.WorkspaceProfile, 0, len(ids))
	for _, id := range ids {
		ws, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("workspace profile %q not found or disabled", id)
		}
		selected = append(selected, ws)
	}
	return selected, nil
}

