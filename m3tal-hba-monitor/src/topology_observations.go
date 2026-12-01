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
	// Use the already-normalized storage-device keys, including the local keys
	// assigned to ambiguous identities. Deriving a key from raw evidence here
	// would make a port reference a key that does not exist in the payload.
	deviceKeysBySCSI := map[string]string{}
	for _, device := range devices {
		for _, ref := range device.Identity.Transient {
			if ref.Kind == transientKindSCSIAddress && ref.Value != "" {
				deviceKeysBySCSI[ref.Value] = device.Key
			}
		}
	}

	phys := make([]SASPhy, 0, len(found.Topology.PHYs))
	phyNames := make([]string, 0, len(found.Topology.PHYs))
	phyKeys := map[string]string{}
	for _, evidence := range found.Topology.PHYs {
		controllerKey := topologyControllerKey(controllerKeys, evidence.ControllerPCI)
		phy := sasPhyFromEvidence(evidence, controllerKey, observedAt)
		phys = append(phys, phy)
		phyNames = append(phyNames, evidence.Name)
		phyKeys[evidence.Name] = phy.Key
	}

	ports := make([]SASPort, 0, len(found.Topology.Ports))
	portParentNames := make([]string, 0, len(found.Topology.Ports))
	portKeys := map[string]string{}
	portKeyByPHYName := map[string]string{}
	for _, evidence := range found.Topology.Ports {
		controllerKey := topologyControllerKey(controllerKeys, evidence.ControllerPCI)
		port := sasPortFromEvidence(evidence, controllerKey, observedAt)
		port.PHYKeys = []string{}
		for _, name := range evidence.PHYNames {
			if key := phyKeys[name]; key != "" {
				port.PHYKeys = append(port.PHYKeys, key)
			}
		}
		if evidence.EndpointSCSIAddress != "" && !evidence.EndpointAmbiguous {
			if key := deviceKeysBySCSI[evidence.EndpointSCSIAddress]; key != "" {
				port.DeviceKeys = appendUnique(port.DeviceKeys, key)
			}
		}
		sort.Strings(port.PHYKeys)
		sort.Strings(port.DeviceKeys)
		ports = append(ports, port)
		portParentNames = append(portParentNames, evidence.ParentPortName)
		portKeys[evidence.Name] = port.Key
		for _, name := range evidence.PHYNames {
			portKeyByPHYName[name] = port.Key
		}
	}

	for index, name := range phyNames {
		if key := portKeyByPHYName[name]; key != "" {
			phys[index].PortKey = key
		}
	}
	for index, parent := range portParentNames {
		if key := portKeys[parent]; key != "" {
			ports[index].ParentPortKey = key
		}
	}

	enclosures := make([]SASEnclosure, 0, len(found.Topology.Enclosures))
	for _, evidence := range found.Topology.Enclosures {
		controllerKey := topologyControllerKey(controllerKeys, evidence.ControllerPCI)
		enclosures = append(enclosures, sasEnclosureFromEvidence(evidence, controllerKey, observedAt))
	}

	markAmbiguousTopologyIdentities(ports, phys, enclosures)
	sort.Slice(ports, func(i, j int) bool { return ports[i].Key < ports[j].Key })
	sort.Slice(phys, func(i, j int) bool { return phys[i].Key < phys[j].Key })
	sort.Slice(enclosures, func(i, j int) bool { return enclosures[i].Key < enclosures[j].Key })

	findings := topologyFindings(found.Topology.Changes, observedAt)
	return ports, phys, enclosures, findings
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

func sasPhyFromEvidence(evidence SASPHYEvidence, controllerKey, observedAt string) SASPhy {
	base := "/sys/class/sas_phy/" + evidence.Name
	key := controllerKey + ":phy:"
	if evidence.SASAddress.Available() && evidence.SASAddress.Value != "" {
		key += "sas:" + strings.ToLower(evidence.SASAddress.Value)
	} else {
		key += "local:" + evidence.Name
	}
	key += "." + evidence.Name

	transient := []TransientRef{
		{Kind: transientKindSysfsPath, Value: base, ObservedAt: observedAt},
		{Kind: transientKindSCSIHost, Value: evidence.HostName, ObservedAt: observedAt},
	}
	if evidence.ControllerPCI != "" {
		transient = append(transient, TransientRef{
			Kind: transientKindPCIAddress, Value: evidence.ControllerPCI, ObservedAt: observedAt,
		})
	}
	if evidence.PortName != "" {
		transient = append(transient, TransientRef{Kind: "sas_port", Value: evidence.PortName, ObservedAt: observedAt})
	}

	linkState := sasPHYLinkState(evidence)
	return SASPhy{
		Key:                key,
		Identity:           sasPHYIdentity(evidence, observedAt),
		ControllerKey:      controllerKey,
		Kind:               evidence.Kind,
		Index:              newNumber(float64(evidence.Index), "index", "sysfs:"+base, observedAt),
		PHYIdentifier:      measurementFromField(evidence.PHYIdentifier, "sysfs:"+base+"/phy_identifier", observedAt),
		SASAddress:         measurementFromField(evidence.SASAddress, "sysfs:"+base+"/sas_address", observedAt),
		AttachedSASAddress: sasAttachedMeasurement(evidence, base, observedAt),
		MinimumRate:        sasRateMeasurement(evidence.MinimumRate, "sysfs:"+base+"/minimum_linkrate", observedAt),
		MaximumRate:        sasRateMeasurement(evidence.MaximumRate, "sysfs:"+base+"/maximum_linkrate", observedAt),
		NegotiatedRate:     sasRateMeasurement(evidence.NegotiatedRate, "sysfs:"+base+"/negotiated_linkrate", observedAt),
		InvalidDWORDs:      sasCounterMeasurement(evidence.InvalidDWORD, "sysfs:"+base+"/invalid_dword_count", observedAt),
		DisparityErrors:    sasCounterMeasurement(evidence.DisparityErrors, "sysfs:"+base+"/running_disparity_error_count", observedAt),
		LossOfSync:         sasCounterMeasurement(evidence.LossOfSync, "sysfs:"+base+"/loss_of_dword_sync_count", observedAt),
		ResetProblems:      sasCounterMeasurement(evidence.ResetProblems, "sysfs:"+base+"/phy_reset_problem_count", observedAt),
		LinkFailures:       sasCounterMeasurement(evidence.LinkFailures, "sysfs:"+base+"/link_failure_count", observedAt),
		LinkState:          linkState,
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
	key := controllerKey + ":port:"
	if evidence.SASAddress.Available() && evidence.SASAddress.Value != "" {
		key += "sas:" + strings.ToLower(evidence.SASAddress.Value)
	} else {
		key += "local:" + evidence.Name
	}
	key += "." + evidence.Name

	transient := []TransientRef{
		{Kind: transientKindSysfsPath, Value: base, ObservedAt: observedAt},
		{Kind: transientKindSCSIHost, Value: evidence.HostName, ObservedAt: observedAt},
	}
	if evidence.ControllerPCI != "" {
		transient = append(transient, TransientRef{
			Kind: transientKindPCIAddress, Value: evidence.ControllerPCI, ObservedAt: observedAt,
		})
	}
	state := sasPortState(evidence)
	return SASPort{
		Key:               key,
		Identity:          sasPortIdentity(evidence, observedAt),
		ControllerKey:     controllerKey,
		Kind:              evidence.Kind,
		EndpointAmbiguous: evidence.EndpointAmbiguous,
		SASAddress:        sasPortAddressMeasurement(evidence, base, observedAt),
		NumPHYs:           sasIntegerMeasurement(evidence.NumPHYs, "sysfs:"+base+"/num_phys", observedAt),
		State:             state,
		PHYKeys:           []string{},
		DeviceKeys:        []string{},
		Changed:           evidence.Changed,
		PreviousState:     evidence.PreviousState,
		ChangedAt:         evidence.ChangedAt,
		ObservedAt:        observedAt,
		Availability:      AvailabilityOK,
	}
}

func sasEnclosureFromEvidence(evidence EnclosureEvidence, controllerKey, observedAt string) SASEnclosure {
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
		LogicalID:     measurementFromField(evidence.LogicalID, "sysfs:/sys/class/enclosure/"+evidence.Name+"/id", observedAt),
		SASAddress:    measurementFromField(evidence.SASAddress, "sysfs:/sys/class/enclosure/"+evidence.Name+"/sas_address", observedAt),
		Slots:         sasIntegerMeasurement(evidence.SlotCount, "sysfs:/sys/class/enclosure/"+evidence.Name+"/components", observedAt),
		SlotNames:     append([]string{}, evidence.SlotNames...),
		State:         state,
		Changed:       evidence.Changed,
		ChangedAt:     evidence.ChangedAt,
		ObservedAt:    observedAt,
		Availability:  availability,
	}
}

func sasPHYIdentity(evidence SASPHYEvidence, observedAt string) DeviceIdentity {
	transient := []TransientRef{
		{Kind: transientKindSysfsPath, Value: "/sys/class/sas_phy/" + evidence.Name, ObservedAt: observedAt},
		{Kind: transientKindSCSIHost, Value: evidence.HostName, ObservedAt: observedAt},
	}
	if evidence.ControllerPCI != "" {
		transient = append(transient, TransientRef{
			Kind: transientKindPCIAddress, Value: evidence.ControllerPCI, ObservedAt: observedAt,
		})
	}
	if evidence.SASAddress.Available() && evidence.SASAddress.Value != "" {
		return DeviceIdentity{
			StableID:     "phy:sas:" + strings.ToLower(evidence.SASAddress.Value),
			Basis:        IdentityBasisSASAddress,
			Status:       IdentityResolved,
			Correlatable: true,
			Transient:    transient,
		}
	}
	return DeviceIdentity{
		Basis:     IdentityBasisTransient,
		Status:    IdentityUnresolved,
		Detail:    "PHY has no readable SAS address; only transient paths are available",
		Transient: transient,
	}
}

func sasPortIdentity(evidence SASPortEvidence, observedAt string) DeviceIdentity {
	transient := []TransientRef{
		{Kind: transientKindSysfsPath, Value: "/sys/class/sas_port/" + evidence.Name, ObservedAt: observedAt},
		{Kind: transientKindSCSIHost, Value: evidence.HostName, ObservedAt: observedAt},
	}
	if evidence.ControllerPCI != "" {
		transient = append(transient, TransientRef{
			Kind: transientKindPCIAddress, Value: evidence.ControllerPCI, ObservedAt: observedAt,
		})
	}
	if evidence.SASAddress.Available() && evidence.SASAddress.Value != "" {
		return DeviceIdentity{
			StableID:     "port:sas:" + strings.ToLower(evidence.SASAddress.Value),
			Basis:        IdentityBasisSASAddress,
			Status:       IdentityResolved,
			Correlatable: true,
			Transient:    transient,
		}
	}
	return DeviceIdentity{
		Basis:     IdentityBasisTransient,
		Status:    IdentityUnresolved,
		Detail:    "no unique attached SAS address; only transient port paths are available",
		Transient: transient,
	}
}

func sasEnclosureIdentity(evidence EnclosureEvidence, observedAt string) DeviceIdentity {
	transient := []TransientRef{
		{Kind: transientKindSysfsPath, Value: "/sys/class/enclosure/" + evidence.Name, ObservedAt: observedAt},
	}
	if evidence.ControllerPCI != "" {
		transient = append(transient, TransientRef{
			Kind: transientKindPCIAddress, Value: evidence.ControllerPCI, ObservedAt: observedAt,
		})
	}
	if evidence.SASAddress.Available() && evidence.SASAddress.Value != "" {
		return DeviceIdentity{
			StableID:     "enclosure:sas:" + strings.ToLower(evidence.SASAddress.Value),
			Basis:        IdentityBasisSASAddress,
			Status:       IdentityResolved,
			Correlatable: true,
			Transient:    transient,
		}
	}
	return DeviceIdentity{
		Basis:     IdentityBasisTransient,
		Status:    IdentityUnresolved,
		Detail:    "enclosure has no readable SAS address; only its transient enclosure path is available",
		Transient: transient,
	}
}

func markAmbiguousTopologyIdentities(ports []SASPort, phys []SASPhy, enclosures []SASEnclosure) {
	portCounts := map[string]int{}
	for _, port := range ports {
		if port.Identity.Correlatable && port.Identity.StableID != "" {
			portCounts[port.Identity.StableID]++
		}
	}
	for index := range ports {
		identity := &ports[index].Identity
		if identity.Correlatable && identity.StableID != "" && portCounts[identity.StableID] > 1 {
			identity.Status = IdentityAmbiguous
			identity.Correlatable = false
			identity.Detail = fmt.Sprintf("SAS address is shared by %d ports; identities are not merged", portCounts[identity.StableID])
		}
	}
	phyCounts := map[string]int{}
	for _, phy := range phys {
		if phy.Identity.Correlatable && phy.Identity.StableID != "" {
			phyCounts[phy.Identity.StableID]++
		}
	}
	for index := range phys {
		identity := &phys[index].Identity
		if identity.Correlatable && identity.StableID != "" && phyCounts[identity.StableID] > 1 {
			identity.Status = IdentityAmbiguous
			identity.Correlatable = false
			identity.Detail = fmt.Sprintf("SAS address is shared by %d PHYs; identities are not merged", phyCounts[identity.StableID])
		}
	}
	enclosureCounts := map[string]int{}
	for _, enclosure := range enclosures {
		if enclosure.Identity.Correlatable && enclosure.Identity.StableID != "" {
			enclosureCounts[enclosure.Identity.StableID]++
		}
	}
	for index := range enclosures {
		identity := &enclosures[index].Identity
		if identity.Correlatable && identity.StableID != "" && enclosureCounts[identity.StableID] > 1 {
			identity.Status = IdentityAmbiguous
			identity.Correlatable = false
			identity.Detail = fmt.Sprintf("SAS address is shared by %d enclosures; identities are not merged", enclosureCounts[identity.StableID])
		}
	}
}

func sasPortAddressMeasurement(evidence SASPortEvidence, base, observedAt string) Measurement {
	source := evidence.SASAddressSource
	if source == "" {
		source = "sysfs:" + base + "/sas_address"
	}
	return measurementFromField(evidence.SASAddress, source, observedAt)
}

func sasAttachedMeasurement(evidence SASPHYEvidence, base, observedAt string) Measurement {
	endpointSource := evidence.EndpointSASAddressSource
	if endpointSource == "" {
		endpointSource = "sysfs:" + base + "/endpoint/sas_address"
	}
	if evidence.EndpointName != "" && evidence.EndpointSASAddress.Available() {
		return measurementFromField(evidence.EndpointSASAddress, endpointSource, observedAt)
	}
	if evidence.AttachedSASAddress.Available() {
		return measurementFromField(evidence.AttachedSASAddress, "sysfs:"+base+"/attached_sas_address", observedAt)
	}
	if evidence.EndpointName != "" {
		return measurementFromField(evidence.EndpointSASAddress, endpointSource, observedAt)
	}
	return unavailableMeasurement(AvailabilityUnavailable, "sysfs:"+base, observedAt, "no attached SAS endpoint")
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
	return measurementFromField(field, source, observedAt)
}

func sasCounterMeasurement(field Field, source, observedAt string) Measurement {
	if field.Available() {
		value, err := strconv.ParseUint(strings.TrimSpace(field.Value), 10, 64)
		if err == nil {
			return newNumber(float64(value), "errors", source, observedAt)
		}
		return unavailableMeasurement(AvailabilityMalformed, source, observedAt, "unparsable counter "+strconv.Quote(field.Value))
	}
	// The kernel does not expose every counter on every driver. A missing
	// optional counter is unsupported, not a real zero.
	if field.State == stateMissing {
		return unavailableMeasurement(AvailabilityUnsupported, source, observedAt, "counter is not exposed by this driver")
	}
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
	summary := fmt.Sprintf("%d PHY(s): %d active, %d disabled, %d unknown; %d change(s) observed; counter trends are evaluated later",
		len(phys), active, disabled, unknown, changed)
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
