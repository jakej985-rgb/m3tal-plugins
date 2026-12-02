package execution

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
)

// ExecutionRouter routes session creation to explicitly configured backends.
// It never silently falls back to an unisolated host shell.
type ExecutionRouter struct {
	mu       sync.RWMutex
	backends map[string]ExecutionBackend
}

// NewExecutionRouter creates an empty ExecutionRouter.
func NewExecutionRouter() *ExecutionRouter {
	return &ExecutionRouter{
		backends: make(map[string]ExecutionBackend),
	}
}

// Register adds or replaces a named ExecutionBackend.
func (r *ExecutionRouter) Register(b ExecutionBackend) {
	if b == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.backends[b.Name()] = b
}

// Resolve selects and validates the requested backend against configuration policy.
func (r *ExecutionRouter) Resolve(requested string, cfg config.Config) (ExecutionBackend, error) {
	name := requested
	if name == "" {
		name = cfg.DefaultBackend
	}
	switch name {
	case "native":
		// Always permitted if native backend probe succeeds.
	case "docker":
		if !cfg.DockerEnabled || !cfg.DockerTerminalEnabled {
			return nil, errors.New("docker terminal backend is disabled by policy")
		}
	case "docker-exec":
		if !cfg.DockerEnabled || !cfg.DockerExecEnabled {
			return nil, errors.New("docker exec is disabled by policy")
		}
	case "ssh":
		if !cfg.SSHEnabled {
			return nil, errors.New("SSH backend is disabled by policy")
		}
	default:
		return nil, fmt.Errorf("unknown execution backend %q", name)
	}

	r.mu.RLock()
	backend, ok := r.backends[name]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("execution backend %q is not registered", name)
	}
	return backend, nil
}

// ProbeAll inspects every registered backend.
func (r *ExecutionRouter) ProbeAll(ctx context.Context) []BackendStatus {
	r.mu.RLock()
	list := make([]ExecutionBackend, 0, len(r.backends))
	for _, b := range r.backends {
		list = append(list, b)
	}
	r.mu.RUnlock()

	statuses := make([]BackendStatus, 0, len(list))
	for _, b := range list {
		statuses = append(statuses, b.Probe(ctx))
	}
	return statuses
}
