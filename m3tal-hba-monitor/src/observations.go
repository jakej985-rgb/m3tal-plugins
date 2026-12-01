package main

import (
	"fmt"
	"sort"
	"strconv"
	"time"
)

// buildObservationSet maps one discovery pass onto the normalized, versioned
// model. It reads the same snapshot the tables are built from, but never
// consumes a table: the model stays independent of any UI rendering.
func buildObservationSet(found DiscoveryResult) ObservationSet {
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
		devices = append(devices, storageDeviceFromBlock(device, controllerKeys[device.PCIAddress], observedAt))
	}
	markAmbiguousDeviceIdentities(devices)
	for index := range devices {
		devices[index].Key = deviceObservationKey(devices[index].Identity)
	}

	ports, phys, enclosures, topologyFindings := topologyObservations(found, controllerKeys, devices, observedAt)

	// Event and alert collection are later HBA tasks. Empty slices keep the
	// serialized contract stable instead of omitting the keys.
	events := []ControllerEvent{}
	findings := topologyFindings
	alerts := []Alert{}

	sort.Slice(controllers, func(i, j int) bool { return controllers[i].Key < controllers[j].Key })
	sort.Slice(links, func(i, j int) bool { return links[i].ControllerKey < links[j].ControllerKey })
	sort.Slice(devices, func(i, j int) bool { return devices[i].Key < devices[j].Key })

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

// storageDeviceFromBlock maps one SCSI-attached block device. Protocol health
// stays in separate structs; this phase does not collect drive health.
func storageDeviceFromBlock(device BlockDevice, controllerKey, observedAt string) StorageDevice {
	scsiBase := "/sys/class/scsi_device/" + device.SCSIAddress
	return StorageDevice{
		Identity:      deviceIdentity(device, observedAt),
		ControllerKey: controllerKey,
		Vendor:        measurementFromField(device.Vendor, "sysfs:"+scsiBase+"/vendor", observedAt),
		Model:         measurementFromField(device.Model, "sysfs:"+scsiBase+"/model", observedAt),
		Serial:        measurementFromField(device.Serial, "sysfs:"+scsiBase+"/serial", observedAt),
		Health: DriveHealth{
			SASSCSI:  sasSCSIHealthNotCollected(observedAt),
			ATASMART: ataSMARTHealthOwnedBySmart(observedAt),
			NVMe:     nvmeHealthOwnedBySmart(observedAt),
		},
	}
}

func notCollectedMeasurement(observedAt string) Measurement {
	return unavailableMeasurement(AvailabilityUnknown, "none", observedAt, "not collected")
}

func smartOwnedMeasurement(observedAt string) Measurement {
	return unavailableMeasurement(AvailabilityUnsupported, "m3tal-smart", observedAt, "not collected by m3tal-hba-monitor")
}

func sasSCSIHealthNotCollected(observedAt string) SASSCSIHealth {
	return SASSCSIHealth{
		Availability: AvailabilityUnknown,
		Status:       HealthUnknown,
		Source:       "none",
		ObservedAt:   observedAt,
		Reason:       "SAS/SCSI drive health collection is not implemented in this phase",
		Temperature:  notCollectedMeasurement(observedAt),
		MediaErrors:  notCollectedMeasurement(observedAt),
		GrownDefects: notCollectedMeasurement(observedAt),
	}
}

func ataSMARTHealthOwnedBySmart(observedAt string) ATASMARTHealth {
	return ATASMARTHealth{
		Availability:       AvailabilityUnsupported,
		Status:             HealthUnsupported,
		Source:             "m3tal-smart",
		ObservedAt:         observedAt,
		Reason:             "ATA SMART health is owned by m3tal-smart and not collected by m3tal-hba-monitor",
		Temperature:        smartOwnedMeasurement(observedAt),
		ReallocatedSectors: smartOwnedMeasurement(observedAt),
		PendingSectors:     smartOwnedMeasurement(observedAt),
	}
}

func nvmeHealthOwnedBySmart(observedAt string) NVMeHealth {
	return NVMeHealth{
		Availability:   AvailabilityUnsupported,
		Status:         HealthUnsupported,
		Source:         "m3tal-smart",
		ObservedAt:     observedAt,
		Reason:         "NVMe health is owned by m3tal-smart and not collected by m3tal-hba-monitor",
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
		SASSCSI: domainHealth(
			DomainSASSCSI, HealthUnknown, AvailabilityUnknown,
			"SAS/SCSI drive health is not collected in this phase", observedAt,
		),
		ATASMART: domainHealth(
			DomainATASMART, HealthUnsupported, AvailabilityUnsupported,
			"ATA SMART health is owned by m3tal-smart", observedAt,
		),
		NVMe: domainHealth(
			DomainNVMe, HealthUnsupported, AvailabilityUnsupported,
			"NVMe health is owned by m3tal-smart", observedAt,
		),
	}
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
			"no SCSI-attached storage devices discovered", observedAt,
		)
	}
	return domainHealth(
		DomainDevice, HealthUnknown, AvailabilityUnknown,
		fmt.Sprintf("%d storage device(s) present; device health probes are not collected in this phase", count),
		observedAt,
	)
}
