package main

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// attr builds a read attribute, keeping "not reported" distinct from "".
func attr(value string) Field {
	if value == "" {
		return Field{State: stateMissing}
	}
	return Field{Value: value, State: stateOK}
}

// pciAdapter builds one LSI PCI function in the shape discovery records it.
func pciAdapter(address, device, subsystemVendor, subsystemDevice, class string) PCIDevice {
	return PCIDevice{
		Address:         address,
		Vendor:          attr(lsiVendorID),
		Device:          attr(device),
		SubsystemVendor: attr(subsystemVendor),
		SubsystemDevice: attr(subsystemDevice),
		Class:           attr(class),
		Revision:        attr("05"),
		Driver:          attr("mpt3sas"),
	}
}

// hostAdapter builds one SCSI host with the attributes mpt3sas exposes.
func hostAdapter(name string, id int, pciAddress string) SCSIHost {
	return SCSIHost{
		Name:       name,
		HostID:     id,
		PCIAddress: pciAddress,
		PCIKnown:   pciAddress != "",
		Driver:     attr("mpt3sas"),
		Product:    attr("LSISAS2308"),
		BoardName:  attr("LSI2308-IT"),
		SASAddress: attr("0x56c92bf000048d31"),
		Firmware:   attr("20.00.06.00"),
		PHYs:       attr("8"),
	}
}

func TestAdapterRegistryHasUniqueKeys(t *testing.T) {
	seen := map[string]bool{}
	for _, spec := range adapterRegistry {
		key := fmt.Sprintf("%s|%s|%s", spec.device, spec.subsystemVendor, spec.subsystemDevice)
		if seen[key] {
			t.Fatalf("registry has a duplicate key %q; selection would not be deterministic", key)
		}
		seen[key] = true
		if spec.family == "" || spec.family == familyUnknown {
			t.Fatalf("registry entry %q has no family: %#v", key, spec)
		}
		if spec.subsystemDevice == "" && spec.subsystemVendor != "" {
			t.Fatalf("registry entry %q has a subsystem vendor without a device", key)
		}
		if spec.subsystemDevice != "" && spec.model == modelUnknown {
			t.Fatalf("subsystem entry %q must name a model", key)
		}
	}
}

func TestAdaptersIdentifyKnownFamilies(t *testing.T) {
	cases := []struct {
		name            string
		device          string
		subsystemVendor string
		subsystemDevice string
		family          string
		model           string
	}{
		{"SAS2008 9211-8i", "0072", lsiVendorID, "3020", familySAS2008, "9211-8i"},
		{"SAS2308 9207-8i", "0086", lsiVendorID, "3020", familySAS2308, "9207-8i"},
		{"SAS2308 by device only", "0087", "", "", familySAS2308, modelUnknown},
		{"SAS3008 9300-8i", "0097", lsiVendorID, "30e0", familySAS3008, "9300-8i"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			pci := []PCIDevice{pciAdapter("0000:03:00.0", testCase.device, testCase.subsystemVendor, testCase.subsystemDevice, "010700")}

			adapters := identifyAdapters(pci, nil, nil)

			if len(adapters) != 1 {
				t.Fatalf("expected one adapter, got %#v", adapters)
			}
			adapter := adapters[0]
			if !adapter.Supported || adapter.Family != testCase.family {
				t.Fatalf("family = %q supported=%v, want %q supported", adapter.Family, adapter.Supported, testCase.family)
			}
			if adapter.Model != testCase.model {
				t.Fatalf("model = %q, want %q", adapter.Model, testCase.model)
			}
			if adapter.PCIAddress != "0000:03:00.0" || adapter.Vendor != lsiVendorID || adapter.Device != testCase.device {
				t.Fatalf("PCI identity was not carried through: %#v", adapter)
			}
		})
	}
}

func TestAdaptersKeepUnknownIdentifiersDiscoverable(t *testing.T) {
	pci := []PCIDevice{
		pciAdapter("0000:01:00.0", "005b", "1000", "9271", "010400"), // MegaRAID
		pciAdapter("0000:02:00.0", "0096", "1000", "30e0", "010700"), // SAS3004
		pciAdapter("0000:03:00.0", "00a5", "", "", "010700"),         // SAS4
	}

	adapters := identifyAdapters(pci, nil, nil)

	if len(adapters) != 3 {
		t.Fatalf("unknown LSI controllers must stay discoverable, got %#v", adapters)
	}
	for _, adapter := range adapters {
		if adapter.Supported || adapter.Family != familyUnknown || adapter.Model != modelUnknown {
			t.Fatalf("unknown controller was identified anyway: %#v", adapter)
		}
	}
	if adapters[0].PCIAddress != "0000:01:00.0" || adapters[2].PCIAddress != "0000:03:00.0" {
		t.Fatalf("adapters are not sorted by PCI address: %#v", adapters)
	}

	// A controller with no host still renders as a row, with every missing
	// evidence column reported as missing rather than as an empty state.
	rows := hbaAdapterRows(DiscoveryResult{Adapters: adapters})
	row := rows[0]
	if row[3] != "unknown family" || row[4] != "none" {
		t.Fatalf("unknown adapter row = %#v", row)
	}
	for _, column := range []int{6, 7, 8} {
		if row[column] != "unavailable (missing)" {
			t.Fatalf("row[%d] = %q, want unavailable (missing): %#v", column, row[column], row)
		}
	}
}

func TestAdaptersIgnoreOtherVendorsAndClasses(t *testing.T) {
	pci := []PCIDevice{
		// Intel SATA controller: same class family, different vendor.
		{Address: "0000:00:1f.2", Vendor: attr("8086"), Device: attr("1d6b"), Class: attr("010601")},
		// LSI, but an AHCI function rather than a storage controller.
		pciAdapter("0000:04:00.0", "0072", "1000", "3020", "010601"),
		// A PCI function whose class could not be read cannot be classified.
		{Address: "0000:05:00.0", Vendor: attr(lsiVendorID), Device: attr("0086"), Class: Field{State: statePermissionDenied}},
	}

	if adapters := identifyAdapters(pci, nil, nil); len(adapters) != 0 {
		t.Fatalf("non-adapter functions were promoted: %#v", adapters)
	}
}

func TestAdaptersSeparateDriverAndFirmware(t *testing.T) {
	t.Run("unbound controller with firmware", func(t *testing.T) {
		pci := pciAdapter("0000:03:00.0", "0086", "1000", "3020", "010700")
		pci.Driver = Field{State: stateMissing}

		adapter := identifyAdapters([]PCIDevice{pci}, []SCSIHost{hostAdapter("host0", 0, "0000:03:00.0")}, nil)[0]

		if adapter.Driver.State != stateMissing {
			t.Fatalf("driver = %#v, want missing", adapter.Driver)
		}
		if adapter.Firmware.State != stateOK || adapter.Firmware.Value != "20.00.06.00" {
			t.Fatalf("firmware must stay available without a driver: %#v", adapter.Firmware)
		}
	})

	t.Run("bound controller without firmware", func(t *testing.T) {
		host := hostAdapter("host0", 0, "0000:03:00.0")
		host.Firmware = Field{State: stateMissing}

		adapter := identifyAdapters(
			[]PCIDevice{pciAdapter("0000:03:00.0", "0086", "1000", "3020", "010700")},
			[]SCSIHost{host},
			nil,
		)[0]

		if adapter.Driver.State != stateOK || adapter.Driver.Value != "mpt3sas" {
			t.Fatalf("driver = %#v, want mpt3sas", adapter.Driver)
		}
		if adapter.Firmware.State != stateMissing {
			t.Fatalf("firmware = %#v, want missing", adapter.Firmware)
		}
	})
}

func TestAdaptersPreferPCIIdentityOverProductStrings(t *testing.T) {
	host := hostAdapter("host0", 0, "0000:03:00.0")
	host.Product = attr("LSISAS3008")
	host.BoardName = attr("LSI3008-IT")
	var notes []string

	adapter := identifyAdapters(
		[]PCIDevice{pciAdapter("0000:03:00.0", "0086", "1000", "3020", "010700")},
		[]SCSIHost{host},
		echoNotes(&notes),
	)[0]

	if adapter.Family != familySAS2308 || adapter.Model != "9207-8i" {
		t.Fatalf("PCI identity did not win: %#v", adapter)
	}
	if len(notes) != 1 {
		t.Fatalf("expected one conflict note, got %#v", notes)
	}
	if got := notes[0]; got == "" || !strings.Contains(got, "disagrees") || !strings.Contains(got, "LSISAS3008") {
		t.Fatalf("conflict note does not explain itself: %q", got)
	}
}

func TestAdaptersLetBoardNameDisagreeQuietly(t *testing.T) {
	host := hostAdapter("host0", 0, "0000:03:00.0")
	host.BoardName = attr("LSI3008-IT")
	var notes []string

	adapter := identifyAdapters(
		[]PCIDevice{pciAdapter("0000:03:00.0", "0086", "1000", "3020", "010700")},
		[]SCSIHost{host},
		echoNotes(&notes),
	)[0]

	if adapter.Family != familySAS2308 {
		t.Fatalf("board_name changed the family: %#v", adapter)
	}
	if len(notes) != 0 {
		t.Fatalf("board_name must not be treated as a conflict: %#v", notes)
	}
}

func TestAdaptersFallBackFromSubsystemToFamily(t *testing.T) {
	cases := []struct {
		name            string
		device          string
		subsystemVendor string
		subsystemDevice string
		family          string
	}{
		{"OEM subsystem on a known device", "0072", "1028", "1f1c", familySAS2008},
		{"unknown subsystem on a known device", "0086", lsiVendorID, "9999", familySAS2308},
		{"absent subsystem on a known device", "0097", "", "", familySAS3008},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			pci := []PCIDevice{pciAdapter("0000:03:00.0", testCase.device, testCase.subsystemVendor, testCase.subsystemDevice, "010700")}

			adapter := identifyAdapters(pci, nil, nil)[0]

			if !adapter.Supported || adapter.Family != testCase.family || adapter.Model != modelUnknown {
				t.Fatalf("fallback resolution = %#v, want %s/%s", adapter, testCase.family, modelUnknown)
			}
		})
	}
}

func TestAdaptersAreDeterministic(t *testing.T) {
	previous := adapterRegistry
	t.Cleanup(func() { adapterRegistry = previous })

	pci := []PCIDevice{
		pciAdapter("0000:04:00.0", "0097", "1000", "30e0", "010700"),
		pciAdapter("0000:03:00.0", "0086", "1000", "3020", "010700"),
		pciAdapter("0000:01:00.0", "005b", "1000", "9271", "010400"),
	}
	hosts := []SCSIHost{
		hostAdapter("host1", 1, "0000:04:00.0"),
		hostAdapter("host0", 0, "0000:03:00.0"),
	}

	first := identifyAdapters(pci, hosts, nil)

	reversedRegistry := make([]adapterSpec, len(previous))
	for index, spec := range previous {
		reversedRegistry[len(previous)-1-index] = spec
	}
	adapterRegistry = reversedRegistry
	reversedPCI := []PCIDevice{pci[2], pci[1], pci[0]}
	reversedHosts := []SCSIHost{hosts[1], hosts[0]}

	second := identifyAdapters(reversedPCI, reversedHosts, nil)

	if !reflect.DeepEqual(first, second) {
		t.Fatalf("selection depends on input order:\n%#v\n%#v", first, second)
	}
	if first[0].PCIAddress != "0000:01:00.0" || first[1].PCIAddress != "0000:03:00.0" {
		t.Fatalf("adapters are not ordered by PCI address: %#v", first)
	}
}

func TestAdaptersSummarizeHostPHYs(t *testing.T) {
	cases := []struct {
		name      string
		counts    []string
		wantValue string
		wantState string
	}{
		{"one controller", []string{"8"}, "8", stateOK},
		{"two hosts", []string{"8", "4"}, "12", stateOK},
		{"missing enumeration", nil, "", stateMissing},
		{"partial enumeration", []string{"8", ""}, "8", stateOK},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var hosts []SCSIHost
			for index, count := range testCase.counts {
				host := hostAdapter(fmt.Sprintf("host%d", index), index, "0000:03:00.0")
				if count == "" {
					host.PHYs = Field{State: stateMissing}
				} else {
					host.PHYs = attr(count)
				}
				hosts = append(hosts, host)
			}

			adapter := identifyAdapters(
				[]PCIDevice{pciAdapter("0000:03:00.0", "0086", "1000", "3020", "010700")},
				hosts,
				nil,
			)[0]

			if adapter.PHYs.State != testCase.wantState || adapter.PHYs.Value != testCase.wantValue {
				t.Fatalf("PHYs = %#v, want value %q state %q", adapter.PHYs, testCase.wantValue, testCase.wantState)
			}
		})
	}
}

func TestAdaptersNotePartialPHYCounts(t *testing.T) {
	var notes []string
	host0 := hostAdapter("host0", 0, "0000:03:00.0")
	host0.PHYs = attr("8")
	host1 := hostAdapter("host1", 1, "0000:03:00.0")
	host1.PHYs = Field{State: statePermissionDenied}

	adapter := identifyAdapters(
		[]PCIDevice{pciAdapter("0000:03:00.0", "0086", "1000", "3020", "010700")},
		[]SCSIHost{host0, host1},
		echoNotes(&notes),
	)[0]

	if adapter.PHYs.Value != "8" || adapter.PHYs.State != stateOK {
		t.Fatalf("partial PHY subtotal = %#v, want 8 ok", adapter.PHYs)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "PHY count") {
		t.Fatalf("a partial PHY count must be flagged: %#v", notes)
	}
}

func TestNormalizeSASAddress(t *testing.T) {
	cases := []struct {
		name  string
		input Field
		value string
		state string
	}{
		{"kernel format", attr("0x56C92BF000048D31"), "0x56c92bf000048d31", stateOK},
		{"missing", Field{State: stateMissing}, "", stateMissing},
		{"junk", attr("not-an-address"), "", stateMalformed},
		{"short", attr("0x1234"), "", stateMalformed},
		{"no prefix", attr("56c92bf000048d31"), "", stateMalformed},
		{"zero placeholder", attr("0x0000000000000000"), "", stateMissing},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := normalizeSASAddress(testCase.input)
			if got.Value != testCase.value || got.State != testCase.state {
				t.Fatalf("normalizeSASAddress = %#v, want value %q state %q", got, testCase.value, testCase.state)
			}
		})
	}
}

func TestNormalizeFirmware(t *testing.T) {
	cases := []struct {
		name  string
		input Field
		value string
		state string
	}{
		{"real version", attr("20.00.06.00"), "20.00.06.00", stateOK},
		{"placeholder", attr("00.00.00.00"), "", stateMissing},
		{"missing", Field{State: stateMissing}, "", stateMissing},
		{"not four parts", attr("20.00.06"), "", stateMalformed},
		{"not decimal", attr("20.0a.06.00"), "", stateMalformed},
		{"three digit component", attr("20.00.100.00"), "20.00.100.00", stateOK},
		{"component over 255", attr("20.00.256.00"), "", stateMalformed},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got := normalizeFirmware(testCase.input)
			if got.Value != testCase.value || got.State != testCase.state {
				t.Fatalf("normalizeFirmware = %#v, want value %q state %q", got, testCase.value, testCase.state)
			}
		})
	}
}

func TestHostPHYOf(t *testing.T) {
	cases := []struct {
		name string
		host int
		ok   bool
	}{
		{"phy-0:3", 0, true},
		{"phy-12:0", 12, true},
		{"phy-0:1:0", 0, false}, // expander PHY
		{"phy-0:a", 0, false},
		{"sas_phy", 0, false},
		{"phy-", 0, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			host, ok := hostPHYOf(testCase.name)
			if ok != testCase.ok || (ok && host != testCase.host) {
				t.Fatalf("hostPHYOf(%q) = %d, %v; want %d, %v", testCase.name, host, ok, testCase.host, testCase.ok)
			}
		})
	}
}

func TestCompatibilityMatrixSAS2008_2308_3008(t *testing.T) {
	cases := []struct {
		name            string
		device          string
		subsystemVendor string
		subsystemDevice string
		class           string
		driver          string
		product         string
		board           string
		firmware        string
		wantFamily      string
		wantModel       string
		wantSupported   bool
		wantFWState     string
		wantNote        bool
	}{
		{"SAS2008 9211-8i mpt2sas", "0072", "1000", "3020", "010700", "mpt2sas", "LSISAS2008", "9211-8i", "20.00.07.00", familySAS2008, "9211-8i", true, stateOK, false},
		{"SAS2008 9211-8i mpt3sas", "0072", "1000", "3020", "010700", "mpt3sas", "LSISAS2008", "9211-8i", "20.00.07.00", familySAS2008, "9211-8i", true, stateOK, false},
		{"SAS2008 Dell H200 OEM", "0072", "1028", "1f1c", "010700", "mpt3sas", "LSISAS2008", "PERCH200", "20.00.07.00", familySAS2008, modelUnknown, true, stateOK, false},
		{"SAS2008 IBM M1015 OEM", "0072", "1014", "03b2", "010700", "mpt3sas", "LSISAS2008", "M1015", "00.00.00.00", familySAS2008, modelUnknown, true, stateMissing, false},
		{"SAS2308 9207-8i shared 1000:3020", "0086", "1000", "3020", "010700", "mpt3sas", "LSISAS2308", "LSI2308-IT", "20.00.07.00", familySAS2308, "9207-8i", true, stateOK, false},
		{"SAS2308 Supermicro OEM", "0086", "15d9", "0691", "010700", "mpt3sas", "LSISAS2308", "SMC2308", "20.00.04.00", familySAS2308, modelUnknown, true, stateOK, false},
		{"SAS2308 0087 unbound no fw", "0087", "", "", "010700", "", "", "", "", familySAS2308, modelUnknown, true, stateMissing, false},
		{"SAS2308 product mismatch", "0086", "1000", "3020", "010700", "mpt3sas", "LSISAS3008", "OEM-Spoof", "20.00.07.00", familySAS2308, "9207-8i", true, stateOK, true},
		{"SAS3008 9300-8i mpt3sas", "0097", "1000", "30e0", "010700", "mpt3sas", "LSISAS3008", "LSI3008-IT", "16.00.12.00", familySAS3008, "9300-8i", true, stateOK, false},
		{"SAS3008 Supermicro OEM", "0097", "15d9", "0808", "010700", "mpt3sas", "LSISAS3008", "SMC3008-IT", "16.00.10.00", familySAS3008, modelUnknown, true, stateOK, false},
		{"SAS3008 malformed firmware", "0097", "1000", "30e0", "010700", "mpt3sas", "LSISAS3008", "LSI3008-IT", "bad-fw", familySAS3008, "9300-8i", true, stateMalformed, false},
		{"Unknown LSI MegaRAID stays visible", "005b", "1000", "9271", "010400", "megaraid_sas", "", "", "", familyUnknown, modelUnknown, false, stateMissing, false},
		{"Unknown LSI SAS3408 stays visible", "00ac", "1000", "3000", "010700", "mpt3sas", "", "", "", familyUnknown, modelUnknown, false, stateMissing, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pci := pciAdapter("0000:03:00.0", tc.device, tc.subsystemVendor, tc.subsystemDevice, tc.class)
			pci.Driver = attr(tc.driver)
			host := hostAdapter("host0", 0, "0000:03:00.0")
			host.Driver = attr(tc.driver)
			host.Product = attr(tc.product)
			host.BoardName = attr(tc.board)
			host.Firmware = normalizeFirmware(attr(tc.firmware))

			var notes []string
			adapters := identifyAdapters([]PCIDevice{pci}, []SCSIHost{host}, echoNotes(&notes))
			if len(adapters) != 1 {
				t.Fatalf("expected 1 adapter, got %#v", adapters)
			}
			got := adapters[0]
			if got.Family != tc.wantFamily || got.Model != tc.wantModel || got.Supported != tc.wantSupported {
				t.Fatalf("got family=%q model=%q supported=%v; want %q %q %v",
					got.Family, got.Model, got.Supported, tc.wantFamily, tc.wantModel, tc.wantSupported)
			}
			if got.Firmware.State != tc.wantFWState {
				t.Fatalf("firmware state = %q (%q), want %q", got.Firmware.State, got.Firmware.Value, tc.wantFWState)
			}
			if tc.wantNote && len(notes) == 0 {
				t.Fatalf("expected conflict diagnostic note, got none")
			}
			if !tc.wantNote && len(notes) != 0 {
				t.Fatalf("unexpected diagnostic notes: %#v", notes)
			}
		})
	}
}

func TestCompatibilityMatrixMissingAERAndPHYCountersStayUnavailable(t *testing.T) {
	f := sas2308Fixture()
	pciBase := pciDevicesDir + "/0000:03:00.0"
	f.file(pciBase+"/max_link_speed", "8.0 GT/s PCIe\n")
	f.file(pciBase+"/max_link_width", "8\n")
	f.file(pciBase+"/current_link_speed", "5.0 GT/s PCIe\n")
	f.file(pciBase+"/current_link_width", "4\n")
	phyBase := addSASPHYRecord(f, "phy-0:0", "0x56c92bf000048d31", "6.0 Gbit", 0)
	delete(f.files, phyBase+"/invalid_dword_count")

	found := discoverHardware(f, fixtureTime(), "linux")
	if len(found.Adapters) != 1 {
		t.Fatalf("expected 1 adapter, got %#v", found.Adapters)
	}
	aer := found.Adapters[0].PCIe.AER
	if aer.Correctable.Total.Available() || aer.Fatal.Total.Available() || aer.NonFatal.Total.Available() {
		t.Fatalf("missing AER files must stay unavailable, never zero: %#v", aer)
	}
	obs := buildObservationSetWithHealthAndEvents(found, nil, nil)
	if len(obs.SASPHYs) != 1 {
		t.Fatalf("expected 1 PHY, got %#v", obs.SASPHYs)
	}
	if obs.SASPHYs[0].InvalidDWORDs.Available() || obs.SASPHYs[0].InvalidDWORDs.Value != nil {
		t.Fatalf("missing PHY invalid_dword_count must stay unavailable, never zero: %#v", obs.SASPHYs[0].InvalidDWORDs)
	}
}

// echoNotes collects identification notes for assertions.
func echoNotes(notes *[]string) noteFunc {
	return func(format string, args ...interface{}) {
		*notes = append(*notes, fmt.Sprintf(format, args...))
	}
}
