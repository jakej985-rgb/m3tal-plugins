package terminal

import (
	"bytes"
	"context"
	"io"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
)

type fakePTYStream struct {
	mu      sync.Mutex
	inBuf   bytes.Buffer
	outCh   chan []byte
	closed  bool
	cols    uint16
	rows    uint16
	lastSig syscall.Signal
}

func newFakePTYStream() *fakePTYStream {
	return &fakePTYStream{outCh: make(chan []byte, 16)}
}

func (f *fakePTYStream) Read(p []byte) (int, error) {
	chunk, ok := <-f.outCh
	if !ok {
		return 0, io.EOF
	}
	n := copy(p, chunk)
	return n, nil
}

func (f *fakePTYStream) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inBuf.Write(p)
	// Echo back for test verification.
	cp := make([]byte, len(p))
	copy(cp, p)
	select {
	case f.outCh <- cp:
	default:
	}
	return len(p), nil
}

func (f *fakePTYStream) Resize(cols, rows uint16) error {
	f.mu.Lock()
	f.cols, f.rows = cols, rows
	f.mu.Unlock()
	return nil
}

func (f *fakePTYStream) Signal(sig syscall.Signal) error {
	f.mu.Lock()
	f.lastSig = sig
	f.mu.Unlock()
	return nil
}

func (f *fakePTYStream) Wait() (int, error) { return 0, nil }

func (f *fakePTYStream) Close() error {
	f.mu.Lock()
	if !f.closed {
		f.closed = true
		close(f.outCh)
	}
	f.mu.Unlock()
	return nil
}

type fakeBackend struct{}

func (b *fakeBackend) Name() string { return "native" }
func (b *fakeBackend) Probe(_ context.Context) execution.BackendStatus {
	return execution.BackendStatus{Name: "native", Available: true, Enabled: true}
}
func (b *fakeBackend) CreateSession(_ context.Context, cfg execution.SessionConfig) (*execution.ExecutionHandle, error) {
	return &execution.ExecutionHandle{SessionID: cfg.SessionID, Backend: "native", Target: "fake", Stream: newFakePTYStream()}, nil
}
func (b *fakeBackend) StartSession(_ context.Context, h *execution.ExecutionHandle) (execution.PTYStream, error) {
	return h.Stream, nil
}
func (b *fakeBackend) ResizeSession(_ context.Context, h *execution.ExecutionHandle, cols, rows uint16) error {
	return h.Stream.Resize(cols, rows)
}
func (b *fakeBackend) SignalSession(_ context.Context, h *execution.ExecutionHandle, sig syscall.Signal) error {
	return h.Stream.Signal(sig)
}
func (b *fakeBackend) StopSession(_ context.Context, h *execution.ExecutionHandle) error {
	return h.Stream.Close()
}

func TestRingBufferBounded(t *testing.T) {
	rb := NewRingBuffer(8)
	rb.Write([]byte("hello"))
	rb.Write([]byte("world!"))
	got := string(rb.Snapshot())
	if got != "loworld!" {
		t.Fatalf("expected 'loworld!', got %q", got)
	}
}

func TestSessionManagerLimitsOwnershipAndExpiry(t *testing.T) {
	router := execution.NewExecutionRouter()
	router.Register(&fakeBackend{})
	cfg := config.Default()
	cfg.MaxConcurrentSessions = 2

	sm := NewSessionManager(router, func() config.Config { return cfg }, security.NewAuditLogger(nil))
	defer sm.ShutdownAll()

	alice := security.Principal{Subject: "alice", Role: security.RoleAdmin}
	bob := security.Principal{Subject: "bob", Role: security.RoleAdmin}

	s1, err := sm.CreateSession(context.Background(), alice, CreateRequest{Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sm.CreateSession(context.Background(), alice, CreateRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.CreateSession(context.Background(), alice, CreateRequest{}); err == nil {
		t.Fatal("expected 3rd concurrent session to be rejected")
	}

	// Ownership isolation
	if _, err := sm.GetAuthorized(s1.ID, bob); err == nil {
		t.Fatal("expected cross-user session access to be rejected")
	}

	// Reconcile expiry
	sm.Reconcile(time.Now().UTC().Add(3 * time.Hour))
	if s1.IsActive() {
		t.Fatal("expected session to expire on reconcile")
	}
}
