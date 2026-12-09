package websocket

import (
	"encoding/json"
	"errors"
	"fmt"
	"syscall"
)

const (
	ProtocolVersion = "m3tal-ops.v1"
	BinaryFrameData = byte(0x01)
	MaxFrameBytes   = 64 * 1024
)

// ControlFrame represents a JSON control message over WebSocket.
type ControlFrame struct {
	Version string `json:"version,omitempty"`
	Type    string `json:"type"` // resize, signal, heartbeat, pong, status, error, close, input
	Cols    uint16 `json:"cols,omitempty"`
	Rows    uint16 `json:"rows,omitempty"`
	Signal  string `json:"signal,omitempty"`
	State   string `json:"state,omitempty"`
	Data    string `json:"data,omitempty"`
	Message string `json:"message,omitempty"`
}

// ParseControlFrame validates and decodes an incoming JSON text frame.
func ParseControlFrame(raw []byte) (ControlFrame, error) {
	var f ControlFrame
	if len(raw) == 0 || len(raw) > MaxFrameBytes {
		return f, errors.New("control frame empty or exceeds size limit")
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return f, fmt.Errorf("malformed control JSON: %w", err)
	}
	if f.Version != "" && f.Version != ProtocolVersion {
		return f, fmt.Errorf("unsupported protocol version %q", f.Version)
	}
	switch f.Type {
	case "resize":
		if f.Cols == 0 || f.Rows == 0 || f.Cols > 1000 || f.Rows > 1000 {
			return f, fmt.Errorf("invalid terminal dimensions %dx%d", f.Cols, f.Rows)
		}
	case "signal":
		if _, err := ParseSignal(f.Signal); err != nil {
			return f, err
		}
	case "heartbeat", "close", "input":
		// Valid
	default:
		return f, fmt.Errorf("unsupported control frame type %q", f.Type)
	}
	return f, nil
}

// ParseSignal maps allowed signal names to syscall.Signal.
func ParseSignal(name string) (syscall.Signal, error) {
	switch name {
	case "SIGINT", "INT":
		return syscall.SIGINT, nil
	case "SIGTERM", "TERM":
		return syscall.SIGTERM, nil
	case "SIGKILL", "KILL":
		return syscall.SIGKILL, nil
	case "SIGHUP", "HUP":
		return syscall.SIGHUP, nil
	case "SIGTSTP", "TSTP":
		return syscall.SIGTSTP, nil
	default:
		return 0, fmt.Errorf("unsupported signal %q", name)
	}
}
