package opsconsole

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/api"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/core"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution/docker"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution/native"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/health"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/ssh"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/terminal"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/websocket"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/workspace"
)

// Run executes the m3tal-ops-console CLI/daemon lifecycle.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	core.ApplyProcessTitle()

	fs := flag.NewFlagSet("m3tal-ops-console", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", defaultConfigPath(), "path to ops-console config.json")
	stdioOnly := fs.Bool("stdio-only", false, "run JSON-RPC stdio loop without starting HTTP listener")
	httpOnly := fs.Bool("http-only", false, "run standalone HTTP/WebSocket listener without stdio loop")
	healthCheck := fs.Bool("health-check", false, "probe local HTTP health or sandbox capabilities and exit")
	validateCfg := fs.Bool("validate-config", false, "validate config file and exit")
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *showVersion {
		fmt.Fprintf(stdout, "m3tal-ops-console %s\n", health.Version)
		return nil
	}

	cfg, err := config.LoadFromFile(*configPath)
	if err != nil {
		return fmt.Errorf("load config %s: %w", *configPath, err)
	}
	if *validateCfg {
		fmt.Fprintf(stdout, "config valid (schema v%d, backend=%s, listen=%s)\n", cfg.SchemaVersion, cfg.DefaultBackend, cfg.ListenAddr)
		return nil
	}

	var cfgMu sync.RWMutex
	getCfg := func() config.Config {
		cfgMu.RLock()
		defer cfgMu.RUnlock()
		return cfg
	}
	updateCfg := func(settings map[string]any) error {
		cfgMu.Lock()
		defer cfgMu.Unlock()
		next := cfg
		if err := next.ApplySettingsMap(settings); err != nil {
			return err
		}
		if err := config.SaveToFile(*configPath, next); err != nil {
			return err
		}
		cfg = next
		return nil
	}

	var auditOut io.Writer = stderr
	if auditFile, aerr := security.OpenAuditFile(cfg.StateDir); aerr == nil {
		defer auditFile.Close()
		auditOut = io.MultiWriter(stderr, auditFile)
	}
	audit := security.NewAuditLogger(auditOut)

	masterKey, err := config.LoadOrCreateLocalSecret(cfg.StateDir, "M3TAL_OPS_KEY_SECRET", "keystore.key")
	if err != nil {
		return fmt.Errorf("initialize keystore master key: %w", err)
	}
	ks, err := ssh.NewKeyStore(filepath.Join(cfg.StateDir, "ssh_keys.enc.json"), masterKey)
	if err != nil {
		return fmt.Errorf("open ssh keystore: %w", err)
	}
	kh, err := ssh.NewKnownHostsStore(filepath.Join(cfg.StateDir, "known_hosts.json"))
	if err != nil {
		return fmt.Errorf("open known_hosts: %w", err)
	}
	profStore, err := ssh.NewProfileStore(filepath.Join(cfg.StateDir, "ssh_profiles.json"))
	if err != nil {
		return fmt.Errorf("open ssh profiles: %w", err)
	}

	dockerAdapter := docker.NewAdapter(getCfg, nil, audit)
	router := execution.NewExecutionRouter()
	router.Register(native.NewNativeBackend(""))
	router.Register(docker.NewDockerBackend(getCfg, dockerAdapter))
	router.Register(docker.NewDockerExecBackend(getCfg, dockerAdapter))
	router.Register(ssh.NewSSHTerminalBackend(getCfg, profStore, ks, kh))

	auth := security.NewAuthManager()
	sessions := terminal.NewSessionManager(router, getCfg, audit)
	auth.SetRevocationHook(sessions.RevokeSubject)
	defer sessions.ShutdownAll()

	wsSvc := workspace.NewService(getCfg, audit)
	healthCol := health.NewCollector(getCfg, router, sessions, profStore, ks, kh)

	if *healthCheck {
		rep := healthCol.Collect(context.Background())
		_ = json.NewEncoder(stdout).Encode(rep)
		if rep.Status != "ok" {
			return fmt.Errorf("ops-console health degraded")
		}
		return nil
	}

	wsSrv := websocket.NewServer(auth, sessions, getCfg, audit)
	apiSrv := api.NewServer(api.Dependencies{
		CfgFn:      getCfg,
		Auth:       auth,
		Audit:      audit,
		Sessions:   sessions,
		WS:         wsSrv,
		Workspaces: wsSvc,
		SSHProf:    profStore,
		SSHKeys:    ks,
		KnownHosts: kh,
		Docker:     dockerAdapter,
		Health:     healthCol,
		UIDir:      resolveUIDir(),
	})

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	var httpSrv *http.Server
	if !*stdioOnly {
		ln, err := net.Listen("tcp", cfg.ListenAddr)
		if err != nil {
			return fmt.Errorf("listen on %s: %w", cfg.ListenAddr, err)
		}
		httpSrv = &http.Server{
			Handler:           apiSrv.Handler(),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			IdleTimeout:       120 * time.Second,
		}
		go func() {
			var serveErr error
			if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
				serveErr = httpSrv.ServeTLS(ln, cfg.TLSCertFile, cfg.TLSKeyFile)
			} else {
				serveErr = httpSrv.Serve(ln)
			}
			if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
				fmt.Fprintf(stderr, "[m3tal-ops-console] HTTP server error: %v\n", serveErr)
				cancel()
			}
		}()
		fmt.Fprintf(stderr, "[m3tal-ops-console] HTTP/WS listening on %s (backend=%s)\n", cfg.ListenAddr, cfg.DefaultBackend)
	}

	shutdownHTTP := func() {
		if httpSrv != nil {
			shCtx, shCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shCancel()
			_ = httpSrv.Shutdown(shCtx)
		}
	}

	if *httpOnly {
		<-ctx.Done()
		shutdownHTTP()
		return nil
	}

	pluginH := core.NewPluginHandler(getCfg, updateCfg, auth, sessions, healthCol, audit, func() {
		cancel()
	})
	rpcErr := pluginH.ServeStdio(ctx, stdin, stdout)
	shutdownHTTP()
	return rpcErr
}

func resolveUIDir() string {
	if env := os.Getenv("M3TAL_OPS_UI_DIR"); env != "" {
		return env
	}
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(exeDir, "..", "ui", "dist"), filepath.Join(exeDir, "ui", "dist"))
	}
	candidates = append(candidates, filepath.Join("ui", "dist"), "/opt/m3tal-ops/ui/dist", "/usr/lib/m3tal/plugins/m3tal-ops-console/ui/dist")
	for _, c := range candidates {
		if info, err := os.Stat(filepath.Join(c, "index.html")); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

func defaultConfigPath() string {
	if p := os.Getenv("M3TAL_OPS_CONFIG"); p != "" {
		return p
	}
	if dir := os.Getenv("M3TAL_OPS_STATE_DIR"); dir != "" {
		return filepath.Join(dir, "config.json")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "m3tal", "ops-console", "config.json")
	}
	return "/etc/m3tal/plugins/m3tal-ops-console/config.json"
}
