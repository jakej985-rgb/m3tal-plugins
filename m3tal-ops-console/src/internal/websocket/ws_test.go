package websocket

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	gws "github.com/gorilla/websocket"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/terminal"
)

type echoPTY struct {
	ch     chan []byte
	closed bool
}

func (e *echoPTY) Read(p []byte) (int, error) {
	b, ok := <-e.ch
	if !ok {
		return 0, http.ErrBodyReadAfterClose
	}
	return copy(p, b), nil
}
func (e *echoPTY) Write(p []byte) (int, error) {
	cp := append([]byte(nil), p...)
	e.ch <- cp
	return len(p), nil
}
func (e *echoPTY) Resize(cols, rows uint16) error   { return nil }
func (e *echoPTY) Signal(sig syscall.Signal) error  { return nil }
func (e *echoPTY) Wait() (int, error)               { return 0, nil }
func (e *echoPTY) Close() error {
	if !e.closed {
		e.closed = true
		close(e.ch)
	}
	return nil
}

type echoBackend struct{}

func (b *echoBackend) Name() string { return "native" }
func (b *echoBackend) Probe(_ context.Context) execution.BackendStatus {
	return execution.BackendStatus{Name: "native", Available: true, Enabled: true}
}
func (b *echoBackend) CreateSession(_ context.Context, cfg execution.SessionConfig) (*execution.ExecutionHandle, error) {
	return &execution.ExecutionHandle{SessionID: cfg.SessionID, Backend: "native", Stream: &echoPTY{ch: make(chan []byte, 8)}}, nil
}
func (b *echoBackend) StartSession(_ context.Context, h *execution.ExecutionHandle) (execution.PTYStream, error) {
	return h.Stream, nil
}
func (b *echoBackend) ResizeSession(_ context.Context, h *execution.ExecutionHandle, cols, rows uint16) error {
	return nil
}
func (b *echoBackend) SignalSession(_ context.Context, h *execution.ExecutionHandle, sig syscall.Signal) error {
	return nil
}
func (b *echoBackend) StopSession(_ context.Context, h *execution.ExecutionHandle) error {
	return h.Stream.Close()
}

func TestParseControlFrameRejectsMalformed(t *testing.T) {
	if _, err := ParseControlFrame([]byte(`{"type":"resize","cols":0,"rows":24}`)); err == nil {
		t.Fatal("expected zero cols to be rejected")
	}
	if _, err := ParseControlFrame([]byte(`{"type":"unknown"}`)); err == nil {
		t.Fatal("expected unknown frame type to be rejected")
	}
	if _, err := ParseControlFrame([]byte(`{"version":"v99","type":"heartbeat"}`)); err == nil {
		t.Fatal("expected mismatched version to be rejected")
	}
	if _, err := ParseControlFrame([]byte(`{"type":"signal","signal":"SIGUSR99"}`)); err == nil {
		t.Fatal("expected invalid signal to be rejected")
	}
}

func TestWebSocketAuthStreamAndMalformedRejection(t *testing.T) {
	auth := security.NewAuthManager()
	router := execution.NewExecutionRouter()
	router.Register(&echoBackend{})
	cfg := config.Default()
	sm := terminal.NewSessionManager(router, func() config.Config { return cfg }, security.NewAuditLogger(nil))
	defer sm.ShutdownAll()

	ticket, _, _ := auth.IssueTicket("alice", security.RoleAdmin, time.Minute)
	_, wsNonce, principal, err := auth.ExchangeTicket(ticket, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := sm.CreateSession(context.Background(), principal, terminal.CreateRequest{})
	if err != nil {
		t.Fatal(err)
	}

	wsSrv := NewServer(auth, sm, func() config.Config { return cfg }, security.NewAuditLogger(nil))
	ts := httptest.NewServer(wsSrv)
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "?session_id=" + sess.ID

	// Unauthenticated upgrade must fail.
	if _, resp, err := gws.DefaultDialer.Dial(wsURL, nil); err == nil || (resp != nil && resp.StatusCode != http.StatusUnauthorized) {
		t.Fatalf("expected 401 on unauthenticated WS, got err=%v resp=%v", err, resp)
	}

	// Authenticated via Sec-WebSocket-Protocol single-use nonce.
	dialer := gws.Dialer{Subprotocols: []string{ProtocolVersion, security.WSProtocolPrefix + wsNonce}}
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("WS dial failed: %v", err)
	}
	defer conn.Close()

	// Initial status frame
	_, msg, err := conn.ReadMessage()
	if err != nil || !strings.Contains(string(msg), `"running"`) {
		t.Fatalf("expected running status frame, got %q err=%v", string(msg), err)
	}

	// Send malformed control frame -> server emits error frame instead of crashing.
	if err := conn.WriteMessage(gws.TextMessage, []byte(`{"type":"resize","cols":9999,"rows":10}`)); err != nil {
		t.Fatal(err)
	}
	_, errMsg, err := conn.ReadMessage()
	if err != nil || !strings.Contains(string(errMsg), `"error"`) {
		t.Fatalf("expected error frame for malformed resize, got %q err=%v", string(errMsg), err)
	}

	// Send binary terminal input and receive echo.
	if err := conn.WriteMessage(gws.BinaryMessage, append([]byte{BinaryFrameData}, []byte("ping\n")...)); err != nil {
		t.Fatal(err)
	}
	_, echoMsg, err := conn.ReadMessage()
	if err != nil || len(echoMsg) < 2 || echoMsg[0] != BinaryFrameData || string(echoMsg[1:]) != "ping\n" {
		t.Fatalf("expected echoed binary frame, got %q err=%v", string(echoMsg), err)
	}
}
