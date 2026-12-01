package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// SSHTerminalBackend implements execution.ExecutionBackend over SSH with strict pinning.
type SSHTerminalBackend struct {
	cfgFn      func() config.Config
	profiles   *ProfileStore
	keystore   *KeyStore
	knownHosts *KnownHostsStore
}

// NewSSHTerminalBackend constructs an SSHTerminalBackend.
func NewSSHTerminalBackend(cfgFn func() config.Config, profiles *ProfileStore, keystore *KeyStore, knownHosts *KnownHostsStore) *SSHTerminalBackend {
	return &SSHTerminalBackend{
		cfgFn:      cfgFn,
		profiles:   profiles,
		keystore:   keystore,
		knownHosts: knownHosts,
	}
}

func (b *SSHTerminalBackend) Name() string {
	return "ssh"
}

func (b *SSHTerminalBackend) Probe(_ context.Context) execution.BackendStatus {
	cfg := b.cfgFn()
	st := execution.BackendStatus{
		Name:    "ssh",
		Enabled: cfg.SSHEnabled,
	}
	if !cfg.SSHEnabled {
		st.Available = false
		st.Details = "Disabled by default policy (enable ssh_enabled in settings)"
		return st
	}
	st.Available = true
	st.Details = fmt.Sprintf("profiles=%d pinned_hosts=%d agent_opt_in=%v",
		len(b.profiles.List()), len(b.knownHosts.List()), cfg.SSHAgentEnabled)
	return st
}

func (b *SSHTerminalBackend) CreateSession(_ context.Context, scfg execution.SessionConfig) (*execution.ExecutionHandle, error) {
	cfg := b.cfgFn()
	if !cfg.SSHEnabled {
		return nil, errors.New("SSH host access is disabled by policy")
	}
	prof, err := b.profiles.Get(scfg.SSHProfileID)
	if err != nil {
		return nil, err
	}

	var authMethod gossh.AuthMethod
	var agentConn net.Conn
	if prof.AuthMode == "agent" {
		if !cfg.SSHAgentEnabled {
			return nil, errors.New("external SSH agent integration is disabled")
		}
		sock := os.Getenv("SSH_AUTH_SOCK")
		if sock == "" {
			return nil, errors.New("SSH_AUTH_SOCK is not set")
		}
		conn, err := net.Dial("unix", sock)
		if err != nil {
			return nil, fmt.Errorf("connect SSH agent: %w", err)
		}
		agentConn = conn
		authMethod = gossh.PublicKeysCallback(agent.NewClient(conn).Signers)
	} else {
		signer, err := b.keystore.Signer(prof.KeyID)
		if err != nil {
			return nil, err
		}
		authMethod = gossh.PublicKeys(signer)
	}

	hostPort := prof.HostPort()
	clientCfg := &gossh.ClientConfig{
		User:            prof.Username,
		Auth:            []gossh.AuthMethod{authMethod},
		HostKeyCallback: b.knownHosts.HostKeyCallback(hostPort),
		Timeout:         10 * time.Second,
	}

	stream := &sshPTYStream{
		hostPort:  hostPort,
		clientCfg: clientCfg,
		cols:      scfg.Cols,
		rows:      scfg.Rows,
		agentConn: agentConn,
	}

	return &execution.ExecutionHandle{
		SessionID: scfg.SessionID,
		Backend:   b.Name(),
		Target:    fmt.Sprintf("%s@%s", prof.Username, hostPort),
		Stream:    stream,
		Metadata: map[string]string{
			"profile_id": prof.ID,
			"host_port":  hostPort,
		},
	}, nil
}

func (b *SSHTerminalBackend) StartSession(_ context.Context, handle *execution.ExecutionHandle) (execution.PTYStream, error) {
	stream, ok := handle.Stream.(*sshPTYStream)
	if !ok {
		return nil, errors.New("unexpected SSH stream type")
	}
	if err := stream.connect(); err != nil {
		return nil, err
	}
	return stream, nil
}

func (b *SSHTerminalBackend) ResizeSession(_ context.Context, handle *execution.ExecutionHandle, cols, rows uint16) error {
	return handle.Stream.Resize(cols, rows)
}

func (b *SSHTerminalBackend) SignalSession(_ context.Context, handle *execution.ExecutionHandle, sig syscall.Signal) error {
	return handle.Stream.Signal(sig)
}

func (b *SSHTerminalBackend) StopSession(_ context.Context, handle *execution.ExecutionHandle) error {
	if handle == nil || handle.Stream == nil {
		return nil
	}
	return handle.Stream.Close()
}

type sshPTYStream struct {
	hostPort  string
	clientCfg *gossh.ClientConfig
	cols      uint16
	rows      uint16
	agentConn net.Conn

	mu        sync.Mutex
	client    *gossh.Client
	sess      *gossh.Session
	stdin     io.WriteCloser
	stdout    io.Reader
	waitCh    chan error
	closed    bool
}

func (s *sshPTYStream) connect() error {
	if s.cols == 0 {
		s.cols = 80
	}
	if s.rows == 0 {
		s.rows = 24
	}
	client, err := gossh.Dial("tcp", s.hostPort, s.clientCfg)
	if err != nil {
		if s.agentConn != nil {
			_ = s.agentConn.Close()
		}
		return fmt.Errorf("SSH dial %s: %w", s.hostPort, err)
	}
	sess, err := client.NewSession()
	if err != nil {
		_ = client.Close()
		if s.agentConn != nil {
			_ = s.agentConn.Close()
		}
		return err
	}

	modes := gossh.TerminalModes{
		gossh.ECHO:          1,
		gossh.TTY_OP_ISPEED: 14400,
		gossh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", int(s.rows), int(s.cols), modes); err != nil {
		_ = sess.Close()
		_ = client.Close()
		return err
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		_ = client.Close()
		return err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		_ = client.Close()
		return err
	}
	sess.Stderr = sess.Stdout

	if err := sess.Shell(); err != nil {
		_ = sess.Close()
		_ = client.Close()
		return err
	}

	s.mu.Lock()
	s.client = client
	s.sess = sess
	s.stdin = stdin
	s.stdout = stdout
	s.waitCh = make(chan error, 1)
	s.mu.Unlock()

	go func() {
		s.waitCh <- sess.Wait()
		close(s.waitCh)
	}()
	return nil
}

func (s *sshPTYStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	r := s.stdout
	s.mu.Unlock()
	if r == nil {
		return 0, io.EOF
	}
	return r.Read(p)
}

func (s *sshPTYStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	w := s.stdin
	s.mu.Unlock()
	if w == nil {
		return 0, errors.New("SSH stdin closed")
	}
	return w.Write(p)
}

func (s *sshPTYStream) Resize(cols, rows uint16) error {
	s.mu.Lock()
	sess := s.sess
	s.mu.Unlock()
	if sess == nil {
		return errors.New("SSH session not active")
	}
	return sess.WindowChange(int(rows), int(cols))
}

func (s *sshPTYStream) Signal(sig syscall.Signal) error {
	s.mu.Lock()
	sess := s.sess
	s.mu.Unlock()
	if sess == nil {
		return errors.New("SSH session not active")
	}
	var name gossh.Signal
	switch sig {
	case syscall.SIGINT:
		name = gossh.SIGINT
	case syscall.SIGTERM:
		name = gossh.SIGTERM
	case syscall.SIGKILL:
		name = gossh.SIGKILL
	case syscall.SIGHUP:
		name = gossh.SIGHUP
	default:
		name = gossh.SIGINT
	}
	return sess.Signal(name)
}

func (s *sshPTYStream) Wait() (int, error) {
	s.mu.Lock()
	ch := s.waitCh
	s.mu.Unlock()
	if ch == nil {
		return 0, nil
	}
	err := <-ch
	if err != nil {
		var exitErr *gossh.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitStatus(), err
		}
		return -1, err
	}
	return 0, nil
}

func (s *sshPTYStream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	sess := s.sess
	client := s.client
	agentConn := s.agentConn
	s.mu.Unlock()

	if sess != nil {
		_ = sess.Close()
	}
	if client != nil {
		_ = client.Close()
	}
	if agentConn != nil {
		_ = agentConn.Close()
	}
	return nil
}
