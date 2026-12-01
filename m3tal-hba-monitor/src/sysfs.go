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
// root, so callers never mix absolute kernel paths with fixture paths.
func (r realSysfs) Resolve(name string) (string, error) {
	target, err := os.Readlink(r.join(name))
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(target) {
		return filepath.Clean(filepath.Join(filepath.Dir(name), target)), nil
	}
	root := filepath.Clean(r.root)
	if trimmed, found := strings.CutPrefix(filepath.Clean(target), root+"/"); found {
		return trimmed, nil
	}
	return "", errors.New("symlink target outside the sysfs root")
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
