package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	CanonicalProcessName = "m3tal-hba-monitor"
	PluginName           = "hba-monitor"
	PluginVersion        = "0.1.0"
)

// RPCRequest represents a standard JSON-RPC 2.0 request.
type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCResponse represents a standard JSON-RPC 2.0 response.
type RPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError represents a standard JSON-RPC 2.0 error.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

// setProcessName sets the kernel process name shown by ps and top.
// prctl(PR_SET_NAME) expects a C string, so the null-terminated name has to
// cross into syscall territory with unsafe, as every m3tal daemon does.
func setProcessName(name string) {
	bytes := append([]byte(name), 0)
	// PR_SET_NAME = 15
	syscall.Syscall6(syscall.SYS_PRCTL, 15, uintptr(unsafe.Pointer(&bytes[0])), 0, 0, 0, 0)
}

func main() {
	setProcessName(CanonicalProcessName)

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigChan
		os.Exit(0)
	}()

	runServer(os.Stdin, os.Stdout)
}

// sampler tracks the sampling cadence the daemon advertises. This sampler only
// records that a collection pass is due, so shutdown has real state to stop;
// discovery itself runs synchronously in m3tal.collect.
type sampler struct {
	stop      chan struct{}
	reset     chan struct{}
	done      chan struct{}
	closeOnce sync.Once
	mu        sync.RWMutex
	last      time.Time
}

func startSampler() *sampler {
	s := &sampler{stop: make(chan struct{}), reset: make(chan struct{}, 1), done: make(chan struct{})}
	go s.loop()
	return s
}

// resetInterval wakes the sampler so a changed sample interval takes effect
// immediately instead of after the previously armed timer fires.
func (s *sampler) resetInterval() {
	select {
	case s.reset <- struct{}{}:
	default:
	}
}

func (s *sampler) loop() {
	defer close(s.done)
	for {
		interval, err := time.ParseDuration(currentHbaSettings().SampleInterval)
		if err != nil || interval <= 0 {
			interval = 30 * time.Second
		}
		timer := time.NewTimer(interval)
		select {
		case <-s.stop:
			timer.Stop()
			return
		case <-s.reset:
			timer.Stop()
			continue
		case <-timer.C:
			s.mu.Lock()
			s.last = time.Now()
			s.mu.Unlock()
		}
	}
}

func (s *sampler) lastSample() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.last
}

// close stops the sampler and waits for its loop to exit. It is safe to call
// more than once.
func (s *sampler) close() {
	s.closeOnce.Do(func() { close(s.stop) })
	<-s.done
}

// runServer serves newline-delimited JSON-RPC 2.0 requests. Only protocol
// responses are written to writer; diagnostics belong on stderr.
func runServer(reader io.Reader, writer io.Writer) {
	initHbaSettings()
	sample := startSampler()
	defer sample.close()

	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}

		var req RPCRequest
		if err := json.Unmarshal(line, &req); err != nil {
			sendError(writer, nil, -32700, "Parse error: "+err.Error())
			continue
		}

		if handleRequest(writer, &req, sample) {
			return
		}
	}
}

// handleRequest dispatches one request and reports whether the daemon should
// stop serving.
func handleRequest(writer io.Writer, req *RPCRequest, sample *sampler) bool {
	switch req.Method {
	case "m3tal.init":
		handleInit(writer, req, sample)
	case "m3tal.collect":
		handleCollect(writer, req, sample)
	case "m3tal.action":
		handleAction(writer, req, sample)
	case "m3tal.shutdown":
		handleShutdown(writer, req, sample)
		return true
	default:
		sendError(writer, req.ID, -32601, fmt.Sprintf("Method not found: %s", req.Method))
	}
	return false
}

func handleInit(writer io.Writer, req *RPCRequest, sample *sampler) {
	result := map[string]interface{}{
		"name":         PluginName,
		"version":      PluginVersion,
		"process_name": CanonicalProcessName,
		"status":       "ok",
		"capabilities": []string{"collector", "settings", "ui_view", "ui_widget"},
	}
	if values, err := settingsFromInitParams(req.Params); err != nil {
		result["status"] = "degraded"
		result["settings_error"] = err.Error()
	} else if values != nil {
		settings, applyErr := validateHbaSettings(currentHbaSettings(), values)
		if applyErr != nil {
			result["status"] = "degraded"
			result["settings_error"] = applyErr.Error()
		} else {
			storeHbaSettings(settings)
			sample.resetInterval()
		}
	}
	sendResult(writer, req.ID, result)
}

// hbaMetric builds one collector metric in the shape Core expects.
func hbaMetric(name string, value interface{}, unit string) map[string]interface{} {
	return map[string]interface{}{
		"name":     name,
		"value":    value,
		"unit":     unit,
		"category": "hba",
		"status":   "ok",
	}
}

// sysfsMount is the tree the collector reads.
const sysfsMount = "/sys"

// pcieHistory holds the per-pass link/AER comparison state. Raw evidence is
// snapshotted per pass; only deltas and change annotations depend on this state.
var pcieHistory = newPCIeTracker()

// topologyHistory holds the process-local PHY/port comparison state. Raw
// topology evidence is always rebuilt from sysfs; only change annotations and
// removal findings depend on this state.
var topologyHistory = newTopologyTracker()

// runDiscovery performs one bounded, read-only pass over sysfs.
func runDiscovery() DiscoveryResult {
	now := time.Now()
	found := discoverHardware(realSysfs{root: sysfsMount}, now, runtime.GOOS)
	pcieHistory.observe(found.Adapters, now)
	topologyHistory.observe(&found.Topology, now)
	return found
}

// hbaFailedSources counts sources that could not be read, so a degraded pass
// shows up as a metric and not only in a message.
func hbaFailedSources(sources []SourceReport) int {
	failed := 0
	for _, source := range sources {
		switch source.State {
		case stateOK, stateMissing, stateTruncated:
		default:
			failed++
		}
	}
	return failed
}

// fieldText renders a sysfs field for a table cell without turning an
// unreadable value into a blank one.
func fieldText(field Field) string {
	if field.Available() {
		return field.Value
	}
	return "unavailable (" + field.State + ")"
}

// sourceSummary lists each source with its state so a partial pass reads at a
// glance in the collector message.
func sourceSummary(sources []SourceReport) string {
	parts := make([]string, 0, len(sources))
	for _, source := range sources {
		parts = append(parts, source.Name+"="+source.State)
	}
	return strings.Join(parts, ", ")
}

// discoveryMessage summarizes one pass for the collector message.
func discoveryMessage(found DiscoveryResult) string {
	identified := 0
	for _, adapter := range found.Adapters {
		if adapter.Supported {
			identified++
		}
	}
	return fmt.Sprintf("Discovered %d adapter(s) (%d identified), %d SCSI host(s), %d SCSI-attached block device(s), %d SAS port(s) and %d SAS PHY(s). Sources: %s.",
		len(found.Adapters), identified, len(found.SCSIHosts), len(found.Devices), len(found.Topology.Ports), len(found.Topology.PHYs), sourceSummary(found.Sources))
}

// hbaCollectMetrics builds the collector metrics, including how much the last
// discovery pass actually managed to read.
func hbaCollectMetrics(settings hbaSettings, sample *sampler, found DiscoveryResult) []map[string]interface{} {
	interval := durationSeconds("sample_interval", settings.SampleInterval, 30*time.Second)
	lastSampleUnix := 0.0
	if lastSample := sample.lastSample(); !lastSample.IsZero() {
		lastSampleUnix = float64(lastSample.Unix())
	}
	metrics := []map[string]interface{}{
		hbaMetric("hba_sample_interval_seconds", interval, "seconds"),
		hbaMetric("hba_retention_days", float64(settings.RetentionDays), "days"),
		hbaMetric("hba_last_sample_timestamp", lastSampleUnix, "unix"),
		hbaMetric("hba_controllers_total", float64(len(found.Adapters)), "count"),
		hbaMetric("hba_scsi_hosts_total", float64(len(found.SCSIHosts)), "count"),
		hbaMetric("hba_adapters_unknown_total", float64(hbaUnknownAdapters(found.Adapters)), "count"),
		hbaMetric("hba_devices_total", float64(len(found.Devices)), "count"),
		hbaMetric("hba_discovery_duration_ms", float64(found.DurationMS), "milliseconds"),
		hbaMetric("hba_discovery_sources_failed", float64(hbaFailedSources(found.Sources)), "count"),
	}
	metrics = append(metrics, hbaPCIeMetrics(found.Adapters)...)
	return append(metrics, hbaTopologyMetrics(found)...)
}

// hbaPCIeMetrics reports the additive PCIe/AER counts. AER sums include only
// readable totals and numeric deltas; unavailable adapters stay visible through
// the unavailable count and table states instead of being counted as zero.
func hbaPCIeMetrics(adapters []Adapter) []map[string]interface{} {
	limited := 0
	down := 0
	unavailable := 0
	changes := 0
	aerUnavailable := 0
	correctableTotal := 0.0
	correctableDelta := 0.0
	uncorrectableTotal := 0.0
	uncorrectableDelta := 0.0

	for _, adapter := range adapters {
		switch adapter.PCIe.Link.State {
		case pcieLinkLimited:
			limited++
		case pcieLinkDown:
			down++
		case pcieLinkUnknown, "":
			unavailable++
		}
		if adapter.PCIe.Link.Changed {
			changes++
		}
		if pcieAERUnavailable(adapter.PCIe.AER) {
			aerUnavailable++
		}
		if total, ok := aerTotalValue(adapter.PCIe.AER.Correctable); ok {
			correctableTotal += float64(total)
		}
		if adapter.PCIe.AER.Correctable.Delta != nil {
			correctableDelta += float64(*adapter.PCIe.AER.Correctable.Delta)
		}
		if total, ok := aerTotalValue(adapter.PCIe.AER.Uncorrectable); ok {
			uncorrectableTotal += float64(total)
		}
		if adapter.PCIe.AER.Uncorrectable.Delta != nil {
			uncorrectableDelta += float64(*adapter.PCIe.AER.Uncorrectable.Delta)
		}
	}

	return []map[string]interface{}{
		hbaMetric("hba_pcie_link_limited_total", float64(limited), "count"),
		hbaMetric("hba_pcie_link_down_total", float64(down), "count"),
		hbaMetric("hba_pcie_link_unavailable_total", float64(unavailable), "count"),
		hbaMetric("hba_pcie_link_changes_total", float64(changes), "count"),
		hbaMetric("hba_pcie_aer_unavailable_total", float64(aerUnavailable), "count"),
		hbaMetric("hba_pcie_aer_correctable_total", correctableTotal, "count"),
		hbaMetric("hba_pcie_aer_correctable_delta", correctableDelta, "count"),
		hbaMetric("hba_pcie_aer_uncorrectable_total", uncorrectableTotal, "count"),
		hbaMetric("hba_pcie_aer_uncorrectable_delta", uncorrectableDelta, "count"),
	}
}

// hbaAdapterRows renders identified adapters as table rows. An unidentified
// family is still listed, with its status, so unsupported hardware stays
// discoverable instead of disappearing from the collector.
func hbaAdapterRows(found DiscoveryResult) [][]string {
	drives := map[string]int{}
	for _, device := range found.Devices {
		drives[device.HostName]++
	}
	rows := make([][]string, 0, len(found.Adapters))
	for _, adapter := range found.Adapters {
		driveCount := 0
		for _, host := range adapter.Hosts {
			driveCount += drives[host]
		}
		hosts := strings.Join(adapter.Hosts, ", ")
		if hosts == "" {
			hosts = "none"
		}
		status := "unknown family"
		if adapter.Supported {
			status = "supported"
		}
		rows = append(rows, []string{
			adapter.PCIAddress,
			adapter.Family,
			adapter.Model,
			status,
			hosts,
			fieldText(adapter.Driver),
			fieldText(adapter.Firmware),
			fieldText(adapter.SASAddress),
			fieldText(adapter.PHYs),
			strconv.Itoa(driveCount),
		})
	}
	return rows
}

// hbaUnknownAdapters counts adapters the registry could not identify.
func hbaUnknownAdapters(adapters []Adapter) int {
	unknown := 0
	for _, adapter := range adapters {
		if !adapter.Supported {
			unknown++
		}
	}
	return unknown
}

// hbaDeviceRows renders discovered block devices as table rows. The kernel name
// is shown for operators next to the identity that is actually used.
func hbaDeviceRows(found DiscoveryResult) [][]string {
	rows := make([][]string, 0, len(found.Devices))
	for _, device := range found.Devices {
		rows = append(rows, []string{
			device.Identity,
			device.KernelName,
			fieldText(device.Vendor),
			fieldText(device.Model),
			fieldText(device.Serial),
			device.HostName,
			device.IdentityBasis,
		})
	}
	return rows
}

// hbaPCIeRows renders one row per adapter. PCIe fields are never blank: an
// unavailable value carries its state, and a first observation says baseline.
func hbaPCIeRows(found DiscoveryResult) [][]string {
	adapters := append([]Adapter{}, found.Adapters...)
	sort.Slice(adapters, func(i, j int) bool { return adapters[i].PCIAddress < adapters[j].PCIAddress })
	rows := make([][]string, 0, len(adapters))
	for _, adapter := range adapters {
		name := adapter.Family
		if name == "" {
			name = modelUnknown
		}
		if adapter.Model != "" && adapter.Model != modelUnknown {
			name += " " + adapter.Model
		}
		linkState := adapter.PCIe.Link.State
		if linkState == "" {
			linkState = pcieLinkUnknown
		}
		changed := "no"
		if adapter.PCIe.Link.Baseline {
			changed = "baseline"
		} else if adapter.PCIe.Link.Changed {
			changed = "yes"
		}
		rows = append(rows, []string{
			adapter.PCIAddress,
			name,
			pcieCapabilityText(adapter.PCIe.Link),
			pcieNegotiatedText(adapter.PCIe.Link),
			linkState,
			changed,
			pcieFieldText(adapter.PCIe.AER.Correctable.Total),
			pcieDeltaText(adapter.PCIe.AER.Correctable),
			pcieFieldText(adapter.PCIe.AER.Uncorrectable.Total),
			pcieDeltaText(adapter.PCIe.AER.Uncorrectable),
		})
	}
	return rows
}

// hbaTopologyMetrics reports raw topology counts. Counter deltas and health
// verdicts are deliberately left to later monitoring tasks.
func hbaTopologyMetrics(found DiscoveryResult) []map[string]interface{} {
	active, disabled, unknown, changed := 0, 0, 0, 0
	for _, phy := range found.Topology.PHYs {
		switch sasPHYLinkState(phy) {
		case sasLinkActive:
			active++
		case sasLinkDisabled:
			disabled++
		default:
			unknown++
		}
		if phy.Changed {
			changed++
		}
	}
	return []map[string]interface{}{
		hbaMetric("hba_sas_ports_total", float64(len(found.Topology.Ports)), "count"),
		hbaMetric("hba_sas_phys_total", float64(len(found.Topology.PHYs)), "count"),
		hbaMetric("hba_sas_phys_active_total", float64(active), "count"),
		hbaMetric("hba_sas_phys_disabled_total", float64(disabled), "count"),
		hbaMetric("hba_sas_phys_unavailable_total", float64(unknown), "count"),
		hbaMetric("hba_sas_phys_changes_total", float64(changed), "count"),
		hbaMetric("hba_sas_expanders_total", float64(len(found.Topology.Expanders)), "count"),
		hbaMetric("hba_sas_enclosures_total", float64(len(found.Topology.Enclosures)), "count"),
	}
}

// hbaSASPortRows renders the logical port layer, including expander ports.
func hbaSASPortRows(found DiscoveryResult) [][]string {
	rows := make([][]string, 0, len(found.Topology.Ports))
	for _, port := range found.Topology.Ports {
		controller := port.ControllerPCI
		if controller == "" {
			controller = "unknown"
		}
		kind := port.Kind
		if kind == "" {
			kind = sasKindUnknown
		}
		state := sasPortState(port)
		changed := "no"
		if port.Changed {
			changed = "yes"
		}
		devices := 0
		if port.EndpointSCSIAddress != "" {
			devices = 1
		}
		rows = append(rows, []string{
			controller,
			port.Name,
			kind,
			fieldText(port.SASAddress),
			fieldText(port.NumPHYs),
			strconv.Itoa(devices),
			state,
			changed,
		})
	}
	return rows
}

// hbaSASPHYRows renders every collected PHY. The empty-PHY preference only
// hides unattached rows from the table; it never removes evidence from the
// normalized model.
func hbaSASPHYRows(found DiscoveryResult, showEmpty bool) [][]string {
	rows := make([][]string, 0, len(found.Topology.PHYs))
	for _, phy := range found.Topology.PHYs {
		attachedAddress := phy.EndpointSASAddress
		if !attachedAddress.Available() && phy.AttachedSASAddress.Available() {
			attachedAddress = phy.AttachedSASAddress
		}
		if !showEmpty && phy.EndpointName == "" && !phy.AttachedSASAddress.Available() {
			continue
		}
		controller := phy.ControllerPCI
		if controller == "" {
			controller = "unknown"
		}
		port := phy.PortName
		if port == "" {
			port = "unassigned"
		}
		kind := phy.Kind
		if kind == "" {
			kind = sasKindUnknown
		}
		changed := "no"
		if phy.Changed {
			changed = "yes"
		}
		rows = append(rows, []string{
			controller,
			port,
			phy.Name,
			fieldText(phy.PHYIdentifier),
			kind,
			fieldText(phy.SASAddress),
			fieldText(attachedAddress),
			fieldText(phy.NegotiatedRate),
			sasPHYLinkState(phy),
			fieldText(phy.InvalidDWORD),
			fieldText(phy.DisparityErrors),
			fieldText(phy.LossOfSync),
			fieldText(phy.ResetProblems),
			fieldText(phy.LinkFailures),
			changed,
		})
	}
	return rows
}

// hbaEnclosureRows renders best-effort enclosure evidence.
func hbaEnclosureRows(found DiscoveryResult) [][]string {
	rows := make([][]string, 0, len(found.Topology.Enclosures))
	for _, enclosure := range found.Topology.Enclosures {
		controller := enclosure.ControllerPCI
		if controller == "" {
			controller = "unknown"
		}
		state := "present"
		if !enclosure.SlotCount.Available() {
			state = "partial"
		}
		rows = append(rows, []string{
			controller,
			enclosure.Name,
			fieldText(enclosure.SASAddress),
			fieldText(enclosure.SlotCount),
			state,
		})
	}
	return rows
}

// hbaCollectTables builds the collector tables from one discovery pass using the
// active settings. It stays as the single-argument entry point used by existing
// callers; collectResponse uses the explicit settings variant.
func hbaCollectTables(found DiscoveryResult) []map[string]interface{} {
	return hbaCollectTablesWithSettings(currentHbaSettings(), found)
}

// hbaCollectTablesWithSettings builds the collector tables with an explicit
// settings snapshot, so a collect response and its tables share one view.
func hbaCollectTablesWithSettings(settings hbaSettings, found DiscoveryResult) []map[string]interface{} {
	return []map[string]interface{}{
		{
			"id":      "hba_controllers",
			"title":   "HBA Controllers",
			"headers": []string{"PCI Address", "Family", "Model", "Status", "Host(s)", "Driver", "Firmware", "SAS Address", "PHYs", "Drives"},
			"rows":    hbaAdapterRows(found),
		},
		{
			"id":      "hba_devices",
			"title":   "Attached Block Devices",
			"headers": []string{"Identity", "Kernel Name", "Vendor", "Model", "Serial", "Host", "Identity Basis"},
			"rows":    hbaDeviceRows(found),
		},
		{
			"id":      "hba_pcie_links",
			"title":   "PCIe Links",
			"headers": []string{"PCI Address", "Adapter", "Capability", "Negotiated", "Link", "Changed", "AER Correctable", "Δ Correctable", "AER Uncorrectable", "Δ Uncorrectable"},
			"rows":    hbaPCIeRows(found),
		},
		{
			"id":      "hba_sas_ports",
			"title":   "SAS Ports",
			"headers": []string{"Controller", "Port", "Kind", "SAS Address", "PHYs", "Devices", "State", "Changed"},
			"rows":    hbaSASPortRows(found),
		},
		{
			"id":      "hba_sas_phys",
			"title":   "SAS PHYs",
			"headers": []string{"Controller", "Port", "PHY", "PHY ID", "Kind", "SAS Address", "Attached SAS", "Negotiated", "Link", "Invalid DWORD", "Disparity", "Loss Sync", "Reset", "Link Failures", "Changed"},
			"rows":    hbaSASPHYRows(found, settings.UIShowEmptyPhys),
		},
		{
			"id":      "hba_enclosures",
			"title":   "SAS Enclosures",
			"headers": []string{"Controller", "Enclosure", "SAS Address", "Slots", "State"},
			"rows":    hbaEnclosureRows(found),
		},
	}
}

// collectResponse builds the m3tal.collect result. It is separate from the
// handler so the whole response contract — health, message, metrics, tables and
// adapter JSON — can be assembled from a fixture pass without real sysfs.
func collectResponse(settings hbaSettings, sample *sampler, found DiscoveryResult) map[string]interface{} {
	telemetry := hbaSettingsPayload(settings)
	telemetry["discovery"] = found
	// The normalized model is derived from the same snapshot as the tables, but
	// it is a separate contract: no table, header or row is consulted here.
	telemetry["observations"] = buildObservationSet(found)
	return map[string]interface{}{
		"status":    "ok",
		"timestamp": time.Now().Unix(),
		"healthy":   found.Status == discoveryOK,
		"metrics":   hbaCollectMetrics(settings, sample, found),
		"tables":    hbaCollectTablesWithSettings(settings, found),
		"telemetry": telemetry,
		"message":   discoveryMessage(found),
	}
}

func handleCollect(writer io.Writer, req *RPCRequest, sample *sampler) {
	settings := currentHbaSettings()
	found := runDiscovery()
	sendResult(writer, req.ID, collectResponse(settings, sample, found))
}

func handleAction(writer io.Writer, req *RPCRequest, sample *sampler) {
	var params struct {
		ActionID string                 `json:"action_id"`
		Args     map[string]interface{} `json:"args"`
		Config   map[string]interface{} `json:"config"`
	}
	if len(req.Params) > 0 {
		// Reject the whole request on a decode error: partially decoded values
		// must never be applied as a settings change.
		if err := json.Unmarshal(req.Params, &params); err != nil {
			sendError(writer, req.ID, -32602, "Invalid action parameters: "+err.Error())
			return
		}
	}

	switch params.ActionID {
	case "get_settings":
		sendResult(writer, req.ID, map[string]interface{}{
			"success":  true,
			"settings": hbaSettingsPayload(currentHbaSettings()),
		})
	case "set_settings":
		values := params.Args
		if values == nil {
			values = params.Config
		}
		if nested, ok := values["config"].(map[string]interface{}); ok {
			values = nested
		}
		settings, err := validateHbaSettings(currentHbaSettings(), values)
		if err != nil {
			sendResult(writer, req.ID, map[string]interface{}{"success": false, "error": err.Error()})
			return
		}
		if err := saveHbaSettings(settings); err != nil {
			message := "failed to persist settings: " + err.Error()
			sendResult(writer, req.ID, map[string]interface{}{"success": false, "error": message})
			return
		}
		storeHbaSettings(settings)
		sample.resetInterval()
		sendResult(writer, req.ID, map[string]interface{}{
			"success":  true,
			"settings": hbaSettingsPayload(settings),
		})
	default:
		sendResult(writer, req.ID, map[string]interface{}{
			"success": false,
			"error":   fmt.Sprintf("unsupported action: %s", params.ActionID),
		})
	}
}

func handleShutdown(writer io.Writer, req *RPCRequest, sample *sampler) {
	sample.close()
	sendResult(writer, req.ID, map[string]string{"status": "ok"})
}

func sendResult(writer io.Writer, id interface{}, result interface{}) {
	raw, err := json.Marshal(result)
	if err != nil {
		sendError(writer, id, -32603, "Internal error: "+err.Error())
		return
	}
	resp := RPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  raw,
	}
	writeResponse(writer, resp)
}

// writeResponse writes a single JSON-RPC response line to the client.
func writeResponse(writer io.Writer, resp RPCResponse) {
	data, _ := json.Marshal(resp)
	fmt.Fprintf(writer, "%s\n", data)
}

func sendError(writer io.Writer, id interface{}, code int, message string) {
	resp := RPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &RPCError{
			Code:    code,
			Message: message,
		},
	}
	writeResponse(writer, resp)
}
