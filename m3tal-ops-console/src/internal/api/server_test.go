package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution/docker"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/health"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/ssh"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/terminal"
	ws "github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/websocket"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/workspace"
	gossh "golang.org/x/crypto/ssh"
)

type apiTestStream struct {
	ch     chan []byte
	closed bool
}

func (s *apiTestStream) Read(p []byte) (int, error) {
	b, ok := <-s.ch
	if !ok {
		return 0, io.EOF
	}
	return copy(p, b), nil
}
func (s *apiTestStream) Write(p []byte) (int, error)   { return len(p), nil }
func (s *apiTestStream) Resize(_, _ uint16) error      { return nil }
func (s *apiTestStream) Signal(_ syscall.Signal) error { return nil }
func (s *apiTestStream) Wait() (int, error)            { return 0, nil }
func (s *apiTestStream) Close() error {
	if !s.closed {
		s.closed = true
		close(s.ch)
	}
	return nil
}

type apiTestBackend struct{}

func (b *apiTestBackend) Name() string { return "native" }
func (b *apiTestBackend) Probe(_ context.Context) execution.BackendStatus {
	return execution.BackendStatus{Name: "native", Available: true, Enabled: true}
}
func (b *apiTestBackend) CreateSession(_ context.Context, cfg execution.SessionConfig) (*execution.ExecutionHandle, error) {
	return &execution.ExecutionHandle{SessionID: cfg.SessionID, Backend: "native", Stream: &apiTestStream{ch: make(chan []byte, 4)}}, nil
}
func (b *apiTestBackend) StartSession(_ context.Context, h *execution.ExecutionHandle) (execution.PTYStream, error) {
	return h.Stream, nil
}
func (b *apiTestBackend) ResizeSession(_ context.Context, _ *execution.ExecutionHandle, _, _ uint16) error {
	return nil
}
func (b *apiTestBackend) SignalSession(_ context.Context, _ *execution.ExecutionHandle, _ syscall.Signal) error {
	return nil
}
func (b *apiTestBackend) StopSession(_ context.Context, h *execution.ExecutionHandle) error {
	return h.Stream.Close()
}

func TestAPIServerEndpointsWorkspacesSSHAndDocker(t *testing.T) {
	dir := t.TempDir()
	wsRW := filepath.Join(dir, "rw")
	_ = os.MkdirAll(wsRW, 0o755)
	_ = os.WriteFile(filepath.Join(wsRW, "init.txt"), []byte("initial"), 0o644)

	dockerMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_ping":
			_, _ = w.Write([]byte("OK"))
		case "/containers/json":
			_, _ = w.Write([]byte(`[{"Id":"1234567890abcdef","Names":["/api-srv"],"Image":"alpine:3.20","State":"running","Status":"Up","Labels":{}}]`))
		case "/containers/api-srv/logs":
			_, _ = w.Write([]byte("log line\n"))
		case "/containers/api-srv/json":
			_, _ = w.Write([]byte(`{"Config":{"Env":["API_KEY=secret123","MODE=prod"]}}`))
		case "/containers/api-srv/restart":
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer dockerMock.Close()

	cfg := config.Default()
	cfg.StateDir = dir
	cfg.SSHEnabled = true
	cfg.DockerEnabled = true
	cfg.DockerLifecycleEnabled = true
	cfg.DockerAllowedContainers = []string{"api-srv"}
	cfg.Workspaces = []config.WorkspaceProfile{
		{ID: "rw", Name: "RW", RootPath: wsRW, Mode: "rw", Enabled: true},
	}

	audit := security.NewAuditLogger(nil)
	auth := security.NewAuthManager()
	router := execution.NewExecutionRouter()
	router.Register(&apiTestBackend{})
	sm := terminal.NewSessionManager(router, func() config.Config { return cfg }, audit)
	defer sm.ShutdownAll()

	master := make([]byte, 32)
	_, _ = rand.Read(master)
	ks, _ := ssh.NewKeyStore(filepath.Join(dir, "keys.enc"), master)
	kh, _ := ssh.NewKnownHostsStore(filepath.Join(dir, "kh.json"))
	ps, _ := ssh.NewProfileStore(filepath.Join(dir, "prof.json"))
	da := docker.NewAdapter(func() config.Config { return cfg }, docker.NewClient(dockerMock.URL), audit)
	hc := health.NewCollector(func() config.Config { return cfg }, router, sm, ps, ks, kh)

	srv := NewServer(Dependencies{
		CfgFn:      func() config.Config { return cfg },
		Auth:       auth,
		Audit:      audit,
		Sessions:   sm,
		WS:         ws.NewServer(auth, sm, func() config.Config { return cfg }, audit),
		Workspaces: workspace.NewService(func() config.Config { return cfg }, audit),
		SSHProf:    ps,
		SSHKeys:    ks,
		KnownHosts: kh,
		Docker:     da,
		Health:     hc,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Health & Version
	for _, ep := range []string{"/api/v1/version", "/api/v1/health"} {
		res, err := http.Get(ts.URL + ep)
		if err != nil {
			t.Fatalf("%s failed: %v", ep, err)
		}
		_ = res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatalf("%s status = %d, want 200", ep, res.StatusCode)
		}
	}

	ticket, _, _ := auth.IssueTicket("admin1", security.RoleAdmin, time.Minute)
	exRes, _ := http.Post(ts.URL+"/api/v1/auth/exchange", "application/json", strings.NewReader(`{"ticket":"`+ticket+`"}`))
	var ex struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(exRes.Body).Decode(&ex)
	exRes.Body.Close()

	doReq := func(method, path string, body io.Reader, contentType string) *http.Response {
		req, _ := http.NewRequest(method, ts.URL+path, body)
		req.Header.Set("Authorization", "Bearer "+ex.Token)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// Session create, rename, resize, close
	cRes := doReq(http.MethodPost, "/api/v1/sessions", strings.NewReader(`{"title":"s1","cols":80,"rows":24}`), "application/json")
	if cRes.StatusCode != http.StatusCreated {
		t.Fatalf("create session: %d", cRes.StatusCode)
	}
	var cBody struct {
		Session terminal.SessionSummary `json:"session"`
	}
	_ = json.NewDecoder(cRes.Body).Decode(&cBody)
	cRes.Body.Close()

	renRes := doReq(http.MethodPost, "/api/v1/sessions/"+cBody.Session.ID+"/rename", strings.NewReader(`{"title":"renamed"}`), "application/json")
	if renRes.StatusCode != 200 {
		t.Fatalf("rename session failed: %d", renRes.StatusCode)
	}
	renRes.Body.Close()

	rszRes := doReq(http.MethodPost, "/api/v1/sessions/"+cBody.Session.ID+"/resize", strings.NewReader(`{"cols":120,"rows":40}`), "application/json")
	if rszRes.StatusCode != 200 {
		t.Fatalf("resize session failed: %d", rszRes.StatusCode)
	}
	rszRes.Body.Close()

	// Workspace upload & download
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, _ := mw.CreateFormFile("file", "up.txt")
	_, _ = fw.Write([]byte("uploaded-bytes"))
	_ = mw.Close()
	upRes := doReq(http.MethodPost, "/api/v1/workspaces/rw/upload", &mp, mw.FormDataContentType())
	if upRes.StatusCode != 200 {
		t.Fatalf("upload failed: %d", upRes.StatusCode)
	}
	upRes.Body.Close()

	dlRes := doReq(http.MethodGet, "/api/v1/workspaces/rw/download?path=up.txt", nil, "")
	dlBytes, _ := io.ReadAll(dlRes.Body)
	dlRes.Body.Close()
	if dlRes.StatusCode != 200 || string(dlBytes) != "uploaded-bytes" {
		t.Fatalf("download mismatch: %d %q", dlRes.StatusCode, string(dlBytes))
	}

	// SSH key generate, known_hosts approve & delete
	kgRes := doReq(http.MethodPost, "/api/v1/ssh/keys/generate", strings.NewReader(`{"name":"k1"}`), "application/json")
	if kgRes.StatusCode != http.StatusCreated {
		t.Fatalf("ssh key gen: %d", kgRes.StatusCode)
	}
	kgRes.Body.Close()

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	sshPub, _ := gossh.NewPublicKey(pub)
	khBody, _ := json.Marshal(map[string]string{
		"host_port":  "10.0.0.9:22",
		"public_key": string(gossh.MarshalAuthorizedKey(sshPub)),
	})
	khAdd := doReq(http.MethodPost, "/api/v1/ssh/known-hosts", bytes.NewReader(khBody), "application/json")
	if khAdd.StatusCode != 200 {
		t.Fatalf("known_hosts approve: %d", khAdd.StatusCode)
	}
	khAdd.Body.Close()

	khDel := doReq(http.MethodDelete, "/api/v1/ssh/known-hosts?host_port=10.0.0.9:22", nil, "")
	if khDel.StatusCode != 200 {
		t.Fatalf("known_hosts delete: %d", khDel.StatusCode)
	}
	khDel.Body.Close()

	// Docker inspect redaction & lifecycle
	inspRes := doReq(http.MethodGet, "/api/v1/docker/containers/api-srv", nil, "")
	inspRaw, _ := io.ReadAll(inspRes.Body)
	inspRes.Body.Close()
	if strings.Contains(string(inspRaw), "secret123") {
		t.Fatalf("docker inspect leaked secret env: %s", string(inspRaw))
	}
	lifeRes := doReq(http.MethodPost, "/api/v1/docker/containers/api-srv/restart", strings.NewReader(`{"confirm":true}`), "application/json")
	if lifeRes.StatusCode != 200 {
		t.Fatalf("docker lifecycle restart failed: %d", lifeRes.StatusCode)
	}
	lifeRes.Body.Close()

	// Audit endpoint
	audRes := doReq(http.MethodGet, "/api/v1/audit?limit=10", nil, "")
	if audRes.StatusCode != 200 {
		t.Fatalf("audit list failed: %d", audRes.StatusCode)
	}
	audRes.Body.Close()

	// Close session & logout
	clRes := doReq(http.MethodDelete, "/api/v1/sessions/"+cBody.Session.ID, nil, "")
	if clRes.StatusCode != 200 {
		t.Fatalf("close session: %d", clRes.StatusCode)
	}
	clRes.Body.Close()

	loRes := doReq(http.MethodPost, "/api/v1/auth/logout", nil, "")
	if loRes.StatusCode != 200 {
		t.Fatalf("logout: %d", loRes.StatusCode)
	}
	loRes.Body.Close()
}
