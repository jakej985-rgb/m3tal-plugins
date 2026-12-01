package terminal

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"syscall"
	"time"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
)

// SessionState represents the validated lifecycle state of a terminal session.
type SessionState string

const (
	StateCreated  SessionState = "created"
	StateRunning  SessionState = "running"
	StateDetached SessionState = "detached"
	StateClosed   SessionState = "closed"
	StateExpired  SessionState = "expired"
	StateRevoked  SessionState = "revoked"
)

// SessionSummary is the sanitized JSON DTO returned to API/UI clients.
type SessionSummary struct {
	ID           string       `json:"id"`
	Title        string       `json:"title"`
	Backend      string       `json:"backend"`
	Target       string       `json:"target,omitempty"`
	OwnerSubject string       `json:"owner_subject"`
	State        SessionState `json:"state"`
	Cols         uint16       `json:"cols"`
	Rows         uint16       `json:"rows"`
	CreatedAt    time.Time    `json:"created_at"`
	LastActiveAt time.Time    `json:"last_active_at"`
	ExpiresAt    time.Time    `json:"expires_at"`
	ExitCode     *int         `json:"exit_code,omitempty"`
}

// Subscriber receives live PTY output chunks over a bounded non-blocking channel.
type Subscriber struct {
	ID string
	Ch chan []byte
}

// Session wraps an active execution handle, PTY stream, scrollback buffer, and WS subscribers.
type Session struct {
	ID           string
	Title        string
	BackendName  string
	Target       string
	OwnerSubject string
	Cols         uint16
	Rows         uint16
	CreatedAt    time.Time
	LastActiveAt time.Time
	ExpiresAt    time.Time
	IdleTimeout  time.Duration

	backend execution.ExecutionBackend
	handle  *execution.ExecutionHandle
	stream  execution.PTYStream
	ring    *RingBuffer

	mu          sync.Mutex
	state       SessionState
	exitCode    *int
	subscribers map[string]*Subscriber
	closed      bool
	stopOnce    sync.Once
}

func newSessionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "sess_" + hex.EncodeToString(b[:])
}

func (s *Session) Summary() SessionSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SessionSummary{
		ID:           s.ID,
		Title:        s.Title,
		Backend:      s.BackendName,
		Target:       s.Target,
		OwnerSubject: s.OwnerSubject,
		State:        s.state,
		Cols:         s.Cols,
		Rows:         s.Rows,
		CreatedAt:    s.CreatedAt,
		LastActiveAt: s.LastActiveAt,
		ExpiresAt:    s.ExpiresAt,
		ExitCode:     s.exitCode,
	}
}

func (s *Session) IsActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state == StateCreated || s.state == StateRunning || s.state == StateDetached
}

func (s *Session) Touch() {
	s.mu.Lock()
	s.LastActiveAt = time.Now().UTC()
	s.mu.Unlock()
}

func (s *Session) SetTitle(title string) {
	s.mu.Lock()
	s.Title = title
	s.mu.Unlock()
}

// Subscribe attaches a WebSocket consumer and returns historical scrollback plus a live channel.
func (s *Session) Subscribe() (*Subscriber, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || !isAttachableState(s.state) {
		return nil, nil, errors.New("session is closed or expired")
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	sub := &Subscriber{
		ID: hex.EncodeToString(b[:]),
		Ch: make(chan []byte, 128),
	}
	s.subscribers[sub.ID] = sub
	s.state = StateRunning
	s.LastActiveAt = time.Now().UTC()
	return sub, s.ring.Snapshot(), nil
}

// Unsubscribe detaches a WebSocket consumer without killing the PTY session.
func (s *Session) Unsubscribe(subID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub, ok := s.subscribers[subID]; ok {
		delete(s.subscribers, subID)
		close(sub.Ch)
	}
	if !s.closed && len(s.subscribers) == 0 && s.state == StateRunning {
		s.state = StateDetached
	}
}

func isAttachableState(st SessionState) bool {
	return st == StateCreated || st == StateRunning || st == StateDetached
}

// WriteInput forwards user input bytes to the PTY and updates idle activity.
func (s *Session) WriteInput(data []byte) error {
	s.mu.Lock()
	if s.closed || s.stream == nil {
		s.mu.Unlock()
		return errors.New("session stream closed")
	}
	stream := s.stream
	s.LastActiveAt = time.Now().UTC()
	s.mu.Unlock()

	_, err := stream.Write(data)
	return err
}

// Resize updates PTY window dimensions.
func (s *Session) Resize(cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return errors.New("invalid dimensions")
	}
	s.mu.Lock()
	if s.closed || s.handle == nil {
		s.mu.Unlock()
		return errors.New("session closed")
	}
	s.Cols = cols
	s.Rows = rows
	s.LastActiveAt = time.Now().UTC()
	handle := s.handle
	backend := s.backend
	s.mu.Unlock()

	return backend.ResizeSession(context.Background(), handle, cols, rows)
}

// Signal delivers an OS signal to the session process group.
func (s *Session) Signal(sig syscall.Signal) error {
	s.mu.Lock()
	if s.closed || s.handle == nil {
		s.mu.Unlock()
		return errors.New("session closed")
	}
	handle := s.handle
	backend := s.backend
	s.LastActiveAt = time.Now().UTC()
	s.mu.Unlock()

	return backend.SignalSession(context.Background(), handle, sig)
}

// startPump reads PTY stdout continuously, stores in ring buffer, and fans out with backpressure drop-oldest/close protection.
func (s *Session) startPump(onExit func(string)) {
	go func() {
		buf := make([]byte, 8192)
		for {
			n, err := s.stream.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				s.ring.Write(chunk)
				s.Touch()
				s.broadcast(chunk)
			}
			if err != nil {
				if err != io.EOF {
					// PTY closed or process exited.
				}
				break
			}
		}
		code, _ := s.stream.Wait()
		s.mu.Lock()
		s.exitCode = &code
		if !s.closed {
			s.state = StateClosed
		}
		s.mu.Unlock()
		s.Close(StateClosed)
		if onExit != nil {
			onExit(s.ID)
		}
	}()
}

func (s *Session) broadcast(chunk []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sub := range s.subscribers {
		// Non-blocking backpressure: if a slow consumer fills the 128-frame buffer,
		// drop the oldest frame so memory stays strictly bounded and PTY never deadlocks.
		select {
		case sub.Ch <- chunk:
		default:
			select {
			case <-sub.Ch:
			default:
			}
			select {
			case sub.Ch <- chunk:
			default:
			}
		}
	}
}

// Close terminates the backend execution handle and disconnects all subscribers.
func (s *Session) Close(reason SessionState) {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		if reason != "" {
			s.state = reason
		} else if s.state != StateClosed && s.state != StateExpired && s.state != StateRevoked {
			s.state = StateClosed
		}
		for id, sub := range s.subscribers {
			delete(s.subscribers, id)
			close(sub.Ch)
		}
		handle := s.handle
		backend := s.backend
		s.mu.Unlock()

		if backend != nil && handle != nil {
			_ = backend.StopSession(context.Background(), handle)
		}
	})
}
