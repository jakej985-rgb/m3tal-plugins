package main

import (
	"fmt"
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

// SCSIHost is one SCSI/SAS host adapter and the PCI device it sits on.
type SCSIHost struct {
	Name       string `json:"name"`
	HostID     int    `json:"host_id"`
	Driver     Field  `json:"driver"`
	UniqueID   Field  `json:"unique_id"`
	PCIAddress string `json:"pci_address,omitempty"`
	PCIKnown   bool   `json:"pci_known"`
}

// BlockDevice is one block device reached through a SCSI host. Identity is the
// WWID when the kernel exposes one and the SCSI address otherwise. KernelName
// is recorded for operators but is never an identity: /dev/sdX names move
// across boots and hotplug events.
type BlockDevice struct {
	Identity      string `json:"identity"`
	IdentityBasis string `json:"identity_basis"`
	KernelName    string `json:"kernel_name"`
	Dev           Field  `json:"dev"`
	SCSIAddress   string `json:"scsi_address"`
	HostName      string `json:"host"`
	PCIAddress    string `json:"pci_address,omitempty"`
	WWID          Field  `json:"wwid"`
	Vendor        Field  `json:"vendor"`
	Model         Field  `json:"model"`
	Revision      Field  `json:"revision"`
	Serial        Field  `json:"serial"`
}

// DiscoveryResult is one bounded, read-only pass over sysfs.
type DiscoveryResult struct {
	Platform    string         `json:"platform"`
	Timestamp   string         `json:"timestamp"`
	DurationMS  int64          `json:"duration_ms"`
	Status      string         `json:"status"`
	Sources     []SourceReport `json:"sources"`
	PCI         []PCIDevice    `json:"pci"`
	SCSIHosts   []SCSIHost     `json:"scsi_hosts"`
	Devices     []BlockDevice  `json:"block_devices"`
	Diagnostics []string       `json:"diagnostics,omitempty"`
}

// discoveryPass carries what one pass accumulates, so each source can add
// records and evidence without long argument lists.
type discoveryPass struct {
	reader   sysfsReader
	deadline time.Time
	sources  []SourceReport
	pci      []PCIDevice
	hosts    []SCSIHost
	devices  []BlockDevice
	notes    []string
}

// discoverHardware runs one pass: PCI functions, SCSI hosts, then the block
// devices behind those hosts. It never writes and never shells out, and it
// returns whatever the individual sources managed to read.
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
			Devices:    []BlockDevice{},
			DurationMS: time.Since(started).Milliseconds(),
		}
	}

	pass := &discoveryPass{
		reader:   reader,
		deadline: started.Add(discoveryBudget),
		pci:      []PCIDevice{},
		hosts:    []SCSIHost{},
		devices:  []BlockDevice{},
	}
	pass.sources = append(pass.sources, pass.scan("pci", pciDevicesDir, pass.visitPCI))
	pass.sources = append(pass.sources, pass.scan("scsi_host", scsiHostsDir, pass.visitHost))
	pass.sources = append(pass.sources, pass.scan("block", blockDevicesDir, pass.visitBlock))

	sort.Slice(pass.hosts, func(i, j int) bool { return pass.hosts[i].HostID < pass.hosts[j].HostID })
	sort.Slice(pass.devices, func(i, j int) bool { return pass.devices[i].Identity < pass.devices[j].Identity })

	result := DiscoveryResult{
		Platform:    platform,
		Timestamp:   now.UTC().Format(time.RFC3339),
		Status:      discoveryStatus(pass.sources),
		Sources:     pass.sources,
		PCI:         pass.pci,
		SCSIHosts:   pass.hosts,
		Devices:     pass.devices,
		Diagnostics: pass.notes,
	}
	result.DurationMS = time.Since(started).Milliseconds()
	return result
}

// scan lists one source directory in a stable order and visits each entry until
// the visitor stops or the pass budget runs out.
func (p *discoveryPass) scan(name, dir string, visit func(string) bool) SourceReport {
	report := SourceReport{Name: name, Path: "/sys/" + dir, State: stateOK}
	started := time.Now()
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

// pciWord, pciClass and pciRevision are the attribute validators sysfs PCI
// identity values are checked against.
func pciWord(value string) bool     { return hexValue(value, 4) }
func pciClass(value string) bool    { return hexValue(value, 6) }
func pciRevision(value string) bool { return hexValue(value, 2) }

// visitPCI records one PCI function.
func (p *discoveryPass) visitPCI(address string) bool {
	if !isPCIAddress(address) {
		p.note("pci: skipping %q: not a PCI address", address)
		return false
	}
	base := pciDevicesDir + "/" + address
	p.pci = append(p.pci, PCIDevice{
		Address:         address,
		Vendor:          readField(p.reader, base+"/vendor", pciWord),
		Device:          readField(p.reader, base+"/device", pciWord),
		SubsystemVendor: readField(p.reader, base+"/subsystem_vendor", pciWord),
		SubsystemDevice: readField(p.reader, base+"/subsystem_device", pciWord),
		Class:           readField(p.reader, base+"/class", pciClass),
		Revision:        readField(p.reader, base+"/revision", pciRevision),
		Driver:          readDriver(p.reader, base),
	})
	return true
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
		Name:     name,
		HostID:   hostID,
		Driver:   readField(p.reader, base+"/proc_name", nil),
		UniqueID: readField(p.reader, base+"/unique_id", nil),
	}
	if target, err := p.reader.Resolve(base + "/device"); err == nil {
		if address := path.Base(target); p.isPCIDevice(address) {
			host.PCIAddress = address
			host.PCIKnown = true
		}
	}
	p.hosts = append(p.hosts, host)
	return true
}

// visitBlock records one block device that is reached through a SCSI host. Host
// and PCI links come from the SCSI address and the host table, never from the
// kernel device name.
func (p *discoveryPass) visitBlock(kernelName string) bool {
	scsiDir, err := p.reader.Resolve(blockDevicesDir + "/" + kernelName + "/device")
	if err != nil {
		p.note("block/%s: no SCSI device link (%s), not HBA-attached", kernelName, stateForError(err))
		return false
	}
	scsiAddress := path.Base(scsiDir)
	hostName, ok := hostNameOf(scsiAddress)
	if !ok {
		p.note("block/%s: unparseable SCSI address %q", kernelName, scsiAddress)
		return false
	}
	device := BlockDevice{
		KernelName:  kernelName,
		SCSIAddress: scsiAddress,
		HostName:    hostName,
		PCIAddress:  p.pciAddressOf(hostName),
		Dev:         readField(p.reader, blockDevicesDir+"/"+kernelName+"/dev", nil),
		Vendor:      readField(p.reader, scsiDir+"/vendor", nil),
		Model:       readField(p.reader, scsiDir+"/model", nil),
		Revision:    readField(p.reader, scsiDir+"/rev", nil),
		Serial:      readField(p.reader, scsiDir+"/serial", nil),
		WWID:        readBlockWWID(p.reader, kernelName),
	}
	device.Identity, device.IdentityBasis = scsiAddress, "scsi_address"
	if device.WWID.Available() {
		device.Identity, device.IdentityBasis = device.WWID.Value, "wwid"
	}
	p.devices = append(p.devices, device)
	return true
}

// pciAddressOf returns the PCI address of a discovered host, if it has one.
func (p *discoveryPass) pciAddressOf(hostName string) string {
	for _, host := range p.hosts {
		if host.Name == hostName {
			return host.PCIAddress
		}
	}
	return ""
}

// isPCIDevice reports whether the address is a PCI function this pass found, so
// a host is only linked to a device that actually exists.
func (p *discoveryPass) isPCIDevice(address string) bool {
	for _, device := range p.pci {
		if device.Address == address {
			return true
		}
	}
	return false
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
// falling back to the one on the SCSI device.
func readBlockWWID(reader sysfsReader, kernelName string) Field {
	wwid := readField(reader, blockDevicesDir+"/"+kernelName+"/wwid", nil)
	if wwid.Available() {
		return wwid
	}
	return readField(reader, blockDevicesDir+"/"+kernelName+"/device/wwid", nil)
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
	names := []string{"pci", "scsi_host", "block"}
	dirs := []string{pciDevicesDir, scsiHostsDir, blockDevicesDir}
	reports := make([]SourceReport, 0, len(dirs))
	for index, dir := range dirs {
		reports = append(reports, SourceReport{
			Name:   names[index],
			Path:   "/sys/" + dir,
			State:  stateUnsupported,
			Detail: "sysfs discovery requires Linux",
		})
	}
	return reports
}
