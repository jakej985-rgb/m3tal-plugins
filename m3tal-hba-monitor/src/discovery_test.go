package main

import (
	"io/fs"
	"path"
	"reflect"
	"runtime"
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

// link adds a symlink whose target is resolved relative to its directory, the
// way sysfs writes them.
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
// exposes, and no driver binding unless the caller adds the symlink.
func addController(f *fixtureSysfs, address, vendor, device, class string) {
	base := pciDevicesDir + "/" + address
	f.dir(base)
	f.file(base+"/vendor", vendor+"\n")
	f.file(base+"/device", device+"\n")
	f.file(base+"/subsystem_vendor", "1028\n")
	f.file(base+"/subsystem_device", "1f4e\n")
	f.file(base+"/class", class+"\n")
	f.file(base+"/revision", "05\n")
}

// addHost writes one SCSI host bound to a PCI function, as mpt3sas exposes it.
func addHost(f *fixtureSysfs, name, pciAddress, driver, uniqueID string) {
	base := scsiHostsDir + "/" + name
	f.dir(base)
	f.file(base+"/proc_name", driver+"\n")
	f.file(base+"/unique_id", uniqueID+"\n")
	f.link(base+"/device", "../../../"+pciDevicesDir+"/"+pciAddress)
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
	if len(unsupported.SCSIHosts) != 0 || len(unsupported.Devices) != 0 {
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

func TestDiscoveryIsDeterministic(t *testing.T) {
	first := discoverHardware(sasFixture(), fixtureTime(), "linux")
	second := discoverHardware(sasFixture(), fixtureTime(), "linux")

	if !reflect.DeepEqual(first.SCSIHosts, second.SCSIHosts) {
		t.Fatalf("hosts are not deterministic:\n%#v\n%#v", first.SCSIHosts, second.SCSIHosts)
	}
	if !reflect.DeepEqual(first.Devices, second.Devices) {
		t.Fatalf("devices are not deterministic:\n%#v\n%#v", first.Devices, second.Devices)
	}
	if !reflect.DeepEqual(first.PCI, second.PCI) {
		t.Fatalf("PCI functions are not deterministic:\n%#v\n%#v", first.PCI, second.PCI)
	}
}

// TestDiscoveryLiveSysfsIsBounded exercises the real reader on the host tree
// without asserting any particular hardware: whatever the kernel exposes, the
// pass must stay inside its budget and report valid states.
func TestDiscoveryLiveSysfsIsBounded(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("sysfs discovery is Linux-only")
	}
	reader := realSysfs{root: "/sys"}
	if _, err := reader.ReadDirNames(blockDevicesDir); err != nil {
		t.Skipf("no readable /sys/class/block on this host: %v", err)
	}

	result := discoverHardware(reader, time.Now(), runtime.GOOS)

	if result.DurationMS > int64(discoveryBudget/time.Millisecond)+1000 {
		t.Fatalf("discovery took %dms, over budget", result.DurationMS)
	}
	for _, source := range result.Sources {
		switch source.State {
		case stateOK, stateMissing, stateTruncated, statePermissionDenied, stateError:
		default:
			t.Fatalf("source %q reported unexpected state %q", source.Name, source.State)
		}
	}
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
	for _, key := range []string{"platform", "timestamp", "status", "sources", "scsi_hosts", "block_devices"} {
		if _, ok := snapshot[key]; !ok {
			t.Fatalf("discovery snapshot is missing %q: %#v", key, snapshot)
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
	if !tableIDs["hba_controllers"] || !tableIDs["hba_devices"] {
		t.Fatalf("collector tables = %#v", tableIDs)
	}
}
