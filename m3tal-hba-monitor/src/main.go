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
	PluginVersion        = "0.13.0"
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
	hbaHistory.ensure(time.Now(), currentHbaSettings().RetentionDays)
	defer hbaHistory.close()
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

// driveHistory holds first/last seen, Linux path history and disappearance
// state for HBA drives. It is process-local: a daemon restart begins a new
// baseline, and durable history stays HBA-10's responsibility.
var driveHistory = newDriveTracker()

// sasHealthHistory keeps smartctl results for smart_interval. It is
// process-local like the other baselines; HBA-10 owns durable history.
var sasHealthHistory = newSASHealthCache()

// kernelEventHistory keeps the recent kernel event ring. It is process-local
// until HBA-10 persists the records.
var kernelEventHistory = newEventHistory()

// runDiscovery performs one bounded, read-only pass over sysfs.
func runDiscovery() DiscoveryResult {
	now := time.Now()
	found := discoverHardware(realSysfs{root: sysfsMount}, now, runtime.GOOS)
	pcieHistory.observe(found.Adapters, now)
	topologyHistory.observe(&found.Topology, now)
	found.DriveChanges = driveHistory.observe(found.Devices, drivePassComplete(found), now)
	return found
}

// driveSourceUsable reports whether a pass read every source that decides which
// drives are HBA-attached and what their stable identity is. Only then can a
// missing drive be treated as a disappearance rather than a read failure.
func driveSourceUsable(sources []SourceReport) bool {
	return sourcesReadable(sources, "pci", "scsi_host", "sas_device", "block")
}

// drivePassComplete additionally requires every host's PCI attachment to be
// resolved. A source can read successfully while one host link is unreadable;
// that pass cannot conclude that a drive disappeared.
func drivePassComplete(found DiscoveryResult) bool {
	return driveSourceUsable(found.Sources) && !found.AttachmentUncertain
}

// hbaDriveClasses splits the raw block snapshot into the drives the HBA owns and
// the two reasons a device is not one. The model, table, metrics and lifecycle
// all derive their HBA set from this one classification.
func hbaDriveClasses(found DiscoveryResult) (drives []BlockDevice, nonHBA, nonDisk, unknown int) {
	drives = make([]BlockDevice, 0, len(found.Devices))
	tally := driveAttachmentTally{}
	for _, device := range found.Devices {
		if isHBADrive(device) {
			drives = append(drives, device)
			continue
		}
		tally.add(device)
	}
	return drives, tally.nonHBA, tally.nonDisk, tally.unknown
}

// hbaStorageDevices keeps only devices with controller topology evidence. The
// raw snapshot still carries every SCSI-attached block device.
func hbaStorageDevices(found DiscoveryResult) []BlockDevice {
	drives, _, _, _ := hbaDriveClasses(found)
	return drives
}

func hbaDriveProtocolCounts(devices []BlockDevice) (sas, sata, unknown int) {
	for _, device := range devices {
		switch device.Protocol {
		case driveProtocolSAS:
			sas++
		case driveProtocolSATA:
			sata++
		default:
			unknown++
		}
	}
	return sas, sata, unknown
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
	drives, nonHBA, nonDisk, uncertain := hbaDriveClasses(found)
	sas, sata, unknown := hbaDriveProtocolCounts(drives)
	return fmt.Sprintf(
		"Discovered %d adapter(s) (%d identified), %d SCSI host(s), "+
			"%d HBA-attached drive(s) (%d SAS, %d SATA, %d unknown protocol), "+
			"%d non-HBA block device(s), %d non-disk block device(s), "+
			"%d uncertain-attachment block device(s), %d SAS port(s) and %d SAS PHY(s). "+
			"Sources: %s.",
		len(found.Adapters), identified, len(found.SCSIHosts), len(drives), sas, sata, unknown,
		nonHBA, nonDisk, uncertain, len(found.Topology.Ports), len(found.Topology.PHYs),
		sourceSummary(found.Sources),
	)
}

// hbaCollectMetrics builds the collector metrics without drive-health probes.
// The collector wraps this with the SAS/SCSI results from the same pass.
func hbaCollectMetrics(settings hbaSettings, sample *sampler, found DiscoveryResult) []map[string]interface{} {
	return hbaCollectMetricsWithHealth(settings, sample, found, nil)
}

// hbaCollectMetricsWithHealth builds the collector metrics, including how much
// the last discovery pass actually managed to read and the SAS/SCSI health
// counts. Health is additive evidence; it never changes the discovery status.
func hbaCollectMetricsWithHealth(
	settings hbaSettings,
	sample *sampler,
	found DiscoveryResult,
	sasHealth map[string]SASSCSIHealth,
) []map[string]interface{} {
	interval := durationSeconds("sample_interval", settings.SampleInterval, 30*time.Second)
	lastSampleUnix := 0.0
	if lastSample := sample.lastSample(); !lastSample.IsZero() {
		lastSampleUnix = float64(lastSample.Unix())
	}
	drives, nonHBA, nonDisk, uncertain := hbaDriveClasses(found)
	sas, sata, unknown := hbaDriveProtocolCounts(drives)
	metrics := []map[string]interface{}{
		hbaMetric("hba_sample_interval_seconds", interval, "seconds"),
		hbaMetric("hba_retention_days", float64(settings.RetentionDays), "days"),
		hbaMetric("hba_last_sample_timestamp", lastSampleUnix, "unix"),
		hbaMetric("hba_controllers_total", float64(len(found.Adapters)), "count"),
		hbaMetric("hba_scsi_hosts_total", float64(len(found.SCSIHosts)), "count"),
		hbaMetric("hba_adapters_unknown_total", float64(hbaUnknownAdapters(found.Adapters)), "count"),
		hbaMetric("hba_devices_total", float64(len(drives)), "count"),
		hbaMetric("hba_drive_protocol_sas_total", float64(sas), "count"),
		hbaMetric("hba_drive_protocol_sata_total", float64(sata), "count"),
		hbaMetric("hba_drive_protocol_unknown_total", float64(unknown), "count"),
		hbaMetric("hba_non_hba_block_devices_total", float64(nonHBA), "count"),
		hbaMetric("hba_non_disk_block_devices_total", float64(nonDisk), "count"),
		hbaMetric("hba_unknown_attachment_block_devices_total", float64(uncertain), "count"),
		hbaMetric("hba_discovery_duration_ms", float64(found.DurationMS), "milliseconds"),
		hbaMetric("hba_discovery_sources_failed", float64(hbaFailedSources(found.Sources)), "count"),
	}
	metrics = append(metrics, hbaSASHealthMetrics(sasHealth)...)
	return append(metrics, hbaPCIeMetrics(found.Adapters)...)
}

// hbaSASHealthMetrics counts SAS/SCSI health records. Status counts cover the
// drive verdict, and availability counts cover missing or unsupported evidence;
// a failure record stays status unknown with a distinct availability.
func hbaSASHealthMetrics(sasHealth map[string]SASSCSIHealth) []map[string]interface{} {
	statusCounts := map[HealthStatus]int{}
	availabilityCounts := map[Availability]int{}
	for _, health := range sasHealth {
		statusCounts[health.Status]++
		availabilityCounts[health.Availability]++
	}
	return []map[string]interface{}{
		hbaMetric("hba_sas_scsi_health_drives_total", float64(len(sasHealth)), "count"),
		hbaMetric("hba_sas_scsi_health_ok_total", float64(statusCounts[HealthOK]), "count"),
		hbaMetric("hba_sas_scsi_health_degraded_total", float64(statusCounts[HealthDegraded]), "count"),
		hbaMetric("hba_sas_scsi_health_unknown_total", float64(statusCounts[HealthUnknown]), "count"),
		hbaMetric("hba_sas_scsi_health_unavailable_total", float64(availabilityCounts[AvailabilityUnavailable]), "count"),
		hbaMetric("hba_sas_scsi_health_unsupported_total", float64(availabilityCounts[AvailabilityUnsupported]), "count"),
		hbaMetric("hba_sas_scsi_health_permission_denied_total", float64(availabilityCounts[AvailabilityPermissionDenied]), "count"),
		hbaMetric("hba_sas_scsi_health_error_total", float64(availabilityCounts[AvailabilityError]), "count"),
	}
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
	for _, device := range hbaStorageDevices(found) {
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

// hbaDeviceRows renders discovered HBA drives without health probes. The
// collector wraps this with the SAS/SCSI results from the same pass.
func hbaDeviceRows(found DiscoveryResult) [][]string {
	return hbaDeviceRowsWithHealth(found, nil)
}

// hbaDeviceRowsWithHealth renders discovered HBA drives as table rows. Non-HBA
// block devices stay in the raw snapshot but never appear as HBA drives. The
// Linux path is shown for operators next to the identity that is actually used,
// and SAS health is shown only for the drive it was collected for.
func hbaDeviceRowsWithHealth(found DiscoveryResult, sasHealth map[string]SASSCSIHealth) [][]string {
	observedAt := observationTimestamp(found)
	drives := hbaStorageDevices(found)
	keyCounts := map[string]int{}
	for _, device := range drives {
		if key := driveHistoryKey(device); key != "" {
			keyCounts[key]++
		}
	}
	rows := make([][]string, 0, len(drives))
	for _, device := range drives {
		ambiguous := keyCounts[driveHistoryKey(device)] > 1
		identity, basis := driveTableIdentity(device, ambiguous)
		health, hasHealth := sasHealth[sasHealthKey(device)]
		sas := driveHealthFor(device.Protocol, observedAt, health, hasHealth).SASSCSI
		rows = append(rows, []string{
			identity,
			basis,
			linuxPathOf(device.KernelName),
			device.Protocol,
			fieldText(device.Vendor),
			fieldText(device.Model),
			fieldText(device.Serial),
			fieldText(device.WWID),
			fieldText(device.SASAddress),
			capacityText(device.Size),
			device.SCSIAddress,
			device.HostName,
			device.PCIAddress,
			timestampText(device.FirstSeen),
			timestampText(device.LastSeen),
			sasHealthTableText(sas),
			measurementTableText(sas.Temperature),
			measurementTableText(sas.MediaErrors),
			measurementTableText(sas.GrownDefects),
		})
	}
	return rows
}

// sasHealthTableText keeps a status readable next to its availability. A failed
// probe never looks like a healthy drive.
func sasHealthTableText(health SASSCSIHealth) string {
	status := string(health.Status)
	if health.Availability != AvailabilityOK && health.Availability != AvailabilityUnknown {
		status += " (" + string(health.Availability)
		if health.Failure != "" {
			status += ": " + health.Failure
		}
		status += ")"
	}
	return status
}

// measurementTableText renders one health measurement for a table cell. A
// missing value shows its availability instead of a blank or a zero.
func measurementTableText(measurement Measurement) string {
	if measurement.Available() {
		if measurement.Value != nil {
			return strconv.FormatFloat(*measurement.Value, 'f', -1, 64) + " " + measurement.Unit
		}
		if measurement.Text != "" {
			return measurement.Text
		}
		return "ok"
	}
	return "unavailable (" + string(measurement.Availability) + ")"
}

// driveTableIdentity shows the same stable identity the normalized model keys by.
// A duplicated stable identity is ambiguous in the model, so the table shows the
// local key and says so instead of pretending the rows are correlatable; an
// unresolved drive falls back to its raw display identity.
func driveTableIdentity(device BlockDevice, ambiguous bool) (identity, basis string) {
	if ambiguous {
		return localDriveKey(device), "ambiguous"
	}
	model := deviceIdentity(device, "")
	if model.StableID != "" {
		return model.StableID, string(model.Basis)
	}
	return device.Identity, device.IdentityBasis
}

// capacityText renders the kernel sector count in bytes for the collector table.
func capacityText(field Field) string {
	if bytes, ok := capacityBytes(field); ok {
		return strconv.FormatUint(bytes, 10) + " bytes"
	}
	return fieldText(field)
}

// timestampText keeps an empty lifecycle timestamp explicit in the table instead
// of rendering it as an indistinguishable blank cell.
func timestampText(value string) string {
	if value == "" {
		return "not tracked"
	}
	return value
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

// hbaCollectTables builds the collector tables without health probes. The
// collector wraps this with the SAS/SCSI results from the same pass.
func hbaCollectTables(found DiscoveryResult) []map[string]interface{} {
	return hbaCollectTablesWithHealth(found, nil)
}

// hbaCollectTablesWithHealth builds the collector tables from one discovery
// pass and its SAS/SCSI health results.
func hbaCollectTablesWithHealth(found DiscoveryResult, sasHealth map[string]SASSCSIHealth) []map[string]interface{} {
	return []map[string]interface{}{
		{
			"id":      "hba_controllers",
			"title":   "HBA Controllers",
			"headers": []string{"PCI Address", "Family", "Model", "Status", "Host(s)", "Driver", "Firmware", "SAS Address", "PHYs", "Drives"},
			"rows":    hbaAdapterRows(found),
		},
		{
			"id":    "hba_devices",
			"title": "HBA-Attached Drives",
			"headers": []string{
				"Identity", "Identity Basis", "Linux Path", "Protocol", "Vendor", "Model", "Serial",
				"WWN", "SAS Address", "Capacity", "SCSI Address", "Host", "Controller", "First Seen",
				"Last Seen", "SAS Health", "SAS Temp", "Media Errors", "Grown Defects",
			},
			"rows": hbaDeviceRowsWithHealth(found, sasHealth),
		},
		{
			"id":      "hba_pcie_links",
			"title":   "PCIe Links",
			"headers": []string{"PCI Address", "Adapter", "Capability", "Negotiated", "Link", "Changed", "AER Correctable", "Δ Correctable", "AER Uncorrectable", "Δ Uncorrectable"},
			"rows":    hbaPCIeRows(found),
		},
	}
}

// collectResponse builds the m3tal.collect result without health probes. It is
// separate from the handler so the whole response contract can be assembled from
// a fixture pass without real sysfs or smartctl.
func collectResponse(settings hbaSettings, sample *sampler, found DiscoveryResult) map[string]interface{} {
	return collectResponseWithHealth(settings, sample, found, nil)
}

// collectResponseWithHealth builds the m3tal.collect result. The normalized
// model, metrics and tables all consume the same probe results, but none of them
// consumes another's output.
func collectResponseWithHealth(
	settings hbaSettings,
	sample *sampler,
	found DiscoveryResult,
	sasHealth map[string]SASSCSIHealth,
) map[string]interface{} {
	telemetry := hbaSettingsPayload(settings)
	telemetry["discovery"] = found
	// The normalized model is derived from the same snapshot as the tables, but
	// it is a separate contract: no table, header or row is consulted here.
	observations := buildObservationSetWithHealth(found, sasHealth)
	telemetry["observations"] = observations
	telemetry["diagnostics"] = observations.Diagnostics
	telemetry["alerts"] = observations.AlertReport
	metrics := append(hbaCollectMetricsWithHealth(settings, sample, found, sasHealth), hbaFindingMetrics(observations.Diagnostics)...)
	metrics = append(metrics, hbaAlertMetrics(observations.AlertReport)...)
	tables := append(hbaCollectTablesWithHealth(found, sasHealth),
		map[string]interface{}{
			"id":      "hba_findings",
			"title":   "Diagnostic Findings",
			"headers": []string{"Observed", "Domain", "Code", "Severity", "Confidence", "Subject", "Message"},
			"rows":    hbaFindingRows(observations.Findings),
		},
		map[string]interface{}{
			"id":      "hba_diagnostics",
			"title":   "Diagnostic Rules",
			"headers": []string{"Rule Version", "Evaluated", "Status", "Findings", "Inconclusive"},
			"rows":    hbaDiagnosticRows(observations.Diagnostics),
		},
		map[string]interface{}{
			"id":      "hba_alerts",
			"title":   "Alerts",
			"headers": []string{"Severity", "State", "Code", "Domain", "Subject", "First Seen", "Last Seen", "Occurrences", "Message"},
			"rows":    hbaAlertRows(observations.Alerts),
		},
		map[string]interface{}{
			"id":      "hba_alert_rules",
			"title":   "Alert Rules",
			"headers": []string{"Rule Version", "Enabled", "State", "Active", "Resolved", "Suppressed", "Delivery", "Delivery Failures", "Last Error"},
			"rows":    hbaAlertReportRows(observations.AlertReport),
		},
	)
	return map[string]interface{}{
		"status":    "ok",
		"timestamp": time.Now().Unix(),
		"healthy":   found.Status == discoveryOK,
		"metrics":   metrics,
		"tables":    tables,
		"telemetry": telemetry,
		"message":   discoveryMessage(found),
	}
}

// collectResponseWithHealthAndEvents adds the kernel event ring and its source
// report. Events never change the discovery status or the healthy flag.
func collectResponseWithHealthAndEvents(
	settings hbaSettings,
	sample *sampler,
	found DiscoveryResult,
	sasHealth map[string]SASSCSIHealth,
	events []ControllerEvent,
	eventReport EventSourceReport,
) map[string]interface{} {
	observations := buildObservationSetWithHealthAndEvents(found, sasHealth, events)
	return collectResponseFromObservations(settings, sample, found, sasHealth, events, eventReport, observations)
}

// collectResponseFromObservations builds the response from the one observation
// set already used for history. Building it twice would advance counters and
// alerts twice for the same pass.
func collectResponseFromObservations(
	settings hbaSettings,
	sample *sampler,
	found DiscoveryResult,
	sasHealth map[string]SASSCSIHealth,
	events []ControllerEvent,
	eventReport EventSourceReport,
	observations ObservationSet,
) map[string]interface{} {
	telemetry := hbaSettingsPayload(settings)
	telemetry["discovery"] = found
	telemetry["event_source"] = eventReport
	history := hbaHistory.status()
	telemetry["history"] = history
	telemetry["observations"] = observations
	telemetry["diagnostics"] = observations.Diagnostics
	telemetry["alerts"] = observations.AlertReport
	metrics := append(hbaCollectMetricsWithHealth(settings, sample, found, sasHealth), hbaEventMetrics(eventReport)...)
	metrics = append(metrics, hbaHistoryMetrics(history)...)
	metrics = append(metrics, hbaFindingMetrics(observations.Diagnostics)...)
	metrics = append(metrics, hbaAlertMetrics(observations.AlertReport)...)
	tables := append(hbaCollectTablesWithHealth(found, sasHealth),
		map[string]interface{}{
			"id":      "hba_events",
			"title":   "Kernel Events",
			"headers": []string{"Observed", "Type", "Severity", "Controller", "Device", "Message", "Source"},
			"rows":    hbaEventRows(events),
		},
		map[string]interface{}{
			"id":      "hba_event_source",
			"title":   "Kernel Event Source",
			"headers": []string{"Source", "State", "Events", "Detail"},
			"rows":    hbaEventSourceRow(eventReport),
		},
		map[string]interface{}{
			"id":      "hba_history",
			"title":   "History Store",
			"headers": []string{"Available", "Path", "Schema", "Writes", "Dropped", "Last Error"},
			"rows":    hbaHistoryRow(history),
		},
		map[string]interface{}{
			"id":      "hba_findings",
			"title":   "Diagnostic Findings",
			"headers": []string{"Observed", "Domain", "Code", "Severity", "Confidence", "Subject", "Message"},
			"rows":    hbaFindingRows(observations.Findings),
		},
		map[string]interface{}{
			"id":      "hba_diagnostics",
			"title":   "Diagnostic Rules",
			"headers": []string{"Rule Version", "Evaluated", "Status", "Findings", "Inconclusive"},
			"rows":    hbaDiagnosticRows(observations.Diagnostics),
		},
		map[string]interface{}{
			"id":      "hba_alerts",
			"title":   "Alerts",
			"headers": []string{"Severity", "State", "Code", "Domain", "Subject", "First Seen", "Last Seen", "Occurrences", "Message"},
			"rows":    hbaAlertRows(observations.Alerts),
		},
		map[string]interface{}{
			"id":      "hba_alert_rules",
			"title":   "Alert Rules",
			"headers": []string{"Rule Version", "Enabled", "State", "Active", "Resolved", "Suppressed", "Delivery", "Delivery Failures", "Last Error"},
			"rows":    hbaAlertReportRows(observations.AlertReport),
		},
	)
	return map[string]interface{}{
		"status":    "ok",
		"timestamp": time.Now().Unix(),
		"healthy":   found.Status == discoveryOK,
		"metrics":   metrics,
		"tables":    tables,
		"telemetry": telemetry,
		"message":   discoveryMessage(found),
	}
}

func handleCollect(writer io.Writer, req *RPCRequest, sample *sampler) {
	settings := currentHbaSettings()
	if interval, err := time.ParseDuration(settings.SampleInterval); err == nil && interval > 0 {
		hbaCounters.setExpected(interval)
	}
	hbaAlerts.configure(settings.AlertsEnabled, settings.AlertCooldown)
	found := runDiscovery()
	sasHealth := collectSASHealth(settings, found, newSASHealthProber(), sasHealthHistory, time.Now())
	events, eventReport := kernelEventHistory.poll(settings, found, time.Now())
	observations := buildObservationSetWithHealthAndEvents(found, sasHealth, events)
	hbaHistory.record(historyRecordFromCollect(settings, found, events, eventReport, observations))
	sendResult(writer, req.ID, collectResponseFromObservations(settings, sample, found, sasHealth, events, eventReport, observations))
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
	hbaHistory.close()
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
