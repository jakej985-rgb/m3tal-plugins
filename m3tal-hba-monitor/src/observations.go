package main

import (
	"fmt"
	"sort"
	"strconv"
	"time"
)

// buildObservationSet builds the normalized model without drive-health probes.
// Tests and callers that only need discovery use this; the collector uses
// buildObservationSetWithHealth with the probe results from the same pass.
func buildObservationSet(found DiscoveryResult) ObservationSet {
	return buildObservationSetWithHealth(found, nil)
}

// buildObservationSetWithHealth maps one discovery pass and its SAS/SCSI health
// results onto the normalized, versioned model. It reads the same snapshot the
// tables are built from, but never consumes a table: the model stays independent
// of any UI rendering.
func buildObservationSetWithHealth(found DiscoveryResult, sasHealth map[string]SASSCSIHealth) ObservationSet {
	return buildObservationSetWithHealthAndEvents(found, sasHealth, nil)
}

// buildObservationSetWithHealthAndEvents adds the kernel event ring. The event
// slice is copied and sorted so the payload order is deterministic.
func buildObservationSetWithHealthAndEvents(
	found DiscoveryResult,
	sasHealth map[string]SASSCSIHealth,
	collectedEvents []ControllerEvent,
) ObservationSet {
	observedAt := observationTimestamp(found)

	controllers := make([]Controller, 0, len(found.Adapters))
	for _, adapter := range found.Adapters {
		controllers = append(controllers, controllerFromAdapter(adapter, observedAt))
	}
	markAmbiguousControllerIdentities(controllers)
	controllerKeys := map[string]string{}
	for index, adapter := range found.Adapters {
		controllers[index].Key = controllerObservationKey(controllers[index].Identity, adapter.PCIAddress)
		controllerKeys[adapter.PCIAddress] = controllers[index].Key
	}

	links := make([]PCIeLinkState, 0, len(found.Adapters))
	for _, adapter := range found.Adapters {
		links = append(links, pcieLinkFromAdapter(adapter, controllerKeys[adapter.PCIAddress], observedAt))
	}

	devices := make([]StorageDevice, 0, len(found.Devices))
	for _, device := range found.Devices {
		// Only devices with controller topology evidence are HBA drives. A
		// motherboard SATA, NVMe, USB or virtio device stays raw evidence.
		if !isHBADrive(device) {
			continue
		}
		health, hasHealth := sasHealth[sasHealthKey(device)]
		devices = append(devices, storageDeviceFromBlock(device, controllerKeys[device.PCIAddress], observedAt, health, hasHealth))
	}
	markAmbiguousDeviceIdentities(devices)
	for index := range devices {
		devices[index].Key = deviceObservationKey(devices[index].Identity)
	}

	ports, phys, enclosures, topologyFindings := topologyObservations(found, controllerKeys, devices, observedAt)
	linkStorageDevicePorts(devices, ports)
	observePHYTrends(phys, observedAt)
	observeDriveTrends(devices, observedAt)

	// Events are copied and sorted so the payload order is deterministic.
	events := append([]ControllerEvent{}, collectedEvents...)
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].ObservedAt != events[j].ObservedAt {
			return events[i].ObservedAt < events[j].ObservedAt
		}
		return events[i].ID < events[j].ID
	})
	findings := append([]DiagnosticFinding{}, topologyFindings...)
	findings = append(findings, driveFindings(found.DriveChanges)...)

	sort.Slice(controllers, func(i, j int) bool { return controllers[i].Key < controllers[j].Key })
	sort.Slice(links, func(i, j int) bool { return links[i].ControllerKey < links[j].ControllerKey })
	sort.Slice(devices, func(i, j int) bool { return devices[i].Key < devices[j].Key })
	observeAERTrends(links, observedAt)

	diagnostics := evaluateDiagnosticsWithControllers(found, controllers, devices, phys, links, events, observedAt)
	findings = append(findings, diagnostics.Findings...)
	sort.SliceStable(findings, func(i, j int) bool { return findings[i].ID < findings[j].ID })
	alertReport, alerts := hbaAlerts.evaluate(found, controllers, links, events, diagnostics, observedAt)

	return ObservationSet{
		ModelVersion:     ModelVersion,
		IdentityContract: IdentityContractVersion,
		ObservedAt:       observedAt,
		Controllers:      controllers,
		PCIeLinks:        links,
		SASPorts:         ports,
		SASPHYs:          phys,
		Enclosures:       enclosures,
		StorageDevices:   devices,
		Events:           events,
		Findings:         findings,
		Alerts:           alerts,
		AlertReport:      alertReport,
		Diagnostics:      diagnostics,
		Health:           healthSnapshotFrom(found, controllers, devices, links, observedAt),
		Summary: ObservationSummary{
			Controllers:    len(controllers),
			PCIeLinks:      len(links),
			SASPorts:       len(ports),
			SASPHYs:        len(phys),
			Enclosures:     len(enclosures),
			StorageDevices: len(devices),
			Events:         len(events),
			Findings:       len(findings),
			Alerts:         len(alerts),
		},
	}
}

// observationTimestamp uses the discovery pass timestamp so the model and its
// evidence share one observation window. A synthetic result without one falls
// back to the current clock rather than an empty timestamp.
func observationTimestamp(found DiscoveryResult) string {
	if _, err := time.Parse(time.RFC3339, found.Timestamp); err == nil {
		return found.Timestamp
	}
	return time.Now().UTC().Format(time.RFC3339)
}

// controllerFromAdapter maps the normalized controller evidence. Raw PCI and
// SCSI attributes that the model does not need stay in the discovery snapshot.
func controllerFromAdapter(adapter Adapter, observedAt string) Controller {
	pciBase := "/sys/bus/pci/devices/" + adapter.PCIAddress
	return Controller{
		Identity:   controllerIdentity(adapter, observedAt),
		Family:     adapter.Family,
		Model:      adapter.Model,
		Supported:  adapter.Supported,
		Driver:     measurementFromField(adapter.Driver, "sysfs:"+pciBase+"/driver", observedAt),
		Firmware:   measurementFromField(adapter.Firmware, hostFieldSource(adapter, "version_fw"), observedAt),
		SASAddress: measurementFromField(adapter.SASAddress, hostFieldSource(adapter, "host_sas_address"), observedAt),
	}
}

// hostFieldSource names the SCSI host attribute the adapter evidence came from.
// The first host in host-id order speaks for the controller, matching the
// identification path.
func hostFieldSource(adapter Adapter, attribute string) string {
	if len(adapter.Hosts) > 0 {
		return "sysfs:/sys/class/scsi_host/" + adapter.Hosts[0] + "/" + attribute
	}
	return "sysfs:/sys/class/scsi_host"
}

// pcieLinkFromAdapter maps link capability, negotiation and AER classes.
func pcieLinkFromAdapter(adapter Adapter, controllerKey, observedAt string) PCIeLinkState {
	base := "/sys/bus/pci/devices/" + adapter.PCIAddress
	link := adapter.PCIe.Link
	state := link.State
	if state == "" {
		state = pcieLinkUnknown
	}
	return PCIeLinkState{
		ControllerKey: controllerKey,
		Capability: LinkSpec{
			Speed:      linkSpeedMeasurement(link.MaxSpeed, "sysfs:"+base+"/"+maxLinkSpeedAttr, observedAt),
			Width:      linkWidthMeasurement(link.MaxWidth, "sysfs:"+base+"/"+maxLinkWidthAttr, observedAt),
			Generation: generationFromField(link.MaxSpeed),
		},
		Negotiated: LinkSpec{
			Speed:      linkSpeedMeasurement(link.CurrentSpeed, "sysfs:"+base+"/"+currentLinkSpeedAttr, observedAt),
			Width:      linkWidthMeasurement(link.CurrentWidth, "sysfs:"+base+"/"+currentLinkWidthAttr, observedAt),
			Generation: generationFromField(link.CurrentSpeed),
		},
		State:     state,
		Detail:    link.Detail,
		Baseline:  link.Baseline,
		Changed:   link.Changed,
		Previous:  link.Previous,
		ChangedAt: link.ChangedAt,
		AER: AERState{
			Correctable: aerClassState(adapter.PCIe.AER.Correctable, base, aerCorrectableAttr, observedAt),
			Fatal:       aerClassState(adapter.PCIe.AER.Fatal, base, aerFatalAttr, observedAt),
			NonFatal:    aerClassState(adapter.PCIe.AER.NonFatal, base, aerNonFatalAttr, observedAt),
			Uncorrectable: aerClassState(
				adapter.PCIe.AER.Uncorrectable, base, "derived:"+aerFatalAttr+"+"+aerNonFatalAttr, observedAt,
			),
		},
	}
}

// linkSpeedMeasurement parses the kernel's link speed and keeps a malformed
// value visible as malformed rather than as zero GT/s.
func linkSpeedMeasurement(field Field, source, observedAt string) Measurement {
	if !field.Available() {
		return measurementFromField(field, source, observedAt)
	}
	speed, ok := parseLinkSpeed(field.Value)
	if !ok {
		return unavailableMeasurement(AvailabilityMalformed, source, observedAt,
			"unparsable link speed "+strconv.Quote(field.Value))
	}
	return newNumber(speed, "GT/s", source, observedAt)
}

// linkWidthMeasurement parses the kernel's lane count. A trained-down link has
// a real width; a zero width is meaningful and is kept as zero.
func linkWidthMeasurement(field Field, source, observedAt string) Measurement {
	if !field.Available() {
		return measurementFromField(field, source, observedAt)
	}
	width, ok := parseLinkWidth(field.Value)
	if !ok {
		return unavailableMeasurement(AvailabilityMalformed, source, observedAt,
			"unparsable link width "+strconv.Quote(field.Value))
	}
	return newNumber(float64(width), "lanes", source, observedAt)
}

func generationFromField(field Field) string {
	if !field.Available() {
		return ""
	}
	speed, ok := parseLinkSpeed(field.Value)
	if !ok {
		return ""
	}
	return generationOf(speed)
}

// aerClassState maps one AER class without inventing a numeric delta. A
// baseline, reset or unreadable class carries an unavailable delta measurement.
func aerClassState(class PCIeAERClass, base, attribute, observedAt string) AERClassState {
	source := "sysfs:" + base + "/" + attribute
	return AERClassState{
		Total:      aerTotalMeasurement(class, source, observedAt),
		Delta:      aerDeltaMeasurement(class, source, observedAt),
		DeltaState: class.DeltaState,
		Trend:      class.Trend,
		PreviousAt: class.PreviousAt,
	}
}

func aerTotalMeasurement(class PCIeAERClass, source, observedAt string) Measurement {
	if total, ok := aerTotalValue(class); ok {
		return newNumber(float64(total), "errors", source, observedAt)
	}
	if class.Total.Available() {
		return unavailableMeasurement(AvailabilityMalformed, source, observedAt, "unparsable AER total")
	}
	return measurementFromField(class.Total, source, observedAt)
}

func aerDeltaMeasurement(class PCIeAERClass, source, observedAt string) Measurement {
	switch {
	case class.Delta != nil && class.DeltaState == aerDeltaOK:
		return newNumber(float64(*class.Delta), "errors", source, observedAt)
	case class.DeltaState == aerDeltaBaseline:
		return unavailableMeasurement(AvailabilityUnknown, source, observedAt, "no previous observation")
	case class.DeltaState == aerDeltaReset:
		return unavailableMeasurement(AvailabilityUnavailable, source, observedAt, "counter reset between passes")
	default:
		return unavailableMeasurement(AvailabilityUnavailable, source, observedAt, "delta unavailable")
	}
}

// storageDeviceFromBlock maps one HBA-attached block device. Protocol health
// stays in separate structs, and a SAS probe result is attached only to the
// drive it was collected for.
func storageDeviceFromBlock(
	device BlockDevice,
	controllerKey, observedAt string,
	sasHealth SASSCSIHealth,
	hasSASHealth bool,
) StorageDevice {
	scsiBase := "/sys/class/scsi_device/" + device.SCSIAddress
	blockBase := "/sys/class/block/" + device.KernelName
	wwidSource := device.WWIDSource
	if wwidSource == "" {
		wwidSource = "sysfs:" + blockBase + "/wwid"
	}
	return StorageDevice{
		Identity:      deviceIdentity(device, observedAt),
		ControllerKey: controllerKey,
		DriveEvidence: DriveEvidence{
			Attachment:      device.Attachment,
			AttachmentBasis: device.AttachmentBasis,
			Protocol:        device.Protocol,
			ProtocolBasis:   device.ProtocolBasis,
		},
		LinuxPath:         linuxPathOf(device.KernelName),
		SCSIAddress:       device.SCSIAddress,
		Vendor:            measurementFromField(device.Vendor, "sysfs:"+scsiBase+"/vendor", observedAt),
		Model:             measurementFromField(device.Model, "sysfs:"+scsiBase+"/model", observedAt),
		Serial:            measurementFromField(device.Serial, "sysfs:"+scsiBase+"/serial", observedAt),
		WWN:               measurementFromField(device.WWID, wwidSource, observedAt),
		SASAddress:        measurementFromField(device.SASAddress, topologyJoinedSource, observedAt),
		Capacity:          capacityMeasurement(device.Size, "sysfs:"+blockBase+"/size", observedAt),
		Firmware:          measurementFromField(device.Revision, "sysfs:"+scsiBase+"/rev", observedAt),
		FirstSeen:         device.FirstSeen,
		LastSeen:          device.LastSeen,
		PathChanged:       device.PathChanged,
		PreviousLinuxPath: linuxPathOf(device.PreviousKernelName),
		Rediscovered:      device.Rediscovered,
		HealthOwnership:   healthOwnershipFor(device.Protocol),
		Health:            driveHealthFor(device.Protocol, observedAt, sasHealth, hasSASHealth),
	}
}

// linkStorageDevicePorts completes the reverse of the SAS port -> device link,
// so a drive record names the ports it is attached through in this pass.
func linkStorageDevicePorts(devices []StorageDevice, ports []SASPort) {
	keysByDevice := map[string][]string{}
	for _, port := range ports {
		for _, key := range port.DeviceKeys {
			keysByDevice[key] = append(keysByDevice[key], port.Key)
		}
	}
	for index := range devices {
		devices[index].PortKeys = sortedUniqueStrings(keysByDevice[devices[index].Key])
	}
}

func sortedUniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	unique := make(map[string]bool, len(values))
	keys := make([]string, 0, len(values))
	for _, value := range values {
		if unique[value] {
			continue
		}
		unique[value] = true
		keys = append(keys, value)
	}
	sort.Strings(keys)
	return keys
}

// driveHealthFor maps protocol telemetry ownership and the SAS/SCSI result
// collected for this pass. A SAS drive without a probe result stays explicitly
// not collected, never healthy. SATA and unresolved protocols keep both domains
// uncollected; SATA ATA SMART belongs to smart-disk.
func driveHealthFor(protocol, observedAt string, sasHealth SASSCSIHealth, hasSASHealth bool) DriveHealth {
	ata := ataSMARTHealthOwnedBySmart(observedAt)
	sas := sasSCSIHealthNotCollected(observedAt)
	switch protocol {
	case driveProtocolSAS:
		if hasSASHealth {
			sas = sasHealth
		}
		ata.Reason = "a SAS device has no ATA SMART; SATA telemetry is owned by " + healthProcessSmart
	case driveProtocolSATA:
		sas = sasSCSIHealthOtherProtocol(protocol, observedAt)
	case driveProtocolUnknown:
		sas = sasSCSIHealthOtherProtocol(protocol, observedAt)
		ata = ataSMARTHealthUnresolvedProtocol(observedAt)
	}
	return DriveHealth{
		SASSCSI:  sas,
		ATASMART: ata,
		NVMe:     nvmeHealthOwnedBySmart(observedAt),
	}
}

// driveFindings turns per-pass drive lifecycle changes into device-domain
// findings. Disappearance is a warning; appearance, rediscovery and a path move
// under one stable identity are informational observations.
func driveFindings(changes []DriveChange) []DiagnosticFinding {
	findings := []DiagnosticFinding{}
	for _, change := range changes {
		message, severity, meaningful := driveChangeFinding(change)
		if !meaningful {
			continue
		}
		findings = append(findings, DiagnosticFinding{
			ID:           "drive:" + change.Kind + ":" + change.SubjectKey + ":" + change.ChangedAt,
			Domain:       DomainDevice,
			Code:         change.Kind,
			Severity:     severity,
			SubjectKey:   change.SubjectKey,
			Message:      message,
			Evidence:     driveChangeEvidence(change),
			ObservedAt:   change.ChangedAt,
			Availability: AvailabilityOK,
		})
	}
	return findings
}

func driveChangeFinding(change DriveChange) (message, severity string, meaningful bool) {
	switch change.Kind {
	case driveChangeRemoved:
		return "HBA-attached drive disappeared between complete passes", "warning", true
	case driveChangeRediscovered:
		return "HBA-attached drive reappeared after being absent", "info", true
	case driveChangePathChanged:
		return "HBA-attached drive changed its Linux path without changing identity", "info", true
	case driveChangeAdded:
		return "HBA-attached drive appeared after the baseline", "info", true
	default:
		return "", "", false
	}
}

func driveChangeEvidence(change DriveChange) []string {
	evidence := []string{}
	add := func(name, value string) {
		if value != "" {
			evidence = append(evidence, name+"="+value)
		}
	}
	add("linux_path", change.LinuxPath)
	add("previous_linux_path", change.PreviousLinuxPath)
	add("first_seen", change.FirstSeen)
	add("last_seen", change.LastSeen)
	return evidence
}

func smartOwnedMeasurement(observedAt string) Measurement {
	return unavailableMeasurement(
		AvailabilityUnsupported, healthProcessSmart, observedAt,
		"not collected by m3tal-hba-monitor",
	)
}

// sasSCSIHealthUnavailable builds the common unprobed shape. The measurement
// detail can differ from the record reason, but neither becomes a zero value.
func sasSCSIHealthUnavailable(
	observedAt, source string,
	availability Availability,
	reason, measurementDetail string,
) SASSCSIHealth {
	return SASSCSIHealth{
		Availability: availability,
		Status:       HealthUnknown,
		Source:       source,
		ObservedAt:   observedAt,
		Reason:       reason,
		Temperature:  unavailableMeasurement(availability, source, observedAt, measurementDetail),
		MediaErrors:  unavailableMeasurement(availability, source, observedAt, measurementDetail),
		GrownDefects: unavailableMeasurement(availability, source, observedAt, measurementDetail),
	}
}

// sasSCSIHealthFailure builds an unavailable health record that never turns a
// missing value into zero.
func sasSCSIHealthFailure(availability Availability, observedAt, reason string) SASSCSIHealth {
	return sasSCSIHealthUnavailable(observedAt, sasHealthSource, availability, reason, reason)
}

// sasSCSIHealthProbeFailure adds a stable failure code to the coarse
// availability, so timeout, cancellation, command failure, identity mismatch,
// budget exhaustion and probe limits stay distinguishable.
func sasSCSIHealthProbeFailure(
	observedAt string,
	availability Availability,
	failure, reason string,
) SASSCSIHealth {
	health := sasSCSIHealthFailure(availability, observedAt, reason)
	health.Failure = failure
	return health
}

// sasSCSIHealthVerdict keeps a drive verdict even when no measurement page was
// parsed. The measurements stay unsupported, not zero.
func sasSCSIHealthVerdict(observedAt string, status HealthStatus, reason string) SASSCSIHealth {
	health := sasSCSIHealthUnavailable(observedAt, sasHealthSource, AvailabilityUnsupported, reason, reason)
	health.Availability = AvailabilityOK
	health.Status = status
	return health
}

func sasSCSIHealthNotCollected(observedAt string) SASSCSIHealth {
	return sasSCSIHealthUnavailable(observedAt, "none", AvailabilityUnknown,
		"SAS/SCSI health was not collected in this pass", "not collected")
}

func sasSCSIHealthDisabled(observedAt string) SASSCSIHealth {
	return sasSCSIHealthUnavailable(observedAt, "none", AvailabilityUnknown,
		"SAS/SCSI health collection is disabled by collect_smart", "not collected")
}

// sasSCSIHealthOtherProtocol keeps the SAS/SCSI domain uncollected for a device
// whose protocol does not belong to this probe. SATA ATA SMART remains owned by
// smart-disk, and an unresolved protocol is not evidence for either plugin.
func sasSCSIHealthOtherProtocol(protocol, observedAt string) SASSCSIHealth {
	reason := "SAS/SCSI health collection applies to SAS devices"
	if protocol == driveProtocolSATA {
		reason = "SATA ATA SMART is owned by " + healthProcessSmart + "; SAS/SCSI health is not collected"
	}
	return sasSCSIHealthUnavailable(observedAt, "none", AvailabilityUnknown, reason, "not collected")
}

func ataSMARTHealthOwnedBySmart(observedAt string) ATASMARTHealth {
	return ATASMARTHealth{
		Availability:       AvailabilityUnsupported,
		Status:             HealthUnsupported,
		Source:             healthProcessSmart,
		ObservedAt:         observedAt,
		Reason:             "ATA SMART health is owned by " + healthProcessSmart + " and not collected by m3tal-hba-monitor",
		Temperature:        smartOwnedMeasurement(observedAt),
		ReallocatedSectors: smartOwnedMeasurement(observedAt),
		PendingSectors:     smartOwnedMeasurement(observedAt),
	}
}

// ataSMARTHealthUnresolvedProtocol avoids assigning an unknown-protocol drive to
// either plugin's ATA SMART domain until the protocol is proven.
func ataSMARTHealthUnresolvedProtocol(observedAt string) ATASMARTHealth {
	unresolved := unavailableMeasurement(
		AvailabilityUnknown, healthOwnerUnknown, observedAt,
		"drive protocol is unresolved",
	)
	return ATASMARTHealth{
		Availability:       AvailabilityUnknown,
		Status:             HealthUnknown,
		Source:             healthOwnerUnknown,
		ObservedAt:         observedAt,
		Reason:             "drive protocol is unresolved; ATA SMART ownership cannot be assigned",
		Temperature:        unresolved,
		ReallocatedSectors: unresolved,
		PendingSectors:     unresolved,
	}
}

func nvmeHealthOwnedBySmart(observedAt string) NVMeHealth {
	return NVMeHealth{
		Availability:   AvailabilityUnsupported,
		Status:         HealthUnsupported,
		Source:         healthProcessSmart,
		ObservedAt:     observedAt,
		Reason:         "NVMe health is owned by " + healthProcessSmart + " and not collected by m3tal-hba-monitor",
		Temperature:    smartOwnedMeasurement(observedAt),
		PercentageUsed: smartOwnedMeasurement(observedAt),
		MediaErrors:    smartOwnedMeasurement(observedAt),
	}
}

// healthSnapshotFrom grades every domain from its own evidence. No domain
// consumes another domain's verdict, and there is no aggregate status.
func healthSnapshotFrom(
	found DiscoveryResult,
	controllers []Controller,
	devices []StorageDevice,
	links []PCIeLinkState,
	observedAt string,
) HealthSnapshot {
	return HealthSnapshot{
		Collector:  collectorHealth(found, observedAt),
		Controller: controllerHealth(len(controllers), observedAt),
		PCIe:       pcieHealth(links, observedAt),
		SASPHY:     sasPHYHealth(found, observedAt),
		Device:     deviceHealth(len(devices), observedAt),
		SASSCSI:    sasSCSIHealthDomain(devices, observedAt),
		ATASMART: domainHealth(
			DomainATASMART, HealthUnsupported, AvailabilityUnsupported,
			"ATA SMART health is owned by "+healthProcessSmart, observedAt,
		),
		NVMe: domainHealth(
			DomainNVMe, HealthUnsupported, AvailabilityUnsupported,
			"NVMe health is owned by "+healthProcessSmart, observedAt,
		),
	}
}

// sasSCSIHealthDomain grades only SAS-protocol devices from their own health
// records. SATA and unresolved devices are excluded, so this domain never
// becomes an aggregate drive-health score.
func sasSCSIHealthDomain(devices []StorageDevice, observedAt string) DomainHealth {
	sasCount := 0
	statusCounts := map[HealthStatus]int{}
	availabilityCounts := map[Availability]int{}
	for _, device := range devices {
		if device.Protocol != driveProtocolSAS {
			continue
		}
		sasCount++
		statusCounts[device.Health.SASSCSI.Status]++
		availabilityCounts[device.Health.SASSCSI.Availability]++
	}
	if sasCount == 0 {
		return domainHealth(DomainSASSCSI, HealthUnknown, AvailabilityUnknown,
			"no SAS drives discovered", observedAt)
	}

	status := HealthUnknown
	switch {
	case statusCounts[HealthDegraded] > 0:
		status = HealthDegraded
	case statusCounts[HealthOK] == sasCount:
		status = HealthOK
	case availabilityCounts[AvailabilityUnsupported] == sasCount:
		status = HealthUnsupported
	case availabilityCounts[AvailabilityUnavailable] == sasCount:
		status = HealthUnavailable
	case statusCounts[HealthOK] > 0:
		status = HealthUnknown
	}

	availability := AvailabilityOK
	switch {
	case availabilityCounts[AvailabilityPermissionDenied] > 0:
		availability = AvailabilityPermissionDenied
	case availabilityCounts[AvailabilityMalformed] > 0:
		availability = AvailabilityMalformed
	case availabilityCounts[AvailabilityError] > 0:
		availability = AvailabilityError
	case availabilityCounts[AvailabilityTruncated] > 0:
		availability = AvailabilityTruncated
	case availabilityCounts[AvailabilityUnavailable] > 0:
		availability = AvailabilityUnavailable
	case availabilityCounts[AvailabilityUnsupported] == sasCount:
		availability = AvailabilityUnsupported
	case availabilityCounts[AvailabilityOK] < sasCount:
		availability = AvailabilityUnknown
	}

	unknown := statusCounts[HealthUnknown] + statusCounts[HealthUnavailable] + statusCounts[HealthUnsupported]
	summary := fmt.Sprintf("%d SAS drive(s): %d ok, %d degraded, %d unknown; source %s",
		sasCount, statusCounts[HealthOK], statusCounts[HealthDegraded], unknown, sasHealthSource)
	return domainHealth(DomainSASSCSI, status, availability, summary, observedAt)
}

func domainHealth(
	domain HealthDomain,
	status HealthStatus,
	availability Availability,
	summary, observedAt string,
) DomainHealth {
	return DomainHealth{
		Domain:       domain,
		Status:       status,
		Availability: availability,
		Summary:      summary,
		ObservedAt:   observedAt,
	}
}

func collectorHealth(found DiscoveryResult, observedAt string) DomainHealth {
	status := HealthOK
	availability := AvailabilityOK
	switch found.Status {
	case discoveryOK:
	case discoveryDegraded:
		status = HealthDegraded
	case discoveryUnavailable:
		status = HealthUnavailable
		availability = AvailabilityUnavailable
	default:
		status = HealthUnknown
		availability = AvailabilityUnknown
	}
	return domainHealth(DomainCollector, status, availability, sourceSummary(found.Sources), observedAt)
}

// controllerHealth stays unknown until a later task collects real controller
// health evidence. Discovery proves presence, not health.
func controllerHealth(count int, observedAt string) DomainHealth {
	if count == 0 {
		return domainHealth(
			DomainController, HealthUnknown, AvailabilityUnknown,
			"no storage controllers discovered", observedAt,
		)
	}
	return domainHealth(
		DomainController, HealthUnknown, AvailabilityUnknown,
		fmt.Sprintf("%d controller(s) identified; controller health probes are not collected in this phase", count),
		observedAt,
	)
}

func pcieHealth(links []PCIeLinkState, observedAt string) DomainHealth {
	if len(links) == 0 {
		return domainHealth(
			DomainPCIe, HealthUnknown, AvailabilityUnknown,
			"no identified controllers to sample", observedAt,
		)
	}
	counts := map[string]int{}
	changes := 0
	for _, link := range links {
		counts[link.State]++
		if link.Changed {
			changes++
		}
	}
	status := HealthOK
	switch {
	case counts[pcieLinkDown] > 0:
		status = HealthDegraded
	case counts[pcieLinkUnknown] > 0:
		status = HealthUnknown
	}
	availability := AvailabilityOK
	if counts[pcieLinkUnknown] > 0 {
		availability = AvailabilityUnknown
	}
	summary := fmt.Sprintf("%d link(s): %d ok, %d limited, %d down, %d unknown; %d change(s) observed",
		len(links), counts[pcieLinkOK], counts[pcieLinkLimited], counts[pcieLinkDown], counts[pcieLinkUnknown], changes)
	return domainHealth(DomainPCIe, status, availability, summary, observedAt)
}

// deviceHealth stays unknown until a later task collects real device health
// evidence. SAS/SCSI, ATA SMART and NVMe are separate domains.
func deviceHealth(count int, observedAt string) DomainHealth {
	if count == 0 {
		return domainHealth(
			DomainDevice, HealthUnknown, AvailabilityUnknown,
			"no HBA-attached storage devices discovered", observedAt,
		)
	}
	return domainHealth(
		DomainDevice, HealthUnknown, AvailabilityUnknown,
		fmt.Sprintf("%d HBA-attached storage device(s) present; device health probes are not collected in this phase", count),
		observedAt,
	)
}
