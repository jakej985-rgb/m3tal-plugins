package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// topologyObservations maps raw SAS evidence onto the normalized model. Keys
// include the kernel-local port/PHY name so a wiring change cannot produce two
// records with one key; the stable SAS address remains in Identity and is used
// for correlation.
func topologyObservations(
	found DiscoveryResult,
	controllerKeys map[string]string,
	devices []StorageDevice,
	observedAt string,
) ([]SASPort, []SASPhy, []SASEnclosure, []DiagnosticFinding) {
	deviceKeysBySCSI := indexDeviceKeysBySCSI(devices)
	scsiByEndpoint := indexSCSIByEndpoint(found.Topology.Devices)

	phys, phyNames, phyKeys := topologyPHYs(found.Topology.PHYs, controllerKeys, observedAt)
	ports, parentNames, portKeys, portKeysByPHY := topologyPorts(
		found.Topology, controllerKeys, phyKeys, deviceKeysBySCSI, scsiByEndpoint, observedAt,
	)
	linkPHYPortKeys(phys, phyNames, portKeysByPHY)
	linkPortParentKeys(ports, parentNames, portKeys)
	enclosures := topologyEnclosures(found.Topology.Enclosures, controllerKeys, observedAt)

	markAmbiguousTopologyIdentities(ports, phys)
	sort.Slice(ports, func(i, j int) bool { return ports[i].Key < ports[j].Key })
	sort.Slice(phys, func(i, j int) bool { return phys[i].Key < phys[j].Key })
	sort.Slice(enclosures, func(i, j int) bool { return enclosures[i].Key < enclosures[j].Key })

	findings := topologyFindings(found.Topology.Changes, observedAt)
	return ports, phys, enclosures, findings
}

func indexDeviceKeysBySCSI(devices []StorageDevice) map[string]string {
	keys := map[string]string{}
	for _, device := range devices {
		for _, ref := range device.Identity.Transient {
			if ref.Kind == transientKindSCSIAddress && ref.Value != "" {
				keys[ref.Value] = device.Key
			}
		}
	}
	return keys
}

func indexSCSIByEndpoint(devices []SASDeviceEvidence) map[string][]string {
	addresses := map[string][]string{}
	for _, device := range devices {
		addresses[device.Name] = device.SCSIAddresses
	}
	// Endpoint names are the raw sas_device links used by the port join.
	return addresses
}

func topologyPHYs(
	evidence []SASPHYEvidence,
	controllerKeys map[string]string,
	observedAt string,
) ([]SASPhy, []string, map[string]string) {
	phys := make([]SASPhy, 0, len(evidence))
	names := make([]string, 0, len(evidence))
	keys := make(map[string]string, len(evidence))
	for _, record := range evidence {
		controllerKey := topologyControllerKey(controllerKeys, record.ControllerPCI)
		phy := sasPhyFromEvidence(record, controllerKey, observedAt)
		phys = append(phys, phy)
		names = append(names, record.Name)
		keys[record.Name] = phy.Key
	}
	return phys, names, keys
}

func topologyPorts(
	topology TopologyEvidence,
	controllerKeys map[string]string,
	phyKeys map[string]string,
	deviceKeysBySCSI map[string]string,
	scsiByEndpoint map[string][]string,
	observedAt string,
) ([]SASPort, []string, map[string]string, map[string]string) {
	ports := make([]SASPort, 0, len(topology.Ports))
	parentNames := make([]string, 0, len(topology.Ports))
	portKeys := make(map[string]string, len(topology.Ports))
	portKeysByPHY := map[string]string{}
	for _, evidence := range topology.Ports {
		controllerKey := topologyControllerKey(controllerKeys, evidence.ControllerPCI)
		port := sasPortFromEvidence(evidence, controllerKey, observedAt)
		port.PHYKeys = portPHYKeys(evidence.PHYNames, phyKeys)
		port.DeviceKeys = portDeviceKeys(evidence, scsiByEndpoint, deviceKeysBySCSI)
		ports = append(ports, port)
		parentNames = append(parentNames, evidence.ParentPortName)
		portKeys[evidence.Name] = port.Key
		for _, name := range evidence.PHYNames {
			portKeysByPHY[name] = port.Key
		}
	}
	return ports, parentNames, portKeys, portKeysByPHY
}

func portPHYKeys(names []string, phyKeys map[string]string) []string {
	keys := []string{}
	for _, name := range names {
		if key := phyKeys[name]; key != "" {
			keys = append(keys, key)
		}
	}
	return sortedStrings(keys)
}

func portDeviceKeys(
	evidence SASPortEvidence,
	scsiByEndpoint map[string][]string,
	deviceKeysBySCSI map[string]string,
) []string {
	keys := []string{}
	if evidence.EndpointAmbiguous {
		return keys
	}
	for _, address := range scsiByEndpoint[evidence.EndpointName] {
		if key := deviceKeysBySCSI[address]; key != "" {
			keys = appendUnique(keys, key)
		}
	}
	// Device paths can arrive from multiple target directories.
	return sortedStrings(keys)
}

func sortedStrings(values []string) []string {
	sort.Strings(values)
	return values
}

func linkPHYPortKeys(phys []SASPhy, names []string, portKeysByPHY map[string]string) {
	for index, name := range names {
		if key := portKeysByPHY[name]; key != "" {
			phys[index].PortKey = key
		}
	}
}

func linkPortParentKeys(ports []SASPort, parentNames []string, portKeys map[string]string) {
	for index, parent := range parentNames {
		if key := portKeys[parent]; key != "" {
			ports[index].ParentPortKey = key
		}
	}
}

func topologyEnclosures(
	evidence []EnclosureEvidence,
	controllerKeys map[string]string,
	observedAt string,
) []SASEnclosure {
	enclosures := make([]SASEnclosure, 0, len(evidence))
	for _, record := range evidence {
		controllerKey := topologyControllerKey(controllerKeys, record.ControllerPCI)
		enclosures = append(enclosures, sasEnclosureFromEvidence(record, controllerKey, observedAt))
	}
	return enclosures
}

func topologyControllerKey(keys map[string]string, pciAddress string) string {
	if key := keys[pciAddress]; key != "" {
		return key
	}
	if pciAddress == "" {
		return "hba:controller:local:unknown"
	}
	return "hba:controller:local:pci:" + pciAddress
}

func topologyObjectKey(controllerKey, kind string, address Field, name string) string {
	suffix := "local:" + name
	if address.Available() && address.Value != "" {
		suffix = "sas:" + strings.ToLower(address.Value)
	}
	return controllerKey + ":" + kind + ":" + suffix + "." + name
}

func topologySysfsRefs(base, observedAt string) []TransientRef {
	return []TransientRef{
		{Kind: transientKindSysfsPath, Value: base, ObservedAt: observedAt},
	}
}

func topologyTransientRefs(base, hostName, observedAt string) []TransientRef {
	refs := topologySysfsRefs(base, observedAt)
	// Keep the SCSI host ref even when discovery could not resolve a host name.
	refs = append(refs, TransientRef{
		Kind: transientKindSCSIHost, Value: hostName, ObservedAt: observedAt,
	})
	return refs
}

func appendTopologyPCI(refs []TransientRef, pciAddress, observedAt string) []TransientRef {
	if pciAddress == "" {
		return refs
	}
	return append(refs, TransientRef{
		Kind: transientKindPCIAddress, Value: pciAddress, ObservedAt: observedAt,
	})
}

func sasPHYCounter(field Field, base, name, observedAt string) Measurement {
	return sasCounterMeasurement(field, "sysfs:"+base+"/"+name, observedAt)
}

func sasPhyFromEvidence(evidence SASPHYEvidence, controllerKey, observedAt string) SASPhy {
	base := "/sys/class/sas_phy/" + evidence.Name
	key := topologyObjectKey(controllerKey, "phy", evidence.SASAddress, evidence.Name)
	transient := topologyTransientRefs(base, evidence.HostName, observedAt)
	transient = appendTopologyPCI(transient, evidence.ControllerPCI, observedAt)
	if evidence.PortName != "" {
		transient = append(transient, TransientRef{
			Kind: "sas_port", Value: evidence.PortName, ObservedAt: observedAt,
		})
	}

	return SASPhy{
		Key:                key,
		Identity:           sasPHYIdentity(evidence, observedAt),
		ControllerKey:      controllerKey,
		Kind:               evidence.Kind,
		Index:              newNumber(float64(evidence.Index), "index", "sysfs:"+base, observedAt),
		PHYIdentifier:      measurementFromField(evidence.PHYIdentifier, "sysfs:"+base+"/phy_identifier", observedAt),
		SASAddress:         measurementFromField(evidence.SASAddress, "sysfs:"+base+"/sas_address", observedAt),
		AttachedSASAddress: sasAttachedMeasurement(evidence, base, observedAt),
		NegotiatedRate:     sasRateMeasurement(evidence.NegotiatedRate, "sysfs:"+base+"/negotiated_linkrate", observedAt),
		InvalidDWORDs:      sasPHYCounter(evidence.InvalidDWORD, base, "invalid_dword_count", observedAt),
		DisparityErrors:    sasPHYCounter(evidence.DisparityErrors, base, "running_disparity_error_count", observedAt),
		LossOfSync:         sasPHYCounter(evidence.LossOfSync, base, "loss_of_dword_sync_count", observedAt),
		ResetProblems:      sasPHYCounter(evidence.ResetProblems, base, "phy_reset_problem_count", observedAt),
		LinkFailures:       sasPHYCounter(evidence.LinkFailures, base, "link_failure_count", observedAt),
		LinkState:          sasPHYLinkState(evidence),
		Changed:            evidence.Changed,
		PreviousLinkState:  evidence.PreviousLinkState,
		ChangedAt:          evidence.ChangedAt,
		Transient:          transient,
		ObservedAt:         observedAt,
		Availability:       AvailabilityOK,
	}
}

func sasPortFromEvidence(evidence SASPortEvidence, controllerKey, observedAt string) SASPort {
	base := "/sys/class/sas_port/" + evidence.Name
	key := topologyObjectKey(controllerKey, "port", evidence.EndpointSASAddress, evidence.Name)

	return SASPort{
		Key:               key,
		Identity:          sasPortIdentity(evidence, observedAt),
		ControllerKey:     controllerKey,
		Kind:              evidence.Kind,
		EndpointAmbiguous: evidence.EndpointAmbiguous,
		SASAddress:        sasPortAddressMeasurement(evidence, observedAt),
		NumPHYs:           sasIntegerMeasurement(evidence.NumPHYs, "sysfs:"+base+"/num_phys", observedAt),
		State:             sasPortState(evidence),
		PHYKeys:           []string{},
		DeviceKeys:        []string{},
		Changed:           evidence.Changed,
		PreviousState:     evidence.PreviousState,
		ChangedAt:         evidence.ChangedAt,
		Availability:      AvailabilityOK,
		ObservedAt:        observedAt,
	}
}

func sasEnclosureFromEvidence(evidence EnclosureEvidence, controllerKey, observedAt string) SASEnclosure {
	base := "/sys/class/enclosure/" + evidence.Name
	key := controllerKey + ":enclosure:local:" + evidence.Name
	state := "present"
	availability := AvailabilityOK
	if !evidence.SlotCount.Available() {
		state = "partial"
		availability = availabilityForState(evidence.SlotCount.State)
	}
	return SASEnclosure{
		Key:           key,
		Identity:      sasEnclosureIdentity(evidence, observedAt),
		ControllerKey: controllerKey,
		SASAddress: unavailableMeasurement(
			AvailabilityUnsupported,
			"sysfs:"+base,
			observedAt,
			"the enclosure class does not expose a SAS address",
		),
		Slots: sasIntegerMeasurement(
			evidence.SlotCount,
			"sysfs:"+base+"/components",
			observedAt,
		),
		State:        state,
		Changed:      evidence.Changed,
		ChangedAt:    evidence.ChangedAt,
		ObservedAt:   observedAt,
		Availability: availability,
	}
}

func sasPHYIdentity(evidence SASPHYEvidence, observedAt string) DeviceIdentity {
	base := "/sys/class/sas_phy/" + evidence.Name
	transient := topologyTransientRefs(base, evidence.HostName, observedAt)
	transient = appendTopologyPCI(transient, evidence.ControllerPCI, observedAt)
	return topologyIdentity(
		"phy:sas:", evidence.SASAddress, transient,
		"PHY has no readable SAS address; only transient paths are available",
	)
}

func sasPortIdentity(evidence SASPortEvidence, observedAt string) DeviceIdentity {
	base := "/sys/class/sas_port/" + evidence.Name
	transient := topologyTransientRefs(base, evidence.HostName, observedAt)
	transient = appendTopologyPCI(transient, evidence.ControllerPCI, observedAt)
	return topologyIdentity(
		"port:sas:", evidence.EndpointSASAddress, transient,
		"no unique attached SAS address; only transient port paths are available",
	)
}

func sasEnclosureIdentity(evidence EnclosureEvidence, observedAt string) DeviceIdentity {
	base := "/sys/class/enclosure/" + evidence.Name
	transient := topologySysfsRefs(base, observedAt)
	transient = appendTopologyPCI(transient, evidence.ControllerPCI, observedAt)
	return topologyIdentity(
		"", Field{}, transient,
		"the enclosure class has no stable SAS address; only its transient path is available",
	)
}

func topologyIdentity(
	stablePrefix string,
	address Field,
	transient []TransientRef,
	unresolvedDetail string,
) DeviceIdentity {
	if address.Available() && address.Value != "" {
		return DeviceIdentity{
			StableID:     stablePrefix + strings.ToLower(address.Value),
			Basis:        IdentityBasisSASAddress,
			Status:       IdentityResolved,
			Correlatable: true,
			Transient:    transient,
		}
	}
	return DeviceIdentity{
		Basis:     IdentityBasisTransient,
		Status:    IdentityUnresolved,
		Detail:    unresolvedDetail,
		Transient: transient,
	}
}

func markAmbiguousTopologyIdentities(ports []SASPort, phys []SASPhy) {
	markAmbiguousIdentities(ports, func(port *SASPort) *DeviceIdentity {
		return &port.Identity
	}, "ports")
	markAmbiguousIdentities(phys, func(phy *SASPhy) *DeviceIdentity {
		return &phy.Identity
	}, "PHYs")
}

func markAmbiguousIdentities[T any](
	items []T,
	identity func(*T) *DeviceIdentity,
	subject string,
) {
	counts := map[string]int{}
	for index := range items {
		incrementStableIdentity(identity(&items[index]), counts)
	}
	for index := range items {
		markAmbiguousIdentity(identity(&items[index]), counts, subject)
	}
}

func incrementStableIdentity(identity *DeviceIdentity, counts map[string]int) {
	if identity.Correlatable && identity.StableID != "" {
		counts[identity.StableID]++
	}
}

func markAmbiguousIdentity(identity *DeviceIdentity, counts map[string]int, subject string) {
	if !identity.Correlatable || identity.StableID == "" || counts[identity.StableID] <= 1 {
		return
	}
	identity.Status = IdentityAmbiguous
	identity.Correlatable = false
	identity.Detail = fmt.Sprintf(
		"SAS address is shared by %d %s; identities are not merged",
		counts[identity.StableID], subject,
	)
}

const topologyJoinedSource = "sysfs:topology"

func sasPortAddressMeasurement(evidence SASPortEvidence, observedAt string) Measurement {
	return measurementFromField(evidence.EndpointSASAddress, topologyJoinedSource, observedAt)
}

func sasAttachedMeasurement(evidence SASPHYEvidence, base, observedAt string) Measurement {
	if evidence.EndpointName == "" {
		return unavailableMeasurement(AvailabilityUnavailable, "sysfs:"+base, observedAt, "no attached SAS endpoint")
	}
	return measurementFromField(evidence.EndpointSASAddress, topologyJoinedSource, observedAt)
}

func sasRateMeasurement(field Field, source, observedAt string) Measurement {
	if !field.Available() {
		return measurementFromField(field, source, observedAt)
	}
	value := strings.TrimSpace(field.Value)
	lower := strings.ToLower(value)
	if lower == "disabled" || strings.HasPrefix(lower, "disabled ") ||
		lower == "phy disabled" || strings.HasPrefix(lower, "phy disabled ") {
		return unavailableMeasurement(AvailabilityUnavailable, source, observedAt, "link is disabled")
	}
	if lower == "unknown" || strings.Contains(lower, "unknown") {
		return unavailableMeasurement(AvailabilityUnknown, source, observedAt, "link rate is unknown")
	}
	parts := strings.Fields(value)
	if len(parts) == 0 {
		return unavailableMeasurement(AvailabilityMalformed, source, observedAt, "empty link rate")
	}
	rate, err := strconv.ParseFloat(parts[0], 64)
	if err != nil || rate < 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return unavailableMeasurement(AvailabilityMalformed, source, observedAt, "unparsable link rate "+strconv.Quote(value))
	}
	return newNumber(rate, "Gbit/s", source, observedAt)
}

// sasIntegerMeasurement keeps a count numeric. A valid zero is a count of
// zero; an unreadable count retains its state instead of becoming zero.
func sasIntegerMeasurement(field Field, source, observedAt string) Measurement {
	if field.Available() {
		value, err := strconv.ParseUint(strings.TrimSpace(field.Value), 10, 64)
		if err == nil {
			return newNumber(float64(value), "count", source, observedAt)
		}
	}
	// Preserve an unreadable count's state rather than turning it into zero.
	return measurementFromField(field, source, observedAt)
}

func sasCounterMeasurement(field Field, source, observedAt string) Measurement {
	if field.Available() {
		value, err := strconv.ParseUint(strings.TrimSpace(field.Value), 10, 64)
		if err == nil {
			return newNumber(float64(value), "errors", source, observedAt)
		}
		return unavailableMeasurement(
			AvailabilityMalformed, source, observedAt,
			"unparsable counter "+strconv.Quote(field.Value),
		)
	}
	// The kernel does not expose every counter on every driver. A missing
	// optional counter is unsupported, not a real zero.
	if field.State == stateMissing {
		return unavailableMeasurement(AvailabilityUnsupported, source, observedAt, "counter is not exposed by this driver")
	}
	// Keep denied or malformed evidence distinguishable from an absent counter.
	return measurementFromField(field, source, observedAt)
}

func sasPHYLinkState(evidence SASPHYEvidence) string {
	if evidence.Enable.Available() && strings.TrimSpace(evidence.Enable.Value) == "0" {
		return sasLinkDisabled
	}
	rate := strings.ToLower(strings.TrimSpace(evidence.NegotiatedRate.Value))
	switch {
	case rate == "disabled" || strings.HasPrefix(rate, "disabled ") ||
		rate == "phy disabled" || strings.HasPrefix(rate, "phy disabled "):
		return sasLinkDisabled
	case rate == "" || strings.Contains(rate, "unknown"):
		return sasLinkUnknown
	case sasRateAvailable(evidence.NegotiatedRate):
		return sasLinkActive
	default:
		return sasLinkUnknown
	}
}

func sasRateAvailable(field Field) bool {
	if !field.Available() {
		return false
	}
	parts := strings.Fields(field.Value)
	if len(parts) == 0 {
		return false
	}
	rate, err := strconv.ParseFloat(parts[0], 64)
	return err == nil && rate >= 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0)
}

func sasPortState(evidence SASPortEvidence) string {
	if evidence.EndpointAmbiguous {
		return sasPortPartial
	}
	if evidence.NumPHYs.Available() {
		if evidence.NumPHYs.Value == "0" {
			return sasPortEmpty
		}
		return sasPortActive
	}
	if len(evidence.PHYNames) > 0 {
		return sasPortPartial
	}
	return sasPortUnknown
}

func topologyFindings(changes []TopologyChange, observedAt string) []DiagnosticFinding {
	findings := []DiagnosticFinding{}
	for _, change := range changes {
		switch change.Kind {
		case "phy_removed", "port_removed", "device_removed", "expander_removed", "enclosure_removed", "topology_removed":
		default:
			continue
		}
		domain := DomainSASPHY
		message := "SAS topology entry disappeared between complete passes"
		switch {
		case strings.HasPrefix(change.SubjectKey, "port:"):
			message = "SAS port disappeared between complete passes"
		case strings.HasPrefix(change.SubjectKey, "phy:"):
			message = "SAS PHY disappeared between complete passes"
		case strings.HasPrefix(change.SubjectKey, "device:"):
			message = "SAS end device disappeared between complete passes"
		case strings.HasPrefix(change.SubjectKey, "expander:"):
			message = "SAS expander disappeared between complete passes"
		case strings.HasPrefix(change.SubjectKey, "enclosure:"):
			message = "SAS enclosure disappeared between complete passes"
		}
		findings = append(findings, DiagnosticFinding{
			ID:           "topology:" + change.Kind + ":" + change.SubjectKey + ":" + change.ChangedAt,
			Domain:       domain,
			Code:         change.Kind,
			Severity:     "warning",
			SubjectKey:   change.SubjectKey,
			Message:      message,
			Evidence:     []string{change.Previous},
			ObservedAt:   change.ChangedAt,
			Availability: AvailabilityOK,
		})
	}
	return findings
}

func sasPHYHealth(found DiscoveryResult, observedAt string) DomainHealth {
	phys := found.Topology.PHYs
	if len(phys) == 0 {
		state := sourceState(found.Sources, "sas_phy")
		availability := availabilityForState(state)
		summary := "no SAS PHYs discovered"
		if state == statePermissionDenied {
			summary = "SAS PHY attributes are permission denied"
		} else if state == stateError {
			summary = "SAS PHY source failed"
		}
		return domainHealth(DomainSASPHY, HealthUnknown, availability, summary, observedAt)
	}
	active, disabled, unknown, changed := 0, 0, 0, 0
	for _, phy := range phys {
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
	availability := AvailabilityOK
	if active+disabled == 0 || unknown > 0 {
		availability = AvailabilityUnknown
	}
	if state := sourceState(found.Sources, "sas_phy"); state != stateOK && state != stateMissing {
		availability = availabilityForState(state)
	}
	summary := fmt.Sprintf(
		"%d PHY(s): %d active, %d disabled, %d unknown; "+
			"%d change(s) observed; counter trends are evaluated later",
		len(phys), active, disabled, unknown, changed,
	)
	return domainHealth(DomainSASPHY, HealthUnknown, availability, summary, observedAt)
}

func sourceState(sources []SourceReport, name string) string {
	for _, source := range sources {
		if source.Name == name {
			return source.State
		}
	}
	return stateMissing
}
