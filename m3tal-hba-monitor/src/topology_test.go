package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// addSASPHYRecord writes one PHY with the attributes the SAS transport class
// publishes. Missing optional counters are intentionally not filled by the
// caller when a test wants to prove unsupported is not zero.
func addSASPHYRecord(f *fixtureSysfs, name, sasAddress, rate string, phy int) string {
	base := sasPhysDir + "/" + name
	f.dir(base)
	f.file(base+"/sas_address", sasAddress+"\n")
	f.file(base+"/phy_identifier", fmt.Sprintf("%d\n", phy))
	f.file(base+"/negotiated_linkrate", rate+"\n")
	f.file(base+"/enable", "1\n")
	f.file(base+"/invalid_dword_count", "0\n")
	f.file(base+"/running_disparity_error_count", "0\n")
	f.file(base+"/loss_of_dword_sync_count", "0\n")
	f.file(base+"/phy_reset_problem_count", "0\n")
	f.file(base+"/link_failure_count", "0\n")
	return base
}

type sasPortFixture struct {
	Name        string
	PHYNames    []string
	Endpoint    string
	EndpointSAS string
	SCSIAddress string
}

// addSASPortRecord creates a logical port, links its PHYs, and optionally
// attaches one end device with a SAS address and optional SCSI path.
func addSASPortRecord(f *fixtureSysfs, port sasPortFixture) {
	base := sasPortsDir + "/" + port.Name
	f.dir(base)
	f.file(base+"/num_phys", fmt.Sprintf("%d\n", len(port.PHYNames)))
	for _, phy := range port.PHYNames {
		// The fixture reader resolves this relative to the synthetic
		// sas_phy/<name>/device directory.
		f.link(sasPhysDir+"/"+phy+"/device/port", "../../../sas_port/"+port.Name)
	}
	if port.Endpoint != "" {
		addSASPortEndpoint(f, base, port)
	}
}

func addSASPortEndpoint(f *fixtureSysfs, base string, port sasPortFixture) {
	endpointBase := base + "/" + port.Endpoint
	f.dir(endpointBase)
	f.file(endpointBase+"/sas_address", port.EndpointSAS+"\n")
	if port.SCSIAddress != "" {
		// The corresponding sas_device class record carries the SCSI
		// association used by drive discovery.
		deviceBase := sasDevicesDir + "/" + port.Endpoint
		f.dir(deviceBase)
		f.file(deviceBase+"/sas_address", port.EndpointSAS+"\n")
		target := deviceBase + "/target0:0"
		f.dir(target)
		f.dir(target + "/" + port.SCSIAddress)
	}
}

func addSASExpanderRecord(f *fixtureSysfs, name, sasAddress string, phyName, phySAS string, portName string) {
	base := sasExpandersDir + "/" + name
	f.dir(base)
	f.file(base+"/sas_address", sasAddress+"\n")
	addSASPHYRecord(f, phyName, phySAS, "6.0 Gbit", 0)
	addSASPortRecord(f, sasPortFixture{Name: portName, PHYNames: []string{phyName}})
}

func addEnclosureRecord(f *fixtureSysfs, name string, slots int) {
	base := sasEnclosuresDir + "/" + name
	f.dir(base)
	f.file(base+"/components", fmt.Sprintf("%d\n", slots))
}

// topologyBaseFixture is the realistic SAS2308 host shape: eight host PHYs
// with no wiring beyond the controller.
func topologyBaseFixture() *fixtureSysfs {
	f := newFixture()
	addController(f, "0000:03:00.0", "1000", "0086", "010700")
	addHost(f, "host0", "0000:03:00.0", "mpt3sas", "5 6c92bf000048d31")
	addHostIdentity(f, "host0", "LSISAS2308", "LSI2308-IT", "0x56c92bf000048d31", "20.00.06.00")
	for index := 0; index < 8; index++ {
		addSASPHYRecord(f, fmt.Sprintf("phy-0:%d", index),
			fmt.Sprintf("0x500605b0000000%02x", index), "6.0 Gbit", index)
	}
	return f
}

// topologyFixture adds a two-PHY port to one drive; six PHYs stay unattached.
func topologyFixture() *fixtureSysfs {
	f := topologyBaseFixture()
	addSASPortRecord(f, sasPortFixture{
		Name: "port-0:0", PHYNames: []string{"phy-0:0", "phy-0:1"},
		Endpoint: "end_device-0:0", EndpointSAS: "0x5000c500a1b2c3d4", SCSIAddress: "0:0:0:0",
	})
	addDevice(f, "sdb", "0:0:0:0", "ST4000NM0035", "5000c500a1b2c3d4")
	return f
}

func topologyBaseline() (*topologyTracker, DiscoveryResult) {
	tracker := newTopologyTracker()
	first := discoverHardware(topologyFixture(), fixtureTime(), "linux")
	tracker.observe(&first.Topology, fixtureTime())
	return tracker, first
}

func deleteFixtureTree(f *fixtureSysfs, prefix string) {
	for name := range f.dirs {
		if strings.HasPrefix(name, prefix) {
			delete(f.dirs, name)
		}
	}
	for name := range f.files {
		if strings.HasPrefix(name, prefix) {
			delete(f.files, name)
		}
	}
	f.dirs[prefix] = []string{}
}

func trackTopologyPass(tracker *topologyTracker, f *fixtureSysfs, at time.Time) DiscoveryResult {
	found := discoverHardware(f, at, "linux")
	tracker.observe(&found.Topology, at)
	return found
}

func discoverObservation(f *fixtureSysfs) ObservationSet {
	return buildObservationSet(discoverHardware(f, fixtureTime(), "linux"))
}

func topologyPHYByName(found DiscoveryResult, name string) (SASPHYEvidence, bool) {
	for _, phy := range found.Topology.PHYs {
		if phy.Name == name {
			return phy, true
		}
	}
	return SASPHYEvidence{}, false
}

func topologyModelPHY(set ObservationSet, name string) (SASPhy, bool) {
	for _, phy := range set.SASPHYs {
		if transientValue(phy.Identity, transientKindSysfsPath) == "/sys/class/sas_phy/"+name {
			return phy, true
		}
	}
	return SASPhy{}, false
}

func TestTopologyCollectsEveryPHYAndUnsupportedCountersStayUnavailable(t *testing.T) {
	f := topologyFixture()
	delete(f.files, sasPhysDir+"/phy-0:7/invalid_dword_count")
	found := discoverHardware(f, fixtureTime(), "linux")
	assertTopologyRawEvidence(t, found)
	set := buildObservationSet(found)
	assertTopologyCounterState(t, set)
}

func assertTopologyRawEvidence(t *testing.T, found DiscoveryResult) {
	t.Helper()
	if len(found.Topology.PHYs) != 8 {
		t.Fatalf("PHYs = %d, want 8: %#v", len(found.Topology.PHYs), found.Topology.PHYs)
	}
	if !found.Topology.Complete {
		t.Fatalf("complete topology fixture reported incomplete: %#v", found.Sources)
	}
	phy, ok := topologyPHYByName(found, "phy-0:0")
	if !ok {
		t.Fatalf("phy-0:0 missing: %#v", found.Topology.PHYs)
	}
	if phy.PortName != "port-0:0" || phy.EndpointName != "end_device-0:0" {
		t.Fatalf("phy-0:0 topology = %#v", phy)
	}
	if phy.EndpointSASAddress.Value != "0x5000c500a1b2c3d4" {
		t.Fatalf("attached SAS address = %#v", phy.EndpointSASAddress)
	}
	unattached, ok := topologyPHYByName(found, "phy-0:2")
	if !ok {
		t.Fatalf("unattached PHY missing: %#v", found.Topology.PHYs)
	}
	if unattached.EndpointName != "" || unattached.PortName != "" {
		t.Fatalf("unattached PHY gained an endpoint: %#v", unattached)
	}
}

func assertTopologyCounterState(t *testing.T, set ObservationSet) {
	t.Helper()
	if set.Summary.SASPHYs != 8 || set.Summary.SASPorts != 1 {
		t.Fatalf("topology summary = %#v", set.Summary)
	}
	modelPHY, ok := topologyModelPHY(set, "phy-0:7")
	if !ok {
		t.Fatalf("model PHY missing: %#v", set.SASPHYs)
	}
	if modelPHY.InvalidDWORDs.Availability != AvailabilityUnsupported || modelPHY.InvalidDWORDs.Value != nil {
		t.Fatalf("missing counter became evidence: %#v", modelPHY.InvalidDWORDs)
	}
	if modelPHY.LinkState != sasLinkActive || modelPHY.NegotiatedRate.Value == nil ||
		*modelPHY.NegotiatedRate.Value != 6 {
		t.Fatalf("active PHY rate/link = %#v / %q", modelPHY.NegotiatedRate, modelPHY.LinkState)
	}
}

func TestTopologyLinksPortPHYAndStableDevice(t *testing.T) {
	found := discoverHardware(topologyFixture(), fixtureTime(), "linux")
	set := buildObservationSet(found)

	if len(set.SASPorts) != 1 || len(set.SASPHYs) != 8 {
		t.Fatalf("topology model = ports %d, phys %d", len(set.SASPorts), len(set.SASPHYs))
	}
	port := set.SASPorts[0]
	if port.Kind != sasKindHost || port.SASAddress.Text != "0x5000c500a1b2c3d4" {
		t.Fatalf("port evidence = %#v", port)
	}
	if port.SASAddress.Source != topologyJoinedSource {
		t.Fatalf("port SAS source is not the joined source: %#v", port.SASAddress)
	}
	if port.NumPHYs.Value == nil || *port.NumPHYs.Value != 2 {
		t.Fatalf("port PHY count = %#v", port.NumPHYs)
	}
	if len(port.PHYKeys) != 2 || len(port.DeviceKeys) != 1 {
		t.Fatalf("port links = %#v", port)
	}
	if port.DeviceKeys[0] != "device:wwid:5000c500a1b2c3d4" {
		t.Fatalf("port device key = %#v", port.DeviceKeys)
	}
	phy, ok := topologyModelPHY(set, "phy-0:0")
	if !ok {
		t.Fatalf("model PHY missing")
	}
	if phy.PortKey != port.Key {
		t.Fatalf("PHY port key = %q, want %q", phy.PortKey, port.Key)
	}
	if phy.AttachedSASAddress.Text != "0x5000c500a1b2c3d4" || phy.AttachedSASAddress.Source != topologyJoinedSource {
		t.Fatalf("PHY attached address = %#v", phy.AttachedSASAddress)
	}
}

func TestTopologyChangesAndRemovalAreTimestamped(t *testing.T) {
	tracker, first := topologyBaseline()
	if changes := first.Topology.Changes; len(changes) != 0 {
		t.Fatalf("baseline produced changes: %#v", changes)
	}

	changed := topologyFixture()
	changed.file(sasPhysDir+"/phy-0:0/negotiated_linkrate", "3.0 Gbit\n")
	second := discoverHardware(changed, fixtureTime().Add(time.Minute), "linux")
	tracker.observe(&second.Topology, fixtureTime().Add(time.Minute))
	phy, ok := topologyPHYByName(second, "phy-0:0")
	if !ok || !phy.Changed || phy.ChangedAt == "" || !strings.Contains(phy.PreviousLinkState, "6.0 Gbit") {
		t.Fatalf("PHY transition = %#v", phy)
	}
	set := buildObservationSet(second)
	modelPHY, ok := topologyModelPHY(set, "phy-0:0")
	if !ok || !modelPHY.Changed || modelPHY.ChangedAt == "" {
		t.Fatalf("model PHY transition = %#v", modelPHY)
	}

	removed := topologyFixture()
	// Remove every PHY from an otherwise readable sas_phy class. The source is
	// still ok, so this is a real removal rather than a permission failure.
	deleteFixtureTree(removed, sasPhysDir)
	removedThird := discoverHardware(removed, fixtureTime().Add(2*time.Minute), "linux")
	tracker.observe(&removedThird.Topology, fixtureTime().Add(2*time.Minute))
	removalFound := false
	for _, change := range removedThird.Topology.Changes {
		if change.Kind == "phy_removed" && change.ChangedAt != "" {
			removalFound = true
		}
	}
	if !removalFound {
		t.Fatalf("missing PHY removal: %#v", removedThird.Topology.Changes)
	}
	removalSet := buildObservationSet(removedThird)
	if removalSet.Summary.Findings == 0 {
		t.Fatalf("removal produced no finding: %#v", removalSet)
	}
}

func TestTopologySourceUsableRequiresReadableOrMissingState(t *testing.T) {
	tests := []struct {
		name  string
		state string
		want  bool
	}{
		{"ok", stateOK, true},
		{"missing", stateMissing, true},
		{"unknown", "", false},
		{"future", "future", false},
		{"truncated", stateTruncated, false},
		{"denied", statePermissionDenied, false},
		{"error", stateError, false},
		{"malformed", stateMalformed, false},
		{"unsupported", stateUnsupported, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sources := []SourceReport{{Name: "sas_phy", State: test.state}}
			if got := topologySourceUsable(sources); got != test.want {
				t.Fatalf("topologySourceUsable(%q) = %v, want %v", test.state, got, test.want)
			}
		})
	}
	t.Run("unrelated-source", func(t *testing.T) {
		sources := []SourceReport{{Name: "pci", State: stateError}}
		if !topologySourceUsable(sources) {
			t.Fatal("an unrelated source should not decide topology usability")
		}
	})
}

func TestTopologyEnclosureIdentityHasNoSCSIHostRef(t *testing.T) {
	evidence := EnclosureEvidence{Name: "enclosure-0:0", ControllerPCI: "0000:03:00.0"}
	identity := sasEnclosureIdentity(evidence, fixtureTime().Format(time.RFC3339))
	if len(identity.Transient) != 2 {
		t.Fatalf("enclosure transient refs = %#v, want sysfs and PCI", identity.Transient)
	}
	if identity.Transient[0].Kind != transientKindSysfsPath ||
		identity.Transient[1].Kind != transientKindPCIAddress {
		t.Fatalf("enclosure transient kinds = %#v", identity.Transient)
	}
}

func TestTopologyTransientRefsKeepEmptySCSIHost(t *testing.T) {
	refs := topologyTransientRefs("/sys/class/sas_phy/phy-0:0", "", fixtureTime().Format(time.RFC3339))
	if len(refs) != 2 {
		t.Fatalf("transient refs = %#v, want sysfs and SCSI host", refs)
	}
	if refs[1].Kind != transientKindSCSIHost || refs[1].Value != "" {
		t.Fatalf("SCSI host ref = %#v, want an empty value", refs[1])
	}
}

func TestTopologyDeniedSourceIsNotTreatedAsRemoval(t *testing.T) {
	tracker, _ := topologyBaseline()

	denied := topologyFixture()
	denied.deny(sasPhysDir)
	second := discoverHardware(denied, fixtureTime().Add(time.Minute), "linux")
	tracker.observe(&second.Topology, fixtureTime().Add(time.Minute))
	if len(second.Topology.Changes) != 0 {
		t.Fatalf("denied source produced removals: %#v", second.Topology.Changes)
	}
	if found := sourceState(second.Sources, "sas_phy"); found != statePermissionDenied {
		t.Fatalf("sas_phy source = %q", found)
	}
	if second.Topology.Complete {
		t.Fatalf("denied topology source marked complete")
	}
}

func TestTopologyDuplicateAddressesStaySeparate(t *testing.T) {
	f := topologyFixture()
	f.file(sasPhysDir+"/phy-0:1/sas_address", "0x500605b000000000\n")
	addSASPortRecord(f, sasPortFixture{
		Name: "port-0:1", PHYNames: []string{"phy-0:1"},
		Endpoint: "end_device-0:1", EndpointSAS: "0x500605b000000000",
	})
	addSASPortRecord(f, sasPortFixture{
		Name: "port-0:2", PHYNames: []string{"phy-0:1"},
		Endpoint: "end_device-0:2", EndpointSAS: "0x500605b000000000",
	})
	found := discoverHardware(f, fixtureTime(), "linux")
	set := buildObservationSet(found)

	var matching []SASPhy
	for _, phy := range set.SASPHYs {
		if phy.Identity.StableID == "phy:sas:0x500605b000000000" {
			matching = append(matching, phy)
		}
	}
	if len(matching) != 2 {
		t.Fatalf("duplicate-address PHYs = %#v", matching)
	}
	if matching[0].Key == matching[1].Key {
		t.Fatalf("duplicate PHY keys: %q", matching[0].Key)
	}
	for _, phy := range matching {
		if phy.Identity.Correlatable || phy.Identity.Status != IdentityAmbiguous {
			t.Fatalf("duplicate PHY identity was merged: %#v", phy.Identity)
		}
	}

	var duplicatePorts []SASPort
	for _, port := range set.SASPorts {
		if port.Identity.StableID == "port:sas:0x500605b000000000" {
			duplicatePorts = append(duplicatePorts, port)
		}
	}
	if len(duplicatePorts) != 2 || duplicatePorts[0].Key == duplicatePorts[1].Key {
		t.Fatalf("duplicate-address ports = %#v", duplicatePorts)
	}
	for _, port := range duplicatePorts {
		if port.Identity.Correlatable || port.Identity.Status != IdentityAmbiguous {
			t.Fatalf("duplicate port identity was merged: %#v", port.Identity)
		}
	}
}

func TestTopologyPHYMoveAndDisabledStateAreExplicit(t *testing.T) {
	tracker, _ := topologyBaseline()

	moved := topologyFixture()
	addSASPortRecord(moved, sasPortFixture{
		Name: "port-0:1", PHYNames: []string{"phy-0:0", "phy-0:1"},
		Endpoint: "end_device-0:1", EndpointSAS: "0x5000c500a1b2c3d5", SCSIAddress: "0:0:0:0",
	})
	// Re-point both PHYs at the new port; the old port remains a separate
	// topology record instead of having its history rewritten.
	moved.link(sasPhysDir+"/phy-0:0/device/port", "../../../sas_port/port-0:1")
	moved.link(sasPhysDir+"/phy-0:1/device/port", "../../../sas_port/port-0:1")
	moved.file(sasPhysDir+"/phy-0:2/enable", "0\n")
	second := discoverHardware(moved, fixtureTime().Add(time.Minute), "linux")
	tracker.observe(&second.Topology, fixtureTime().Add(time.Minute))

	phy, ok := topologyPHYByName(second, "phy-0:0")
	if !ok || !phy.Changed || !strings.Contains(phy.PreviousLinkState, "port-0:0") {
		t.Fatalf("moved PHY evidence = %#v", phy)
	}
	set := buildObservationSet(second)
	modelPHY, ok := topologyModelPHY(set, "phy-0:2")
	if !ok || modelPHY.LinkState != sasLinkDisabled {
		t.Fatalf("disabled PHY = %#v", modelPHY)
	}
	for _, port := range set.SASPorts {
		if port.State == sasPortEmpty && len(port.PHYKeys) != 0 {
			t.Fatalf("old port was rewritten instead of remaining empty: %#v", port)
		}
	}
}

func TestTopologyMultipleSCSIPathsAreExplicit(t *testing.T) {
	f := topologyFixture()
	deviceBase := sasDevicesDir + "/end_device-0:0"
	f.dir(deviceBase + "/target1:0")
	f.dir(deviceBase + "/target1:0/0:0:1:0")
	addDevice(f, "sdc", "0:0:1:0", "ST4000NM0035", "5000c500a1b2c3d4")
	found := discoverHardware(f, fixtureTime(), "linux")

	if len(found.Topology.Devices) != 1 {
		t.Fatalf("multipath SAS devices = %#v", found.Topology.Devices)
	}
	device := found.Topology.Devices[0]
	if !device.SCSIAddressAmbiguous || len(device.SCSIAddresses) != 2 ||
		device.SCSIAddresses[0] != "0:0:0:0" || device.SCSIAddresses[1] != "0:0:1:0" {
		t.Fatalf("multipath SAS device = %#v", device)
	}
	set := buildObservationSet(found)
	if len(set.SASPorts) != 1 || len(set.SASPorts[0].DeviceKeys) != 2 {
		t.Fatalf("multipath port silently chose one path: %#v", set.SASPorts)
	}
}

func TestTopologyDevicePathChangeIsTimestamped(t *testing.T) {
	tracker, _ := topologyBaseline()

	moved := topologyFixture()
	deviceBase := sasDevicesDir + "/end_device-0:0"
	oldTarget := deviceBase + "/target0:0"
	deleteFixtureTree(moved, oldTarget)
	moved.dirs[deviceBase] = []string{"sas_address"}
	moved.dir(oldTarget)
	moved.dir(oldTarget + "/0:0:1:0")
	addDevice(moved, "sdc", "0:0:1:0", "ST4000NM0035", "5000c500a1b2c3d4")

	second := trackTopologyPass(tracker, moved, fixtureTime().Add(time.Minute))
	if len(second.Topology.Devices) != 1 || !second.Topology.Devices[0].Changed ||
		second.Topology.Devices[0].ChangedAt == "" {
		t.Fatalf("device path change was not timestamped: %#v", second.Topology.Devices)
	}
	changed := false
	for _, change := range second.Topology.Changes {
		if change.Kind == "device_changed" && change.ChangedAt != "" {
			changed = true
		}
	}
	if !changed {
		t.Fatalf("device path change missing from changes: %#v", second.Topology.Changes)
	}
	set := buildObservationSet(second)
	if len(set.SASPorts) != 1 || len(set.SASPorts[0].DeviceKeys) != 1 {
		t.Fatalf("moved device port link = %#v", set.SASPorts)
	}
	if strings.Contains(set.SASPorts[0].DeviceKeys[0], "0:0:0:0") {
		t.Fatalf("old device path was silently retained: %#v", set.SASPorts[0].DeviceKeys)
	}
}

func TestTopologyAddedRecordIsTimestamped(t *testing.T) {
	tracker, _ := topologyBaseline()

	added := topologyFixture()
	addSASPHYRecord(added, "phy-0:8", "0x500605b000000008", "6.0 Gbit", 8)
	second := discoverHardware(added, fixtureTime().Add(time.Minute), "linux")
	tracker.observe(&second.Topology, fixtureTime().Add(time.Minute))
	phy, ok := topologyPHYByName(second, "phy-0:8")
	if !ok || !phy.Changed || phy.ChangedAt == "" {
		t.Fatalf("hot-added PHY was not timestamped: %#v", phy)
	}
	found := false
	for _, change := range second.Topology.Changes {
		if change.Kind == "phy_changed" && change.ChangedAt != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("hot-added PHY missing from topology changes: %#v", second.Topology.Changes)
	}
}

func TestTopologyEnclosureChangeIsTimestamped(t *testing.T) {
	tracker := newTopologyTracker()
	first := topologyFixture()
	addEnclosureRecord(first, "0:0:0", 2)
	foundFirst := discoverHardware(first, fixtureTime(), "linux")
	tracker.observe(&foundFirst.Topology, fixtureTime())

	second := topologyFixture()
	addEnclosureRecord(second, "0:0:0", 3)
	foundSecond := discoverHardware(second, fixtureTime().Add(time.Minute), "linux")
	tracker.observe(&foundSecond.Topology, fixtureTime().Add(time.Minute))
	if len(foundSecond.Topology.Enclosures) != 1 || !foundSecond.Topology.Enclosures[0].Changed ||
		foundSecond.Topology.Enclosures[0].ChangedAt == "" {
		t.Fatalf("enclosure change = %#v", foundSecond.Topology.Enclosures)
	}
	set := buildObservationSet(foundSecond)
	if len(set.Enclosures) != 1 || !set.Enclosures[0].Changed || set.Enclosures[0].ChangedAt == "" {
		t.Fatalf("model enclosure change = %#v", set.Enclosures)
	}
}

func TestTopologyAmbiguousDeviceIdentityStillResolvesPortDeviceKeys(t *testing.T) {
	f := topologyFixture()
	// A second block device with the same WWID makes both identities
	// ambiguous; the port must reference the local keys that actually exist in
	// the payload rather than constructing a stable WWID key.
	addDevice(f, "sdc", "0:0:1:0", "ST4000NM0035", "5000c500a1b2c3d4")
	found := discoverHardware(f, fixtureTime(), "linux")
	set := buildObservationSet(found)

	deviceKeys := map[string]bool{}
	for _, device := range set.StorageDevices {
		deviceKeys[device.Key] = true
		if device.Identity.Correlatable || device.Identity.Status != IdentityAmbiguous {
			t.Fatalf("duplicate WWID identity was merged: %#v", device.Identity)
		}
	}
	if len(set.SASPorts) != 1 || len(set.SASPorts[0].DeviceKeys) != 1 {
		t.Fatalf("ambiguous-device port = %#v", set.SASPorts)
	}
	if key := set.SASPorts[0].DeviceKeys[0]; !deviceKeys[key] {
		t.Fatalf("port references missing device key %q: %#v", key, deviceKeys)
	}
}

func movePortEndpointBelowDevice(f *fixtureSysfs, portName, endpoint string) {
	portBase := sasPortsDir + "/" + portName
	oldBase := portBase + "/" + endpoint
	newBase := portBase + "/device/" + endpoint
	deleteFixtureTree(f, oldBase)
	f.dirs[portBase] = []string{"device"}
	f.dir(portBase + "/device")
	f.dir(newBase)
	f.file(newBase+"/sas_address", "0x5000c500a1b2c3d4\n")
}

func TestTopologyPortEndpointBelowDeviceLink(t *testing.T) {
	f := topologyFixture()
	movePortEndpointBelowDevice(f, "port-0:0", "end_device-0:0")
	found := discoverHardware(f, fixtureTime(), "linux")
	set := buildObservationSet(found)

	if len(set.SASPorts) != 1 {
		t.Fatalf("device-link port = %#v", set.SASPorts)
	}
	port := set.SASPorts[0]
	if port.SASAddress.Text != "0x5000c500a1b2c3d4" || len(port.DeviceKeys) != 1 {
		t.Fatalf("device-link endpoint evidence = %#v", port)
	}
	phy, ok := topologyModelPHY(set, "phy-0:0")
	if !ok || phy.AttachedSASAddress.Text != "0x5000c500a1b2c3d4" {
		t.Fatalf("device-link PHY attachment = %#v", phy)
	}
}

func TestTopologyMissingEndpointAddressStaysUnavailable(t *testing.T) {
	f := topologyFixture()
	portBase := sasPortsDir + "/port-0:0"
	delete(f.files, portBase+"/end_device-0:0/sas_address")
	deleteFixtureTree(f, sasDevicesDir)
	found := discoverHardware(f, fixtureTime(), "linux")
	set := buildObservationSet(found)
	phy, ok := topologyModelPHY(set, "phy-0:0")
	if !ok || phy.AttachedSASAddress.Availability == AvailabilityOK || phy.AttachedSASAddress.Text != "" {
		t.Fatalf("missing endpoint address became evidence: %#v", phy.AttachedSASAddress)
	}
}

func TestTopologyMultipleEndpointsAreExplicitlyAmbiguous(t *testing.T) {
	f := topologyFixture()
	portBase := sasPortsDir + "/port-0:0"
	f.dir(portBase + "/end_device-0:1")
	f.file(portBase+"/end_device-0:1/sas_address", "0x5000c500a1b2c3d5\n")
	found := discoverHardware(f, fixtureTime(), "linux")
	set := buildObservationSet(found)

	if len(set.SASPorts) != 1 || !set.SASPorts[0].EndpointAmbiguous || set.SASPorts[0].State != sasPortPartial {
		t.Fatalf("ambiguous endpoint port = %#v", set.SASPorts)
	}
	if len(set.SASPorts[0].DeviceKeys) != 0 {
		t.Fatalf("ambiguous port silently selected an endpoint: %#v", set.SASPorts[0])
	}
	for _, phy := range set.SASPHYs {
		if phy.PortKey == set.SASPorts[0].Key && phy.AttachedSASAddress.Text != "" {
			t.Fatalf("ambiguous port leaked a PHY attachment: %#v", phy)
		}
	}
}

func TestTopologyDeviceMoveKeepsStableLinkAndRecordsPathChange(t *testing.T) {
	tracker, _ := topologyBaseline()

	// Rebuild the tree with the same SAS address and WWID behind a new port
	// and SCSI address. The stable identity must follow the device while the
	// old transient path is never merged into the new topology.
	moved := topologyBaseFixture()
	addSASPortRecord(moved, sasPortFixture{
		Name: "port-0:1", PHYNames: []string{"phy-0:0", "phy-0:1"},
		Endpoint: "end_device-0:1", EndpointSAS: "0x5000c500a1b2c3d4", SCSIAddress: "0:0:1:0",
	})
	addDevice(moved, "sdc", "0:0:1:0", "ST4000NM0035", "5000c500a1b2c3d4")

	second := trackTopologyPass(tracker, moved, fixtureTime().Add(time.Minute))
	phy, ok := topologyPHYByName(second, "phy-0:0")
	if !ok || !phy.Changed || phy.ChangedAt == "" || !strings.Contains(phy.PreviousLinkState, "port-0:0") {
		t.Fatalf("device move did not record the PHY path change: %#v", phy)
	}
	removedPort := false
	for _, change := range second.Topology.Changes {
		if change.Kind == "port_removed" && strings.Contains(change.SubjectKey, "port-0:0") && change.ChangedAt != "" {
			removedPort = true
		}
	}
	if !removedPort {
		t.Fatalf("old port was silently merged: %#v", second.Topology.Changes)
	}

	set := buildObservationSet(second)
	if len(set.SASPorts) != 1 || len(set.SASPorts[0].DeviceKeys) != 1 {
		t.Fatalf("moved port links = %#v", set.SASPorts)
	}
	if set.SASPorts[0].DeviceKeys[0] != "device:wwid:5000c500a1b2c3d4" {
		t.Fatalf("stable device link = %#v", set.SASPorts[0].DeviceKeys)
	}
	if len(set.StorageDevices) != 1 || set.StorageDevices[0].Key != "device:wwid:5000c500a1b2c3d4" {
		t.Fatalf("moved storage device = %#v", set.StorageDevices)
	}
	if path := transientValue(set.StorageDevices[0].Identity, transientKindSCSIAddress); path != "0:0:1:0" {
		t.Fatalf("moved SCSI path = %q", path)
	}
}

func TestTopologyHealthAndIncompleteIdentity(t *testing.T) {
	f := topologyFixture()
	// A PHY with neither a rate nor an endpoint is unknown, not active.
	delete(f.links, sasPhysDir+"/phy-0:4/device/port")
	delete(f.files, sasPhysDir+"/phy-0:4/negotiated_linkrate")
	// An incomplete local SAS address stays visible as unresolved identity.
	delete(f.files, sasPhysDir+"/phy-0:6/sas_address")

	found := discoverHardware(f, fixtureTime(), "linux")
	set := buildObservationSet(found)
	if set.Health.SASPHY.Availability != AvailabilityUnknown {
		t.Fatalf("SAS PHY availability = %#v", set.Health.SASPHY)
	}
	incomplete, ok := topologyModelPHY(set, "phy-0:6")
	if !ok || incomplete.Identity.Status != IdentityUnresolved || incomplete.Identity.Correlatable {
		t.Fatalf("incomplete SAS identity = %#v", incomplete.Identity)
	}
}

func TestTopologyZeroSASAddressIsIncomplete(t *testing.T) {
	f := topologyFixture()
	f.file(sasPhysDir+"/phy-0:2/sas_address", "0x0000000000000000\n")
	found := discoverHardware(f, fixtureTime(), "linux")
	set := buildObservationSet(found)
	phy, ok := topologyModelPHY(set, "phy-0:2")
	if !ok || phy.SASAddress.Availability == AvailabilityOK {
		t.Fatalf("zero SAS address became usable evidence: %#v", phy.SASAddress)
	}
	if phy.Identity.Correlatable || phy.Identity.Status != IdentityUnresolved {
		t.Fatalf("zero SAS identity was treated as stable: %#v", phy.Identity)
	}
}

func TestTopologyMalformedCounterAndRateStayVisible(t *testing.T) {
	f := topologyFixture()
	f.file(sasPhysDir+"/phy-0:3/invalid_dword_count", "not-a-number\n")
	f.file(sasPhysDir+"/phy-0:4/negotiated_linkrate", "not-a-rate\n")
	f.file(sasPhysDir+"/phy-0:5/negotiated_linkrate", "-6.0 Gbit\n")
	f.file(sasPhysDir+"/phy-0:6/negotiated_linkrate", "NaN\n")
	found := discoverHardware(f, fixtureTime(), "linux")
	set := buildObservationSet(found)

	malformedCounter, ok := topologyModelPHY(set, "phy-0:3")
	if !ok || malformedCounter.InvalidDWORDs.Availability != AvailabilityMalformed {
		t.Fatalf("malformed counter = %#v", malformedCounter.InvalidDWORDs)
	}
	malformedRate, ok := topologyModelPHY(set, "phy-0:4")
	if !ok || malformedRate.NegotiatedRate.Availability != AvailabilityMalformed ||
		malformedRate.LinkState != sasLinkUnknown {
		t.Fatalf("malformed rate = %#v / %q", malformedRate.NegotiatedRate, malformedRate.LinkState)
	}
	for _, name := range []string{"phy-0:5", "phy-0:6"} {
		invalid, ok := topologyModelPHY(set, name)
		if !ok || invalid.NegotiatedRate.Availability != AvailabilityMalformed || invalid.LinkState != sasLinkUnknown {
			t.Fatalf("non-finite rate %s = %#v / %q", name, invalid.NegotiatedRate, invalid.LinkState)
		}
	}
}

func TestTopologySupportsRealSysfsLinkAndEnclosureLayouts(t *testing.T) {
	f := topologyFixture()
	// Modern kernels publish the PHY's port link directly on the SAS PHY
	// device; the legacy device/port link is a fallback, not the only shape.
	delete(f.links, sasPhysDir+"/phy-0:0/device/port")
	f.link(sasPhysDir+"/phy-0:0/port", "../../../sas_port/port-0:0")
	// A current kernel publishes a numeric components attribute and its slot
	// directories directly, with no legacy components directory.
	enclosureBase := sasEnclosuresDir + "/0:0:0"
	f.dir(enclosureBase)
	f.file(enclosureBase+"/components", "2\n")

	found := discoverHardware(f, fixtureTime(), "linux")
	phy, ok := topologyPHYByName(found, "phy-0:0")
	if !ok || phy.PortName != "port-0:0" || phy.EndpointName != "end_device-0:0" {
		t.Fatalf("direct PHY port link = %#v", phy)
	}
	if len(found.Topology.Enclosures) != 1 {
		t.Fatalf("enclosure = %#v", found.Topology.Enclosures)
	}
	enclosure := found.Topology.Enclosures[0]
	if enclosure.SlotCount.Value != "2" {
		t.Fatalf("real enclosure layout = %#v", enclosure)
	}
}

func TestTopologyNestedSCSIDeviceTargetEndToEnd(t *testing.T) {
	f := topologyFixture()
	deviceBase := sasDevicesDir + "/end_device-0:0"
	oldTarget := deviceBase + "/target0:0"
	deleteFixtureTree(f, oldTarget)
	delete(f.dirs, deviceBase)
	f.dir(deviceBase)
	f.file(deviceBase+"/sas_address", "0x5000c500a1b2c3d4\n")
	f.dir(deviceBase + "/device/target0:0")
	f.dir(deviceBase + "/device/target0:0/0:0:0:0")

	found := discoverHardware(f, fixtureTime(), "linux")
	if len(found.Topology.Devices) != 1 || found.Topology.Devices[0].SCSIAddress != "0:0:0:0" {
		t.Fatalf("nested sas_device target = %#v", found.Topology.Devices)
	}
	set := buildObservationSet(found)
	if len(set.SASPorts) != 1 || len(set.SASPorts[0].DeviceKeys) != 1 {
		t.Fatalf("nested target port link = %#v", set.SASPorts)
	}
}

func TestTopologySCSIDeviceTargetFallback(t *testing.T) {
	f := newFixture()
	base := sasDevicesDir + "/end_device-0:0"
	f.dir(base + "/device")
	f.dir(base + "/device/target0:0")
	f.dir(base + "/device/target0:0/0:0:0:0")
	if addresses := scsiAddressesOfSASDevice(f, base); len(addresses) != 1 || addresses[0] != "0:0:0:0" {
		t.Fatalf("nested SCSI target = %#v", addresses)
	}
}

func TestTopologyExpanderAddressMergesAcrossClasses(t *testing.T) {
	f := topologyFixture()
	addSASExpanderRecord(f, "expander-0:0", "0x500304800000007f", "phy-0:0:0", "0x5003048000000001", "port-0:0:0")
	delete(f.files, sasExpandersDir+"/expander-0:0/sas_address")
	base := sasDevicesDir + "/expander-0:0"
	f.dir(base)
	f.file(base+"/sas_address", "0x500304800000007f\n")
	found := discoverHardware(f, fixtureTime(), "linux")

	if len(found.Topology.Expanders) != 1 {
		t.Fatalf("merged expanders = %#v", found.Topology.Expanders)
	}
	if expander := found.Topology.Expanders[0]; expander.SASAddress.Value != "0x500304800000007f" {
		t.Fatalf("expander address was lost across classes: %#v", expander)
	}
}

func TestTopologyExpanderAlsoAcceptedFromSASDeviceClass(t *testing.T) {
	f := topologyFixture()
	base := sasDevicesDir + "/expander-0:0"
	f.dir(base)
	f.file(base+"/sas_address", "0x500304800000007e\n")
	addSASExpanderRecord(f, "expander-0:0", "0x500304800000007e", "phy-0:0:0", "0x500304800000007f", "port-0:0:0")
	found := discoverHardware(f, fixtureTime(), "linux")

	if len(found.Topology.Expanders) != 1 || found.Topology.Expanders[0].Name != "expander-0:0" {
		t.Fatalf("sas_device expander = %#v", found.Topology.Expanders)
	}
}

func TestTopologyExpanderAndEnclosureArePartialFriendly(t *testing.T) {
	f := topologyFixture()
	addSASExpanderRecord(f, "expander-0:0", "0x500304800000007f", "phy-0:0:0", "0x5003048000000001", "port-0:0:0")
	addEnclosureRecord(f, "0:0:0", 2)
	found := discoverHardware(f, fixtureTime(), "linux")
	set := buildObservationSet(found)

	expanderPHY, ok := topologyPHYByName(found, "phy-0:0:0")
	if !ok || expanderPHY.Kind != sasKindExpander || expanderPHY.EndpointName != "" {
		t.Fatalf("expander PHY = %#v", expanderPHY)
	}
	if len(found.Topology.Expanders) != 1 {
		t.Fatalf("expanders = %#v", found.Topology.Expanders)
	}
	foundExpander := false
	for _, port := range set.SASPorts {
		if port.Kind == sasKindExpander {
			foundExpander = true
		}
	}
	if !foundExpander {
		t.Fatalf("expander port missing: %#v", set.SASPorts)
	}
	if len(set.Enclosures) != 1 || set.Enclosures[0].Slots.Value == nil || *set.Enclosures[0].Slots.Value != 2 {
		t.Fatalf("enclosure model = %#v", set.Enclosures)
	}
	if set.Enclosures[0].SASAddress.Availability != AvailabilityUnsupported {
		t.Fatalf("enclosure exposed a nonexistent SAS address: %#v", set.Enclosures[0].SASAddress)
	}
}

func TestTopologyExpanderPortHasHostParent(t *testing.T) {
	f := topologyFixture()
	addSASExpanderRecord(f, "expander-0:0", "0x500304800000007f", "phy-0:0:0", "0x5003048000000001", "port-0:0:0")
	addSASPortRecord(f, sasPortFixture{
		Name: "port-0:1", PHYNames: []string{"phy-0:7"},
		Endpoint: "expander-0:0", EndpointSAS: "0x500304800000007f",
	})
	set := discoverObservation(f)

	var hostPort, expanderPort SASPort
	for _, port := range set.SASPorts {
		switch transientValue(port.Identity, transientKindSysfsPath) {
		case "/sys/class/sas_port/port-0:1":
			hostPort = port
		case "/sys/class/sas_port/port-0:0:0":
			expanderPort = port
		}
	}
	if hostPort.Key == "" || expanderPort.Key == "" || expanderPort.ParentPortKey != hostPort.Key {
		t.Fatalf("expander parent port = %#v / host %#v", expanderPort, hostPort)
	}
}

func TestTopologyPartialPortFromPHYIsStillValid(t *testing.T) {
	f := topologyFixture()
	// Remove the port class entry but leave the PHY's port link. The topology
	// must retain the PHY and expose the port as a partial local record.
	deleteFixtureTree(f, sasPortsDir)
	found := discoverHardware(f, fixtureTime(), "linux")
	set := buildObservationSet(found)

	if len(set.SASPHYs) != 8 {
		t.Fatalf("partial topology lost PHYs: %#v", set.Summary)
	}
	foundPartial := false
	for _, port := range set.SASPorts {
		if port.NumPHYs.Availability != AvailabilityOK {
			foundPartial = true
		}
	}
	if !foundPartial {
		t.Fatalf("partial port was not retained: %#v", set.SASPorts)
	}
}
