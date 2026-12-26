package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

const (
	cmdTimeout      = 8 * time.Second
	maxCmdOutputLen = 512 * 1024
)

func runBoundedCommand(ctx context.Context, binary string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, cmdTimeout)
	defer cancel()

	var cmd *exec.Cmd
	switch binary {
	case "nvme":
		cmd = exec.CommandContext(cctx, "nvme", args...)
	case "smartctl":
		cmd = exec.CommandContext(cctx, "smartctl", args...)
	default:
		return nil, fmt.Errorf("disallowed telemetry binary %q", binary)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &stdout, limit: maxCmdOutputLen}
	cmd.Stderr = &limitedWriter{w: &stderr, limit: 64 * 1024}

	err := cmd.Run()
	if stdout.Len() > 0 && isJSONObjectStart(stdout.Bytes()) {
		// smartctl exits non-zero bitmask on pre-fail / standby / SMART threshold flags
		// while still emitting complete valid JSON on stdout.
		return stdout.Bytes(), err
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg != "" {
			return stdout.Bytes(), fmt.Errorf("%w: %s", err, msg)
		}
		return stdout.Bytes(), err
	}
	return stdout.Bytes(), nil
}

type limitedWriter struct {
	w       io.Writer
	written int
	limit   int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.written >= l.limit {
		return len(p), nil
	}
	rem := l.limit - l.written
	if len(p) > rem {
		p = p[:rem]
	}
	n, err := l.w.Write(p)
	l.written += n
	return len(p), err
}

func isJSONObjectStart(b []byte) bool {
	trimmed := bytes.TrimSpace(b)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

func classifyCommandError(err error) string {
	if err == nil {
		return AvailabilityOK
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "permission denied") ||
		strings.Contains(msg, "operation not permitted") ||
		strings.Contains(msg, "eacces") ||
		strings.Contains(msg, "eperm"):
		return AvailabilityPermDenied
	case errors.Is(err, exec.ErrNotFound) || strings.Contains(msg, "executable file not found"):
		return AvailabilityUnavailable
	case strings.Contains(msg, "unsupported") ||
		strings.Contains(msg, "not supported") ||
		strings.Contains(msg, "unable to detect device type"):
		return AvailabilityUnsupported
	default:
		return AvailabilityError
	}
}

func probeNVMeHealth(ctx context.Context, devPath string, tools ToolAvailability, now time.Time) (*NVMeHealth, string, string) {
	if !validateMonitoredDevicePath(devPath) {
		return nil, AvailabilityError, "invalid NVMe device path"
	}

	if tools.NVMeAvailable {
		out, err := runBoundedCommand(ctx, "nvme", "smart-log", "-o", "json", devPath)
		if len(out) > 0 && isJSONObjectStart(out) {
			if health, perr := parseNVMeCLIJSON(out, now); perr == nil {
				return health, AvailabilityOK, ""
			}
		}
		if err != nil {
			avail := classifyCommandError(err)
			if avail == AvailabilityPermDenied || !tools.SmartctlAvailable {
				return nil, avail, err.Error()
			}
		}
	}

	if tools.SmartctlAvailable {
		out, err := runBoundedCommand(ctx, "smartctl", "-j", "-d", "nvme", "-a", devPath)
		if len(out) > 0 && isJSONObjectStart(out) {
			health, avail, reason := parseSmartctlNVMeJSON(out, now)
			if health != nil {
				return health, avail, reason
			}
		}
		if err != nil {
			return nil, classifyCommandError(err), err.Error()
		}
	}

	return nil, AvailabilityUnavailable, "neither nvme nor smartctl is available"
}

type nvmeCLISmartLog struct {
	CriticalWarning    *float64 `json:"critical_warning"`
	Temperature        *float64 `json:"temperature"`
	AvailSpare         *float64 `json:"avail_spare"`
	SpareThresh        *float64 `json:"spare_thresh"`
	PercentUsed        *float64 `json:"percent_used"`
	DataUnitsRead      *float64 `json:"data_units_read"`
	DataUnitsWritten   *float64 `json:"data_units_written"`
	PowerOnHours       *float64 `json:"power_on_hours"`
	UnsafeShutdowns    *float64 `json:"unsafe_shutdowns"`
	MediaErrors        *float64 `json:"media_errors"`
	NumErrLogEntries   *float64 `json:"num_err_log_entries"`
}

func parseNVMeCLIJSON(raw []byte, now time.Time) (*NVMeHealth, error) {
	var parsed nvmeCLISmartLog
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	if parsed.CriticalWarning == nil && parsed.Temperature == nil && parsed.PercentUsed == nil {
		return nil, errors.New("empty nvme smart-log JSON")
	}

	src := "nvme-cli:smart-log"
	h := &NVMeHealth{
		CriticalWarning:            optionalNVMeMetric(parsed.CriticalWarning, "flags", src, now),
		TemperatureC:               normalizeNVMeTemp(parsed.Temperature, src, now),
		AvailableSparePct:          optionalNVMeMetric(parsed.AvailSpare, "%", src, now),
		AvailableSpareThresholdPct: optionalNVMeMetric(parsed.SpareThresh, "%", src, now),
		PercentageUsed:             optionalNVMeMetric(parsed.PercentUsed, "%", src, now),
		DataUnitsRead:              optionalNVMeMetric(parsed.DataUnitsRead, "units", src, now),
		DataUnitsWritten:           optionalNVMeMetric(parsed.DataUnitsWritten, "units", src, now),
		PowerOnHours:               optionalNVMeMetric(parsed.PowerOnHours, "hours", src, now),
		UnsafeShutdowns:            optionalNVMeMetric(parsed.UnsafeShutdowns, "count", src, now),
		MediaErrors:                optionalNVMeMetric(parsed.MediaErrors, "count", src, now),
		ErrorLogEntries:            optionalNVMeMetric(parsed.NumErrLogEntries, "count", src, now),
	}
	if parsed.CriticalWarning != nil {
		healthy := *parsed.CriticalWarning == 0
		h.Healthy = &healthy
	}
	return h, nil
}

type smartctlNVMeDoc struct {
	SmartStatus *struct {
		Passed *bool `json:"passed"`
	} `json:"smart_status"`
	NVMeSmartHealth *struct {
		CriticalWarning  *float64 `json:"critical_warning"`
		Temperature      *float64 `json:"temperature"`
		AvailableSpare   *float64 `json:"available_spare"`
		SpareThreshold   *float64 `json:"available_spare_threshold"`
		PercentageUsed   *float64 `json:"percentage_used"`
		DataUnitsRead    *float64 `json:"data_units_read"`
		DataUnitsWritten *float64 `json:"data_units_written"`
		PowerOnHours     *float64 `json:"power_on_hours"`
		UnsafeShutdowns  *float64 `json:"unsafe_shutdowns"`
		MediaErrors      *float64 `json:"media_errors"`
		NumErrLogEntries *float64 `json:"num_err_log_entries"`
	} `json:"nvme_smart_health_information_log"`
	Smartctl *struct {
		Messages []struct {
			String   string `json:"string"`
			Severity string `json:"severity"`
		} `json:"messages"`
	} `json:"smartctl"`
}

func parseSmartctlNVMeJSON(raw []byte, now time.Time) (*NVMeHealth, string, string) {
	var doc smartctlNVMeDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, AvailabilityError, err.Error()
	}
	if doc.NVMeSmartHealth == nil {
		msg := firstSmartctlMessage(doc.Smartctl)
		if msg != "" {
			return nil, classifyCommandError(errors.New(msg)), msg
		}
		return nil, AvailabilityUnavailable, "nvme_smart_health_information_log missing"
	}

	src := "smartctl:nvme"
	log := doc.NVMeSmartHealth
	h := &NVMeHealth{
		CriticalWarning:            optionalNVMeMetric(log.CriticalWarning, "flags", src, now),
		TemperatureC:               optionalNVMeMetric(log.Temperature, "celsius", src, now),
		AvailableSparePct:          optionalNVMeMetric(log.AvailableSpare, "%", src, now),
		AvailableSpareThresholdPct: optionalNVMeMetric(log.SpareThreshold, "%", src, now),
		PercentageUsed:             optionalNVMeMetric(log.PercentageUsed, "%", src, now),
		DataUnitsRead:              optionalNVMeMetric(log.DataUnitsRead, "units", src, now),
		DataUnitsWritten:           optionalNVMeMetric(log.DataUnitsWritten, "units", src, now),
		PowerOnHours:               optionalNVMeMetric(log.PowerOnHours, "hours", src, now),
		UnsafeShutdowns:            optionalNVMeMetric(log.UnsafeShutdowns, "count", src, now),
		MediaErrors:                optionalNVMeMetric(log.MediaErrors, "count", src, now),
		ErrorLogEntries:            optionalNVMeMetric(log.NumErrLogEntries, "count", src, now),
	}
	if doc.SmartStatus != nil && doc.SmartStatus.Passed != nil {
		h.Healthy = doc.SmartStatus.Passed
	} else if log.CriticalWarning != nil {
		ok := *log.CriticalWarning == 0
		h.Healthy = &ok
	}
	return h, AvailabilityOK, ""
}

func optionalNVMeMetric(v *float64, unit, src string, at time.Time) MeasuredValue {
	if v == nil {
		return unavailableValue(AvailabilityUnavailable, unit, src, "field not reported", at)
	}
	return newNumberValue(*v, unit, src, at)
}

func normalizeNVMeTemp(v *float64, src string, at time.Time) MeasuredValue {
	if v == nil {
		return unavailableValue(AvailabilityUnavailable, "celsius", src, "temperature not reported", at)
	}
	val := *v
	if val > 180 {
		// nvme-cli JSON often reports Kelvin when raw sensor units are Kelvin.
		val = val - 273.15
	}
	return newNumberValue(val, "celsius", src, at)
}
