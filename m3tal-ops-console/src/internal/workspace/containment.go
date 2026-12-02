package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var (
	ErrPathEscape     = errors.New("path escapes workspace root")
	ErrSymlinkEscape  = errors.New("symlink resolves outside workspace root")
	ErrInvalidRelPath = errors.New("invalid relative path")
)

// ResolveContainedPath resolves relPath inside rootDir while deterministically preventing
// directory traversal ('..') and symlink escapes outside rootDir.
func ResolveContainedPath(rootDir, relPath string, allowMissingLeaf bool) (string, error) {
	canonicalRoot, err := validateWorkspaceRootDir(rootDir)
	if err != nil {
		return "", err
	}

	trimmed, err := sanitizeRelativePath(relPath)
	if err != nil {
		return "", err
	}
	if trimmed == "" || trimmed == "." {
		return canonicalRoot, nil
	}

	parts := strings.Split(trimmed, "/")
	cur := canonicalRoot
	for idx, rawSeg := range parts {
		seg, err := sanitizePathSegment(rawSeg)
		if err != nil {
			return "", err
		}
		candidate := filepath.Join(cur, seg)
		info, err := os.Lstat(candidate)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) && allowMissingLeaf && idx == len(parts)-1 {
				return candidate, nil
			}
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(candidate)
			if err != nil {
				return "", ErrSymlinkEscape
			}
			if !isWithinRoot(canonicalRoot, resolved) {
				return "", ErrSymlinkEscape
			}
			cur = resolved
			continue
		}
		cur = candidate
	}

	// Final containment assertion
	if !isWithinRoot(canonicalRoot, cur) {
		return "", ErrPathEscape
	}
	return cur, nil
}

func isWithinRoot(canonicalRoot, target string) bool {
	rel, err := filepath.Rel(canonicalRoot, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

func validateWorkspaceRootDir(rootDir string) (string, error) {
	canonicalRoot, err := filepath.EvalSymlinks(filepath.Clean(rootDir))
	if err != nil {
		return "", fmt.Errorf("resolve workspace root: %w", err)
	}
	return canonicalRoot, nil
}

func sanitizeRelativePath(relPath string) (string, error) {
	if strings.ContainsRune(relPath, 0) {
		return "", ErrInvalidRelPath
	}
	cleaned := filepath.Clean("/" + strings.ReplaceAll(relPath, "\\", "/"))
	return strings.TrimPrefix(cleaned, "/"), nil
}

func sanitizePathSegment(seg string) (string, error) {
	if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "/\\") {
		return "", ErrPathEscape
	}
	return seg, nil
}
