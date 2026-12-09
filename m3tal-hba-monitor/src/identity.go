package main

import (
	"fmt"
	"sort"
	"strings"
)

// IdentityBasis names the evidence a stable identity was derived from.
// Transient path kinds are never a basis for a stable ID.
type IdentityBasis string

const (
	IdentityBasisWWID       IdentityBasis = "wwid"
	IdentityBasisSerial     IdentityBasis = "serial"
	IdentityBasisSASAddress IdentityBasis = "sas_address"
	IdentityBasisTransient  IdentityBasis = "transient"
)

// IdentityStatus describes how complete the identity evidence is. Only resolved
// identities are correlatable; ambiguous and unresolved ones stay separate.
type IdentityStatus string

const (
	IdentityResolved   IdentityStatus = "resolved"
	IdentityUnresolved IdentityStatus = "unresolved"
	IdentityAmbiguous  IdentityStatus = "ambiguous"
	IdentityConflicted IdentityStatus = "conflicted"
)

// Transient reference kinds. They are evidence for an operator, never identity.
const (
	transientKindKernelName  = "kernel_name"
	transientKindLinuxPath   = "linux_path"
	transientKindSCSIAddress = "scsi_address"
	transientKindPCIAddress  = "pci_address"
	transientKindSASAddress  = "sas_address"
	transientKindSysfsPath   = "sysfs_path"
	transientKindSCSIHost    = "scsi_host"
)

// controllerIdentity derives a controller identity from its SAS address. The
// SAS address is programmed into the controller and survives a slot or kernel
// name change; the PCI address is retained only as a transient reference.
func controllerIdentity(adapter Adapter, observedAt string) DeviceIdentity {
	transient := []TransientRef{
		{Kind: transientKindPCIAddress, Value: adapter.PCIAddress, ObservedAt: observedAt},
	}
	for _, host := range adapter.Hosts {
		transient = append(transient, TransientRef{Kind: transientKindSCSIHost, Value: host, ObservedAt: observedAt})
	}
	if adapter.SASAddress.Available() && adapter.SASAddress.Value != "" {
		return DeviceIdentity{
			StableID:     "controller:sas:" + strings.ToLower(adapter.SASAddress.Value),
			Basis:        IdentityBasisSASAddress,
			Status:       IdentityResolved,
			Correlatable: true,
			Transient:    transient,
		}
	}
	return DeviceIdentity{
		Basis:     IdentityBasisTransient,
		Status:    IdentityUnresolved,
		Detail:    "controller has no readable SAS address; only transient paths are available",
		Transient: transient,
	}
}

// deviceIdentity derives a storage device identity. The WWID is preferred
// because the kernel exposes the device's world-wide name. For SATA the serial
// comes next: an expander-assigned SAS address can change when the drive moves
// ports, while the serial belongs to the drive. For SAS and unknown protocols a
// joined SAS address is next, then the serial. Kernel names, Linux paths, SCSI
// addresses and PCI addresses are recorded as transient references and never
// become the stable ID.
func deviceIdentity(device BlockDevice, observedAt string) DeviceIdentity {
	transient := []TransientRef{
		{Kind: transientKindKernelName, Value: device.KernelName, ObservedAt: observedAt},
		{Kind: transientKindLinuxPath, Value: linuxPathOf(device.KernelName), ObservedAt: observedAt},
		{Kind: transientKindSCSIAddress, Value: device.SCSIAddress, ObservedAt: observedAt},
		{Kind: transientKindSysfsPath, Value: "/sys/class/block/" + device.KernelName, ObservedAt: observedAt},
	}
	if device.PCIAddress != "" {
		transient = append(transient, TransientRef{
			Kind: transientKindPCIAddress, Value: device.PCIAddress, ObservedAt: observedAt,
		})
	}
	if device.SASAddress.Available() && device.SASAddress.Value != "" {
		transient = append(transient, TransientRef{
			Kind: transientKindSASAddress, Value: strings.ToLower(device.SASAddress.Value), ObservedAt: observedAt,
		})
	}

	switch {
	case device.WWID.Available() && device.WWID.Value != "":
		return resolvedDeviceIdentity(
			deviceStableID("wwid", device.WWID.Value), IdentityBasisWWID, transient,
		)
	case device.Protocol == driveProtocolSATA && device.Serial.Available() && device.Serial.Value != "":
		return resolvedDeviceIdentity(
			deviceStableID("serial", device.Serial.Value), IdentityBasisSerial, transient,
		)
	case device.SASAddress.Available() && device.SASAddress.Value != "":
		return resolvedDeviceIdentity(
			deviceStableID("sas", device.SASAddress.Value), IdentityBasisSASAddress, transient,
		)
	case device.Serial.Available() && device.Serial.Value != "":
		return resolvedDeviceIdentity(
			deviceStableID("serial", device.Serial.Value), IdentityBasisSerial, transient,
		)
	default:
		return DeviceIdentity{
			Basis:     IdentityBasisTransient,
			Status:    IdentityUnresolved,
			Detail:    "no WWID, SAS address or serial; only transient kernel paths are available",
			Transient: transient,
		}
	}
}

func deviceStableID(kind, value string) string {
	return "device:" + kind + ":" + strings.ToLower(value)
}

func resolvedDeviceIdentity(stableID string, basis IdentityBasis, transient []TransientRef) DeviceIdentity {
	return DeviceIdentity{
		StableID:     stableID,
		Basis:        basis,
		Status:       IdentityResolved,
		Correlatable: true,
		Transient:    transient,
	}
}

// controllerObservationKey is the in-payload reference for a controller. A
// resolved stable ID is used so the reference survives path changes; otherwise
// the key is explicitly plugin-local and derived from the PCI address.
func controllerObservationKey(identity DeviceIdentity, pciAddress string) string {
	if identity.Correlatable && identity.StableID != "" {
		return identity.StableID
	}
	return "hba:controller:local:pci:" + pciAddress
}

// deviceObservationKey is the in-payload reference for a device. Unresolved
// devices fall back to the SCSI address, which is unique within one pass but
// explicitly plugin-local.
func deviceObservationKey(identity DeviceIdentity) string {
	if identity.Correlatable && identity.StableID != "" {
		return identity.StableID
	}
	for _, ref := range identity.Transient {
		if ref.Kind == transientKindSCSIAddress && ref.Value != "" {
			return "hba:device:local:scsi:" + ref.Value
		}
	}
	return "hba:device:local:unresolved"
}

// markAmbiguousControllerIdentities refuses to let two controllers share one
// stable ID. Both records stay visible but become non-correlatable, so a
// consumer cannot silently merge them.
func markAmbiguousControllerIdentities(controllers []Controller) {
	counts := map[string]int{}
	for _, controller := range controllers {
		if controller.Identity.Correlatable && controller.Identity.StableID != "" {
			counts[controller.Identity.StableID]++
		}
	}
	for index := range controllers {
		identity := &controllers[index].Identity
		if !identity.Correlatable || identity.StableID == "" {
			continue
		}
		if count := counts[identity.StableID]; count > 1 {
			identity.Status = IdentityAmbiguous
			identity.Correlatable = false
			identity.Detail = fmt.Sprintf("SAS address is shared by %d controllers; identities are not merged", count)
		}
	}
}

// markAmbiguousDeviceIdentities does the same for storage devices: a duplicate
// WWID or serial is an ambiguity to surface, not a correlation to invent.
func markAmbiguousDeviceIdentities(devices []StorageDevice) {
	counts := map[string]int{}
	for _, device := range devices {
		if device.Identity.Correlatable && device.Identity.StableID != "" {
			counts[device.Identity.StableID]++
		}
	}
	for index := range devices {
		identity := &devices[index].Identity
		if !identity.Correlatable || identity.StableID == "" {
			continue
		}
		if count := counts[identity.StableID]; count > 1 {
			identity.Status = IdentityAmbiguous
			identity.Correlatable = false
			identity.Detail = fmt.Sprintf("stable identity is shared by %d devices; identities are not merged", count)
		}
	}
}

// PluginObservation is one plugin's contribution to device correlation. It uses
// only the shared contract fields, so neither plugin imports or calls the other.
type PluginObservation struct {
	Plugin        string         `json:"plugin"`
	PluginVersion string         `json:"plugin_version"`
	ModelVersion  string         `json:"model_version"`
	ObservationID string         `json:"observation_id"`
	Identity      DeviceIdentity `json:"identity"`
	Vendor        string         `json:"vendor,omitempty"`
	Model         string         `json:"model,omitempty"`
	Serial        string         `json:"serial,omitempty"`
	ObservedAt    string         `json:"observed_at"`
}

// CorrelatedDevice is one correlation result. Conflicting observations of the
// same stable ID are split into separate results instead of being merged.
type CorrelatedDevice struct {
	StableID     string              `json:"stable_id,omitempty"`
	Status       IdentityStatus      `json:"status"`
	Detail       string              `json:"detail,omitempty"`
	Observations []PluginObservation `json:"observations"`
}

// CorrelateObservations groups plugin observations by the Core-owned stable ID.
// A stable ID with matching vendor/model/serial becomes one resolved result.
// Conflicting attributes produce separate conflicted results with the conflict
// named, and unresolved/ambiguous identities each become their own result. The
// function has no dependency on any plugin's collector.
func CorrelateObservations(observations []PluginObservation) []CorrelatedDevice {
	groups := map[string][]PluginObservation{}
	order := []string{}
	separate := []CorrelatedDevice{}

	for _, observation := range observations {
		identity := observation.Identity
		if identity.Correlatable && identity.StableID != "" {
			if _, seen := groups[identity.StableID]; !seen {
				order = append(order, identity.StableID)
			}
			groups[identity.StableID] = append(groups[identity.StableID], observation)
			continue
		}
		status := identity.Status
		if status == "" {
			status = IdentityUnresolved
		}
		separate = append(separate, CorrelatedDevice{
			StableID:     identity.StableID,
			Status:       status,
			Detail:       identity.Detail,
			Observations: []PluginObservation{observation},
		})
	}

	sort.Strings(order)
	result := make([]CorrelatedDevice, 0, len(order)+len(separate))
	for _, stableID := range order {
		group := groups[stableID]
		sortPluginObservations(group)
		if !observationsConflict(group) {
			result = append(result, CorrelatedDevice{
				StableID:     stableID,
				Status:       IdentityResolved,
				Observations: group,
			})
			continue
		}

		// Same stable ID, different hard attributes: keep each attribute set
		// as its own result and say what disagrees.
		bySignature := map[string][]PluginObservation{}
		signatures := []string{}
		for _, observation := range group {
			signature := observationSignature(observation)
			if _, seen := bySignature[signature]; !seen {
				signatures = append(signatures, signature)
			}
			bySignature[signature] = append(bySignature[signature], observation)
		}
		sort.Strings(signatures)
		detail := conflictDetail(group)
		for _, signature := range signatures {
			result = append(result, CorrelatedDevice{
				StableID:     stableID,
				Status:       IdentityConflicted,
				Detail:       detail,
				Observations: bySignature[signature],
			})
		}
	}

	result = append(result, separate...)
	sort.SliceStable(result, func(i, j int) bool {
		return correlationLess(result[i], result[j])
	})
	return result
}

// conflictingAttributes lists the non-empty vendor, model or serial attributes
// that disagree within one stable ID. A missing attribute from one plugin is not
// a conflict: it simply does not corroborate the other.
func conflictingAttributes(group []PluginObservation) []string {
	conflicts := []string{}
	for _, attribute := range observationAttributes() {
		values := map[string]bool{}
		for _, observation := range group {
			value := strings.ToLower(strings.TrimSpace(attribute.value(observation)))
			if value != "" {
				values[value] = true
			}
		}
		if len(values) > 1 {
			conflicts = append(conflicts, attribute.name)
		}
	}
	return conflicts
}

// observationsConflict reports whether the group carries any disagreeing hard
// attribute. It uses the same pass as conflictDetail so the two cannot disagree.
func observationsConflict(group []PluginObservation) bool {
	return len(conflictingAttributes(group)) > 0
}

// conflictDetail names the attributes that disagree, so a conflicted result is
// actionable rather than just a status.
func conflictDetail(group []PluginObservation) string {
	conflicts := conflictingAttributes(group)
	if len(conflicts) == 0 {
		return "observations share a stable identity but cannot be attributed to one device"
	}
	return "conflicting " + strings.Join(conflicts, ", ") + " for the same stable identity"
}

// observationAttributes lists the contract fields used to corroborate a stable
// identity. They are deliberately protocol-neutral, so any plugin can supply
// them.
func observationAttributes() []struct {
	name  string
	value func(PluginObservation) string
} {
	return []struct {
		name  string
		value func(PluginObservation) string
	}{
		{"vendor", func(observation PluginObservation) string { return observation.Vendor }},
		{"model", func(observation PluginObservation) string { return observation.Model }},
		{"serial", func(observation PluginObservation) string { return observation.Serial }},
	}
}

func observationSignature(observation PluginObservation) string {
	return strings.ToLower(strings.TrimSpace(observation.Vendor)) + "|" +
		strings.ToLower(strings.TrimSpace(observation.Model)) + "|" +
		strings.ToLower(strings.TrimSpace(observation.Serial))
}

func sortPluginObservations(observations []PluginObservation) {
	sort.SliceStable(observations, func(i, j int) bool {
		if observations[i].Plugin != observations[j].Plugin {
			return observations[i].Plugin < observations[j].Plugin
		}
		return observations[i].ObservationID < observations[j].ObservationID
	})
}

func correlationLess(left, right CorrelatedDevice) bool {
	if left.StableID != right.StableID {
		return left.StableID < right.StableID
	}
	if left.Status != right.Status {
		return left.Status < right.Status
	}
	leftFirst := ""
	if len(left.Observations) > 0 {
		leftFirst = left.Observations[0].Plugin + "|" + left.Observations[0].ObservationID
	}
	rightFirst := ""
	if len(right.Observations) > 0 {
		rightFirst = right.Observations[0].Plugin + "|" + right.Observations[0].ObservationID
	}
	return leftFirst < rightFirst
}
