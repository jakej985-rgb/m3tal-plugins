package security_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	gws "github.com/gorilla/websocket"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/api"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution/docker"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/health"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/ssh"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/terminal"
	ws "github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/websocket"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/workspace"
)

type stubStream struct {
	ch     chan []byte
	closed bool
}

func (s *stubStream) Read(p []byte) (int, error) {
	b, ok := <-s.ch
	if !ok {
		return 0, io.EOF
	}
	return copy(p, b), nil
}
func (s *stubStream) Write(p []byte) (int, error)          { return len(p), nil }
func (s *stubStream) Resize(_, _ uint16) error             { return nil }
func (s *stubStream) Signal(_ syscall.Signal) error        { return nil }
func (s *stubStream) Wait() (int, error)                   { return 0, nil }
func (s *stubStream) Close() error {
	if !s.closed {
		s.closed = true
		close(s.ch)
	}
	return nil
}

type stubBackend struct{}

func (b *stubBackend) Name() string { return "native" }
func (b *stubBackend) Probe(_ context.Context) execution.BackendStatus {
	return execution.BackendStatus{Name: "native", Available: true, Enabled: true}
}
func (b *stubBackend) CreateSession(_ context.Context, cfg execution.SessionConfig) (*execution.ExecutionHandle, error) {
	return &execution.ExecutionHandle{SessionID: cfg.SessionID, Backend: "native", Stream: &stubStream{ch: make(chan []byte, 4)}}, nil
}
func (b *stubBackend) StartSession(_ context.Context, h *execution.ExecutionHandle) (execution.PTYStream, error) {
	return h.Stream, nil
}
func (b *stubBackend) ResizeSession(_ context.Context, _ *execution.ExecutionHandle, _, _ uint16) error {
	return nil
}
func (b *stubBackend) SignalSession(_ context.Context, _ *execution.ExecutionHandle, _ syscall.Signal) error {
	return nil
}
func (b *stubBackend) StopSession(_ context.Context, h *execution.ExecutionHandle) error {
	return h.Stream.Close()
}

func newTestHarness(t *testing.T, mutCfg func(*config.Config)) (*httptest.Server, *security.AuthManager, *bytes.Buffer, func()) {
	t.Helper()
	stateDir := t.TempDir()
	cfg := config.Default()
	cfg.StateDir = stateDir
	if mutCfg != nil {
		mutCfg(&cfg)
	}

	var auditBuf bytes.Buffer
	audit := security.NewAuditLogger(&auditBuf)
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	ks, _ := ssh.NewKeyStore(filepath.Join(stateDir, "keys.enc"), master)
	kh, _ := ssh.NewKnownHostsStore(filepath.Join(stateDir, "kh.json"))
	ps, _ := ssh.NewProfileStore(filepath.Join(stateDir, "prof.json"))

	router := execution.NewExecutionRouter()
	router.Register(&stubBackend{})
	da := docker.NewAdapter(func() config.Config { return cfg }, nil, audit)
	auth := security.NewAuthManager()
	sm := terminal.NewSessionManager(router, func() config.Config { return cfg }, audit)
	auth.SetRevocationHook(sm.RevokeSubject)

	wsSrv := ws.NewServer(auth, sm, func() config.Config { return cfg }, audit)
	hc := health.NewCollector(func() config.Config { return cfg }, router, sm, ps, ks, kh)
	apiSrv := api.NewServer(api.Dependencies{
		CfgFn:      func() config.Config { return cfg },
		Auth:       auth,
		Audit:      audit,
		Sessions:   sm,
		WS:         wsSrv,
		Workspaces: workspace.NewService(func() config.Config { return cfg }, audit),
		SSHProf:    ps,
		SSHKeys:    ks,
		KnownHosts: kh,
		Docker:     da,
		Health:     hc,
	})
	ts := httptest.NewServer(apiSrv.Handler())
	return ts, auth, &auditBuf, func() {
		sm.ShutdownAll()
		ts.Close()
	}
}

func exchangeForUser(t *testing.T, ts *httptest.Server, auth *security.AuthManager, user string, role security.Role) (string, string) {
	t.Helper()
	tick, _, err := auth.IssueTicket(user, role, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/api/v1/auth/exchange", "application/json", strings.NewReader(`{"ticket":"`+tick+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("exchange failed: %d", resp.StatusCode)
	}
	var out struct {
		Token   string `json:"token"`
		WSNonce string `json:"ws_nonce"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.Token, out.WSNonce
}

func TestSecurityRegressionSuite(t *testing.T) {
	outer := t.TempDir()
	roDir := filepath.Join(outer, "ro")
	outsideSecret := filepath.Join(outer, "host-secret.txt")
	_ = os.MkdirAll(roDir, 0o755)
	_ = os.WriteFile(filepath.Join(roDir, "doc.txt"), []byte("safe"), 0o644)
	_ = os.WriteFile(outsideSecret, []byte("secret-value"), 0o600)
	_ = os.Symlink(outsideSecret, filepath.Join(roDir, "escape"))

	ts, auth, auditBuf, cleanup := newTestHarness(t, func(c *config.Config) {
		c.Workspaces = []config.WorkspaceProfile{
			{ID: "docs", Name: "Docs", RootPath: roDir, Mode: "ro", Enabled: true},
		}
	})
	defer cleanup()

	// 1. Unauthenticated requests must fail closed across protected routes
	for _, ep := range []string{"/api/v1/sessions", "/api/v1/workspaces", "/api/v1/ssh/profiles", "/api/v1/docker/containers", "/api/v1/audit"} {
		resp, err := http.Get(ts.URL + ep)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401 on %s, got %d", ep, resp.StatusCode)
		}
	}

	aliceTok, _ := exchangeForUser(t, ts, auth, "alice", security.RoleAdmin)
	bobTok, bobNonce := exchangeForUser(t, ts, auth, "bob", security.RoleAdmin)

	// 2. Query-string credentials must be rejected
	reqQ, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/sessions?token="+aliceTok, nil)
	respQ, err := http.DefaultClient.Do(reqQ)
	if err != nil || respQ.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for query-string token, got %v %v", respQ, err)
	}
	respQ.Body.Close()

	// 3. Cross-origin requests rejected
	reqCors, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/sessions", nil)
	reqCors.Header.Set("Authorization", "Bearer "+aliceTok)
	reqCors.Header.Set("Origin", "https://attacker.example")
	respCors, err := http.DefaultClient.Do(reqCors)
	if err != nil || respCors.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for forbidden origin, got %v %v", respCors, err)
	}
	respCors.Body.Close()

	// 4. Alice creates a session; Bob must be blocked from hijacking or closing it
	reqCreate, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/sessions", strings.NewReader(`{"title":"alice-sh"}`))
	reqCreate.Header.Set("Authorization", "Bearer "+aliceTok)
	respCreate, err := http.DefaultClient.Do(reqCreate)
	if err != nil || respCreate.StatusCode != http.StatusCreated {
		t.Fatalf("alice create session failed: %v %v", respCreate, err)
	}
	var created struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	_ = json.NewDecoder(respCreate.Body).Decode(&created)
	respCreate.Body.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/ws/terminal?session_id=" + created.Session.ID
	dialer := gws.Dialer{Subprotocols: []string{ws.ProtocolVersion, security.WSProtocolPrefix + bobNonce}}
	if _, wsResp, err := dialer.Dial(wsURL, nil); err == nil || (wsResp != nil && wsResp.StatusCode != http.StatusForbidden) {
		t.Fatalf("expected Bob WS hijack attempt to fail with 403, got err=%v resp=%v", err, wsResp)
	}

	reqDelBob, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/sessions/"+created.Session.ID, nil)
	reqDelBob.Header.Set("Authorization", "Bearer "+bobTok)
	respDelBob, _ := http.DefaultClient.Do(reqDelBob)
	respDelBob.Body.Close()
	if respDelBob.StatusCode != http.StatusForbidden {
		t.Fatalf("expected Bob delete session to fail with 403, got %d", respDelBob.StatusCode)
	}

	// 5. Workspace symlink escape & RO write blocked
	reqEsc, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/workspaces/docs/file?path=escape", nil)
	reqEsc.Header.Set("Authorization", "Bearer "+aliceTok)
	respEsc, _ := http.DefaultClient.Do(reqEsc)
	respEsc.Body.Close()
	if respEsc.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on symlink escape, got %d", respEsc.StatusCode)
	}

	reqRO, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/workspaces/docs/file", strings.NewReader(`{"path":"doc.txt","content":"hack"}`))
	reqRO.Header.Set("Authorization", "Bearer "+aliceTok)
	respRO, _ := http.DefaultClient.Do(reqRO)
	respRO.Body.Close()
	if respRO.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 on RO workspace write, got %d", respRO.StatusCode)
	}

	// 6. SSH and Docker remain disabled by default
	for _, ep := range []string{"/api/v1/ssh/profiles", "/api/v1/docker/containers"} {
		reqDis, _ := http.NewRequest(http.MethodGet, ts.URL+ep, nil)
		reqDis.Header.Set("Authorization", "Bearer "+aliceTok)
		respDis, _ := http.DefaultClient.Do(reqDis)
		respDis.Body.Close()
		if respDis.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 when subsystem disabled for %s, got %d", ep, respDis.StatusCode)
		}
	}

	// 7. Audit log must never contain session tokens or ticket secrets
	if strings.Contains(auditBuf.String(), aliceTok) || strings.Contains(auditBuf.String(), bobTok) {
		t.Fatal("audit log leaked session bearer token!")
	}
}
