package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution/docker"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/health"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/ssh"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/terminal"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/websocket"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/workspace"
)

type ctxKeyPrincipal struct{}

// Dependencies bundles all subsystems exposed over HTTP/WebSocket.
type Dependencies struct {
	CfgFn      func() config.Config
	Auth       *security.AuthManager
	Audit      *security.AuditLogger
	Sessions   *terminal.SessionManager
	WS         *websocket.Server
	Workspaces *workspace.Service
	SSHProf    *ssh.ProfileStore
	SSHKeys    *ssh.KeyStore
	KnownHosts *ssh.KnownHostsStore
	Docker     *docker.Adapter
	Health     *health.Collector
	UIDir      string
}

// Server exposes versioned HTTP REST and WebSocket endpoints.
type Server struct {
	deps    Dependencies
	handler http.Handler
}

// NewServer constructs the versioned HTTP mux and middleware stack.
func NewServer(deps Dependencies) *Server {
	s := &Server{deps: deps}
	mux := http.NewServeMux()

	// Public unauthenticated liveness/version endpoints (no secrets or PII).
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	mux.HandleFunc("GET /api/v1/version", s.handleVersion)

	// Ticket exchange & logout
	mux.HandleFunc("POST /api/v1/auth/exchange", s.handleAuthExchange)
	mux.HandleFunc("POST /api/v1/auth/logout", s.withAuth(s.handleLogout))
	mux.HandleFunc("POST /api/v1/auth/ws-nonce", s.withAuth(s.handleWSNonce))
	mux.HandleFunc("GET /api/v1/auth/me", s.withAuth(s.handleAuthMe))

	// WebSocket terminal endpoint (authenticates via cookie or Sec-WebSocket-Protocol nonce)
	if deps.WS != nil {
		mux.Handle("/api/v1/ws/terminal", deps.WS)
	}

	// Sessions
	mux.HandleFunc("GET /api/v1/sessions", s.withAuth(s.handleListSessions))
	mux.HandleFunc("POST /api/v1/sessions", s.withAuth(s.handleCreateSession))
	mux.HandleFunc("POST /api/v1/sessions/{id}/resize", s.withAuth(s.handleResizeSession))
	mux.HandleFunc("POST /api/v1/sessions/{id}/rename", s.withAuth(s.handleRenameSession))
	mux.HandleFunc("DELETE /api/v1/sessions/{id}", s.withAuth(s.handleCloseSession))

	// Workspaces & files
	mux.HandleFunc("GET /api/v1/workspaces", s.withAuthCap(security.CapWorkspaceRead, s.handleListWorkspaces))
	mux.HandleFunc("GET /api/v1/workspaces/{id}/list", s.withAuthCap(security.CapWorkspaceRead, s.handleWorkspaceList))
	mux.HandleFunc("GET /api/v1/workspaces/{id}/file", s.withAuthCap(security.CapWorkspaceRead, s.handleWorkspaceReadFile))
	mux.HandleFunc("PUT /api/v1/workspaces/{id}/file", s.withAuthCap(security.CapWorkspaceWrite, s.handleWorkspaceWriteFile))
	mux.HandleFunc("GET /api/v1/workspaces/{id}/download", s.withAuthCap(security.CapWorkspaceRead, s.handleWorkspaceDownload))
	mux.HandleFunc("POST /api/v1/workspaces/{id}/upload", s.withAuthCap(security.CapWorkspaceWrite, s.handleWorkspaceUpload))

	// SSH Host Access (disabled by default)
	mux.HandleFunc("GET /api/v1/ssh/profiles", s.withAuthCap(security.CapSSHConnect, s.handleSSHListProfiles))
	mux.HandleFunc("POST /api/v1/ssh/profiles", s.withAuthCap(security.CapSSHKeysManage, s.handleSSHUpsertProfile))
	mux.HandleFunc("DELETE /api/v1/ssh/profiles/{id}", s.withAuthCap(security.CapSSHKeysManage, s.handleSSHDeleteProfile))
	mux.HandleFunc("GET /api/v1/ssh/keys", s.withAuthCap(security.CapSSHConnect, s.handleSSHListKeys))
	mux.HandleFunc("POST /api/v1/ssh/keys/generate", s.withAuthCap(security.CapSSHKeysManage, s.handleSSHGenerateKey))
	mux.HandleFunc("POST /api/v1/ssh/keys/import", s.withAuthCap(security.CapSSHKeysManage, s.handleSSHImportKey))
	mux.HandleFunc("POST /api/v1/ssh/keys/{id}/rotate", s.withAuthCap(security.CapSSHKeysManage, s.handleSSHRotateKey))
	mux.HandleFunc("DELETE /api/v1/ssh/keys/{id}", s.withAuthCap(security.CapSSHKeysManage, s.handleSSHRevokeKey))
	mux.HandleFunc("GET /api/v1/ssh/known-hosts", s.withAuthCap(security.CapSSHConnect, s.handleSSHListKnownHosts))
	mux.HandleFunc("POST /api/v1/ssh/known-hosts", s.withAuthCap(security.CapSSHKeysManage, s.handleSSHApproveHostKey))
	mux.HandleFunc("DELETE /api/v1/ssh/known-hosts", s.withAuthCap(security.CapSSHKeysManage, s.handleSSHDeleteKnownHost))

	// Docker Operations (disabled by default; read-only first)
	mux.HandleFunc("GET /api/v1/docker/containers", s.withAuthCap(security.CapDockerRead, s.handleDockerList))
	mux.HandleFunc("GET /api/v1/docker/containers/{id}", s.withAuthCap(security.CapDockerRead, s.handleDockerInspect))
	mux.HandleFunc("GET /api/v1/docker/containers/{id}/logs", s.withAuthCap(security.CapDockerRead, s.handleDockerLogs))
	mux.HandleFunc("POST /api/v1/docker/containers/{id}/{action}", s.withAuthCap(security.CapDockerLifecycle, s.handleDockerLifecycle))

	// Audit log inspection (admin)
	mux.HandleFunc("GET /api/v1/audit", s.withAuth(s.handleListAudit))

	if deps.UIDir != "" {
		if info, err := os.Stat(filepath.Join(deps.UIDir, "index.html")); err == nil && !info.IsDir() {
			mux.Handle("/", newStaticUIHandler(deps.UIDir))
		}
	}

	s.handler = s.corsMiddleware(s.basePathMiddleware(mux))
	return s
}

func newStaticUIHandler(uiDir string) http.Handler {
	dir := http.Dir(uiDir)
	fs := http.FileServer(dir)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "API endpoint not found")
			return
		}
		clean := filepath.Clean("/" + r.URL.Path)
		if f, err := dir.Open(clean); err == nil {
			info, statErr := f.Stat()
			_ = f.Close()
			if statErr == nil && !info.IsDir() {
				fs.ServeHTTP(w, r)
				return
			}
		}
		http.ServeFile(w, r, filepath.Join(uiDir, "index.html"))
	})
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) basePathMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bp := strings.TrimSuffix(s.deps.CfgFn().BasePath, "/")
		if bp != "" && bp != "/" && strings.HasPrefix(r.URL.Path, bp+"/") {
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(r.URL.Path, bp)
			next.ServeHTTP(w, r2)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" {
			if !security.CheckOrigin(r, s.deps.CfgFn().AllowedOrigins) {
				writeError(w, http.StatusForbidden, "ORIGIN_FORBIDDEN", "origin not allowed")
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip := security.ClientIP(r)
		if !s.deps.Auth.AllowRateLimit("http:" + ip) {
			writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "too many requests")
			return
		}
		p, err := s.deps.Auth.AuthenticateRequest(r)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyPrincipal{}, p)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) withAuthCap(cap security.Capability, next http.HandlerFunc) http.HandlerFunc {
	return s.withAuth(func(w http.ResponseWriter, r *http.Request) {
		p := principalFromCtx(r)
		if ok, reason := security.Authorize(p, cap, s.deps.CfgFn()); !ok {
			writeError(w, http.StatusForbidden, "FORBIDDEN", reason)
			return
		}
		next(w, r)
	})
}

func principalFromCtx(r *http.Request) security.Principal {
	p, _ := r.Context().Value(ctxKeyPrincipal{}).(security.Principal)
	return p
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	rep := s.deps.Health.Collect(r.Context())
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"name":    "m3tal-ops-console",
		"version": health.Version,
		"api":     "v1",
	})
}

func (s *Server) handleAuthExchange(w http.ResponseWriter, r *http.Request) {
	ip := security.ClientIP(r)
	if !s.deps.Auth.AllowRateLimit("exchange:" + ip) {
		writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "too many auth exchanges")
		return
	}
	var req struct {
		Ticket string `json:"ticket"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
		return
	}
	cfg := s.deps.CfgFn()
	ttl := time.Duration(cfg.MaxDurationMinutes) * time.Minute
	sessTok, wsNonce, principal, err := s.deps.Auth.ExchangeTicket(req.Ticket, ttl)
	if err != nil {
		s.logAuth("auth.exchange", "", ip, "deny", err.Error())
		writeError(w, http.StatusUnauthorized, "INVALID_TICKET", err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     security.OpsSessionCookieName,
		Value:    sessTok,
		Path:     "/",
		HttpOnly: true,
		Secure:   cfg.TLSCertFile != "",
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(ttl.Seconds()),
	})
	s.logAuth("auth.exchange", principal.Subject, ip, "allow", "")
	writeJSON(w, http.StatusOK, map[string]any{
		"token":     sessTok,
		"ws_nonce":  wsNonce,
		"principal": principal,
	})
}

func (s *Server) handleWSNonce(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	nonce, err := s.deps.Auth.IssueWSNonce(p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "NONCE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ws_nonce": nonce})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	s.deps.Auth.RevokeToken(r)
	http.SetCookie(w, &http.Cookie{
		Name:     security.OpsSessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	s.logAuth("auth.logout", p.Subject, security.ClientIP(r), "allow", "")
	writeJSON(w, http.StatusOK, map[string]bool{"logged_out": true})
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	cfg := s.deps.CfgFn()
	p := principalFromCtx(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"principal":               p,
		"default_backend":         cfg.DefaultBackend,
		"ssh_enabled":             cfg.SSHEnabled,
		"docker_enabled":          cfg.DockerEnabled,
		"docker_terminal_enabled": cfg.DockerTerminalEnabled,
		"docker_lifecycle_enabled": cfg.DockerLifecycleEnabled,
		"docker_exec_enabled":     cfg.DockerExecEnabled,
		"workspaces_count":        len(s.deps.Workspaces.ListProfiles()),
	})
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"sessions": s.deps.Sessions.ListForPrincipal(p),
	})
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	var req terminal.CreateRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid session request")
		return
	}

	requiredCap := security.CapTerminalNative
	switch req.Backend {
	case "docker":
		requiredCap = security.CapTerminalDocker
	case "docker-exec":
		requiredCap = security.CapDockerExec
	case "ssh":
		requiredCap = security.CapSSHConnect
	}
	if ok, reason := security.Authorize(p, requiredCap, s.deps.CfgFn()); !ok {
		writeError(w, http.StatusForbidden, "FORBIDDEN", reason)
		return
	}
	if len(req.WorkspaceIDs) > 0 {
		if ok, reason := security.Authorize(p, security.CapWorkspaceRead, s.deps.CfgFn()); !ok {
			writeError(w, http.StatusForbidden, "FORBIDDEN", reason)
			return
		}
	}

	sess, err := s.deps.Sessions.CreateSession(r.Context(), p, req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "SESSION_CREATE_FAILED", err.Error())
		return
	}
	nonce, _ := s.deps.Auth.IssueWSNonce(p)
	writeJSON(w, http.StatusCreated, map[string]any{
		"session":  sess.Summary(),
		"ws_nonce": nonce,
	})
}

func (s *Server) handleResizeSession(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	sess, err := s.deps.Sessions.GetAuthorized(r.PathValue("id"), p)
	if err != nil {
		writeError(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	var req struct {
		Cols uint16 `json:"cols"`
		Rows uint16 `json:"rows"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid resize payload")
		return
	}
	if err := sess.Resize(req.Cols, req.Rows); err != nil {
		writeError(w, http.StatusBadRequest, "RESIZE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sess.Summary())
}

func (s *Server) handleRenameSession(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	sess, err := s.deps.Sessions.GetAuthorized(r.PathValue("id"), p)
	if err != nil {
		writeError(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	var req struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid rename payload")
		return
	}
	title := strings.TrimSpace(req.Title)
	if title == "" || len(title) > 64 {
		writeError(w, http.StatusBadRequest, "INVALID_TITLE", "title must be 1..64 characters")
		return
	}
	sess.SetTitle(title)
	writeJSON(w, http.StatusOK, sess.Summary())
}

func (s *Server) handleCloseSession(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	if err := s.deps.Sessions.CloseSession(r.PathValue("id"), p); err != nil {
		writeError(w, http.StatusForbidden, "CLOSE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"closed": true})
}

func (s *Server) handleListWorkspaces(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"workspaces": s.deps.Workspaces.ListProfiles()})
}

func (s *Server) handleWorkspaceList(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	res, err := s.deps.Workspaces.ListDir(p.Subject, r.PathValue("id"), r.URL.Query().Get("path"), r.URL.Query().Get("filter"), offset, limit)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, workspace.ErrPathEscape) || errors.Is(err, workspace.ErrSymlinkEscape) {
			status = http.StatusForbidden
		}
		writeError(w, status, "WORKSPACE_LIST_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleWorkspaceReadFile(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	fc, err := s.deps.Workspaces.ReadFile(p.Subject, r.PathValue("id"), r.URL.Query().Get("path"))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, workspace.ErrPathEscape) || errors.Is(err, workspace.ErrSymlinkEscape) {
			status = http.StatusForbidden
		}
		writeError(w, status, "WORKSPACE_READ_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, fc)
}

func (s *Server) handleWorkspaceWriteFile(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	var req struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	maxBody := s.deps.CfgFn().MaxFileViewBytes + 4096
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBody)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "invalid file write payload")
		return
	}
	if err := s.deps.Workspaces.WriteFile(p.Subject, r.PathValue("id"), req.Path, req.Content); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, workspace.ErrWorkspaceReadOnly) || errors.Is(err, workspace.ErrPathEscape) || errors.Is(err, workspace.ErrSymlinkEscape) {
			status = http.StatusForbidden
		}
		writeError(w, status, "WORKSPACE_WRITE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"saved": true})
}

func (s *Server) handleWorkspaceDownload(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	rawID := r.PathValue("id")
	wsID, err := sanitizeWorkspaceID(rawID)
	if err != nil {
		writeError(w, http.StatusForbidden, "DOWNLOAD_FAILED", err.Error())
		return
	}
	rawPath := r.URL.Query().Get("path")
	cleanRel, err := sanitizeWorkspaceRelPath(rawPath)
	if err != nil {
		writeError(w, http.StatusForbidden, "DOWNLOAD_FAILED", err.Error())
		return
	}
	f, info, err := s.deps.Workspaces.OpenDownload(p.Subject, wsID, cleanRel)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, workspace.ErrPathEscape) || errors.Is(err, workspace.ErrSymlinkEscape) {
			status = http.StatusForbidden
		}
		writeError(w, status, "DOWNLOAD_FAILED", err.Error())
		return
	}
	defer f.Close()
	safeName := filepath.Base(info.Name())
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", safeName))
	http.ServeContent(w, r, safeName, info.ModTime(), f)
}

func (s *Server) handleWorkspaceUpload(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_MULTIPART", err.Error())
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "MISSING_FILE", err.Error())
		return
	}
	defer file.Close()
	n, err := s.deps.Workspaces.SaveUpload(r.Context(), p.Subject, r.PathValue("id"), r.FormValue("dir"), header.Filename, file)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, workspace.ErrWorkspaceReadOnly) || errors.Is(err, workspace.ErrPathEscape) || errors.Is(err, workspace.ErrSymlinkEscape) {
			status = http.StatusForbidden
		}
		writeError(w, status, "UPLOAD_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"uploaded": true, "bytes": n})
}

func (s *Server) handleSSHListProfiles(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"profiles": s.deps.SSHProf.List()})
}

func (s *Server) handleSSHUpsertProfile(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	var prof ssh.Profile
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&prof); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	saved, err := s.deps.SSHProf.Upsert(prof)
	if err != nil {
		writeError(w, http.StatusBadRequest, "SSH_PROFILE_INVALID", err.Error())
		return
	}
	s.deps.Audit.Log(security.AuditEvent{Category: "ssh", Action: "profile.upsert", Actor: p.Subject, Target: saved.ID, Outcome: "allow"})
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleSSHDeleteProfile(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	id := r.PathValue("id")
	if err := s.deps.SSHProf.Delete(id); err != nil {
		writeError(w, http.StatusInternalServerError, "SSH_PROFILE_DELETE_FAILED", err.Error())
		return
	}
	s.deps.Audit.Log(security.AuditEvent{Category: "ssh", Action: "profile.delete", Actor: p.Subject, Target: id, Outcome: "allow"})
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleSSHListKeys(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"keys": s.deps.SSHKeys.List()})
}

func (s *Server) handleSSHGenerateKey(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 2048)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	meta, err := s.deps.SSHKeys.GenerateEd25519(req.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, "SSH_KEY_GEN_FAILED", err.Error())
		return
	}
	s.deps.Audit.Log(security.AuditEvent{Category: "ssh", Action: "key.generate", Actor: p.Subject, Target: meta.ID, Outcome: "allow"})
	writeJSON(w, http.StatusCreated, meta)
}

func (s *Server) handleSSHImportKey(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	var req struct {
		Name       string `json:"name"`
		PrivatePEM string `json:"private_pem"`
		Passphrase string `json:"passphrase"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	meta, err := s.deps.SSHKeys.ImportPrivateKey(req.Name, []byte(req.PrivatePEM), req.Passphrase)
	if err != nil {
		writeError(w, http.StatusBadRequest, "SSH_KEY_IMPORT_FAILED", err.Error())
		return
	}
	s.deps.Audit.Log(security.AuditEvent{Category: "ssh", Action: "key.import", Actor: p.Subject, Target: meta.ID, Outcome: "allow"})
	writeJSON(w, http.StatusCreated, meta)
}

func (s *Server) handleSSHRotateKey(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	id := r.PathValue("id")
	meta, err := s.deps.SSHKeys.RotateKey(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, "SSH_KEY_ROTATE_FAILED", err.Error())
		return
	}
	s.deps.Audit.Log(security.AuditEvent{Category: "ssh", Action: "key.rotate", Actor: p.Subject, Target: id, Outcome: "allow"})
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) handleSSHRevokeKey(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	id := r.PathValue("id")
	if err := s.deps.SSHKeys.RevokeKey(id); err != nil {
		writeError(w, http.StatusBadRequest, "SSH_KEY_REVOKE_FAILED", err.Error())
		return
	}
	s.deps.Audit.Log(security.AuditEvent{Category: "ssh", Action: "key.revoke", Actor: p.Subject, Target: id, Outcome: "allow"})
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func (s *Server) handleSSHListKnownHosts(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"known_hosts": s.deps.KnownHosts.List()})
}

func (s *Server) handleSSHApproveHostKey(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	var req struct {
		HostPort  string `json:"host_port"`
		PublicKey string `json:"public_key"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	entry, err := s.deps.KnownHosts.Approve(req.HostPort, req.PublicKey, p.Subject)
	if err != nil {
		writeError(w, http.StatusBadRequest, "KNOWN_HOST_INVALID", err.Error())
		return
	}
	s.deps.Audit.Log(security.AuditEvent{Category: "ssh", Action: "known_host.approve", Actor: p.Subject, Target: req.HostPort, Outcome: "allow"})
	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) handleSSHDeleteKnownHost(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	hostPort := strings.TrimSpace(r.URL.Query().Get("host_port"))
	if hostPort == "" {
		writeError(w, http.StatusBadRequest, "MISSING_HOST_PORT", "host_port query parameter is required")
		return
	}
	if err := s.deps.KnownHosts.Remove(hostPort); err != nil {
		writeError(w, http.StatusInternalServerError, "KNOWN_HOST_DELETE_FAILED", err.Error())
		return
	}
	s.deps.Audit.Log(security.AuditEvent{Category: "ssh", Action: "known_host.remove", Actor: p.Subject, Target: hostPort, Outcome: "allow"})
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleDockerList(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	list, err := s.deps.Docker.ListContainers(r.Context(), p.Subject)
	if err != nil {
		writeError(w, http.StatusBadGateway, "DOCKER_LIST_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"containers": list})
}

func (s *Server) handleDockerInspect(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	data, err := s.deps.Docker.InspectContainer(r.Context(), p.Subject, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadGateway, "DOCKER_INSPECT_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *Server) handleDockerLogs(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	tail, _ := strconv.Atoi(r.URL.Query().Get("tail"))
	logs, err := s.deps.Docker.ContainerLogs(r.Context(), p.Subject, r.PathValue("id"), tail)
	if err != nil {
		writeError(w, http.StatusBadGateway, "DOCKER_LOGS_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"logs": logs})
}

func (s *Server) handleDockerLifecycle(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	var req struct {
		Confirm bool `json:"confirm"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "invalid request payload")
		return
	}
	id := r.PathValue("id")
	action := r.PathValue("action")
	if err := s.deps.Docker.LifecycleAction(r.Context(), p.Subject, id, action, req.Confirm); err != nil {
		status := http.StatusForbidden
		if !errors.Is(err, docker.ErrDockerDisabled) &&
			!errors.Is(err, docker.ErrDockerLifecycleDisabled) &&
			!errors.Is(err, docker.ErrConfirmationRequired) &&
			!errors.Is(err, docker.ErrTargetNotAllowlisted) {
			status = http.StatusBadGateway
		}
		writeError(w, status, "DOCKER_LIFECYCLE_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "container": id, "action": action})
}

func (s *Server) handleListAudit(w http.ResponseWriter, r *http.Request) {
	p := principalFromCtx(r)
	if p.Role != security.RoleAdmin {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "admin role required to inspect audit stream")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 100
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": s.deps.Audit.Recent(limit)})
}

func (s *Server) logAuth(action, actor, ip, outcome, reason string) {
	if s.deps.Audit == nil {
		return
	}
	s.deps.Audit.Log(security.AuditEvent{
		Category: "auth",
		Action:   action,
		Actor:    actor,
		SourceIP: ip,
		Outcome:  outcome,
		Reason:   reason,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": msg,
		},
	})
}

var workspaceIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func sanitizeWorkspaceID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if !workspaceIDPattern.MatchString(id) || strings.Contains(id, "..") {
		return "", errors.New("invalid workspace id")
	}
	return id, nil
}

func sanitizeWorkspaceRelPath(raw string) (string, error) {
	rel := strings.TrimPrefix(strings.TrimSpace(raw), "/")
	if rel == "" || strings.ContainsRune(rel, 0) || strings.Contains(rel, "..") {
		return "", errors.New("invalid workspace file path")
	}
	return rel, nil
}
