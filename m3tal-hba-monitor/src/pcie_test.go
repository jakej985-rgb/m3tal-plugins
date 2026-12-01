package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// addPCIeLink writes the four link attributes in the kernel's formatting.
func addPCIeLink(f *fixtureSysfs, address, maxSpeed, maxWidth, currentSpeed, currentWidth string) {
	base := pciDevicesDir + "/" + address
	f.file(base+"/"+maxLinkSpeedAttr, maxSpeed+"\n")
	f.file(base+"/"+maxLinkWidthAttr, maxWidth+"\n")
	f.file(base+"/"+currentLinkSpeedAttr, currentSpeed+"\n")
	f.file(base+"/"+currentLinkWidthAttr, currentWidth+"\n")
}

// addAERCounts writes minimal valid AER files with the requested totals.
func addAERCounts(f *fixtureSysfs, address string, correctable, fatal, nonfatal int) {
	base := pciDevicesDir + "/" + address
	f.file(base+"/"+aerCorrectableAttr, fmt.Sprintf("Receiver Error 0\nTOTAL_ERR_COR %d\n", correctable))
	f.file(base+"/"+aerFatalAttr, fmt.Sprintf("Uncorrectable Internal Error 0\nTOTAL_ERR_FATAL %d\n", fatal))
	f.file(base+"/"+aerNonFatalAttr, fmt.Sprintf("Bad TLP 0\nTOTAL_ERR_NONFATAL %d\n", nonfatal))
}

func addAERFile(f *fixtureSysfs, address, attr, body string) {
	f.file(pciDevicesDir+"/"+address+"/"+attr, body)
}

// pcieFixture is the SAS2308 target with a Gen3 x8 capability, a Gen2 x4
// negotiated link, and present zero AER counters.
func pcieFixture() *fixtureSysfs {
	f := sasFixture()
	f.file(pciDevicesDir+"/0000:03:00.0/subsystem_vendor", "0x1000\n")
	f.file(pciDevicesDir+"/0000:03:00.0/subsystem_device", "0x3020\n")
	addPCIeLink(f, "0000:03:00.0", "8.0 GT/s PCIe", "8", "5.0 GT/s PCIe", "4")
	addAERCounts(f, "0000:03:00.0", 0, 0, 0)
	return f
}

func readPCIeAdapter(f *fixtureSysfs, address string) Adapter {
	return Adapter{PCIAddress: address, PCIe: readPCIe(f, address)}
}

func observeAdapter(tracker *pcieTracker, adapter Adapter, at time.Time) Adapter {
	adapters := []Adapter{adapter}
	tracker.observe(adapters, at)
	return adapters[0]
}

func TestParseLinkSpeed(t *testing.T) {
	cases := []struct {
		name  string
		input string
		speed float64
		ok    bool
	}{
		{"decimal with pcie suffix", "8.0 GT/s PCIe", 8, true},
		{"older integer form", "8 GT/s", 8, true},
		{"gen1 decimal", "2.5 GT/s", 2.5, true},
		{"unknown", "Unknown", 0, false},
		{"wrong unit", "8 Gb/s", 0, false},
		{"zero", "0 GT/s", 0, false},
		{"extra token", "8.0 GT/s PCIe extra", 0, false},
		{"not a number", "fast GT/s", 0, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			speed, ok := parseLinkSpeed(testCase.input)
			if ok != testCase.ok || (ok && speed != testCase.speed) {
				t.Fatalf("parseLinkSpeed(%q) = %v, %v; want %v, %v", testCase.input, speed, ok, testCase.speed, testCase.ok)
			}
		})
	}
}

func TestParseLinkWidth(t *testing.T) {
	cases := []struct {
		input string
		width int
		ok    bool
	}{
		{"8", 8, true},
		{"0", 0, true},
		{"32", 32, true},
		{"33", 0, false},
		{"-1", 0, false},
		{"8 lanes", 0, false},
		{"", 0, false},
	}
	for _, testCase := range cases {
		width, ok := parseLinkWidth(testCase.input)
		if ok != testCase.ok || (ok && width != testCase.width) {
			t.Fatalf("parseLinkWidth(%q) = %d, %v; want %d, %v", testCase.input, width, ok, testCase.width, testCase.ok)
		}
	}
}

func TestReadPCIeLinkKeepsCapabilityAndNegotiationSeparate(t *testing.T) {
	info := readPCIe(pcieFixture(), "0000:03:00.0")

	if info.Link.MaxSpeed.Value != "8.0 GT/s PCIe" || info.Link.MaxWidth.Value != "8" {
		t.Fatalf("capability = %#v / %#v", info.Link.MaxSpeed, info.Link.MaxWidth)
	}
	if info.Link.CurrentSpeed.Value != "5.0 GT/s PCIe" || info.Link.CurrentWidth.Value != "4" {
		t.Fatalf("negotiated = %#v / %#v", info.Link.CurrentSpeed, info.Link.CurrentWidth)
	}
	if info.Link.State != pcieLinkLimited {
		t.Fatalf("link state = %q, want %q", info.Link.State, pcieLinkLimited)
	}
	if !strings.Contains(info.Link.Detail, "Gen2 x4") || !strings.Contains(info.Link.Detail, "Gen3 x8") {
		t.Fatalf("limited detail does not name both sides: %q", info.Link.Detail)
	}
	if info.Link.Changed || info.Link.Baseline {
		t.Fatalf("raw capture has tracker state: %#v", info.Link)
	}
}

func TestPCIeLinkStableAndRecordsChange(t *testing.T) {
	f := pcieFixture()
	tracker := newPCIeTracker()
	first := observeAdapter(tracker, readPCIeAdapter(f, "0000:03:00.0"), fixtureTime())
	if !first.PCIe.Link.Baseline || first.PCIe.Link.Changed {
		t.Fatalf("first observation = %#v", first.PCIe.Link)
	}
	if row := hbaPCIeRows(DiscoveryResult{Adapters: []Adapter{first}})[0]; row[5] != "baseline" {
		t.Fatalf("first PCIe table row = %#v, want baseline", row)
	}

	addPCIeLink(f, "0000:03:00.0", "8.0 GT/s PCIe", "8", "8.0 GT/s PCIe", "8")
	secondAt := fixtureTime().Add(time.Minute)
	second := observeAdapter(tracker, readPCIeAdapter(f, "0000:03:00.0"), secondAt)
	if !second.PCIe.Link.Changed || second.PCIe.Link.Baseline {
		t.Fatalf("changed observation = %#v", second.PCIe.Link)
	}
	if second.PCIe.Link.Previous != "Gen2 x4" {
		t.Fatalf("previous link = %q, want Gen2 x4", second.PCIe.Link.Previous)
	}
	if second.PCIe.Link.ChangedAt != secondAt.UTC().Format(time.RFC3339) {
		t.Fatalf("changed_at = %q, want %q", second.PCIe.Link.ChangedAt, secondAt.UTC().Format(time.RFC3339))
	}
	if second.PCIe.Link.State != pcieLinkOK {
		t.Fatalf("link state after change = %q, want ok", second.PCIe.Link.State)
	}

	third := observeAdapter(tracker, readPCIeAdapter(f, "0000:03:00.0"), secondAt.Add(time.Minute))
	if third.PCIe.Link.Changed || third.PCIe.Link.Baseline || third.PCIe.Link.Previous != "" || third.PCIe.Link.ChangedAt != "" {
		t.Fatalf("stable observation kept stale change state: %#v", third.PCIe.Link)
	}
}

func TestPCIeLinkUnavailableStates(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(*fixtureSysfs)
		state  string
		detail string
	}{
		{
			name:   "missing attributes",
			setup:  func(f *fixtureSysfs) {},
			state:  pcieLinkUnknown,
			detail: "max_link_speed=missing",
		},
		{
			name: "permission denied",
			setup: func(f *fixtureSysfs) {
				f.deny(pciDevicesDir + "/0000:03:00.0/" + maxLinkSpeedAttr)
			},
			state:  pcieLinkUnknown,
			detail: "permission_denied",
		},
		{
			name: "malformed speed",
			setup: func(f *fixtureSysfs) {
				addPCIeLink(f, "0000:03:00.0", "fast", "8", "8.0 GT/s PCIe", "8")
			},
			state:  pcieLinkUnknown,
			detail: "malformed",
		},
		{
			name: "zero width is down",
			setup: func(f *fixtureSysfs) {
				addPCIeLink(f, "0000:03:00.0", "8.0 GT/s PCIe", "8", "8.0 GT/s PCIe", "0")
			},
			state:  pcieLinkDown,
			detail: "not trained",
		},
		{
			name: "negotiated exceeds capability",
			setup: func(f *fixtureSysfs) {
				addPCIeLink(f, "0000:03:00.0", "5.0 GT/s PCIe", "4", "8.0 GT/s PCIe", "8")
			},
			state:  pcieLinkUnknown,
			detail: "exceeds",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			f := newFixture()
			addController(f, "0000:03:00.0", "1000", "0086", "010700")
			testCase.setup(f)

			info := readPCIe(f, "0000:03:00.0")
			if info.Link.State != testCase.state || !strings.Contains(info.Link.Detail, testCase.detail) {
				t.Fatalf("link = %#v, want state %q containing %q", info.Link, testCase.state, testCase.detail)
			}
		})
	}
}

func TestParseAERStats(t *testing.T) {
	categories, total, ok := parseAERStats([]byte("Receiver Error 2\nBad TLP 3\nTOTAL_ERR_COR 6\n"), aerCorrectableTotal)
	if !ok || total != 6 || categories["Receiver Error"] != 2 || categories["Bad TLP"] != 3 {
		t.Fatalf("parsed = %#v, total %d, ok %v", categories, total, ok)
	}
	if total == categories["Receiver Error"]+categories["Bad TLP"] {
		t.Fatal("test data must prove TOTAL is not replaced by the category sum")
	}

	invalid := []struct {
		name string
		body string
	}{
		{"empty", ""},
		{"no total", "Receiver Error 1\n"},
		{"mismatched total", "Receiver Error 1\nTOTAL_ERR_FATAL 1\n"},
		{"category after total", "TOTAL_ERR_COR 1\nReceiver Error 1\n"},
		{"duplicate total", "TOTAL_ERR_COR 1\nTOTAL_ERR_COR 1\n"},
		{"negative count", "Receiver Error -1\nTOTAL_ERR_COR 0\n"},
		{"non numeric count", "Receiver Error many\nTOTAL_ERR_COR 0\n"},
		{"total not last", "TOTAL_ERR_COR 1\n\nReceiver Error 0\n"},
	}
	for _, testCase := range invalid {
		if _, _, ok := parseAERStats([]byte(testCase.body), aerCorrectableTotal); ok {
			t.Fatalf("%s parsed successfully", testCase.name)
		}
	}

	var many strings.Builder
	for index := 0; index < maxAERCategories+1; index++ {
		fmt.Fprintf(&many, "Error %d 0\n", index)
	}
	many.WriteString("TOTAL_ERR_COR 0\n")
	if _, _, ok := parseAERStats([]byte(many.String()), aerCorrectableTotal); ok {
		t.Fatal("more than the category cap parsed successfully")
	}
}

func TestReadAERParsesCategoriesAndTotals(t *testing.T) {
	f := newFixture()
	addController(f, "0000:03:00.0", "1000", "0086", "010700")
	addAERFile(f, "0000:03:00.0", aerCorrectableAttr, "Receiver Error 2\nBad TLP 3\nTOTAL_ERR_COR 7\n")
	addAERFile(f, "0000:03:00.0", aerFatalAttr, "TOTAL_ERR_FATAL 1\n")
	addAERFile(f, "0000:03:00.0", aerNonFatalAttr, "TOTAL_ERR_NONFATAL 2\n")

	info := readPCIe(f, "0000:03:00.0")
	if info.AER.Correctable.Total.Value != "7" || info.AER.Correctable.Errors["Receiver Error"] != 2 {
		t.Fatalf("correctable AER = %#v", info.AER.Correctable)
	}
	if info.AER.Correctable.DeltaState != aerDeltaBaseline || info.AER.Correctable.Trend != aerTrendBaseline {
		t.Fatalf("raw AER delta state = %#v", info.AER.Correctable)
	}
	if info.AER.Uncorrectable.Total.Value != "3" {
		t.Fatalf("aggregate uncorrectable = %#v", info.AER.Uncorrectable)
	}
}

func TestAERUnavailableIsNotZero(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*fixtureSysfs)
		state string
	}{
		{"missing", func(*fixtureSysfs) {}, stateMissing},
		{
			"permission denied",
			func(f *fixtureSysfs) { f.deny(pciDevicesDir + "/0000:03:00.0/" + aerCorrectableAttr) },
			statePermissionDenied,
		},
		{
			"malformed",
			func(f *fixtureSysfs) {
				addAERFile(f, "0000:03:00.0", aerCorrectableAttr, "not an AER file\n")
			},
			stateMalformed,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			f := newFixture()
			addController(f, "0000:03:00.0", "1000", "0086", "010700")
			testCase.setup(f)

			class := readPCIe(f, "0000:03:00.0").AER.Correctable
			if class.Total.State != testCase.state || class.Total.Available() || class.Total.Value != "" {
				t.Fatalf("unavailable AER total = %#v, want state %q", class.Total, testCase.state)
			}
			if class.Delta != nil || class.DeltaState != aerDeltaUnavailable || class.Trend != aerTrendUnavailable {
				t.Fatalf("unavailable AER delta = %#v", class)
			}
		})
	}
}

func TestAERDeltasBaselineRisingSticky(t *testing.T) {
	f := pcieFixture()
	tracker := newPCIeTracker()
	address := "0000:03:00.0"
	addAERCounts(f, address, 5, 0, 0)

	first := observeAdapter(tracker, readPCIeAdapter(f, address), fixtureTime())
	if first.PCIe.AER.Correctable.DeltaState != aerDeltaBaseline || first.PCIe.AER.Correctable.Delta != nil {
		t.Fatalf("first AER observation = %#v", first.PCIe.AER.Correctable)
	}
	if first.PCIe.AER.Correctable.Total.Value != "5" || first.PCIe.AER.Correctable.Trend != aerTrendBaseline {
		t.Fatalf("non-zero baseline = %#v", first.PCIe.AER.Correctable)
	}

	addAERCounts(f, address, 8, 0, 0)
	secondAt := fixtureTime().Add(time.Minute)
	second := observeAdapter(tracker, readPCIeAdapter(f, address), secondAt)
	class := second.PCIe.AER.Correctable
	if class.Delta == nil || *class.Delta != 3 || class.DeltaState != aerDeltaOK || class.Trend != aerTrendRising {
		t.Fatalf("rising observation = %#v, want delta 3 rising", class)
	}
	if class.PreviousAt != fixtureTime().UTC().Format(time.RFC3339) {
		t.Fatalf("previous_at = %q", class.PreviousAt)
	}

	thirdAt := secondAt.Add(time.Minute)
	third := observeAdapter(tracker, readPCIeAdapter(f, address), thirdAt)
	class = third.PCIe.AER.Correctable
	if class.Delta == nil || *class.Delta != 0 || class.Trend != aerTrendSticky {
		t.Fatalf("sticky observation = %#v, want delta 0 sticky", class)
	}
	if class.PreviousAt != secondAt.UTC().Format(time.RFC3339) {
		t.Fatalf("sticky previous_at = %q", class.PreviousAt)
	}
}

func TestAERZeroIsClean(t *testing.T) {
	f := pcieFixture()
	tracker := newPCIeTracker()
	address := "0000:03:00.0"
	observeAdapter(tracker, readPCIeAdapter(f, address), fixtureTime())
	second := observeAdapter(tracker, readPCIeAdapter(f, address), fixtureTime().Add(time.Minute))
	class := second.PCIe.AER.Correctable
	if class.Delta == nil || *class.Delta != 0 || class.Trend != aerTrendClean {
		t.Fatalf("zero AER observation = %#v, want clean", class)
	}
}

func TestAERCorrectableAndUncorrectableRising(t *testing.T) {
	f := pcieFixture()
	tracker := newPCIeTracker()
	address := "0000:03:00.0"
	observeAdapter(tracker, readPCIeAdapter(f, address), fixtureTime())
	addAERCounts(f, address, 4, 1, 2)
	second := observeAdapter(tracker, readPCIeAdapter(f, address), fixtureTime().Add(time.Minute))

	correctable := second.PCIe.AER.Correctable
	uncorrectable := second.PCIe.AER.Uncorrectable
	if correctable.Delta == nil || *correctable.Delta != 4 || correctable.Trend != aerTrendRising {
		t.Fatalf("correctable = %#v", correctable)
	}
	if uncorrectable.Delta == nil || *uncorrectable.Delta != 3 || uncorrectable.Trend != aerTrendRising {
		t.Fatalf("uncorrectable aggregate = %#v", uncorrectable)
	}
}

func TestAERResetDoesNotGoNegative(t *testing.T) {
	f := pcieFixture()
	tracker := newPCIeTracker()
	address := "0000:03:00.0"
	addAERCounts(f, address, 10, 2, 3)
	observeAdapter(tracker, readPCIeAdapter(f, address), fixtureTime())

	addAERCounts(f, address, 3, 0, 0)
	resetAt := fixtureTime().Add(time.Minute)
	reset := observeAdapter(tracker, readPCIeAdapter(f, address), resetAt)
	class := reset.PCIe.AER.Correctable
	if class.Delta != nil || class.DeltaState != aerDeltaReset || class.Trend != aerTrendReset {
		t.Fatalf("reset class = %#v", class)
	}
	if reset.PCIe.AER.Uncorrectable.Delta != nil || reset.PCIe.AER.Uncorrectable.DeltaState != aerDeltaReset {
		t.Fatalf("reset aggregate = %#v", reset.PCIe.AER.Uncorrectable)
	}

	addAERCounts(f, address, 4, 0, 0)
	next := observeAdapter(tracker, readPCIeAdapter(f, address), resetAt.Add(time.Minute))
	class = next.PCIe.AER.Correctable
	if class.Delta == nil || *class.Delta != 1 || class.DeltaState != aerDeltaOK {
		t.Fatalf("post-reset increase = %#v", class)
	}
	if class.PreviousAt != resetAt.UTC().Format(time.RFC3339) {
		t.Fatalf("post-reset previous_at = %q", class.PreviousAt)
	}
}

func TestAERRestartStartsAtBaseline(t *testing.T) {
	f := pcieFixture()
	address := "0000:03:00.0"
	first := newPCIeTracker()
	observeAdapter(first, readPCIeAdapter(f, address), fixtureTime())
	addAERCounts(f, address, 9, 1, 1)
	observeAdapter(first, readPCIeAdapter(f, address), fixtureTime().Add(time.Minute))

	restarted := newPCIeTracker()
	after := observeAdapter(restarted, readPCIeAdapter(f, address), fixtureTime().Add(2*time.Minute))
	if after.PCIe.AER.Correctable.DeltaState != aerDeltaBaseline || after.PCIe.AER.Correctable.Delta != nil {
		t.Fatalf("restarted tracker = %#v", after.PCIe.AER.Correctable)
	}
}

func TestAERUncorrectableAggregatePartialUnavailable(t *testing.T) {
	f := pcieFixture()
	address := "0000:03:00.0"
	delete(f.files, pciDevicesDir+"/"+address+"/"+aerNonFatalAttr)

	class := readPCIe(f, address).AER.Uncorrectable
	if class.Total.Available() || class.Total.Value != "" || class.Total.State != stateMissing {
		t.Fatalf("partial uncorrectable total = %#v", class.Total)
	}
	if class.Delta != nil || class.DeltaState != aerDeltaUnavailable {
		t.Fatalf("partial uncorrectable delta = %#v", class)
	}

	addAERCounts(f, address, 0, 1, 2)
	class = readPCIe(f, address).AER.Uncorrectable
	if class.Total.Value != "3" {
		t.Fatalf("full uncorrectable total = %#v", class.Total)
	}
}

func TestAERUncorrectableAggregateDeltaRequiresSameWindow(t *testing.T) {
	fatalDelta, nonFatalDelta := int64(2), int64(1)
	window := fixtureTime().UTC().Format(time.RFC3339)
	fatal := PCIeAERClass{
		Total:      Field{Value: "5", State: stateOK},
		Delta:      &fatalDelta,
		DeltaState: aerDeltaOK,
		Trend:      aerTrendRising,
		PreviousAt: window,
	}
	nonFatal := PCIeAERClass{
		Total:      Field{Value: "3", State: stateOK},
		Delta:      &nonFatalDelta,
		DeltaState: aerDeltaOK,
		Trend:      aerTrendRising,
		PreviousAt: fixtureTime().Add(time.Minute).UTC().Format(time.RFC3339),
	}

	mismatched := aggregateAER(fatal, nonFatal)
	if !mismatched.Total.Available() || mismatched.Total.Value != "8" {
		t.Fatalf("mismatched-window aggregate dropped the raw totals: %#v", mismatched.Total)
	}
	if mismatched.Delta != nil || mismatched.DeltaState != aerDeltaUnavailable ||
		mismatched.Trend != aerTrendUnavailable || mismatched.PreviousAt != "" {
		t.Fatalf("mismatched-window aggregate delta = %#v", mismatched)
	}

	nonFatal.PreviousAt = window
	shared := aggregateAER(fatal, nonFatal)
	if !shared.Total.Available() || shared.Total.Value != "8" {
		t.Fatalf("shared-window aggregate total = %#v", shared.Total)
	}
	if shared.Delta == nil || *shared.Delta != 3 || shared.DeltaState != aerDeltaOK ||
		shared.Trend != aerTrendRising || shared.PreviousAt != window {
		t.Fatalf("shared-window aggregate delta = %#v", shared)
	}
}

func TestAERUncorrectableAggregateAfterMissedPass(t *testing.T) {
	f := pcieFixture()
	tracker := newPCIeTracker()
	address := "0000:03:00.0"
	addAERCounts(f, address, 0, 1, 1)
	observeAdapter(tracker, readPCIeAdapter(f, address), fixtureTime())

	// Fatal keeps advancing while nonfatal cannot be read, so nonfatal keeps its
	// older baseline timestamp and the next delta covers a different window.
	addAERCounts(f, address, 0, 2, 1)
	delete(f.files, pciDevicesDir+"/"+address+"/"+aerNonFatalAttr)
	observeAdapter(tracker, readPCIeAdapter(f, address), fixtureTime().Add(time.Minute))

	addAERCounts(f, address, 0, 2, 3)
	third := observeAdapter(tracker, readPCIeAdapter(f, address), fixtureTime().Add(2*time.Minute))
	uncorrectable := third.PCIe.AER.Uncorrectable
	if !uncorrectable.Total.Available() || uncorrectable.Total.Value != "5" {
		t.Fatalf("aggregate raw total after a missed pass = %#v", uncorrectable.Total)
	}
	if uncorrectable.Delta != nil || uncorrectable.DeltaState != aerDeltaUnavailable ||
		uncorrectable.Trend != aerTrendUnavailable {
		t.Fatalf("aggregate delta mixed observation windows: %#v", uncorrectable)
	}
}

func TestPCIeCaptureCapAndDiagnostic(t *testing.T) {
	previous := maxPCIeAdapters
	maxPCIeAdapters = 1
	t.Cleanup(func() { maxPCIeAdapters = previous })

	f := sasFixture()
	addPCIeLink(f, "0000:03:00.0", "8.0 GT/s PCIe", "8", "5.0 GT/s PCIe", "4")
	addController(f, "0000:04:00.0", "1000", "0086", "010700")
	addPCIeLink(f, "0000:04:00.0", "8.0 GT/s PCIe", "8", "8.0 GT/s PCIe", "8")

	result := discoverHardware(f, fixtureTime(), "linux")
	if len(result.Adapters) != 2 {
		t.Fatalf("adapters = %#v", result.Adapters)
	}
	if result.Adapters[0].PCIe.Link.State != pcieLinkLimited {
		t.Fatalf("first adapter link = %#v", result.Adapters[0].PCIe.Link)
	}
	skipped := result.Adapters[1].PCIe
	if skipped.Link.State != pcieLinkUnknown || skipped.Link.MaxSpeed.State != stateTruncated {
		t.Fatalf("capped adapter link = %#v", skipped.Link)
	}
	if skipped.AER.Correctable.Total.State != stateTruncated {
		t.Fatalf("capped adapter AER = %#v", skipped.AER)
	}
	if !strings.Contains(strings.Join(result.Diagnostics, ";"), "adapter cap") {
		t.Fatalf("cap diagnostic = %#v", result.Diagnostics)
	}
}

func TestPCIeCaptureRespectsDeadline(t *testing.T) {
	f := newFixture()
	addController(f, "0000:03:00.0", "1000", "0086", "010700")
	pass := &discoveryPass{reader: f, deadline: time.Now().Add(-time.Second)}
	adapters := []Adapter{{PCIAddress: "0000:03:00.0"}}

	pass.capturePCIe(adapters)

	if adapters[0].PCIe.Link.State != pcieLinkUnknown || adapters[0].PCIe.Link.MaxSpeed.State != stateTruncated {
		t.Fatalf("deadline adapter = %#v", adapters[0].PCIe.Link)
	}
	if len(pass.notes) != 1 || !strings.Contains(pass.notes[0], "budget") {
		t.Fatalf("deadline notes = %#v", pass.notes)
	}
}

func TestDiscoveryIdentifiesTheSAS2308PCIeLink(t *testing.T) {
	result := discoverHardware(pcieFixture(), fixtureTime(), "linux")
	if result.Status != discoveryOK {
		t.Fatalf("status = %q, want %q (sources %#v)", result.Status, discoveryOK, result.Sources)
	}
	if len(result.Adapters) != 1 {
		t.Fatalf("adapters = %#v", result.Adapters)
	}
	adapter := result.Adapters[0]
	if adapter.PCIe.Link.State != pcieLinkLimited {
		t.Fatalf("link state = %q", adapter.PCIe.Link.State)
	}
	if adapter.PCIe.AER.Correctable.Total.Value != "0" ||
		adapter.PCIe.AER.Correctable.Total.State != stateOK ||
		adapter.PCIe.AER.Correctable.DeltaState != aerDeltaBaseline {
		t.Fatalf("AER = %#v", adapter.PCIe.AER.Correctable)
	}
	if result.Status != discoveryOK {
		t.Fatalf("a limited link degraded the pass: %q", result.Status)
	}
}

func TestCollectorReportsPCIeMetricsAndTable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	initHbaSettings()
	sample := startSampler()
	defer sample.close()

	f := pcieFixture()
	tracker := newPCIeTracker()
	first := discoverHardware(f, fixtureTime(), "linux")
	tracker.observe(first.Adapters, fixtureTime())
	addAERCounts(f, "0000:03:00.0", 4, 1, 2)
	secondAt := fixtureTime().Add(time.Minute)
	second := discoverHardware(f, secondAt, "linux")
	tracker.observe(second.Adapters, secondAt)

	values := metricValues(hbaCollectMetrics(currentHbaSettings(), sample, second))
	want := map[string]float64{
		"hba_pcie_link_limited_total":      1,
		"hba_pcie_link_down_total":         0,
		"hba_pcie_link_unavailable_total":  0,
		"hba_pcie_link_changes_total":      0,
		"hba_pcie_aer_unavailable_total":   0,
		"hba_pcie_aer_correctable_total":   4,
		"hba_pcie_aer_correctable_delta":   4,
		"hba_pcie_aer_uncorrectable_total": 3,
		"hba_pcie_aer_uncorrectable_delta": 3,
	}
	for name, value := range want {
		if values[name] != value {
			t.Fatalf("%s = %v, want %v (%#v)", name, values[name], value, values)
		}
	}

	rows := hbaPCIeRows(second)
	if len(rows) != 1 {
		t.Fatalf("PCIe rows = %#v", rows)
	}
	row := rows[0]
	wantRow := []string{
		"0000:03:00.0", "SAS2308 9207-8i", "Gen3 x8", "Gen2 x4", "limited", "no",
		"4", "4 (rising)", "3", "3 (rising)",
	}
	for index, value := range wantRow {
		if row[index] != value {
			t.Fatalf("PCIe row[%d] = %q, want %q (%#v)", index, row[index], value, row)
		}
	}
}

func TestPCIeMetricsCountDownAndChanges(t *testing.T) {
	f := pcieFixture()
	addPCIeLink(f, "0000:03:00.0", "8.0 GT/s PCIe", "8", "5.0 GT/s PCIe", "0")
	tracker := newPCIeTracker()
	first := observeAdapter(tracker, readPCIeAdapter(f, "0000:03:00.0"), fixtureTime())
	firstValues := metricValues(hbaPCIeMetrics([]Adapter{first}))
	if firstValues["hba_pcie_link_down_total"] != 1 || firstValues["hba_pcie_link_changes_total"] != 0 {
		t.Fatalf("down metrics = %#v", firstValues)
	}

	addPCIeLink(f, "0000:03:00.0", "8.0 GT/s PCIe", "8", "8.0 GT/s PCIe", "8")
	second := observeAdapter(tracker, readPCIeAdapter(f, "0000:03:00.0"), fixtureTime().Add(time.Minute))
	secondValues := metricValues(hbaPCIeMetrics([]Adapter{second}))
	if secondValues["hba_pcie_link_down_total"] != 0 || secondValues["hba_pcie_link_changes_total"] != 1 {
		t.Fatalf("recovered metrics = %#v", secondValues)
	}
	row := hbaPCIeRows(DiscoveryResult{Adapters: []Adapter{second}})[0]
	if row[4] != pcieLinkOK || row[5] != "yes" {
		t.Fatalf("recovered PCIe row = %#v", row)
	}
}

func TestPCIeMetricsKeepUnavailableDistinctFromZero(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	initHbaSettings()
	sample := startSampler()
	defer sample.close()

	f := sasFixture()
	found := discoverHardware(f, fixtureTime(), "linux")
	tracker := newPCIeTracker()
	tracker.observe(found.Adapters, fixtureTime())

	values := metricValues(hbaCollectMetrics(currentHbaSettings(), sample, found))
	if values["hba_pcie_link_unavailable_total"] != 1 {
		t.Fatalf("unavailable links = %v", values["hba_pcie_link_unavailable_total"])
	}
	if values["hba_pcie_aer_unavailable_total"] != 1 {
		t.Fatalf("unavailable AER = %v", values["hba_pcie_aer_unavailable_total"])
	}
	if values["hba_pcie_aer_correctable_total"] != 0 || values["hba_pcie_aer_uncorrectable_total"] != 0 {
		t.Fatalf("unavailable AER was summed as zero: %#v", values)
	}
	row := hbaPCIeRows(found)[0]
	if row[2] != "unavailable (missing)" || row[4] != "unknown" || row[6] != "unavailable (missing)" {
		t.Fatalf("unavailable PCIe row = %#v", row)
	}
}

func TestCollectResponseIncludesPCIeJSONAndTable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	initHbaSettings()
	sample := startSampler()
	defer sample.close()

	found := discoverHardware(pcieFixture(), fixtureTime(), "linux")
	response := collectResponse(currentHbaSettings(), sample, found)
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
	adapters, _ := snapshot["adapters"].([]interface{})
	if len(adapters) != 1 {
		t.Fatalf("adapter JSON = %#v", adapters)
	}
	adapter, _ := adapters[0].(map[string]interface{})
	pcie, ok := adapter["pcie"].(map[string]interface{})
	if !ok {
		t.Fatalf("adapter has no pcie object: %#v", adapter)
	}
	link, _ := pcie["link"].(map[string]interface{})
	if link["state"] != pcieLinkLimited {
		t.Fatalf("pcie link JSON = %#v", link)
	}
	maxSpeed, _ := link["max_speed"].(map[string]interface{})
	if maxSpeed["value"] != "8.0 GT/s PCIe" {
		t.Fatalf("pcie max_speed JSON = %#v", maxSpeed)
	}
	aer, _ := pcie["aer"].(map[string]interface{})
	correctable, _ := aer["correctable"].(map[string]interface{})
	if correctable["delta_state"] != aerDeltaBaseline {
		t.Fatalf("pcie AER JSON = %#v", correctable)
	}

	tables, _ := decoded["tables"].([]interface{})
	var pcieTable map[string]interface{}
	for _, raw := range tables {
		table, _ := raw.(map[string]interface{})
		if table["id"] == "hba_pcie_links" {
			pcieTable = table
		}
	}
	if pcieTable == nil {
		t.Fatalf("PCIe table missing: %#v", tables)
	}
	rows, _ := pcieTable["rows"].([]interface{})
	if len(rows) != 1 {
		t.Fatalf("PCIe table rows = %#v", rows)
	}
}

func TestPCIeTrackerDropsDisappearedAdapters(t *testing.T) {
	tracker := newPCIeTracker()
	adapter := Adapter{PCIAddress: "0000:03:00.0"}
	tracker.observe([]Adapter{adapter}, fixtureTime())
	if len(tracker.entries) != 1 {
		t.Fatalf("tracker entries = %#v", tracker.entries)
	}
	tracker.observe(nil, fixtureTime().Add(time.Minute))
	if len(tracker.entries) != 1 {
		t.Fatalf("tracker dropped an adapter too early: %#v", tracker.entries)
	}
	tracker.observe(nil, fixtureTime().Add(2*time.Minute))
	if len(tracker.entries) != 0 {
		t.Fatalf("tracker retained a disappeared adapter: %#v", tracker.entries)
	}
}

func TestPCIeCountsExposeRawAERAsDecimalText(t *testing.T) {
	f := pcieFixture()
	addAERCounts(f, "0000:03:00.0", 12, 0, 0)
	info := readPCIe(f, "0000:03:00.0")
	if got := pcieFieldText(info.AER.Correctable.Total); got != "12" {
		t.Fatalf("AER total text = %q", got)
	}
	if got := pcieFieldText(Field{State: stateMissing}); got != "unavailable (missing)" {
		t.Fatalf("missing AER text = %q", got)
	}
}
