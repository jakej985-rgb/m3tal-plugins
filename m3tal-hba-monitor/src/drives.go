package main

import (
	"math"
	"strconv"
	"strings"
)

// Drive attachment classes. Only a block device whose SCSI host sits on a PCI
// function the adapter registry claims as a storage controller is an HBA drive.
// A motherboard SATA, NVMe, USB or virtio path is kept as raw block evidence but
// is never attributed to an HBA.
const (
	driveAttachmentHBA     = "hba"
	driveAttachmentNonHBA  = "non_hba"
	driveAttachmentNonDisk = "non_disk"
	driveAttachmentUnknown = "unknown"

	attachmentBasisAdapter            = "adapter_pci"
	attachmentBasisHostNotAdapter     = "host_not_an_adapter"
	attachmentBasisHostWithoutPCI     = "host_without_pci"
	attachmentBasisHostUnresolved     = "host_unresolved"
	attachmentBasisHostUncertain      = "host_pci_uncertain"
	attachmentBasisHostPCIUnavailable = "host_pci_identity_unavailable"
	attachmentBasisNotADisk           = "not_a_scsi_disk"
)

// Drive protocol evidence. Protocol is never guessed from a model string: an
// ATA SCSI vendor proves SATA, a valid SAS address proves a SAS fabric path, and
// anything else stays unknown instead of being assumed.
const (
	driveProtocolSAS     = "sas"
	driveProtocolSATA    = "sata"
	driveProtocolUnknown = "unknown"

	driveProtocolBasisSASAddress = "sas_address"
	driveProtocolBasisATAVendor  = "ata_vendor"
	driveProtocolBasisNone       = "no_protocol_evidence"
)

// Health ownership tokens. HBA Monitor owns the SAS/SCSI health domain for every
// drive it discovers; ATA SMART and NVMe telemetry belong to smart-disk and are
// never collected here. Because the plugins are independent, a missing
// smart-disk changes no discovery or topology result.
const (
	healthOwnerHBA           = "m3tal-hba-monitor"
	healthOwnerSmart         = "smart-disk"
	healthOwnerUnknown       = "unknown"
	healthOwnerNotApplicable = "not_applicable"

	// healthProcessSmart is the existing HBA-05 DriveHealth source identity. It
	// stays the process name so this addition does not change the v1 contract;
	// the new HealthOwnership field uses the plugin name smart-disk.
	healthProcessSmart = "m3tal-smart"
)

// wwidSeparators are the punctuation forms udev and the kernel use inside a
// world-wide name (naa.…, eui.…, t10.ATA_…, ata-…).
var wwidSeparators = strings.NewReplacer(".", "", "_", "", "-", "", ":", "")

// DriveEvidence is the attachment and protocol evidence shared by the raw block
// snapshot and the normalized drive record. Embedding it keeps both contracts on
// the same field names and JSON tags, so a consumer can compare them directly.
type DriveEvidence struct {
	Attachment      string `json:"attachment"`
	AttachmentBasis string `json:"attachment_basis,omitempty"`
	Protocol        string `json:"protocol"`
	ProtocolBasis   string `json:"protocol_basis,omitempty"`
}

// classifyBlockDevices joins block devices to their attachment evidence after
// adapters are identified. It runs once per pass and never rescans the PCI or
// host slices.
func (p *discoveryPass) classifyBlockDevices(adapters []Adapter) {
	adapterPCI := make(map[string]bool, len(adapters))
	for _, adapter := range adapters {
		adapterPCI[adapter.PCIAddress] = true
	}
	hosts := make(map[string]SCSIHost, len(p.hosts))
	for _, host := range p.hosts {
		hosts[host.Name] = host
	}
	pciByAddress := make(map[string]PCIDevice, len(p.pci))
	for _, device := range p.pci {
		pciByAddress[device.Address] = device
	}
	sasEvidence := p.sasEvidenceBySCSI()

	tally := driveAttachmentTally{}
	for index := range p.devices {
		device := &p.devices[index]
		applyDriveAttachment(device, hosts, adapterPCI, pciByAddress)
		if device.Attachment == driveAttachmentUnknown {
			p.attachmentUncertain = true
		}
		applyDriveSASEvidence(device, sasEvidence, p.note)
		classifyDriveProtocol(device)
		device.Identity, device.IdentityBasis = blockDisplayIdentity(*device)
		tally.add(*device)
	}
	if tally.unknown > 0 {
		p.note(
			"block: %d SCSI block device(s) have uncertain controller attachment and are excluded from HBA drive attribution",
			tally.unknown,
		)
	}
	if tally.nonDisk > 0 {
		p.note(
			"block: %d SCSI block device(s) are not direct-access disks and are excluded from drive attribution",
			tally.nonDisk,
		)
	}
	if tally.nonHBA > 0 {
		p.note(
			"block: %d SCSI block device(s) are not on a monitored HBA and are excluded from HBA drive attribution",
			tally.nonHBA,
		)
	}
}

// applyDriveAttachment requires both a resolved SCSI host and an adapter entry
// for the host's PCI function. That is topology evidence; a kernel name or a
// matching drive model would not be.
func applyDriveAttachment(
	device *BlockDevice,
	hosts map[string]SCSIHost,
	adapterPCI map[string]bool,
	pciByAddress map[string]PCIDevice,
) {
	if !isSCSIDiskDevice(device) {
		device.Attachment, device.AttachmentBasis = driveAttachmentNonDisk, attachmentBasisNotADisk
		return
	}
	host, known := hosts[device.HostName]
	switch {
	case !known:
		device.Attachment, device.AttachmentBasis = driveAttachmentUnknown, attachmentBasisHostUnresolved
	case host.PCIUncertain:
		device.Attachment, device.AttachmentBasis = driveAttachmentUnknown, attachmentBasisHostUncertain
	case !host.PCIKnown || host.PCIAddress == "":
		device.Attachment, device.AttachmentBasis = driveAttachmentNonHBA, attachmentBasisHostWithoutPCI
	case adapterPCI[host.PCIAddress]:
		device.Attachment, device.AttachmentBasis = driveAttachmentHBA, attachmentBasisAdapter
	default:
		// The host's PCI function is present but no adapter claimed it. Only a
		// readable identity that rules out a monitored controller proves this is
		// a non-HBA path; unreadable or malformed vendor/class evidence leaves
		// attachment unknown so lifecycle removal stays suppressed.
		pci, found := pciByAddress[host.PCIAddress]
		if !found || !pciIdentityProvesNonHBA(pci) {
			device.Attachment, device.AttachmentBasis = driveAttachmentUnknown, attachmentBasisHostPCIUnavailable
			return
		}
		device.Attachment, device.AttachmentBasis = driveAttachmentNonHBA, attachmentBasisHostNotAdapter
	}
}

// pciIdentityProvesNonHBA reports whether a PCI function's readable identity
// proves it cannot be a controller this plugin tracks. A readable non-storage
// class proves a non-HBA path regardless of vendor, and a readable non-LSI
// vendor proves it for any class. Class or vendor evidence that is unavailable
// leaves the answer open, so a possible adapter stays uncertain.
func pciIdentityProvesNonHBA(device PCIDevice) bool {
	if device.Class.Available() && !monitoredStorageClass(device.Class) {
		return true
	}
	if !device.Vendor.Available() {
		return false
	}
	return device.Vendor.Value != lsiVendorID
}

// isSCSIDiskDevice keeps optical, tape and other SCSI block devices out of drive
// attribution. The type attribute wins when readable; the sd kernel name is a
// safe fallback because only the SCSI disk driver exposes it. A missing type on
// an sd device is treated as a disk rather than losing a real drive.
func isSCSIDiskDevice(device *BlockDevice) bool {
	if device.DeviceType.Available() {
		return strings.TrimSpace(device.DeviceType.Value) == "0"
	}
	return isSCSIDiskName(device.KernelName)
}

// splitSCSIName separates an sd kernel name into its disk-letter prefix and any
// partition suffix: sdaa12 becomes (sdaa, 12). Non-sd names report ok false.
func splitSCSIName(kernelName string) (letters, suffix string, ok bool) {
	body, ok := strings.CutPrefix(kernelName, "sd")
	if !ok {
		return "", "", false
	}
	index := 0
	for index < len(body) && body[index] >= 'a' && body[index] <= 'z' {
		index++
	}
	return body[:index], body[index:], true
}

// isSCSIDiskName reports whether a kernel name is a whole SCSI disk (sda,
// sdaa). The block class also lists partitions (sda1); those are not drives and
// have no SCSI device link, so digits must not be accepted here.
func isSCSIDiskName(kernelName string) bool {
	letters, suffix, ok := splitSCSIName(kernelName)
	return ok && letters != "" && suffix == ""
}

// isSCSIPartitionName reports whether a kernel name is a partition of an SCSI
// disk (sda1, sdaa12). Partitions appear in the block class but have no device
// link and must be skipped without marking attachment uncertain.
func isSCSIPartitionName(kernelName string) bool {
	letters, suffix, ok := splitSCSIName(kernelName)
	if !ok || letters == "" || suffix == "" {
		return false
	}
	for _, char := range suffix {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

// isHBADrive is the single attachment test used by the model, table, metrics and
// lifecycle tracker, so their drive sets cannot drift.
func isHBADrive(device BlockDevice) bool {
	return device.Attachment == driveAttachmentHBA
}

// driveAttachmentTally counts the excluded attachment classes without repeating
// the switch in every consumer of the raw block snapshot.
type driveAttachmentTally struct {
	nonHBA  int
	nonDisk int
	unknown int
}

func (t *driveAttachmentTally) add(device BlockDevice) {
	switch device.Attachment {
	case driveAttachmentNonHBA:
		t.nonHBA++
	case driveAttachmentNonDisk:
		t.nonDisk++
	case driveAttachmentUnknown:
		t.unknown++
	}
}

// sasEvidenceBySCSI indexes the SAS end devices scanned in the same pass by every
// SCSI path they reported. A multipath device keeps all of its paths.
func (p *discoveryPass) sasEvidenceBySCSI() map[string][]SASDeviceEvidence {
	evidence := map[string][]SASDeviceEvidence{}
	for _, device := range p.topology.Devices {
		addresses := device.SCSIAddresses
		if len(addresses) == 0 && device.SCSIAddress != "" {
			addresses = []string{device.SCSIAddress}
		}
		for _, address := range addresses {
			evidence[address] = append(evidence[address], device)
		}
	}
	return evidence
}

// applyDriveSASEvidence accepts a SAS address only when every end device that
// claims the SCSI path agrees on one usable address. Disagreement or unreadable
// evidence leaves the address unavailable instead of picking a path.
func applyDriveSASEvidence(
	device *BlockDevice,
	evidence map[string][]SASDeviceEvidence,
	note noteFunc,
) {
	candidates := evidence[device.SCSIAddress]
	if len(candidates) == 0 {
		return
	}
	addresses := map[string]bool{}
	for _, candidate := range candidates {
		if !candidate.SASAddress.Available() || candidate.SASAddress.Value == "" {
			note(
				"block/%s: SAS evidence for SCSI address %s has no usable SAS address",
				device.KernelName, device.SCSIAddress,
			)
			return
		}
		addresses[strings.ToLower(candidate.SASAddress.Value)] = true
	}
	if len(addresses) != 1 {
		note(
			"block/%s: %d SAS addresses claim SCSI address %s; the association is left unresolved",
			device.KernelName, len(addresses), device.SCSIAddress,
		)
		return
	}
	for address := range addresses {
		device.SASAddress = Field{Value: address, State: stateOK}
	}
}

// classifyDriveProtocol derives the protocol from explicit evidence only.
func classifyDriveProtocol(device *BlockDevice) {
	if isATADriveVendor(device.Vendor) {
		device.Protocol, device.ProtocolBasis = driveProtocolSATA, driveProtocolBasisATAVendor
		return
	}
	if device.SASAddress.Available() && device.SASAddress.Value != "" {
		device.Protocol, device.ProtocolBasis = driveProtocolSAS, driveProtocolBasisSASAddress
		return
	}
	device.Protocol, device.ProtocolBasis = driveProtocolUnknown, driveProtocolBasisNone
}

// isATADriveVendor recognises libata's SCSI vendor string, which the kernel sets
// to "ATA" for a SATA device. Nothing else is treated as ATA evidence.
func isATADriveVendor(vendor Field) bool {
	return vendor.Available() && strings.EqualFold(strings.TrimSpace(vendor.Value), "ATA")
}

// blockDisplayIdentity is the discovery snapshot's display identity. It prefers
// the WWID, then a joined SAS address, and only then the SCSI address; the
// normalized model adds the serial fallback on top of the same stable evidence.
func blockDisplayIdentity(device BlockDevice) (identity, basis string) {
	if device.WWID.Available() && device.WWID.Value != "" {
		return strings.ToLower(device.WWID.Value), "wwid"
	}
	if device.SASAddress.Available() && device.SASAddress.Value != "" {
		return strings.ToLower(device.SASAddress.Value), "sas_address"
	}
	return device.SCSIAddress, "scsi_address"
}

// Drive identifier kinds. They share placeholder handling but validate their
// bodies differently: a WWN has a structured form, a serial is free text.
type identifierKind int

const (
	identifierWWID identifierKind = iota
	identifierSerial
)

// normalizeWWN validates a kernel world-wide name without inventing one. The
// 0x-prefixed form is exactly 16 hex digits; the udev forms (naa., eui., t10.,
// ata-) are accepted with their separators removed. Placeholders and all-zero
// values are missing evidence, not identifiers.
func normalizeWWN(field Field) Field {
	return normalizeDriveIdentifier(field, identifierWWID)
}

// normalizeDriveSerial rejects the placeholder serials some bridges report. A
// missing serial is unresolved evidence, never an empty stable identity.
func normalizeDriveSerial(field Field) Field {
	return normalizeDriveIdentifier(field, identifierSerial)
}

func normalizeDriveIdentifier(field Field, kind identifierKind) Field {
	value, readable := identifierValue(field)
	if !readable {
		return field
	}
	lower := strings.ToLower(value)
	if value == "" || driveIdentifierPlaceholder(lower) {
		return Field{State: stateMissing}
	}
	if kind == identifierSerial {
		if allZeroDigits(value) {
			return Field{State: stateMissing}
		}
		return Field{Value: value, State: stateOK}
	}
	if digits, prefixed := strings.CutPrefix(lower, "0x"); prefixed {
		if !hexValue(digits, 16) {
			return Field{State: stateMalformed}
		}
		return wwidHexField(digits)
	}
	if body, prefixed := strings.CutPrefix(lower, "naa."); prefixed {
		return wwidHexField(body)
	}
	if body, prefixed := strings.CutPrefix(lower, "eui."); prefixed {
		return wwidHexField(body)
	}
	if body, prefixed := strings.CutPrefix(lower, "t10."); prefixed {
		body = strings.TrimPrefix(wwidSeparators.Replace(body), "ata")
		return wwidTextField(body)
	}
	if body, prefixed := strings.CutPrefix(lower, "ata-"); prefixed {
		return wwidTextField(body)
	}
	return wwidTextField(lower)
}

// wwidHexField accepts a hexadecimal identifier body and returns one canonical
// form, so 0x, naa. and eui. spellings of the same WWN cannot become different
// stable identities when the kernel exposes a different attribute.
func wwidHexField(body string) Field {
	body = wwidSeparators.Replace(strings.ToLower(body))
	if !hexValue(body, len(body)) {
		return Field{State: stateMalformed}
	}
	return wwidField(body)
}

// wwidTextField canonicalizes a textual (typically ATA) identifier body. The
// t10.ATA_ and ata- forms both reduce to the same lowercase body.
func wwidTextField(body string) Field {
	return wwidField(wwidSeparators.Replace(strings.ToLower(body)))
}

// wwidField grades the identifier body after its form has been recognized. A
// zero or empty body is missing evidence; a short body is malformed rather than
// accepted as a stable identifier.
func wwidField(body string) Field {
	if body == "" || allZeroDigits(body) {
		return Field{State: stateMissing}
	}
	if len(body) < 8 {
		return Field{State: stateMalformed}
	}
	return Field{Value: body, State: stateOK}
}

// identifierValue trims a readable identifier. A field that could not be read
// keeps its original state and is never normalized into an empty identity.
func identifierValue(field Field) (string, bool) {
	if !field.Available() {
		return "", false
	}
	return strings.TrimSpace(field.Value), true
}

func driveIdentifierPlaceholder(value string) bool {
	switch value {
	case "unknown", "none", "n/a", "na":
		return true
	default:
		return false
	}
}

func allZeroDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, char := range value {
		if char != '0' {
			return false
		}
	}
	return true
}

// capacityBytes turns the kernel's 512-byte sector count into bytes. A present
// zero is a real zero-capacity device; an unreadable or overflowing value is not.
func capacityBytes(field Field) (uint64, bool) {
	if !field.Available() {
		return 0, false
	}
	sectors, err := strconv.ParseUint(strings.TrimSpace(field.Value), 10, 64)
	if err != nil || sectors > math.MaxInt64/512 {
		return 0, false
	}
	return sectors * 512, true
}

// capacityMeasurement maps the sector count onto the normalized model without
// collapsing missing evidence into zero bytes.
func capacityMeasurement(field Field, source, observedAt string) Measurement {
	if bytes, ok := capacityBytes(field); ok {
		return newNumber(float64(bytes), "bytes", source, observedAt)
	}
	if !field.Available() {
		return measurementFromField(field, source, observedAt)
	}
	return unavailableMeasurement(
		AvailabilityMalformed, source, observedAt,
		"unparsable sector count "+strconv.Quote(field.Value),
	)
}

// healthOwnershipFor states who owns each protocol health domain for a drive.
// SAS/SCSI is always this plugin's, SATA ATA SMART is smart-disk's, and an
// unresolved protocol is not evidence for either owner.
func healthOwnershipFor(protocol string) HealthOwnership {
	ownership := HealthOwnership{
		SASSCSI:  healthOwnerHBA,
		ATASMART: healthOwnerNotApplicable,
		NVMe:     healthOwnerNotApplicable,
	}
	switch protocol {
	case driveProtocolSATA:
		ownership.ATASMART = healthOwnerSmart
	case driveProtocolUnknown:
		ownership.ATASMART = healthOwnerUnknown
	}
	return ownership
}
