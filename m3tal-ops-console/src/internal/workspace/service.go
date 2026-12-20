package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
)

var (
	ErrWorkspaceNotFound = errors.New("workspace profile not found or disabled")
	ErrWorkspaceReadOnly = errors.New("workspace is read-only")
	ErrFileTooLarge      = errors.New("file exceeds configured size limit")
	ErrBinaryFile        = errors.New("binary file cannot be edited as UTF-8 text")
)

// FileEntry describes an entry in a workspace directory listing.
type FileEntry struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	IsDir   bool      `json:"is_dir"`
	Size    int64     `json:"size"`
	Mode    string    `json:"mode"`
	ModTime time.Time `json:"mod_time"`
}

// ListResult returns paginated directory entries and breadcrumb segments.
type ListResult struct {
	ProfileID   string      `json:"profile_id"`
	Mode        string      `json:"mode"`
	CurrentPath string      `json:"current_path"`
	Breadcrumbs []string    `json:"breadcrumbs"`
	Total       int         `json:"total"`
	Offset      int         `json:"offset"`
	Limit       int         `json:"limit"`
	Entries     []FileEntry `json:"entries"`
}

// FileContent represents a safe UTF-8 text file payload for viewing/editing.
type FileContent struct {
	ProfileID string    `json:"profile_id"`
	Path      string    `json:"path"`
	Mode      string    `json:"mode"`
	Size      int64     `json:"size"`
	ModTime   time.Time `json:"mod_time"`
	Content   string    `json:"content"`
}

// Service manages authorized workspace browsing, editing, and bounded file transfers.
type Service struct {
	cfgFn func() config.Config
	audit *security.AuditLogger
}

// NewService constructs a workspace Service.
func NewService(cfgFn func() config.Config, audit *security.AuditLogger) *Service {
	return &Service{cfgFn: cfgFn, audit: audit}
}

// ListProfiles returns enabled workspace profiles (without leaking host paths to non-admins if needed,
// though profile names/IDs/modes are shown).
func (s *Service) ListProfiles() []config.WorkspaceProfile {
	cfg := s.cfgFn()
	var out []config.WorkspaceProfile
	for _, ws := range cfg.Workspaces {
		if ws.Enabled {
			out = append(out, ws)
		}
	}
	if out == nil {
		return []config.WorkspaceProfile{}
	}
	return out
}

func (s *Service) getProfile(id string) (config.WorkspaceProfile, config.Config, error) {
	cfg := s.cfgFn()
	for _, ws := range cfg.Workspaces {
		if ws.ID == id && ws.Enabled {
			return ws, cfg, nil
		}
	}
	return config.WorkspaceProfile{}, cfg, ErrWorkspaceNotFound
}

// ListDir returns filtered, paginated entries inside an authorized workspace.
func (s *Service) ListDir(actor, profileID, relPath, filter string, offset, limit int) (ListResult, error) {
	ws, _, err := s.getProfile(profileID)
	if err != nil {
		return ListResult{}, err
	}
	resolved, err := ResolveContainedPath(ws.RootPath, relPath, false)
	if err != nil {
		s.logAudit("workspace.list", actor, profileID+":"+relPath, "deny", err.Error(), nil)
		return ListResult{}, err
	}
	entries, err := os.ReadDir(resolved)
	if err != nil {
		return ListResult{}, err
	}

	filterLower := strings.ToLower(strings.TrimSpace(filter))
	items := make([]FileEntry, 0, len(entries))
	cleanRel := strings.TrimPrefix(filepath.Clean("/"+relPath), "/")
	if cleanRel == "." {
		cleanRel = ""
	}

	for _, e := range entries {
		if filterLower != "" && !strings.Contains(strings.ToLower(e.Name()), filterLower) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		entryRel := e.Name()
		if cleanRel != "" {
			entryRel = cleanRel + "/" + e.Name()
		}
		items = append(items, FileEntry{
			Name:    e.Name(),
			Path:    entryRel,
			IsDir:   e.IsDir(),
			Size:    info.Size(),
			Mode:    info.Mode().String(),
			ModTime: info.ModTime().UTC(),
		})
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		return items[i].Name < items[j].Name
	})

	total := len(items)
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}

	var crumbs []string
	if cleanRel != "" {
		crumbs = strings.Split(cleanRel, "/")
	}

	s.logAudit("workspace.list", actor, profileID+":"+cleanRel, "allow", "", map[string]any{"count": end - offset})
	return ListResult{
		ProfileID:   ws.ID,
		Mode:        ws.Mode,
		CurrentPath: cleanRel,
		Breadcrumbs: crumbs,
		Total:       total,
		Offset:      offset,
		Limit:       limit,
		Entries:     items[offset:end],
	}, nil
}

// ReadFile reads a bounded UTF-8 file inside an authorized workspace.
func (s *Service) ReadFile(actor, profileID, relPath string) (FileContent, error) {
	ws, cfg, err := s.getProfile(profileID)
	if err != nil {
		return FileContent{}, err
	}
	resolved, err := ResolveContainedPath(ws.RootPath, relPath, false)
	if err != nil {
		s.logAudit("workspace.read", actor, profileID+":"+relPath, "deny", err.Error(), nil)
		return FileContent{}, err
	}
	f, err := os.OpenFile(resolved, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return FileContent{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return FileContent{}, err
	}
	if info.IsDir() {
		return FileContent{}, errors.New("target is a directory")
	}
	if info.Size() > cfg.MaxFileViewBytes {
		return FileContent{}, fmt.Errorf("%w (max %d bytes)", ErrFileTooLarge, cfg.MaxFileViewBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, cfg.MaxFileViewBytes+1))
	if err != nil {
		return FileContent{}, err
	}
	if int64(len(data)) > cfg.MaxFileViewBytes {
		return FileContent{}, fmt.Errorf("%w (max %d bytes)", ErrFileTooLarge, cfg.MaxFileViewBytes)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return FileContent{}, ErrBinaryFile
	}

	s.logAudit("workspace.read", actor, profileID+":"+relPath, "allow", "", map[string]any{"bytes": len(data)})
	return FileContent{
		ProfileID: ws.ID,
		Path:      relPath,
		Mode:      ws.Mode,
		Size:      info.Size(),
		ModTime:   info.ModTime().UTC(),
		Content:   string(data),
	}, nil
}

// WriteFile atomically writes UTF-8 text to a RW workspace file.
func (s *Service) WriteFile(actor, profileID, relPath, content string) error {
	ws, cfg, err := s.getProfile(profileID)
	if err != nil {
		return err
	}
	if ws.Mode != "rw" {
		s.logAudit("workspace.write", actor, profileID+":"+relPath, "deny", "workspace is read-only", nil)
		return ErrWorkspaceReadOnly
	}
	if int64(len(content)) > cfg.MaxFileViewBytes {
		return fmt.Errorf("%w (max %d bytes)", ErrFileTooLarge, cfg.MaxFileViewBytes)
	}
	resolved, err := ResolveContainedPath(ws.RootPath, relPath, true)
	if err != nil {
		s.logAudit("workspace.write", actor, profileID+":"+relPath, "deny", err.Error(), nil)
		return err
	}

	dir := filepath.Dir(resolved)
	tmp, err := os.CreateTemp(dir, ".m3tal-ops-edit-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			if rmErr := os.Remove(tmpName); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				fmt.Fprintf(os.Stderr, "[m3tal-ops-console] remove temp %s: %v\n", tmpName, rmErr)
			}
		}
	}()

	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, resolved); err != nil {
		return err
	}
	cleanup = false

	s.logAudit("workspace.write", actor, profileID+":"+relPath, "allow", "", map[string]any{"bytes": len(content)})
	return nil
}

// OpenDownload opens a contained file for bounded streaming download.
func (s *Service) OpenDownload(actor, profileID, relPath string) (*os.File, os.FileInfo, error) {
	ws, _, err := s.getProfile(profileID)
	if err != nil {
		return nil, nil, err
	}
	resolved, err := ResolveContainedPath(ws.RootPath, relPath, false)
	if err != nil {
		s.logAudit("workspace.download", actor, profileID+":"+relPath, "deny", err.Error(), nil)
		return nil, nil, err
	}
	f, err := os.OpenFile(resolved, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if info.IsDir() {
		_ = f.Close()
		return nil, nil, errors.New("cannot download directory")
	}
	s.logAudit("workspace.download", actor, profileID+":"+relPath, "allow", "", map[string]any{"bytes": info.Size()})
	return f, info, nil
}

// SaveUpload streams an upload into a RW workspace while enforcing size limits and cleaning up partial files on cancel.
func (s *Service) SaveUpload(ctx context.Context, actor, profileID, relDir, filename string, r io.Reader) (int64, error) {
	ws, cfg, err := s.getProfile(profileID)
	if err != nil {
		return 0, err
	}
	if ws.Mode != "rw" {
		s.logAudit("workspace.upload", actor, profileID+":"+relDir, "deny", "workspace is read-only", nil)
		return 0, ErrWorkspaceReadOnly
	}
	cleanName := filepath.Base(strings.TrimSpace(filename))
	if cleanName == "" || cleanName == "." || cleanName == ".." || strings.ContainsAny(cleanName, "/\\\x00") {
		return 0, ErrInvalidRelPath
	}

	targetRel := cleanName
	if strings.TrimSpace(relDir) != "" && relDir != "." && relDir != "/" {
		targetRel = strings.TrimSuffix(relDir, "/") + "/" + cleanName
	}

	resolved, err := ResolveContainedPath(ws.RootPath, targetRel, true)
	if err != nil {
		s.logAudit("workspace.upload", actor, profileID+":"+targetRel, "deny", err.Error(), nil)
		return 0, err
	}

	tmp, err := os.CreateTemp(filepath.Dir(resolved), ".m3tal-ops-upload-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			if rmErr := os.Remove(tmpName); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
				fmt.Fprintf(os.Stderr, "[m3tal-ops-console] remove temp %s: %v\n", tmpName, rmErr)
			}
		}
	}()

	limited := io.LimitReader(r, cfg.MaxFileUploadBytes+1)
	buf := make([]byte, 32*1024)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			_ = tmp.Close()
			return written, err
		}
		n, readErr := limited.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > cfg.MaxFileUploadBytes {
				_ = tmp.Close()
				return written, fmt.Errorf("%w (max %d bytes)", ErrFileTooLarge, cfg.MaxFileUploadBytes)
			}
			if _, werr := tmp.Write(buf[:n]); werr != nil {
				_ = tmp.Close()
				return written, werr
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = tmp.Close()
			return written, readErr
		}
	}

	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return written, err
	}
	if err := tmp.Close(); err != nil {
		return written, err
	}
	if err := os.Rename(tmpName, resolved); err != nil {
		return written, err
	}
	cleanup = false
	s.logAudit("workspace.upload", actor, profileID+":"+targetRel, "allow", "", map[string]any{"bytes": written})
	return written, nil
}

func (s *Service) logAudit(action, actor, target, outcome, reason string, meta map[string]any) {
	if s.audit == nil {
		return
	}
	s.audit.Log(security.AuditEvent{
		Category: "workspace",
		Action:   action,
		Actor:    actor,
		Target:   target,
		Outcome:  outcome,
		Reason:   reason,
		Metadata: meta,
	})
}
