package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Event source and bounds. The journal is read kernel-only, with a fixed
// executable path and a bounded output; no shell and no UI input reach it.
const (
	eventSourceJournal = "journalctl:kernel"
	eventStateDisabled = "disabled"

	maxEventJournalLines  = 200
	maxEventOutputBytes   = 256 * 1024
	maxEventStderrBytes   = 4 * 1024
	maxStoredKernelEvents = 256

	eventJournalTimeout = 5 * time.Second
	eventLookback       = 5 * time.Minute
	eventMessageLimit   = 1024
)

// Normalized event types. An event that matches no known pattern stays
// unclassified instead of being dropped.
const (
	eventTypeControllerReset = "controller_reset"
	eventTypeControllerFault = "controller_fault"
	eventTypeSCSITimeout     = "scsi_timeout"
	eventTypeDeviceRemoved   = "device_removed"
	eventTypeDeviceAdded     = "device_added"
	eventTypePHYTransition   = "phy_transition"
	eventTypePCIeAER         = "pcie_aer"
	eventTypeFirmwareFault   = "firmware_fault"
	eventTypeUnclassified    = "unclassified"
)

// Event severities follow the roadmap vocabulary.
const (
	eventSeverityCritical = "critical"
	eventSeverityHigh     = "high"
	eventSeverityWarning  = "warning"
	eventSeverityNotice   = "notice"
	eventSeverityInfo     = "info"
)

// EventSourceReport describes how one kernel event poll behaved. A failed or
// denied source never stops discovery or drive collection.
type EventSourceReport struct {
	Source       string `json:"source"`
	State        string `json:"state"`
	Detail       string `json:"detail,omitempty"`
	Events       int    `json:"events"`
	Unclassified int    `json:"unclassified"`
	Malformed    int    `json:"malformed,omitempty"`
	PolledAt     string `json:"polled_at,omitempty"`
}

// journalRead is one bounded journal read. Keeping stderr separate lets the
// caller distinguish a permission denial from a missing journal.
type journalRead struct {
	data      []byte
	stderr    string
	truncated bool
	err       error
}

type kernelEventReader interface {
	Read(ctx context.Context, since time.Time) journalRead
}

// journalctlReader runs one fixed, kernel-only journalctl command. The path is
// resolved from a fixed list, never from PATH, so no request can change it.
type journalctlReader struct {
	paths    []string
	lines    int
	maxBytes int
	timeout  time.Duration
}

var defaultJournalPaths = []string{"/usr/bin/journalctl", "/bin/journalctl"}

func newJournalctlReader() journalctlReader {
	return journalctlReader{
		paths:    defaultJournalPaths,
		lines:    maxEventJournalLines,
		maxBytes: maxEventOutputBytes,
		timeout:  eventJournalTimeout,
	}
}

// newKernelEventReader is replaceable in tests.
var newKernelEventReader = func() kernelEventReader {
	return newJournalctlReader()
}

func resolveJournalctl(paths []string) (string, error) {
	for _, path := range paths {
		if path == "" {
			continue
		}
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", fs.ErrNotExist
}

// journalSinceArgument uses an absolute Unix timestamp so journalctl does not
// interpret the lookback in the host's local timezone.
func journalSinceArgument(since time.Time) string {
	return "--since=@" + strconv.FormatInt(since.Unix(), 10)
}

func (r journalctlReader) Read(parent context.Context, since time.Time) journalRead {
	path, err := resolveJournalctl(r.paths)
	if err != nil {
		return journalRead{err: err}
	}
	ctx := parent
	cancel := func() {}
	if r.timeout > 0 {
		ctx, cancel = context.WithTimeout(parent, r.timeout)
	}
	defer cancel()

	args := []string{
		"--kernel",
		"--no-pager",
		"--output=json",
		"--lines=" + strconv.Itoa(r.lines),
		journalSinceArgument(since),
	}
	// Keep the executable literal at the call site. resolveJournalctl only
	// returns these two fixed paths, so no request can choose the binary.
	var cmd *exec.Cmd
	switch path {
	case "/usr/bin/journalctl":
		cmd = exec.CommandContext(ctx, "/usr/bin/journalctl", args...)
	case "/bin/journalctl":
		cmd = exec.CommandContext(ctx, "/bin/journalctl", args...)
	default:
		return journalRead{err: fs.ErrNotExist}
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return journalRead{err: err}
	}
	stderr := &eventStderrBuffer{limit: maxEventStderrBytes}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return journalRead{stderr: stderr.String(), err: err}
	}

	limit := r.maxBytes
	if limit <= 0 {
		limit = maxEventOutputBytes
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, int64(limit)+1))
	truncated := len(data) > limit
	if truncated {
		data = data[:limit]
	}
	waitErr := cmd.Wait()
	result := journalRead{
		data:      data,
		stderr:    stderr.String(),
		truncated: truncated,
	}
	switch {
	case readErr != nil:
		result.err = readErr
	case waitErr != nil:
		result.err = waitErr
	case truncated:
		result.err = errEventOutputTruncated
	}
	return result
}

var errEventOutputTruncated = errors.New("journal output was truncated")

// eventStderrBuffer keeps only the first limit bytes of command stderr.
type eventStderrBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *eventStderrBuffer) Write(data []byte) (int, error) {
	if b.limit > 0 {
		remaining := b.limit - b.buf.Len()
		if remaining <= 0 {
			return len(data), nil
		}
		if len(data) > remaining {
			data = data[:remaining]
		}
	}
	return b.buf.Write(data)
}

func (b *eventStderrBuffer) String() string { return b.buf.String() }

// eventIndex maps the evidence in a kernel message to stable observation keys.
// A message only gets a hardware key when its evidence is unambiguous.
type eventIndex struct {
	controllersByPCI    map[string]string
	controllersBySAS    map[string]string
	controllersByHost   map[string]string
	devicesByKernel     map[string]string
	devicesBySAS        map[string]string
	devicesByController map[string]string
}

var (
	pciInMessagePattern  = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{4}:)?[0-9a-f]{2}:[0-9a-f]{2}\.[0-7]\b`)
	sasInMessagePattern  = regexp.MustCompile(`(?i)\b0x[0-9a-f]{16}\b`)
	hostInMessagePattern = regexp.MustCompile(`(?i)\bhost([0-9]+)\b`)
	phyHostPattern       = regexp.MustCompile(`(?i)\bphy-([0-9]+):`)
	diskInMessagePattern = regexp.MustCompile(`(?i)\b(?:/dev/)?(sd[a-z]+)\b`)
)

func buildEventIndex(found DiscoveryResult, observedAt string) eventIndex {
	index := eventIndex{
		controllersByPCI:    map[string]string{},
		controllersBySAS:    map[string]string{},
		controllersByHost:   map[string]string{},
		devicesByKernel:     map[string]string{},
		devicesBySAS:        map[string]string{},
		devicesByController: map[string]string{},
	}
	for _, adapter := range found.Adapters {
		key := controllerObservationKey(controllerIdentity(adapter, observedAt), adapter.PCIAddress)
		if address := strings.ToLower(adapter.PCIAddress); address != "" {
			index.controllersByPCI[address] = key
			if len(address) > 7 {
				index.controllersByPCI[address[len(address)-7:]] = key
			}
		}
		if adapter.SASAddress.Available() && adapter.SASAddress.Value != "" {
			index.controllersBySAS[strings.ToLower(adapter.SASAddress.Value)] = key
		}
		for _, host := range adapter.Hosts {
			index.controllersByHost[strings.ToLower(host)] = key
		}
	}
	for _, device := range found.Devices {
		if !isHBADrive(device) {
			continue
		}
		key := deviceObservationKey(deviceIdentity(device, observedAt))
		if device.KernelName != "" {
			index.devicesByKernel[strings.ToLower(device.KernelName)] = key
		}
		if device.SASAddress.Available() && device.SASAddress.Value != "" {
			index.devicesBySAS[strings.ToLower(device.SASAddress.Value)] = key
		}
		if device.PCIAddress != "" {
			if controllerKey := index.controllersByPCI[strings.ToLower(device.PCIAddress)]; controllerKey != "" {
				index.devicesByController[key] = controllerKey
			}
		}
	}
	return index
}

// associate derives hardware keys from a message. Two different controllers in
// one message are ambiguous, so neither is chosen.
func (i eventIndex) associate(message string) (string, string, []string) {
	controllers := map[string]bool{}
	devices := map[string]bool{}
	evidence := []string{}

	for _, match := range pciInMessagePattern.FindAllString(message, -1) {
		address := strings.ToLower(match)
		key := i.controllersByPCI[address]
		if key == "" && len(address) > 7 {
			key = i.controllersByPCI[address[len(address)-7:]]
		}
		if key != "" {
			controllers[key] = true
			evidence = append(evidence, "pci_address="+address)
		}
	}
	for _, match := range sasInMessagePattern.FindAllString(message, -1) {
		address := strings.ToLower(match)
		if key := i.controllersBySAS[address]; key != "" {
			controllers[key] = true
			evidence = append(evidence, "controller_sas="+address)
		}
		if key := i.devicesBySAS[address]; key != "" {
			devices[key] = true
			evidence = append(evidence, "device_sas="+address)
		}
	}
	for _, match := range hostInMessagePattern.FindAllStringSubmatch(message, -1) {
		host := "host" + match[1]
		if key := i.controllersByHost[host]; key != "" {
			controllers[key] = true
			evidence = append(evidence, "scsi_host="+host)
		}
	}
	for _, match := range phyHostPattern.FindAllStringSubmatch(message, -1) {
		host := "host" + match[1]
		if key := i.controllersByHost[host]; key != "" {
			controllers[key] = true
			evidence = append(evidence, "phy_host="+host)
		}
	}
	for _, match := range diskInMessagePattern.FindAllStringSubmatch(message, -1) {
		name := strings.ToLower(match[1])
		if key := i.devicesByKernel[name]; key != "" {
			devices[key] = true
			evidence = append(evidence, "kernel_name="+name)
		}
	}

	controllerKey := ""
	switch len(controllers) {
	case 1:
		for key := range controllers {
			controllerKey = key
		}
	case 0:
	default:
		evidence = append(evidence, "controller_association=ambiguous")
	}
	deviceKey := ""
	switch len(devices) {
	case 1:
		for key := range devices {
			deviceKey = key
		}
	case 0:
	default:
		evidence = append(evidence, "device_association=ambiguous")
	}
	if controllerKey == "" && deviceKey != "" {
		controllerKey = i.devicesByController[deviceKey]
	}
	return controllerKey, deviceKey, evidence
}

// rawJournalEvent is the subset of journalctl JSON the collector uses.
type rawJournalEvent struct {
	Cursor           string          `json:"__CURSOR"`
	Realtime         string          `json:"__REALTIME_TIMESTAMP"`
	Message          json.RawMessage `json:"MESSAGE"`
	Priority         string          `json:"PRIORITY"`
	SyslogIdentifier string          `json:"SYSLOG_IDENTIFIER"`
	Transport        string          `json:"_TRANSPORT"`
	KernelDevice     string          `json:"_KERNEL_DEVICE"`
	Unit             string          `json:"_SYSTEMD_UNIT"`
}

// parseJournalEvents reads journal JSON lines. A malformed line is counted and
// kept out of the model; an unknown message shape is retained as unclassified.
func parseJournalEvents(data []byte, now time.Time, index eventIndex) ([]ControllerEvent, int, int) {
	events := []ControllerEvent{}
	unclassified := 0
	malformed := 0

	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var raw rawJournalEvent
		if err := json.Unmarshal(line, &raw); err != nil {
			malformed++
			continue
		}
		message := journalMessage(raw.Message)
		if message == "" {
			malformed++
			continue
		}
		observed, timestampOK := journalTimestamp(raw.Realtime, now)
		eventType, severity := classifyKernelEvent(message, raw.Priority)
		if eventType == eventTypeUnclassified {
			unclassified++
		}
		controllerKey, deviceKey, evidence := index.associate(message)
		availability := AvailabilityOK
		if !timestampOK {
			availability = AvailabilityMalformed
			evidence = append(evidence, "timestamp=malformed")
		}
		dedupe := strings.TrimSpace(raw.Cursor)
		if dedupe == "" {
			dedupe = "fallback|" + observed.UTC().Format(time.RFC3339Nano) + "|" + message
		}
		event := ControllerEvent{
			ID:            "event:" + shortEventHash(dedupe),
			DedupeKey:     dedupe,
			ControllerKey: controllerKey,
			DeviceKey:     deviceKey,
			Type:          eventType,
			Severity:      severity,
			Source:        eventSourceJournal,
			Message:       trimEventMessage(message),
			ObservedAt:    observed.UTC().Format(time.RFC3339),
			Evidence:      evidence,
			Availability:  availability,
		}
		events = append(events, event)
	}
	if err := scanner.Err(); err != nil {
		malformed++
	}
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].ObservedAt != events[j].ObservedAt {
			return events[i].ObservedAt < events[j].ObservedAt
		}
		return events[i].ID < events[j].ID
	})
	return events, unclassified, malformed
}

// journalMessage accepts the string and byte-array shapes journalctl can emit.
func journalMessage(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return strings.TrimSpace(text)
	}
	var values []int
	if err := json.Unmarshal(raw, &values); err == nil {
		bytes := make([]byte, 0, len(values))
		for _, value := range values {
			if value < 0 || value > 255 {
				return ""
			}
			bytes = append(bytes, byte(value))
		}
		return strings.TrimSpace(string(bytes))
	}
	return ""
}

// journalTimestamp parses the kernel's microsecond realtime stamp. A bad stamp
// keeps the event with the poll time and a malformed availability.
func journalTimestamp(value string, now time.Time) (time.Time, bool) {
	micros, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || micros <= 0 {
		return now, false
	}
	return time.UnixMicro(micros), true
}

func trimEventMessage(message string) string {
	message = strings.TrimSpace(strings.ReplaceAll(message, "\n", " "))
	if len(message) > eventMessageLimit {
		return message[:eventMessageLimit]
	}
	return message
}

func shortEventHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:8])
}

// classifyKernelEvent maps message evidence to a normalized type and severity.
// The first matching domain wins; the classifier never claims a hardware fault
// that the message does not contain.
func classifyKernelEvent(message, priority string) (string, string) {
	lower := strings.ToLower(message)
	prioritySeverity := journalPrioritySeverity(priority)

	switch {
	case containsAny(lower, "pcie bus error", "aer", "correctable error", "uncorrectable error", "nonfatal error", "fatal error"):
		if containsAny(lower, "uncorrectable", "fatal", "nonfatal") {
			return eventTypePCIeAER, eventSeverityHigh
		}
		return eventTypePCIeAER, eventSeverityWarning
	case containsAny(lower, "firmware fault", "firmware error", "fw fault", "mpi2_fault"):
		return eventTypeFirmwareFault, eventSeverityHigh
	case containsAny(lower, "controller reset", "hard reset", "diag reset", "host reset") ||
		(strings.Contains(lower, "reset") && containsAny(lower, "mpt2sas", "mpt3sas", "controller")):
		return eventTypeControllerReset, eventSeverityHigh
	case containsAny(lower, "timeout", "timed out", "abort", "task abort"):
		return eventTypeSCSITimeout, eventSeverityWarning
	case containsAny(lower, "removed", "offline", "device gone", "unable to read", "lost device") &&
		containsAny(lower, "sas", "scsi", "sd", "disk", "device", "phy"):
		return eventTypeDeviceRemoved, eventSeverityHigh
	case containsAny(lower, "attached", "added", "discovered", "recovered", "online"):
		return eventTypeDeviceAdded, eventSeverityNotice
	case containsAny(lower, "loss of dword", "invalid dword", "disparity", "link failure", "phy reset", "phy down", "phy up"):
		return eventTypePHYTransition, eventSeverityWarning
	case containsAny(lower, "scsi error", "sense key", "medium error"):
		return eventTypeSCSITimeout, eventSeverityWarning
	}
	if prioritySeverity == eventSeverityHigh || prioritySeverity == eventSeverityCritical {
		return eventTypeUnclassified, prioritySeverity
	}
	return eventTypeUnclassified, eventSeverityInfo
}

func journalPrioritySeverity(priority string) string {
	value, err := strconv.Atoi(strings.TrimSpace(priority))
	if err != nil {
		return eventSeverityInfo
	}
	switch {
	case value <= 2:
		return eventSeverityCritical
	case value == 3:
		return eventSeverityHigh
	case value == 4:
		return eventSeverityWarning
	case value == 5:
		return eventSeverityNotice
	default:
		return eventSeverityInfo
	}
}

func containsAny(value string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(value, needle) {
			return true
		}
	}
	return false
}

// eventHistory keeps a bounded, process-local ring of recent events and the
// last source report. HBA-10 persists the same records.
type eventHistory struct {
	mu       sync.Mutex
	reader   kernelEventReader
	events   []ControllerEvent
	seen     map[string]bool
	lastPoll time.Time
	report   EventSourceReport
}

func newEventHistory() *eventHistory {
	return &eventHistory{
		reader: newKernelEventReader(),
		events: []ControllerEvent{},
		seen:   map[string]bool{},
	}
}

func (h *eventHistory) setReader(reader kernelEventReader) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reader = reader
	h.events = []ControllerEvent{}
	h.seen = map[string]bool{}
	h.lastPoll = time.Time{}
	h.report = EventSourceReport{}
}

// poll reads the journal when the configured interval has passed. A source
// failure is a report, not an error: cached events remain available.
func (h *eventHistory) poll(settings hbaSettings, found DiscoveryResult, now time.Time) ([]ControllerEvent, EventSourceReport) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if !settings.CollectEvents {
		h.report = EventSourceReport{Source: eventSourceJournal, State: eventStateDisabled, Events: len(h.events), PolledAt: now.UTC().Format(time.RFC3339)}
		return copyEvents(h.events), h.report
	}
	interval, err := time.ParseDuration(settings.EventInterval)
	if err != nil || interval <= 0 {
		interval = 10 * time.Second
	}
	if !h.lastPoll.IsZero() && now.Sub(h.lastPoll) < interval {
		h.report.Events = len(h.events)
		return copyEvents(h.events), h.report
	}
	if h.reader == nil {
		h.report = EventSourceReport{Source: eventSourceJournal, State: stateUnsupported, Detail: "no kernel event reader is configured", Events: len(h.events), PolledAt: now.UTC().Format(time.RFC3339)}
		return copyEvents(h.events), h.report
	}

	since := now.Add(-eventLookback)
	if !h.lastPoll.IsZero() {
		since = h.lastPoll.Add(-time.Second)
	}
	read := h.reader.Read(context.Background(), since)
	h.lastPoll = now

	report := EventSourceReport{
		Source:   eventSourceJournal,
		State:    stateOK,
		Events:   len(h.events),
		PolledAt: now.UTC().Format(time.RFC3339),
	}
	state, detail := classifyEventRead(read)
	if state != stateOK {
		report.State = state
		report.Detail = detail
	}
	if read.truncated && state == stateOK {
		report.State = stateTruncated
		report.Detail = "journal output stopped at the output cap"
	}

	if len(read.data) > 0 {
		index := buildEventIndex(found, observationTimestamp(found))
		events, unclassified, malformed := parseJournalEvents(read.data, now, index)
		report.Unclassified = unclassified
		report.Malformed = malformed
		h.ingestLocked(events)
	}
	report.Events = len(h.events)
	h.report = report
	return copyEvents(h.events), h.report
}

// ingestLocked adds events with cursor deduplication and keeps the ring bounded.
func (h *eventHistory) ingestLocked(events []ControllerEvent) {
	for _, event := range events {
		if event.DedupeKey == "" || h.seen[event.DedupeKey] {
			continue
		}
		h.seen[event.DedupeKey] = true
		h.events = append(h.events, event)
	}
	sort.SliceStable(h.events, func(i, j int) bool {
		if h.events[i].ObservedAt != h.events[j].ObservedAt {
			return h.events[i].ObservedAt < h.events[j].ObservedAt
		}
		return h.events[i].ID < h.events[j].ID
	})
	if len(h.events) > maxStoredKernelEvents {
		h.events = append([]ControllerEvent{}, h.events[len(h.events)-maxStoredKernelEvents:]...)
		h.seen = map[string]bool{}
		for _, event := range h.events {
			h.seen[event.DedupeKey] = true
		}
	}
}

// classifyEventRead separates a missing tool, a denied journal, a timeout and a
// truncation. The caller can then keep monitoring with cached events.
func classifyEventRead(read journalRead) (string, string) {
	text := strings.ToLower(read.stderr + " " + errorText(read.err))
	switch {
	case read.err == nil:
		return stateOK, ""
	case errors.Is(read.err, fs.ErrNotExist), errors.Is(read.err, exec.ErrNotFound):
		return stateMissing, "journalctl was not found"
	case errors.Is(read.err, errEventOutputTruncated):
		return stateTruncated, "journal output stopped at the output cap"
	case errors.Is(read.err, context.DeadlineExceeded), strings.Contains(text, "signal: killed"), strings.Contains(text, "deadline exceeded"):
		return stateError, "journal read timed out"
	case strings.Contains(text, "permission denied"), strings.Contains(text, "not seeing messages"),
		strings.Contains(text, "failed to open"), strings.Contains(text, "access denied"),
		strings.Contains(text, "operation not permitted"):
		return statePermissionDenied, "the journal cannot be read by this user"
	case strings.Contains(text, "no journal files"), strings.Contains(text, "not found"):
		return stateMissing, "no kernel journal is available"
	default:
		return stateError, strings.TrimSpace(read.stderr)
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func copyEvents(events []ControllerEvent) []ControllerEvent {
	return append([]ControllerEvent{}, events...)
}

// hbaEventMetrics exposes the event ring and source health as additive metrics.
func hbaEventMetrics(report EventSourceReport) []map[string]interface{} {
	available := 0.0
	if report.State == stateOK || report.State == stateTruncated {
		available = 1
	}
	return []map[string]interface{}{
		hbaMetric("hba_events_total", float64(report.Events), "count"),
		hbaMetric("hba_events_unclassified_total", float64(report.Unclassified), "count"),
		hbaMetric("hba_events_malformed_total", float64(report.Malformed), "count"),
		hbaMetric("hba_event_source_available", available, "count"),
	}
}

// hbaEventRows renders the recent event ring for the collector table.
func hbaEventRows(events []ControllerEvent) [][]string {
	rows := make([][]string, 0, len(events))
	for _, event := range events {
		rows = append(rows, []string{
			event.ObservedAt,
			event.Type,
			event.Severity,
			event.ControllerKey,
			event.DeviceKey,
			event.Message,
			event.Source,
		})
	}
	return rows
}

// hbaEventSourceRow renders the source state next to the event count.
func hbaEventSourceRow(report EventSourceReport) [][]string {
	return [][]string{{report.Source, report.State, strconv.Itoa(report.Events), report.Detail}}
}
