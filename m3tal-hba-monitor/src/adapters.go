package main

import (
	"sort"
	"strconv"
	"strings"
)

// Adapter families this plugin can identify. Anything else stays discoverable
// as unsupported instead of being dropped or guessed at.
const (
	familySAS2008 = "SAS2008"
	familySAS2308 = "SAS2308"
	familySAS3008 = "SAS3008"
	familyUnknown = "unknown"
	modelUnknown  = "unknown"

	lsiVendorID = "1000"
)

// adapterClassPrefixes are the PCI class codes that can carry a storage
// controller: SCSI, RAID, and RAID with a SCSI front end.
var adapterClassPrefixes = []string{"0100", "0104", "0107"}

// adapterSpec is one registry entry. An entry without a subsystem key is the
// family-level fallback for that device; an entry with one identifies a board.
type adapterSpec struct {
	device          string
	subsystemVendor string
	subsystemDevice string
	family          string
	model           string
}

// adapterRegistry lists the three families the issue names, plus the
// LSI-branded subsystems that can be confirmed from PCI identity alone. Later
// SAS3/SAS4/MegaRAID support is added by appending entries, not by changing the
// resolver. Subsystem keys are only meaningful together with the device id:
// 1000:3020 ships on both the SAS2008 9211-8i and the SAS2308 9207-8i.
var adapterRegistry = []adapterSpec{
	{device: "0072", subsystemVendor: lsiVendorID, subsystemDevice: "3020", family: familySAS2008, model: "9211-8i"},
	{device: "0086", subsystemVendor: lsiVendorID, subsystemDevice: "3020", family: familySAS2308, model: "9207-8i"},
	{device: "0097", subsystemVendor: lsiVendorID, subsystemDevice: "30e0", family: familySAS3008, model: "9300-8i"},
	{device: "0072", family: familySAS2008, model: modelUnknown},
	{device: "0086", family: familySAS2308, model: modelUnknown},
	{device: "0087", family: familySAS2308, model: modelUnknown},
	{device: "0097", family: familySAS3008, model: modelUnknown},
}

// Adapter is one storage controller's normalized identity. Family and model come
// from PCI identity only; product and board strings are recorded as evidence and
// never select a family.
type Adapter struct {
	PCIAddress      string   `json:"pci_address"`
	Vendor          string   `json:"vendor_id"`
	Device          string   `json:"device_id"`
	SubsystemVendor string   `json:"subsystem_vendor,omitempty"`
	SubsystemDevice string   `json:"subsystem_device,omitempty"`
	Revision        Field    `json:"revision"`
	Driver          Field    `json:"driver"`
	Family          string   `json:"family"`
	Model           string   `json:"model"`
	Supported       bool     `json:"supported"`
	Product         Field    `json:"product"`
	BoardName       Field    `json:"board_name"`
	SASAddress      Field    `json:"sas_address"`
	Firmware        Field    `json:"firmware"`
	PHYs            Field    `json:"phys"`
	Hosts           []string `json:"hosts"`
	PCIe            PCIeInfo `json:"pcie"`
}

// noteFunc records identification evidence. Discovery supplies its diagnostics
// sink; tests collect the same notes.
type noteFunc func(format string, args ...interface{})

// identifyAdapters joins PCI functions with the hosts that sit on them. It does
// no I/O: for a given snapshot the registry is deterministic, because entries are
// evaluated by specificity and the result is sorted by PCI address.
func identifyAdapters(pci []PCIDevice, hosts []SCSIHost, note noteFunc) []Adapter {
	if note == nil {
		note = func(string, ...interface{}) {}
	}
	hostsByPCI := map[string][]SCSIHost{}
	for _, host := range hosts {
		if host.PCIKnown {
			hostsByPCI[host.PCIAddress] = append(hostsByPCI[host.PCIAddress], host)
		}
	}

	adapters := []Adapter{}
	for _, device := range pci {
		if !isAdapterCandidate(device) {
			continue
		}
		// A controller with no host still renders every evidence column as
		// unavailable rather than as an empty state.
		adapter := Adapter{
			PCIAddress: device.Address,
			Vendor:     device.Vendor.Value,
			Device:     device.Device.Value,
			Revision:   device.Revision,
			Driver:     device.Driver,
			Hosts:      []string{},
			Product:    Field{State: stateMissing},
			BoardName:  Field{State: stateMissing},
			SASAddress: Field{State: stateMissing},
			Firmware:   Field{State: stateMissing},
			PHYs:       Field{State: stateMissing},
		}
		if device.SubsystemVendor.Available() {
			adapter.SubsystemVendor = device.SubsystemVendor.Value
		}
		if device.SubsystemDevice.Available() {
			adapter.SubsystemDevice = device.SubsystemDevice.Value
		}
		adapter.Family, adapter.Model, adapter.Supported = lookupAdapter(
			device.Vendor.Value,
			device.Device.Value,
			adapter.SubsystemVendor,
			adapter.SubsystemDevice,
		)

		attached := append([]SCSIHost{}, hostsByPCI[device.Address]...)
		sort.Slice(attached, func(i, j int) bool { return attached[i].HostID < attached[j].HostID })
		for _, host := range attached {
			adapter.Hosts = append(adapter.Hosts, host.Name)
		}
		if len(attached) > 0 {
			// Signatures are controller-level attributes, so the first host in
			// host-id order speaks for the adapter; per-host values stay in the
			// SCSI host snapshot.
			first := attached[0]
			adapter.Product = first.Product
			adapter.BoardName = first.BoardName
			adapter.SASAddress = first.SASAddress
			adapter.Firmware = first.Firmware
			adapter.PHYs = summarizePHYs(attached)
			// A sum over only the hosts that enumerated PHYs is still useful, but
			// the row must not present a partial count as a complete one.
			if adapter.PHYs.Available() {
				for _, host := range attached {
					if !host.PHYs.Available() {
						note("adapter %s: PHY count covers only the hosts that enumerated host PHYs", device.Address)
						break
					}
				}
			}
			// Only a controller whose PCI identity selected a family can disagree
			// with the firmware string; an unknown device has no family to conflict
			// with, and the registry is the authority either way.
			if implied := familyFromProduct(first.Product); implied != "" && implied != adapter.Family && adapter.Supported {
				note("adapter %s: version_product %q disagrees with PCI family %s",
					device.Address, first.Product.Value, adapter.Family)
			}
		}
		adapters = append(adapters, adapter)
	}

	sort.Slice(adapters, func(i, j int) bool {
		return adapters[i].PCIAddress < adapters[j].PCIAddress
	})
	return adapters
}

// isAdapterCandidate reports whether a PCI function is a storage controller this
// plugin may identify. The scope is LSI/Broadcom only: other vendors stay in the
// PCI snapshot instead of being claimed as unsupported adapters.
func isAdapterCandidate(device PCIDevice) bool {
	return device.Vendor.Available() && device.Vendor.Value == lsiVendorID &&
		monitoredStorageClass(device.Class)
}

// monitoredStorageClass reports whether a readable PCI class is one of the
// storage classes that can carry an adapter this plugin monitors.
func monitoredStorageClass(class Field) bool {
	if !class.Available() {
		return false
	}
	for _, prefix := range adapterClassPrefixes {
		if strings.HasPrefix(class.Value, prefix) {
			return true
		}
	}
	return false
}

// lookupAdapter resolves a PCI identity by specificity: an exact subsystem match
// first, then the device-level family entry. Subsystem IDs are never matched on
// their own, because one LSI subsystem ships on more than one board.
func lookupAdapter(vendor, device, subsystemVendor, subsystemDevice string) (family, model string, supported bool) {
	if vendor != lsiVendorID {
		return familyUnknown, modelUnknown, false
	}
	for _, spec := range adapterRegistry {
		if spec.device != device || spec.subsystemDevice == "" {
			continue
		}
		if spec.subsystemVendor == subsystemVendor && spec.subsystemDevice == subsystemDevice {
			return spec.family, spec.model, true
		}
	}
	for _, spec := range adapterRegistry {
		if spec.device == device && spec.subsystemDevice == "" {
			return spec.family, spec.model, true
		}
	}
	return familyUnknown, modelUnknown, false
}

// familyFromProduct maps the firmware-reported chip name onto a family token.
// The value is firmware-programmed and OEM-editable, so it only corroborates.
func familyFromProduct(field Field) string {
	if !field.Available() {
		return ""
	}
	switch strings.ToUpper(strings.TrimSpace(field.Value)) {
	case "LSISAS2008", "SAS2008":
		return familySAS2008
	case "LSISAS2308", "SAS2308":
		return familySAS2308
	case "LSISAS3008", "SAS3008":
		return familySAS3008
	}
	return ""
}

// summarizePHYs totals the host PHY counts. A controller without a countable SAS
// PHY set reports the state it actually got, never zero.
func summarizePHYs(hosts []SCSIHost) Field {
	total := 0
	known := 0
	fallback := stateMissing
	for _, host := range hosts {
		if host.PHYs.Available() {
			count, err := strconv.Atoi(host.PHYs.Value)
			if err != nil || count < 0 {
				if fallback == stateMissing {
					fallback = stateMalformed
				}
				continue
			}
			total += count
			known++
			continue
		}
		if fallback == stateMissing && host.PHYs.State != "" {
			fallback = host.PHYs.State
		}
	}
	if known == 0 {
		if fallback == "" {
			fallback = stateMissing
		}
		return Field{State: fallback}
	}
	return Field{Value: strconv.Itoa(total), State: stateOK}
}

// normalizeSASAddress accepts the kernel's 0x%016llx form and lowercases it.
// Anything else is malformed rather than silently accepted as an address. The
// all-zero placeholder is not a usable SAS identity.
func normalizeSASAddress(field Field) Field {
	if !field.Available() {
		return field
	}
	digits, found := strings.CutPrefix(strings.ToLower(field.Value), "0x")
	if !found || !hexValue(digits, 16) {
		return Field{State: stateMalformed}
	}
	if digits == strings.Repeat("0", 16) {
		return Field{State: stateMissing}
	}
	return Field{Value: "0x" + digits, State: stateOK}
}

// normalizeFirmware validates the driver's %02d.%02d.%02d.%02d form and treats
// the all-zero placeholder as unavailable, which is how cards without a readable
// firmware version report. %02d is a minimum width, so a component of 100 or
// more is legitimately three digits and must not be rejected.
func normalizeFirmware(field Field) Field {
	if !field.Available() {
		return field
	}
	parts := strings.Split(field.Value, ".")
	if len(parts) != 4 {
		return Field{State: stateMalformed}
	}
	zero := true
	for _, part := range parts {
		if len(part) < 1 || len(part) > 3 || !decimalDigits(part) {
			return Field{State: stateMalformed}
		}
		component, err := strconv.Atoi(part)
		if err != nil || component > 255 {
			return Field{State: stateMalformed}
		}
		if component != 0 {
			zero = false
		}
	}
	if zero {
		return Field{State: stateMissing}
	}
	return field
}

// decimalDigits reports whether value is made of decimal digits only.
func decimalDigits(value string) bool {
	for _, char := range value {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}
