package security

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
)

func TestTicketSingleUseAndQueryRejection(t *testing.T) {
	am := NewAuthManager()
	ticket, _, err := am.IssueTicket("alice", RoleAdmin, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	sessTok, wsNonce, principal, err := am.ExchangeTicket(ticket, time.Hour)
	if err != nil {
		t.Fatalf("expected ticket exchange to succeed: %v", err)
	}
	if principal.Subject != "alice" || sessTok == "" || wsNonce == "" {
		t.Fatalf("unexpected principal/tokens: %+v", principal)
	}
	// Reusing the same ticket must fail.
	if _, _, _, err := am.ExchangeTicket(ticket, time.Hour); err == nil {
		t.Fatal("expected single-use ticket replay to fail")
	}

	// Query-string credentials must be rejected even if valid.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions?token="+sessTok, nil)
	if _, err := am.AuthenticateRequest(req); err == nil {
		t.Fatal("expected query parameter credential to be rejected")
	}

	// Bearer token succeeds.
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	req2.Header.Set("Authorization", "Bearer "+sessTok)
	got, err := am.AuthenticateRequest(req2)
	if err != nil || got.Subject != "alice" {
		t.Fatalf("expected bearer auth to succeed, got %v", err)
	}

	// Single-use WS nonce succeeds once, fails twice.
	wsReq := httptest.NewRequest(http.MethodGet, "/api/v1/ws/terminal", nil)
	wsReq.Header.Set("Sec-WebSocket-Protocol", WSProtocolVersion+", "+WSProtocolPrefix+wsNonce)
	if _, proto, err := am.AuthenticateWebSocket(wsReq); err != nil || proto != WSProtocolVersion {
		t.Fatalf("expected WS nonce auth to succeed, got proto=%q err=%v", proto, err)
	}
	if _, _, err := am.AuthenticateWebSocket(wsReq); err == nil {
		t.Fatal("expected WS nonce replay to fail")
	}
}

func TestRevocationAndOriginChecks(t *testing.T) {
	am := NewAuthManager()
	revoked := false
	am.SetRevocationHook(func(subject string) {
		if subject == "bob" {
			revoked = true
		}
	})
	ticket, _, _ := am.IssueTicket("bob", RoleOperator, time.Minute)
	sessTok, _, _, err := am.ExchangeTicket(ticket, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	am.RevokeSubject("bob")
	if !revoked {
		t.Fatal("expected revocation hook to fire")
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	req.Header.Set("Authorization", "Bearer "+sessTok)
	if _, err := am.AuthenticateRequest(req); err == nil {
		t.Fatal("expected revoked token to fail")
	}

	// Origin checks
	evil := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:7685/api/v1/ws/terminal", nil)
	evil.Host = "192.168.1.50:7685"
	evil.Header.Set("Origin", "https://evil.example.com")
	if CheckOrigin(evil, []string{"https://m3tal.lan"}) {
		t.Fatal("expected cross-origin request to be rejected")
	}
	good := httptest.NewRequest(http.MethodGet, "http://192.168.1.50:7685/api/v1/ws/terminal", nil)
	good.Host = "192.168.1.50:7685"
	good.Header.Set("Origin", "https://m3tal.lan")
	if !CheckOrigin(good, []string{"https://m3tal.lan"}) {
		t.Fatal("expected configured allowed origin to pass")
	}
	crossPort := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7685/api/v1/ws/terminal", nil)
	crossPort.Host = "127.0.0.1:7685"
	crossPort.Header.Set("Origin", "http://localhost:3000")
	if CheckOrigin(crossPort, nil) {
		t.Fatal("expected unconfigured cross-port loopback origin to be rejected")
	}
	if !CheckOrigin(crossPort, []string{"http://localhost:3000"}) {
		t.Fatal("expected explicitly allowlisted cross-port loopback origin to pass")
	}
}

func TestAuditRedactionAndDefaultDenyPolicy(t *testing.T) {
	var buf bytes.Buffer
	al := NewAuditLogger(&buf)
	al.Log(AuditEvent{
		Category: "auth",
		Action:   "login",
		Actor:    "admin",
		Outcome:  "allow",
		Metadata: map[string]any{
			"ticket":     "secret-ticket-123",
			"stdin":      "echo hunter2",
			"backend":    "native",
			"passphrase": "my-password",
		},
	})
	out := buf.String()
	for _, leak := range []string{"secret-ticket-123", "hunter2", "my-password"} {
		if strings.Contains(out, leak) {
			t.Fatalf("audit log leaked sensitive string %q: %s", leak, out)
		}
	}

	cfg := config.Default()
	admin := Principal{Subject: "admin", Role: RoleAdmin, Capabilities: RoleCapabilities(RoleAdmin)}
	if ok, _ := Authorize(admin, CapSSHConnect, cfg); ok {
		t.Fatal("expected SSH to be denied when ssh_enabled is false")
	}
	if ok, _ := Authorize(admin, CapDockerExec, cfg); ok {
		t.Fatal("expected Docker exec to be denied when docker_exec_enabled is false")
	}
	if ok, _ := Authorize(admin, CapTerminalNative, cfg); !ok {
		t.Fatal("expected native terminal to be authorized for admin")
	}
}

func TestRateLimiterPruneWatermark(t *testing.T) {
	rl := NewRateLimiter(5, time.Minute)
	for i := 0; i < 1100; i++ {
		if !rl.Allow(fmt.Sprintf("ip-%d", i)) {
			t.Fatalf("unexpected rate limit on fresh key %d", i)
		}
	}
	rl.mu.Lock()
	threshold := rl.pruneAt
	rl.mu.Unlock()
	if threshold <= 1100 {
		t.Fatalf("expected pruneAt watermark to scale above active bucket count, got %d", threshold)
	}
}
