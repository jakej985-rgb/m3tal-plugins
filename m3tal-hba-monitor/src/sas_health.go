package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// sasHealthSource names the read-only tool and command set used for one
	// drive. It is evidence provenance, not a plugin identity.
	sasHealthSource = "smartctl:scsi"

	// Failure codes keep operational failures distinct even when several map to
	// the same coarse availability. Reason remains the human-readable detail.
	sasFailureTimeout       = "timeout"
	sasFailureCancelled     = "cancelled"
	sasFailureCommandFailed = "command_failed"
	sasFailureIdentity      = "identity_mismatch"
	sasFailureBudget        = "budget_exhausted"
	sasFailureProbeLimit    = "probe_limit"
	sasFailureNotExecutable = "not_executable"
	sasFailureDeviceAccess  = "device_access_denied"

	defaultSASHealthProbeTimeout = 2 * time.Second
	// sasHealthProbeBudget bounds all probes in one collection pass, including
	// drives that wait for a worker.
	sasHealthProbeBudget = 8 * time.Second
	// sasHealthProbeWorkers limits concurrent smartctl processes.
	sasHealthProbeWorkers  = 4
	maxSmartctlOutputBytes = 256 * 1024
	maxSmartctlErrorBytes  = 4 * 1024
	defaultSmartInterval   = 5 * time.Minute
)

var (
	// maxSASHealthProbes bounds one pass. It is a variable so tests can prove
	// the cap is applied instead of silently dropping drives.
	maxSASHealthProbes = 64

	scsiDiskPathPattern = regexp.MustCompile(`^/dev/sd[a-z]+$`)
	smartctlBinaryPaths = []string{
		"/usr/sbin/smartctl",
		"/usr/bin/smartctl",
		"/sbin/smartctl",
		"/bin/smartctl",
		"/usr/local/sbin/smartctl",
		"/usr/local/bin/smartctl",
	}
)

// sasHealthProber collects one drive's native SAS/SCSI health. The interface
// keeps smartctl out of the model and lets tests supply deterministic evidence.
type sasHealthProber interface {
	Probe(ctx context.Context, device BlockDevice, observedAt string) SASSCSIHealth
}

// newSASHealthProber is replaceable in tests so RPC tests never invoke the host
// smartctl binary.
var newSASHealthProber = func() sasHealthProber {
	return newSmartctlProbe()
}

// smartctlProbe runs one fixed, read-only smartctl command per SAS drive. It
// never builds a shell command, never starts a self-test, and never writes to a
// drive.
type smartctlProbe struct {
	binary  string
	runner  smartctlRunner
	timeout time.Duration
}

func newSmartctlProbe() smartctlProbe {
	return smartctlProbe{
		binary:  findSmartctlBinary(),
		runner:  execSmartctlRunner{},
		timeout: defaultSASHealthProbeTimeout,
	}
}

// findSmartctlBinary checks fixed system paths instead of trusting PATH. It
// returns a regular file even when it is not executable, so the process layer
// can report permission-denied instead of pretending the tool is missing. A
// missing tool is an unavailable health source, not a discovery failure.
func findSmartctlBinary() string {
	for _, path := range smartctlBinaryPaths {
		info, err := os.Stat(path)
		if err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

func smartctlArgs(path string) []string {
	return []string{"--json", "--all", "--device=scsi", path}
}

// Probe reads one drive's SCSI log pages through smartctl and maps the result
// onto the normalized SAS/SCSI health model. Every failure keeps its own state:
// missing tool, permission denial, timeout, unsupported pages and malformed
// output are not collapsed into "unknown" or zero.
func (p smartctlProbe) Probe(parent context.Context, device BlockDevice, observedAt string) SASSCSIHealth {
	if device.Protocol != driveProtocolSAS {
		return sasSCSIHealthOtherProtocol(device.Protocol, observedAt)
	}
	path := linuxPathOf(device.KernelName)
	if !scsiDiskPathPattern.MatchString(path) {
		return sasSCSIHealthFailure(AvailabilityUnsupported, observedAt,
			"device path is not a whole SCSI disk")
	}
	if strings.TrimSpace(p.binary) == "" {
		return sasSCSIHealthFailure(AvailabilityUnavailable, observedAt, "smartctl was not found")
	}
	if p.runner == nil {
		return sasSCSIHealthFailure(AvailabilityUnavailable, observedAt, "smartctl runner is not configured")
	}

	ctx := parent
	cancel := func() {}
	if p.timeout > 0 {
		ctx, cancel = context.WithTimeout(parent, p.timeout)
	}
	defer cancel()

	result := p.runner.Run(ctx, p.binary, smartctlArgs(path))
	if result.timedOut || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return sasSCSIHealthProbeFailure(observedAt, AvailabilityError, sasFailureTimeout,
			fmt.Sprintf("smartctl timed out after %s", p.timeout))
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return sasSCSIHealthProbeFailure(observedAt, AvailabilityError, sasFailureCancelled,
			"smartctl was cancelled")
	}
	if result.err != nil {
		switch {
		case errors.Is(result.err, exec.ErrNotFound), errors.Is(result.err, fs.ErrNotExist):
			return sasSCSIHealthFailure(AvailabilityUnavailable, observedAt, "smartctl was not found")
		case errors.Is(result.err, fs.ErrPermission):
			return sasSCSIHealthProbeFailure(observedAt, AvailabilityPermissionDenied,
				sasFailureNotExecutable, "smartctl is not executable by the plugin user")
		default:
			return sasSCSIHealthProbeFailure(observedAt, AvailabilityError, sasFailureCommandFailed,
				"smartctl failed: "+result.err.Error())
		}
	}
	if result.truncated {
		return sasSCSIHealthFailure(AvailabilityTruncated, observedAt,
			fmt.Sprintf("smartctl output exceeded %d bytes", maxSmartctlOutputBytes))
	}

	report, err := decodeSmartctlReport(result.stdout)
	if err != nil {
		if smartctlTextHasPermissionDenied(result.stderr, nil) {
			return sasSCSIHealthProbeFailure(observedAt, AvailabilityPermissionDenied,
				sasFailureDeviceAccess, "smartctl was denied access to the device")
		}
		if result.exitCode != 0 {
			return sasSCSIHealthProbeFailure(observedAt, AvailabilityError, sasFailureCommandFailed,
				smartctlExitReason(result.exitCode, result.stderr))
		}
		return sasSCSIHealthFailure(AvailabilityMalformed, observedAt,
			"smartctl returned malformed JSON")
	}

	if reason, mismatch := smartctlIdentityMismatch(report, device); mismatch {
		return sasSCSIHealthProbeFailure(observedAt, AvailabilityError, sasFailureIdentity, reason)
	}
	exitStatus := smartctlExitStatus(result, report)
	if smartctlTextHasPermissionDenied(result.stderr, report.Messages) && !report.hasHealthEvidence() {
		return sasSCSIHealthProbeFailure(observedAt, AvailabilityPermissionDenied,
			sasFailureDeviceAccess, "smartctl was denied access to the device")
	}
	if !report.hasHealthEvidence() {
		if exitStatus&8 != 0 {
			return sasSCSIHealthVerdict(observedAt, HealthDegraded, "smartctl reports a failing disk")
		}
		if exitStatus != 0 {
			return sasSCSIHealthProbeFailure(observedAt, AvailabilityError, sasFailureCommandFailed,
				smartctlExitReason(exitStatus, result.stderr))
		}
		return sasSCSIHealthFailure(AvailabilityUnsupported, observedAt,
			"drive did not report SAS/SCSI health evidence")
	}

	health := report.toSASSCSIHealth(observedAt, exitStatus)
	// Bits 1, 2 and 4 are command-line, device-open and command failures. They
	// can accompany a partially parsed report, so retain the parsed measurements
	// but do not call the result usable. Bit 8 is a failing disk and is handled as
	// a drive verdict above; warning bits 16 and higher do not invalidate it.
	if failure := exitStatus & (1 | 2 | 4); failure != 0 {
		health.Availability = AvailabilityError
		health.Failure = sasFailureCommandFailed
		if exitStatus&2 != 0 && smartctlTextHasPermissionDenied(result.stderr, report.Messages) {
			health.Availability = AvailabilityPermissionDenied
			health.Failure = sasFailureDeviceAccess
		}
		if health.Status != HealthDegraded {
			health.Status = HealthUnknown
		}
		appendHealthReason(&health.Reason, smartctlExitReason(exitStatus, result.stderr))
	}
	return health
}

// smartctlRunner is the process boundary. Tests replace it, so parsers and
// state mapping do not need a real drive.
type smartctlRunner interface {
	Run(ctx context.Context, binary string, args []string) commandResult
}

type commandResult struct {
	stdout    []byte
	stderr    []byte
	exitCode  int
	err       error
	timedOut  bool
	truncated bool
}

type execSmartctlRunner struct{}

// Run executes one fixed binary with structured arguments. Output is capped,
// and WaitDelay makes sure a child that ignores the kill signal cannot hold the
// collection pass open.
func (execSmartctlRunner) Run(ctx context.Context, binary string, args []string) commandResult {
	cmd := exec.CommandContext(ctx, binary, args...)
	stdout := &boundedBuffer{limit: maxSmartctlOutputBytes}
	stderr := &boundedBuffer{limit: maxSmartctlErrorBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 200 * time.Millisecond

	err := cmd.Run()
	result := commandResult{
		stdout:    stdout.Bytes(),
		stderr:    stderr.Bytes(),
		truncated: stdout.truncated,
	}
	if ctx.Err() == context.DeadlineExceeded {
		result.timedOut = true
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		if code := exitErr.ExitCode(); code >= 0 {
			result.exitCode = code
		} else {
			// A signal has no smartctl status bits. Keep it as a process error
			// instead of treating the all-ones exit code as a failing disk.
			result.err = exitErr
		}
	} else {
		result.err = err
	}
	return result
}

// boundedBuffer keeps a child from allocating without bound. It always reports
// a full write, so the process is not blocked by the cap.
type boundedBuffer struct {
	buffer    bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedBuffer) Write(data []byte) (int, error) {
	if b.limit <= 0 {
		return len(data), nil
	}
	remaining := b.limit - b.buffer.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(data), nil
	}
	if len(data) > remaining {
		b.buffer.Write(data[:remaining])
		b.truncated = true
		return len(data), nil
	}
	return b.buffer.Write(data)
}

func (b *boundedBuffer) Bytes() []byte {
	return b.buffer.Bytes()
}

// smartctlReport is the subset of smartctl's JSON output this plugin uses. A
// pointer means the drive did not report that page; it is never a zero.
type smartctlReport struct {
	Smartctl *struct {
		ExitStatus int `json:"exit_status"`
	} `json:"smartctl"`
	SmartStatus *struct {
		Passed *bool `json:"passed"`
	} `json:"smart_status"`
	Temperature *struct {
		Current *float64 `json:"current"`
	} `json:"temperature"`
	SCSIGrownDefectList *float64                 `json:"scsi_grown_defect_list"`
	SCSIErrorCounterLog *smartctlErrorCounterLog `json:"scsi_error_counter_log"`
	SerialNumber        string                   `json:"serial_number"`
	Messages            []smartctlMessage        `json:"messages"`
}

type smartctlMessage struct {
	String string `json:"string"`
}

type smartctlErrorCounterLog struct {
	Read   *smartctlErrorCounter `json:"read"`
	Write  *smartctlErrorCounter `json:"write"`
	Verify *smartctlErrorCounter `json:"verify"`
}

type smartctlErrorCounter struct {
	TotalUncorrectedErrors *float64 `json:"total_uncorrected_errors"`
}

func decodeSmartctlReport(data []byte) (smartctlReport, error) {
	start := bytes.IndexByte(data, '{')
	if start < 0 {
		return smartctlReport{}, errors.New("no JSON object")
	}
	var report smartctlReport
	decoder := json.NewDecoder(bytes.NewReader(data[start:]))
	if err := decoder.Decode(&report); err != nil {
		return smartctlReport{}, err
	}
	return report, nil
}

func (r smartctlReport) hasHealthEvidence() bool {
	return r.SmartStatus != nil || r.Temperature != nil ||
		r.SCSIGrownDefectList != nil || r.SCSIErrorCounterLog != nil
}

// mediaErrors sums only the uncorrected counters. Corrected errors are normal
// and can be very large, so they are not a failure indicator. Read and write
// are the normal SCSI base; smartctl omits a zero verify row, so verify is
// optional and must not make a complete log look partial.
func (r smartctlReport) mediaErrors() (total float64, readWrite int, hasVerify bool) {
	if r.SCSIErrorCounterLog == nil {
		return 0, 0, false
	}
	for _, counter := range []*smartctlErrorCounter{
		r.SCSIErrorCounterLog.Read,
		r.SCSIErrorCounterLog.Write,
	} {
		if counter != nil && counter.TotalUncorrectedErrors != nil {
			total += *counter.TotalUncorrectedErrors
			readWrite++
		}
	}
	if verify := r.SCSIErrorCounterLog.Verify; verify != nil && verify.TotalUncorrectedErrors != nil {
		total += *verify.TotalUncorrectedErrors
		hasVerify = true
	}
	return total, readWrite, hasVerify
}

// toSASSCSIHealth maps the drive's own evidence. A failed SMART status or an
// uncorrected media error makes the drive domain degraded. Grown defects are
// reported but never downgrade health on their own, because no universal
// threshold exists.
func (r smartctlReport) toSASSCSIHealth(observedAt string, exitStatus int) SASSCSIHealth {
	health := SASSCSIHealth{
		Availability: AvailabilityOK,
		Status:       HealthUnknown,
		Source:       sasHealthSource,
		ObservedAt:   observedAt,
	}
	if r.SmartStatus != nil && r.SmartStatus.Passed != nil {
		switch {
		case *r.SmartStatus.Passed:
			health.Status = HealthOK
		case !*r.SmartStatus.Passed:
			health.Status = HealthDegraded
			health.Reason = "drive reports a SMART health failure"
		}
	}
	// The smartctl failing-disk bit is authoritative even when smart_status
	// claims the drive passed, and warning bits do not override it.
	if exitStatus&8 != 0 {
		health.Status = HealthDegraded
		if health.Reason == "" {
			health.Reason = "smartctl reports a failing disk"
		}
	}

	mediaErrors, readWrite, hasVerify := r.mediaErrors()
	switch {
	case readWrite == 2:
		health.MediaErrors = newNumber(mediaErrors, "errors", sasHealthSource, observedAt)
		if mediaErrors > 0 {
			health.Status = HealthDegraded
			appendHealthReason(&health.Reason,
				fmt.Sprintf("drive reports %s uncorrected media error(s)", formatHealthNumber(mediaErrors)))
		}
	case readWrite > 0 || hasVerify:
		health.MediaErrors = unavailableMeasurement(AvailabilityUnsupported, sasHealthSource, observedAt,
			"drive did not report a complete error counter log")
		if mediaErrors > 0 {
			health.Status = HealthDegraded
			appendHealthReason(&health.Reason,
				fmt.Sprintf("drive reports at least %s uncorrected media error(s)", formatHealthNumber(mediaErrors)))
		}
	default:
		health.MediaErrors = unavailableMeasurement(AvailabilityUnsupported, sasHealthSource, observedAt,
			"drive did not report an error counter log")
	}

	if r.Temperature != nil && r.Temperature.Current != nil {
		health.Temperature = newNumber(*r.Temperature.Current, "celsius", sasHealthSource, observedAt)
	} else {
		health.Temperature = unavailableMeasurement(AvailabilityUnsupported, sasHealthSource, observedAt,
			"drive did not report a temperature log page")
	}

	if r.SCSIGrownDefectList != nil {
		health.GrownDefects = newNumber(*r.SCSIGrownDefectList, "defects", sasHealthSource, observedAt)
	} else {
		health.GrownDefects = unavailableMeasurement(AvailabilityUnsupported, sasHealthSource, observedAt,
			"drive did not report a grown defect list")
	}

	if health.Status == HealthUnknown {
		appendHealthReason(&health.Reason, "drive did not report a health verdict")
	}
	return health
}

func appendHealthReason(reason *string, detail string) {
	if detail == "" {
		return
	}
	if *reason == "" {
		*reason = detail
		return
	}
	*reason += "; " + detail
}

func formatHealthNumber(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func smartctlExitStatus(result commandResult, report smartctlReport) int {
	status := result.exitCode
	if status < 0 {
		status = 0
	}
	if report.Smartctl != nil {
		status |= report.Smartctl.ExitStatus
	}
	return status
}

func smartctlExitReason(code int, stderr []byte) string {
	if detail := firstNonEmptyLine(stderr); detail != "" {
		return fmt.Sprintf("smartctl exited with status %d: %s", code, detail)
	}
	return fmt.Sprintf("smartctl exited with status %d", code)
}

func firstNonEmptyLine(data []byte) string {
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

func smartctlTextHasPermissionDenied(stderr []byte, messages []smartctlMessage) bool {
	text := strings.ToLower(string(stderr))
	for _, message := range messages {
		text += " " + strings.ToLower(message.String)
	}
	for _, phrase := range []string{
		"permission denied",
		"operation not permitted",
		"access denied",
		"insufficient permission",
		"must be root",
		"requires root",
		"root privileges",
	} {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

// smartctlIdentityMismatch refuses to attach health to a drive when the tool
// reports a different serial. A missing serial on either side is not a mismatch.
func smartctlIdentityMismatch(report smartctlReport, device BlockDevice) (string, bool) {
	if !device.Serial.Available() || strings.TrimSpace(device.Serial.Value) == "" {
		return "", false
	}
	reported := normalizeDriveSerial(Field{Value: report.SerialNumber, State: stateOK})
	if !reported.Available() || strings.TrimSpace(reported.Value) == "" {
		return "", false
	}
	if normalizeSerialValue(reported.Value) == normalizeSerialValue(device.Serial.Value) {
		return "", false
	}
	return fmt.Sprintf("smartctl serial %q does not match sysfs serial %q",
		reported.Value, device.Serial.Value), true
}

func normalizeSerialValue(value string) string {
	return strings.ToUpper(strings.Join(strings.Fields(value), " "))
}

// sasHealthKey is the per-pass lookup key. Kernel names are unique within one
// pass and are never used as a stable identity.
func sasHealthKey(device BlockDevice) string {
	if device.KernelName != "" {
		return "kernel:" + device.KernelName
	}
	return driveHistoryKey(device)
}

// sasHealthCacheKey uses stable identity plus serial, not the kernel name, so a
// path renumbering keeps the cached result. A replacement drive with a
// different serial does not inherit the previous drive's health.
func sasHealthCacheKey(device BlockDevice) string {
	serial := ""
	if device.Serial.Available() {
		serial = strings.TrimSpace(device.Serial.Value)
	}
	return driveHistoryKey(device) + "|" + serial
}

// sasHealthCache keeps smartctl results for smart_interval. It is process-local:
// a restart starts a new probe, like the other baselines in this plugin.
type sasHealthCache struct {
	mu      sync.Mutex
	entries map[string]sasHealthCacheEntry
}

type sasHealthCacheEntry struct {
	health     SASSCSIHealth
	observedAt time.Time
}

func newSASHealthCache() *sasHealthCache {
	return &sasHealthCache{entries: map[string]sasHealthCacheEntry{}}
}

func (c *sasHealthCache) get(key string, now time.Time, ttl time.Duration) (SASSCSIHealth, bool) {
	if c == nil || ttl <= 0 {
		return SASSCSIHealth{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || now.Before(entry.observedAt) || now.Sub(entry.observedAt) >= ttl {
		return SASSCSIHealth{}, false
	}
	return entry.health, true
}

func (c *sasHealthCache) put(key string, health SASSCSIHealth, now time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = sasHealthCacheEntry{health: health, observedAt: now}
}

func (c *sasHealthCache) retain(keys map[string]bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.entries {
		if !keys[key] {
			delete(c.entries, key)
		}
	}
}

func (c *sasHealthCache) clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]sasHealthCacheEntry{}
}

func smartIntervalDuration(settings hbaSettings) time.Duration {
	interval, err := time.ParseDuration(strings.TrimSpace(settings.SmartInterval))
	if err != nil || interval <= 0 {
		return defaultSmartInterval
	}
	return interval
}

// collectSASHealth probes only SAS-protocol HBA drives. SATA and unknown
// protocols keep their existing ownership: SATA ATA SMART belongs to smart-disk
// and is never collected here. Results are cached for smart_interval.
func collectSASHealth(
	settings hbaSettings,
	found DiscoveryResult,
	prober sasHealthProber,
	cache *sasHealthCache,
	now time.Time,
) map[string]SASSCSIHealth {
	observedAt := observationTimestamp(found)
	health := map[string]SASSCSIHealth{}
	sasDrives := make([]BlockDevice, 0)
	for _, device := range hbaStorageDevices(found) {
		if device.Protocol == driveProtocolSAS {
			sasDrives = append(sasDrives, device)
		}
	}
	if len(sasDrives) == 0 {
		cache.clear()
		return health
	}

	if !settings.CollectSmart {
		cache.clear()
		for _, device := range sasDrives {
			health[sasHealthKey(device)] = sasSCSIHealthDisabled(observedAt)
		}
		return health
	}

	currentKeys := make(map[string]bool, len(sasDrives))
	for _, device := range sasDrives {
		currentKeys[sasHealthCacheKey(device)] = true
	}
	if cache != nil {
		defer cache.retain(currentKeys)
	}

	ttl := smartIntervalDuration(settings)
	probeDevices := make([]BlockDevice, 0, len(sasDrives))
	for _, device := range sasDrives {
		key := sasHealthKey(device)
		if cached, ok := cache.get(sasHealthCacheKey(device), now, ttl); ok {
			health[key] = cached
			continue
		}
		probeDevices = append(probeDevices, device)
	}
	if len(probeDevices) == 0 {
		return health
	}
	if prober == nil {
		for _, device := range probeDevices {
			health[sasHealthKey(device)] = sasSCSIHealthNotCollected(observedAt)
		}
		return health
	}

	if len(probeDevices) > maxSASHealthProbes {
		for _, device := range probeDevices[maxSASHealthProbes:] {
			health[sasHealthKey(device)] = sasSCSIHealthProbeFailure(observedAt,
				AvailabilityUnavailable, sasFailureProbeLimit,
				fmt.Sprintf("SAS health probe limit of %d drives reached", maxSASHealthProbes))
		}
		probeDevices = probeDevices[:maxSASHealthProbes]
	}

	ctx, cancel := context.WithTimeout(context.Background(), sasHealthProbeBudget)
	defer cancel()

	jobs := make(chan BlockDevice)
	var mu sync.Mutex
	var wg sync.WaitGroup
	workers := sasHealthProbeWorkers
	if len(probeDevices) < workers {
		workers = len(probeDevices)
	}
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for device := range jobs {
				result := prober.Probe(ctx, device, observedAt)
				key := sasHealthKey(device)
				mu.Lock()
				health[key] = result
				mu.Unlock()
			}
		}()
	}

	for _, device := range probeDevices {
		select {
		case jobs <- device:
		case <-ctx.Done():
			key := sasHealthKey(device)
			mu.Lock()
			if _, ok := health[key]; !ok {
				health[key] = sasSCSIHealthProbeFailure(observedAt, AvailabilityError,
					sasFailureBudget, "SAS health probe budget exhausted")
			}
			mu.Unlock()
		}
	}
	close(jobs)
	wg.Wait()

	for _, device := range probeDevices {
		key := sasHealthKey(device)
		if _, ok := health[key]; !ok {
			health[key] = sasSCSIHealthProbeFailure(observedAt, AvailabilityError,
				sasFailureBudget, "SAS health probe budget exhausted")
			continue
		}
		if cache != nil && healthCacheable(health[key]) {
			cache.put(sasHealthCacheKey(device), health[key], now)
		}
	}
	return health
}

// healthCacheable keeps cheap, stable evidence for smart_interval. Permission,
// timeout, command-failure, truncated and malformed results are retried on the
// next pass so a fixed tool or permission problem is visible quickly.
func healthCacheable(health SASSCSIHealth) bool {
	return health.Availability == AvailabilityOK || health.Availability == AvailabilityUnsupported
}
