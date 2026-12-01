package main

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Sysfs locations the discovery engine reads. Paths handed to a sysfsReader are
// relative to the sysfs mount, so fixtures and the real tree behave alike.
const (
	pciDevicesDir   = "bus/pci/devices"
	scsiHostsDir    = "class/scsi_host"
	sasPhysDir      = "class/sas_phy"
	blockDevicesDir = "class/block"

	maxDiagnostics = 256
)

// maxEntriesPerSource bounds how many records one source contributes; it is a
// variable so tests can prove the cap is applied.
var maxEntriesPerSource = 2048

// discoveryBudget bounds one whole pass. It is a variable so tests can prove an
// exhausted budget is reported instead of silently hidden.
var discoveryBudget = 2 * time.Second

// Grades reported for a whole pass.
const (
	discoveryOK          = "ok"
	discoveryDegraded    = "degraded"
	discoveryUnavailable = "unavailable"
)

// SourceReport records how one discovery source behaved during a pass. A source
// can fail without taking the rest of the pass with it, so a pass carries one
// report per source.
type SourceReport struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	State      string `json:"state"`
	Detail     string `json:"detail,omitempty"`
	Entries    int    `json:"entries"`
	DurationMS int64  `json:"duration_ms"`
}

// PCIDevice is one PCI function exactly as sysfs reports it. Unreadable
// attributes keep their state instead of collapsing to an empty string.
type PCIDevice struct {
	Address         string `json:"address"`
	Vendor          Field  `json:"vendor"`
	Device          Field  `json:"device"`
	SubsystemVendor Field  `json:"subsystem_vendor"`
	SubsystemDevice Field  `json:"subsystem_device"`
	Class           Field  `json:"class"`
	Revision        Field  `json:"revision"`
	Driver          Field  `json:"driver"`
}

// SCSIHost is one SCSI/SAS host adapter and the PCI device it sits on. The
// product, board, SAS address and firmware attributes are driver-reported
// evidence; PHYs is the number of host PHYs the SAS transport class exposes.
type SCSIHost struct {
	Name         string `json:"name"`
	HostID       int    `json:"host_id"`
	Driver       Field  `json:"driver"`
	UniqueID     Field  `json:"unique_id"`
	Product      Field  `json:"product"`
	BoardName    Field  `json:"board_name"`
	SASAddress   Field  `json:"sas_address"`
	Firmware     Field  `json:"firmware"`
	PHYs         Field  `json:"phys"`
	PCIAddress   string `json:"pci_address,omitempty"`
	PCIKnown     bool   `json:"pci_known"`
	PCIUncertain bool   `json:"pci_uncertain,omitempty"`
}

// BlockDevice is one block device reached through a SCSI host. Identity is the
// WWID when the kernel exposes one, a joined SAS address when topology supplies
// one, and the SCSI address otherwise. KernelName is recorded for operators but
// is never an identity: /dev/sdX names move across boots and hotplug events.
// Attachment records whether the SCSI host is on a monitored HBA; every
// SCSI-attached block device stays in the snapshot, but only HBA drives reach
// the normalized drive observations.
type BlockDevice struct {
	Identity      string `json:"identity"`
	IdentityBasis string `json:"identity_basis"`
	KernelName    string `json:"kernel_name"`
	Dev           Field  `json:"dev"`
	Size          Field  `json:"size"`
	SCSIAddress   string `json:"scsi_address"`
	DeviceType    Field  `json:"device_type,omitempty"`
	HostName      string `json:"host"`
	PCIAddress    string `json:"pci_address,omitempty"`
	DriveEvidence
	WWID               Field  `json:"wwid"`
	WWIDSource         string `json:"wwid_source,omitempty"`
	SASAddress         Field  `json:"sas_address,omitempty"`
	Vendor             Field  `json:"vendor"`
	Model              Field  `json:"model"`
	Revision           Field  `json:"revision"`
	Serial             Field  `json:"serial"`
	FirstSeen          string `json:"first_seen,omitempty"`
	LastSeen           string `json:"last_seen,omitempty"`
	PathChanged        bool   `json:"path_changed,omitempty"`
	PreviousKernelName string `json:"previous_kernel_name,omitempty"`
	Rediscovered       bool   `json:"rediscovered,omitempty"`
}

// DiscoveryResult is one bounded, read-only pass over sysfs.
type DiscoveryResult struct {
	Platform   string           `json:"platform"`
	Timestamp  string           `json:"timestamp"`
	DurationMS int64            `json:"duration_ms"`
	Status     string           `json:"status"`
	Sources    []SourceReport   `json:"sources"`
	PCI        []PCIDevice      `json:"pci"`
	SCSIHosts  []SCSIHost       `json:"scsi_hosts"`
	Adapters   []Adapter        `json:"adapters"`
	Devices    []BlockDevice    `json:"block_devices"`
	Topology   TopologyEvidence `json:"topology"`
	// AttachmentUncertain records that at least one SCSI host could not prove
	// its PCI link is absent (as opposed to unreadable or missing from the PCI
	// snapshot). Drive lifecycle conclusions are suppressed for such a pass.
	AttachmentUncertain bool `json:"attachment_uncertain,omitempty"`
	// DriveChanges records process-local lifecycle transitions for HBA drives:
	// appearance, disappearance, rediscovery and a Linux path change under the
	// same stable identity.
	DriveChanges []DriveChange `json:"drive_changes,omitempty"`
	Diagnostics  []string      `json:"diagnostics,omitempty"`
}

// discoveryPass carries what one pass accumulates, so each source can add
// records and evidence without long argument lists. The two maps are the
// relationship tables built while scanning, so linking a host to its PCI
// function and a device to its host never rescans a slice.
type discoveryPass struct {
	reader   sysfsReader
	deadline time.Time
	sources  []SourceReport
	pci      []PCIDevice
	hosts    []SCSIHost
	devices  []BlockDevice
	topology TopologyEvidence
	// topologyTruncated is set when joining or enclosure detail work stops at
	// the pass deadline or entry cap; it suppresses removal conclusions.
	topologyTruncated bool
	// attachmentUncertain is set when a host's PCI link cannot be read or a
	// host points at a PCI function missing from the PCI snapshot. Such a pass
	// must not conclude that a drive disappeared.
	attachmentUncertain bool
	notes               []string
	pciSeen             map[string]bool
	hostPCI             map[string]string
	phys                map[int]int
}

// discoverHardware runs one pass: PCI functions, SCSI hosts, their SAS PHYs, and
// then the block devices behind those hosts. It never writes and never shells
// out, and it returns whatever the individual sources managed to read.
func discoverHardware(reader sysfsReader, now time.Time, platform string) DiscoveryResult {
	started := time.Now()
	if platform != "linux" {
		return DiscoveryResult{
			Platform:   platform,
			Timestamp:  now.UTC().Format(time.RFC3339),
			Status:     discoveryUnavailable,
			Sources:    unsupportedSources(),
			PCI:        []PCIDevice{},
			SCSIHosts:  []SCSIHost{},
			Adapters:   []Adapter{},
			Devices:    []BlockDevice{},
			Topology:   emptyTopologyEvidence(),
			DurationMS: time.Since(started).Milliseconds(),
		}
	}

	pass := &discoveryPass{
		reader:   reader,
		deadline: started.Add(discoveryBudget),
		pci:      []PCIDevice{},
		hosts:    []SCSIHost{},
		devices:  []BlockDevice{},
		topology: emptyTopologyEvidence(),
		pciSeen:  map[string]bool{},
		hostPCI:  map[string]string{},
		phys:     map[int]int{},
	}
	pass.sources = append(pass.sources, pass.scan("pci", pciDevicesDir, pass.visitPCI))
	pass.sources = append(pass.sources, pass.scan("scsi_host", scsiHostsDir, pass.visitHost))
	physReport := pass.scan("sas_phy", sasPhysDir, pass.visitPHY)
	pass.sources = append(pass.sources, physReport)
	pass.sources = append(pass.sources, pass.scan("sas_port", sasPortsDir, pass.visitSASPort))
	pass.sources = append(pass.sources, pass.scan("sas_device", sasDevicesDir, pass.visitSASDevice))
	pass.sources = append(pass.sources, pass.scan("sas_expander", sasExpandersDir, pass.visitSASExpander))
	pass.sources = append(pass.sources, pass.scan("enclosure", sasEnclosuresDir, pass.visitEnclosure))
	pass.sources = append(pass.sources, pass.scan("block", blockDevicesDir, pass.visitBlock))
	pass.attachPHYCounts(physReport)
	pass.buildTopology()
	pass.topology.Complete = topologySourceUsable(pass.sources) && !pass.topologyTruncated

	sort.Slice(pass.hosts, func(i, j int) bool { return pass.hosts[i].HostID < pass.hosts[j].HostID })
	sort.Slice(pass.devices, func(i, j int) bool { return pass.devices[i].Identity < pass.devices[j].Identity })

	// Identify before the result literal is built: identification appends its
	// conflict notes to the pass, and diagnostics must include them.
	adapters := identifyAdapters(pass.pci, pass.hosts, pass.note)
	pass.capturePCIe(adapters)
	// Attachment and SAS protocol evidence depend on both the adapter set and
	// the topology join, so they are resolved once those exist.
	pass.classifyBlockDevices(adapters)
	status := discoveryStatus(pass.sources)
	if pass.attachmentUncertain && status == discoveryOK {
		status = discoveryDegraded
	}
	result := DiscoveryResult{
		Platform:            platform,
		Timestamp:           now.UTC().Format(time.RFC3339),
		Status:              status,
		Sources:             pass.sources,
		PCI:                 pass.pci,
		SCSIHosts:           pass.hosts,
		Adapters:            adapters,
		Devices:             pass.devices,
		Topology:            pass.topology,
		AttachmentUncertain: pass.attachmentUncertain,
		Diagnostics:         pass.notes,
	}
	result.DurationMS = time.Since(started).Milliseconds()
	return result
}

// scan lists one source directory in a stable order and visits each entry until
// the visitor stops or the pass budget runs out.
func (p *discoveryPass) scan(name, dir string, visit func(string) bool) SourceReport {
	report := SourceReport{Name: name, Path: "/sys/" + dir, State: stateOK}
	started := time.Now()
	if time.Now().After(p.deadline) {
		report.State = stateTruncated
		report.Detail = "discovery time budget exhausted before the source could be read"
		return report
	}
	names, err := p.reader.ReadDirNames(dir)
	if err != nil {
		report.State = stateForError(err)
		report.Detail = err.Error()
		report.DurationMS = time.Since(started).Milliseconds()
		return report
	}
	sort.Strings(names)
	for _, entry := range names {
		if time.Now().After(p.deadline) {
			report.State = stateTruncated
			report.Detail = "discovery time budget exhausted"
			break
		}
		if report.Entries >= maxEntriesPerSource {
			report.State = stateTruncated
			report.Detail = fmt.Sprintf("entry cap of %d reached", maxEntriesPerSource)
			break
		}
		if visit(entry) {
			report.Entries++
		}
	}
	report.DurationMS = time.Since(started).Milliseconds()
	return report
}

// note records bounded, operator-facing evidence about what discovery skipped.
func (p *discoveryPass) note(format string, args ...interface{}) {
	if len(p.notes) >= maxDiagnostics {
		return
	}
	p.notes = append(p.notes, fmt.Sprintf(format, args...))
}

// readPCIHex reads and canonicalizes one PCI identity attribute. The kernel
// prints these values with a "0x" prefix ("0x8086", "0x010700"); handlers and
// fixtures sometimes omit it, so the prefix is optional and the stored value is
// bare lowercase hex. Without this normalization every real controller would
// read as malformed and never reach the adapter registry.
func readPCIHex(reader sysfsReader, name string, digits int) Field {
	field := readField(reader, name, nil)
	if !field.Available() {
		return field
	}
	value := strings.TrimPrefix(strings.ToLower(field.Value), "0x")
	if !hexValue(value, digits) {
		return Field{State: stateMalformed}
	}
	return Field{Value: value, State: stateOK}
}

// visitPCI records one PCI function.
func (p *discoveryPass) visitPCI(address string) bool {
	if !isPCIAddress(address) {
		p.note("pci: skipping %q: not a PCI address", address)
		return false
	}
	base := pciDevicesDir + "/" + address
	p.pci = append(p.pci, PCIDevice{
		Address:         address,
		Vendor:          readPCIHex(p.reader, base+"/vendor", 4),
		Device:          readPCIHex(p.reader, base+"/device", 4),
		SubsystemVendor: readPCIHex(p.reader, base+"/subsystem_vendor", 4),
		SubsystemDevice: readPCIHex(p.reader, base+"/subsystem_device", 4),
		Class:           readPCIHex(p.reader, base+"/class", 6),
		Revision:        readPCIHex(p.reader, base+"/revision", 2),
		Driver:          readDriver(p.reader, base),
	})
	p.pciSeen[address] = true
	return true
}

// hostPCIState records how a host's resolved sysfs parent relates to the PCI
// snapshot.
type hostPCIState int

const (
	hostPCINone hostPCIState = iota
	hostPCIKnown
	hostPCIMissing
)

// hostPCIAddress walks from a host's resolved parent toward the sysfs root to
// find the PCI function it sits on. A SCSI host can hang directly off the PCI
// function (mpt3sas) or off a transport port or ATA link below it (libata), so
// the immediate parent's basename is not enough. The nearest PCI-looking
// ancestor wins; one absent from the snapshot leaves attachment uncertain,
// while a host with no PCI ancestor at all (iSCSI, loopback) is not an HBA.
func (p *discoveryPass) hostPCIAddress(target string) (string, hostPCIState) {
	current := path.Clean(target)
	for {
		if base := path.Base(current); isPCIAddress(base) {
			if p.pciSeen[base] {
				return base, hostPCIKnown
			}
			return base, hostPCIMissing
		}
		parent := path.Dir(current)
		if parent == current {
			return "", hostPCINone
		}
		current = parent
	}
}

// visitHost records one SCSI host and links it to its PCI device when the host
// sits on one.
func (p *discoveryPass) visitHost(name string) bool {
	hostID, ok := hostIDOf(name)
	if !ok {
		p.note("scsi_host: skipping %q: not a host name", name)
		return false
	}
	base := scsiHostsDir + "/" + name
	host := SCSIHost{
		Name:       name,
		HostID:     hostID,
		Driver:     readField(p.reader, base+"/proc_name", nil),
		UniqueID:   readField(p.reader, base+"/unique_id", nil),
		Product:    readField(p.reader, base+"/version_product", nil),
		BoardName:  readField(p.reader, base+"/board_name", nil),
		SASAddress: normalizeSASAddress(readField(p.reader, base+"/host_sas_address", nil)),
		Firmware:   normalizeFirmware(readField(p.reader, base+"/version_fw", nil)),
	}
	target, err := p.reader.Resolve(base + "/device")
	switch {
	case err == nil:
		address, state := p.hostPCIAddress(target)
		switch state {
		case hostPCIKnown:
			host.PCIAddress = address
			host.PCIKnown = true
		case hostPCIMissing:
			host.PCIUncertain = true
			p.attachmentUncertain = true
			p.note(
				"scsi_host/%s: PCI function %s is missing from the PCI snapshot; attachment is uncertain",
				name, address,
			)
		}
	case errors.Is(err, fs.ErrNotExist):
		// A host without a PCI link (iSCSI, loopback) is genuinely not an HBA.
	default:
		host.PCIUncertain = true
		p.attachmentUncertain = true
		p.note("scsi_host/%s: PCI link unreadable (%s); attachment is uncertain", name, stateForError(err))
	}
	p.hosts = append(p.hosts, host)
	p.hostPCI[name] = host.PCIAddress
	return true
}

// attachPHYCounts records how many host PHYs each host reported. A host with no
// counted PHY keeps the state of the sas_phy enumeration, so a permission
// failure is never mistaken for a controller without PHYs.
func (p *discoveryPass) attachPHYCounts(report SourceReport) {
	fallback := report.State
	if fallback == stateOK || fallback == stateTruncated {
		fallback = stateMissing
	}
	if report.State == stateTruncated {
		p.note("sas_phy: PHY counts may be incomplete")
	}
	for index := range p.hosts {
		if count, ok := p.phys[p.hosts[index].HostID]; ok {
			p.hosts[index].PHYs = Field{Value: strconv.Itoa(count), State: stateOK}
			continue
		}
		p.hosts[index].PHYs = Field{State: fallback}
	}
}

// visitBlock records one block device that is reached through a SCSI host. Host
// and PCI links come from the SCSI address and the host table, never from the
// kernel device name.
func (p *discoveryPass) visitBlock(kernelName string) bool {
	// The block class lists partitions beside their whole disks. A partition
	// has no SCSI device link, is not an independent drive, and must neither
	// mark the pass uncertain nor add diagnostic noise.
	if isSCSIPartitionName(kernelName) {
		return false
	}
	scsiDir, err := p.reader.Resolve(blockDevicesDir + "/" + kernelName + "/device")
	if err != nil {
		if isSCSIDiskName(kernelName) {
			p.attachmentUncertain = true
		}
		p.note("block/%s: no SCSI device link (%s), not HBA-attached", kernelName, stateForError(err))
		return false
	}
	scsiAddress := path.Base(scsiDir)
	hostName, ok := hostNameOf(scsiAddress)
	if !ok {
		if isSCSIDiskName(kernelName) {
			p.attachmentUncertain = true
		}
		p.note("block/%s: unparseable SCSI address %q", kernelName, scsiAddress)
		return false
	}
	wwid, wwidSource := readBlockWWID(p.reader, kernelName)
	device := BlockDevice{
		KernelName:  kernelName,
		SCSIAddress: scsiAddress,
		DeviceType:  readField(p.reader, scsiDir+"/type", nil),
		HostName:    hostName,
		PCIAddress:  p.hostPCI[hostName],
		Dev:         readField(p.reader, blockDevicesDir+"/"+kernelName+"/dev", nil),
		Size:        readIntegerField(p.reader, blockDevicesDir+"/"+kernelName+"/size"),
		Vendor:      readField(p.reader, scsiDir+"/vendor", nil),
		Model:       readField(p.reader, scsiDir+"/model", nil),
		Revision:    readField(p.reader, scsiDir+"/rev", nil),
		Serial:      normalizeDriveSerial(readField(p.reader, scsiDir+"/serial", nil)),
		WWID:        normalizeWWN(wwid),
		WWIDSource:  wwidSource,
		SASAddress:  Field{State: stateMissing},
	}
	device.Identity, device.IdentityBasis = blockDisplayIdentity(device)
	p.devices = append(p.devices, device)
	return true
}

// readDriver resolves the driver symlink and keeps only the driver name.
func readDriver(reader sysfsReader, base string) Field {
	target, err := reader.Resolve(base + "/driver")
	if err != nil {
		return Field{State: stateForError(err)}
	}
	return Field{Value: path.Base(target), State: stateOK}
}

// readBlockWWID reads the device WWID, preferring the block-level attribute and
// falling back to the one on the SCSI device. It also returns the attribute it
// actually read, so the normalized measurement does not claim the wrong source.
func readBlockWWID(reader sysfsReader, kernelName string) (Field, string) {
	primary := blockDevicesDir + "/" + kernelName + "/wwid"
	wwid := readField(reader, primary, nil)
	if wwid.Available() {
		return wwid, "sysfs:/sys/" + primary
	}
	fallback := blockDevicesDir + "/" + kernelName + "/device/wwid"
	if fallbackValue := readField(reader, fallback, nil); fallbackValue.Available() {
		return fallbackValue, "sysfs:/sys/" + fallback
	}
	return wwid, "sysfs:/sys/" + primary
}

// isPCIAddress reports whether value looks like a sysfs PCI function name.
func isPCIAddress(value string) bool {
	return strings.Count(value, ":") == 2 && strings.Contains(value, ".")
}

// hostIDOf parses the numeric id out of a host name such as host12.
func hostIDOf(name string) (int, bool) {
	digits, found := strings.CutPrefix(name, "host")
	if !found {
		return 0, false
	}
	id, err := strconv.Atoi(digits)
	if err != nil || id < 0 {
		return 0, false
	}
	return id, true
}

// hostNameOf turns a SCSI address such as 2:0:0:0 into its host name host2.
func hostNameOf(scsiAddress string) (string, bool) {
	host, _, found := strings.Cut(scsiAddress, ":")
	if !found {
		return "", false
	}
	id, err := strconv.Atoi(host)
	if err != nil || id < 0 {
		return "", false
	}
	return "host" + strconv.Itoa(id), true
}

// hostPHYOf parses the host number out of a host PHY name such as phy-0:3.
// Names with a target component belong to expander PHYs and are not host PHYs.
func hostPHYOf(name string) (int, bool) {
	body, found := strings.CutPrefix(name, "phy-")
	if !found {
		return 0, false
	}
	parts := strings.Split(body, ":")
	if len(parts) != 2 {
		return 0, false
	}
	host, err := strconv.Atoi(parts[0])
	if err != nil || host < 0 {
		return 0, false
	}
	phy, err := strconv.Atoi(parts[1])
	if err != nil || phy < 0 {
		return 0, false
	}
	return host, true
}

// discoveryStatus grades a pass by its sources. A pass that read everything it
// was allowed to is ok; one where some source failed is degraded; one where
// nothing usable came back is unavailable. An absent subsystem is normal (a
// host without an HBA has no scsi_host class) and does not degrade a pass.
func discoveryStatus(sources []SourceReport) string {
	if len(sources) == 0 {
		return discoveryUnavailable
	}
	usable := false
	degraded := false
	for _, source := range sources {
		switch source.State {
		case stateOK, stateMissing:
			usable = true
		case stateTruncated:
			// A bounded pass that stopped early still returned data, but it is
			// not a complete pass, so it grades as degraded.
			usable = true
			degraded = true
		default:
			degraded = true
		}
	}
	if degraded && !usable {
		return discoveryUnavailable
	}
	if degraded {
		return discoveryDegraded
	}
	return discoveryOK
}

// unsupportedSources reports every source as unsupported when the platform has
// no sysfs to read.
func unsupportedSources() []SourceReport {
	reports := []SourceReport{}
	for _, source := range []struct{ name, dir string }{
		{"pci", pciDevicesDir},
		{"scsi_host", scsiHostsDir},
		{"sas_phy", sasPhysDir},
		{"sas_port", sasPortsDir},
		{"sas_device", sasDevicesDir},
		{"sas_expander", sasExpandersDir},
		{"enclosure", sasEnclosuresDir},
		{"block", blockDevicesDir},
	} {
		reports = append(reports, SourceReport{
			Name:   source.name,
			Path:   "/sys/" + source.dir,
			State:  stateUnsupported,
			Detail: "sysfs discovery requires Linux",
		})
	}
	return reports
}
