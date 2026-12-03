package main

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// maxAttributeBytes bounds every sysfs read. Kernel attributes are tiny, and a
// surprising or stuck file must not turn one collection pass into a large
// allocation.
const maxAttributeBytes = 4096

// Read states reported for a source or a single attribute. They stay distinct
// on purpose: "could not read because of permissions", "the kernel does not
// expose this" and "not supported here" mean different things to an operator.
const (
	stateOK               = "ok"
	stateMissing          = "missing"
	statePermissionDenied = "permission_denied"
	stateMalformed        = "malformed"
	stateUnsupported      = "unsupported"
	stateError            = "error"
	stateTruncated        = "truncated"
)

// sysfsReader is the read-only view of sysfs that discovery needs. The daemon
// reads the real tree; tests supply fixture trees, including failures.
type sysfsReader interface {
	ReadFile(name string) ([]byte, error)
	ReadDirNames(name string) ([]string, error)
	Resolve(name string) (string, error)
}

// realSysfs reads the sysfs tree mounted at root using paths relative to it.
type realSysfs struct {
	root string
}

func (r realSysfs) join(name string) string {
	return filepath.Join(r.root, name)
}

// ReadFile reads one attribute, stopping at maxAttributeBytes.
func (r realSysfs) ReadFile(name string) ([]byte, error) {
	file, err := os.Open(r.join(name))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, maxAttributeBytes))
}

// ReadDirNames lists one sysfs directory.
func (r realSysfs) ReadDirNames(name string) ([]string, error) {
	entries, err := os.ReadDir(r.join(name))
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names, nil
}

// Resolve follows one symlink and returns the target relative to the sysfs
// root, so callers never mix absolute kernel paths with fixture paths. sysfs
// stores a link target relative to the directory that physically holds the
// link, not relative to the /class path used to reach it: resolving
// class/block/sda/device must first follow the class symlink to
// devices/.../block/sda and then apply the stored target. Resolving the parent
// through the filesystem keeps both the attribute directory and the target
// basename correct.
func (r realSysfs) Resolve(name string) (string, error) {
	full := r.join(name)
	parent, err := filepath.EvalSymlinks(filepath.Dir(full))
	if err != nil {
		return "", err
	}
	target, err := os.Readlink(full)
	if err != nil {
		return "", err
	}
	resolved := target
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(parent, resolved)
	}
	resolved = filepath.Clean(resolved)
	// Follow a link to a link when the target exists. A dangling target stays
	// lexical so callers still get its basename and can report the missing
	// attribute instead of treating the link itself as absent.
	if final, evalErr := filepath.EvalSymlinks(resolved); evalErr == nil {
		resolved = final
	}
	root, err := filepath.EvalSymlinks(filepath.Clean(r.root))
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", errors.New("symlink target outside the sysfs root")
	}
	return filepath.ToSlash(relative), nil
}

// stateForError maps a sysfs error onto the state reported to Core.
func stateForError(err error) string {
	switch {
	case err == nil:
		return stateOK
	case errors.Is(err, fs.ErrNotExist):
		return stateMissing
	case errors.Is(err, fs.ErrPermission):
		return statePermissionDenied
	default:
		return stateError
	}
}

// Field is one sysfs-derived value together with the state of its read. An
// unavailable value keeps State set and Value empty, so a caller can never
// mistake it for a real empty string or a zero.
type Field struct {
	Value string `json:"value,omitempty"`
	State string `json:"state"`
}

// Available reports whether the field was read successfully.
func (f Field) Available() bool {
	return f.State == stateOK
}

// readField reads one attribute, trimming the newline sysfs appends and
// flagging values that fail validation instead of passing them on.
func readField(reader sysfsReader, name string, validate func(string) bool) Field {
	data, err := reader.ReadFile(name)
	if err != nil {
		return Field{State: stateForError(err)}
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return Field{State: stateMissing}
	}
	if validate != nil && !validate(value) {
		return Field{State: stateMalformed}
	}
	return Field{Value: value, State: stateOK}
}

// hexValue reports whether value is exactly digits long and made of hex digits,
// the form sysfs uses for PCI identity attributes.
func hexValue(value string, digits int) bool {
	if len(value) != digits {
		return false
	}
	for _, char := range value {
		switch {
		case char >= '0' && char <= '9':
		case char >= 'a' && char <= 'f':
		case char >= 'A' && char <= 'F':
		default:
			return false
		}
	}
	return true
}
