package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fixtureTime is the clock the discovery tests run against.
func fixtureTime() time.Time {
	return time.Date(2026, 12, 1, 6, 0, 0, 0, time.UTC)
}

// fixtureSysfs is an in-memory sysfs tree: files, directory listings, symlinks
// and the paths a test wants to fail. It lets the discovery tests cover missing,
// malformed and permission-denied data without root or real hardware.
type fixtureSysfs struct {
	files  map[string]string
	dirs   map[string][]string
	links  map[string]string
	denied map[string]bool
}

func newFixture() *fixtureSysfs {
	return &fixtureSysfs{
		files:  map[string]string{},
		dirs:   map[string][]string{},
		links:  map[string]string{},
		denied: map[string]bool{},
	}
}

// file adds an attribute file and lists it in its directory.
func (f *fixtureSysfs) file(name, value string) *fixtureSysfs {
	f.files[name] = value
	f.register(path.Dir(name), path.Base(name))
	return f
}

// dir adds an empty directory and lists it in its parent.
func (f *fixtureSysfs) dir(name string) *fixtureSysfs {
	if _, ok := f.dirs[name]; !ok {
		f.dirs[name] = []string{}
	}
	if parent := path.Dir(name); parent != name {
		f.register(parent, path.Base(name))
	}
	return f
}

// link adds a symlink whose target is resolved relative to its logical fixture
// directory. Real sysfs resolves links inside a class entry against the
// physical directory the class symlink points at; the real-reader tests model
// that layout on disk.
func (f *fixtureSysfs) link(name, target string) *fixtureSysfs {
	f.links[name] = target
	f.register(path.Dir(name), path.Base(name))
	return f
}

// deny makes every read of name fail with a permission error.
func (f *fixtureSysfs) deny(name string) *fixtureSysfs {
	f.denied[name] = true
	return f
}

func (f *fixtureSysfs) register(dir, entry string) {
	for _, existing := range f.dirs[dir] {
		if existing == entry {
			return
		}
	}
	f.dirs[dir] = append(f.dirs[dir], entry)
}

func (f *fixtureSysfs) ReadFile(name string) ([]byte, error) {
	if f.denied[name] {
		return nil, fs.ErrPermission
	}
	value, ok := f.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(value), nil
}

func (f *fixtureSysfs) ReadDirNames(name string) ([]string, error) {
	if f.denied[name] {
		return nil, fs.ErrPermission
	}
	names, ok := f.dirs[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return append([]string{}, names...), nil
}

func (f *fixtureSysfs) Resolve(name string) (string, error) {
	if f.denied[name] {
		return "", fs.ErrPermission
	}
	target, ok := f.links[name]
	if !ok {
		return "", fs.ErrNotExist
	}
	return path.Clean(path.Join(path.Dir(name), target)), nil
}

// addController writes one PCI function with the identity attributes sysfs
// exposes, in the 0x-prefixed form the kernel actually prints, and no driver
// binding unless the caller adds the symlink.
func addController(f *fixtureSysfs, address, vendor, device, class string) {
	base := pciDevicesDir + "/" + address
	f.dir(base)
	f.file(base+"/vendor", "0x"+vendor+"\n")
	f.file(base+"/device", "0x"+device+"\n")
	f.file(base+"/subsystem_vendor", "0x1028\n")
	f.file(base+"/subsystem_device", "0x1f4e\n")
	f.file(base+"/class", "0x"+class+"\n")
	f.file(base+"/revision", "0x05\n")
}

// addHost writes one SCSI host bound to a PCI function, as mpt3sas exposes it.
func addHost(f *fixtureSysfs, name, pciAddress, driver, uniqueID string) {
	base := scsiHostsDir + "/" + name
	f.dir(base)
	f.file(base+"/proc_name", driver+"\n")
	f.file(base+"/unique_id", uniqueID+"\n")
	f.link(base+"/device", "../../../"+pciDevicesDir+"/"+pciAddress)
}

// addHostIdentity writes the controller attributes mpt3sas exposes on the SCSI
// host: chip name, board name, SAS address and firmware version.
func addHostIdentity(f *fixtureSysfs, name, product, board, sasAddress, firmware string) {
	base := scsiHostsDir + "/" + name
	f.file(base+"/version_product", product+"\n")
	f.file(base+"/board_name", board+"\n")
	f.file(base+"/host_sas_address", sasAddress+"\n")
	f.file(base+"/version_fw", firmware+"\n")
}

// addPHY writes one host PHY in the shape the SAS transport class publishes.
func addPHY(f *fixtureSysfs, hostID, phy int) {
	f.dir(fmt.Sprintf("%s/phy-%d:%d", sasPhysDir, hostID, phy))
}

// addDevice writes one SCSI device and the block device the kernel presents for
// it. An empty wwid leaves the block-level WWID attribute out.
func addDevice(f *fixtureSysfs, kernelName, scsiAddress, model, wwid string) {
	scsiDir := "class/scsi_device/" + scsiAddress
	f.dir(scsiDir)
	f.file(scsiDir+"/vendor", "ATA\n")
	f.file(scsiDir+"/model", model+"\n")
	f.file(scsiDir+"/rev", "0005\n")
	f.file(scsiDir+"/serial", "SN-"+kernelName+"\n")

	blockDir := blockDevicesDir + "/" + kernelName
	f.dir(blockDir)
	f.file(blockDir+"/dev", "8:16\n")
	if wwid != "" {
		f.file(blockDir+"/wwid", wwid+"\n")
	}
	f.link(blockDir+"/device", "../../scsi_device/"+scsiAddress)
}

// sasFixture is a realistic small tree: a NIC, one SAS2308 controller with its
// mpt3sas host, and two drives behind it, one of which has no WWID.
func sasFixture() *fixtureSysfs {
	f := newFixture()
	addController(f, "0000:00:1f.6", "8086", "15b8", "020000")
	addController(f, "0000:03:00.0", "1000", "0086", "010700")
	f.link("bus/pci/devices/0000:03:00.0/driver", "../../../bus/pci/drivers/mpt3sas")
	addHost(f, "host0", "0000:03:00.0", "mpt3sas", "5 6c92bf000048d31")
	addHostIdentity(f, "host0", "LSISAS2308", "LSI2308-IT", "0x56c92bf000048d31", "20.00.06.00")
	addPHY(f, 0, 0)
	addPHY(f, 0, 1)
	addDevice(f, "sdb", "0:0:0:0", "ST4000NM0035", "5000c500a1b2c3d4")
	addDevice(f, "sdc", "0:0:1:0", "ST600MM0006", "")
	return f
}

// oneDriveFixture is a single controller with a single drive under the given
// kernel name, for tests that move device names between scans.
func oneDriveFixture(kernelName string) *fixtureSysfs {
	f := newFixture()
	addController(f, "0000:03:00.0", "1000", "0086", "010700")
	addHost(f, "host0", "0000:03:00.0", "mpt3sas", "5 6c92bf000048d31")
	addDevice(f, kernelName, "0:0:0:0", "ST4000NM0035", "5000c500a1b2c3d4")
	return f
}

// sourceByName finds one source report in a result.
func sourceByName(t *testing.T, result DiscoveryResult, name string) SourceReport {
	t.Helper()
	for _, source := range result.Sources {
		if source.Name == name {
			return source
		}
	}
	t.Fatalf("source %q missing from %#v", name, result.Sources)
	return SourceReport{}
}

// TestRealSysfsReadsAFixtureTreeOnDisk exercises the real reader against a temp
// tree, so it does not depend on the host exposing a readable /sys: attributes
// are joined under the root, read errors and listings come back, and links are
// resolved relative to the sysfs root rather than the working directory.
func TestRealSysfsReadsAFixtureTreeOnDisk(t *testing.T) {
	root := t.TempDir()
	reader := realSysfs{root: root}

	mustWrite := func(name, value string) {
		t.Helper()
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("create %s: %v", filepath.Dir(full), err)
		}
		if err := os.WriteFile(full, []byte(value), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	mustWrite(pciDevicesDir+"/0000:03:00.0/vendor", "1000\n")
	mustWrite("bus/pci/drivers/mpt3sas/version", "43.100\n")

	if value, err := reader.ReadFile(pciDevicesDir + "/0000:03:00.0/vendor"); err != nil || strings.TrimSpace(string(value)) != "1000" {
		t.Fatalf("ReadFile = %q, %v", value, err)
	}
	if _, err := reader.ReadFile(pciDevicesDir + "/0000:03:00.0/missing"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing attribute error = %v", err)
	}

	names, err := reader.ReadDirNames(pciDevicesDir)
	if err != nil || len(names) != 1 || names[0] != "0000:03:00.0" {
		t.Fatalf("ReadDirNames = %#v, %v", names, err)
	}
	if _, err := reader.ReadDirNames(scsiHostsDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing directory error = %v", err)
	}

	base := pciDevicesDir + "/0000:03:00.0"
	link := filepath.Join(root, base, "driver")
	if err := os.Symlink("../../drivers/mpt3sas", link); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}
	// A sysfs link is relative to the link's own directory inside the root.
	if target, err := reader.Resolve(base + "/driver"); err != nil || target != "bus/pci/drivers/mpt3sas" {
		t.Fatalf("Resolve relative link = %q, %v", target, err)
	}

	// An absolute target inside the root is reported relative to the root.
	inside := filepath.Join(root, "bus/pci/drivers/mpt3sas")
	if err := os.Symlink(inside, link+"_inside"); err != nil {
		t.Fatalf("create absolute link: %v", err)
	}
	if target, err := reader.Resolve(base + "/driver_inside"); err != nil || target != "bus/pci/drivers/mpt3sas" {
		t.Fatalf("Resolve absolute link = %q, %v", target, err)
	}

	// A link pointing outside the root is refused, not silently followed.
	if err := os.Symlink(t.TempDir(), link+"_outside"); err != nil {
		t.Fatalf("create outside link: %v", err)
	}
	if _, err := reader.Resolve(base + "/driver_outside"); err == nil {
		t.Fatal("Resolve accepted a link outside the sysfs root")
	}

	// A class entry is itself a symlink. Links inside the physical directory it
	// points at are relative to that directory, not to the /class path used to
	// reach them, so the resolver must follow the class entry first.
	physical := "devices/pci0000:00/0000:00:02.0/virtio1/block/vda"
	if err := os.MkdirAll(filepath.Join(root, physical), 0o755); err != nil {
		t.Fatalf("create physical class target: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, blockDevicesDir), 0o755); err != nil {
		t.Fatalf("create block class: %v", err)
	}
	if err := os.Symlink("../../"+physical, filepath.Join(root, blockDevicesDir, "vda")); err != nil {
		t.Fatalf("create class symlink: %v", err)
	}
	if err := os.Symlink("../..", filepath.Join(root, physical, "device")); err != nil {
		t.Fatalf("create physical device link: %v", err)
	}
	if target, err := reader.Resolve(blockDevicesDir + "/vda/device"); err != nil ||
		target != "devices/pci0000:00/0000:00:02.0/virtio1" {
		t.Fatalf("Resolve class device link = %q, %v", target, err)
	}
}

// Realistic sysfs tree constants keep the tree builder and the assertions on
// the same PCI addresses.
const (
	realisticHBAPCI  = "0000:03:00.0"
	realisticAHCIPCI = "0000:00:1f.2"
)

// treeDir, treeFile and treeLink write a real on-disk sysfs-shaped tree. The
// class entries are symlinks into devices/, matching the kernel layout.
func treeDir(t *testing.T, root, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
}

func treeFile(t *testing.T, root, name, value string) {
	t.Helper()
	treeDir(t, root, path.Dir(name))
	if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func treeLink(t *testing.T, root, name, target string) {
	t.Helper()
	treeDir(t, root, path.Dir(name))
	if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}
}

// buildRealisticSysfsTree builds the layout the kernel actually presents:
// /sys/class entries are symlinks into /sys/devices, and the device links
// inside those physical directories are relative to the physical directory
// rather than to the class path used to reach them.
func buildRealisticSysfsTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	buildRealisticPCI(t, root)
	buildRealisticSASDrive(t, root)
	buildRealisticAHCIDrive(t, root)
	return root
}

func buildRealisticPCI(t *testing.T, root string) {
	t.Helper()
	hbaPhysical := "devices/pci0000:00/" + realisticHBAPCI
	ahciPhysical := "devices/pci0000:00/" + realisticAHCIPCI
	treeDir(t, root, hbaPhysical)
	treeDir(t, root, ahciPhysical)
	treeDir(t, root, "bus/pci/drivers/mpt3sas")
	treeLink(t, root, pciDevicesDir+"/"+realisticHBAPCI, "../../../"+hbaPhysical)
	treeLink(t, root, pciDevicesDir+"/"+realisticAHCIPCI, "../../../"+ahciPhysical)

	// SAS2308 controller evidence exposed in the 0x-prefixed kernel form.
	for name, value := range map[string]string{
		"vendor": "0x1000\n", "device": "0x0086\n",
		"subsystem_vendor": "0x1000\n", "subsystem_device": "0x3020\n",
		"class": "0x010700\n", "revision": "0x05\n",
	} {
		treeFile(t, root, hbaPhysical+"/"+name, value)
	}
	treeLink(t, root, hbaPhysical+"/driver", "../../../bus/pci/drivers/mpt3sas")

	// A valid AHCI function the adapter registry does not claim.
	treeFile(t, root, ahciPhysical+"/vendor", "0x8086\n")
	treeFile(t, root, ahciPhysical+"/device", "0xa382\n")
	treeFile(t, root, ahciPhysical+"/class", "0x010601\n")
	treeFile(t, root, ahciPhysical+"/revision", "0x10\n")
}

func buildRealisticSASDrive(t *testing.T, root string) {
	t.Helper()
	host := "devices/pci0000:00/" + realisticHBAPCI + "/host0"
	treeDir(t, root, host)
	for name, value := range map[string]string{
		"proc_name": "mpt3sas\n", "unique_id": "5 6c92bf000048d31\n",
		"version_product": "LSISAS2308\n", "board_name": "LSI2308-IT\n",
		"host_sas_address": "0x56c92bf000048d31\n", "version_fw": "20.00.06.00\n",
	} {
		treeFile(t, root, host+"/"+name, value)
	}
	// A SAS host hangs directly off its PCI function.
	treeLink(t, root, host+"/device", "..")
	treeLink(t, root, scsiHostsDir+"/host0", "../../"+host)

	scsi := host + "/target0:0:0/0:0:0:0"
	for name, value := range map[string]string{
		"type": "0\n", "vendor": "SEAGATE\n", "model": "ST4000NM0035\n",
		"rev": "0005\n", "serial": "Z1Z2ABCD\n",
	} {
		treeFile(t, root, scsi+"/"+name, value)
	}
	block := scsi + "/block/sdb"
	treeFile(t, root, block+"/dev", "8:16\n")
	treeFile(t, root, block+"/size", "7814037168\n")
	treeFile(t, root, block+"/wwid", "5000c500a1b2c3d4\n")
	treeLink(t, root, block+"/device", "../..")
	treeFile(t, root, block+"/sdb1/partition", "1\n")
	treeFile(t, root, block+"/sdb1/dev", "8:17\n")
	treeFile(t, root, block+"/sdb1/size", "100\n")
	treeLink(t, root, blockDevicesDir+"/sdb", "../../"+block)
	treeLink(t, root, blockDevicesDir+"/sdb1", "../../"+block+"/sdb1")
}

func buildRealisticAHCIDrive(t *testing.T, root string) {
	t.Helper()
	host := "devices/pci0000:00/" + realisticAHCIPCI + "/ata1/host1"
	treeDir(t, root, host)
	treeFile(t, root, host+"/proc_name", "ahci\n")
	treeFile(t, root, host+"/unique_id", "0\n")
	// The device link resolves to the ATA port; its PCI parent is the
	// function, so host attachment has to walk up.
	treeLink(t, root, host+"/device", "..")
	treeLink(t, root, scsiHostsDir+"/host1", "../../"+host)
	scsi := host + "/target1:0:0/1:0:0:0"
	for name, value := range map[string]string{
		"type": "0\n", "vendor": "ATA\n", "model": "WDC WD40EFRX\n",
		"rev": "0A82\n", "serial": "WD-1\n",
	} {
		treeFile(t, root, scsi+"/"+name, value)
	}
	block := scsi + "/block/sda"
	treeFile(t, root, block+"/dev", "8:0\n")
	treeFile(t, root, block+"/size", "7814037168\n")
	treeLink(t, root, block+"/device", "../..")
	treeLink(t, root, blockDevicesDir+"/sda", "../../"+block)
}

// TestRealSysfsDiscoversARealisticClassTree exercises discovery against the
// real reader and on-disk symlinks, including a partition and an AHCI host that
// must not degrade the pass or reach HBA drive attribution.
func TestRealSysfsDiscoversARealisticClassTree(t *testing.T) {
	result := discoverHardware(realSysfs{root: buildRealisticSysfsTree(t)}, fixtureTime(), "linux")
	if result.Status != discoveryOK {
		t.Fatalf("status = %q (sources %#v, diagnostics %#v)", result.Status, result.Sources, result.Diagnostics)
	}
	if result.AttachmentUncertain || !drivePassComplete(result) {
		t.Fatalf("realistic class tree marked attachment uncertain: %#v", result)
	}
	if len(result.Adapters) != 1 || result.Adapters[0].PCIAddress != realisticHBAPCI {
		t.Fatalf("adapters = %#v", result.Adapters)
	}
	verifyRealisticHostLinks(t, result)
	verifyRealisticSASDrive(t, result)
	verifyRealisticAHCIDrive(t, result)
	for _, device := range result.Devices {
		if device.KernelName == "sdb1" {
			t.Fatalf("partition reached the raw device snapshot: %#v", device)
		}
	}
	drives := requireStorageDeviceCount(t, buildObservationSet(result), 1)
	if drives[0].LinuxPath != "/dev/sdb" {
		t.Fatalf("normalized drive = %#v", drives[0])
	}
	requireNumberMeasurement(t, drives[0].Capacity, 4000787030016, "bytes")
}

func verifyRealisticHostLinks(t *testing.T, result DiscoveryResult) {
	t.Helper()
	pciByHost := map[string]string{}
	for _, host := range result.SCSIHosts {
		pciByHost[host.Name] = host.PCIAddress
	}
	if pciByHost["host0"] != realisticHBAPCI || pciByHost["host1"] != realisticAHCIPCI {
		t.Fatalf("host PCI links = %#v", pciByHost)
	}
}

func verifyRealisticSASDrive(t *testing.T, result DiscoveryResult) {
	t.Helper()
	sas := driveByKernel(t, result, "sdb")
	if sas.Attachment != driveAttachmentHBA || sas.SCSIAddress != "0:0:0:0" {
		t.Fatalf("SAS drive attachment = %#v", sas)
	}
	if sas.HostName != "host0" || sas.PCIAddress != realisticHBAPCI {
		t.Fatalf("SAS drive host = %#v", sas)
	}
	if sas.Vendor.Value != "SEAGATE" || sas.Model.Value != "ST4000NM0035" ||
		sas.Serial.Value != "Z1Z2ABCD" || sas.DeviceType.Value != "0" {
		t.Fatalf("SAS drive evidence = %#v", sas)
	}
	if sas.WWID.Value != "5000c500a1b2c3d4" || sas.Identity != "5000c500a1b2c3d4" {
		t.Fatalf("SAS drive identity = %#v", sas)
	}
}

func verifyRealisticAHCIDrive(t *testing.T, result DiscoveryResult) {
	t.Helper()
	ahci := driveByKernel(t, result, "sda")
	if ahci.Attachment != driveAttachmentNonHBA || ahci.Vendor.Value != "ATA" || ahci.Serial.Value != "WD-1" {
		t.Fatalf("AHCI drive evidence = %#v", ahci)
	}
}

func TestDiscoveryWithoutHBAIsAValidEmptyResult(t *testing.T) {
	f := newFixture()
	addController(f, "0000:00:1f.6", "8086", "15b8", "020000")
	// A virtio disk with no SCSI device behind it: not HBA-attached.
	f.dir(blockDevicesDir + "/vda")
	f.file(blockDevicesDir+"/vda/dev", "252:0\n")

	result := discoverHardware(f, fixtureTime(), "linux")

	if result.Status != discoveryOK {
		t.Fatalf("status = %q, want %q (sources %#v)", result.Status, discoveryOK, result.Sources)
	}
	if len(result.SCSIHosts) != 0 || len(result.Devices) != 0 {
		t.Fatalf("expected no controllers or devices, got %#v / %#v", result.SCSIHosts, result.Devices)
	}
	if result.SCSIHosts == nil || result.Devices == nil || result.PCI == nil {
		t.Fatalf("empty result must still carry empty slices: %#v", result)
	}
	if len(result.PCI) != 1 {
		t.Fatalf("expected the PCI function to be discovered, got %#v", result.PCI)
	}
	if result.Adapters == nil || len(result.Adapters) != 0 {
		t.Fatalf("a NIC must not become an adapter: %#v", result.Adapters)
	}
	if got := sourceByName(t, result, "scsi_host").State; got != stateMissing {
		t.Fatalf("absent scsi_host class = %q, want %q", got, stateMissing)
	}
	if !strings.Contains(strings.Join(result.Diagnostics, ";"), "vda") {
		t.Fatalf("expected an evidence note about the non-SCSI disk: %#v", result.Diagnostics)
	}
}

func TestDiscoveryLinksControllersToPCIDevicesAndDrives(t *testing.T) {
	result := discoverHardware(sasFixture(), fixtureTime(), "linux")

	if result.Status != discoveryOK {
		t.Fatalf("status = %q, want %q (sources %#v)", result.Status, discoveryOK, result.Sources)
	}
	if len(result.SCSIHosts) != 1 {
		t.Fatalf("expected one SCSI host, got %#v", result.SCSIHosts)
	}
	host := result.SCSIHosts[0]
	if host.Name != "host0" || host.Driver.Value != "mpt3sas" {
		t.Fatalf("unexpected host identity: %#v", host)
	}
	if !host.PCIKnown || host.PCIAddress != "0000:03:00.0" {
		t.Fatalf("host is not linked to its PCI device: %#v", host)
	}
	if host.UniqueID.Value != "5 6c92bf000048d31" {
		t.Fatalf("host controller id = %#v", host.UniqueID)
	}
	if host.PHYs.Value != "2" || host.PHYs.State != stateOK {
		t.Fatalf("host PHY count = %#v", host.PHYs)
	}

	if len(result.Devices) != 2 {
		t.Fatalf("expected two block devices, got %#v", result.Devices)
	}
	byIdentity := map[string]BlockDevice{}
	for _, device := range result.Devices {
		byIdentity[device.Identity] = device
		if device.HostName != "host0" || device.PCIAddress != "0000:03:00.0" {
			t.Fatalf("device is not linked through its host: %#v", device)
		}
	}

	wwidDevice, ok := byIdentity["5000c500a1b2c3d4"]
	if !ok {
		t.Fatalf("WWID device missing from %#v", byIdentity)
	}
	if wwidDevice.IdentityBasis != "wwid" || wwidDevice.KernelName != "sdb" {
		t.Fatalf("unexpected WWID device: %#v", wwidDevice)
	}
	if wwidDevice.SCSIAddress != "0:0:0:0" || wwidDevice.Model.Value != "ST4000NM0035" {
		t.Fatalf("unexpected WWID device attributes: %#v", wwidDevice)
	}

	scsiDevice, ok := byIdentity["0:0:1:0"]
	if !ok {
		t.Fatalf("device without a WWID must fall back to its SCSI address: %#v", byIdentity)
	}
	if scsiDevice.IdentityBasis != "scsi_address" || scsiDevice.WWID.State != stateMissing {
		t.Fatalf("unexpected SCSI-address identity: %#v", scsiDevice)
	}
}

// TestDiscoveryHandlesMultipleControllers checks that two controllers and their
// hosts stay separate: each drive is linked to its own host and PCI device.
func TestDiscoveryHandlesMultipleControllers(t *testing.T) {
	f := newFixture()
	addController(f, "0000:03:00.0", "1000", "0086", "010700")
	addController(f, "0000:04:00.0", "1000", "0072", "010700")
	addHost(f, "host0", "0000:03:00.0", "mpt3sas", "5 6c92bf000048d31")
	addHost(f, "host1", "0000:04:00.0", "mpt2sas", "5 6c92bf000048d32")
	addDevice(f, "sdb", "0:0:0:0", "ST4000NM0035", "5000c500a1b2c3d4")
	addDevice(f, "sdc", "1:0:0:0", "ST600MM0006", "5000c500a1b2c3d5")

	result := discoverHardware(f, fixtureTime(), "linux")

	if len(result.SCSIHosts) != 2 || len(result.Devices) != 2 {
		t.Fatalf("expected two hosts and two devices, got %#v / %#v", result.SCSIHosts, result.Devices)
	}
	pciByHost := map[string]string{}
	for _, host := range result.SCSIHosts {
		pciByHost[host.Name] = host.PCIAddress
	}
	if pciByHost["host0"] != "0000:03:00.0" || pciByHost["host1"] != "0000:04:00.0" {
		t.Fatalf("hosts are linked to the wrong PCI devices: %#v", pciByHost)
	}
	for _, device := range result.Devices {
		if device.PCIAddress != pciByHost[device.HostName] {
			t.Fatalf("device %#v is not linked through its own host", device)
		}
	}
	// Hosts are reported by host id and devices by identity, so repeated passes
	// and consumers that key on those values see a stable order.
	if result.SCSIHosts[0].Name != "host0" || result.SCSIHosts[1].Name != "host1" {
		t.Fatalf("hosts are not ordered by host id: %#v", result.SCSIHosts)
	}
	if result.Devices[0].Identity >= result.Devices[1].Identity {
		t.Fatalf("devices are not ordered by identity: %#v", result.Devices)
	}
}

func TestDiscoveryIdentityIgnoresKernelDeviceName(t *testing.T) {
	first := discoverHardware(oneDriveFixture("sdb"), fixtureTime(), "linux")
	second := discoverHardware(oneDriveFixture("sdz"), fixtureTime(), "linux")

	if len(first.Devices) != 1 || len(second.Devices) != 1 {
		t.Fatalf("expected one device per pass: %#v / %#v", first.Devices, second.Devices)
	}
	if first.Devices[0].Identity != second.Devices[0].Identity {
		t.Fatalf("identity changed with the kernel name: %q vs %q",
			first.Devices[0].Identity, second.Devices[0].Identity)
	}
	if first.Devices[0].KernelName == second.Devices[0].KernelName {
		t.Fatalf("kernel names should differ between the two fixtures")
	}
}

func TestDiscoveryDistinguishesPermissionMissingAndUnsupported(t *testing.T) {
	denied := sasFixture()
	denied.deny(blockDevicesDir)
	result := discoverHardware(denied, fixtureTime(), "linux")

	if got := sourceByName(t, result, "block").State; got != statePermissionDenied {
		t.Fatalf("block source = %q, want %q", got, statePermissionDenied)
	}
	if result.Status != discoveryDegraded {
		t.Fatalf("status = %q, want %q", result.Status, discoveryDegraded)
	}
	if len(result.SCSIHosts) != 1 {
		t.Fatalf("a failed source must not abort the pass: %#v", result.SCSIHosts)
	}

	unsupported := discoverHardware(sasFixture(), fixtureTime(), "darwin")
	if unsupported.Status != discoveryUnavailable {
		t.Fatalf("non-Linux status = %q", unsupported.Status)
	}
	for _, source := range unsupported.Sources {
		if source.State != stateUnsupported {
			t.Fatalf("non-Linux source %q = %q", source.Name, source.State)
		}
	}
	if len(unsupported.SCSIHosts) != 0 || len(unsupported.Devices) != 0 || len(unsupported.Adapters) != 0 {
		t.Fatalf("non-Linux pass returned records: %#v", unsupported)
	}
}

func TestDiscoveryFlagsMalformedAndMissingAttributes(t *testing.T) {
	f := sasFixture()
	f.file(pciDevicesDir+"/0000:03:00.0/vendor", "zzzz\n")
	delete(f.files, pciDevicesDir+"/0000:03:00.0/subsystem_device")

	result := discoverHardware(f, fixtureTime(), "linux")

	var hba *PCIDevice
	for index := range result.PCI {
		if result.PCI[index].Address == "0000:03:00.0" {
			hba = &result.PCI[index]
		}
	}
	if hba == nil {
		t.Fatalf("controller missing from %#v", result.PCI)
	}
	if hba.Vendor.State != stateMalformed || hba.Vendor.Value != "" {
		t.Fatalf("malformed vendor = %#v", hba.Vendor)
	}
	if hba.SubsystemDevice.State != stateMissing {
		t.Fatalf("missing subsystem device = %#v", hba.SubsystemDevice)
	}
}

func TestDiscoveryBoundsThePass(t *testing.T) {
	previous := discoveryBudget
	discoveryBudget = 0
	t.Cleanup(func() { discoveryBudget = previous })

	result := discoverHardware(sasFixture(), fixtureTime(), "linux")

	if len(result.Sources) != 8 {
		t.Fatalf("expected eight sources, got %#v", result.Sources)
	}
	for _, source := range result.Sources {
		if source.State != stateTruncated {
			t.Fatalf("source %q = %q, want %q", source.Name, source.State, stateTruncated)
		}
	}
	if result.Status != discoveryDegraded {
		t.Fatalf("truncated pass status = %q, want %q", result.Status, discoveryDegraded)
	}
	if len(result.SCSIHosts) != 0 {
		t.Fatalf("truncated pass still recorded hosts: %#v", result.SCSIHosts)
	}
	if result.Topology.Complete {
		t.Fatal("truncated pass marked topology complete")
	}
}

func TestDiscoveryCapsEntriesPerSource(t *testing.T) {
	previous := maxEntriesPerSource
	maxEntriesPerSource = 1
	t.Cleanup(func() { maxEntriesPerSource = previous })

	result := discoverHardware(sasFixture(), fixtureTime(), "linux")

	block := sourceByName(t, result, "block")
	if block.State != stateTruncated || block.Entries != 1 {
		t.Fatalf("entry cap not applied: %#v", block)
	}
	if result.Topology.Complete {
		t.Fatal("entry-capped pass marked topology complete")
	}
	if len(result.Devices) != 1 {
		t.Fatalf("entry cap kept %d devices", len(result.Devices))
	}
}

func TestDiscoveryReflectsHotplugBetweenPasses(t *testing.T) {
	f := oneDriveFixture("sdb")
	first := discoverHardware(f, fixtureTime(), "linux")
	if len(first.Devices) != 1 {
		t.Fatalf("first pass devices = %#v", first.Devices)
	}

	addDevice(f, "sdc", "0:0:1:0", "ST600MM0006", "")
	second := discoverHardware(f, fixtureTime().Add(time.Minute), "linux")
	if len(second.Devices) != 2 {
		t.Fatalf("second pass did not see the hotplugged device: %#v", second.Devices)
	}
}

// TestDiscoveryIdentifiesTheSAS2308Target pins the epic's real snapshot: one
// SAS2308 at 1000:0086 rev 05, driven by mpt3sas, firmware 20.00.06.00, SAS
// address 56c92bf000048d31 and eight host PHYs.
func TestDiscoveryIdentifiesTheSAS2308Target(t *testing.T) {
	f := newFixture()
	addController(f, "0000:03:00.0", "1000", "0086", "010700")
	f.file(pciDevicesDir+"/0000:03:00.0/subsystem_vendor", "0x1000\n")
	f.file(pciDevicesDir+"/0000:03:00.0/subsystem_device", "0x3020\n")
	f.link("bus/pci/devices/0000:03:00.0/driver", "../../../bus/pci/drivers/mpt3sas")
	addHost(f, "host0", "0000:03:00.0", "mpt3sas", "5 6c92bf000048d31")
	addHostIdentity(f, "host0", "LSISAS2308", "LSI2308-IT", "0x56C92BF000048D31", "20.00.06.00")
	for phy := 0; phy < 8; phy++ {
		addPHY(f, 0, phy)
	}
	addDevice(f, "sdb", "0:0:0:0", "ST4000NM0035", "5000c500a1b2c3d4")

	result := discoverHardware(f, fixtureTime(), "linux")

	names := make([]string, 0, len(result.Sources))
	for _, source := range result.Sources {
		names = append(names, source.Name)
	}
	if got := strings.Join(names, ","); got != "pci,scsi_host,sas_phy,sas_port,sas_device,sas_expander,enclosure,block" {
		t.Fatalf("sources = %s", got)
	}
	if len(result.Adapters) != 1 {
		t.Fatalf("adapter count = %d: %#v", len(result.Adapters), result.Adapters)
	}

	adapter := result.Adapters[0]
	if adapter.PCIAddress != "0000:03:00.0" || adapter.Family != familySAS2308 ||
		adapter.Model != "9207-8i" || !adapter.Supported {
		t.Fatalf("adapter identity = %#v", adapter)
	}
	if adapter.Driver.Value != "mpt3sas" || adapter.Revision.Value != "05" {
		t.Fatalf("adapter driver/revision = %#v", adapter)
	}
	if adapter.Firmware.Value != "20.00.06.00" || adapter.Firmware.State != stateOK {
		t.Fatalf("adapter firmware = %#v", adapter.Firmware)
	}
	if adapter.SASAddress.Value != "0x56c92bf000048d31" {
		t.Fatalf("adapter SAS address = %#v", adapter.SASAddress)
	}
	if adapter.PHYs.Value != "8" || adapter.PHYs.State != stateOK {
		t.Fatalf("adapter PHYs = %#v", adapter.PHYs)
	}
	if len(adapter.Hosts) != 1 || adapter.Hosts[0] != "host0" {
		t.Fatalf("adapter hosts = %#v", adapter.Hosts)
	}

	host := result.SCSIHosts[0]
	if host.SASAddress.Value != "0x56c92bf000048d31" || host.Firmware.Value != "20.00.06.00" || host.PHYs.Value != "8" {
		t.Fatalf("host evidence = %#v", host)
	}

	rows := hbaAdapterRows(result)
	if len(rows) != 1 {
		t.Fatalf("adapter rows = %#v", rows)
	}
	want := []string{
		"0000:03:00.0", "SAS2308", "9207-8i", "supported", "host0",
		"mpt3sas", "20.00.06.00", "0x56c92bf000048d31", "8", "1",
	}
	if len(rows[0]) != len(want) {
		t.Fatalf("adapter row has %d columns, want %d: %#v", len(rows[0]), len(want), rows[0])
	}
	for index, value := range want {
		if rows[0][index] != value {
			t.Fatalf("adapter row[%d] = %q, want %q (%#v)", index, rows[0][index], value, rows[0])
		}
	}
	if tables := hbaCollectTables(result); tables[0]["id"] != "hba_controllers" {
		t.Fatalf("first table = %#v", tables[0])
	}
}

// TestDiscoveryExcludesExpanderPHYs proves only host PHYs are counted; expander
// PHYs are named phy-<host>:<target>:<phy> and belong to the topology task.
func TestDiscoveryExcludesExpanderPHYs(t *testing.T) {
	f := oneDriveFixture("sdb")
	addPHY(f, 0, 0)
	addPHY(f, 0, 1)
	f.dir(sasPhysDir + "/phy-0:1:0")
	f.dir(sasPhysDir + "/phy-0:1:1")

	result := discoverHardware(f, fixtureTime(), "linux")

	if len(result.SCSIHosts) != 1 {
		t.Fatalf("hosts = %#v", result.SCSIHosts)
	}
	if host := result.SCSIHosts[0]; host.PHYs.Value != "2" || host.PHYs.State != stateOK {
		t.Fatalf("host PHY count = %#v, want 2", host.PHYs)
	}
}

// TestDiscoveryReportsPHYEnumerationFailure keeps a denied sas_phy class
// visible: hosts and their adapter report permission_denied, never zero PHYs.
func TestDiscoveryReportsPHYEnumerationFailure(t *testing.T) {
	f := sasFixture()
	f.deny(sasPhysDir)

	result := discoverHardware(f, fixtureTime(), "linux")

	if got := sourceByName(t, result, "sas_phy").State; got != statePermissionDenied {
		t.Fatalf("sas_phy source = %q, want %q", got, statePermissionDenied)
	}
	if result.Status != discoveryDegraded {
		t.Fatalf("status = %q, want %q", result.Status, discoveryDegraded)
	}
	if host := result.SCSIHosts[0]; host.PHYs.State != statePermissionDenied {
		t.Fatalf("host PHYs = %#v", host.PHYs)
	}
	if len(result.Adapters) != 1 || result.Adapters[0].PHYs.State != statePermissionDenied {
		t.Fatalf("adapter PHYs = %#v", result.Adapters)
	}
}

// TestDiscoveryNormalizesAdapterEvidence checks the driver formats at the
// boundary: bad SAS addresses are malformed, and the all-zero firmware
// placeholder is unavailable rather than version zero.
func TestDiscoveryNormalizesAdapterEvidence(t *testing.T) {
	f := sasFixture()
	f.file(scsiHostsDir+"/host0/host_sas_address", "not-an-address\n")
	f.file(scsiHostsDir+"/host0/version_fw", "00.00.00.00\n")

	result := discoverHardware(f, fixtureTime(), "linux")

	host := result.SCSIHosts[0]
	if host.SASAddress.State != stateMalformed || host.SASAddress.Value != "" {
		t.Fatalf("host SAS address = %#v", host.SASAddress)
	}
	if host.Firmware.State != stateMissing || host.Firmware.Value != "" {
		t.Fatalf("host firmware = %#v", host.Firmware)
	}
	adapter := result.Adapters[0]
	if adapter.SASAddress.State != stateMalformed || adapter.Firmware.State != stateMissing {
		t.Fatalf("adapter evidence = %#v", adapter)
	}
}

// TestReadPCIHexNormalizesKernelValues pins the capture boundary: the kernel
// prefix is optional and case-insensitive, while a value that is not exactly
// the expected number of hex digits stays malformed instead of being guessed at.
func TestReadPCIHexNormalizesKernelValues(t *testing.T) {
	cases := []struct {
		name  string
		input string
		value string
		state string
	}{
		{"kernel prefix", "0x8086\n", "8086", stateOK},
		{"uppercase prefix", "0X8086\n", "8086", stateOK},
		{"bare value", "8086\n", "8086", stateOK},
		{"padded", " 0x8086 \n", "8086", stateOK},
		{"uppercase digits", "0xABCD\n", "abcd", stateOK},
		{"prefix only", "0x\n", "", stateMalformed},
		{"short", "0x808\n", "", stateMalformed},
		{"long", "0x80860\n", "", stateMalformed},
		{"not hex", "0xzzzz\n", "", stateMalformed},
		{"missing", "", "", stateMissing},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			f := newFixture()
			name := pciDevicesDir + "/0000:03:00.0/vendor"
			f.file(name, testCase.input)

			got := readPCIHex(f, name, 4)

			if got.Value != testCase.value || got.State != testCase.state {
				t.Fatalf("readPCIHex = %#v, want value %q state %q", got, testCase.value, testCase.state)
			}
		})
	}
}

// TestDiscoveryRecordsAdapterFamilyConflict proves the firmware string cannot
// change the family but is never silently dropped: the disagreement reaches the
// result diagnostics, which also pins the identification-before-diagnostics
// wiring in the pass.
func TestDiscoveryRecordsAdapterFamilyConflict(t *testing.T) {
	f := sasFixture()
	f.file(scsiHostsDir+"/host0/version_product", "LSISAS3008\n")

	result := discoverHardware(f, fixtureTime(), "linux")

	if len(result.Adapters) != 1 || result.Adapters[0].Family != familySAS2308 {
		t.Fatalf("PCI identity lost to a product string: %#v", result.Adapters)
	}
	if len(result.Diagnostics) != 1 || !strings.Contains(result.Diagnostics[0], "LSISAS3008") {
		t.Fatalf("diagnostics = %#v", result.Diagnostics)
	}
}

// TestCollectorReportsAdapterMetricsAndHealth checks the collector-level
// contract: adapter counts, the host count kept alongside them, and the health
// and diagnostic wiring that a source-only test would miss.
func TestCollectorReportsAdapterMetricsAndHealth(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	initHbaSettings()
	sample := startSampler()
	defer sample.close()

	f := sasFixture()
	f.file(scsiHostsDir+"/host0/version_product", "LSISAS3008\n")
	found := discoverHardware(f, fixtureTime(), "linux")
	if found.Status != discoveryOK {
		t.Fatalf("status = %q, want %q", found.Status, discoveryOK)
	}
	if len(found.Diagnostics) != 1 || !strings.Contains(found.Diagnostics[0], "LSISAS3008") {
		t.Fatalf("diagnostics = %#v", found.Diagnostics)
	}
	values := metricValues(hbaCollectMetrics(currentHbaSettings(), sample, found))
	want := map[string]float64{
		"hba_controllers_total":        1,
		"hba_scsi_hosts_total":         1,
		"hba_adapters_unknown_total":   0,
		"hba_devices_total":            2,
		"hba_discovery_sources_failed": 0,
	}
	for name, value := range want {
		if values[name] != value {
			t.Fatalf("%s = %v, want %v (%#v)", name, values[name], value, values)
		}
	}

	unknown := sasFixture()
	unknown.file(pciDevicesDir+"/0000:03:00.0/device", "0x005b\n")
	unknownFound := discoverHardware(unknown, fixtureTime(), "linux")
	if unknownFound.Status != discoveryOK {
		t.Fatalf("an unknown controller degraded discovery: %q", unknownFound.Status)
	}
	if len(unknownFound.Diagnostics) != 0 {
		t.Fatalf("an unknown controller should not conflict: %#v", unknownFound.Diagnostics)
	}
	unknownValues := metricValues(hbaCollectMetrics(currentHbaSettings(), sample, unknownFound))
	if unknownValues["hba_adapters_unknown_total"] != 1 || unknownValues["hba_controllers_total"] != 1 {
		t.Fatalf("unknown adapter metrics = %#v", unknownValues)
	}
	rows := hbaAdapterRows(unknownFound)
	if len(rows) != 1 || rows[0][2] != "unknown" || rows[0][3] != "unknown family" {
		t.Fatalf("unknown adapter row = %#v", rows)
	}
}

// TestCollectResponseKeepsUnknownAdaptersHealthy pins the assembled collect
// response from a fixture: an unsupported controller is still a healthy pass,
// its row is present, and the adapter JSON the UI/history will consume carries
// the documented keys.
func TestCollectResponseKeepsUnknownAdaptersHealthy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	initHbaSettings()
	sample := startSampler()
	defer sample.close()

	unknown := sasFixture()
	unknown.file(pciDevicesDir+"/0000:03:00.0/device", "0x005b\n")
	found := discoverHardware(unknown, fixtureTime(), "linux")

	response := collectResponse(currentHbaSettings(), sample, found)
	if response["status"] != "ok" || response["healthy"] != true {
		t.Fatalf("collect response health = %#v", response)
	}
	message, _ := response["message"].(string)
	if !strings.Contains(message, "0 identified") {
		t.Fatalf("collect message = %q", message)
	}
	tables, ok := response["tables"].([]map[string]interface{})
	if !ok || len(tables) != 3 {
		t.Fatalf("collect tables = %#v", response["tables"])
	}
	pcieTableFound := false
	for _, table := range tables {
		if table["id"] == "hba_pcie_links" {
			pcieTableFound = true
		}
	}
	if !pcieTableFound {
		t.Fatalf("PCIe table missing: %#v", tables)
	}
	rows, ok := tables[0]["rows"].([][]string)
	if !ok || len(rows) != 1 || rows[0][3] != "unknown family" {
		t.Fatalf("adapter rows = %#v", tables[0]["rows"])
	}

	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal collect response: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal collect response: %v", err)
	}
	telemetry, _ := decoded["telemetry"].(map[string]interface{})
	snapshot, _ := telemetry["discovery"].(map[string]interface{})
	adapters, ok := snapshot["adapters"].([]interface{})
	if !ok || len(adapters) != 1 {
		t.Fatalf("adapter JSON = %#v", snapshot["adapters"])
	}
	adapter, _ := adapters[0].(map[string]interface{})
	if adapter["pci_address"] != "0000:03:00.0" || adapter["family"] != "unknown" ||
		adapter["model"] != "unknown" || adapter["supported"] != false {
		t.Fatalf("adapter JSON identity = %#v", adapter)
	}
	if adapter["vendor_id"] != "1000" || adapter["device_id"] != "005b" ||
		adapter["subsystem_vendor"] != "1028" || adapter["subsystem_device"] != "1f4e" {
		t.Fatalf("adapter JSON PCI keys = %#v", adapter)
	}
	revision, _ := adapter["revision"].(map[string]interface{})
	if revision["value"] != "05" {
		t.Fatalf("adapter JSON revision = %#v", adapter["revision"])
	}
	product, _ := adapter["product"].(map[string]interface{})
	board, _ := adapter["board_name"].(map[string]interface{})
	firmware, _ := adapter["firmware"].(map[string]interface{})
	if product["value"] != "LSISAS2308" || board["value"] != "LSI2308-IT" || firmware["value"] != "20.00.06.00" {
		t.Fatalf("adapter JSON evidence = %#v", adapter)
	}
	sasAddress, _ := adapter["sas_address"].(map[string]interface{})
	if sasAddress["value"] != "0x56c92bf000048d31" || sasAddress["state"] != "ok" {
		t.Fatalf("adapter JSON SAS address = %#v", adapter["sas_address"])
	}
	if _, ok := adapter["phys"].(map[string]interface{}); !ok {
		t.Fatalf("adapter JSON has no PHY field: %#v", adapter)
	}
	hosts, _ := adapter["hosts"].([]interface{})
	if len(hosts) != 1 || hosts[0] != "host0" {
		t.Fatalf("adapter JSON hosts = %#v", adapter["hosts"])
	}
}

// metricValues indexes collector metrics by name for assertions.
func metricValues(metrics []map[string]interface{}) map[string]float64 {
	values := make(map[string]float64, len(metrics))
	for _, metric := range metrics {
		name, _ := metric["name"].(string)
		value, _ := metric["value"].(float64)
		values[name] = value
	}
	return values
}

// TestCollectIncludesDiscoverySnapshot checks the collector contract: the pass
// is reported in telemetry and the tables are populated from it.
func TestCollectIncludesDiscoverySnapshot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	result := hbaResultOf(t, runRawHbaRPC(t, hbaRequest(
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.collect"}`,
	))[0])

	if result["status"] != "ok" {
		t.Fatalf("collect status = %v", result["status"])
	}
	telemetry, ok := result["telemetry"].(map[string]interface{})
	if !ok {
		t.Fatalf("collect telemetry missing: %#v", result)
	}
	snapshot, ok := telemetry["discovery"].(map[string]interface{})
	if !ok {
		t.Fatalf("collect telemetry has no discovery snapshot: %#v", telemetry)
	}
	for _, key := range []string{"platform", "timestamp", "status", "sources", "pci", "scsi_hosts", "adapters", "block_devices"} {
		if _, ok := snapshot[key]; !ok {
			t.Fatalf("discovery snapshot is missing %q: %#v", key, snapshot)
		}
	}
	observations, ok := telemetry["observations"].(map[string]interface{})
	if !ok {
		t.Fatalf("collect telemetry has no normalized observations: %#v", telemetry)
	}
	if observations["model_version"] != ModelVersion || observations["identity_contract"] != IdentityContractVersion {
		t.Fatalf("observations contract versions = %#v", observations)
	}
	if _, ok := observations["health"].(map[string]interface{}); !ok {
		t.Fatalf("observations have no health snapshot: %#v", observations)
	}
	// Real sysfs prints PCI identity as 0x-prefixed hex; no live function may
	// come back malformed, which is exactly what a bare-hex parser would do.
	pciEntries, _ := snapshot["pci"].([]interface{})
	for _, raw := range pciEntries {
		device, ok := raw.(map[string]interface{})
		if !ok {
			t.Fatalf("pci entry is not an object: %#v", raw)
		}
		for _, key := range []string{"vendor", "device", "subsystem_vendor", "subsystem_device", "class", "revision"} {
			field, ok := device[key].(map[string]interface{})
			if !ok {
				t.Fatalf("pci %v is missing %q: %#v", device["address"], key, device)
			}
			if field["state"] == stateMalformed {
				t.Fatalf("live sysfs PCI %v %q is malformed: %#v", device["address"], key, field)
			}
		}
	}
	tableIDs := map[string]bool{}
	tables, ok := result["tables"].([]interface{})
	if !ok {
		t.Fatalf("collect tables missing: %#v", result)
	}
	for _, raw := range tables {
		table, ok := raw.(map[string]interface{})
		if !ok {
			t.Fatalf("collect table is not an object: %#v", raw)
		}
		id, _ := table["id"].(string)
		tableIDs[id] = true
	}
	if !tableIDs["hba_controllers"] || !tableIDs["hba_devices"] || !tableIDs["hba_pcie_links"] {
		t.Fatalf("collector tables = %#v", tableIDs)
	}
}
