package integration_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"

	gws "github.com/gorilla/websocket"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/api"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/core"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/health"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/ssh"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/terminal"
	ws "github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/websocket"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/workspace"
	gossh "golang.org/x/crypto/ssh"
)

type replayPTY struct {
	mu     sync.Mutex
	outCh  chan []byte
	closed bool
}

func (r *replayPTY) Read(p []byte) (int, error) {
	b, ok := <-r.outCh
	if !ok {
		return 0, http.ErrBodyReadAfterClose
	}
	return copy(p, b), nil
}
func (r *replayPTY) Write(p []byte) (int, error) {
	r.outCh <- append([]byte("OUT:"), p...)
	return len(p), nil
}
func (r *replayPTY) Resize(_, _ uint16) error      { return nil }
func (r *replayPTY) Signal(_ syscall.Signal) error { return nil }
func (r *replayPTY) Wait() (int, error)            { return 0, nil }
func (r *replayPTY) Close() error {
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		close(r.outCh)
	}
	r.mu.Unlock()
	return nil
}

type mockNativeBackend struct{}

func (m *mockNativeBackend) Name() string { return "native" }
func (m *mockNativeBackend) Probe(_ context.Context) execution.BackendStatus {
	return execution.BackendStatus{Name: "native", Available: true, Enabled: true}
}
func (m *mockNativeBackend) CreateSession(_ context.Context, cfg execution.SessionConfig) (*execution.ExecutionHandle, error) {
	return &execution.ExecutionHandle{SessionID: cfg.SessionID, Backend: "native", Stream: &replayPTY{outCh: make(chan []byte, 16)}}, nil
}
func (m *mockNativeBackend) StartSession(_ context.Context, h *execution.ExecutionHandle) (execution.PTYStream, error) {
	return h.Stream, nil
}
func (m *mockNativeBackend) ResizeSession(_ context.Context, _ *execution.ExecutionHandle, _, _ uint16) error {
	return nil
}
func (m *mockNativeBackend) SignalSession(_ context.Context, _ *execution.ExecutionHandle, _ syscall.Signal) error {
	return nil
}
func (m *mockNativeBackend) StopSession(_ context.Context, h *execution.ExecutionHandle) error {
	return h.Stream.Close()
}

func TestEndToEndCoreBrokeredFlowAndReconnectScrollback(t *testing.T) {
	stateDir := t.TempDir()
	cfg := config.Default()
	cfg.StateDir = stateDir

	audit := security.NewAuditLogger(nil)
	auth := security.NewAuthManager()
	router := execution.NewExecutionRouter()
	router.Register(&mockNativeBackend{})
	sm := terminal.NewSessionManager(router, func() config.Config { return cfg }, audit)
	defer sm.ShutdownAll()

	hc := health.NewCollector(func() config.Config { return cfg }, router, sm, nil, nil, nil)
	wsSrv := ws.NewServer(auth, sm, func() config.Config { return cfg }, audit)
	apiSrv := api.NewServer(api.Dependencies{
		CfgFn:      func() config.Config { return cfg },
		Auth:       auth,
		Audit:      audit,
		Sessions:   sm,
		WS:         wsSrv,
		Workspaces: workspace.NewService(func() config.Config { return cfg }, audit),
		Health:     hc,
	})
	ts := httptest.NewServer(apiSrv.Handler())
	defer ts.Close()

	// Step 1: Simulate Core JSON-RPC stdio issuing a session bootstrap ticket
	rpcIn := strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"m3tal.action","params":{"action_id":"issue_session_ticket","args":{"subject":"admin","role":"admin"}}}` + "\n" +
			`{"jsonrpc":"2.0","id":3,"method":"m3tal.collect"}` + "\n" +
			`{"jsonrpc":"2.0","id":4,"method":"m3tal.shutdown"}` + "\n",
	)
	var rpcOut bytes.Buffer
	handler := core.NewPluginHandler(func() config.Config { return cfg }, nil, auth, sm, hc, audit, nil)
	if err := handler.ServeStdio(context.Background(), rpcIn, &rpcOut); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(rpcOut.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 RPC responses, got %d: %s", len(lines), rpcOut.String())
	}

	var ticketResp struct {
		Result struct {
			Success bool `json:"success"`
			Payload struct {
				Ticket string `json:"ticket"`
			} `json:"payload"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &ticketResp); err != nil || !ticketResp.Result.Success {
		t.Fatalf("expected ticket action success, got %s", lines[1])
	}

	// Step 2: Exchange ticket over HTTP
	exResp, err := http.Post(ts.URL+"/api/v1/auth/exchange", "application/json", strings.NewReader(`{"ticket":"`+ticketResp.Result.Payload.Ticket+`"}`))
	if err != nil || exResp.StatusCode != http.StatusOK {
		t.Fatalf("ticket exchange failed: %v %v", exResp, err)
	}
	var exBody struct {
		Token   string `json:"token"`
		WSNonce string `json:"ws_nonce"`
	}
	_ = json.NewDecoder(exResp.Body).Decode(&exBody)
	exResp.Body.Close()

	// Step 3: Create session
	reqCreate, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/sessions", strings.NewReader(`{"title":"ops-1","cols":100,"rows":32}`))
	reqCreate.Header.Set("Authorization", "Bearer "+exBody.Token)
	cResp, err := http.DefaultClient.Do(reqCreate)
	if err != nil || cResp.StatusCode != http.StatusCreated {
		t.Fatalf("session create failed: %v %v", cResp, err)
	}
	var created struct {
		Session struct {
			ID string `json:"id"`
		} `json:"session"`
		WSNonce string `json:"ws_nonce"`
	}
	_ = json.NewDecoder(cResp.Body).Decode(&created)
	cResp.Body.Close()

	// Step 4: Connect WS, send input, detach, reconnect & verify scrollback replay
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/v1/ws/terminal?session_id=" + created.Session.ID
	dialer1 := gws.Dialer{Subprotocols: []string{ws.ProtocolVersion, security.WSProtocolPrefix + created.WSNonce}}
	conn1, _, err := dialer1.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("WS connect 1 failed: %v", err)
	}
	_, _, _ = conn1.ReadMessage() // status frame
	_ = conn1.WriteMessage(gws.BinaryMessage, append([]byte{ws.BinaryFrameData}, []byte("hello-ops")...))
	_, echo1, err := conn1.ReadMessage()
	if err != nil || !strings.Contains(string(echo1), "OUT:hello-ops") {
		t.Fatalf("unexpected echo1: %q err=%v", string(echo1), err)
	}
	_ = conn1.Close()

	// Obtain fresh WS nonce and reconnect -> scrollback replay contains OUT:hello-ops
	reqNonce, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/auth/ws-nonce", nil)
	reqNonce.Header.Set("Authorization", "Bearer "+exBody.Token)
	nResp, err := http.DefaultClient.Do(reqNonce)
	if err != nil || nResp.StatusCode != http.StatusOK {
		t.Fatalf("ws-nonce failed: %v", err)
	}
	var nBody struct {
		WSNonce string `json:"ws_nonce"`
	}
	_ = json.NewDecoder(nResp.Body).Decode(&nBody)
	nResp.Body.Close()

	dialer2 := gws.Dialer{Subprotocols: []string{ws.ProtocolVersion, security.WSProtocolPrefix + nBody.WSNonce}}
	conn2, _, err := dialer2.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("WS reconnect failed: %v", err)
	}
	defer conn2.Close()
	_, replay, err := conn2.ReadMessage()
	if err != nil || !strings.Contains(string(replay), "OUT:hello-ops") {
		t.Fatalf("expected scrollback replay on reconnect, got %q err=%v", string(replay), err)
	}
}

func TestLiveLoopbackSSHBackendWithStrictPinning(t *testing.T) {
	dir := t.TempDir()
	master := make([]byte, 32)
	_, _ = rand.Read(master)
	ks, _ := ssh.NewKeyStore(filepath.Join(dir, "keys.enc"), master)
	kh, _ := ssh.NewKnownHostsStore(filepath.Join(dir, "kh.json"))
	ps, _ := ssh.NewProfileStore(filepath.Join(dir, "prof.json"))

	// Generate client key in keystore
	clientMeta, err := ks.GenerateEd25519("loopback")
	if err != nil {
		t.Fatal(err)
	}
	clientPub, _, _, _, _ := gossh.ParseAuthorizedKey([]byte(clientMeta.PublicKey))

	// Generate server host key
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	hostSigner, _ := gossh.NewSignerFromKey(hostPriv)

	srvCfg := &gossh.ServerConfig{
		PublicKeyCallback: func(c gossh.ConnMetadata, pub gossh.PublicKey) (*gossh.Permissions, error) {
			if bytes.Equal(pub.Marshal(), clientPub.Marshal()) {
				return &gossh.Permissions{}, nil
			}
			return nil, syscall.EACCES
		},
	}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveLoopbackSSHConn(c, srvCfg)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port int
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}

	prof, err := ps.Upsert(ssh.Profile{
		Name:     "local-ssh",
		Host:     host,
		Port:     port,
		Username: "ops",
		AuthMode: "key",
		KeyID:    clientMeta.ID,
		Enabled:  true,
	})
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.SSHEnabled = true
	backend := ssh.NewSSHTerminalBackend(func() config.Config { return cfg }, ps, ks, kh)

	// Without pinned host key -> fails!
	h1, err := backend.CreateSession(context.Background(), execution.SessionConfig{SessionID: "ssh1", SSHProfileID: prof.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backend.StartSession(context.Background(), h1); err == nil {
		t.Fatal("expected unpinned SSH host key to fail")
	}

	// Pin host key -> succeeds!
	if _, err := kh.Approve(prof.HostPort(), string(gossh.MarshalAuthorizedKey(hostSigner.PublicKey())), "admin"); err != nil {
		t.Fatal(err)
	}
	h2, err := backend.CreateSession(context.Background(), execution.SessionConfig{SessionID: "ssh2", SSHProfileID: prof.ID})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := backend.StartSession(context.Background(), h2)
	if err != nil {
		t.Fatalf("expected pinned SSH connection to succeed, got %v", err)
	}
	defer backend.StopSession(context.Background(), h2)

	buf := make([]byte, 128)
	n, _ := stream.Read(buf)
	if !strings.Contains(string(buf[:n]), "SSH_BANNER") {
		t.Fatalf("expected SSH_BANNER, got %q", string(buf[:n]))
	}
	_ = backend.ResizeSession(context.Background(), h2, 120, 40)
}

func serveLoopbackSSHConn(conn net.Conn, srvCfg *gossh.ServerConfig) {
	defer conn.Close()
	_, chans, reqs, err := gossh.NewServerConn(conn, srvCfg)
	if err != nil {
		return
	}
	go gossh.DiscardRequests(reqs)
	for ch := range chans {
		if ch.ChannelType() != "session" {
			_ = ch.Reject(gossh.UnknownChannelType, "unsupported")
			continue
		}
		channel, creqs, err := ch.Accept()
		if err != nil {
			continue
		}
		go serveLoopbackSSHChannel(channel, creqs)
	}
}

func serveLoopbackSSHChannel(channel gossh.Channel, creqs <-chan *gossh.Request) {
	defer channel.Close()
	for r := range creqs {
		switch r.Type {
		case "pty-req", "window-change":
			if r.WantReply {
				_ = r.Reply(true, nil)
			}
		case "shell":
			if r.WantReply {
				_ = r.Reply(true, nil)
			}
			_, _ = channel.Write([]byte("SSH_BANNER\n"))
			return
		}
	}
}
