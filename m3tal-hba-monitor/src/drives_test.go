package main

import (
	"strings"
	"testing"
	"time"
)

// driveRecord describes one synthetic SCSI disk with explicit vendor, serial,
// WWID and capacity, so identity and protocol evidence can be varied one field
// at a time without changing the discovery helpers.
type driveRecord struct {
	KernelName  string
	SCSIAddress string
	Vendor      string
	Model       string
	Serial      string
	WWID        string
	Size        string
}

func addDriveRecord(f *fixtureSysfs, record driveRecord) {
	addDevice(f, record.KernelName, record.SCSIAddress, record.Model, record.WWID)
	scsiDir := "class/scsi_device/" + record.SCSIAddress
	f.file(scsiDir+"/type", "0\n")
	f.file(scsiDir+"/vendor", record.Vendor+"\n")
	if record.Serial == "" {
		delete(f.files, scsiDir+"/serial")
	} else {
		f.file(scsiDir+"/serial", record.Serial+"\n")
	}
	if record.Size != "" {
		f.file(blockDevicesDir+"/"+record.KernelName+"/size", record.Size+"\n")
	}
}

// removeDriveIdentifiers makes a drive's WWID and serial unavailable, leaving
// only its transient SCSI path.
func removeDriveIdentifiers(f *fixtureSysfs, kernelName, scsiAddress string) {
	delete(f.files, blockDevicesDir+"/"+kernelName+"/wwid")
	delete(f.files, "class/scsi_device/"+scsiAddress+"/serial")
}

// addSASDriveEvidence writes one SAS end device and its SCSI target children, the
// shape the SAS transport class uses to associate a disk with its SAS address.
func addSASDriveEvidence(f *fixtureSysfs, name, sasAddress string, scsiAddresses ...string) {
	base := sasDevicesDir + "/" + name
	f.dir(base)
	f.file(base+"/sas_address", sasAddress+"\n")
	target := base + "/target0:0"
	f.dir(target)
	for _, address := range scsiAddresses {
		f.dir(target + "/" + address)
	}
}

// addSAS2308ControllerHost writes the controller and host shape shared by the
// drive fixtures.
func addSAS2308ControllerHost(f *fixtureSysfs) {
	addController(f, "0000:03:00.0", "1000", "0086", "010700")
	f.link("bus/pci/devices/0000:03:00.0/driver", "../../../bus/pci/drivers/mpt3sas")
	addHost(f, "host0", "0000:03:00.0", "mpt3sas", "5 6c92bf000048d31")
	addHostIdentity(f, "host0", "LSISAS2308", "LSI2308-IT", "0x56c92bf000048d31", "20.00.06.00")
}

// sas2308Fixture is the controller/host shape shared by drive fixtures that do
// not need the two-drive baseline.
func sas2308Fixture() *fixtureSysfs {
	f := newFixture()
	addSAS2308ControllerHost(f)
	return f
}

// driveFixture is a SAS2308 with one SAS drive and one SATA SSD. The SAS drive
// carries a WWID, serial, SAS end-device evidence and a 4 TB capacity; the SATA
// SSD has no WWID and falls back to its serial.
func driveFixture() *fixtureSysfs {
	f := sas2308Fixture()
	addDriveRecord(f, driveRecord{
		KernelName: "sdb", SCSIAddress: "0:0:0:0", Vendor: "SEAGATE",
		Model: "ST4000NM0035", Serial: "Z1Z2ABCD", WWID: "5000c500a1b2c3d4", Size: "7814037168",
	})
	addSamsungSATADrive(f, "sdc", "0:0:1:0")
	addSASDriveEvidence(f, "end_device-0:0", "0x5000c500a1b2c3d4", "0:0:0:0")
	return f
}

// addSamsungSATADrive is the ATA-vendor, serial-only SSD shared by the baseline
// and SATA-topology fixtures.
func addSamsungSATADrive(f *fixtureSysfs, kernelName, scsiAddress string) {
	addDriveRecord(f, driveRecord{
		KernelName: kernelName, SCSIAddress: scsiAddress, Vendor: "ATA",
		Model: "SAMSUNG MZ7LH480", Serial: "S3T4NJ0K", Size: "937703088",
	})
}

// addSATAOverSASTopology puts the SATA SSD behind its own SAS port/endpoint.
func addSATAOverSASTopology(f *fixtureSysfs) {
	addSASPortRecord(f, sasPortFixture{
		Name: "port-0:1", PHYNames: []string{"phy-0:2"},
		Endpoint: "end_device-0:1", EndpointSAS: "0x5000c500a1b2c3d5", SCSIAddress: "0:0:1:0",
	})
	addSamsungSATADrive(f, "sdc", "0:0:1:0")
}

// addMotherboardSATADrive puts one AHCI disk in the same tree. Its host is a
// real PCI function but not a storage controller the adapter registry claims.
func addMotherboardSATADrive(f *fixtureSysfs) {
	addController(f, "0000:00:17.0", "8086", "a382", "010601")
	addHost(f, "host1", "0000:00:17.0", "ahci", "0")
	addDriveRecord(f, driveRecord{
		KernelName: "sda", SCSIAddress: "1:0:0:0", Vendor: "ATA",
		Model: "WDC WD40EFRX", Serial: "WD-1", WWID: "ata-WDC_WD40EFRX_WD-1", Size: "7814037168",
	})
}

// addHBAOpticalDrive adds an optical block device on the same HBA host. It is a
// SCSI block device but not a disk, so it must stay raw evidence only.
func addHBAOpticalDrive(f *fixtureSysfs) {
	addDevice(f, "sr0", "0:0:2:0", "DVD-ROM", "")
	f.file("class/scsi_device/0:0:2:0/type", "5\n")
	f.file("class/scsi_device/0:0:2:0/vendor", "HL-DT-ST\n")
	f.file(blockDevicesDir+"/sr0/size", "2097151\n")
}

// addDuplicateWWIDDrive adds a second disk whose stable WWID collides with the
// SAS drive in driveFixture, so lifecycle ambiguity can be exercised.
func addDuplicateWWIDDrive(f *fixtureSysfs, kernelName, scsiAddress string) {
	addDriveRecord(f, driveRecord{
		KernelName: kernelName, SCSIAddress: scsiAddress, Vendor: "SEAGATE",
		Model: "ST4000NM0035", Serial: "DUPLICATE-" + kernelName,
		WWID: "5000c500a1b2c3d4", Size: "7814037168",
	})
}

func driveByKernel(t *testing.T, found DiscoveryResult, kernelName string) BlockDevice {
	t.Helper()
	for _, device := range found.Devices {
		if device.KernelName == kernelName {
			return device
		}
	}
	t.Fatalf("drive %q missing from %#v", kernelName, found.Devices)
	return BlockDevice{}
}

func storageDeviceByPath(t *testing.T, set ObservationSet, linuxPath string) StorageDevice {
	t.Helper()
	for _, device := range set.StorageDevices {
		if device.LinuxPath == linuxPath {
			return device
		}
	}
	t.Fatalf("storage device %q missing from %#v", linuxPath, set.StorageDevices)
	return StorageDevice{}
}

func findDriveChange(changes []DriveChange, kind string) (DriveChange, bool) {
	for _, change := range changes {
		if change.Kind == kind {
			return change, true
		}
	}
	return DriveChange{}, false
}

func requireStorageDeviceCount(t *testing.T, set ObservationSet, want int) []StorageDevice {
	t.Helper()
	if len(set.StorageDevices) != want {
		t.Fatalf("storage devices = %#v, want %d", set.StorageDevices, want)
	}
	return set.StorageDevices
}

func requireHBAStorageDevices(t *testing.T, found DiscoveryResult, want int) []BlockDevice {
	t.Helper()
	drives := hbaStorageDevices(found)
	if len(drives) != want {
		t.Fatalf("HBA drives = %#v, want %d", drives, want)
	}
	return drives
}

func requireDriveChange(t *testing.T, changes []DriveChange, kind string) DriveChange {
	t.Helper()
	change, ok := findDriveChange(changes, kind)
	if !ok {
		t.Fatalf("%s change missing: %#v", kind, changes)
	}
	return change
}

func requireNoDriveChange(t *testing.T, changes []DriveChange, kind string) {
	t.Helper()
	if _, ok := findDriveChange(changes, kind); ok {
		t.Fatalf("%s change should be absent: %#v", kind, changes)
	}
}

func requireNoDriveChanges(t *testing.T, tracker *driveTracker, found DiscoveryResult, at time.Time) {
	t.Helper()
	if changes := tracker.observe(found.Devices, true, at); len(changes) != 0 {
		t.Fatalf("unexpected lifecycle changes: %#v", changes)
	}
}

func requireDriveRemoval(t *testing.T, changes []DriveChange, key string) DriveChange {
	t.Helper()
	for _, change := range changes {
		if change.Kind == driveChangeRemoved && change.SubjectKey == key {
			return change
		}
	}
	t.Fatalf("removal for %s missing: %#v", key, changes)
	return DriveChange{}
}

func requireFinding(t *testing.T, findings []DiagnosticFinding, code string) DiagnosticFinding {
	t.Helper()
	for _, finding := range findings {
		if finding.Code == code {
			return finding
		}
	}
	t.Fatalf("%s finding missing: %#v", code, findings)
	return DiagnosticFinding{}
}

func requireTextMeasurement(t *testing.T, measurement Measurement, want string) {
	t.Helper()
	if !measurement.Available() || measurement.Text != want {
		t.Fatalf("measurement = %#v, want text %q", measurement, want)
	}
}

func requireNumberMeasurement(t *testing.T, measurement Measurement, want float64, unit string) {
	t.Helper()
	if !measurement.Available() || measurement.Value == nil || *measurement.Value != want ||
		measurement.Unit != unit {
		t.Fatalf("measurement = %#v, want %v %s", measurement, want, unit)
	}
}

func requireUnavailable(t *testing.T, measurement Measurement) {
	t.Helper()
	if measurement.Available() || measurement.Value != nil || measurement.Text != "" {
		t.Fatalf("measurement should be unavailable: %#v", measurement)
	}
}

func requireMetric(t *testing.T, values map[string]float64, name string, want float64) {
	t.Helper()
	if values[name] != want {
		t.Fatalf("%s = %v, want %v (%#v)", name, values[name], want, values)
	}
}

// baselineOneDrive establishes the first complete pass for one WWID drive and
// returns the tracker, its result and the drive's first-seen timestamp.
func baselineOneDrive(t *testing.T) (*driveTracker, DiscoveryResult, string) {
	t.Helper()
	tracker := newDriveTracker()
	found := discoverHardware(oneDriveFixture("sdb"), fixtureTime(), "linux")
	if changes := tracker.observe(found.Devices, true, fixtureTime()); len(changes) != 0 {
		t.Fatalf("baseline produced changes: %#v", changes)
	}
	return tracker, found, requireHBAStorageDevices(t, found, 1)[0].FirstSeen
}

// removeDrivePass scans a tree where the drive is gone and records the complete
// pass on the tracker.
func removeDrivePass(t *testing.T, tracker *driveTracker, at time.Time) DiscoveryResult {
	t.Helper()
	removed := oneDriveFixture("sdb")
	deleteFixtureTree(removed, blockDevicesDir)
	found := discoverHardware(removed, at, "linux")
	if len(found.Devices) != 0 {
		t.Fatalf("removed fixture still lists drives: %#v", found.Devices)
	}
	found.DriveChanges = tracker.observe(found.Devices, true, at)
	return found
}

// TestDriveDiscoveryClassifiesProtocols covers the raw evidence: attachment
// comes from the controller topology, and protocol only from an ATA vendor or a
// valid SAS endpoint.
func TestDriveDiscoveryClassifiesProtocols(t *testing.T) {
	found := discoverHardware(driveFixture(), fixtureTime(), "linux")
	if found.Status != discoveryOK {
		t.Fatalf("status = %q (sources %#v)", found.Status, found.Sources)
	}

	sas := driveByKernel(t, found, "sdb")
	wantSAS := DriveEvidence{
		Attachment: driveAttachmentHBA, AttachmentBasis: attachmentBasisAdapter,
		Protocol: driveProtocolSAS, ProtocolBasis: driveProtocolBasisSASAddress,
	}
	if sas.DriveEvidence != wantSAS {
		t.Fatalf("SAS drive evidence = %#v", sas.DriveEvidence)
	}
	if !sas.SASAddress.Available() || sas.SASAddress.Value != "0x5000c500a1b2c3d4" {
		t.Fatalf("SAS drive address = %#v", sas.SASAddress)
	}
	if sas.Identity != "5000c500a1b2c3d4" || sas.IdentityBasis != "wwid" {
		t.Fatalf("SAS display identity = %q / %q", sas.Identity, sas.IdentityBasis)
	}

	sata := driveByKernel(t, found, "sdc")
	wantSATA := DriveEvidence{
		Attachment: driveAttachmentHBA, AttachmentBasis: attachmentBasisAdapter,
		Protocol: driveProtocolSATA, ProtocolBasis: driveProtocolBasisATAVendor,
	}
	if sata.DriveEvidence != wantSATA {
		t.Fatalf("SATA drive evidence = %#v", sata.DriveEvidence)
	}
	if sata.SASAddress.State != stateMissing {
		t.Fatalf("SATA drive inherited a SAS address: %#v", sata.SASAddress)
	}
}

// TestStorageDeviceMapsSASDrive covers the normalized SAS record: identity,
// controller association, captured attributes, capacity and ownership.
func TestStorageDeviceMapsSASDrive(t *testing.T) {
	set := buildObservationSet(discoverHardware(driveFixture(), fixtureTime(), "linux"))
	requireStorageDeviceCount(t, set, 2)
	sas := storageDeviceByPath(t, set, "/dev/sdb")

	if sas.Identity.StableID != "device:wwid:5000c500a1b2c3d4" ||
		sas.Identity.Basis != IdentityBasisWWID || !sas.Identity.Correlatable {
		t.Fatalf("SAS identity = %#v", sas.Identity)
	}
	if sas.ControllerKey != "controller:sas:0x56c92bf000048d31" || sas.SCSIAddress != "0:0:0:0" {
		t.Fatalf("SAS controller/path association = %#v", sas)
	}
	requireTextMeasurement(t, sas.WWN, "5000c500a1b2c3d4")
	if sas.WWN.Source != "sysfs:/sys/class/block/sdb/wwid" {
		t.Fatalf("WWN source = %q", sas.WWN.Source)
	}
	requireTextMeasurement(t, sas.SASAddress, "0x5000c500a1b2c3d4")
	requireNumberMeasurement(t, sas.Capacity, 4000787030016, "bytes")
	requireTextMeasurement(t, sas.Firmware, "0005")
	if sas.HealthOwnership != healthOwnershipFor(driveProtocolSAS) {
		t.Fatalf("SAS health ownership = %#v", sas.HealthOwnership)
	}
	if sas.Health.SASSCSI.Availability != AvailabilityUnknown || sas.Health.SASSCSI.Status != HealthUnknown {
		t.Fatalf("SAS/SCSI health should stay uncollected: %#v", sas.Health.SASSCSI)
	}
	if !strings.Contains(set.Health.Device.Summary, "2 HBA-attached") {
		t.Fatalf("device health summary = %q", set.Health.Device.Summary)
	}
}

// TestDriveWWNReportsTheAttributeItRead keeps provenance accurate when the
// block-level WWID is absent and the SCSI-device attribute supplies it.
func TestDriveWWNReportsTheAttributeItRead(t *testing.T) {
	f := driveFixture()
	delete(f.files, blockDevicesDir+"/sdb/wwid")
	f.file(blockDevicesDir+"/sdb/device/wwid", "5000c500a1b2c3d4\n")

	found := discoverHardware(f, fixtureTime(), "linux")
	raw := driveByKernel(t, found, "sdb")
	wantSource := "sysfs:/sys/class/block/sdb/device/wwid"
	if raw.WWIDSource != wantSource || !raw.WWID.Available() {
		t.Fatalf("fallback WWID evidence = %#v / %q", raw.WWID, raw.WWIDSource)
	}
	device := storageDeviceByPath(t, buildObservationSet(found), "/dev/sdb")
	if device.WWN.Source != wantSource {
		t.Fatalf("normalized WWN source = %q, want %q", device.WWN.Source, wantSource)
	}
}

// TestStorageDeviceMapsSATADriveOwnership covers the serial fallback and the
// explicit split between HBA Monitor's SAS/SCSI domain and m3tal-smart's ATA
// SMART telemetry.
func TestStorageDeviceMapsSATADriveOwnership(t *testing.T) {
	set := buildObservationSet(discoverHardware(driveFixture(), fixtureTime(), "linux"))
	sata := storageDeviceByPath(t, set, "/dev/sdc")

	if sata.Identity.StableID != "device:serial:s3t4nj0k" || sata.Identity.Basis != IdentityBasisSerial {
		t.Fatalf("SATA identity = %#v", sata.Identity)
	}
	if sata.Protocol != driveProtocolSATA {
		t.Fatalf("SATA protocol = %q", sata.Protocol)
	}
	requireUnavailable(t, sata.WWN)
	requireUnavailable(t, sata.SASAddress)
	wantOwnership := HealthOwnership{
		SASSCSI: healthOwnerHBA, ATASMART: healthOwnerSmart, NVMe: healthOwnerNotApplicable,
	}
	if sata.HealthOwnership != wantOwnership {
		t.Fatalf("SATA health ownership = %#v", sata.HealthOwnership)
	}
	if sata.Health.ATASMART.Status != HealthUnsupported ||
		sata.Health.ATASMART.Availability != AvailabilityUnsupported ||
		sata.Health.ATASMART.Source != healthProcessSmart {
		t.Fatalf("ATA SMART should be unsupported and smart-owned: %#v", sata.Health.ATASMART)
	}
}

// TestDriveUnknownProtocolOwnershipStaysUnresolved proves an unproven protocol
// does not silently assign ATA SMART to either plugin.
func TestDriveUnknownProtocolOwnershipStaysUnresolved(t *testing.T) {
	f := sas2308Fixture()
	addDriveRecord(f, driveRecord{
		KernelName: "sdb", SCSIAddress: "0:0:0:0", Vendor: "SEAGATE",
		Model: "ST4000NM0035", Serial: "SERIAL-X", Size: "1000",
	})

	set := buildObservationSet(discoverHardware(f, fixtureTime(), "linux"))
	device := requireStorageDeviceCount(t, set, 1)[0]
	if device.Protocol != driveProtocolUnknown {
		t.Fatalf("protocol = %q", device.Protocol)
	}
	want := HealthOwnership{
		SASSCSI: healthOwnerHBA, ATASMART: healthOwnerUnknown, NVMe: healthOwnerNotApplicable,
	}
	if device.HealthOwnership != want {
		t.Fatalf("unknown-protocol ownership = %#v", device.HealthOwnership)
	}
	if device.Health.ATASMART.Status != HealthUnknown ||
		device.Health.ATASMART.Availability != AvailabilityUnknown ||
		device.Health.ATASMART.Source != healthOwnerUnknown {
		t.Fatalf("unknown-protocol ATA SMART should be unresolved: %#v", device.Health.ATASMART)
	}
}

// TestDriveDiscoveryExcludesNonDiskSCSIBlockDevices proves an optical block
// device on an HBA host never becomes a drive.
func TestDriveDiscoveryExcludesNonDiskSCSIBlockDevices(t *testing.T) {
	f := driveFixture()
	addHBAOpticalDrive(f)
	found := discoverHardware(f, fixtureTime(), "linux")
	if len(found.Devices) != 3 {
		t.Fatalf("raw snapshot should keep the optical block device: %#v", found.Devices)
	}
	optical := driveByKernel(t, found, "sr0")
	if optical.Attachment != driveAttachmentNonDisk || optical.AttachmentBasis != attachmentBasisNotADisk {
		t.Fatalf("optical attachment evidence = %#v", optical.DriveEvidence)
	}
	if !strings.Contains(strings.Join(found.Diagnostics, ";"), "not direct-access disks") {
		t.Fatalf("non-disk exclusion evidence missing: %#v", found.Diagnostics)
	}
	requireHBAStorageDevices(t, found, 2)
	requireStorageDeviceCount(t, buildObservationSet(found), 2)
	if rows := hbaDeviceRows(found); len(rows) != 2 {
		t.Fatalf("optical device reached the drive table: %#v", rows)
	}
}

// TestDriveDiscoveryExcludesNonHBADevices proves a motherboard SATA disk is kept
// as raw evidence but never becomes an HBA drive, observation or collector row.
func TestDriveDiscoveryExcludesNonHBADevices(t *testing.T) {
	f := driveFixture()
	addMotherboardSATADrive(f)
	found := discoverHardware(f, fixtureTime(), "linux")
	if len(found.Devices) != 3 {
		t.Fatalf("raw snapshot should keep every SCSI disk: %#v", found.Devices)
	}

	ahci := driveByKernel(t, found, "sda")
	want := DriveEvidence{
		Attachment: driveAttachmentNonHBA, AttachmentBasis: attachmentBasisHostNotAdapter,
		Protocol: driveProtocolSATA, ProtocolBasis: driveProtocolBasisATAVendor,
	}
	if ahci.DriveEvidence != want {
		t.Fatalf("motherboard SATA evidence = %#v", ahci.DriveEvidence)
	}
	if !strings.Contains(strings.Join(found.Diagnostics, ";"), "not on a monitored HBA") {
		t.Fatalf("exclusion evidence missing: %#v", found.Diagnostics)
	}

	for _, device := range requireHBAStorageDevices(t, found, 2) {
		if device.KernelName == "sda" {
			t.Fatal("motherboard SATA disk was attributed to an HBA")
		}
	}
	set := buildObservationSet(found)
	requireStorageDeviceCount(t, set, 2)
	for _, device := range set.StorageDevices {
		if device.LinuxPath == "/dev/sda" {
			t.Fatalf("non-HBA disk reached the normalized model: %#v", device)
		}
	}
	rows := hbaDeviceRows(found)
	if len(rows) != 2 {
		t.Fatalf("collector drive rows = %#v", rows)
	}
	for _, row := range rows {
		if row[2] != "/dev/sdc" {
			continue
		}
		// The serial-only SATA drive must show the same stable identity the
		// model uses, not its transient SCSI address.
		if row[0] != "device:serial:s3t4nj0k" || row[1] != string(IdentityBasisSerial) {
			t.Fatalf("serial-only drive table identity = %#v", row[:2])
		}
	}
}

// TestCollectorSeparatesHBADrives pins the drive metrics and message split.
func TestCollectorSeparatesHBADrives(t *testing.T) {
	f := driveFixture()
	addMotherboardSATADrive(f)
	addHBAOpticalDrive(f)
	found := discoverHardware(f, fixtureTime(), "linux")

	values := metricValues(hbaCollectMetrics(currentHbaSettingsForTest(t), startSamplerForTest(t), found))
	requireMetric(t, values, "hba_devices_total", 2)
	requireMetric(t, values, "hba_non_hba_block_devices_total", 1)
	requireMetric(t, values, "hba_non_disk_block_devices_total", 1)
	requireMetric(t, values, "hba_drive_protocol_sas_total", 1)
	requireMetric(t, values, "hba_drive_protocol_sata_total", 1)
	requireMetric(t, values, "hba_drive_protocol_unknown_total", 0)

	message := discoveryMessage(found)
	if !strings.Contains(message, "2 HBA-attached drive(s)") ||
		!strings.Contains(message, "1 non-HBA") || !strings.Contains(message, "1 non-disk") {
		t.Fatalf("discovery message = %q", message)
	}
}

// currentHbaSettingsForTest and startSamplerForTest keep metric tests independent
// of the daemon's real settings file.
func currentHbaSettingsForTest(t *testing.T) hbaSettings {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	initHbaSettings()
	return currentHbaSettings()
}

func startSamplerForTest(t *testing.T) *sampler {
	t.Helper()
	sample := startSampler()
	t.Cleanup(sample.close)
	return sample
}

// TestDrivePathRenumberingKeepsOneStableDrive covers /dev/sdX renumbering in the
// tracker: the stable identity survives and the move is not a removal or add.
func TestDrivePathRenumberingKeepsOneStableDrive(t *testing.T) {
	tracker, _, firstSeen := baselineOneDrive(t)

	second := discoverHardware(oneDriveFixture("sdz"), fixtureTime().Add(time.Minute), "linux")
	changes := tracker.observe(second.Devices, true, fixtureTime().Add(time.Minute))
	moved := requireHBAStorageDevices(t, second, 1)[0]
	if !moved.PathChanged || moved.PreviousKernelName != "sdb" || moved.Rediscovered {
		t.Fatalf("renumbered drive evidence = %#v", moved)
	}
	if moved.FirstSeen != firstSeen || moved.LastSeen != fixtureTime().Add(time.Minute).UTC().Format(time.RFC3339) {
		t.Fatalf("first/last seen = %q / %q", moved.FirstSeen, moved.LastSeen)
	}
	change := requireDriveChange(t, changes, driveChangePathChanged)
	if change.PreviousLinuxPath != "/dev/sdb" || change.LinuxPath != "/dev/sdz" {
		t.Fatalf("path change = %#v", change)
	}
	requireNoDriveChange(t, changes, driveChangeRemoved)
	requireNoDriveChange(t, changes, driveChangeAdded)
}

// TestDriveRenumberingKeepsOneObservation proves the normalized model keeps one
// drive and records the previous path as a device-domain finding.
func TestDriveRenumberingKeepsOneObservation(t *testing.T) {
	tracker, first, firstSeen := baselineOneDrive(t)
	firstDevice := requireStorageDeviceCount(t, buildObservationSet(first), 1)[0]

	second := discoverHardware(oneDriveFixture("sdz"), fixtureTime().Add(time.Minute), "linux")
	second.DriveChanges = tracker.observe(second.Devices, true, fixtureTime().Add(time.Minute))
	set := buildObservationSet(second)
	device := requireStorageDeviceCount(t, set, 1)[0]
	if device.Key != firstDevice.Key || device.Identity.StableID != firstDevice.Identity.StableID {
		t.Fatalf("renumbering duplicated the drive: %q / %q", device.Key, firstDevice.Key)
	}
	if device.LinuxPath != "/dev/sdz" || !device.PathChanged || device.PreviousLinuxPath != "/dev/sdb" {
		t.Fatalf("normalized path history = %#v", device)
	}
	if device.FirstSeen != firstSeen || device.LastSeen == "" {
		t.Fatalf("normalized first/last seen = %q / %q", device.FirstSeen, device.LastSeen)
	}
	finding := requireFinding(t, set.Findings, driveChangePathChanged)
	if finding.Domain != DomainDevice || finding.SubjectKey != device.Key {
		t.Fatalf("path change finding = %#v", finding)
	}
}

// TestDriveDisappearanceIsRecorded covers a complete pass that no longer lists a
// previously known drive.
func TestDriveDisappearanceIsRecorded(t *testing.T) {
	tracker, _, firstSeen := baselineOneDrive(t)
	removedPass := removeDrivePass(t, tracker, fixtureTime().Add(time.Minute))

	removal := requireDriveChange(t, removedPass.DriveChanges, driveChangeRemoved)
	if removal.SubjectKey != "device:wwid:5000c500a1b2c3d4" || removal.PreviousLinuxPath != "/dev/sdb" {
		t.Fatalf("removal = %#v", removal)
	}
	if removal.FirstSeen != firstSeen || removal.LastSeen != firstSeen {
		t.Fatalf("removal lost first/last seen: %#v", removal)
	}
	finding := requireFinding(t, buildObservationSet(removedPass).Findings, driveChangeRemoved)
	if finding.Domain != DomainDevice || finding.Severity != "warning" {
		t.Fatalf("removal finding = %#v", finding)
	}
}

// TestDriveRediscoveryKeepsFirstSeen proves a returning drive is not a new one.
func TestDriveRediscoveryKeepsFirstSeen(t *testing.T) {
	tracker, _, firstSeen := baselineOneDrive(t)
	removeDrivePass(t, tracker, fixtureTime().Add(time.Minute))

	returned := discoverHardware(oneDriveFixture("sdb"), fixtureTime().Add(2*time.Minute), "linux")
	returned.DriveChanges = tracker.observe(returned.Devices, true, fixtureTime().Add(2*time.Minute))
	rediscovery := requireDriveChange(t, returned.DriveChanges, driveChangeRediscovered)
	if rediscovery.SubjectKey != "device:wwid:5000c500a1b2c3d4" || rediscovery.FirstSeen != firstSeen {
		t.Fatalf("rediscovery = %#v", rediscovery)
	}
	device := requireHBAStorageDevices(t, returned, 1)[0]
	if !device.Rediscovered || device.FirstSeen != firstSeen {
		t.Fatalf("returned drive evidence = %#v", device)
	}
	requireNoDriveChange(t, returned.DriveChanges, driveChangeAdded)
}

// TestDriveHotplugAfterBaselineIsRecorded covers a drive added between complete
// passes, the same lifecycle the topology tracker reports for a hot-add.
func TestDriveHotplugAfterBaselineIsRecorded(t *testing.T) {
	tracker, _, _ := baselineOneDrive(t)

	hotplugged := oneDriveFixture("sdb")
	addDriveRecord(hotplugged, driveRecord{
		KernelName: "sdc", SCSIAddress: "0:0:1:0", Vendor: "ATA",
		Model: "ST600MM0006", Serial: "SERIAL-C", WWID: "5000c500a1b2c3d5", Size: "1172208240",
	})
	next := discoverHardware(hotplugged, fixtureTime().Add(time.Minute), "linux")
	next.DriveChanges = tracker.observe(next.Devices, true, fixtureTime().Add(time.Minute))
	added := requireDriveChange(t, next.DriveChanges, driveChangeAdded)
	if added.SubjectKey != "device:wwid:5000c500a1b2c3d5" || added.LinuxPath != "/dev/sdc" {
		t.Fatalf("hotplug change = %#v", added)
	}
	requireStorageDeviceCount(t, buildObservationSet(next), 2)
	requireFinding(t, buildObservationSet(next).Findings, driveChangeAdded)
}

// TestDriveIdentityEvidenceChangeKeepsLifecycle proves a WWID disappearing and
// then returning changes the primary key without fabricating remove/add events,
// because the SAS and serial aliases still identify the same drive.
func TestDriveIdentityEvidenceChangeKeepsLifecycle(t *testing.T) {
	tracker := newDriveTracker()
	now := fixtureTime()
	first := discoverHardware(driveFixture(), now, "linux")
	requireNoDriveChanges(t, tracker, first, now)
	firstSeen := driveByKernel(t, first, "sdb").FirstSeen

	withoutWWID := driveFixture()
	delete(withoutWWID.files, blockDevicesDir+"/sdb/wwid")
	secondAt := now.Add(time.Minute)
	second := discoverHardware(withoutWWID, secondAt, "linux")
	requireNoDriveChanges(t, tracker, second, secondAt)
	if sdb := driveByKernel(t, second, "sdb"); sdb.WWID.Available() || sdb.IdentityBasis != "sas_address" {
		t.Fatalf("WWID loss did not fall back to SAS: %#v", sdb)
	}

	thirdAt := now.Add(2 * time.Minute)
	third := discoverHardware(driveFixture(), thirdAt, "linux")
	requireNoDriveChanges(t, tracker, third, thirdAt)

	empty := driveFixture()
	deleteFixtureTree(empty, blockDevicesDir)
	goneAt := now.Add(3 * time.Minute)
	gone := discoverHardware(empty, goneAt, "linux")
	changes := tracker.observe(gone.Devices, true, goneAt)
	removal := requireDriveRemoval(t, changes, "device:wwid:5000c500a1b2c3d4")
	if removal.FirstSeen != firstSeen || removal.LastSeen != thirdAt.UTC().Format(time.RFC3339) {
		t.Fatalf("identity change lost lifecycle history: %#v", removal)
	}
}

// TestDriveDuplicateIdentityDoesNotFabricateLifecycle keeps two drives that
// share one stable ID from producing a false removal/add pair when the duplicate
// set changes, and marks both table rows ambiguous while both are present.
func TestDriveDuplicateIdentityDoesNotFabricateLifecycle(t *testing.T) {
	f := driveFixture()
	addDuplicateWWIDDrive(f, "sdd", "0:0:2:0")
	now := fixtureTime()
	found := discoverHardware(f, now, "linux")

	tracker := newDriveTracker()
	requireNoDriveChanges(t, tracker, found, now)
	ambiguous := 0
	for _, row := range hbaDeviceRows(found) {
		if row[1] == "ambiguous" {
			ambiguous++
		}
	}
	if ambiguous != 2 {
		t.Fatalf("ambiguous table rows = %d, want 2 (%#v)", ambiguous, hbaDeviceRows(found))
	}

	// One duplicate disappears. The survivor must not become a fabricated
	// drive_added just because its key was previously ambiguous.
	next := discoverHardware(driveFixture(), now.Add(time.Minute), "linux")
	requireNoDriveChanges(t, tracker, next, now.Add(time.Minute))

	empty := driveFixture()
	deleteFixtureTree(empty, blockDevicesDir)
	gone := discoverHardware(empty, now.Add(2*time.Minute), "linux")
	changes := tracker.observe(gone.Devices, true, now.Add(2*time.Minute))
	removal := requireDriveRemoval(t, changes, "device:wwid:5000c500a1b2c3d4")
	if removal.FirstSeen != now.Add(time.Minute).UTC().Format(time.RFC3339) {
		t.Fatalf("ambiguous first-seen was fabricated: %#v", removal)
	}
}

// TestDriveAmbiguousPassDoesNotStallLaterRemoval covers a drive that is unique,
// then ambiguous, then gone. Ambiguity suppresses lifecycle reports while it
// lasts, but it must not leave the tracker unable to conclude that the identity
// disappeared.
func TestDriveAmbiguousPassDoesNotStallLaterRemoval(t *testing.T) {
	tracker, _, _ := baselineOneDrive(t)

	ambiguous := oneDriveFixture("sdb")
	addDuplicateWWIDDrive(ambiguous, "sdc", "0:0:1:0")
	at := fixtureTime().Add(time.Minute)
	found := discoverHardware(ambiguous, at, "linux")
	if changes := tracker.observe(found.Devices, true, at); len(changes) != 0 {
		t.Fatalf("ambiguous pass fabricated lifecycle changes: %#v", changes)
	}

	removed := removeDrivePass(t, tracker, fixtureTime().Add(2*time.Minute))
	requireDriveRemoval(t, removed.DriveChanges, "device:wwid:5000c500a1b2c3d4")
}

// TestDriveIdentityChangeIntoAmbiguousKeyDoesNotFabricateRemoval covers a drive
// that loses its WWID while another drive appears with the same serial. The two
// now share one key, but the original drive is still present: it must not be
// reported removed until the identity actually disappears.
func TestDriveIdentityChangeIntoAmbiguousKeyDoesNotFabricateRemoval(t *testing.T) {
	tracker, _, _ := baselineOneDrive(t)
	now := fixtureTime()

	f := oneDriveFixture("sdb")
	delete(f.files, blockDevicesDir+"/sdb/wwid")
	addDriveRecord(f, driveRecord{
		KernelName: "sdc", SCSIAddress: "0:0:1:0", Vendor: "SEAGATE",
		Model: "ST4000NM0035", Serial: "SN-sdb", WWID: "", Size: "1000",
	})
	at := now.Add(time.Minute)
	found := discoverHardware(f, at, "linux")
	if len(hbaStorageDevices(found)) != 2 {
		t.Fatalf("expected two HBA drives: %#v", found.Devices)
	}
	changes := tracker.observe(found.Devices, true, at)
	requireNoDriveChange(t, changes, driveChangeRemoved)

	removed := removeDrivePass(t, tracker, at.Add(time.Minute))
	requireDriveRemoval(t, removed.DriveChanges, "device:wwid:5000c500a1b2c3d4")
}

// TestDriveIncompletePassAdvancesLastSeen proves a degraded pass still updates
// last-seen evidence without concluding presence or advancing the complete-pass
// sequence.
func TestDriveIncompletePassAdvancesLastSeen(t *testing.T) {
	tracker, _, _ := baselineOneDrive(t)
	denied := oneDriveFixture("sdb")
	denied.deny(sasDevicesDir)
	at := fixtureTime().Add(time.Minute)
	found := discoverHardware(denied, at, "linux")
	requireIncompleteDrivePass(t, tracker, found, at)

	removed := removeDrivePass(t, tracker, fixtureTime().Add(2*time.Minute))
	removal := requireDriveChange(t, removed.DriveChanges, driveChangeRemoved)
	if removal.LastSeen != at.UTC().Format(time.RFC3339) {
		t.Fatalf("removal last-seen = %q, want the degraded-pass timestamp", removal.LastSeen)
	}
}

// TestDriveUncertainAttachmentDoesNotConcludeRemoval keeps an unreadable host
// PCI link from turning a real HBA drive into a non-HBA removal.
func TestDriveUncertainAttachmentDoesNotConcludeRemoval(t *testing.T) {
	tracker, _, _ := baselineOneDrive(t)
	f := oneDriveFixture("sdb")
	f.deny("class/scsi_host/host0/device")
	at := fixtureTime().Add(time.Minute)
	found := discoverHardware(f, at, "linux")
	if !found.AttachmentUncertain || drivePassComplete(found) {
		t.Fatalf("uncertain attachment did not mark the pass incomplete: %#v", found)
	}
	if found.Status != discoveryDegraded {
		t.Fatalf("uncertain attachment pass status = %q, want degraded", found.Status)
	}
	raw := driveByKernel(t, found, "sdb")
	if raw.Attachment != driveAttachmentUnknown || raw.AttachmentBasis != attachmentBasisHostUncertain {
		t.Fatalf("uncertain attachment evidence = %#v", raw.DriveEvidence)
	}
	if _, _, _, unknown := hbaDriveClasses(found); unknown != 1 {
		t.Fatalf("uncertain attachment class count = %d", unknown)
	}
	if rows := hbaDeviceRows(found); len(rows) != 0 {
		t.Fatalf("uncertain drive reached the HBA table: %#v", rows)
	}
	values := metricValues(hbaCollectMetrics(currentHbaSettingsForTest(t), startSamplerForTest(t), found))
	requireMetric(t, values, "hba_unknown_attachment_block_devices_total", 1)
	if changes := tracker.observe(found.Devices, drivePassComplete(found), at); len(changes) != 0 {
		t.Fatalf("uncertain attachment concluded a removal: %#v", changes)
	}
	back := discoverHardware(oneDriveFixture("sdb"), at.Add(time.Minute), "linux")
	requireNoDriveChanges(t, tracker, back, at.Add(time.Minute))
}

// TestDriveIncompletePassNeverConcludesRemoval keeps a denied or truncated drive
// source from looking like a set of removed disks.
func TestDriveIncompletePassNeverConcludesRemoval(t *testing.T) {
	tracker, _, _ := baselineOneDrive(t)

	denied := oneDriveFixture("sdb")
	denied.deny(blockDevicesDir)
	blocked := discoverHardware(denied, fixtureTime().Add(time.Minute), "linux")
	requireIncompleteDrivePass(t, tracker, blocked, fixtureTime().Add(time.Minute))

	deniedSAS := oneDriveFixture("sdb")
	deniedSAS.deny(sasDevicesDir)
	blockedSAS := discoverHardware(deniedSAS, fixtureTime().Add(2*time.Minute), "linux")
	requireIncompleteDrivePass(t, tracker, blockedSAS, fixtureTime().Add(2*time.Minute))

	returned := discoverHardware(oneDriveFixture("sdb"), fixtureTime().Add(3*time.Minute), "linux")
	changes := tracker.observe(returned.Devices, true, fixtureTime().Add(3*time.Minute))
	if len(changes) != 0 || returned.Devices[0].Rediscovered {
		t.Fatalf("a failed source caused a false rediscovery: %#v / %#v", changes, returned.Devices[0])
	}
}

func requireIncompleteDrivePass(t *testing.T, tracker *driveTracker, found DiscoveryResult, at time.Time) {
	t.Helper()
	if driveSourceUsable(found.Sources) {
		t.Fatalf("incomplete source was treated as complete: %#v", found.Sources)
	}
	if changes := tracker.observe(found.Devices, false, at); len(changes) != 0 {
		t.Fatalf("incomplete pass reported lifecycle changes: %#v", changes)
	}
}

// TestDriveMissingIdentifiersStayUnresolved proves a drive without a WWID, SAS
// address or serial is still visible, is never correlatable, and never crashes
// the pass or invents a stable identity.
func TestDriveMissingIdentifiersStayUnresolved(t *testing.T) {
	f := oneDriveFixture("sdb")
	removeDriveIdentifiers(f, "sdb", "0:0:0:0")

	found := discoverHardware(f, fixtureTime(), "linux")
	raw := requireHBAStorageDevices(t, found, 1)[0]
	if raw.IdentityBasis != "scsi_address" || raw.Identity != "0:0:0:0" {
		t.Fatalf("raw fallback identity = %q / %q", raw.Identity, raw.IdentityBasis)
	}

	set := buildObservationSet(found)
	device := requireStorageDeviceCount(t, set, 1)[0]
	if device.Identity.Status != IdentityUnresolved || device.Identity.Correlatable || device.Identity.StableID != "" {
		t.Fatalf("missing identifiers produced a stable identity: %#v", device.Identity)
	}
	if device.Key != "hba:device:local:scsi:0:0:0:0" {
		t.Fatalf("local observation key = %q", device.Key)
	}
	requireUnavailable(t, device.WWN)
	requireUnavailable(t, device.Serial)
	if rows := hbaDeviceRows(found); len(rows) != 1 {
		t.Fatalf("drive without identifiers vanished from the table: %#v", rows)
	}

	tracker := newDriveTracker()
	if changes := tracker.observe(found.Devices, true, fixtureTime()); len(changes) != 0 {
		t.Fatalf("baseline of an unresolved drive produced changes: %#v", changes)
	}
	renumbered := oneDriveFixture("sdz")
	removeDriveIdentifiers(renumbered, "sdz", "0:0:0:0")
	next := discoverHardware(renumbered, fixtureTime().Add(time.Minute), "linux")
	changes := tracker.observe(next.Devices, true, fixtureTime().Add(time.Minute))
	change := requireDriveChange(t, changes, driveChangePathChanged)
	if change.SubjectKey != "hba:device:local:scsi:0:0:0:0" {
		t.Fatalf("unresolved lifecycle subject = %q", change.SubjectKey)
	}
}

// TestDriveIdentifierNormalization pins the placeholder and malformed handling
// that keeps missing identifiers safe.
type driveIdentifierCase struct {
	name  string
	input string
	value string
	state string
}

func TestDriveIdentifierNormalization(t *testing.T) {
	wwidCases := []driveIdentifierCase{
		{"kernel prefix", "0x5000C500A1B2C3D4\n", "5000c500a1b2c3d4", stateOK},
		{"naa form", "naa.5000c500a1b2c3d4\n", "5000c500a1b2c3d4", stateOK},
		{"eui form", "eui.5000c500a1b2c3d4\n", "5000c500a1b2c3d4", stateOK},
		{"ata form", "ata-ST4000NM0035_Z1Z2ABCD\n", "st4000nm0035z1z2abcd", stateOK},
		{"t10 ata form", "t10.ATA_ST4000NM0035_Z1Z2ABCD\n", "st4000nm0035z1z2abcd", stateOK},
		{"zero prefix", "0x0000000000000000\n", "", stateMissing},
		{"zero naa", "naa.0000000000000000\n", "", stateMissing},
		{"placeholder", "unknown\n", "", stateMissing},
		{"short prefix", "0x1234\n", "", stateMalformed},
		{"short bare", "abc\n", "", stateMalformed},
		{"non-hex naa", "naa.zzzzzzzz\n", "", stateMalformed},
		{"non-hex eui", "eui.zzzzzzzz\n", "", stateMalformed},
	}
	for _, testCase := range wwidCases {
		t.Run("wwid "+testCase.name, func(t *testing.T) {
			requireField(t, normalizeWWN(Field{Value: testCase.input, State: stateOK}), testCase.value, testCase.state)
		})
	}

	serialCases := []driveIdentifierCase{
		{"present", "  Z1Z2ABCD \n", "Z1Z2ABCD", stateOK},
		{"unknown", "unknown\n", "", stateMissing},
		{"zeros", "000000\n", "", stateMissing},
	}
	for _, testCase := range serialCases {
		t.Run("serial "+testCase.name, func(t *testing.T) {
			requireField(t, normalizeDriveSerial(Field{Value: testCase.input, State: stateOK}), testCase.value, testCase.state)
		})
	}
}

func requireField(t *testing.T, got Field, value, state string) {
	t.Helper()
	if got.Value != value || got.State != state {
		t.Fatalf("field = %#v, want value %q state %q", got, value, state)
	}
}

// TestDriveSameModelDifferentSerialStaysDistinct proves the model string never
// becomes identity.
func TestDriveSameModelDifferentSerialStaysDistinct(t *testing.T) {
	f := sas2308Fixture()
	addDriveRecord(f, driveRecord{
		KernelName: "sdb", SCSIAddress: "0:0:0:0", Vendor: "ATA",
		Model: "ST4000NM0035", Serial: "SERIAL-A",
	})
	addDriveRecord(f, driveRecord{
		KernelName: "sdc", SCSIAddress: "0:0:1:0", Vendor: "ATA",
		Model: "ST4000NM0035", Serial: "SERIAL-B",
	})

	devices := requireStorageDeviceCount(t, buildObservationSet(discoverHardware(f, fixtureTime(), "linux")), 2)
	ids := map[string]bool{}
	for _, device := range devices {
		ids[device.Identity.StableID] = true
	}
	if !ids["device:serial:serial-a"] || !ids["device:serial:serial-b"] {
		t.Fatalf("same model was merged: %#v", ids)
	}
}

// TestDriveSASAddressIdentityAndPortAssociation covers a drive whose only stable
// identifier is the SAS address, and the reverse port link on the drive record.
func TestDriveSASAddressIdentityAndPortAssociation(t *testing.T) {
	f := topologyFixture()
	f.file("class/scsi_device/0:0:0:0/vendor", "SEAGATE\n")
	removeDriveIdentifiers(f, "sdb", "0:0:0:0")

	set := buildObservationSet(discoverHardware(f, fixtureTime(), "linux"))
	device := requireStorageDeviceCount(t, set, 1)[0]
	if device.Identity.Basis != IdentityBasisSASAddress ||
		device.Identity.StableID != "device:sas:0x5000c500a1b2c3d4" ||
		!device.Identity.Correlatable {
		t.Fatalf("SAS-address identity = %#v", device.Identity)
	}
	if device.Protocol != driveProtocolSAS || !device.SASAddress.Available() {
		t.Fatalf("SAS protocol evidence = %#v", device)
	}
	if device.ControllerKey != "controller:sas:0x56c92bf000048d31" {
		t.Fatalf("controller association = %q", device.ControllerKey)
	}
	if len(set.SASPorts) != 1 || len(device.PortKeys) != 1 || device.PortKeys[0] != set.SASPorts[0].Key {
		t.Fatalf("drive port association = %#v (ports %#v)", device.PortKeys, set.SASPorts)
	}
}

// TestDriveSATAStaysInTopology proves an ATA-vendor drive with SAS endpoint
// evidence keeps SATA protocol while still getting controller and port links,
// with no dependency on the smart-disk plugin.
func TestDriveSATAStaysInTopology(t *testing.T) {
	f := topologyFixture()
	addSATAOverSASTopology(f)

	set := buildObservationSet(discoverHardware(f, fixtureTime(), "linux"))
	device := storageDeviceByPath(t, set, "/dev/sdc")
	if device.Protocol != driveProtocolSATA || device.ProtocolBasis != driveProtocolBasisATAVendor {
		t.Fatalf("SATA protocol = %#v", device.DriveEvidence)
	}
	requireTextMeasurement(t, device.SASAddress, "0x5000c500a1b2c3d5")
	if device.ControllerKey != "controller:sas:0x56c92bf000048d31" {
		t.Fatalf("SATA controller association = %q", device.ControllerKey)
	}
	if len(device.PortKeys) != 1 {
		t.Fatalf("SATA port association = %#v (ports %#v)", device.PortKeys, set.SASPorts)
	}
	portFound := false
	for _, port := range set.SASPorts {
		for _, key := range port.DeviceKeys {
			if key == device.Key {
				portFound = port.Key == device.PortKeys[0]
			}
		}
	}
	if !portFound {
		t.Fatalf("SATA drive is missing from its SAS port: %#v", set.SASPorts)
	}
	if device.HealthOwnership.ATASMART != healthOwnerSmart {
		t.Fatalf("SATA ATA SMART ownership = %q", device.HealthOwnership.ATASMART)
	}
	if device.Identity.StableID != "device:serial:s3t4nj0k" || device.Identity.Basis != IdentityBasisSerial {
		t.Fatalf("SATA identity = %#v", device.Identity)
	}
}

// TestDriveSATAIdentityUsesSerialAcrossSASChange proves an expander-assigned
// SAS address cannot change a SATA drive's stable key when it moves ports.
func TestDriveSATAIdentityUsesSerialAcrossSASChange(t *testing.T) {
	serial := Field{State: stateOK, Value: "S3T4NJ0K"}
	first := deviceIdentity(BlockDevice{
		DriveEvidence: DriveEvidence{Protocol: driveProtocolSATA}, Serial: serial,
		SASAddress: Field{State: stateOK, Value: "0x5000c500a1b2c3d5"},
	}, "")
	second := deviceIdentity(BlockDevice{
		DriveEvidence: DriveEvidence{Protocol: driveProtocolSATA}, Serial: serial,
		SASAddress: Field{State: stateOK, Value: "0x5000c500a1b2c3d6"},
	}, "")
	if first.StableID != "device:serial:s3t4nj0k" || first.Basis != IdentityBasisSerial {
		t.Fatalf("SATA identity = %#v", first)
	}
	if second.StableID != first.StableID {
		t.Fatalf("SAS address change moved a SATA identity: %q -> %q", first.StableID, second.StableID)
	}
	sas := deviceIdentity(BlockDevice{
		DriveEvidence: DriveEvidence{Protocol: driveProtocolSAS}, Serial: serial,
		SASAddress: Field{State: stateOK, Value: "0x5000c500a1b2c3d5"},
	}, "")
	if sas.Basis != IdentityBasisSASAddress || sas.StableID != "device:sas:0x5000c500a1b2c3d5" {
		t.Fatalf("SAS identity = %#v", sas)
	}
}

// TestDriveUncertainAttachmentFromMissingHostAndBlockLink covers the two paths
// that leave no raw record but still make a pass unsafe for removal decisions.
func TestDriveUncertainAttachmentFromMissingHostAndBlockLink(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*fixtureSysfs)
		devices int
	}{
		{
			name:    "missing SCSI host",
			mutate:  func(f *fixtureSysfs) { deleteFixtureTree(f, scsiHostsDir) },
			devices: 1,
		},
		{
			name:    "denied block device link",
			mutate:  func(f *fixtureSysfs) { f.deny(blockDevicesDir + "/sdb/device") },
			devices: 0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := oneDriveFixture("sdb")
			tc.mutate(f)
			found := discoverHardware(f, fixtureTime(), "linux")
			if !found.AttachmentUncertain || drivePassComplete(found) {
				t.Fatalf("missing evidence did not mark the pass incomplete: %#v", found)
			}
			if found.Status != discoveryDegraded {
				t.Fatalf("status = %q, want degraded", found.Status)
			}
			if len(found.Devices) != tc.devices {
				t.Fatalf("raw devices = %d, want %d", len(found.Devices), tc.devices)
			}
			if rows := hbaDeviceRows(found); len(rows) != 0 {
				t.Fatalf("uncertain pass reached the HBA table: %#v", rows)
			}
		})
	}
}

// baselineTracker starts a lifecycle on a first complete pass and fails if that
// baseline reports any change.
func baselineTracker(t *testing.T, found DiscoveryResult, at time.Time) *driveTracker {
	t.Helper()
	tracker := newDriveTracker()
	if changes := tracker.observe(found.Devices, true, at); len(changes) != 0 {
		t.Fatalf("baseline produced changes: %#v", changes)
	}
	return tracker
}

// TestDriveUnreadablePCIEvidenceDoesNotConcludeRemoval proves that unreadable
// or malformed PCI identity attributes cannot turn a monitored HBA's drives
// into non-HBA removals. A readable non-LSI identity still proves non-HBA.
func TestDriveUnreadablePCIEvidenceDoesNotConcludeRemoval(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*fixtureSysfs)
	}{
		{"malformed vendor", func(f *fixtureSysfs) { f.file(pciDevicesDir+"/0000:03:00.0/vendor", "zzzz\n") }},
		{"missing vendor", func(f *fixtureSysfs) { delete(f.files, pciDevicesDir+"/0000:03:00.0/vendor") }},
		{"denied vendor", func(f *fixtureSysfs) { f.deny(pciDevicesDir + "/0000:03:00.0/vendor") }},
		{"missing class", func(f *fixtureSysfs) { delete(f.files, pciDevicesDir+"/0000:03:00.0/class") }},
		{"malformed class", func(f *fixtureSysfs) { f.file(pciDevicesDir+"/0000:03:00.0/class", "zzzz\n") }},
		{"denied class", func(f *fixtureSysfs) { f.deny(pciDevicesDir + "/0000:03:00.0/class") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			at := fixtureTime().Add(time.Minute)
			tracker := baselineTracker(t, discoverHardware(driveFixture(), fixtureTime(), "linux"), fixtureTime())
			f := driveFixture()
			tc.mutate(f)
			found := discoverHardware(f, at, "linux")
			verifyUncertainPCIAttachment(t, found)
			if changes := tracker.observe(found.Devices, drivePassComplete(found), at); len(changes) != 0 {
				t.Fatalf("uncertain PCI identity concluded lifecycle changes: %#v", changes)
			}
			back := discoverHardware(driveFixture(), at.Add(time.Minute), "linux")
			if changes := tracker.observe(back.Devices, drivePassComplete(back), at.Add(time.Minute)); len(changes) != 0 {
				t.Fatalf("restored PCI identity fabricated lifecycle changes: %#v", changes)
			}
		})
	}

	t.Run("readable non-LSI vendor stays non-HBA", func(t *testing.T) {
		requireNonHBADiscovery(t, func(f *fixtureSysfs) {
			f.file(pciDevicesDir+"/0000:03:00.0/vendor", "0x8086\n")
			delete(f.files, pciDevicesDir+"/0000:03:00.0/class")
		})
	})
}

// TestDriveReadableNonStorageClassProvesNonHBA keeps a readable NIC class from
// becoming uncertain just because the vendor attribute is unreadable: class
// evidence alone proves the function is not a storage controller.
func TestDriveReadableNonStorageClassProvesNonHBA(t *testing.T) {
	t.Run("denied vendor", func(t *testing.T) {
		requireNonHBADiscovery(t, func(f *fixtureSysfs) {
			f.file(pciDevicesDir+"/0000:03:00.0/class", "0x020000\n")
			f.deny(pciDevicesDir + "/0000:03:00.0/vendor")
		})
	})
	t.Run("malformed vendor", func(t *testing.T) {
		requireNonHBADiscovery(t, func(f *fixtureSysfs) {
			f.file(pciDevicesDir+"/0000:03:00.0/class", "0x020000\n")
			f.file(pciDevicesDir+"/0000:03:00.0/vendor", "zzzz\n")
		})
	})
}

// requireNonHBADiscovery applies mutate to a fresh drive fixture and asserts
// that discovery proves every drive non-HBA without an uncertain pass.
func requireNonHBADiscovery(t *testing.T, mutate func(*fixtureSysfs)) {
	t.Helper()
	f := driveFixture()
	mutate(f)
	found := discoverHardware(f, fixtureTime(), "linux")
	if found.AttachmentUncertain || !drivePassComplete(found) {
		t.Fatalf("non-HBA evidence left the pass uncertain: %#v", found)
	}
	requireNonHBADrives(t, found)
}

func requireNonHBADrives(t *testing.T, found DiscoveryResult) {
	t.Helper()
	requireDriveAttachment(t, found, driveAttachmentNonHBA, attachmentBasisHostNotAdapter)
}

func verifyUncertainPCIAttachment(t *testing.T, found DiscoveryResult) {
	t.Helper()
	if len(found.Adapters) != 0 {
		t.Fatalf("mutated PCI identity still identified an adapter: %#v", found.Adapters)
	}
	if !found.AttachmentUncertain || drivePassComplete(found) || found.Status != discoveryDegraded {
		t.Fatalf("unreadable PCI identity did not degrade the pass: %#v", found)
	}
	if drives := hbaStorageDevices(found); len(drives) != 0 {
		t.Fatalf("uncertain drives reached the HBA set: %#v", drives)
	}
	requireDriveAttachment(t, found, driveAttachmentUnknown, attachmentBasisHostPCIUnavailable)
}

// requireDriveAttachment asserts that both fixture drives carry the expected
// attachment class and basis.
func requireDriveAttachment(t *testing.T, found DiscoveryResult, attachment, basis string) {
	t.Helper()
	for _, kernelName := range []string{"sdb", "sdc"} {
		raw := driveByKernel(t, found, kernelName)
		if raw.Attachment != attachment || raw.AttachmentBasis != basis {
			t.Fatalf("%s attachment = %#v", kernelName, raw.DriveEvidence)
		}
	}
}

// TestDriveTrackerBoundsTombstones proves the process-local lifecycle table
// stays bounded without dropping a drive that is still present.
func TestDriveTrackerBoundsTombstones(t *testing.T) {
	previous := maxTrackedDrives
	maxTrackedDrives = 2
	t.Cleanup(func() { maxTrackedDrives = previous })

	tracker := newDriveTracker()
	tracker.entries["present"] = &driveTracked{present: true, lastSeen: "2026-01-01T00:00:00Z"}
	tracker.entries["old"] = &driveTracked{present: false, lastSeen: "2025-01-01T00:00:00Z"}
	tracker.entries["newer"] = &driveTracked{present: false, lastSeen: "2026-02-01T00:00:00Z"}

	tracker.trim()

	if _, ok := tracker.entries["old"]; ok {
		t.Fatalf("oldest tombstone was not trimmed: %#v", tracker.entries)
	}
	if _, ok := tracker.entries["present"]; !ok {
		t.Fatalf("present drive was trimmed: %#v", tracker.entries)
	}
	if _, ok := tracker.entries["newer"]; !ok {
		t.Fatalf("newest tombstone was trimmed: %#v", tracker.entries)
	}
}

// TestDriveChangeEvidenceAndUnknownKinds keeps the finding contract from
// inventing a domain or severity for an unsupported transition kind.
func TestDriveChangeEvidenceAndUnknownKinds(t *testing.T) {
	findings := driveFindings([]DriveChange{
		{
			Kind: driveChangeRemoved, SubjectKey: "device:wwid:abc",
			PreviousLinuxPath: "/dev/sdb", FirstSeen: "2026-01-01T00:00:00Z",
			LastSeen: "2026-01-01T00:01:00Z", ChangedAt: "2026-01-01T00:02:00Z",
		},
		{Kind: "unexpected", SubjectKey: "device:wwid:abc", ChangedAt: "2026-01-01T00:02:00Z"},
	})
	if len(findings) != 1 {
		t.Fatalf("findings = %#v", findings)
	}
	finding := findings[0]
	if finding.Domain != DomainDevice || finding.Severity != "warning" || finding.Availability != AvailabilityOK {
		t.Fatalf("removal finding = %#v", finding)
	}
	evidence := strings.Join(finding.Evidence, ",")
	if !strings.Contains(evidence, "previous_linux_path=/dev/sdb") ||
		!strings.Contains(evidence, "first_seen=2026-01-01T00:00:00Z") {
		t.Fatalf("removal evidence = %#v", finding.Evidence)
	}
}
