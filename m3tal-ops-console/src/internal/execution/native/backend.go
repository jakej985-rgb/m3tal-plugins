package native

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
)

// NativeBackend implements ExecutionBackend using Bubblewrap, Linux namespaces,
// cgroups v2 / systemd-run scopes, and Linux PTYs.
type NativeBackend struct {
	BwrapPath string
}

// NewNativeBackend creates a NativeBackend using either an explicit bwrap path or PATH lookup.
func NewNativeBackend(bwrapPath string) *NativeBackend {
	return &NativeBackend{BwrapPath: bwrapPath}
}

func (n *NativeBackend) Name() string {
	return "native"
}

func (n *NativeBackend) Probe(ctx context.Context) execution.BackendStatus {
	caps := DetectCapabilities(ctx, ProbeOptions{BwrapPath: n.BwrapPath})
	return EvaluateNativeStatus(caps)
}

func (n *NativeBackend) resolveBwrap(ctx context.Context) (string, error) {
	bwrap := n.BwrapPath
	if bwrap == "" {
		resolved, err := exec.LookPath("bwrap")
		if err != nil {
			return "", errors.New("bubblewrap (bwrap) not found; native sandbox refuses to start (fail closed)")
		}
		bwrap = resolved
	}
	status := EvaluateNativeStatus(DetectCapabilities(ctx, ProbeOptions{BwrapPath: bwrap}))
	if !status.Available {
		msg := "native sandbox unavailable"
		if len(status.Errors) > 0 {
			msg = status.Errors[0]
		}
		return "", errors.New(msg)
	}
	if n.BwrapPath == "" {
		return "bwrap", nil
	}
	return bwrap, nil
}

func (n *NativeBackend) CreateSession(ctx context.Context, cfg execution.SessionConfig) (*execution.ExecutionHandle, error) {
	bwrapPath, err := n.resolveBwrap(ctx)
	if err != nil {
		return nil, err
	}

	spec, err := BuildSandboxSpec(cfg, nil)
	if err != nil {
		return nil, err
	}

	// Attach compiled seccomp-bpf filter on FD 3 when supported on current arch.
	useSeccomp := false
	if bpf, berr := BuildSeccompBPFFilter(); berr == nil && len(bpf) > 0 {
		useSeccomp = true
	}

	// Replace final "<shell> -i" with ulimit-enforced wrapper so memory/PID bounds
	// are enforced inside the sandbox even without systemd user-scope delegation.
	bwrapArgs := append([]string{}, spec.BwrapArgs...)
	if len(bwrapArgs) >= 2 {
		bwrapArgs = bwrapArgs[:len(bwrapArgs)-2]
	}
	if useSeccomp {
		bwrapArgs = append([]string{"--seccomp", "3"}, bwrapArgs...)
	}
	wrapper := BuildUlimitShellWrapper(cfg.MemoryLimitMB, cfg.MaxPIDs, spec.Shell)
	bwrapArgs = append(bwrapArgs, spec.Shell, "-c", wrapper)

	execPath, execArgs, scoped := WrapWithSystemdScope(
		cfg.SessionID,
		cfg.MemoryLimitMB,
		cfg.CPUQuotaPercent,
		cfg.MaxPIDs,
		bwrapPath,
		bwrapArgs,
	)

	handle := &execution.ExecutionHandle{
		SessionID: cfg.SessionID,
		Backend:   n.Name(),
		TempDir:   spec.TempDir,
		Target:    "native-bwrap",
		Metadata: map[string]string{
			"exec_path":     execPath,
			"systemd_scope": fmt.Sprintf("%v", scoped),
			"seccomp":       fmt.Sprintf("%v", useSeccomp),
			"network":       cfg.NetworkPolicy,
		},
	}
	// Store prepared command args on handle via internal wrapper stream.
	handle.Stream = &nativePTYStream{
		execPath:   execPath,
		execArgs:   execArgs,
		cols:       cfg.Cols,
		rows:       cfg.Rows,
		tempDir:    spec.TempDir,
		useSeccomp: useSeccomp,
	}
	return handle, nil
}

func (n *NativeBackend) StartSession(_ context.Context, handle *execution.ExecutionHandle) (execution.PTYStream, error) {
	if handle == nil || handle.Stream == nil {
		return nil, errors.New("invalid execution handle")
	}
	stream, ok := handle.Stream.(*nativePTYStream)
	if !ok {
		return nil, errors.New("unexpected stream type")
	}
	if err := stream.start(); err != nil {
		removeValidatedTempDir(handle.TempDir)
		return nil, err
	}
	if stream.cmd != nil && stream.cmd.Process != nil {
		handle.PID = stream.cmd.Process.Pid
	}
	return stream, nil
}

func (n *NativeBackend) ResizeSession(_ context.Context, handle *execution.ExecutionHandle, cols, rows uint16) error {
	if handle == nil || handle.Stream == nil {
		return errors.New("session stream not active")
	}
	return handle.Stream.Resize(cols, rows)
}

func (n *NativeBackend) SignalSession(_ context.Context, handle *execution.ExecutionHandle, sig syscall.Signal) error {
	if handle == nil || handle.Stream == nil {
		return errors.New("session stream not active")
	}
	return handle.Stream.Signal(sig)
}

func (n *NativeBackend) StopSession(_ context.Context, handle *execution.ExecutionHandle) error {
	if handle == nil {
		return nil
	}
	var err error
	if handle.Stream != nil {
		err = handle.Stream.Close()
	}
	if handle.TempDir != "" {
		removeValidatedTempDir(handle.TempDir)
	}
	return err
}

type nativePTYStream struct {
	execPath   string
	execArgs   []string
	cols       uint16
	rows       uint16
	tempDir    string
	useSeccomp bool

	mu     sync.Mutex
	ptmx   *os.File
	cmd    *exec.Cmd
	closed bool
	waitCh chan waitOutcome
}

type waitOutcome struct {
	code int
	err  error
}

func (s *nativePTYStream) start() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cols == 0 {
		s.cols = 80
	}
	if s.rows == 0 {
		s.rows = 24
	}

	var cmd *exec.Cmd
	switch s.execPath {
	case "systemd-run", "/usr/bin/systemd-run", "/bin/systemd-run":
		cmd = exec.Command("systemd-run", s.execArgs...)
	case "bwrap", "/usr/bin/bwrap", "/bin/bwrap":
		cmd = exec.Command("bwrap", s.execArgs...)
	default:
		return fmt.Errorf("disallowed sandbox executable %q", s.execPath)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
	}

	var seccompFile *os.File
	if s.useSeccomp {
		f, err := NewSeccompFilterPipe()
		if err != nil {
			return fmt.Errorf("create seccomp filter pipe: %w", err)
		}
		seccompFile = f
		cmd.ExtraFiles = []*os.File{seccompFile}
		defer seccompFile.Close()
	}

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{
		Cols: s.cols,
		Rows: s.rows,
	})
	if err != nil {
		return fmt.Errorf("start sandboxed pty: %w", err)
	}

	s.cmd = cmd
	s.ptmx = ptmx
	s.waitCh = make(chan waitOutcome, 1)

	go func() {
		err := cmd.Wait()
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				code = -1
			}
		}
		s.waitCh <- waitOutcome{code: code, err: err}
		close(s.waitCh)
	}()

	return nil
}

func (s *nativePTYStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	f := s.ptmx
	s.mu.Unlock()
	if f == nil {
		return 0, errors.New("pty not started")
	}
	return f.Read(p)
}

func (s *nativePTYStream) Write(p []byte) (int, error) {
	s.mu.Lock()
	f := s.ptmx
	s.mu.Unlock()
	if f == nil {
		return 0, errors.New("pty not started")
	}
	return f.Write(p)
}

func (s *nativePTYStream) Resize(cols, rows uint16) error {
	if cols == 0 || rows == 0 {
		return fmt.Errorf("invalid terminal size %dx%d", cols, rows)
	}
	s.mu.Lock()
	f := s.ptmx
	s.mu.Unlock()
	if f == nil {
		return errors.New("pty not started")
	}
	return pty.Setsize(f, &pty.Winsize{Cols: cols, Rows: rows})
}

func (s *nativePTYStream) Signal(sig syscall.Signal) error {
	s.mu.Lock()
	cmd := s.cmd
	s.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		return errors.New("process not running")
	}
	// Send signal to the session/process group first; fall back to PID.
	if err := syscall.Kill(-cmd.Process.Pid, sig); err != nil {
		return cmd.Process.Signal(sig)
	}
	return nil
}

func (s *nativePTYStream) Wait() (int, error) {
	s.mu.Lock()
	ch := s.waitCh
	s.mu.Unlock()
	if ch == nil {
		return -1, errors.New("pty not started")
	}
	res, ok := <-ch
	if !ok {
		return 0, nil
	}
	return res.code, res.err
}

func (s *nativePTYStream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	f := s.ptmx
	cmd := s.cmd
	waitCh := s.waitCh
	tempDir := s.tempDir
	s.mu.Unlock()

	if f != nil {
		_ = f.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-waitCh:
		case <-time.After(500 * time.Millisecond):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Process.Kill()
			if waitCh != nil {
				<-waitCh
			}
		}
	}
	if tempDir != "" {
		removeValidatedTempDir(tempDir)
	}
	return nil
}
