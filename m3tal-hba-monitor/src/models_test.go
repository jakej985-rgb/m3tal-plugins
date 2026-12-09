package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// observationTime formats the shared fixture clock for model assertions.
func observationTime() string {
	return fixtureTime().UTC().Format(time.RFC3339)
}

// transientValue finds one transient reference in an identity.
func transientValue(identity DeviceIdentity, kind string) string {
	for _, ref := range identity.Transient {
		if ref.Kind == kind {
			return ref.Value
		}
	}
	return ""
}

// sampleObservationSet builds a fully populated payload so every model is
// exercised by the serialization round trip.
func sampleObservationSet() ObservationSet {
	observedAt := observationTime()
	identity := DeviceIdentity{
		StableID:     "device:wwid:5000c500a1b2c3d4",
		Basis:        IdentityBasisWWID,
		Status:       IdentityResolved,
		Correlatable: true,
		Transient: []TransientRef{
			{Kind: transientKindKernelName, Value: "sdb", ObservedAt: observedAt},
			{Kind: transientKindSCSIAddress, Value: "0:0:0:0", ObservedAt: observedAt},
			{Kind: transientKindSysfsPath, Value: "/sys/class/block/sdb", ObservedAt: observedAt},
		},
	}
	unavailable := unavailableMeasurement(AvailabilityUnknown, "none", observedAt, "not collected")
	return ObservationSet{
		ModelVersion:     ModelVersion,
		IdentityContract: IdentityContractVersion,
		ObservedAt:       observedAt,
		Controllers: []Controller{{
			Key:        "controller:sas:0x56c92bf000048d31",
			Identity:   DeviceIdentity{StableID: "controller:sas:0x56c92bf000048d31", Basis: IdentityBasisSASAddress, Status: IdentityResolved, Correlatable: true},
			Family:     familySAS2308,
			Model:      "9207-8i",
			Supported:  true,
			Driver:     newText("mpt3sas", "sysfs:/sys/bus/pci/devices/0000:03:00.0/driver", observedAt),
			Firmware:   newText("20.00.06.00", "sysfs:/sys/class/scsi_host/host0/version_fw", observedAt),
			SASAddress: newText("0x56c92bf000048d31", "sysfs:/sys/class/scsi_host/host0/host_sas_address", observedAt),
		}},
		PCIeLinks: []PCIeLinkState{{
			ControllerKey: "controller:sas:0x56c92bf000048d31",
			Capability: LinkSpec{
				Speed:      newNumber(8, "GT/s", "sysfs:capability-speed", observedAt),
				Width:      newNumber(8, "lanes", "sysfs:capability-width", observedAt),
				Generation: "Gen3",
			},
			Negotiated: LinkSpec{
				Speed:      newNumber(5, "GT/s", "sysfs:current-speed", observedAt),
				Width:      newNumber(4, "lanes", "sysfs:current-width", observedAt),
				Generation: "Gen2",
			},
			State:     pcieLinkLimited,
			Detail:    "negotiated link is below adapter capability",
			Changed:   true,
			Previous:  "Gen2 x2",
			ChangedAt: observedAt,
			AER: AERState{
				Correctable: AERClassState{
					Total:      newNumber(0, "errors", "sysfs:aer_dev_correctable", observedAt),
					Delta:      unavailableMeasurement(AvailabilityUnknown, "sysfs:aer_dev_correctable", observedAt, "no previous observation"),
					DeltaState: aerDeltaBaseline,
					Trend:      aerTrendBaseline,
				},
				Fatal: AERClassState{
					Total:      newNumber(1, "errors", "sysfs:aer_dev_fatal", observedAt),
					Delta:      newNumber(1, "errors", "sysfs:aer_dev_fatal", observedAt),
					DeltaState: aerDeltaOK,
					Trend:      aerTrendRising,
					PreviousAt: observedAt,
				},
				NonFatal: AERClassState{
					Total:      newNumber(0, "errors", "sysfs:aer_dev_nonfatal", observedAt),
					Delta:      newNumber(0, "errors", "sysfs:aer_dev_nonfatal", observedAt),
					DeltaState: aerDeltaOK,
					Trend:      aerTrendClean,
					PreviousAt: observedAt,
				},
				Uncorrectable: AERClassState{
					Total:      newNumber(1, "errors", "sysfs:aer_dev_fatal+aer_dev_nonfatal", observedAt),
					Delta:      newNumber(1, "errors", "sysfs:aer_dev_fatal+aer_dev_nonfatal", observedAt),
					DeltaState: aerDeltaOK,
					Trend:      aerTrendRising,
					PreviousAt: observedAt,
				},
			},
		}},
		SASPorts: []SASPort{{
			Key:           "port:sas:0x56c92bf000048d31",
			Identity:      DeviceIdentity{StableID: "port:sas:0x56c92bf000048d31", Basis: IdentityBasisSASAddress, Status: IdentityResolved, Correlatable: true},
			ControllerKey: "controller:sas:0x56c92bf000048d31",
			SASAddress:    newText("0x56c92bf000048d31", "sysfs:port", observedAt),
			State:         "enabled",
			PHYKeys:       []string{"controller:sas:0x56c92bf000048d31:phy:0"},
			DeviceKeys:    []string{identity.StableID},
			ObservedAt:    observedAt,
			Availability:  AvailabilityOK,
		}},
		SASPHYs: []SASPhy{{
			Key:                "controller:sas:0x56c92bf000048d31:phy:0",
			ControllerKey:      "controller:sas:0x56c92bf000048d31",
			PortKey:            "port:sas:0x56c92bf000048d31",
			Index:              newNumber(0, "index", "sysfs:phy-0:0", observedAt),
			SASAddress:         newText("0x56c92bf000048d31", "sysfs:phy-0:0/sas_address", observedAt),
			AttachedSASAddress: newText("0x5000c500a1b2c3d5", "sysfs:phy-0:0/sas_phy", observedAt),
			NegotiatedRate:     newNumber(6, "Gbit/s", "sysfs:phy-0:0/negotiated_linkrate", observedAt),
			LinkState:          "active",
			Transient:          []TransientRef{{Kind: transientKindSysfsPath, Value: "/sys/class/sas_phy/phy-0:0", ObservedAt: observedAt}},
			ObservedAt:         observedAt,
			Availability:       AvailabilityOK,
		}},
		StorageDevices: []StorageDevice{{
			Key:           identity.StableID,
			Identity:      identity,
			ControllerKey: "controller:sas:0x56c92bf000048d31",
			PortKeys:      []string{"port:sas:0x5000c500a1b2c3d4"},
			DriveEvidence: DriveEvidence{
				Attachment:      driveAttachmentHBA,
				AttachmentBasis: attachmentBasisAdapter,
				Protocol:        driveProtocolSAS,
				ProtocolBasis:   driveProtocolBasisSASAddress,
			},
			LinuxPath:       "/dev/sdb",
			SCSIAddress:     "0:0:0:0",
			Vendor:          newText("SEAGATE", "sysfs:vendor", observedAt),
			Model:           newText("ST4000NM0035", "sysfs:model", observedAt),
			Serial:          newText("SN-sdb", "sysfs:serial", observedAt),
			WWN:             newText("5000c500a1b2c3d4", "sysfs:wwid", observedAt),
			SASAddress:      newText("0x5000c500a1b2c3d4", topologyJoinedSource, observedAt),
			Capacity:        newNumber(4000787030016, "bytes", "sysfs:size", observedAt),
			Firmware:        newText("0005", "sysfs:rev", observedAt),
			FirstSeen:       observedAt,
			LastSeen:        observedAt,
			HealthOwnership: healthOwnershipFor(driveProtocolSAS),
			Health: DriveHealth{
				SASSCSI: SASSCSIHealth{
					Availability: AvailabilityOK,
					Status:       HealthOK,
					Source:       "sysfs:scsi_device",
					ObservedAt:   observedAt,
					Temperature:  newNumber(35, "C", "sysfs:temperature", observedAt),
					MediaErrors:  newNumber(0, "errors", "sysfs:media_errors", observedAt),
					GrownDefects: newNumber(0, "count", "sysfs:grown_defects", observedAt),
				},
				ATASMART: ATASMARTHealth{
					Availability:       AvailabilityUnsupported,
					Status:             HealthUnsupported,
					Source:             "m3tal-smart",
					ObservedAt:         observedAt,
					Reason:             "owned by m3tal-smart",
					Temperature:        unavailable,
					ReallocatedSectors: unavailable,
					PendingSectors:     unavailable,
				},
				NVMe: NVMeHealth{
					Availability:   AvailabilityUnsupported,
					Status:         HealthUnsupported,
					Source:         "m3tal-smart",
					ObservedAt:     observedAt,
					Reason:         "owned by m3tal-smart",
					Temperature:    unavailable,
					PercentageUsed: unavailable,
					MediaErrors:    unavailable,
				},
			},
		}},
		Events: []ControllerEvent{{
			ID:            "event:1",
			DedupeKey:     "mpt3sas:host0:reset:1764568800",
			ControllerKey: "controller:sas:0x56c92bf000048d31",
			DeviceKey:     identity.StableID,
			Type:          "controller_reset",
			Severity:      "warning",
			Source:        "journal",
			Message:       "controller reset",
			ObservedAt:    observedAt,
			Evidence:      []string{"mpt3sas: reset"},
			Availability:  AvailabilityOK,
		}},
		Findings: []DiagnosticFinding{{
			ID:           "finding:pcie:0",
			Domain:       DomainPCIe,
			Code:         "pcie.link_limited",
			Severity:     "info",
			SubjectKey:   "controller:sas:0x56c92bf000048d31",
			Message:      "link trained below capability",
			Evidence:     []string{"negotiated Gen2 x4; capability Gen3 x8"},
			ObservedAt:   observedAt,
			Availability: AvailabilityOK,
		}},
		Alerts: []Alert{{
			ID:         "alert:1",
			Domain:     DomainPCIe,
			SubjectKey: "controller:sas:0x56c92bf000048d31",
			Code:       "pcie.aer_rising",
			Severity:   "warning",
			Message:    "correctable AER counter is rising",
			FirstSeen:  observedAt,
			LastSeen:   observedAt,
			Active:     true,
		}},
		Health: HealthSnapshot{
			Collector:  domainHealth(DomainCollector, HealthOK, AvailabilityOK, "pci=ok", observedAt),
			Controller: domainHealth(DomainController, HealthUnknown, AvailabilityUnknown, "1 controller identified", observedAt),
			PCIe:       domainHealth(DomainPCIe, HealthOK, AvailabilityOK, "1 link limited", observedAt),
			SASPHY:     domainHealth(DomainSASPHY, HealthOK, AvailabilityOK, "1 PHY active", observedAt),
			Device:     domainHealth(DomainDevice, HealthUnknown, AvailabilityUnknown, "1 device present", observedAt),
			SASSCSI:    domainHealth(DomainSASSCSI, HealthOK, AvailabilityOK, "1 device healthy", observedAt),
			ATASMART: domainHealth(
				DomainATASMART, HealthUnsupported, AvailabilityUnsupported, "owned by m3tal-smart", observedAt,
			),
			NVMe: domainHealth(
				DomainNVMe, HealthUnsupported, AvailabilityUnsupported, "owned by m3tal-smart", observedAt,
			),
		},
		Summary: ObservationSummary{
			Controllers:    1,
			PCIeLinks:      1,
			SASPorts:       1,
			SASPHYs:        1,
			StorageDevices: 1,
			Events:         1,
			Findings:       1,
			Alerts:         1,
		},
	}
}

func TestModelContractVersionsArePinned(t *testing.T) {
	if ModelVersion != "hba-monitor.observations/v1" {
		t.Fatalf("ModelVersion = %q; bumping it is a deliberate contract change", ModelVersion)
	}
	if IdentityContractVersion != "m3tal.device-identity/v1" {
		t.Fatalf("IdentityContractVersion = %q; Core owns this contract", IdentityContractVersion)
	}
}

func TestObservationSetJSONRoundTrip(t *testing.T) {
	set := sampleObservationSet()

	encoded, err := json.Marshal(set)
	if err != nil {
		t.Fatalf("marshal observation set: %v", err)
	}
	var decoded ObservationSet
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal observation set: %v", err)
	}
	reencoded, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("remarshal observation set: %v", err)
	}
	if string(encoded) != string(reencoded) {
		t.Fatalf("JSON round trip changed the payload:\n%s\n%s", encoded, reencoded)
	}
	if !reflect.DeepEqual(set, decoded) {
		t.Fatalf("decoded model differs from the original:\n%#v\n%#v", set, decoded)
	}

	var object map[string]interface{}
	if err := json.Unmarshal(encoded, &object); err != nil {
		t.Fatalf("decode payload object: %v", err)
	}
	if object["model_version"] != ModelVersion || object["identity_contract"] != IdentityContractVersion {
		t.Fatalf("payload does not carry its versions: %#v", object)
	}
	for _, key := range []string{"controllers", "pcie_links", "sas_ports", "sas_phys", "storage_devices", "events", "findings", "alerts", "alert_report", "diagnostics", "health", "summary"} {
		if _, ok := object[key]; !ok {
			t.Fatalf("payload is missing %q: %#v", key, object)
		}
	}
	// Plugin identity and version belong to the manifest and m3tal.init, not
	// the observation contract; a copy here would go stale on every release.
	for _, forbidden := range []string{"plugin", "plugin_version"} {
		if _, ok := object[forbidden]; ok {
			t.Fatalf("payload embeds %q: %#v", forbidden, object)
		}
	}
}

func TestMeasurementKeepsValidZeroDistinctFromUnavailable(t *testing.T) {
	observedAt := observationTime()
	zero := newNumber(0, "errors", "sysfs:aer_dev_correctable", observedAt)
	encoded, err := json.Marshal(zero)
	if err != nil {
		t.Fatalf("marshal zero measurement: %v", err)
	}
	var object map[string]interface{}
	if err := json.Unmarshal(encoded, &object); err != nil {
		t.Fatalf("unmarshal zero measurement: %v", err)
	}
	value, ok := object["value"]
	if !ok {
		t.Fatalf("a valid zero lost its value: %#v", object)
	}
	if value != float64(0) {
		t.Fatalf("zero measurement value = %#v, want 0", value)
	}
	if object["availability"] != string(AvailabilityOK) {
		t.Fatalf("zero measurement availability = %#v", object["availability"])
	}

	denied := measurementFromField(Field{State: statePermissionDenied}, "sysfs:aer_dev_fatal", observedAt)
	encoded, err = json.Marshal(denied)
	if err != nil {
		t.Fatalf("marshal unavailable measurement: %v", err)
	}
	object = map[string]interface{}{}
	if err := json.Unmarshal(encoded, &object); err != nil {
		t.Fatalf("unmarshal unavailable measurement: %v", err)
	}
	if _, ok := object["value"]; ok {
		t.Fatalf("unavailable evidence must not carry a numeric value: %#v", object)
	}
	if object["availability"] != string(AvailabilityPermissionDenied) {
		t.Fatalf("unavailable availability = %#v", object["availability"])
	}
	if denied.Available() {
		t.Fatal("permission_denied measurement reports available")
	}
	if !zero.Available() {
		t.Fatal("valid zero measurement reports unavailable")
	}

	malformed := measurementFromField(Field{State: stateMalformed}, "sysfs:aer_dev_fatal", observedAt)
	if malformed.Availability != AvailabilityMalformed || malformed.Value != nil {
		t.Fatalf("malformed measurement = %#v", malformed)
	}
	unsupported := measurementFromField(Field{State: stateUnsupported}, "sysfs:aer_dev_fatal", observedAt)
	if unsupported.Availability != AvailabilityUnsupported {
		t.Fatalf("unsupported measurement = %#v", unsupported)
	}
	missing := measurementFromField(Field{State: stateMissing}, "sysfs:aer_dev_fatal", observedAt)
	if missing.Availability != AvailabilityUnavailable {
		t.Fatalf("missing measurement = %#v", missing)
	}
}

func TestAvailabilityForState(t *testing.T) {
	cases := map[string]Availability{
		stateOK:               AvailabilityOK,
		stateMissing:          AvailabilityUnavailable,
		statePermissionDenied: AvailabilityPermissionDenied,
		stateMalformed:        AvailabilityMalformed,
		stateUnsupported:      AvailabilityUnsupported,
		stateTruncated:        AvailabilityTruncated,
		stateError:            AvailabilityError,
		"":                    AvailabilityUnknown,
	}
	for state, want := range cases {
		if got := availabilityForState(state); got != want {
			t.Fatalf("availabilityForState(%q) = %q, want %q", state, got, want)
		}
	}
}

func TestObservationSetMapsDiscovery(t *testing.T) {
	found := discoverHardware(sasFixture(), fixtureTime(), "linux")
	set := buildObservationSet(found)

	if set.ModelVersion != ModelVersion || set.IdentityContract != IdentityContractVersion {
		t.Fatalf("model versions = %q / %q", set.ModelVersion, set.IdentityContract)
	}
	if set.Summary.Controllers != 1 || set.Summary.PCIeLinks != 1 || set.Summary.StorageDevices != 2 {
		t.Fatalf("summary = %#v", set.Summary)
	}
	if set.Summary.SASPorts != 0 || set.Summary.SASPHYs != 2 || set.Summary.Enclosures != 0 ||
		set.Summary.Events != 0 || set.Summary.Findings != 0 {
		t.Fatalf("unexpected topology summary: %#v", set.Summary)
	}

	controller := set.Controllers[0]
	wantStable := "controller:sas:0x56c92bf000048d31"
	if controller.Identity.StableID != wantStable || !controller.Identity.Correlatable {
		t.Fatalf("controller identity = %#v", controller.Identity)
	}
	if controller.Key != wantStable {
		t.Fatalf("controller key = %q, want stable ID", controller.Key)
	}
	if transientValue(controller.Identity, transientKindPCIAddress) != "0000:03:00.0" {
		t.Fatalf("controller lost its transient PCI address: %#v", controller.Identity)
	}
	if transientValue(controller.Identity, transientKindSCSIHost) != "host0" {
		t.Fatalf("controller lost its transient SCSI host: %#v", controller.Identity)
	}
	if controller.Driver.Text != "mpt3sas" || controller.Firmware.Text != "20.00.06.00" {
		t.Fatalf("controller evidence = %#v", controller)
	}
	if controller.SASAddress.Text != "0x56c92bf000048d31" {
		t.Fatalf("controller SAS address = %#v", controller.SASAddress)
	}

	if len(set.PCIeLinks) != 1 || set.PCIeLinks[0].ControllerKey != wantStable {
		t.Fatalf("PCIe link is not linked to the controller: %#v", set.PCIeLinks)
	}
	if set.PCIeLinks[0].State != pcieLinkUnknown {
		t.Fatalf("fixture has no PCIe attributes, state = %q", set.PCIeLinks[0].State)
	}

	devices := map[string]StorageDevice{}
	for _, device := range set.StorageDevices {
		devices[device.Identity.StableID] = device
	}
	wwidDevice, ok := devices["device:wwid:5000c500a1b2c3d4"]
	if !ok {
		t.Fatalf("WWID device is missing: %#v", devices)
	}
	if wwidDevice.Identity.Basis != IdentityBasisWWID || !wwidDevice.Identity.Correlatable {
		t.Fatalf("WWID identity = %#v", wwidDevice.Identity)
	}
	if wwidDevice.ControllerKey != wantStable {
		t.Fatalf("device controller link = %q", wwidDevice.ControllerKey)
	}
	if transientValue(wwidDevice.Identity, transientKindKernelName) != "sdb" {
		t.Fatalf("kernel name is not recorded as transient: %#v", wwidDevice.Identity)
	}
	if strings.Contains(wwidDevice.Identity.StableID, "/dev/") || strings.Contains(wwidDevice.Identity.StableID, "0:0:0:0") {
		t.Fatalf("stable ID contains a transient path: %q", wwidDevice.Identity.StableID)
	}
	sdcDevice, ok := devices["device:serial:sn-sdc"]
	if !ok {
		t.Fatalf("serial fallback identity is missing: %#v", devices)
	}
	if sdcDevice.Identity.Basis != IdentityBasisSerial || !sdcDevice.Identity.Correlatable {
		t.Fatalf("serial identity = %#v", sdcDevice.Identity)
	}
	if sdcDevice.Health.SASSCSI.Status != HealthUnknown || sdcDevice.Health.SASSCSI.Availability != AvailabilityUnknown {
		t.Fatalf("SAS/SCSI health should be unknown, not zero or healthy: %#v", sdcDevice.Health.SASSCSI)
	}
	if sdcDevice.Health.ATASMART.Status != HealthUnsupported || sdcDevice.Health.ATASMART.Availability != AvailabilityUnsupported {
		t.Fatalf("ATA SMART health should be unsupported here: %#v", sdcDevice.Health.ATASMART)
	}
	if sdcDevice.Health.NVMe.Status != HealthUnsupported {
		t.Fatalf("NVMe health should be unsupported here: %#v", sdcDevice.Health.NVMe)
	}

	if set.Health.Collector.Status != HealthOK {
		t.Fatalf("collector health = %#v", set.Health.Collector)
	}
	if set.Health.Controller.Status != HealthUnknown || set.Health.Controller.Availability != AvailabilityUnknown {
		t.Fatalf("controller health must stay unknown without health evidence: %#v", set.Health.Controller)
	}
	if set.Health.PCIe.Status != HealthUnknown || set.Health.PCIe.Availability != AvailabilityUnknown {
		t.Fatalf("PCIe health should be unknown without usable link attributes: %#v", set.Health.PCIe)
	}
	if set.Health.Device.Status != HealthUnknown || set.Health.Device.Availability != AvailabilityUnknown {
		t.Fatalf("device health must stay unknown without health evidence: %#v", set.Health.Device)
	}
	if set.Health.SASPHY.Domain != DomainSASPHY || set.Health.SASSCSI.Domain != DomainSASSCSI ||
		set.Health.ATASMART.Domain != DomainATASMART || set.Health.NVMe.Domain != DomainNVMe {
		t.Fatalf("health domains are not distinct: %#v", set.Health)
	}
	if set.Health.ATASMART.Status == set.Health.SASSCSI.Status {
		t.Fatalf("ATA SMART and SAS/SCSI health were merged: %#v", set.Health)
	}
}

func TestHealthDomainsWithoutEvidenceAreUnknown(t *testing.T) {
	set := buildObservationSet(discoverHardware(newFixture(), fixtureTime(), "linux"))

	for _, domain := range []DomainHealth{set.Health.Controller, set.Health.Device, set.Health.PCIe} {
		if domain.Status != HealthUnknown || domain.Availability != AvailabilityUnknown {
			t.Fatalf("%s health without evidence = %#v", domain.Domain, domain)
		}
	}
	if set.Health.Controller.Summary != "no storage controllers discovered" ||
		set.Health.Device.Summary != "no HBA-attached storage devices discovered" {
		t.Fatalf("empty health summaries = %#v / %#v", set.Health.Controller, set.Health.Device)
	}
}

func TestPCIeHealthAvailability(t *testing.T) {
	observedAt := observationTime()
	cases := []struct {
		name       string
		links      []PCIeLinkState
		wantStatus HealthStatus
		wantAvail  Availability
	}{
		{"no links", nil, HealthUnknown, AvailabilityUnknown},
		{"all unknown", []PCIeLinkState{{State: pcieLinkUnknown}}, HealthUnknown, AvailabilityUnknown},
		{"mixed known and unknown", []PCIeLinkState{{State: pcieLinkOK}, {State: pcieLinkUnknown}}, HealthUnknown, AvailabilityUnknown},
		{"down", []PCIeLinkState{{State: pcieLinkDown}}, HealthDegraded, AvailabilityOK},
		{"ok", []PCIeLinkState{{State: pcieLinkOK}}, HealthOK, AvailabilityOK},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := pcieHealth(testCase.links, observedAt)
			if got.Status != testCase.wantStatus || got.Availability != testCase.wantAvail {
				t.Fatalf("pcieHealth = %#v, want status %q availability %q", got, testCase.wantStatus, testCase.wantAvail)
			}
		})
	}
}

func TestCollectorHealthReflectsDiscoveryStatus(t *testing.T) {
	observedAt := observationTime()
	cases := []struct {
		name       string
		status     string
		wantStatus HealthStatus
		wantAvail  Availability
	}{
		{"ok", discoveryOK, HealthOK, AvailabilityOK},
		{"degraded", discoveryDegraded, HealthDegraded, AvailabilityOK},
		{"unavailable", discoveryUnavailable, HealthUnavailable, AvailabilityUnavailable},
		{"unknown", "", HealthUnknown, AvailabilityUnknown},
	}
	found := DiscoveryResult{Sources: []SourceReport{{Name: "pci", State: stateOK}}}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			found.Status = testCase.status
			got := collectorHealth(found, observedAt)
			if got.Status != testCase.wantStatus || got.Availability != testCase.wantAvail {
				t.Fatalf("collectorHealth = %#v, want status %q availability %q", got, testCase.wantStatus, testCase.wantAvail)
			}
			if got.Summary != "pci=ok" {
				t.Fatalf("collector summary = %q", got.Summary)
			}
		})
	}
}

func TestObservationSetKeepsUnavailableEvidence(t *testing.T) {
	f := sasFixture()
	f.deny(scsiHostsDir + "/host0/version_fw")

	set := buildObservationSet(discoverHardware(f, fixtureTime(), "linux"))
	controller := set.Controllers[0]
	if controller.Firmware.Availability != AvailabilityPermissionDenied {
		t.Fatalf("denied firmware is not permission_denied: %#v", controller.Firmware)
	}
	if controller.Firmware.Value != nil || controller.Firmware.Text != "" {
		t.Fatalf("unavailable firmware carries a value: %#v", controller.Firmware)
	}
	if controller.Driver.Availability != AvailabilityOK || controller.Driver.Text != "mpt3sas" {
		t.Fatalf("one denied attribute blanked its sibling: %#v", controller.Driver)
	}
}

func TestObservationSetKeepsZeroAERAndBaselineDelta(t *testing.T) {
	f := sasFixture()
	base := pciDevicesDir + "/0000:03:00.0"
	f.file(base+"/max_link_speed", "8.0 GT/s PCIe\n")
	f.file(base+"/max_link_width", "8\n")
	f.file(base+"/current_link_speed", "8.0 GT/s PCIe\n")
	f.file(base+"/current_link_width", "8\n")
	f.file(base+"/aer_dev_correctable", "RxErr 0\nTOTAL_ERR_COR 0\n")
	f.file(base+"/aer_dev_fatal", "TOTAL_ERR_FATAL 0\n")
	f.file(base+"/aer_dev_nonfatal", "TOTAL_ERR_NONFATAL 0\n")

	set := buildObservationSet(discoverHardware(f, fixtureTime(), "linux"))
	link := set.PCIeLinks[0]
	if link.State != pcieLinkOK || link.Capability.Generation != "Gen3" {
		t.Fatalf("link = %#v", link)
	}
	total := link.AER.Correctable.Total
	if !total.Available() || total.Value == nil || *total.Value != 0 {
		t.Fatalf("AER zero total is not a valid zero: %#v", total)
	}
	delta := link.AER.Correctable.Delta
	if delta.Available() || delta.Value != nil {
		t.Fatalf("baseline delta carries a numeric value: %#v", delta)
	}
	if delta.Availability != AvailabilityUnknown {
		t.Fatalf("baseline delta availability = %q", delta.Availability)
	}
	if link.AER.Correctable.Trend != aerTrendBaseline {
		t.Fatalf("AER trend = %q", link.AER.Correctable.Trend)
	}
	uncorrectable := link.AER.Uncorrectable.Total
	if !uncorrectable.Available() || uncorrectable.Value == nil || *uncorrectable.Value != 0 {
		t.Fatalf("aggregate uncorrectable zero = %#v", uncorrectable)
	}
	if set.Health.PCIe.Status != HealthOK {
		t.Fatalf("a healthy trained link reported %q", set.Health.PCIe.Status)
	}
}

func TestObservationIdentitySurvivesKernelNameChange(t *testing.T) {
	first := buildObservationSet(discoverHardware(oneDriveFixture("sdb"), fixtureTime(), "linux"))
	second := buildObservationSet(discoverHardware(oneDriveFixture("sdz"), fixtureTime(), "linux"))

	if len(first.StorageDevices) != 1 || len(second.StorageDevices) != 1 {
		t.Fatalf("expected one device per pass: %#v / %#v", first.StorageDevices, second.StorageDevices)
	}
	firstDevice := first.StorageDevices[0]
	secondDevice := second.StorageDevices[0]
	if firstDevice.Identity.StableID != secondDevice.Identity.StableID {
		t.Fatalf("stable ID changed with the kernel name: %q vs %q",
			firstDevice.Identity.StableID, secondDevice.Identity.StableID)
	}
	if firstDevice.Key != secondDevice.Key {
		t.Fatalf("observation key changed with the kernel name: %q vs %q", firstDevice.Key, secondDevice.Key)
	}
	if transientValue(firstDevice.Identity, transientKindKernelName) == transientValue(secondDevice.Identity, transientKindKernelName) {
		t.Fatal("fixtures should expose different kernel names")
	}
	if transientValue(firstDevice.Identity, transientKindKernelName) != "sdb" ||
		transientValue(secondDevice.Identity, transientKindKernelName) != "sdz" {
		t.Fatalf("kernel names are not tracked as transient: %#v / %#v", firstDevice.Identity, secondDevice.Identity)
	}
}

func TestAmbiguousIdentitiesStaySeparate(t *testing.T) {
	f := newFixture()
	for _, address := range []string{"0000:03:00.0", "0000:04:00.0"} {
		addController(f, address, "1000", "0086", "010700")
	}
	addHost(f, "host0", "0000:03:00.0", "mpt3sas", "5 6c92bf000048d31")
	addHost(f, "host1", "0000:04:00.0", "mpt3sas", "5 6c92bf000048d32")
	addHostIdentity(f, "host0", "LSISAS2308", "LSI2308-IT", "0x56c92bf000048d31", "20.00.06.00")
	addHostIdentity(f, "host1", "LSISAS2308", "LSI2308-IT", "0x56c92bf000048d31", "20.00.06.00")

	set := buildObservationSet(discoverHardware(f, fixtureTime(), "linux"))

	if len(set.Controllers) != 2 {
		t.Fatalf("both controllers must stay visible: %#v", set.Controllers)
	}
	keys := map[string]bool{}
	for _, controller := range set.Controllers {
		if controller.Identity.Status != IdentityAmbiguous || controller.Identity.Correlatable {
			t.Fatalf("duplicate SAS address was not treated as ambiguous: %#v", controller.Identity)
		}
		if !strings.Contains(controller.Identity.Detail, "shared") {
			t.Fatalf("ambiguity detail = %q", controller.Identity.Detail)
		}
		if !strings.HasPrefix(controller.Key, "hba:controller:local:pci:") {
			t.Fatalf("ambiguous controller key = %q", controller.Key)
		}
		if keys[controller.Key] {
			t.Fatalf("ambiguous controllers share a key: %q", controller.Key)
		}
		keys[controller.Key] = true
	}
	for _, link := range set.PCIeLinks {
		if !keys[link.ControllerKey] {
			t.Fatalf("PCIe link points at a merged controller key: %#v", link)
		}
	}
	if set.Health.Controller.Status != HealthUnknown {
		t.Fatalf("identity ambiguity invented a controller health verdict: %#v", set.Health.Controller)
	}

	devices := []StorageDevice{
		{Identity: DeviceIdentity{StableID: "device:wwid:same", Basis: IdentityBasisWWID, Status: IdentityResolved, Correlatable: true}},
		{Identity: DeviceIdentity{StableID: "device:wwid:same", Basis: IdentityBasisWWID, Status: IdentityResolved, Correlatable: true}},
	}
	markAmbiguousDeviceIdentities(devices)
	for _, device := range devices {
		if device.Identity.Status != IdentityAmbiguous || device.Identity.Correlatable {
			t.Fatalf("duplicate device identity was merged: %#v", device.Identity)
		}
	}
}

func TestDeviceObservationKeyFallbacks(t *testing.T) {
	observedAt := observationTime()
	cases := []struct {
		name     string
		identity DeviceIdentity
		want     string
	}{
		{
			name:     "resolved uses the stable ID",
			identity: DeviceIdentity{StableID: "device:wwid:abc", Status: IdentityResolved, Correlatable: true},
			want:     "device:wwid:abc",
		},
		{
			name: "unresolved falls back to the transient SCSI address",
			identity: DeviceIdentity{
				Basis:  IdentityBasisTransient,
				Status: IdentityUnresolved,
				Transient: []TransientRef{
					{Kind: transientKindSCSIAddress, Value: "0:0:0:0", ObservedAt: observedAt},
				},
			},
			want: "hba:device:local:scsi:0:0:0:0",
		},
		{
			name: "first ambiguous device keeps its own local key",
			identity: DeviceIdentity{
				StableID: "device:wwid:same",
				Status:   IdentityAmbiguous,
				Transient: []TransientRef{
					{Kind: transientKindSCSIAddress, Value: "0:0:1:0", ObservedAt: observedAt},
				},
			},
			want: "hba:device:local:scsi:0:0:1:0",
		},
		{
			name: "second ambiguous device keeps a distinct local key",
			identity: DeviceIdentity{
				StableID: "device:wwid:same",
				Status:   IdentityAmbiguous,
				Transient: []TransientRef{
					{Kind: transientKindSCSIAddress, Value: "0:0:2:0", ObservedAt: observedAt},
				},
			},
			want: "hba:device:local:scsi:0:0:2:0",
		},
		{
			name:     "no evidence has a local unresolved key",
			identity: DeviceIdentity{Status: IdentityUnresolved},
			want:     "hba:device:local:unresolved",
		},
	}
	keys := map[string]bool{}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := deviceObservationKey(testCase.identity)
			if got != testCase.want {
				t.Fatalf("deviceObservationKey = %q, want %q", got, testCase.want)
			}
			keys[got] = true
		})
	}
	if len(keys) != len(cases) {
		t.Fatalf("fallback keys collide: %#v", keys)
	}
}

func TestAERDeltaStates(t *testing.T) {
	observedAt := observationTime()
	zero := int64(0)
	cases := []struct {
		name      string
		class     PCIeAERClass
		wantAvail Availability
		wantValue bool
	}{
		{"ok zero delta", PCIeAERClass{Delta: &zero, DeltaState: aerDeltaOK}, AvailabilityOK, true},
		{"baseline", PCIeAERClass{DeltaState: aerDeltaBaseline}, AvailabilityUnknown, false},
		{"reset", PCIeAERClass{DeltaState: aerDeltaReset}, AvailabilityUnavailable, false},
		{"unknown state", PCIeAERClass{}, AvailabilityUnavailable, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := aerDeltaMeasurement(testCase.class, "sysfs:aer_dev_correctable", observedAt)
			if got.Availability != testCase.wantAvail {
				t.Fatalf("aerDeltaMeasurement availability = %q, want %q", got.Availability, testCase.wantAvail)
			}
			if (got.Value != nil) != testCase.wantValue {
				t.Fatalf("aerDeltaMeasurement value presence = %v, want %v (%#v)", got.Value != nil, testCase.wantValue, got)
			}
		})
	}
}

func TestCorrelateObservationsGroupsAndSplitsConflicts(t *testing.T) {
	observedAt := observationTime()
	identity := DeviceIdentity{
		StableID:     "device:wwid:5000c500a1b2c3d4",
		Basis:        IdentityBasisWWID,
		Status:       IdentityResolved,
		Correlatable: true,
	}
	observations := []PluginObservation{
		{
			Plugin: "hba-monitor", PluginVersion: "0.3.0", ModelVersion: ModelVersion,
			ObservationID: "hba:device:1", Identity: identity,
			Vendor: "SEAGATE", Model: "ST4000NM0035", Serial: "SN-1", ObservedAt: observedAt,
		},
		{
			Plugin: "smart", PluginVersion: "0.1.0", ModelVersion: "smart.observations/v1",
			ObservationID: "smart:device:1", Identity: identity,
			Vendor: "seagate", Model: "ST4000NM0035", Serial: "SN-1", ObservedAt: observedAt,
		},
	}

	correlated := CorrelateObservations(observations)
	if len(correlated) != 1 {
		t.Fatalf("matching observations were not correlated: %#v", correlated)
	}
	if correlated[0].Status != IdentityResolved || len(correlated[0].Observations) != 2 {
		t.Fatalf("correlation = %#v", correlated[0])
	}
	if correlated[0].StableID != identity.StableID {
		t.Fatalf("correlation lost the stable ID: %#v", correlated[0])
	}

	conflicting := append([]PluginObservation{}, observations...)
	conflicting[1].Model = "ST600MM0006"
	correlated = CorrelateObservations(conflicting)
	if len(correlated) != 2 {
		t.Fatalf("conflicting observations were silently merged: %#v", correlated)
	}
	for _, result := range correlated {
		if result.Status != IdentityConflicted || len(result.Observations) != 1 {
			t.Fatalf("conflict result = %#v", result)
		}
		if !strings.Contains(result.Detail, "model") {
			t.Fatalf("conflict detail does not name the attribute: %q", result.Detail)
		}
	}

	unresolved := DeviceIdentity{
		Basis:  IdentityBasisTransient,
		Status: IdentityUnresolved,
		Detail: "no WWID or serial",
		Transient: []TransientRef{
			{Kind: transientKindKernelName, Value: "sdb", ObservedAt: observedAt},
		},
	}
	correlated = CorrelateObservations([]PluginObservation{
		{Plugin: "hba-monitor", ObservationID: "hba:1", Identity: unresolved, ObservedAt: observedAt},
		{Plugin: "smart", ObservationID: "smart:1", Identity: unresolved, ObservedAt: observedAt},
	})
	if len(correlated) != 2 {
		t.Fatalf("unresolved identities were merged: %#v", correlated)
	}
	for _, result := range correlated {
		if result.Status != IdentityUnresolved || result.StableID != "" || len(result.Observations) != 1 {
			t.Fatalf("unresolved result = %#v", result)
		}
	}

	ambiguous := DeviceIdentity{
		StableID: "device:wwid:5000c500a1b2c3d4",
		Basis:    IdentityBasisWWID,
		Status:   IdentityAmbiguous,
		Detail:   "stable identity is shared by 2 devices; identities are not merged",
	}
	correlated = CorrelateObservations([]PluginObservation{
		{Plugin: "hba-monitor", ObservationID: "hba:ambiguous", Identity: ambiguous, ObservedAt: observedAt},
		{Plugin: "smart", ObservationID: "smart:ambiguous", Identity: ambiguous, ObservedAt: observedAt},
	})
	if len(correlated) != 2 {
		t.Fatalf("ambiguous identities were merged: %#v", correlated)
	}
	for _, result := range correlated {
		if result.Status != IdentityAmbiguous || result.StableID != ambiguous.StableID || len(result.Observations) != 1 {
			t.Fatalf("ambiguous result = %#v", result)
		}
	}
}

func TestCollectionResponseCarriesModelWithoutUIRows(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	initHbaSettings()
	sample := startSampler()
	defer sample.close()

	found := discoverHardware(sasFixture(), fixtureTime(), "linux")
	response := collectResponse(currentHbaSettings(), sample, found)

	telemetry, ok := response["telemetry"].(map[string]interface{})
	if !ok {
		t.Fatalf("telemetry missing: %#v", response)
	}
	observations, ok := telemetry["observations"].(ObservationSet)
	if !ok {
		t.Fatalf("normalized observations missing: %#v", telemetry)
	}
	if observations.ModelVersion != ModelVersion || observations.IdentityContract != IdentityContractVersion {
		t.Fatalf("observations version = %#v", observations)
	}
	if observations.Summary.Controllers != 1 || observations.Summary.StorageDevices != 2 {
		t.Fatalf("observation summary = %#v", observations.Summary)
	}

	encoded, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal collect response: %v", err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("unmarshal collect response: %v", err)
	}
	telemetry, _ = decoded["telemetry"].(map[string]interface{})
	object, ok := telemetry["observations"].(map[string]interface{})
	if !ok {
		t.Fatalf("serialized observations missing: %#v", telemetry)
	}
	for _, uiKey := range []string{"headers", "rows", "tables", "widgets", "plugin", "plugin_version"} {
		if _, ok := object[uiKey]; ok {
			t.Fatalf("observation model must not carry %q: %#v", uiKey, object)
		}
	}
	health, ok := object["health"].(map[string]interface{})
	if !ok {
		t.Fatalf("health snapshot missing: %#v", object)
	}
	for _, domain := range []string{"collector", "controller", "pcie", "sas_phy", "device", "sas_scsi", "ata_smart", "nvme"} {
		if _, ok := health[domain].(map[string]interface{}); !ok {
			t.Fatalf("health domain %q missing: %#v", domain, health)
		}
	}
	if _, ok := health["status"]; ok {
		t.Fatalf("health snapshot must not publish an aggregate status: %#v", health)
	}
	for _, domain := range []string{"controller", "device"} {
		entry, _ := health[domain].(map[string]interface{})
		if entry["status"] != string(HealthUnknown) || entry["availability"] != string(AvailabilityUnknown) {
			t.Fatalf("%s health without probes = %#v", domain, entry)
		}
	}
	summary, ok := object["summary"].(map[string]interface{})
	if !ok || summary["controllers"] != float64(1) || summary["storage_devices"] != float64(2) {
		t.Fatalf("serialized summary = %#v", object["summary"])
	}

	tables, ok := decoded["tables"].([]interface{})
	if !ok || len(tables) != 7 {
		t.Fatalf("UI tables must remain a separate contract: %#v", decoded["tables"])
	}
}
